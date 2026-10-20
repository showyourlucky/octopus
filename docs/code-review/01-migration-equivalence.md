# 波次 1 代码质检报告：库迁移语义等价性（`12a9182`、`fde515c`、`287b2c1`、`e07c415`、`a6a5be4`）

> 审查范围：`git diff 12a91825^..HEAD` 的 16 个提交；本波聚焦 `internal/transformer/**` 删除后由 `axonhub/llm` 承接的语义等价性。
> 审查方法：静态阅读 + 编译/静态检查/单测门禁 + 定向探针（探针脚本见文末"临时产物"）。

## 结论速览

**必修 3 项（P1）/ 潜在风险 3 项（P2）/ 验证通过 6 项**

| 编号 | 级别 | 位置 | 一句话结论 |
| --- | --- | --- | --- |
| W1-1 | 🔴 P1 | `internal/relay/channel_model_probe.go:69` | 渠道模型测试未设置 `inboundType`/`rawBody`，命中 OpenAI→OpenAI 透传后发出**没有任何 messages 的请求体**，渠道测试必然失败 |
| W1-2 | 🔴 P1 | `internal/relay/metrics.go:66-91` | Anthropic 缓存写入重新计费口径失真：`PromptTokens` 已含 `WriteCachedTokens`，本版又把它按 `CacheWrite` 全价重复计一次 |
| W1-3 | 🔴 P1 | `internal/relay/llm.go:103` + `internal/relay/relay.go:335` | `validateLLMRequest` 用 `validator:"required"` 校验 `Messages`，但 axonhub 的 tag 是 `validator`（非 `validate`），**校验实际不生效**；旧实现的 messages/embedding 互斥校验与 tool_call_id 补全全部丢失 |
| W1-4 | 🟡 P2 | `internal/relay/relay.go:392-409` | `truncateUpstreamBody` 按字节截断，中文上游错误会在多字节中间切断产生乱码 |
| W1-5 | 🟡 P2 | `internal/relay/stream.go:71` + `relay.go:363` | `relayAttempt.hcReq` 只在常规路径与透传路径赋值，`handleResponse`/`handleStreamResponse` 接收的参数与会话字段重复（`hcReq` 字段目前是死字段，仅供注释声称"复用"） |
| W1-6 | 🟡 P2 | `internal/relay/metrics.go:230`（`filterResponseForLog`） | 图片过滤注释与实现不一致：注释仍写"过滤掉 images"，实现已删 `c.Images = nil`（`llm.Message` 无 `Images` 字段，属迁移后注释过时） |

---

## 🔴 确认缺陷

### W1-1：渠道模型测试走透传路径后请求体为空

- **位置**：`internal/relay/channel_model_probe.go:69-81`（`relayRequest` 字面量）、`internal/relay/relay.go:346`（`canPassthrough` 入口）、`internal/relay/passthrough.go:52-75`

- **通俗解释**：
    透传功能（`efaa5fd`）在 `relay.forward()` 最前面加了一条"入站协议 == 出站协议就直接转发客户端原始 body"的捷径。但渠道模型测试（`channel_model_probe.go`）是**程序自己在服务端伪造一个 chat 请求**，它只设了 `llmRequest`，没有 `inboundType` 也没有 `rawBody`。
    `canPassthrough(0, OutboundTypeOpenAIChat)` 里 `InboundTypeOpenAIChat == 0`，于是判定命中透传；`buildPassthroughBody(nil, model, false, 0)` 里 `sjson.SetBytes(nil, "model", m)` **不会报错**，直接产出一份 `{"model":"xxx"}` —— 请求体里没有 `messages`。

- **💣 不改会怎么样**：
    所有 OpenAI Chat 类型的渠道，在管理端"测试模型"时上游会回 `400 messages is required`（或同类错误）。管理端只会看到"渠道模型测试失败"，且会把这个 400 **计入熔断和自动禁用 Key**（`internal/relay/CLAUDE.md` 明确"测试请求会计入熔断和自动禁用 Key"），等于每次测试模型都可能误伤正常 Key。

- **✨ 改了会怎么样**：
    测试请求能正常带上 `1+78=?` 这条消息；错误统计不再被伪请求污染。

- **🧪 复现条件**：
    1. 建一个 `type = OutboundTypeOpenAIChat` 的启用渠道，填入有效 Key；
    2. 管理端对该渠道执行"测试模型"（`POST` 走 `testChannelModel` → `relay.ProbeChannelModel`）；
    3. 上游必然收到 `{"model":"<name>"}`，返回 4xx。

