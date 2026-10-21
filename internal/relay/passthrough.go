package relay

// 同协议透传（passthrough）：
//
// 当客户端入站协议与渠道出站协议相同时，跳过"统一模型"的两次转换，
// 直接转发客户端原始请求体。好处：更快（少两次 JSON 编解码）、零损耗
// （转换可能丢弃厂商扩展字段）、更省 CPU。
//
// 透传仍会做三件事（与上游 bestruirui/octopus 的 sendPassthrough 思想一致）：
//  1. 替换请求体中的 model 为本轮实际的上游模型名；
//  2. 流式时注入 stream_options.include_usage（OpenAI chat）以便计费；
//  3. 流式事件先经 detectStreamError 做 P0-1 错误拦截，启动事件暂存到确认有效内容后才写出。

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"time"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/utils/log"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/streams"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// canPassthrough 判断是否可走透传：入站与出站为同一协议格式。
func canPassthrough(inbound InboundType, outbound dbmodel.OutboundType) bool {
	switch inbound {
	case InboundTypeOpenAIChat:
		return outbound == dbmodel.OutboundTypeOpenAIChat
	case InboundTypeOpenAIResponse:
		return outbound == dbmodel.OutboundTypeOpenAIResponse
	case InboundTypeAnthropic:
		return outbound == dbmodel.OutboundTypeAnthropic
	case InboundTypeOpenAIEmbedding:
		return outbound == dbmodel.OutboundTypeOpenAIEmbedding
	default:
		return false
	}
}

// forwardPassthrough 同协议透传转发。upstreamModel 为本轮实际的上游模型名
// （attempt 循环中已写入 ra.llmRequest.Model）。
func (ra *relayAttempt) forwardPassthrough() (int, error) {
	ctx := ra.c.Request.Context()
	upstreamModel := ra.llmRequest.Model
	isStream := ra.llmRequest.Stream != nil && *ra.llmRequest.Stream

	// 1. 构造透传请求体：替换 model；流式按需注入 include_usage。
	body, err := buildPassthroughBody(ra.rawBody, upstreamModel, isStream, ra.inboundType)
	if err != nil {
		return 0, fmt.Errorf("failed to build passthrough body: %w", err)
	}

	// 2. 走一次出站转换拿 URL/Auth/头（保证与常规路径的地址拼接规则一致），
	//    然后把 body 换成透传体。
	hcReq, err := ra.outAdapter.TransformRequest(ctx, ra.llmRequest)
	if err != nil {
		log.Warnf("failed to create request: %v", err)
		return 0, fmt.Errorf("failed to create request: %w", err)
	}
	hcReq.Body = body
	ra.hcReq = hcReq

	// 3. 与常规路径一致：query 透传、ParamOverride、请求头复制。
	applyQueryPassthrough(ra.channel.Type, hcReq, ra.c.Request.URL.Query())
	ra.applyParamOverride(hcReq)
	ra.copyHeaders(hcReq)

	// 4. 发送。
	if isStream {
		if err := ra.handlePassthroughStream(ctx, hcReq); err != nil {
			return 0, err
		}
		return http.StatusOK, nil
	}
	hcResp, err := ra.sendRequest(ctx, hcReq)
	if err != nil {
		return 0, wrapNonStreamTimeoutErr(fmt.Errorf("failed to send request: %w", err), ra.nonStreamTimeOutSec)
	}
	if err := ra.handlePassthroughResponse(hcResp); err != nil {
		return 0, wrapNonStreamTimeoutErr(err, ra.nonStreamTimeOutSec)
	}
	return hcResp.StatusCode, nil
}

