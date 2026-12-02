package relay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dbmodel "github.com/bestruirui/octopus/internal/model"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

func systemOneTestRequest(model string) *llm.Request {
	return &llm.Request{
		Model:       model,
		RequestType: llm.RequestTypeSystemOne,
		SystemOne: &llm.SystemOneRequest{
			State: "1+78=79",
			Questions: map[string]llm.SystemOneQuestion{
				"is_correct": {Type: "noul", Instructions: "Decide whether the equation is correct."},
			},
		},
	}
}

// 标准 System One 上游（Jev 形态）：验证出站 URL、请求体与 usage 回填。
func TestSystemOneOutboundAgainstMockUpstream(t *testing.T) {
	var gotPath string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-latest","answers":{"is_correct":{"type":"noul","noul":0.98,"confidence":0.98}},"usage":{"input_tokens":42,"output_tokens":0}}`))
	}))
	defer srv.Close()

	out, err := getOutbound(dbmodel.OutboundTypeSystemOne, srv.URL, "test-key")
	if err != nil {
		t.Fatalf("getOutbound: %v", err)
	}
	hcReq, err := out.TransformRequest(context.Background(), systemOneTestRequest("jev-latest"))
	if err != nil {
		t.Fatalf("TransformRequest: %v", err)
	}
	if !strings.HasSuffix(hcReq.URL, "/systemone") {
		t.Fatalf("outbound URL should end with /systemone, got %s", hcReq.URL)
	}

	resp, err := http.Post(hcReq.URL, "application/json", strings.NewReader(string(hcReq.Body)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	_ = gotPath

	llmResp, err := out.TransformResponse(context.Background(), &httpclient.Response{StatusCode: resp.StatusCode, Body: body})
	if err != nil {
		t.Fatalf("TransformResponse: %v", err)
	}
	if llmResp.SystemOne == nil || llmResp.SystemOne.Answers["is_correct"].Noul == nil {
		t.Fatalf("answers missing: %+v", llmResp.SystemOne)
	}
	if *llmResp.SystemOne.Answers["is_correct"].Noul != 0.98 {
		t.Fatalf("noul = %v, want 0.98", *llmResp.SystemOne.Answers["is_correct"].Noul)
	}
	if llmResp.Usage == nil || llmResp.Usage.PromptTokens != 42 {
		t.Fatalf("usage not mapped: %+v", llmResp.Usage)
	}

	var wire struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(gotBody, &wire); err != nil || wire.Model != "jev-latest" {
		t.Fatalf("wire request body wrong: %s", gotBody)
	}
}

// Cloudflare Workers AI 上游：验证 /run/{model} 路由、信封拆包与 body 内 model 选择器。
func TestCloudflareOutboundAgainstMockUpstream(t *testing.T) {
	var gotPath string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"result":{"model":"@cf/cloudflare/clef-flash","answers":{"is_correct":{"type":"noul","noul":0.87,"confidence":0.87}},"usage":{"input_tokens":35,"output_tokens":0}},"errors":[],"messages":[]}`))
	}))
	defer srv.Close()

	out, err := getOutbound(dbmodel.OutboundTypeCloudflareWorkersAI, srv.URL+"/client/v4/accounts/ACC123/ai", "cf-token")
	if err != nil {
		t.Fatalf("getOutbound: %v", err)
	}
	hcReq, err := out.TransformRequest(context.Background(), systemOneTestRequest("@cf/cloudflare/clef-flash"))
	if err != nil {
		t.Fatalf("TransformRequest: %v", err)
	}

	resp, err := http.Post(hcReq.URL, "application/json", strings.NewReader(string(hcReq.Body)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if want := "/client/v4/accounts/ACC123/ai/run/@cf/cloudflare/clef-flash"; gotPath != want {
		t.Fatalf("CF path = %s, want %s", gotPath, want)
	}
	var wire struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(gotBody, &wire); err != nil {
		t.Fatalf("unmarshal wire body: %v", err)
	}
	if wire.Model != "clef-flash" {
		t.Fatalf("CF body model selector = %q, want %q", wire.Model, "clef-flash")
	}

	llmResp, err := out.TransformResponse(context.Background(), &httpclient.Response{StatusCode: resp.StatusCode, Body: body})
	if err != nil {
		t.Fatalf("TransformResponse: %v", err)
	}
	if llmResp.SystemOne == nil || llmResp.SystemOne.Answers["is_correct"].Noul == nil ||
		*llmResp.SystemOne.Answers["is_correct"].Noul != 0.87 {
		t.Fatalf("CF answers wrong after unwrap: %+v", llmResp.SystemOne)
	}
	if llmResp.Usage == nil || llmResp.Usage.PromptTokens != 35 {
		t.Fatalf("CF usage not mapped: %+v", llmResp.Usage)
	}
}

// 入站：客户端 System One 请求应被解析为统一请求，且流式请求被拒绝。
func TestSystemOneInboundParse(t *testing.T) {
	in := getInbound(InboundTypeSystemOne)
	if in == nil {
		t.Fatal("systemone inbound not registered")
	}
	body := []byte(`{"model":"jev-latest","state":"hello","questions":{"q1":{"type":"choice","instructions":"pick one"}}}`)
	llmReq, err := in.TransformRequest(context.Background(), &httpclient.Request{Method: "POST", Body: body})
	if err != nil {
		t.Fatalf("TransformRequest: %v", err)
	}
	if llmReq.SystemOne == nil || len(llmReq.SystemOne.Questions) != 1 {
		t.Fatalf("parsed request wrong: %+v", llmReq.SystemOne)
	}
	if llmReq.RequestType != llm.RequestTypeSystemOne {
		t.Fatalf("request type = %s, want %s", llmReq.RequestType, llm.RequestTypeSystemOne)
	}

	// 流式请求必须在入站就被拒绝：System One 是单次前向，没有流式响应格式。
	streamBody := []byte(`{"model":"jev-latest","stream":true,"state":"hello","questions":{"q1":{"type":"noul","instructions":"judge"}}}`)
	if _, err := in.TransformRequest(context.Background(), &httpclient.Request{Method: "POST", Body: streamBody}); err == nil {
		t.Fatal("stream=true 的决策请求应被入站拒绝")
	}
}

// TestSystemOneEndpointPathOverride 守门渠道级端点路径覆盖：
// 接非标准挂载点的上游（如 AutoTrust 的 /v1/decide）时，出站必须打覆盖后的路径，
// 而不是库默认的 /systemone。
func TestSystemOneEndpointPathOverride(t *testing.T) {
	out, err := getOutboundWithEndpoint(dbmodel.OutboundTypeSystemOne, "https://example.com", "k", "/v1/decide")
	if err != nil {
		t.Fatalf("getOutboundWithEndpoint: %v", err)
	}
	hcReq, err := out.TransformRequest(context.Background(), systemOneTestRequest("decision-v1"))
	if err != nil {
		t.Fatalf("TransformRequest: %v", err)
	}
	if !strings.HasSuffix(hcReq.URL, "/v1/decide") {
		t.Fatalf("覆盖路径未生效，出站 URL = %s", hcReq.URL)
	}

	// 未填覆盖路径时必须回到库默认的 /systemone，避免空值把路径变成根路径。
	def, err := getOutboundWithEndpoint(dbmodel.OutboundTypeSystemOne, "https://example.com", "k", "")
	if err != nil {
		t.Fatalf("getOutboundWithEndpoint(default): %v", err)
	}
	defReq, err := def.TransformRequest(context.Background(), systemOneTestRequest("jev-latest"))
	if err != nil {
		t.Fatalf("TransformRequest(default): %v", err)
	}
	if !strings.HasSuffix(defReq.URL, "/systemone") {
		t.Fatalf("默认路径应为 /systemone，实际 = %s", defReq.URL)
	}
}

// TestSystemOneEndpointPathDedupVersion 守门「覆盖路径与 baseURL 的 /v1 重复」这个坑：
// 预设的 baseURL 末尾本来就带 /v1，用户照界面提示填 /v1/decide 时，
// 出站必须打 https://host/v1/decide，而不是 https://host/v1/v1/decide。
func TestSystemOneEndpointPathDedupVersion(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		path    string
		want    string
	}{
		{name: "重复的 /v1 被剥掉", baseURL: "https://example.com/v1", path: "/v1/decide", want: "https://example.com/v1/decide"},
		{name: "baseURL 带尾斜杠也能剥", baseURL: "https://example.com/v1/", path: "/v1/decide", want: "https://example.com/v1/decide"},
		{name: "只写 /decide 时原样拼接", baseURL: "https://example.com/v1", path: "/decide", want: "https://example.com/v1/decide"},
		{name: "就是想打 /v1 本身时保持原样", baseURL: "https://example.com/v1", path: "/v1", want: "https://example.com/v1/v1"},
		{name: "别的版本名不受影响", baseURL: "https://example.com/v1", path: "/v1beta/decide", want: "https://example.com/v1/v1beta/decide"},
		{name: "baseURL 没版本段时不动", baseURL: "https://example.com", path: "/v1/decide", want: "https://example.com/v1/decide"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := getOutboundWithEndpoint(dbmodel.OutboundTypeSystemOne, tc.baseURL, "k", tc.path)
			if err != nil {
				t.Fatalf("getOutboundWithEndpoint: %v", err)
			}
			hcReq, err := out.TransformRequest(context.Background(), systemOneTestRequest("decision-v1"))
			if err != nil {
				t.Fatalf("TransformRequest: %v", err)
			}
			if hcReq.URL != tc.want {
				t.Fatalf("出站 URL = %s, want %s", hcReq.URL, tc.want)
			}
		})
	}
}