- **证据（探针实测）**：

  ```
  sjson.SetBytes(nil, model): err=<nil> body="{\"model\":\"gpt-4o\"}"
  probe passthrough body 有 messages 吗: false
  probe passthrough body 内容: "{\"model\":\"gpt-4o\"}"
  ```

    且 `git grep -n inboundType -- internal/relay/` 显示仅 `relay.go:68`（真实入站）赋值，`channel_model_probe.go` 从未赋值，因此 `inboundType` 恒为 `0 = InboundTypeOpenAIChat`。

- **🛠️ 建议 diff**：

```diff
--- a/internal/relay/channel_model_probe.go
+++ b/internal/relay/channel_model_probe.go
@@
 	req := &relayRequest{
 		c:            c,
+		// 渠道测试是服务端伪造请求，没有客户端原始 body；
+		// 显式声明走统一模型转换路径，避免命中 passthrough 后发出空 messages 请求体。
+		inboundType:  InboundTypeOpenAIChat,
 		inAdapter:    inAdapter,
 		llmRequest:   llmReq,
 		metrics:      metrics,
```

同时建议在 `canPassthrough` 或 `forward` 加一道防御（透传必须有原始 body）：

```diff
--- a/internal/relay/relay.go
+++ b/internal/relay/relay.go
@@ def (ra *relayAttempt) forward() (int, error) {
 	// 同协议透传：跳过统一模型的两次转换，直接转发原始请求体。
-	if canPassthrough(ra.inboundType, ra.channel.Type) {
+	// 没有客户端原始 body 的调用方（如渠道模型测试）必须走统一模型转换路径。
+	if len(ra.rawBody) > 0 && canPassthrough(ra.inboundType, ra.channel.Type) {
 		return ra.forwardPassthrough()
 	}
```

- 额外要求修改, 把测试使用的默认数字改成3位数以内随机相加, 比如111+12, 54+3, 444+122

---

### W1-2：Anthropic 缓存写入被重复计费

- **位置**：`internal/relay/metrics.go:66-91`（`SetLLMResponse` 计费分支）

- **通俗解释**：
    旧模型的 `Usage` 里 `PromptTokens` 是**不含缓存**的输入 token（`internal/transformer/outbound/authropic/messages.go` 的 `convertAnthropicUsage`：`PromptTokens: usage.InputTokens`），所以旧公式 `CachedTokens*CacheRead + PromptTokens*Input + CacheCreationInputTokens*CacheWrite` 三项互不重叠。
    迁移到 axonhub 后，`convertToLlmUsage`（`transformer/anthropic/usage.go:66`）的 `promptTokens = InputTokens + CacheCreationInputTokens + CacheReadInputTokens` —— **`PromptTokens` 已经包含了写入缓存的 token**。本版代码却仍然用 `PromptTokens * Input + writeCached * CacheWrite`，同一批 token 既按全价 `Input` 收了一遍，又按 `CacheWrite` 收了一遍。

- **💣 不改会怎么样**：
    Anthropic（含 claude-code 类大量使用 prompt caching 的客户端）请求费用被系统性高估。以 `claude-3-5-sonnet`（`Input=3, CacheWrite=3.75`）为例，如果一次请求 `input=100`、`cache_creation=10000`：
    - 正确：`100*3 + 10000*3.75 = 37,800`（微美分级，再 ×1e-6）
    - 当前：`(100+10000)*3 + 10000*3.75 = 67,800` —— **高估 79%**
        这个数直接写进 `RelayLog.Cost` 和 `ChannelKey.TotalCost`，也就是账单。

- **✨ 改了会怎么样**：费用回到正确口径。

- **🧪 复现条件**：任何带 `cache_creation_input_tokens > 0` 的 Anthropic 非流式或流式请求。

- **证据**：
    - `transformer/anthropic/usage.go:60-70`：`promptTokens = usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens`
    - `transformer/anthropic/usage.go:78-86`：`PromptTokensDetails{ CachedTokens: CacheReadInputTokens, WriteCachedTokens: CacheCreationInputTokens }`
    - `transformer/anthropic/usage_test.go` 官方用例明确断言 `InputTokens:1000000, CacheCreationInputTokens:200000, CacheReadInputTokens:300000` → `PromptTokens: 1500000`
    - 旧实现证据：`git show 12a91825^:internal/transformer/outbound/authropic/messages.go` 的 `PromptTokens: usage.InputTokens`（不含缓存）

