package relay

import (
	"testing"

	"github.com/looplj/axonhub/llm"
)

func TestValidateLLMRequest(t *testing.T) {
	content := "hi"
	if err := validateLLMRequest(nil); err == nil {
		t.Fatal("nil 请求应报错")
	}
	if err := validateLLMRequest(&llm.Request{}); err == nil {
		t.Fatal("空 model 应报错")
	}
	if err := validateLLMRequest(&llm.Request{Model: "gpt-4o"}); err == nil {
		t.Fatal("聊天请求缺 messages 应报错")
	}
	embedding := &llm.Request{Model: "text-embedding-3-small", RequestType: llm.RequestTypeEmbedding}
	if err := validateLLMRequest(embedding); err != nil {
		t.Fatalf("embedding 请求不要求 messages: %v", err)
	}
	valid := &llm.Request{
		Model: "gpt-4o",
		Messages: []llm.Message{
			{Role: "user", Content: llm.MessageContent{Content: &content}},
		},
	}
	if err := validateLLMRequest(valid); err != nil {
		t.Fatalf("合法聊天请求不应报错: %v", err)
	}
}

func TestFillMissingToolCallIDsFromToolMessages(t *testing.T) {
	callA, callB := "call_a", "call_b"

	// assistant 两个 tool_call：第一个缺 id，第二个已有 id；
	// 后随 tool 消息携带 call_a / call_b，缺的补 call_a，已有的保持不变。
	req := &llm.Request{
		Model: "gpt-4o",
		Messages: []llm.Message{
			{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "", Type: "function"}, {ID: callB, Type: "function"}}},
			{Role: "tool", ToolCallID: &callA},
			{Role: "tool", ToolCallID: &callB},
		},
	}
	validateLLMRequest(req)
	if req.Messages[0].ToolCalls[0].ID != callA {
		t.Fatalf("缺失的 tool_call id 应回填为 %s, got %q", callA, req.Messages[0].ToolCalls[0].ID)
	}
	if req.Messages[0].ToolCalls[1].ID != callB {
		t.Fatalf("已有 id 不应被改写: %q", req.Messages[0].ToolCalls[1].ID)
	}
	if *req.Messages[1].ToolCallID != callA {
		t.Fatalf("tool 消息的 tool_call_id 不应被改写: %q", *req.Messages[1].ToolCallID)
	}

	// tool 消息缺 tool_call_id 时不作为候选，assistant 的空 id 保持原样。
	req = &llm.Request{
		Model: "gpt-4o",
		Messages: []llm.Message{
			{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "", Type: "function"}}},
			{Role: "tool"},
		},
	}
	validateLLMRequest(req)
	if req.Messages[0].ToolCalls[0].ID != "" {
		t.Fatalf("无候选时不应编造 id: %q", req.Messages[0].ToolCalls[0].ID)
	}

	// 无 tool 消息的普通对话不受影响。
	req = &llm.Request{
		Model: "gpt-4o",
		Messages: []llm.Message{
			{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: callA, Type: "function"}}},
			{Role: "user"},
		},
	}
	validateLLMRequest(req)
	if req.Messages[0].ToolCalls[0].ID != callA {
		t.Fatalf("普通对话不应被改写: %q", req.Messages[0].ToolCalls[0].ID)
	}
}
