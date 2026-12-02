package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

// testSystemOneBatchSize 切片单测的固定批次大小：上限现在由渠道配置，
// 单测只需要一个确定值来验证切片与边界行为。
const testSystemOneBatchSize = 16

// TestSystemOneBatchesFor 守门「按渠道自己的上限切分」的边界：
// 0 / 负数表示该渠道不限批，必须整单一批（直接调 splitSystemOneQuestions 传 0 会除零 panic）；
// 上限 >= 整单时同样只有一批，且切分不能丢题、不能重复题。
func TestSystemOneBatchesFor(t *testing.T) {
	cases := []struct {
		name      string
		questions int
		limit     int
		want      int
	}{
		{name: "不限批", questions: 50, limit: 0, want: 1},
		{name: "负数按不限批", questions: 50, limit: -5, want: 1},
		{name: "上限大于整单", questions: 50, limit: 64, want: 1},
		{name: "恰好等于整单", questions: 16, limit: 16, want: 1},
		{name: "超一题", questions: 17, limit: 16, want: 2},
		{name: "常规切分", questions: 50, limit: 16, want: 4},
	}
	for _, c := range cases {
		batches := systemOneBatchesFor(makeQuestions(c.questions), c.limit)
		if len(batches) != c.want {
			t.Fatalf("%s: %d 题 / 上限 %d 切成 %d 批，want %d", c.name, c.questions, c.limit, len(batches), c.want)
		}
		total := 0
		for _, batch := range batches {
			total += len(batch)
		}
		if total != c.questions {
			t.Fatalf("%s: 批次内题目总数为 %d，want %d", c.name, total, c.questions)
		}
	}
}
func makeQuestions(n int) map[string]llm.SystemOneQuestion {
	qs := make(map[string]llm.SystemOneQuestion, n)
	for i := 0; i < n; i++ {
		qs[fmt.Sprintf("q%02d", i)] = llm.SystemOneQuestion{Type: "noul", Instructions: "judge"}
	}
	return qs
}

func TestSplitSystemOneQuestions(t *testing.T) {
	batches := splitSystemOneQuestions(makeQuestions(50), testSystemOneBatchSize)
	if len(batches) != 4 {
		t.Fatalf("50 questions should split into 4 batches, got %d", len(batches))
	}
	wantSizes := []int{16, 16, 16, 2}
	seen := make(map[string]int)
	for i, b := range batches {
		if len(b) != wantSizes[i] {
			t.Fatalf("batch %d size = %d, want %d", i, len(b), wantSizes[i])
		}
		for name := range b {
			seen[name]++
		}
	}
	if len(seen) != 50 {
		t.Fatalf("union of batches should have 50 questions, got %d", len(seen))
	}
	for name, count := range seen {
		if count != 1 {
			t.Fatalf("question %s appears %d times", name, count)
		}
	}
	// 切片确定性：第一批应为排序后的前 16 题（q00..q15）。
	if _, ok := batches[0]["q00"]; !ok {
		t.Fatalf("first batch should contain q00")
	}
	if _, ok := batches[0]["q15"]; !ok {
		t.Fatalf("first batch should contain q15")
	}
	if _, ok := batches[0]["q16"]; ok {
		t.Fatalf("first batch should not contain q16")
	}
}

func TestSplitSystemOneQuestionsBoundary(t *testing.T) {
	if got := splitSystemOneQuestions(makeQuestions(16), testSystemOneBatchSize); len(got) != 1 {
		t.Fatalf("16 questions should be 1 batch, got %d", len(got))
	}
	if got := splitSystemOneQuestions(makeQuestions(17), testSystemOneBatchSize); len(got) != 2 {
		t.Fatalf("17 questions should be 2 batches, got %d", len(got))
	}
	if got := splitSystemOneQuestions(makeQuestions(0), testSystemOneBatchSize); len(got) != 0 {
		t.Fatalf("0 questions should be 0 batches, got %d", len(got))
	}
}

