package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay/balancer"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/utils/log"
	"github.com/bestruirui/octopus/internal/utils/tokenizer"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
)

// System One 决策请求的分批切片。
//
// 各平台单次请求的题目上限不一致（Intern-Decision 16 题、阿里云 decision-model 16 题、
// Cloudflare Clef 64 题、Jev / Snap 未见公开硬上限）。上限既不能写死成 16（上限更大的平台
// 会被白切批：state 重复计费、延迟叠加），也不能一概不分批（上限小的平台直接 400）。
// 因此上限按渠道配置（Channel.DecisionBatchSize，0 = 不分批），并且分组规则只作用于请求：
//  1. 整单先按分组规则取一个决策渠道（`relay.Handler` 判定「组内存在吃不完整单的渠道」才进本文件）；
//  2. 切分与并发都在这个渠道内部完成，切多大看**该渠道自己的**上限（0 或超过整单即整单一批）；
//  3. 该渠道的批次全部失败时，整单换下一个渠道，并按新渠道的上限重新切分。
// 绝不允许「同一请求的各批落在不同渠道」——同一份 state 的答案必须来自同一个决策模型；
// 也绝不用组内最小值去切一个本可以整单直发的大上限渠道（state 重复计费、延迟叠加）。
//
// 实现方式：每批构造独立的子 relayRequest（独立迭代器、独立 Metrics、
// suppressResponse=true），走现有 executeRelay 完成选路/重试/多 Key/熔断，
// 成功后从子 Metrics 里取回统一响应；单个渠道内全部批次成功后按题名合并 answers、
// 汇总 usage，一次性写回客户端。任一批失败则该渠道整单失败（与 relay 现有
// 全有全无语义一致），不返回半成品。每批独立写一条 relay 日志，整单用量为各批之和。

// minDecisionBatchLimit 返回分组内所有「启用中的决策渠道」配置的最小正数单批上限，
// 0 表示组内没有任何渠道限制题数（全都不限批）。
//
// 它只用来回答「这单能不能自由路由」：只要组内存在一个吃不完整单的渠道（上限 < 题数），
// 直发就可能落到它身上吃 400，而 400 会计入 `AutoBanKeyFailures` 的失败次数，
// 把一把健康的 Key 算成故障。所以判定结果决定「要不要整单锁定」，不决定切批大小
// （切批大小跟着锁定渠道自己的上限走，见 handleSystemOneBatched 里的 systemOneBatchesFor）。
func minDecisionBatchLimit(ctx context.Context, group dbmodel.Group) int {
	limit := 0
	for _, item := range group.Items {
		channel, err := op.ChannelGet(item.ChannelID, ctx)
		if err != nil {
			// 渠道可能刚被删除，跳过即可：选路阶段本来也会跳过不存在的渠道。
			continue
		}
		if !channel.Enabled || !dbmodel.IsDecisionChannelType(channel.Type) {
			continue
		}
		batchSize := channel.DecisionBatchSize
		if batchSize <= 0 {
			continue
		}
		if limit == 0 || batchSize < limit {
			limit = batchSize
		}
	}
	return limit
}

// systemOneBatchConcurrency 批次间并发上限，避免大题单瞬间打满上游。
const systemOneBatchConcurrency = 4

// systemOneBatchMaxAttempts 单个批次在当前渠道内的默认最大尝试次数（含首次 + 2 次重试）。
// 用于应对偶发网络抖动或临时 5xx/429，避免大题单前几批白跑、整单被迫切去备用渠道。
const systemOneBatchMaxAttempts = 3

// systemOneBatchMaxAttemptsFor 计算当前渠道单个批次允许的外层最大尝试次数：
//   - 若渠道已启用多 Key 重试且实际有多个候选 Key，executeRelay 内部本身就会跨 Key 重试，
//     外层固定为 1 次，避免与多 Key 重试乘法叠加（如 3×3=9 次）拉长超时；
//   - 否则（单 Key 渠道或未开启多 Key 重试）允许最多尝试 systemOneBatchMaxAttempts 次。
func systemOneBatchMaxAttemptsFor(channel *dbmodel.Channel) int {
	if channel != nil && channel.EnableMultiKeyRetry && channel.RetryCount > 1 && len(channel.GetCandidateKeys()) > 1 {
		return 1
	}
	return systemOneBatchMaxAttempts
}

