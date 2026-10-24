package relay

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/streams"
)

// 哨兵之后的上游数据不得到达客户端，流在哨兵处即结束且不报错。
func TestDoneSentinelCutsStream(t *testing.T) {
	ctx := context.Background()
	content := "hello"
	stream := true
	llmReq := &llm.Request{
		Model:  "gpt-4o",
		Stream: &stream,
		Messages: []llm.Message{
			{Role: "user", Content: llm.MessageContent{Content: &content}},
		},
	}
	out, err := getOutbound(dbmodel.OutboundTypeOpenAIChat, "https://api.openai.com", "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	hcReq, err := out.TransformRequest(ctx, llmReq)
	if err != nil {
		t.Fatal(err)
	}

	rawEvents := []*httpclient.StreamEvent{
		{Data: []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"finish_reason":null}]}`)},
		{Data: []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)},
		{Data: []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":7,"total_tokens":49}}`)},
		{Data: []byte("[DONE]")},
		// 哨兵后的数据：模拟上游连接未关闭、仍有事件到达
		{Data: []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"AFTER-DONE"}}]}`)},
	}
	outStream, err := out.TransformStream(ctx, hcReq, streams.SliceStream(rawEvents))
	if err != nil {
		t.Fatalf("outbound TransformStream: %v", err)
	}
	terminated := &doneSentinelCutStream{source: outStream}
	in := getInbound(InboundTypeOpenAIChat)
	inStream, err := in.TransformStream(ctx, terminated)
	if err != nil {
		t.Fatalf("inbound TransformStream: %v", err)
	}

	var got []string
	for inStream.Next() {
		got = append(got, string(inStream.Current().Data))
	}
	if err := inStream.Err(); err != nil {
		t.Fatalf("stream err: %v", err)
	}
	if len(got) == 0 || got[len(got)-1] != "[DONE]" {
		t.Fatalf("last client event = %v, want [DONE]", got)
	}
	for _, ev := range got {
		if strings.Contains(ev, "AFTER-DONE") {
			t.Fatalf("event after [DONE] leaked to client: %s", ev)
		}
	}
}

// doneWatchWriter 在写出 [DONE] 帧后取消请求上下文，模拟客户端 SDK
// 读到哨兵即拆除连接的行为。
type doneWatchWriter struct {
	gin.ResponseWriter
	onDone func()
}

func (w *doneWatchWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	if bytes.Contains(b, []byte("[DONE]")) {
		w.onDone()
	}
	return n, err
}

func (w *doneWatchWriter) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	if strings.Contains(s, "[DONE]") {
		w.onDone()
	}
	return n, err
}

// 上游在 [DONE] 后长时间不关流（EOF 迟迟不到），且客户端在收到 [DONE] 后
// 立即断开：流式转发仍必须在哨兵处完成收尾并记录 usage，而不是等 EOF。
func TestStreamFinalizesAtDoneSentinelBeforeUpstreamEOF(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for _, ev := range []string{
			`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"finish_reason":null}]}` + "\n\n",
			`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":42,"completion_tokens":7,"total_tokens":49}}` + "\n\n",
			"data: [DONE]\n\n",
		} {
			_, _ = w.Write([]byte(ev))
			flusher.Flush()
		}
		// 模拟 reseller 链路：哨兵已发，但连接迟迟不结束（EOF 挂起）
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer upstream.Close()

	out, err := getOutbound(dbmodel.OutboundTypeOpenAIChat, upstream.URL, "sk-test")
	if err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	reqCtx, cancel := context.WithCancel(context.Background())
	var cancelOnce sync.Once
	start := time.Now()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
	c.Request = c.Request.WithContext(reqCtx)
	c.Writer = &doneWatchWriter{ResponseWriter: c.Writer, onDone: func() {
		cancelOnce.Do(func() {
			t.Logf("[DONE] frame written to client at +%v", time.Since(start))
			cancel()
		})
	}}

	content := "hello"
	stream := true
	llmReq := &llm.Request{
		Model:  "gpt-4o",
		Stream: &stream,
		Messages: []llm.Message{
			{Role: "user", Content: llm.MessageContent{Content: &content}},
		},
	}
	metrics := NewRelayMetrics(0, "gpt-4o", nil)
	ra := &relayAttempt{
		relayRequest: &relayRequest{
			c:          c,
			inAdapter:  getInbound(InboundTypeOpenAIChat),
			llmRequest: llmReq,
			metrics:    metrics,
		},
		outAdapter: out,
		channel:    &dbmodel.Channel{},
	}
	hcReq, err := out.TransformRequest(reqCtx, llmReq)
	if err != nil {
		t.Fatal(err)
	}

	err = ra.handleStreamResponse(reqCtx, hcReq)
	elapsed := time.Since(start)
	t.Logf("handleStreamResponse returned at +%v (err=%v)", elapsed, err)
	if err != nil {
		t.Fatalf("handleStreamResponse: %v", err)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("stream finalized after %v, expected immediate finalization at [DONE] (upstream EOF pending)", elapsed)
	}
	if metrics.LLMResponse == nil || metrics.LLMResponse.Usage == nil ||
		metrics.LLMResponse.Usage.PromptTokens != 42 || metrics.LLMResponse.Usage.CompletionTokens != 7 {
		t.Fatalf("usage not recorded at [DONE]: %+v", metrics.LLMResponse)
	}
	if !strings.Contains(recorder.Body.String(), "[DONE]") {
		t.Fatal("client did not receive [DONE] frame")
	}
}
