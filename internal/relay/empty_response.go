package relay

import "github.com/looplj/axonhub/llm"

// hasStreamResponseContent 判断统一流式响应中是否已经包含对客户端有意义的内容。
// 注意：仅 role、空 choices、usage、finish_reason 等元数据不算有效回复。
func hasStreamResponseContent(resp *llm.Response) bool {
	if resp == nil {
		return false
	}

	for _, choice := range resp.Choices {
		if hasMessageContent(choice.Message) || hasMessageContent(choice.Delta) {
			return true
		}
	}

	return false
}

// hasMessageContent 判断消息体是否包含可交付给客户端的有效内容。
func hasMessageContent(msg *llm.Message) bool {
	if msg == nil {
		return false
	}

	if msg.Content.Content != nil && *msg.Content.Content != "" {
		return true
	}
	if len(msg.Content.MultipleContent) > 0 {
		return true
	}
	if len(msg.ToolCalls) > 0 {
		return true
	}
	if msg.ReasoningContent != nil && *msg.ReasoningContent != "" {
		return true
	}
	// 部分上游使用 reasoning 字段传递增量推理文本。
	// 若不把它视为有效内容，流式循环会把前面的推理事件全部缓存，
	// 等普通 content 到来后一次性写出，表现为首段文字突然成批出现。
	if msg.Reasoning != nil && *msg.Reasoning != "" {
		return true
	}
	if msg.Refusal != "" {
		return true
	}

	return false
}