- **🛠️ 建议 diff**：

```diff
--- a/internal/relay/metrics.go
+++ b/internal/relay/metrics.go
@@ 	details := usage.PromptTokensDetails
 	writeCached := details.WriteCachedTokens + details.WriteCached5MinTokens + details.WriteCached1HourTokens
 	if writeCached > 0 {
+		// axonhub 的 PromptTokens = 原始输入 + 缓存写入 + 缓存读取（见 transformer/anthropic/usage.go）。
+		// 因此按全价计费的"原始输入"必须扣掉缓存读取与缓存写入，否则同一批 token 被重复计费。
+		plainInput := usage.PromptTokens - details.CachedTokens - writeCached
+		if plainInput < 0 {
+			plainInput = 0
+		}
 		m.Stats.InputCost = (float64(details.CachedTokens)*modelPrice.CacheRead +
-			float64(usage.PromptTokens)*modelPrice.Input +
+			float64(plainInput)*modelPrice.Input +
 			float64(writeCached)*modelPrice.CacheWrite) * 1e-6
 	} else {
```

> ⚠️ 注意：这个改法依赖"`PromptTokensDetails != nil` 时 `PromptTokens` 含缓存"这一 axonhub 事实。**非 Anthropic 渠道（如 OpenAI）的 `PromptTokens` 本身就含 `CachedTokens`**，非 anthropic 分支（`else`）原本已经做了 `PromptTokens - CachedTokens`，逻辑是对的。所以本缺陷仅限 `writeCached > 0` 分支。

---

### W1-3：`validateLLMRequest` 实际不生效，旧校验语义整体丢失

- **位置**：`internal/relay/llm.go:102-105`

- **通俗解释**：

  ```go
  func validateLLMRequest(req *llm.Request) error {
  	return validator.New().Struct(req)
  }
  ```

    axonhub 的 `llm.Request` 字段标签写的是 `` `validator:"required"` ``（复数缺 `e`，见 `model.go:51,54`），而 `go-playground/validator` 只认 `` `validate:"..."` ``。所以 `Struct()` **永远返回 nil**，这个函数等于空操作。

    同时，旧实现 `InternalLLMRequest.Validate()`（`git show 12a91825^:internal/transformer/model/model.go`）做了三件这里全丢掉的事：
    1. `model == ""` → 报错；
    2. `messages` 与 `input` **互斥**校验（同时给或都不给都报错）；
    3. chat 请求时调用 `fillMissingToolCallIDsFromToolMessages()` 补齐 `tool_call_id`。

- **💣 不改会怎么样**：
    - 客户端传 `{"model":""}` 会被放行到 relay 循环里，一路走到上游才失败，日志里出现"channel xxx failed"这种看不出根因的失败，并且**消耗一次熔断计数**；
    - `fillMissingToolCallIDsFromToolMessages` 丢失是更实际的问题：部分客户端（历史版本 SDK、自研网关）发 tool 消息时不带 `tool_call_id`，旧版本会补上，新版本原样转发给上游，上游 API（OpenAI 严格校验）会 400。
    - 注释"与旧 InternalLLMRequest.Validate 一致"是**误导性陈述**。

- **✨ 改了会怎么样**：恢复入站参数校验与 tool_call_id 兼容行为，把明显非法的请求挡在 400。

- **🧪 复现条件**：
    - `POST /v1/chat/completions` body `{"model":""...}` → 期望 400，当前会进入转发流程；
    - `POST /v1/chat/completions` body 含 `{"role":"tool","content":"..."}` 无 `tool_call_id` → 上游 400。

- **证据（探针实测）**：

  ```
  [embedding]   validator.Struct err = <nil>
  [chat]        validator.Struct err = <nil>
  [chat-empty]  validator.Struct err = <nil>     <-- model 为空、messages 为空都不报错
  ```

    `go doc` 确认 axonhub tag 是 `validator:"required,min=1"` / `validator:"required"`（`model.go:51,54`），与 `validate` 不匹配。

- **🛠️ 建议 diff**（把校验做成显式逻辑，不依赖第三方 tag 是否生效）：

