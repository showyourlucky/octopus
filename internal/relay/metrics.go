package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/price"
	"github.com/bestruirui/octopus/internal/utils/log"

	"github.com/looplj/axonhub/llm"
)

// RelayMetrics 负责最终的日志收集与持久化
type RelayMetrics struct {
	APIKeyID     int
	RequestModel string
	StartTime    time.Time

	// 首 Token 时间
	FirstTokenTime time.Time

	// 请求和响应内容（axonhub/llm 统一模型）
	LLMRequest  *llm.Request
	LLMResponse *llm.Response

	// 统计指标
	ActualModel string
	Stats       model.StatsMetrics

	// 参数覆盖
	ParamOverride string

	// 管理端渠道测试没有平台 API Key，日志需要固定名称且不能计入 API Key 维度统计。
	SkipAPIKeyStats   bool
	RequestAPIKeyName string

	// UsageEstimated 标记本次请求的 usage 是本地估算（上游没回 usage），
	// 落库到 relay 日志的 usage_estimated，便于区分真实计费与兜底统计。
	UsageEstimated bool
}

func NewRelayMetrics(apiKeyID int, requestModel string, req *llm.Request) *RelayMetrics {
	return &RelayMetrics{
		APIKeyID:     apiKeyID,
		RequestModel: requestModel,
		StartTime:    time.Now(),
		LLMRequest:   req,
	}
}

func (m *RelayMetrics) SetFirstTokenTime(t time.Time) {
	m.FirstTokenTime = t
}

// SetLLMResponse 设置统一响应并计算 token 与费用。
func (m *RelayMetrics) SetLLMResponse(resp *llm.Response, actualModel string) {
	m.LLMResponse = resp
	m.ActualModel = actualModel

	if resp == nil || resp.Usage == nil {
		return
	}

	usage := resp.Usage
	m.Stats.InputToken = usage.PromptTokens
	m.Stats.OutputToken = usage.CompletionTokens

	modelPrice := price.GetLLMPrice(actualModel)
	if modelPrice == nil {
		return
	}
	if usage.PromptTokensDetails == nil {
		usage.PromptTokensDetails = &llm.PromptTokensDetails{
			CachedTokens: 0,
		}
	}
	// anthropic 风格按写入缓存单独计费：WriteCached* 有值即视为 anthropic 计费口径。
	details := usage.PromptTokensDetails
	writeCached := details.WriteCachedTokens + details.WriteCached5MinTokens + details.WriteCached1HourTokens
	if writeCached > 0 {
		plainInput := usage.PromptTokens - details.CachedTokens - writeCached
		if plainInput < 0 {
			plainInput = 0
		}
		m.Stats.InputCost = (float64(details.CachedTokens)*modelPrice.CacheRead +
			float64(plainInput)*modelPrice.Input +
			float64(writeCached)*modelPrice.CacheWrite) * 1e-6
	} else {
		m.Stats.InputCost = (float64(details.CachedTokens)*modelPrice.CacheRead + float64(usage.PromptTokens-details.CachedTokens)*modelPrice.Input) * 1e-6
	}
	m.Stats.OutputCost = float64(usage.CompletionTokens) * modelPrice.Output * 1e-6
}

func (m *RelayMetrics) Save(ctx context.Context, success bool, err error, attempts []model.ChannelAttempt) {
	duration := time.Since(m.StartTime)

	globalStats := model.StatsMetrics{
		WaitTime:    duration.Milliseconds(),
		InputToken:  m.Stats.InputToken,
		OutputToken: m.Stats.OutputToken,
		InputCost:   m.Stats.InputCost,
		OutputCost:  m.Stats.OutputCost,
	}
	if success {
		globalStats.RequestSuccess = 1
	} else {
		globalStats.RequestFailed = 1
	}

	channelID, channelName := finalChannel(attempts)
	op.StatsTotalUpdate(globalStats)
	op.StatsHourlyUpdate(globalStats)
	op.StatsDailyUpdate(context.Background(), globalStats)
	if !m.SkipAPIKeyStats {
		op.StatsAPIKeyUpdate(m.APIKeyID, globalStats)
	}
	op.StatsChannelUpdate(channelID, globalStats)

	log.Infof("relay complete: model=%s, channel=%d(%s), success=%t, duration=%dms, input_token=%d, output_token=%d, input_cost=%f, output_cost=%f, total_cost=%f, attempts=%d",
		m.RequestModel, channelID, channelName, success, duration.Milliseconds(),
		m.Stats.InputToken, m.Stats.OutputToken,
		m.Stats.InputCost, m.Stats.OutputCost, m.Stats.InputCost+m.Stats.OutputCost,
		len(attempts))

	m.saveLog(ctx, err, duration, attempts, channelID, channelName)
}

func finalChannel(attempts []model.ChannelAttempt) (int, string) {
	var lastID int
	var lastName string
	for i := len(attempts) - 1; i >= 0; i-- {
		a := attempts[i]
		if a.Status == model.AttemptSuccess {
			return a.ChannelID, a.ChannelName
		}
		if a.Status == model.AttemptFailed && lastID == 0 {
			lastID = a.ChannelID
			lastName = a.ChannelName
		}
	}
	return lastID, lastName
}

