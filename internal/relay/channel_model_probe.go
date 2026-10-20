package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/gin-gonic/gin"

	"github.com/looplj/axonhub/llm"
)

const channelModelProbeAPIKeyName = "渠道测试"

// ChannelModelProbeResult 是管理端渠道模型测试的摘要结果。
// 真实上游响应仍会进入现有日志，管理端接口只返回诊断需要的最小信息。
type ChannelModelProbeResult struct {
	Success    bool   `json:"success"`
	Model      string `json:"model"`
	DurationMs int64  `json:"duration_ms"`
	Message    string `json:"message"`
}

// ProbeChannelModel 固定在指定渠道上发起一次真实非流式 Chat 请求。
// 这里复用 relayAttempt 的转发、Key 选择、熔断、统计和日志逻辑，只把候选分组收敛为单个渠道。
//
// keyID 为可选参数：非 nil 时强制锁定到该 Key，即使渠道启用了 EnableMultiKeyRetry 也不会
// 跨 Key 重试，便于精确定位"是哪一把 Key 不可用"；为 nil 时由渠道按默认负载策略 + 多 Key
// 重试自然工作。
func ProbeChannelModel(c *gin.Context, channel dbmodel.Channel, modelName string, keyID *int) (*ChannelModelProbeResult, error) {
	content := "1+78=?"
	stream := false
	llmReq := &llm.Request{
		Model:  modelName,
		Stream: &stream,
		Messages: []llm.Message{
			{
				Role:    "user",
				Content: llm.MessageContent{Content: &content},
			},
		},
	}
	if err := validateLLMRequest(llmReq); err != nil {
		return nil, fmt.Errorf("测试请求构造失败: %w", err)
	}

	inAdapter := getInbound(InboundTypeOpenAIChat)
	if inAdapter == nil {
		return nil, fmt.Errorf("Chat 入站适配器不可用")
	}

	group := dbmodel.Group{
		Mode: dbmodel.GroupModeFailover,
		Items: []dbmodel.GroupItem{
			{
				ChannelID: channel.ID,
				ModelName: modelName,
			},
		},
	}
	iter := balancer.NewIterator(group, 0, modelName)
	metrics := NewRelayMetrics(0, modelName, llmReq)
	metrics.SkipAPIKeyStats = true
	metrics.RequestAPIKeyName = channelModelProbeAPIKeyName
	rawBody, err := buildChannelProbeBody(modelName)
	if err != nil {
		return nil, fmt.Errorf("测试请求构造失败: %w", err)
	}

	start := time.Now()
	req := &relayRequest{
		c:                c,
		inboundType:      InboundTypeOpenAIChat,
		inAdapter:        inAdapter,
		llmRequest:       llmReq,
		rawBody:          rawBody,
		metrics:          metrics,
		requestModel:     modelName,
		group:            group,
		iter:             iter,
		suppressResponse: true,
		skipSticky:       true,
		// 透传到 executeRelay：非 nil 时锁定单 Key、强制 maxAttempts=1，绕过多 Key 重试。
		forceKeyID: keyID,
	}

	result := executeRelay(req)
	durationMs := time.Since(start).Milliseconds()
	if result.Success {
		return &ChannelModelProbeResult{
			Success:    true,
			Model:      modelName,
			DurationMs: durationMs,
			Message:    "渠道模型测试成功",
		}, nil
	}
	if message := channelProbeFailureMessage(result.Err, iter.Attempts()); message != "" {
		return nil, fmt.Errorf("渠道模型测试失败: %s", message)
	}
	return nil, fmt.Errorf("渠道模型测试失败")
}

// buildChannelProbeBody 使用 JSON 编码器构造渠道测试请求，避免模型名中的特殊字符破坏 JSON。
func buildChannelProbeBody(modelName string) ([]byte, error) {
	return json.Marshal(struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Stream bool `json:"stream"`
	}{
		Model: modelName,
		Messages: []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}{{Role: "user", Content: "1+78=?"}},
		Stream: false,
	})
}

func channelProbeFailureMessage(err error, attempts []dbmodel.ChannelAttempt) string {
	for i := len(attempts) - 1; i >= 0; i-- {
		msg := strings.TrimSpace(attempts[i].Msg)
		if msg != "" {
			return msg
		}
	}
	if err != nil {
		return err.Error()
	}
	return ""
}