// isRetryableSystemOneBatchError 判断单批失败是否值得在当前渠道原地重试：
//   - 客户端主动取消（context.Canceled）不重试；
//   - 上游明确返回的 4xx（除 408 请求超时、429 限流外，如 400/401/403/404）属于确定性失败，
//     原地重发不会成功，不白等重试，直接放弃并切下一个渠道；
//   - 408/429/5xx 及网络层错误（连接中断、超时等）允许重试。
func isRetryableSystemOneBatchError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var hcErr *httpclient.Error
	if errors.As(err, &hcErr) {
		code := hcErr.StatusCode
		if code >= http.StatusBadRequest && code < http.StatusInternalServerError {
			return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests
		}
	}
	return true
}

// splitSystemOneQuestions 把题目按题名排序后切成每批至多 batchSize 题的子集。
// 排序保证切片结果确定，便于复现与排障。
func splitSystemOneQuestions(questions map[string]llm.SystemOneQuestion, batchSize int) []map[string]llm.SystemOneQuestion {
	names := make([]string, 0, len(questions))
	for name := range questions {
		names = append(names, name)
	}
	sort.Strings(names)

	batches := make([]map[string]llm.SystemOneQuestion, 0, (len(names)+batchSize-1)/batchSize)
	for start := 0; start < len(names); start += batchSize {
		end := start + batchSize
		if end > len(names) {
			end = len(names)
		}
		batch := make(map[string]llm.SystemOneQuestion, end-start)
		for _, name := range names[start:end] {
			batch[name] = questions[name]
		}
		batches = append(batches, batch)
	}
	return batches
}