```diff
--- a/internal/relay/llm.go
+++ b/internal/relay/llm.go
@@
-// validateLLMRequest 校验统一请求（沿用 validator tag，与旧 InternalLLMRequest.Validate 一致）。
-func validateLLMRequest(req *llm.Request) error {
-	return validator.New().Struct(req)
-}
+// validateLLMRequest 校验统一请求。
+// 注意：axonhub/llm 的字段标签是 `validator:"..."`（不是 `validate:"..."`），
+// go-playground/validator 不识别，直接 Struct() 恒返回 nil，因此这里改为显式校验。
+func validateLLMRequest(req *llm.Request) error {
+	if req == nil {
+		return fmt.Errorf("request is required")
+	}
+	if req.Model == "" {
+		return fmt.Errorf("model is required")
+	}
+	isEmbedding := req.Embedding != nil
+	isChat := len(req.Messages) > 0
+	if isEmbedding && isChat {
+		return fmt.Errorf("cannot specify both messages and input")
+	}
+	if !isEmbedding && !isChat {
+		return fmt.Errorf("either messages or input is required")
+	}
+	return nil
+}
```

> `fillMissingToolCallIDsFromToolMessages` 的等价实现需要在 `llm.Message` 上重写（字段名与旧模型不同），建议单独评估是否必需；若不做，请把注释里的"与旧 InternalLLMRequest.Validate 一致"改掉。

---

## 🟡 潜在风险与不合理之处

### W1-4：`truncateUpstreamBody` 按字节截断中文

- **位置**：`internal/relay/relay.go:392-409`
- **具体触发场景**：上游返回的中文错误体超过 2000 字节，且第 2000 字节落在某个 3 字节汉字的中间。`s[:2000]` 会切出非法 UTF-8，JSON 序列化进 `RelayLog.Error` 时产生 `\ufffd` 或整段乱码。
- **影响面**：仅日志可读性，不影响正向链路，故定 P2。
- **建议 diff**：

```diff
 	if len(s) > maxLen {
-		s = s[:maxLen] + "...(truncated)"
+		// 按字节截断可能切断多字节字符（中文/emoji），回退到最近的合法 UTF-8 边界。
+		cut := maxLen
+		for cut > 0 && !utf8.RuneStart(s[cut]) {
+			cut--
+		}
+		s = s[:cut] + "...(truncated)"
 	}
```

（需 `import "unicode/utf8"`）

### W1-5：`relayAttempt.hcReq` 是死字段

- **位置**：`internal/relay/type.go:110`（注释"供流式转换复用"）、赋值点 `relay.go:363` 与 `passthrough.go:69`
- **具体触发场景**：读代码的人会以为 `handleStreamResponse` 复用了这个字段，但实际它接收的是入参 `hcReq`：

  ```go
  func (ra *relayAttempt) handleStreamResponse(ctx context.Context, hcReq *httpclient.Request) error
  ```

    `ra.hcReq` 全程没有读取点（`git grep -n "\.hcReq" -- internal/` 只有两处赋值）。
- **性质**：迁移期遗留的死字段 + 与注释不符。按规范"预先存在的死代码不删，但要提示"——这里字段是本 PR 新增的，属于自己造成的混乱，建议清理。
- **建议 diff**：删除 `type.go:110-111` 的字段与 `relay.go:363` / `passthrough.go:69` 的赋值。

### W1-6：`filterResponseForLog` 注释与实现不一致

- **位置**：`internal/relay/metrics.go:230`
- **具体触发场景**：注释写"过滤掉 MultipleContent 中的图片数据和 Audio 数据"，但 diff 同时删掉了 `c.Images = nil`（`llm.Message` 无 `Images` 字段，`go doc` 已确认）。这是迁移时的注释未收敛，会误导后续维护者以为还有 images 需要处理。
- **性质**：注释准确性问题，非行为缺陷。
- **建议**：把注释改为"过滤掉 MultipleContent 中的图片数据与 Audio 数据（axonhub 统一模型无独立 Images 字段）"，或保留现状但知悉。

---

## ✅ 已验证无问题

1. **outbound 类型映射完整**：`getOutbound` 覆盖 6 种 `OutboundType` 且 `default` 返回 `fmt.Errorf("unsupported channel type: %d")`，`TestGetOutboundAllTypes` 实测 6 种都有非空 `APIFormat()`，未知类型（999）正确报错。
2. **inbound 类型映射完整**：4 种入站端点（chat/responses/anthropic/embedding）都有单例 transformer，`getInbound` 的 `default` 返回 nil 并由 `parseRequest` 转成 400。
3. **接口替换调用点全部到位**：`git grep "InternalLLMRequest\|InternalLLMResponse"` 只剩注释，无编译期残留；`IsEmbeddingRequest()` → `llmReq.Embedding != nil`（`relay.go:141`）语义等价。
4. **错误链保留正确**：`sendRequest` / `sendStreamRequest` 用 `%w` 包裹 `*httpclient.Error`，`errors.As` 仍可命中（`fmt.Errorf("%w | upstream body: %s", hcErr, ...)`）。
5. **`a6a5be4` 去缓存正确**：`getOutbound` 每次重建 transformer，注释与实现一致（构造时固化 baseURL/key，缓存会导致改配置后仍打旧地址）。
6. **`e07c415` 上游错误体上抛生效**：`httpclient.Error.Body` 已在 `client.go:308/399` 读取（`MaxErrorBodySize` 限流），`truncateUpstreamBody` 确实能拿到非空 body。

