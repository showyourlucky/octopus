# 波次 2 代码质检报告：透传链路与流式（`efaa5fd`、`c7018bb`）

> 审查范围：`internal/relay/passthrough.go`（326 行）、`internal/relay/stream.go`（431 行）及相关改动点。
> 审查方法：静态阅读 + 定向探针（复刻 `extractUsage` / `hasRawEventContent` 逻辑实测）。

## 结论速览

**必修 3 项（P1）/ 潜在风险 4 项（P2）/ 验证通过 5 项**

| 编号 | 级别 | 位置 | 一句话结论 |
| --- | --- | --- | --- |
| W2-1 | 🔴 P1 | `passthrough.go:191-202` | Anthropic 透传流式：`message_delta` 事件覆盖 `lastUsage`，输入 token 与全部缓存 token 归零，计费严重偏低 |
| W2-2 | 🔴 P1 | `passthrough.go:283-305` | OpenAI Responses 非流式用量完全取不到（字段是 `input_tokens/output_tokens`，代码只读 `prompt_tokens`），`total_tokens` 落成 0 时还会产出 `{0,0,0}` 的假 usage |
| W2-3 | 🔴 P1 | `passthrough.go:110-121` | `handlePassthroughResponse` 未检查 `suppressResponse`，渠道测试一旦命中透传会把上游原始响应直接写给管理端接口（违反 `internal/relay/CLAUDE.md` 明确约束） |
| W2-4 | 🟡 P2 | `passthrough.go:254-270` | `hasRawEventContent` 对 OpenAI chat 只认 `delta.content` / `delta.tool_calls`，**reasoning-only 流被判为"无有效内容"**，`empty_response_is_failure=true` 时会误杀推理模型 |
| W2-5 | 🟡 P2 | `passthrough.go:52-75` + `relay.go:346` | `buildPassthroughBody` 对非法 JSON body 静默产出 `{"model":"x"}`，`forward` 未校验 `rawBody` 非空（与 W1-1 同源，透传入口缺防御） |
| W2-6 | 🟡 P2 | `passthrough.go:126-140` vs `stream.go:55-90` | 透传流式与常规流式存在明显平行实现（响应头、first-token timer、pending 缓冲、active 计数、空流判定各写两遍），后续极易改一处漏一处 |
| W2-7 | 🟡 P2 | `passthrough.go:120` | 非流式透传把 `&llm.Response{Usage: usage}` 交给 `SetLLMResponse`，`Choices` 为空，`RelayLog.ResponseContent` 只剩 `{"choices":null,"usage":{...}}`，日志里看不到任何回复内容 |

---

## 🔴 确认缺陷

### W2-1：Anthropic 透传流式的输入 token 与缓存 token 全部丢失

- **位置**：`internal/relay/passthrough.go:191-202`（`handlePassthroughStream` 中的 `extractUsage` 循环）、`passthrough.go:296-304`（`extractUsage` 的 anthropic 分支）

- **通俗解释**：
  Anthropic 的 SSE 协议里，用量分两处下发：
  - `message_start` 事件带 `message.usage.input_tokens` / `cache_creation_input_tokens` / `cache_read_input_tokens`（**输入侧**）；
  - `message_delta` 事件带 `usage.output_tokens`（**输出侧**）。

  代码里 `lastUsage` 每遇到一个能取到用量的非空事件就**整体覆盖**：
  ```go
  if u := extractUsage(ra.inboundType, ev.Data); u != nil {
      lastUsage = u
  }
  ```
  `message_delta` 的 `usage` 只有 `output_tokens`，`extractUsage` 的 anthropic 分支会算出 `prompt=0, completion=120, total=120`（非 nil，因为 completion≠0），于是把 `message_start` 那次的 `prompt=25 + cache=1500` 全部覆盖掉。

- **💣 不改会怎么样**：
  Anthropic 透传流式请求（也就是最常见的 claude-code / Cherry Studio 类客户端 + Anthropic 渠道 + 流式）的 `RelayLog.InputTokens` 恒为 0、`Cost` 只算输出侧。实测探针输出：
  ```
  message_start  -> map[completion:1 prompt:25 total:26]
  message_delta  -> map[completion:120 prompt:0 total:120]   <-- 这个会覆盖 lastUsage，prompt 变 0
  ```
  等于 Anthropic 流式请求的**输入侧全部免费**，账单长期严重偏低（相对真实用量可能只有个位数百分比）。这比 W1-2 的高估更危险——高估是运气问题，低估是直接漏收。