func (m *RelayMetrics) saveLog(ctx context.Context, err error, duration time.Duration, attempts []model.ChannelAttempt, channelID int, channelName string) {
	actualModel := m.ActualModel
	if actualModel == "" {
		actualModel = m.RequestModel
	}

	relayLog := model.RelayLog{
		Time:             m.StartTime.Unix(),
		RequestModelName: m.RequestModel,
		ChannelName:      channelName,
		ChannelId:        channelID,
		ActualModelName:  actualModel,
		UseTime:          int(duration.Milliseconds()),
		Attempts:         attempts,
		TotalAttempts:    len(attempts),
		UsageEstimated:   m.UsageEstimated,
	}

	if m.RequestAPIKeyName != "" {
		relayLog.RequestAPIKeyName = m.RequestAPIKeyName
	} else if apiKey, getErr := op.APIKeyGet(m.APIKeyID, ctx); getErr == nil {
		relayLog.RequestAPIKeyName = apiKey.Name
	}

	// 首字时间
	if !m.FirstTokenTime.IsZero() {
		relayLog.Ftut = int(m.FirstTokenTime.Sub(m.StartTime).Milliseconds())
	}

	// Usage
	if m.LLMResponse != nil && m.LLMResponse.Usage != nil {
		relayLog.InputTokens = int(m.LLMResponse.Usage.PromptTokens)
		relayLog.OutputTokens = int(m.LLMResponse.Usage.CompletionTokens)
		relayLog.Cost = m.Stats.InputCost + m.Stats.OutputCost
		if details := m.LLMResponse.Usage.PromptTokensDetails; details != nil {
			relayLog.CacheReadTokens = int(details.CachedTokens)
			relayLog.CacheWriteTokens = int(details.WriteCachedTokens + details.WriteCached5MinTokens + details.WriteCached1HourTokens)
		}
	}

	// 思考等级（入站转换器解析 reasoning_effort 后随统一请求带上）
	if m.LLMRequest != nil {
		relayLog.ReasoningEffort = m.LLMRequest.ReasoningEffort
	}

	// 请求内容
	if m.LLMRequest != nil {
		reqJSON, jsonErr := json.Marshal(m.LLMRequest)
		if jsonErr != nil {
			relayLog.RequestContent = string(reqJSON)
		} else if m.ParamOverride == "" {
			relayLog.RequestContent = string(reqJSON)
		} else {
			var reqMap map[string]any
			if err := json.Unmarshal(reqJSON, &reqMap); err != nil {
				relayLog.RequestContent = string(reqJSON)
			} else {
				var override map[string]any
				if err := json.Unmarshal([]byte(m.ParamOverride), &override); err != nil {
					relayLog.RequestContent = string(reqJSON)
				} else {
					maps.Copy(reqMap, override)
					if finalJSON, err := json.Marshal(reqMap); err != nil {
						relayLog.RequestContent = string(reqJSON)
					} else {
						relayLog.RequestContent = string(finalJSON)
					}
				}
			}
		}
	}

	// 响应内容
	if m.LLMResponse != nil {
		respForLog := m.filterResponseForLog(m.LLMResponse)
		if respJSON, jsonErr := json.Marshal(respForLog); jsonErr == nil {
			if m.LLMResponse.Usage != nil && m.LLMResponse.Usage.PromptTokensDetails != nil {
				writeCached := m.LLMResponse.Usage.PromptTokensDetails.WriteCachedTokens +
					m.LLMResponse.Usage.PromptTokensDetails.WriteCached5MinTokens +
					m.LLMResponse.Usage.PromptTokensDetails.WriteCached1HourTokens
				if writeCached > 0 {
					respStr := string(respJSON)
					old := `"usage":{`
					insert := fmt.Sprintf(`"usage":{"cache_creation_input_tokens":%d,`, writeCached)
					respJSON = []byte(strings.Replace(respStr, old, insert, 1))
				}
			}
			relayLog.ResponseContent = string(respJSON)
		}
	}

	// 错误信息
	if err != nil {
		relayLog.Error = err.Error()
	}

	if logErr := op.RelayLogAdd(ctx, relayLog); logErr != nil {
		log.Warnf("failed to save relay log: %v", logErr)
	}
}

// filterResponseForLog 创建响应的浅拷贝，过滤掉 MultipleContent 中的图片数据和 Audio 数据以减少存储压力
func (m *RelayMetrics) filterResponseForLog(resp *llm.Response) *llm.Response {
	if resp == nil {
		return nil
	}

	filterMsg := func(msg *llm.Message) *llm.Message {
		if msg == nil {
			return nil
		}
		c := *msg
		if len(c.Content.MultipleContent) > 0 {
			parts := make([]llm.MessageContentPart, 0, len(c.Content.MultipleContent))
			for _, p := range c.Content.MultipleContent {
				if p.Type == "image_url" && p.ImageURL != nil {
					parts = append(parts, llm.MessageContentPart{
						Type:     "image_url",
						ImageURL: &llm.ImageURL{URL: "[image data omitted for storage]"},
					})
				} else {
					parts = append(parts, p)
				}
			}
			c.Content = llm.MessageContent{Content: c.Content.Content, MultipleContent: parts}
		}
		if c.Audio != nil && c.Audio.Data != "" {
			a := *c.Audio
			a.Data = "[audio data omitted for storage]"
			c.Audio = &a
		}
		return &c
	}

	filtered := *resp
	filtered.Choices = make([]llm.Choice, len(resp.Choices))
	for i, choice := range resp.Choices {
		filtered.Choices[i] = choice
		filtered.Choices[i].Message = filterMsg(choice.Message)
		filtered.Choices[i].Delta = filterMsg(choice.Delta)
	}
	return &filtered
}