// handleSystemOneBatched 处理「整单题数会超过组内某些决策渠道单批上限」的 System One 请求。
//
// 分组规则只作用于**请求**级别，切分是渠道内部的私事：
//   - 先按 balancer 顺序取一个决策渠道；
//   - 该渠道自己吃得下整单（不限批，或上限 ≥ 题数）时不做切分，直接按普通请求路径发一次；
//   - 吃不下才在该渠道内部切分并并发执行，全部批次成功才合并写回；
//   - 该渠道整单失败时，整单换下一个渠道，并按新渠道自己的上限重新切分。
//
// 这样既不会出现「同一个请求的各批落在不同渠道」（同一份 state 的答案来自不同决策模型），
// 也不会按别人的小上限去切一个本可以整单直发的大上限渠道。
func handleSystemOneBatched(req *relayRequest) {
	c := req.c
	ctx := c.Request.Context()
	questions := req.llmRequest.SystemOne.Questions

	var lastErr error
	for req.iter.Next() {
		item := req.iter.Item()
		channel, err := op.ChannelGet(item.ChannelID, ctx)
		if err != nil {
			log.Warnf("failed to get channel %d: %v", item.ChannelID, err)
			lastErr = err
			continue
		}
		// 候选口径与 executeRelay 一致：渠道启用、类型是决策渠道、有可用 Key。
		// 这里跳过不写尝试记录——真正的尝试记录由 executeRelay（单批直发）或各批子请求（切分）自己落库。
		if !channel.Enabled || !dbmodel.IsDecisionChannelType(channel.Type) || len(channel.GetCandidateKeys()) == 0 {
			continue
		}

		batches := systemOneBatchesFor(questions, channel.DecisionBatchSize)

		// 该渠道自己就能吃下整单（不限批，或上限 ≥ 题数）：没有切分就没有「跨渠道混批」的风险，
		// 直接按普通请求路径发一次——日志、统计、响应写法与不分批的请求完全一致，不要为了
		// 走统一实现而额外套一层子请求 + summary 日志。锁定渠道是为了不让迭代把它落到上限更小的渠道上。
		if len(batches) == 1 {
			// 注意：父迭代器（req.iter）在本层循环里已经把该渠道消费掉了，直接拿它交给
			// executeRelay 会从下一个候选开始遍历，pin 过滤会把包括目标渠道在内的所有候选
			// 全部跳过（一个渠道都不会被尝试，只留下一条零尝试的失败日志），所以必须换新迭代器。
			result := executeRelay(req.newPinnedSingleBatchRequest(item))
			if result.Success || result.Written {
				// 响应已由 executeRelay 直接写回客户端。
				return
			}
			if errors.Is(result.Err, context.Canceled) {
				// 客户端断开：不再换渠道，也不写响应体。
				return
			}
			log.Warnf("systemone channel %s failed for %d questions, trying next channel: %v",
				channel.Name, len(questions), result.Err)
			lastErr = result.Err
			continue
		}

		log.Infof("systemone request model %s: %d questions -> channel %s (batch size %d, %d batches)",
			req.requestModel, len(questions), channel.Name, channel.DecisionBatchSize, len(batches))
		outcome, err := relaySystemOneBatches(req, channel, item, batches)
		if err != nil {
			// 客户端/反向代理断开导致的取消不是渠道故障：不换渠道，也不再写响应体。
			if errors.Is(err, context.Canceled) && ctx.Err() != nil {
				log.Infof("systemone request canceled by client, stop without response")
				return
			}
			// 该渠道的批次没有全部成功：整单换下一个渠道，按新渠道的上限重新切分。
			log.Warnf("systemone channel %s failed for %d questions (%d batches): %v, trying next channel",
				channel.Name, len(questions), len(batches), err)
			lastErr = err
			continue
		}

		// 整单 summary：每批各写一条 relay 日志，这里再补一条把整单拼起来，
		// 便于按一次请求核对批次数、实际命中的渠道与用量合计（用量=各批之和）。
		var promptTokens, completionTokens int64
		if outcome.merged.Usage != nil {
			promptTokens = outcome.merged.Usage.PromptTokens
			completionTokens = outcome.merged.Usage.CompletionTokens
		}
		log.Infof("systemone request complete: model=%s, questions=%d, channel=%s, batches=%d, batch_size=%d, input_token=%d, output_token=%d, usage_estimated=%t",
			req.requestModel, len(questions), channel.Name, len(batches), channel.DecisionBatchSize,
			promptTokens, completionTokens, outcome.estimated)

		inResp, err := req.inAdapter.TransformResponse(ctx, outcome.merged)
		if err != nil {
			log.Warnf("failed to transform merged systemone response: %v", err)
			resp.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		c.Data(http.StatusOK, "application/json", inResp.Body)
		return
	}

	log.Warnf("systemone request model %s: no channel completed %d questions: %v",
		req.requestModel, len(questions), lastErr)
	resp.Error(c, http.StatusBadGateway, "all channels failed")
}

// systemOneBatchesFor 按某个渠道自己的单批上限切分题目：
// 上限 <= 0（该渠道不限批）或大于等于整单时，整单当一批，不做任何切分。
func systemOneBatchesFor(questions map[string]llm.SystemOneQuestion, limit int) []map[string]llm.SystemOneQuestion {
	if limit <= 0 || limit >= len(questions) {
		return []map[string]llm.SystemOneQuestion{questions}
	}
	return splitSystemOneQuestions(questions, limit)
}

// systemOneBatchOutcome 单个渠道内跑完全部批次后的汇总结果。
type systemOneBatchOutcome struct {
	merged    *llm.Response
	estimated bool // 任一批的 usage 为本地估算（上游没回 usage）
}

// systemOneBatchExecFunc 单个批次的执行函数签名（返回该批统一响应、是否估算用量及错误）。
// 抽成函数类型便于单测直接注入桩逻辑，验证重试与失败早停而不必启动真实 HTTP/DB。
type systemOneBatchExecFunc func(batchIdx int, batchQuestions map[string]llm.SystemOneQuestion) (*llm.Response, bool, error)

// relaySystemOneBatches 在**同一个渠道内**并发执行各批并合并结果：全部批次成功才返回，
// 单个批次遇到可重试错误时在当前渠道内重试（最多 systemOneBatchMaxAttemptsFor 次），
// 任一批耗尽重试彻底失败即触发早停（跳过排队中的其余批次），整单视为该渠道失败并由调用方换下一个渠道。
func relaySystemOneBatches(req *relayRequest, channel *dbmodel.Channel, item dbmodel.GroupItem, batches []map[string]llm.SystemOneQuestion) (*systemOneBatchOutcome, error) {
	questions := req.llmRequest.SystemOne.Questions

	// 本轮所有批次共用一块失败记账闸门：各批并发失败或单批重试失败时，只有第一批把失败计入熔断与
	// Key 自动禁用，避免「一次用户请求 = N 次失败」（子请求从父请求继承这块闸门）。
	req.failureClaim = &failureClaim{}

	maxAttempts := systemOneBatchMaxAttemptsFor(channel)
	responses, estimatedFlags, err := runSystemOneBatches(req.c.Request.Context(), batches, maxAttempts, func(i int, batchQuestions map[string]llm.SystemOneQuestion) (*llm.Response, bool, error) {
		subReq := req.newSystemOneBatchRequest(batchQuestions, item)
		result := executeRelay(subReq)
		if !result.Success {
			return nil, false, result.Err
		}
		llmResp := subReq.metrics.LLMResponse
		if llmResp == nil || llmResp.SystemOne == nil {
			return nil, false, fmt.Errorf("batch %d: missing systemone response", i)
		}
		return llmResp, subReq.metrics.UsageEstimated, nil
	})
	if err != nil {
		return nil, err
	}

	merged, err := mergeSystemOneResponses(req.requestModel, questions, responses)
	if err != nil {
		return nil, err
	}
	estimated := false
	for _, flag := range estimatedFlags {
		estimated = estimated || flag
	}
	return &systemOneBatchOutcome{merged: merged, estimated: estimated}, nil
}

// runSystemOneBatches 以固定并发上限执行全部批次：
//   - 单批最多尝试 maxAttempts 次（仅对可重试错误原地重试，4xx 硬错与客户端取消不重试）；
//   - 一旦有任一批彻底失败，立刻置位 failed 标记，排队中或待重试的其余批次直接早停，
//     避免整单注定失败后仍白白打满上游并拖慢切渠道。
func runSystemOneBatches(ctx context.Context, batches []map[string]llm.SystemOneQuestion, maxAttempts int, execBatch systemOneBatchExecFunc) ([]*llm.Response, []bool, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	responses := make([]*llm.Response, len(batches))
	errs := make([]error, len(batches))
	estimatedFlags := make([]bool, len(batches))

	var failed atomic.Bool
	sem := make(chan struct{}, systemOneBatchConcurrency)
	var wg sync.WaitGroup

	for i, batchQuestions := range batches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			resp, estimated, err := executeBatchWithRetry(ctx, i, batchQuestions, maxAttempts, &failed, execBatch)
			if err != nil {
				failed.Store(true)
				errs[i] = err
				return
			}
			// 若因其他批次早停而未实际执行，resp 为 nil，外层会通过非 nil 的 errs 返回失败。
			responses[i] = resp
			estimatedFlags[i] = estimated
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			return nil, nil, fmt.Errorf("batch %d/%d: %w", i+1, len(batches), err)
		}
	}
	return responses, estimatedFlags, nil
}