- **✨ 改了会怎么样**：`message_delta` 只更新输出侧，输入侧保留 `message_start` 的值，与 axonhub 官方 aggregator 的合并策略一致。

- **🧪 复现条件**：Anthropic 渠道 + `stream: true` + 客户端入站也是 Anthropic（`/v1/messages`）→ 命中 `canPassthrough(InboundTypeAnthropic, OutboundTypeAnthropic) == true`。

- **证据**：
  - 探针实测（上方输出）；
  - 对比 axonhub 官方聚合逻辑 `transformer/anthropic/aggregator.go:146-170`：明确是"保留 message_start 的 input，更新 output"，而不是整体覆盖；
  - 对比旧实现 `git show 12a91825^:internal/transformer/outbound/authropic/messages.go`：`case "message_delta": ... usage.PromptTokens = o.streamUsage.PromptTokens`（显式保留 prompt）—— **本迁移把这行丢了**。

- **🛠️ 建议 diff**（最小改动：合并而非覆盖）：

```diff
--- a/internal/relay/passthrough.go
+++ b/internal/relay/passthrough.go
@@ 		if u := extractUsage(ra.inboundType, ev.Data); u != nil {
-			lastUsage = u
+			lastUsage = mergeUsage(lastUsage, u)
 		}
```

```diff
--- a/internal/relay/passthrough.go
+++ b/internal/relay/passthrough.go
@@ func extractUsage(inbound InboundType, data []byte) *llm.Usage {
 }
+
+// mergeUsage 合并多次下发的事件用量。
+// Anthropic 流式把输入侧放在 message_start、输出侧放在 message_delta，
+// 后到的用量只补"自己带了的字段"，不能整体覆盖已有值。
+func mergeUsage(prev, next *llm.Usage) *llm.Usage {
+	if prev == nil {
+		return next
+	}
+	if next == nil {
+		return prev
+	}
+	merged := *prev
+	if next.PromptTokens > 0 {
+		merged.PromptTokens = next.PromptTokens
+		merged.PromptTokensDetails = next.PromptTokensDetails
+	}
+	if next.CompletionTokens > 0 {
+		merged.CompletionTokens = next.CompletionTokens
+	}
+	if next.TotalTokens > 0 {
+		merged.TotalTokens = next.TotalTokens
+	} else {
+		merged.TotalTokens = merged.PromptTokens + merged.CompletionTokens
+	}
+	return &merged
+}
```

---

### W2-2：OpenAI Responses 非流式用量完全取不到

- **位置**：`internal/relay/passthrough.go:283-305`（`extractUsage` 的 `InboundTypeOpenAIResponse` 分支）

- **通俗解释**：
  OpenAI Responses API 的 `usage` 用的是 **`input_tokens` / `output_tokens`**，而代码读的是 `usage.prompt_tokens` / `usage.completion_tokens`。注意 `c7018bb` 的"修复"只处理了**流式**的 `response.usage.input_tokens` 路径，**非流式顶层 `usage` 仍然只读 `prompt_tokens`**，所以：
  - 顶层 `usage.prompt_tokens` 不存在 → `prompt=0`
  - 顶层 `usage.completion_tokens` 不存在 → `completion=0`
  - 顶层 `usage.total_tokens` **存在** → `total=123`

- **💣 不改会怎么样**：探针实测
  ```
  extractUsage(responses) = map[completion:0 prompt:0 total:123]
  ```
  三个值并非全 0，所以**不会**走 `if total == 0 && prompt == 0 && completion == 0 { return nil }` 的兜底返回 nil；而是返回一个 `{Prompt:0, Completion:0, Total:123}` 的请求。
  这个 usage 进 `SetLLMResponse` 后：
  - `Stats.InputToken = 0`、`Stats.OutputToken = 0` → 统计页 token 数全 0；
  - `InputCost = 0`、`OutputCost = 0` → `RelayLog.Cost = 0`，**Responses API 非流式请求完全不收费**。

  这比"返回 nil 不统计"更隐蔽：日志里能看到 `TotalTokens`，但 token 明细和费用都是 0。

- **✨ 改了会怎么样**：Responses 非流式也能正确计费。

- **🧪 复现条件**：`/v1/responses` 入站 + `OutboundTypeOpenAIResponse` 渠道 + 非流式（`stream` 缺省或 false）。

- **证据**：探针实测（上方）；`c7018bb` 的 diff 显示只改了流式分支的内层 `response.usage.*` 兜底，未改顶层字段名。

- **🛠️ 建议 diff**：