func TestMergeSystemOneResponses(t *testing.T) {
	questions := makeQuestions(3)
	mkResp := func(names ...string) *llm.Response {
		answers := make(map[string]llm.SystemOneAnswer, len(names))
		for _, n := range names {
			answers[n] = llm.SystemOneAnswer{Type: "noul", Noul: ptrFloat(0.5)}
		}
		return &llm.Response{
			SystemOne: &llm.SystemOneResponse{Answers: answers},
			Usage:     &llm.Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
		}
	}

	merged, err := mergeSystemOneResponses("m", questions, []*llm.Response{mkResp("q00", "q01"), mkResp("q02")})
	if err != nil {
		t.Fatalf("merge failed: %v", err)
	}
	if len(merged.SystemOne.Answers) != 3 {
		t.Fatalf("merged answers = %d, want 3", len(merged.SystemOne.Answers))
	}
	if merged.Usage == nil || merged.Usage.PromptTokens != 20 || merged.Usage.TotalTokens != 22 {
		t.Fatalf("merged usage wrong: %+v", merged.Usage)
	}

	// 缺题必须报错。
	if _, err := mergeSystemOneResponses("m", questions, []*llm.Response{mkResp("q00")}); err == nil {
		t.Fatalf("merge with missing answers should fail")
	}
	// 重复题必须报错。
	if _, err := mergeSystemOneResponses("m", questions, []*llm.Response{mkResp("q00", "q01"), mkResp("q01", "q02")}); err == nil {
		t.Fatalf("merge with duplicate answers should fail")
	}
}

func TestEstimateSystemOneInputTokens(t *testing.T) {
	req := &llm.Request{
		Model: "jev-latest",
		SystemOne: &llm.SystemOneRequest{
			State:     "The quick brown fox jumps over the lazy dog.",
			Questions: makeQuestions(2),
		},
	}
	if n := estimateSystemOneInputTokens(req); n <= 0 {
		t.Fatalf("estimated tokens should be > 0, got %d", n)
	}
	if n := estimateSystemOneInputTokens(nil); n != 0 {
		t.Fatalf("nil request should estimate 0, got %d", n)
	}
	if n := estimateSystemOneInputTokens(&llm.Request{}); n != 0 {
		t.Fatalf("request without systemone should estimate 0, got %d", n)
	}
}

// TestNewSystemOneBatchRequestPinsChannel 守门分批子请求必须沿用整单锁定的渠道：
// 分批不参与渠道级故障转移，pinChannelID 一旦丢在构造里就会退回「每批自己选路」，
// 同一请求的答案可能来自不同决策模型；同时单元素迭代器不能推进 RoundRobin 全局计数。
func TestNewSystemOneBatchRequestPinsChannel(t *testing.T) {
	group := dbmodel.Group{
		Mode: dbmodel.GroupModeRoundRobin,
		Items: []dbmodel.GroupItem{
			{ChannelID: 42, ModelName: "jev-a"},
			{ChannelID: 42, ModelName: "jev-b"},
			{ChannelID: 99, ModelName: "jev-c"},
		},
	}
	parent := &relayRequest{
		llmRequest: &llm.Request{
			Model:     "jev-latest",
			SystemOne: &llm.SystemOneRequest{State: "state-from-client", Questions: makeQuestions(2)},
		},
		apiKeyID:     7,
		requestModel: "jev-latest",
		group:        group,
	}

	target := dbmodel.GroupItem{ChannelID: 42, ModelName: "jev-b"}
	sub := parent.newSystemOneBatchRequest(makeQuestions(1), target)

	if sub.pinChannelID != 42 {
		t.Fatalf("子请求 pinChannelID = %d, want 42", sub.pinChannelID)
	}
	if !sub.suppressResponse {
		t.Fatal("分批子请求必须 suppressResponse，不能把单批响应直接写给客户端")
	}
	if sub.llmRequest.SystemOne.State != "state-from-client" {
		t.Fatalf("子请求应沿用父请求 state，got %q", sub.llmRequest.SystemOne.State)
	}
	if len(sub.llmRequest.SystemOne.Questions) != 1 {
		t.Fatalf("子请求题目数 = %d, want 1", len(sub.llmRequest.SystemOne.Questions))
	}
	if sub.metrics == parent.metrics {
		t.Fatal("每批必须使用独立 Metrics，否则日志与用量会互相覆盖")
	}
	if sub.iter.Len() != 1 || !sub.iter.Next() || sub.iter.Item() != target {
		t.Fatalf("子请求迭代器应精确收敛到单个目标项 %+v，got len=%d", target, sub.iter.Len())
	}
}