---

## 🚫 已排除的噪音（不计入结论）

- **`gofmt -l` 有输出**：`gofmt -l internal cmd` 输出 20 个文件。核查基线（`12a91825^`）后确认：`internal/relay/type.go`、`internal/model/log.go` 在迁移前就已不 gofmt，其余多为本仓库整体风格（字段对齐、import 分组不符合 gofmt 期望）。**这是全仓存量问题，不是 16 个提交引入的**，按"不对历史代码提重构建议"不计入缺陷。仅提一句：无 `gofmt` 门禁的 CI 会让此类漂移持续累积，可在后续单独加门禁。
- **`ab23db3` / `1fc450f` 的 locale 整体重排**：`git log --numstat` 显示两提交各 707/716 行上下改动，但 `git diff -w 12a91825^..HEAD -- web/public/locale/` 只剩 **18 行真实改动**（3 个文件各 18 行），纯缩进重排，不计入缺陷。
- **`287b2c1` 的测试"假通过"**：`TestStreamRoundTrip` 只断言 `n > 0`，不断言内容字段，属弱断言；但它确实覆盖了 outbound→inbound 的流式接线，不属于"假通过"（真实失败会因 `n == 0` 报错）。作为回归测试可接受，仅记录。

---

## 📊 门禁结果

执行前后各记一次 `git status --short`，前后一致（仅工作区既有未提交项 `go.mod`/`go.sum`/未跟踪文件），门禁未改动工作区。

| 门禁 | 命令 | 结果 | 备注 |
| --- | --- | --- | --- |
| 编译 | `go build ./...` | ✅ 无输出 | exit 0 |
| 静态检查 | `go vet ./...` | ✅ 无输出 | exit 0 |
| 单测 | `go test ./...` | ✅ 全绿 | `internal/relay` 实测 `ok ... 1.553s`；含 `TestGetOutboundAllTypes`、`TestDetectStreamError`、`TestStreamRoundTrip` 等全部 PASS |
| 格式 | `gofmt -l internal cmd` | ⚠️ 20 个文件 | 归为存量噪音，见上 |
| 前端类型 | `npx tsc --noEmit` | ✅ 无输出 | 本波次相关改动未破坏类型 |
| 前端 lint | `npm run lint` | ⚠️ 6 error / 13 warning | 全部位于本波次未触碰文件（`animate-ui/*`、`BatchImportModal`、`ModelTestDialog`、`QuickCreateDialog`、`Info.tsx`），与 16 个提交无关 |
| 语言包 | `node tmp/check_locale.js` | ✅ 缺失=0、多余=0 | `zh_hant`/`en` 与 `zh_hans` 完全一致 |

---

## ⚠️ 范围外提示（不影响本次结论）

- 工作区未提交改动：`go.mod` / `go.sum`（`bytedance/sonic` 1.14.2 → 1.15.3）。**按约定不计入本次结论**；上述门禁均在该状态上通过，说明该升级不破坏编译/测试。
- 未跟踪文件：`.gitattributes`、`.stfolder/`、`.stignore`、`build.bat`、`delete/`、`octopus-llm-migration-plan.md`、`tmp/`。同样不计入结论。

---

## 🧾 临时产物

- `tmp/probe/`：本波次使用的 3 个定向探针（static 中间件行为、`buildPassthroughBody` 空 body、`validateLLMRequest` 校验失效）。审查结束后保留在 `tmp/` 供复跑（`go run ./tmp/probe` 需按需替换 `main.go` 内容）。
- `tmp/gofmtbase/`：为验证 gofmt 噪音是否为存量问题而从基线提取的对照文件。
- `tmp/check_locale.js`：语言包 key 集合校验脚本，已在根 `CLAUDE.md` 中登记为复跑方式。
