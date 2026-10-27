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
	"encoding/json"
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
// 原始 body 必须是合法 JSON：sjson 对非法输入不报错，会静默产出只有 model 的请求体，
// 把真实的请求错误（如上游 502 页面被当 body）掩盖掉。
func buildPassthroughBody(rawBody []byte, upstreamModel string, isStream bool, inbound InboundType) ([]byte, error) {
	if len(rawBody) == 0 || !json.Valid(rawBody) {
		return nil, fmt.Errorf("passthrough body is empty or not valid JSON")
	}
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
			if ra.activeID != 0 {
				UpdateActiveFirstToken(ra.activeID)
			}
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
// 判定必须与各协议的"启动占位事件"严格区分：空文本/空推理/空签名的增量不算有效内容，
// 否则会被当作首帧提交，之后无法再切换渠道重试（对齐上游更严格的流式检查）。
func hasRawEventContent(inbound InboundType, ev *httpclient.StreamEvent) bool {
	if ev == nil || len(ev.Data) == 0 {
		return false
	}
	if bytes.Equal(ev.Data, llm.DoneStreamEvent.Data) {
		return false
	}
	switch inbound {
	case InboundTypeOpenAIChat:
		return hasOpenAIChatRawContent(ev.Data)
	case InboundTypeAnthropic:
		return hasAnthropicRawContent(ev.Data)
	case InboundTypeOpenAIResponse:
		return hasOpenAIResponseRawContent(ev.Data)
	default:
		return true
	}
}

// hasOpenAIChatRawContent：role 仅为启动信息；任何非空增量（content/reasoning/tool_calls/audio
// 及扩展字段）都算有效内容，logprobs 采样明细、顶层 citations 与非流式格式的 message 同样算输出。
func hasOpenAIChatRawContent(data []byte) bool {
	parsed := gjson.ParseBytes(data)
	if len(parsed.Get("citations").Array()) > 0 {
		return true
	}
	for _, choice := range parsed.Get("choices").Array() {
		if len(choice.Get("logprobs.content").Array()) > 0 || len(choice.Get("logprobs.refusal").Array()) > 0 {
			return true
		}
		if choice.Get("message").Type != gjson.Null {
			return true
		}
		hasContent := false
		choice.Get("delta").ForEach(func(key, value gjson.Result) bool {
			if key.Str == "role" {
				return true
			}
			// 空串/空数组/null 视为占位；其余（含 audio 对象、厂商扩展字段）都算输出
			if value.Type == gjson.Null || (value.Type == gjson.String && value.Str == "") ||
				(value.IsArray() && len(value.Array()) == 0) {
				return true
			}
			hasContent = true
			return false
		})
		if hasContent {
			return true
		}
	}
	return false
}

// hasAnthropicRawContent：只有非空的增量负载才算有效内容。
// message_start/ping/content_block_start/content_block_stop/message_delta 维持启动事件语义（暂存）；
// 其中 message_delta 即使携带 stop_reason 也不提交——空响应是否重试由统一的空响应检测决定。
func hasAnthropicRawContent(data []byte) bool {
	if gjson.GetBytes(data, "type").String() != "content_block_delta" {
		return false
	}
	for _, field := range []string{"delta.text", "delta.thinking", "delta.signature", "delta.partial_json"} {
		if v := gjson.GetBytes(data, field); v.Exists() {
			return v.String() != ""
		}
	}
	// 未知 delta 类型保守视为有效内容，避免真实输出被无限期暂存
	return true
}

// hasOpenAIResponseRawContent：文本/推理/拒答/工具参数增量要求负载非空；
// 结构类事件（output_item/content_part 及各 done 事件）携带输出结构，视为有效内容；
// 其余类型（created/in_progress/终态等）维持启动事件语义，由统一终态拦截处理。
func hasOpenAIResponseRawContent(data []byte) bool {
	switch gjson.GetBytes(data, "type").String() {
	case "response.output_text.delta",
		"response.reasoning_text.delta",
		"response.reasoning_summary_text.delta",
		"response.refusal.delta",
		"response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta":
		return gjson.GetBytes(data, "delta").String() != ""
	case "response.output_item.added",
		"response.content_part.added",
		"response.reasoning_summary_part.added",
		"response.output_text.done",
		"response.reasoning_text.done",
		"response.reasoning_summary_text.done",
		"response.output_item.done",
		"response.content_part.done",
		"response.reasoning_summary_part.done",
		"response.image_generation_call.partial_image":
		return true
	default:
		return false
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
	// 输入/输出侧都取不到时放弃：只有 total 无法拆分计费，写进日志只会产生假明细。
	if prompt == 0 && completion == 0 {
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
