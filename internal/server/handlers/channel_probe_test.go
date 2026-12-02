package handlers

import (
	"testing"

	"github.com/bestruirui/octopus/internal/model"
)

// TestIsTestableChannelType 守门管理端「模型测试」接口的渠道类型白名单：
// Chat 类与决策类（System One / Cloudflare Workers AI）都必须放行，
// Embedding 类暂不支持模型测试。避免前端与 relay 已支持但 handler 漏放行。
func TestIsTestableChannelType(t *testing.T) {
	cases := []struct {
		name string
		typ  model.OutboundType
		want bool
	}{
		{name: "OpenAIChat", typ: model.OutboundTypeOpenAIChat, want: true},
		{name: "OpenAIResponse", typ: model.OutboundTypeOpenAIResponse, want: true},
		{name: "Anthropic", typ: model.OutboundTypeAnthropic, want: true},
		{name: "Gemini", typ: model.OutboundTypeGemini, want: true},
		{name: "Volcengine", typ: model.OutboundTypeVolcengine, want: true},
		{name: "SystemOne", typ: model.OutboundTypeSystemOne, want: true},
		{name: "CloudflareWorkersAI", typ: model.OutboundTypeCloudflareWorkersAI, want: true},
		{name: "OpenAIEmbedding", typ: model.OutboundTypeOpenAIEmbedding, want: false},
	}
	for _, tc := range cases {
		if got := isTestableChannelType(tc.typ); got != tc.want {
			t.Errorf("isTestableChannelType(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}