```diff
--- a/internal/relay/passthrough.go
+++ b/internal/relay/passthrough.go
@@ 	case InboundTypeOpenAIResponse:
-		// 非流式在顶层 usage；流式 response.completed 事件在 response.usage。
-		prompt = gjson.GetBytes(data, "usage.prompt_tokens").Int()
-		completion = gjson.GetBytes(data, "usage.completion_tokens").Int()
-		total = gjson.GetBytes(data, "usage.total_tokens").Int()
-		if total == 0 && prompt == 0 && completion == 0 {
-			prompt = gjson.GetBytes(data, "response.usage.input_tokens").Int()
-			completion = gjson.GetBytes(data, "response.usage.output_tokens").Int()
-			total = gjson.GetBytes(data, "response.usage.total_tokens").Int()
-		}
+		// Responses API 的用量字段是 input_tokens / output_tokens，不是 prompt_/completion_。
+		// 非流式在顶层 usage；流式 response.completed 事件在 response.usage 下。
+		prompt = gjson.GetBytes(data, "usage.input_tokens").Int()
+		completion = gjson.GetBytes(data, "usage.output_tokens").Int()
+		total = gjson.GetBytes(data, "usage.total_tokens").Int()
+		if total == 0 && prompt == 0 && completion == 0 {
+			prompt = gjson.GetBytes(data, "response.usage.input_tokens").Int()
+			completion = gjson.GetBytes(data, "response.usage.output_tokens").Int()
+			total = gjson.GetBytes(data, "response.usage.total_tokens").Int()
+		}
```

> 配套建议：`extractUsage` 在 `prompt==0 && completion==0` 而 `total>0` 时返回 nil（无法计费就别写假数据），避免再次出现"有 total 但明细为 0"的假 usage。

---

### W2-3：透传路径忽略 `suppressResponse`，渠道测试会把上游原始响应写给管理端

- **位置**：`internal/relay/passthrough.go:110-121`（`handlePassthroughResponse`）

- **通俗解释**：
  常规路径 `stream.go:408` 有明确判断：
  ```go
  if ra.suppressResponse {
      ra.metrics.SetLLMResponse(llmResp, ra.llmRequest.Model)
      return nil
  }
  ```
  透传路径的同名函数**没有任何 `suppressResponse` 判断**，直接 `ra.c.Data(hcResp.StatusCode, contentType, hcResp.Body)` 把上游响应写出去。

- **💣 不改会怎么样**：
  当前这个问题**被 W1-1 掩盖了**（渠道测试请求体为空，上游先 400 失败，走不到这一步）。但如果只按 W1-1 的"补 `inboundType`"修法（不补 `rawBody` 守卫），渠道测试就会真的命中透传并成功，然后把上游的完整 chat completion（含用户/模型信息）写进管理端测试接口的响应体 —— 直接违反 `internal/relay/CLAUDE.md`：
  > "管理端测试响应只返回测试摘要，不能把上游原始响应直接写给前端接口；relay 中使用 `suppressResponse` 控制这一点。"

  也就是说：**两个修复必须一起做，否则修好 W1-1 会立刻引爆 W2-3**。

- **✨ 改了会怎么样**：透传路径与常规路径行为一致，测试接口只返回摘要。

- **🧪 复现条件**：渠道为 OpenAI Chat 类型 + 透传命中 + `suppressResponse == true`（渠道模型测试）+ 上游成功返回。

- **证据**：`grep suppressResponse internal/relay/` 只有 3 处消费点：`channel_model_probe.go:77`（赋值）、`type.go:85`（声明）、`stream.go:408`（读取）。`passthrough.go` 无任何引用。

- **🛠️ 建议 diff**：

```diff
--- a/internal/relay/passthrough.go
+++ b/internal/relay/passthrough.go
@@ func (ra *relayAttempt) handlePassthroughResponse(hcResp *httpclient.Response) error {
-	contentType := hcResp.Headers.Get("Content-Type")
-	if contentType == "" {
-		contentType = "application/json"
-	}
-	ra.c.Data(hcResp.StatusCode, contentType, hcResp.Body)
-
 	if usage := extractUsage(ra.inboundType, hcResp.Body); usage != nil {
 		ra.metrics.SetLLMResponse(&llm.Response{Usage: usage}, ra.llmRequest.Model)
 	}
+
+	// 渠道测试只需要判断上游是否可用，不能把上游原始响应写回管理端接口。
+	if ra.suppressResponse {
+		return nil
+	}
+
+	contentType := hcResp.Headers.Get("Content-Type")
+	if contentType == "" {
+		contentType = "application/json"
+	}
+	ra.c.Data(hcResp.StatusCode, contentType, hcResp.Body)
 	return nil
 }
```

