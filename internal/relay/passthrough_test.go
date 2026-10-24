package relay

import (
	"context"
	"net/http"
	"testing"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/tidwall/gjson"
)

func TestPassthroughNonStreamResponseKeepsLogFields(t *testing.T) {
	out, err := getOutbound(dbmodel.OutboundTypeOpenAIChat, "https://api.openai.com", "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := out.TransformResponse(context.Background(), &httpclient.Response{
		StatusCode: http.StatusOK,
		Headers:    make(http.Header),
		Body:       []byte(`{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.ID != "chatcmpl-1" || resp.Model != "gpt-4o" || len(resp.Choices) != 1 || resp.Usage == nil {
		t.Fatalf("透传非流式日志响应丢失字段: %+v", resp)
	}
}

func TestCanPassthrough(t *testing.T) {
	cases := []struct {
		inbound  InboundType
		outbound dbmodel.OutboundType
		want     bool
	}{
		{InboundTypeOpenAIChat, dbmodel.OutboundTypeOpenAIChat, true},
		{InboundTypeOpenAIChat, dbmodel.OutboundTypeAnthropic, false},
		{InboundTypeOpenAIResponse, dbmodel.OutboundTypeOpenAIResponse, true},
		{InboundTypeAnthropic, dbmodel.OutboundTypeAnthropic, true},
		{InboundTypeAnthropic, dbmodel.OutboundTypeOpenAIChat, false},
		{InboundTypeOpenAIEmbedding, dbmodel.OutboundTypeOpenAIEmbedding, true},
		{InboundTypeOpenAIChat, dbmodel.OutboundTypeVolcengine, false},
	}
	for _, c := range cases {
		if got := canPassthrough(c.inbound, c.outbound); got != c.want {
			t.Errorf("canPassthrough(%d, %d) = %v, want %v", c.inbound, c.outbound, got, c.want)
		}
	}
}

func TestBuildPassthroughBody(t *testing.T) {
	raw := []byte(`{"model":"client-model","messages":[{"role":"user","content":"hi"}],"stream":true}`)

	// 非流式：只替换 model
	body, err := buildPassthroughBody(raw, "upstream-model", false, InboundTypeOpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	if got := gjsonGet(body, "model"); got != "upstream-model" {
		t.Errorf("model = %q, want upstream-model", got)
	}
	if has := gjsonHas(body, "stream_options"); has {
		t.Errorf("non-stream should not have stream_options")
	}

	// 流式：替换 model + 注入 include_usage
	body, err = buildPassthroughBody(raw, "upstream-model", true, InboundTypeOpenAIChat)
	if err != nil {
		t.Fatal(err)
	}
	if got := gjsonGet(body, "stream_options.include_usage"); got != "true" {
		t.Errorf("stream_options.include_usage = %q, want true", got)
	}

	// Anthropic 流式：不注入 include_usage
	body, err = buildPassthroughBody(raw, "upstream-model", true, InboundTypeAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if has := gjsonHas(body, "stream_options"); has {
		t.Errorf("anthropic should not have stream_options")
	}
}

func TestHasRawEventContent(t *testing.T) {
	chat := InboundTypeOpenAIChat
	// 有 content 的事件
	ev := &httpclient.StreamEvent{Data: []byte(`{"choices":[{"delta":{"content":"hi"}}]}`)}
	if !hasRawEventContent(chat, ev) {
		t.Errorf("content event should have content")
	}
	// 纯 role 事件（启动事件）
	ev = &httpclient.StreamEvent{Data: []byte(`{"choices":[{"delta":{"role":"assistant"}}]}`)}
	if hasRawEventContent(chat, ev) {
		t.Errorf("role-only event should not have content")
	}
	// [DONE]
	ev = &httpclient.StreamEvent{Data: []byte("[DONE]")}
	if hasRawEventContent(chat, ev) {
		t.Errorf("[DONE] should not have content")
	}
	// tool_calls 算有效内容
	ev = &httpclient.StreamEvent{Data: []byte(`{"choices":[{"delta":{"tool_calls":[{"id":"1"}]}}]}`)}
	if !hasRawEventContent(chat, ev) {
		t.Errorf("tool_calls event should have content")
	}
}

func TestExtractUsage(t *testing.T) {
	// OpenAI 非流式
	data := []byte(`{"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`)
	u := extractUsage(InboundTypeOpenAIChat, data)
	if u == nil || u.PromptTokens != 10 || u.CompletionTokens != 20 || u.TotalTokens != 30 {
		t.Errorf("openai usage = %+v", u)
	}
	// Anthropic 非流式
	data = []byte(`{"usage":{"input_tokens":5,"output_tokens":15}}`)
	u = extractUsage(InboundTypeAnthropic, data)
	if u == nil || u.PromptTokens != 5 || u.CompletionTokens != 15 {
		t.Errorf("anthropic usage = %+v", u)
	}
	// Anthropic message_start 的嵌套 usage 也必须包含缓存 token。
	u = extractUsage(InboundTypeAnthropic, []byte(`{"message":{"usage":{"input_tokens":25,"cache_read_input_tokens":1500,"output_tokens":120}}}`))
	if u == nil || u.PromptTokens != 1525 || u.CompletionTokens != 120 || u.PromptTokensDetails == nil || u.PromptTokensDetails.CachedTokens != 1500 {
		t.Fatalf("nested anthropic usage = %+v", u)
	}
	// Responses 流式 response.completed 事件（usage 在 response 下）
	data = []byte(`{"type":"response.completed","response":{"usage":{"input_tokens":8,"output_tokens":12,"total_tokens":20}}}`)
	u = extractUsage(InboundTypeOpenAIResponse, data)
	if u == nil || u.PromptTokens != 8 || u.CompletionTokens != 12 || u.TotalTokens != 20 {
		t.Errorf("responses stream usage = %+v", u)
	}
	// 无用量
	u = extractUsage(InboundTypeOpenAIChat, []byte(`{"id":"x"}`))
	if u != nil {
		t.Errorf("should return nil for no usage, got %+v", u)
	}
}

func TestExtractUsageResponsesNonStream(t *testing.T) {
	u := extractUsage(InboundTypeOpenAIResponse, []byte(`{"usage":{"input_tokens":36,"output_tokens":87,"total_tokens":123}}`))
	if u == nil || u.PromptTokens != 36 || u.CompletionTokens != 87 || u.TotalTokens != 123 {
		t.Fatalf("responses usage = %+v", u)
	}
}

func TestMergeUsagePreservesPromptTokens(t *testing.T) {
	merged := mergeUsage(&llm.Usage{PromptTokens: 25, CompletionTokens: 1}, &llm.Usage{CompletionTokens: 120, TotalTokens: 120})
	if merged.PromptTokens != 25 || merged.CompletionTokens != 120 || merged.TotalTokens != 145 {
		t.Fatalf("merged usage = %+v", merged)
	}
}

// gjsonGet/gjsonHas 轻量封装（测试用）
func gjsonGet(data []byte, path string) string {
	return gjson.GetBytes(data, path).String()
}

func gjsonHas(data []byte, path string) bool {
	return gjson.GetBytes(data, path).Exists()
}