// executeBatchWithRetry 执行单个批次并在可重试错误时按上限重试；若其他批次已触发早停或客户端已取消则立即退出。
func executeBatchWithRetry(
	ctx context.Context,
	batchIdx int,
	batchQuestions map[string]llm.SystemOneQuestion,
	maxAttempts int,
	failed *atomic.Bool,
	execBatch systemOneBatchExecFunc,
) (*llm.Response, bool, error) {
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if failed.Load() {
			return nil, false, nil
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		llmResp, estimated, err := execBatch(batchIdx, batchQuestions)
		if err == nil {
			return llmResp, estimated, nil
		}
		lastErr = err
		if !isRetryableSystemOneBatchError(err) || attempt == maxAttempts {
			return nil, false, lastErr
		}
		log.Warnf("systemone 批次 %d 第 %d/%d 次尝试失败，将在当前渠道重试: %v", batchIdx+1, attempt, maxAttempts, err)
	}
	return nil, false, lastErr
}

// singleItemGroup 把分组候选收敛为外层已选定的单个分组项，并切为 Failover 模式。
// 这样子请求既精确锁定到目标渠道与模型名（避免同渠道多模型项错配），
// 也不会再次触发 RoundRobin 全局轮询计数器递增，保证分组规则只作用于请求级。
func singleItemGroup(group dbmodel.Group, item dbmodel.GroupItem) dbmodel.Group {
	subGroup := group
	subGroup.Mode = dbmodel.GroupModeFailover
	subGroup.Items = []dbmodel.GroupItem{item}
	return subGroup
}

// newSystemOneBatchRequest 为一批题目构造独立的子请求：共享入站上下文与分组，
// 但迭代器、Metrics、统一请求对象各自独立，响应不直接写客户端（合并后统一写）。
// item 由调用方整单选定，子请求仅包含该单个候选（不做渠道级故障转移，也不推进轮询计数）。
func (req *relayRequest) newSystemOneBatchRequest(batchQuestions map[string]llm.SystemOneQuestion, item dbmodel.GroupItem) *relayRequest {
	subLLMReq := &llm.Request{
		Model:       req.requestModel,
		RequestType: llm.RequestTypeSystemOne,
		APIFormat:   llm.APIFormatTypeSafeSystemOne,
		SystemOne: &llm.SystemOneRequest{
			State:     req.llmRequest.SystemOne.State,
			Questions: batchQuestions,
		},
	}
	subGroup := singleItemGroup(req.group, item)
	return &relayRequest{
		c:                req.c,
		inboundType:      req.inboundType,
		inAdapter:        req.inAdapter,
		llmRequest:       subLLMReq,
		metrics:          NewRelayMetrics(req.apiKeyID, req.requestModel, subLLMReq),
		apiKeyID:         req.apiKeyID,
		requestModel:     req.requestModel,
		group:            subGroup,
		iter:             balancer.NewIterator(subGroup, req.apiKeyID, req.requestModel),
		suppressResponse: true,
		pinChannelID:     item.ChannelID,
		// 失败记账闸门由 relaySystemOneBatches 创建后挂在父请求上，子请求继承同一块。
		failureClaim: req.failureClaim,
	}
}