（流式透传同理需要处理：`suppressResponse` 时应消费但不写客户端，当前 `handlePassthroughStream` 也没有该判断。）

---

## 🟡 潜在风险与不合理之处

### W2-4：reasoning-only 流被判为"无有效内容"

- **位置**：`internal/relay/passthrough.go:254-270`（`hasRawEventContent` 的 `InboundTypeOpenAIChat` 分支）
- **具体触发场景**：推理模型（`deepseek-reasoner`、`gpt-5` 系列 thinking 模式等）先连续发多个只带 `delta.reasoning_content` 的 chunk，再发 content。这些 chunk 全部落到 `pendingChunks`；只有第一个带 `delta.content` 的 chunk 才触发 `hasEffectiveContent = true` 和 `flushPending()`。**如果整个流只有 reasoning 没有 content**（例如 `max_tokens` 在思考阶段耗尽，或 `finish_reason=length`），`hasEffectiveContent` 恒为 false：
  - `empty_response_is_failure = false`（默认）：走 `flushPending()` 把缓冲回放，客户端能收到内容 —— 但 `SetLLMResponse` 只写 `lastUsage`，日志里没有回复内容；
  - `empty_response_is_failure = true`：直接 `return fmt.Errorf("empty stream response")` —— **客户端已收到 reasoning 内容的情况下仍被判失败，且触发熔断计数**。

  对比常规路径的 `hasStreamResponseContent`（`empty_response.go:33`）**明确接受了 `ReasoningContent`**，两条路径判定口径不一致。
- **证据**：探针实测 `hasRawEventContent(chat, reasoning_only) = false`。
- **建议 diff**：

```diff
 	case InboundTypeOpenAIChat:
 		if gjson.GetBytes(ev.Data, "choices.0.delta.content").String() != "" {
 			return true
 		}
+		// reasoning 增量同样是可交付内容（与常规路径 hasMessageContent 的判定保持一致），
+		// 否则 reasoning-only 的流会被误判为空回复。
+		if gjson.GetBytes(ev.Data, "choices.0.delta.reasoning_content").String() != "" {
+			return true
+		}
 		if gjson.GetBytes(ev.Data, "choices.0.delta.tool_calls").IsArray() {
 			return true
 		}
```

### W2-5：透传入口未校验 `rawBody`，非法 JSON 被静默"修好"

- **位置**：`passthrough.go:56`（`sjson.SetBytes(rawBody, "model", ...)`）、`relay.go:346`（`canPassthrough` 判定）
- **具体触发场景**：
  - 调用方没有原始 body（渠道测试，见 W1-1）；
  - 客户端发来的 body 不是合法 JSON（探针实测 `sjson.SetBytes([]byte("<html>502</html>"), "model", "x")` 返回 `{"model":"x"}`，**不报错**）。
  两种情况下都会静默产出一个只有 model 的请求体发往上游，错误原因被隐藏。
- **建议**：见 W1-1 的 `len(ra.rawBody) > 0` 守卫；另外可在 `buildPassthroughBody` 里加 `json.Valid(rawBody)` 前置校验，非法时返回明确错误。

### W2-6：透传流式与常规流式平行实现

- **位置**：`passthrough.go:126-249`（`handlePassthroughStream`）vs `stream.go:55-187`（`handleStreamResponse`）
- **具体触发场景**：两者各自实现了一遍：4 个 SSE 响应头、`detectStreamError` 的 `streams.MapErr` 包装、`firstTokenTimer` 的 Stop+drain、`pendingChunks` 缓冲、`AddActiveOutput` 计数、`emptyResponseIsFailure` 判定。
- **判断**：**属于应当抽取的重复**（P2）。理由：
  - 已实际产生分歧 —— W2-4（reasoning 判定）与 W2-3（`suppressResponse`）都只在一条路径上存在；
  - `firstTokenTimer` 的 Stop+drain 写法两处逐字相同（`passthrough.go:207-221` 与 `stream.go:154-168`），任何一处修 bug 都要同步两遍。
- **建议**：抽出 `writeStreamFrames(events, opts)`，把"错误拦截 + 首 token 计时 + pending 缓冲 + 有效内容判定回调 + active 计数"收敛为一个函数，`opts` 里放 `isContent func(*httpclient.StreamEvent) bool`（常规路径传 `nil` 表示用统一 chunk 判定）。不建议在本次修复中做（风险高于收益），但要记录为技术债。

### W2-7：非流式透传的日志缺少回复内容

