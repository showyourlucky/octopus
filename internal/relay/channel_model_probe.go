package relay

import (
	"encoding/json"
	"fmt"
	"math/rand"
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

// ProbeChannelModel 固定在指定渠道上发起一次真实非流式请求测试连通性：
// Chat 渠道发一条 Chat 请求，决策渠道发一条最小 System One 请求。
// 这里复用 relayAttempt 的转发、Key 选择、熔断、统计和日志逻辑，只把候选分组收敛为单个渠道。
//
// keyID 为可选参数：非 nil 时强制锁定到该 Key，即使渠道启用了 EnableMultiKeyRetry 也不会
// 跨 Key 重试，便于精确定位"是哪一把 Key 不可用"；为 nil 时由渠道按默认负载策略 + 多 Key
// 重试自然工作。
func ProbeChannelModel(c *gin.Context, channel dbmodel.Channel, modelName string, keyID *int) (*ChannelModelProbeResult, error) {
	var llmReq *llm.Request
	var inboundType InboundType
	var rawBody []byte
	var err error
	if dbmodel.IsDecisionChannelType(channel.Type) {
		inboundType = InboundTypeSystemOne
		llmReq = &llm.Request{
			Model:       modelName,
			RequestType: llm.RequestTypeSystemOne,
			APIFormat:   llm.APIFormatTypeSafeSystemOne,
			SystemOne: &llm.SystemOneRequest{
				State: "1+78=79",
				Questions: map[string]llm.SystemOneQuestion{
					"is_correct": {
						Type:         "noul",
						Instructions: "Decide whether the equation in the state is correct.",
					},
				},
			},
		}
		rawBody, err = buildSystemOneProbeBody(modelName)
	} else {
		inboundType = InboundTypeOpenAIChat
		content := randomProbeArithmeticQuestion()
		stream := false
		llmReq = &llm.Request{
			Model:  modelName,
			Stream: &stream,
			Messages: []llm.Message{
				{
					Role:    "user",
					Content: llm.MessageContent{Content: &content},
				},
			},
		}
		rawBody, err = buildChannelProbeBody(modelName, content)
	}
	if err != nil {
		return nil, fmt.Errorf("测试请求构造失败: %w", err)
	}
	if err := validateLLMRequest(llmReq); err != nil {
		return nil, fmt.Errorf("测试请求构造失败: %w", err)
	}

	inAdapter := getInbound(inboundType)
	if inAdapter == nil {
		return nil, fmt.Errorf("入站适配器不可用")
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

	start := time.Now()
	req := &relayRequest{
		c:                c,
		inboundType:      inboundType,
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

// buildSystemOneProbeBody 构造决策渠道测试用的最小 System One 请求体。
func buildSystemOneProbeBody(modelName string) ([]byte, error) {
	return json.Marshal(struct {
		Model     string `json:"model"`
		State     string `json:"state"`
		Questions map[string]struct {
			Type         string `json:"type"`
			Instructions string `json:"instructions"`
		} `json:"questions"`
	}{
		Model: modelName,
		State: "1+78=79",
		Questions: map[string]struct {
			Type         string `json:"type"`
			Instructions string `json:"instructions"`
		}{
			"is_correct": {
				Type:         "noul",
				Instructions: "Decide whether the equation in the state is correct.",
			},
		},
	})
}

// buildChannelProbeBody 使用 JSON 编码器构造渠道测试请求，避免模型名中的特殊字符破坏 JSON。
func buildChannelProbeBody(modelName, content string) ([]byte, error) {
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
		}{{Role: "user", Content: content}},
		Stream: false,
	})
}

// randomProbeArithmeticQuestion 生成一道随机的三位数以内加减法算术题作为渠道测试消息。
// 两个操作数各取 1~999，位数随机混合（如 111+12、54+3、444+122），
// 每次测试内容不同，避免上游对固定请求做缓存，保证测试真实反映渠道可用性。
// 减法时保证结果非负（第一个数不小于第二个数）。
func randomProbeArithmeticQuestion() string {
	a := rand.Intn(999) + 1 // 1~999，位数混合
	b := rand.Intn(999) + 1
	if rand.Intn(2) == 0 {
		return fmt.Sprintf("%d+%d=?", a, b)
	}
	// 减法：较大数放前面，避免出现负数结果
	if a < b {
		a, b = b, a
	}
	return fmt.Sprintf("%d-%d=?", a, b)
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
