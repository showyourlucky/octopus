package relay

import (
	"math"
	"testing"

	"github.com/looplj/axonhub/llm"
)

func TestSetLLMResponseAnthropicCacheWriteNotDoubleCharged(t *testing.T) {
	metrics := NewRelayMetrics(0, "claude-3-5-sonnet-20241022", nil)
	metrics.SetLLMResponse(&llm.Response{Usage: &llm.Usage{
		PromptTokens:     10100,
		CompletionTokens: 10,
		PromptTokensDetails: &llm.PromptTokensDetails{
			WriteCachedTokens: 10000,
		},
	}}, "claude-3-5-sonnet-20241022")
	// 100 个普通输入 token 按 3 美元/百万，10000 个缓存写入 token 按 3.75 美元/百万。
	want := (100*3 + 10000*3.75) * 1e-6
	if math.Abs(metrics.Stats.InputCost-want) > 1e-12 {
		t.Fatalf("input cost = %f, want %f", metrics.Stats.InputCost, want)
	}
}