- **位置**：`passthrough.go:118-120`
- **具体触发场景**：`ra.metrics.SetLLMResponse(&llm.Response{Usage: usage}, ...)` 构造的 Response 只有 `Usage`，没有 `Choices`。`metrics.go:205-216` 会把它 marshal 进 `RelayLog.ResponseContent`，结果是 `{"id":"","choices":null,"object":"","created":0,"model":"","usage":{...}}` —— 日志详情页"响应内容"看不到任何实际回复文本。
- **性质**：功能退化（迁移前 `GetInternalResponse` 能拿到完整响应）。不影响计费，定 P2。
- **建议**：透传非流式时把 `hcResp.Body` 直接存入 `RelayLog.ResponseContent`（新增一个 `metrics.SetRawResponse([]byte)`），或至少把 body 也带上；需评估 `RelayLog` 存储体积（`filterResponseForLog` 的图片裁剪逻辑对原始 body 不生效）。

---

## ✅ 已验证无问题

1. **`canPassthrough` 白名单正确**：4 种组合与 `InboundType`×`OutboundType` 语义一一对应，`default: return false` 保证新增类型自动回落统一转换。`TestCanPassthrough` 7 条用例覆盖了"chat→volcengine 为 false"这一易错点。
2. **`detectStreamError` 拦截时机正确**：`streams.MapErr` 的 `Next()` 在 mapper 返回 error 时返回 false 并记录 err，调用方 `if !inspected.Next() { if err := inspected.Err(); ... }` 能拿到（`streams/map.go:41-58` 已验证）。首字节前拦截 → `ra.c.Writer.Written()` 为 false → `attempt()` 走可重试分支，逻辑成立。
3. **`firstTokenTimer` 的 Stop+drain 正确**：`if !firstTokenTimer.Stop() { select { case <-firstTokenTimer.C: default: } }` 是标准写法，无泄漏（`defer firstTokenTimer.Stop()` 兜底）。两处实现写法一致，均无缺陷。
4. **`buildPassthroughBody` 的 `include_usage` 注入范围正确**：仅 `isStream && inbound == InboundTypeOpenAIChat` 时注入，Anthropic/Gemini 不注入（`TestBuildPassthroughBody` 已断言）。Anthropic 的用量来自 `message_start`/`message_delta` 原生事件，Gemini 不支持透传，故 README 声称"Anthropic/Gemini 用量来源"中 Gemini 无实际影响。
5. **`c7018bb` 的两项修复确实生效**：`handlePassthroughResponse` 去掉了无用参数；`extractUsage` 的 Responses 流式 `response.usage.*` 兜底 + `hasRawEventContent` 补充 4 种 Responses 事件类型 + 对应测试断言，都是真实修复（但 W2-2 表明非流式顶层字段仍未修）。

---

## 🚫 已排除的噪音（不计入结论）

- `passthrough_test.go` 中的 `gjsonGet` / `gjsonHas` 是对 `gjson` 的薄封装，属测试辅助，不构成重复实现问题。

---

## 📊 门禁结果

| 门禁 | 命令 | 结果 | 备注 |
| --- | --- | --- | --- |
| 编译 | `go build ./...` | ✅ 无输出 | |
| 静态检查 | `go vet ./...` | ✅ 无输出 | |
| 单测 | `go test ./...` | ✅ 全绿 | `internal/relay` 含 `TestCanPassthrough`、`TestBuildPassthroughBody`、`TestHasRawEventContent`、`TestExtractUsage` 全 PASS |
| 格式 | `gofmt -l internal cmd` | ⚠️ 20 文件（存量） | 见波次 1 说明 |
| 前端类型 | `npx tsc --noEmit` | ✅ 无输出 | 本波无前端改动 |
| 前端 lint | `npm run lint` | ⚠️ 6 error / 13 warning | 全在未触碰文件 |
| 语言包 | `node tmp/check_locale.js` | ✅ 缺失=0、多余=0 | |

> 说明：W2-1 / W2-2 都能通过现有单测——`TestExtractUsage` 用的是"只有 usage 一个字段"的最小 JSON，没有覆盖 Anthropic `message_start`→`message_delta` 的**多事件覆盖**场景，也没有覆盖 Responses **非流式**顶层 `usage` 里真实字段名。这是"单测绿但行为错"的典型案例。

---

## ⚠️ 范围外提示

与本波次相同的既有未提交改动（`go.mod`/`go.sum` sonic 升级）与未跟踪文件，不计入结论。

---

## 🧾 临时产物

- `tmp/probe/main.go`（当前版本）：复刻 `extractUsage` / `hasRawEventContent` 并实测 4 个场景，输出即本报告引用的证据。