// TestPinnedSingleBatchRequestHitsPinnedChannel 守门「单批直发」的迭代器与指标隔离：
// 1. 必须使用单元素新迭代器精确命中目标项（不复用已被父循环消费的迭代器，也不拨动轮询计数）；
// 2. 必须使用独立 RelayMetrics，避免多个直发渠道失败切换时耗时与 ParamOverride 串台。
func TestPinnedSingleBatchRequestHitsPinnedChannel(t *testing.T) {
	group := dbmodel.Group{
		Mode: dbmodel.GroupModeRoundRobin,
		Items: []dbmodel.GroupItem{
			{ChannelID: 11, ModelName: "m1"},
			{ChannelID: 22, ModelName: "m2"},
		},
	}
	parent := &relayRequest{
		group:        group,
		requestModel: "jev-latest",
		metrics:      NewRelayMetrics(1, "jev-latest", nil),
		iter:         balancer.NewIterator(group, 0, "jev-latest"),
	}

	// 模拟 handleSystemOneBatched 的父循环：先消费一个候选，准备锁定它
	if !parent.iter.Next() {
		t.Fatal("父迭代器应有候选渠道")
	}
	pinnedItem := parent.iter.Item()

	// 记录构造子请求前的轮询基准：连续构造多个单批/分批子请求都不应推进 RoundRobin 计数器
	before := balancer.NewIterator(group, 0, "jev-latest")
	before.Next()
	beforeFirst := before.Item().ChannelID

	sub := parent.newPinnedSingleBatchRequest(pinnedItem)
	if sub.pinChannelID != pinnedItem.ChannelID {
		t.Fatalf("直发请求 pinChannelID = %d, want %d", sub.pinChannelID, pinnedItem.ChannelID)
	}
	if sub.iter == parent.iter {
		t.Fatal("直发请求必须使用新迭代器，不能复用已被父循环消费的迭代器")
	}
	if sub.metrics == parent.metrics {
		t.Fatal("直发请求必须使用独立 Metrics，避免切换渠道时状态串台")
	}

	// 验证下一次轮询刚好轮到另一个渠道（说明 sub 构造未拨动轮询计数器）
	after := balancer.NewIterator(group, 0, "jev-latest")
	after.Next()
	if after.Item().ChannelID == beforeFirst {
		t.Fatalf("子请求构造不应推进全局轮询计数器：before=%d after=%d", beforeFirst, after.Item().ChannelID)
	}

	// 与 executeRelay 的遍历 + pin 过滤口径保持一致
	tried := 0
	for sub.iter.Next() {
		if sub.iter.Item() != pinnedItem {
			t.Fatalf("直发迭代器应只包含锁定项 %+v，got %+v", pinnedItem, sub.iter.Item())
		}
		tried++
	}
	if tried != 1 {
		t.Fatalf("锁定渠道 %d 被尝试 %d 次，want 1", pinnedItem.ChannelID, tried)
	}
}

// TestFailureClaimOnlyFirstAttempt 守门「一次客户端请求最多累计一次失败」：
// 分批请求的多个批次并发失败时，只有最先 claim 的那一批会把失败计入熔断与
// Key 自动禁用，否则一次请求就能把健康 Key 顶到 AutoBanKeyFailures 阈值。
func TestFailureClaimOnlyFirstAttempt(t *testing.T) {
	claim := &failureClaim{}

	if !claim.claim() {
		t.Fatal("第一次失败必须记账")
	}
	for i := 0; i < 3; i++ {
		if claim.claim() {
			t.Fatalf("第 %d 次后续失败不应再记账", i+2)
		}
	}

	// 没有闸门的普通请求每次尝试都要记账
	plain := &relayAttempt{relayRequest: &relayRequest{}}
	if !plain.accountFailure() {
		t.Fatal("未设置闸门时必须照常记账")
	}
	if !plain.accountFailure() {
		t.Fatal("未设置闸门时第二次仍必须记账")
	}
}

// TestSystemOneBatchMaxAttemptsFor 验证单批重试次数计算：
// 单 Key 或未启用多 Key 重试时默认 3 次；启用多 Key 重试且有多个可用 Key 时外层收敛为 1 次，避免乘法叠加。
func TestSystemOneBatchMaxAttemptsFor(t *testing.T) {
	singleKey := &dbmodel.Channel{
		EnableMultiKeyRetry: true,
		RetryCount:          3,
		Keys:                []dbmodel.ChannelKey{{ID: 1, Enabled: true, ChannelKey: "k1"}},
	}
	if got := systemOneBatchMaxAttemptsFor(singleKey); got != systemOneBatchMaxAttempts {
		t.Fatalf("单 Key 渠道应返回 %d，got %d", systemOneBatchMaxAttempts, got)
	}

	multiKeyDisabled := &dbmodel.Channel{
		EnableMultiKeyRetry: false,
		RetryCount:          3,
		Keys: []dbmodel.ChannelKey{
			{ID: 1, Enabled: true, ChannelKey: "k1"},
			{ID: 2, Enabled: true, ChannelKey: "k2"},
		},
	}
	if got := systemOneBatchMaxAttemptsFor(multiKeyDisabled); got != systemOneBatchMaxAttempts {
		t.Fatalf("未开启多 Key 重试应返回 %d，got %d", systemOneBatchMaxAttempts, got)
	}

	multiKeyEnabled := &dbmodel.Channel{
		EnableMultiKeyRetry: true,
		RetryCount:          2,
		Keys: []dbmodel.ChannelKey{
			{ID: 1, Enabled: true, ChannelKey: "k1"},
			{ID: 2, Enabled: true, ChannelKey: "k2"},
		},
	}
	if got := systemOneBatchMaxAttemptsFor(multiKeyEnabled); got != 1 {
		t.Fatalf("开启多 Key 重试且多可用 Key 时外层应收敛为 1，got %d", got)
	}
}