// buildPassthroughBody 构造透传请求体：model 替换为上游实际模型名；
// OpenAI chat 流式时注入 stream_options.include_usage 以便从尾部事件取用量计费。
func buildPassthroughBody(rawBody []byte, upstreamModel string, isStream bool, inbound InboundType) ([]byte, error) {
	body, err := sjson.SetBytes(rawBody, "model", upstreamModel)
	if err != nil {
		return nil, err
	}
	if isStream && inbound == InboundTypeOpenAIChat {
		body, err = sjson.SetBytes(body, "stream_options.include_usage", true)
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}

// handlePassthroughResponse 处理透传非流式响应：原样写回客户端，
// 并从原始 JSON 中提取用量做计费（best-effort，解析失败则用量为零）。
func (ra *relayAttempt) handlePassthroughResponse(hcResp *httpclient.Response) error {
	contentType := hcResp.Headers.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	if !ra.suppressResponse {
		ra.c.Data(hcResp.StatusCode, contentType, hcResp.Body)
	}

	// 透传只跳过客户端响应转换；日志仍需要完整统一响应，否则会只保存 usage，
	// 表现为日志中的 id/model/choices 全为空而响应正文实际已成功返回。
	if resp, err := ra.outAdapter.TransformResponse(ra.c.Request.Context(), hcResp); err == nil && resp != nil {
		ra.metrics.SetLLMResponse(resp, ra.llmRequest.Model)
	} else if usage := extractUsage(ra.inboundType, hcResp.Body); usage != nil {
		// 转换失败时保留原有计费能力，不影响已完成的客户端透传。
		ra.metrics.SetLLMResponse(&llm.Response{Usage: usage}, ra.llmRequest.Model)
	}
	return nil
}

// handlePassthroughStream 处理透传流式响应：原始事件经 P0-1 错误拦截后直写客户端，
// 启动事件暂存到确认有效内容后才写出（与常规路径的 pendingChunks 思想一致）。
func (ra *relayAttempt) handlePassthroughStream(ctx context.Context, hcReq *httpclient.Request) error {
	events, err := ra.sendStreamRequest(ctx, hcReq)
	if err != nil {
		return err
	}
	defer events.Close()

	ra.c.Header("Content-Type", "text/event-stream")
	ra.c.Header("Cache-Control", "no-cache")
	ra.c.Header("Connection", "keep-alive")
	ra.c.Header("X-Accel-Buffering", "no")

	// P0-1：在原始事件流上检查上游错误事件。
	inspected := streams.MapErr(events, func(ev *httpclient.StreamEvent) (*httpclient.StreamEvent, error) {
		if respErr := detectStreamError(ra.channel.Type, ev); respErr != nil {
			return nil, respErr
		}
		return ev, nil
	})
	defer inspected.Close()

	firstToken := true
	pendingChunks := make([][]byte, 0, 4)
	hasEffectiveContent := false
	emptyResponseIsFailure, _ := op.SettingGetBool(dbmodel.SettingKeyEmptyResponseIsFailure)

	var firstTokenTimer *time.Timer
	var firstTokenC <-chan time.Time
	if ra.firstTokenTimeOutSec > 0 {
		firstTokenTimer = time.NewTimer(time.Duration(ra.firstTokenTimeOutSec) * time.Second)
		firstTokenC = firstTokenTimer.C
		defer firstTokenTimer.Stop()
	}

	flushPending := func() {
		if len(pendingChunks) == 0 {
			return
		}
		var n int64
		for _, p := range pendingChunks {
			if !ra.suppressResponse {
				m, _ := ra.c.Writer.Write(p)
				n += int64(m)
			}
		}
		pendingChunks = nil
		if !ra.suppressResponse {
			ra.c.Writer.Flush()
		}
		if ra.activeID != 0 {
			AddActiveOutput(ra.activeID, n)
		}
	}

	var lastUsage *llm.Usage
	collectedEvents := make([]*httpclient.StreamEvent, 0, 8)

	for {
		select {
		case <-ctx.Done():
			log.Infof("client disconnected, stopping passthrough stream")
			return nil
		case <-firstTokenC:
			log.Warnf("first token timeout (%ds), switching channel", ra.firstTokenTimeOutSec)
			return fmt.Errorf("first token timeout (%ds)", ra.firstTokenTimeOutSec)
		default:
		}

		if !inspected.Next() {
			if err := inspected.Err(); err != nil {
				return ra.streamErr(err)
			}
			if !hasEffectiveContent {
				if emptyResponseIsFailure {
					return fmt.Errorf("empty stream response")
				}
				flushPending()
			}
			if lastUsage != nil {
				// 透传流式响应也需要完整日志内容；结束后复用出站适配器聚合原始事件。
				if outStream, transformErr := ra.outAdapter.TransformStream(ctx, hcReq, streams.SliceStream(collectedEvents)); transformErr == nil {
					var responses []*llm.Response
					for outStream.Next() {
						responses = append(responses, outStream.Current())
					}
					_ = outStream.Close()
					if aggregate := aggregateResponses(responses); aggregate != nil {
						ra.metrics.SetLLMResponse(aggregate, ra.llmRequest.Model)
					} else {
						ra.metrics.SetLLMResponse(&llm.Response{Usage: lastUsage}, ra.llmRequest.Model)
					}
				} else {
					ra.metrics.SetLLMResponse(&llm.Response{Usage: lastUsage}, ra.llmRequest.Model)
				}
			}
			log.Infof("passthrough stream end")
			return nil
		}

		ev := inspected.Current()
		if ev == nil || len(ev.Data) == 0 {
			continue
		}
		collectedEvents = append(collectedEvents, ev)

		if firstToken {
			ra.metrics.SetFirstTokenTime(time.Now())
			firstToken = false
			if firstTokenTimer != nil {
				if !firstTokenTimer.Stop() {
					select {
					case <-firstTokenTimer.C:
					default:
					}
				}
				firstTokenTimer = nil
				firstTokenC = nil
			}
		}

		if u := extractUsage(ra.inboundType, ev.Data); u != nil {
			lastUsage = mergeUsage(lastUsage, u)
		}

		frame := encodeSSEFrame(ev)
		if !hasEffectiveContent {
			if hasRawEventContent(ra.inboundType, ev) {
				hasEffectiveContent = true
				flushPending()
				var n int
				if !ra.suppressResponse {
					n, _ = ra.c.Writer.Write(frame)
					ra.c.Writer.Flush()
				}
				if ra.activeID != 0 {
					AddActiveOutput(ra.activeID, int64(n))
				}
			} else {
				pendingChunks = append(pendingChunks, frame)
			}
			continue
		}

		var n int
		if !ra.suppressResponse {
			n, _ = ra.c.Writer.Write(frame)
			ra.c.Writer.Flush()
		}
		if ra.activeID != 0 {
			AddActiveOutput(ra.activeID, int64(n))
		}
	}
}

// hasRawEventContent 判断原始上游事件是否包含可交付的有效内容。
func hasRawEventContent(inbound InboundType, ev *httpclient.StreamEvent) bool {
	if ev == nil || len(ev.Data) == 0 {
		return false
	}
	if bytes.Equal(ev.Data, llm.DoneStreamEvent.Data) {
		return false
	}
	switch inbound {
	case InboundTypeOpenAIChat:
		if gjson.GetBytes(ev.Data, "choices.0.delta.content").String() != "" {
			return true
		}
		if gjson.GetBytes(ev.Data, "choices.0.delta.reasoning_content").String() != "" ||
			gjson.GetBytes(ev.Data, "choices.0.delta.reasoning").String() != "" {
			return true
		}
		if gjson.GetBytes(ev.Data, "choices.0.delta.tool_calls").IsArray() {
			return true
		}
		return false
	case InboundTypeAnthropic:
		return gjson.GetBytes(ev.Data, "type").String() == "content_block_delta"
	case InboundTypeOpenAIResponse:
		t := gjson.GetBytes(ev.Data, "type").String()
		// 内容类事件：output_text 增量、内容块、输出项。
		return t == "response.output_text.delta" ||
			t == "response.output_item.added" ||
			t == "response.content_part.added" ||
			t == "response.output_text.done"
	default:
		return true
	}
}

// extractUsage 从原始响应 JSON 中提取用量（best-effort，失败返回 nil）。
func extractUsage(inbound InboundType, data []byte) *llm.Usage {
	if len(data) == 0 {
		return nil
	}
	var prompt, completion, total int64
	var promptDetails *llm.PromptTokensDetails
	switch inbound {
	case InboundTypeOpenAIChat, InboundTypeOpenAIEmbedding:
		prompt = gjson.GetBytes(data, "usage.prompt_tokens").Int()
		completion = gjson.GetBytes(data, "usage.completion_tokens").Int()
		total = gjson.GetBytes(data, "usage.total_tokens").Int()
	case InboundTypeOpenAIResponse:
		// Responses 协议使用 input_tokens/output_tokens，流式完成事件位于 response.usage。
		prompt = gjson.GetBytes(data, "usage.input_tokens").Int()
		completion = gjson.GetBytes(data, "usage.output_tokens").Int()
		total = gjson.GetBytes(data, "usage.total_tokens").Int()
		if total == 0 && prompt == 0 && completion == 0 {
			prompt = gjson.GetBytes(data, "response.usage.input_tokens").Int()
			completion = gjson.GetBytes(data, "response.usage.output_tokens").Int()
			total = gjson.GetBytes(data, "response.usage.total_tokens").Int()
		}
	case InboundTypeAnthropic:
		// Anthropic message_start 常把 usage 放在 message.usage，统一从两种位置读取。
		anthropicUsage := func(field string) int64 {
			value := gjson.GetBytes(data, "usage."+field)
			if value.Exists() {
				return value.Int()
			}
			return gjson.GetBytes(data, "message.usage."+field).Int()
		}
		input := anthropicUsage("input_tokens")
		cacheWrite := anthropicUsage("cache_creation_input_tokens")
		cacheRead := anthropicUsage("cache_read_input_tokens")
		prompt = input + cacheWrite + cacheRead
		if cacheWrite > 0 || cacheRead > 0 {
			write5Min := anthropicUsage("cache_creation.ephemeral_5m_input_tokens")
			write1Hour := anthropicUsage("cache_creation.ephemeral_1h_input_tokens")
			promptDetails = &llm.PromptTokensDetails{
				CachedTokens:           cacheRead,
				WriteCached5MinTokens:  write5Min,
				WriteCached1HourTokens: write1Hour,
			}
			if write5Min == 0 && write1Hour == 0 {
				promptDetails.WriteCachedTokens = cacheWrite
			}
		}
		completion = anthropicUsage("output_tokens")
		total = prompt + completion
	default:
		return nil
	}
	if total == 0 && prompt == 0 && completion == 0 {
		return nil
	}
	return &llm.Usage{
		PromptTokens:        prompt,
		CompletionTokens:    completion,
		TotalTokens:         total,
		PromptTokensDetails: promptDetails,
	}
}

// mergeUsage 合并流式事件用量，避免 Anthropic message_delta 覆盖 message_start 的输入 token。
func mergeUsage(previous, current *llm.Usage) *llm.Usage {
	if previous == nil {
		return current
	}
	merged := *previous
	if current.PromptTokens > 0 {
		merged.PromptTokens = current.PromptTokens
	}
	if current.CompletionTokens > 0 {
		merged.CompletionTokens = current.CompletionTokens
	}
	merged.TotalTokens = merged.PromptTokens + merged.CompletionTokens
	return &merged
}