// newPinnedSingleBatchRequest 为「该渠道自己就能吃下整单」的情况构造直发请求：
// 与父请求共享上下文与响应写法，但配一个**单元素新迭代器**和**独立的 Metrics**。
//
// 为什么不能直接复用父请求：
//  1. handleSystemOneBatched 的外层循环已经把目标渠道从父迭代器里消费掉了，
//     换单元素新迭代器既保证命中该渠道，也不会再次拨动轮询计数；
//  2. 前一个直发渠道失败后切换下一个渠道时，必须使用独立的 RelayMetrics，
//     避免 StartTime、ParamOverride 等字段在渠道间串台。
func (req *relayRequest) newPinnedSingleBatchRequest(item dbmodel.GroupItem) *relayRequest {
	sub := *req
	subGroup := singleItemGroup(req.group, item)
	sub.group = subGroup
	sub.iter = balancer.NewIterator(subGroup, req.apiKeyID, req.requestModel)
	sub.metrics = NewRelayMetrics(req.apiKeyID, req.requestModel, req.llmRequest)
	sub.pinChannelID = item.ChannelID
	// 单批直发就是「整单一次尝试」，失败必须照常记账；清掉可能从上一轮分批
	// 继承下来的闸门，否则这块已被用过的闸门会吞掉本次失败计数。
	sub.failureClaim = nil
	return &sub
}

// mergeSystemOneResponses 按题名合并各批 answers 并汇总 usage。
// 合并后题名全集必须与原始请求一致，缺题视为失败。
func mergeSystemOneResponses(requestModel string, questions map[string]llm.SystemOneQuestion, responses []*llm.Response) (*llm.Response, error) {
	merged := &llm.Response{
		Model:       requestModel,
		RequestType: llm.RequestTypeSystemOne,
		APIFormat:   llm.APIFormatTypeSafeSystemOne,
		SystemOne: &llm.SystemOneResponse{
			Answers: make(map[string]llm.SystemOneAnswer, len(questions)),
		},
	}

	var promptTokens, completionTokens, totalTokens int64
	hasUsage := false
	for i, r := range responses {
		if r == nil || r.SystemOne == nil {
			return nil, fmt.Errorf("batch %d: missing systemone response", i)
		}
		for name, answer := range r.SystemOne.Answers {
			if _, dup := merged.SystemOne.Answers[name]; dup {
				return nil, fmt.Errorf("duplicate answer for question %q", name)
			}
			merged.SystemOne.Answers[name] = answer
		}
		if r.Usage != nil {
			hasUsage = true
			promptTokens += r.Usage.PromptTokens
			completionTokens += r.Usage.CompletionTokens
			totalTokens += r.Usage.TotalTokens
		}
	}

	if len(merged.SystemOne.Answers) != len(questions) {
		return nil, fmt.Errorf("merged answers incomplete: got %d, want %d", len(merged.SystemOne.Answers), len(questions))
	}
	for name := range questions {
		if _, ok := merged.SystemOne.Answers[name]; !ok {
			return nil, fmt.Errorf("missing answer for question %q", name)
		}
	}

	if hasUsage {
		merged.Usage = &llm.Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      totalTokens,
		}
	}
	return merged, nil
}

// estimateSystemOneInputTokens 用仓库 tokenizer 估算一次决策请求的输入 token：
// 把 state 与 questions 序列化后计数。仅在上游未回 usage 时用作统计兜底；
// o200k_base 口径与各家 tokenizer 有偏差，只求量级正确。
func estimateSystemOneInputTokens(req *llm.Request) int {
	if req == nil || req.SystemOne == nil {
		return 0
	}
	raw, err := json.Marshal(req.SystemOne)
	if err != nil {
		return 0
	}
	return tokenizer.CountTokens(string(raw), req.Model)
}