// TestIsRetryableSystemOneBatchError 验证可重试错误判定：
// 400/401/403/404 与 context.Canceled 不重试，408/429/5xx 与网络错误允许重试。
func TestIsRetryableSystemOneBatchError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "客户端取消", err: fmt.Errorf("wrap: %w", context.Canceled), want: false},
		{name: "400参数错", err: &httpclient.Error{StatusCode: http.StatusBadRequest}, want: false},
		{name: "401鉴权失败", err: fmt.Errorf("wrap: %w", &httpclient.Error{StatusCode: http.StatusUnauthorized}), want: false},
		{name: "404路径不存在", err: &httpclient.Error{StatusCode: http.StatusNotFound}, want: false},
		{name: "408请求超时", err: &httpclient.Error{StatusCode: http.StatusRequestTimeout}, want: true},
		{name: "429限流", err: &httpclient.Error{StatusCode: http.StatusTooManyRequests}, want: true},
		{name: "502网关错误", err: &httpclient.Error{StatusCode: http.StatusBadGateway}, want: true},
		{name: "普通网络错误", err: errors.New("connection reset by peer"), want: true},
	}
	for _, tc := range cases {
		if got := isRetryableSystemOneBatchError(tc.err); got != tc.want {
			t.Fatalf("%s: isRetryable=%v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestRunSystemOneBatchesRetrySuccess 验证偶发故障时单批最多重试 3 次并在成功后整单放行。
func TestRunSystemOneBatchesRetrySuccess(t *testing.T) {
	batches := splitSystemOneQuestions(makeQuestions(4), 1)
	var batch1Attempts atomic.Int32

	resps, _, err := runSystemOneBatches(context.Background(), batches, 3, func(idx int, qs map[string]llm.SystemOneQuestion) (*llm.Response, bool, error) {
		if idx == 1 {
			n := batch1Attempts.Add(1)
			if n < 3 {
				return nil, false, &httpclient.Error{StatusCode: http.StatusBadGateway}
			}
		}
		answers := make(map[string]llm.SystemOneAnswer, len(qs))
		for name := range qs {
			answers[name] = llm.SystemOneAnswer{Type: "noul", Noul: ptrFloat(0.8)}
		}
		return &llm.Response{SystemOne: &llm.SystemOneResponse{Answers: answers}}, false, nil
	})
	if err != nil {
		t.Fatalf("第 3 次重试成功时整单应成功，got err: %v", err)
	}
	if len(resps) != 4 {
		t.Fatalf("应返回 4 批响应，got %d", len(resps))
	}
	if got := batch1Attempts.Load(); got != 3 {
		t.Fatalf("批次 1 应尝试 3 次，got %d", got)
	}
}

// TestRunSystemOneBatchesFailFastAndNonRetryable 验证：
// 1. 遇到 401 硬错不重试，立刻触发早停，跳过排队中的后续批次；
// 2. 遇到 502 可重试错误连续失败 3 次后返回错误。
func TestRunSystemOneBatchesFailFastAndNonRetryable(t *testing.T) {
	// 场景 1：硬错 401 不重试且触发早停
	batches := splitSystemOneQuestions(makeQuestions(20), 1)
	var totalCalls atomic.Int32
	gate := make(chan struct{})
	var firstStarted atomic.Bool

	_, _, err := runSystemOneBatches(context.Background(), batches, 3, func(idx int, _ map[string]llm.SystemOneQuestion) (*llm.Response, bool, error) {
		totalCalls.Add(1)
		// 让首批先返回 401 触发早停，再放行占住并发槽位的其他在途批次，验证排队批次会被跳过
		if firstStarted.CompareAndSwap(false, true) {
			defer close(gate)
			return nil, false, &httpclient.Error{StatusCode: http.StatusUnauthorized}
		}
		<-gate
		return &llm.Response{SystemOne: &llm.SystemOneResponse{}}, false, nil
	})
	if err == nil {
		t.Fatal("401 硬错必须返回失败")
	}
	// 并发上限为 4，首批秒败触发早停后，实际发出批次应远少于 20（最多只有已在途的 4 个）
	if got := totalCalls.Load(); got > systemOneBatchConcurrency {
		t.Fatalf("早停未生效：期望最多执行 %d 次在途调用，实际 %d 次", systemOneBatchConcurrency, got)
	}

	// 场景 2：可重试错误连续失败 3 次后耗尽退出
	var retryCount atomic.Int32
	_, _, err = runSystemOneBatches(context.Background(), splitSystemOneQuestions(makeQuestions(1), 1), 3, func(int, map[string]llm.SystemOneQuestion) (*llm.Response, bool, error) {
		retryCount.Add(1)
		return nil, false, &httpclient.Error{StatusCode: http.StatusBadGateway}
	})
	if err == nil {
		t.Fatal("连续 3 次 502 应返回失败")
	}
	if got := retryCount.Load(); got != 3 {
		t.Fatalf("可重试错误应尝试满 3 次，got %d", got)
	}
}

// TestAttemptPreservesHTTPClientErrorChain 守门 attempt() 必须通过 %w 保留上游 *httpclient.Error 错误链：
// 否则 sendRequest 包装的 401/400/404 状态码会在 attempt() 处被 %v 截断，
// 导致分批逻辑里的 isRetryableSystemOneBatchError 永远判为可重试，对着 4xx 白跑 3 次。
func TestAttemptPreservesHTTPClientErrorChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer srv.Close()

	outAdapter, err := getOutbound(dbmodel.OutboundTypeSystemOne, srv.URL, "bad-key")
	if err != nil {
		t.Fatalf("getOutbound 失败: %v", err)
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)

	llmReq := &llm.Request{
		Model:       "decision-test",
		RequestType: llm.RequestTypeSystemOne,
		APIFormat:   llm.APIFormatTypeSafeSystemOne,
		SystemOne: &llm.SystemOneRequest{
			State:     "1+1=2",
			Questions: makeQuestions(1),
		},
	}
	group := dbmodel.Group{
		ID:    999,
		Name:  "test-group",
		Mode:  dbmodel.GroupModeFailover,
		Items: []dbmodel.GroupItem{{ChannelID: 999, ModelName: "decision-test"}},
	}
	iter := balancer.NewIterator(group, 0, "decision-test")
	if !iter.Next() {
		t.Fatal("迭代器必须至少有一个候选渠道")
	}
	ra := &relayAttempt{
		relayRequest: &relayRequest{
			c:                c,
			inboundType:      InboundTypeSystemOne,
			inAdapter:        getInbound(InboundTypeSystemOne),
			llmRequest:       llmReq,
			metrics:          NewRelayMetrics(0, "decision-test", llmReq),
			requestModel:     "decision-test",
			group:            group,
			iter:             iter,
			suppressResponse: true,
			// 预先占用失败闸门，避免单测污染全局熔断与统计状态
			failureClaim: &failureClaim{used: true},
		},
		outAdapter: outAdapter,
		channel: &dbmodel.Channel{
			ID:       999,
			Name:     "test-systemone",
			Type:     dbmodel.OutboundTypeSystemOne,
			BaseUrls: []dbmodel.BaseUrl{{URL: srv.URL}},
		},
		usedKey: dbmodel.ChannelKey{ID: 999, Enabled: true, ChannelKey: "bad-key"},
	}

	res := ra.attempt()
	if res.Success || res.Err == nil {
		t.Fatalf("期望上游 401 返回失败结果，got %+v", res)
	}
	var hcErr *httpclient.Error
	if !errors.As(res.Err, &hcErr) {
		t.Fatalf("attempt() 必须保留 *httpclient.Error 错误链，got err: %v", res.Err)
	}
	if hcErr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望解出状态码 401，got %d", hcErr.StatusCode)
	}
	if isRetryableSystemOneBatchError(res.Err) {
		t.Fatalf("经过 attempt() 包装的 401 错误不应判定为可重试，got err: %v", res.Err)
	}
}

func ptrFloat(v float64) *float64 { return &v }
