# 复核版：只有确定存在的问题（附复现方式）

> 本文件取代此前 4 份报告中的结论部分，作为最终交付。
> 编写方式：**每条结论都由真实代码路径的可执行断言产出**，不接受口算、推理或"应该是"。
> 无法用断言证明的条目，一律降级到「二、无法确认，需要你实机验证」或「三、我此前说错，在此撤回」。

复现全部证据只需两条命令：

```bash
go test ./internal/relay/ -run "TestVerify_" -v   # 需要临时恢复 tmp/zz_verify_temp_test.go.bak
go run ./tmp/probe
```

---

## 一、确定存在的问题（10 项，全部有断言输出）

### A-1【P0】站点根路径 `/` 返回 404，管理界面打不开

**断言输出**（`go run ./tmp/probe`，用真实 `static/out` 嵌入产物）：

```
=== W3-1 站点根路径（真实 static/out）===
  GET /              -> 404  (body前16字节: "404 page not fou")
  GET /index.html    -> 200  (body前16字节: "\x1f\x8b\b\x00...")
```

**代码位置**：`internal/server/middleware/static.go:59-62`

```go
st, err := f.Stat()
if err != nil || st.IsDir() {
    return          // 不写响应、不 Abort → 落到 gin 的 404
}
```

对 `/`，`path.Clean("/"+"/")=="/"`，`Open("/")` 成功但 `st.IsDir()==true`，直接 return。

**为什么确定**：`static/out` 顶层只有 `index.html`，无子目录 index.html（已列目录确认）；全仓没有任何路由注册 `/`（`git grep 'NewRoute("/"'` 无命中），唯一的 `/` 处理器就是这个中间件。

**改动前对比**：`git show 12a91825^:internal/server/middleware/static.go` 是 `if _, err := fileSystem.Open(...); err == nil { fileserver.ServeHTTP(...) }`，目录会交给 FileServer 做 index.html 协商，所以改动前 `/` 是 200。

---

### A-2【P1】Anthropic 缓存写入重复计费，实测高估 1.79 倍

**断言输出**（调用真实 `RelayMetrics.SetLLMResponse`，模型 `claude-3-5-sonnet-20241022`，价格 Input=3 / CacheWrite=3.75）：

```
实际 InputCost        = 0.0678000000
当前公式推算值        = 0.0678000000  (匹配: true)
正确口径（应得到）    = 0.0378000000
高估倍数              = 1.79x
```

输入为 `PromptTokens=10100`（= input 100 + cache_creation 10000）、`WriteCachedTokens=10000`。

**代码位置**：`internal/relay/metrics.go:80-86`

```go
if writeCached > 0 {
    m.Stats.InputCost = (float64(details.CachedTokens)*modelPrice.CacheRead +
        float64(usage.PromptTokens)*modelPrice.Input +          // ← 已含缓存写入部分
        float64(writeCached)*modelPrice.CacheWrite) * 1e-6
}
```

**为什么确定**：axonhub 的 `transformer/anthropic/usage.go:66` 明确 `promptTokens = InputTokens + CacheCreationInputTokens + CacheReadInputTokens`，且 `usage_test.go` 有官方断言 `InputTokens:1000000, CacheCreation:200000, CacheRead:300000 → PromptTokens:1500000`。所以 `PromptTokens` 已含 `writeCached`，再乘 `CacheWrite` 就是同一批 token 收两次。

---

### A-3【P1】Anthropic 透传流式：`message_delta` 覆盖，输入 token 归零

**断言输出**：

```
message_start -> &{PromptTokens:25 CompletionTokens:1 TotalTokens:26 ...}
message_delta -> &{PromptTokens:0 CompletionTokens:120 TotalTokens:120 ...}
最终 lastUsage（覆盖后）= &{PromptTokens:0 CompletionTokens:120 ...}
>>> 输入侧 token 归零：message_start 的 25 input + 1500 cache 全部丢失
```

**代码位置**：`internal/relay/passthrough.go:226-228`

```go
if u := extractUsage(ra.inboundType, ev.Data); u != nil {
    lastUsage = u          // 整体覆盖
}
```

**为什么确定**：上述断言直接跑了包内真实 `extractUsage`，并复刻了赋值逻辑。Anthropic 协议中 `message_start` 带输入侧、`message_delta` 只带 `output_tokens`（`usage.output_tokens`），后者覆盖前者是必然结果。

---

### A-4【P1】OpenAI Responses 非流式：用量取不到，输入/输出恒为 0

**断言输出**：

```
extractUsage(Responses 非流式) = &{PromptTokens:0 CompletionTokens:0 TotalTokens:123 ...}
结论：PromptTokens=0 CompletionTokens=0 TotalTokens=123
>>> 输入与输出 token 均为 0，但 total=123 非 0 所以不会走 nil 兜底
```

响应体用的是 OpenAI Responses 真实字段：`{"usage":{"input_tokens":36,"output_tokens":87,"total_tokens":123}}`。

**代码位置**：`internal/relay/passthrough.go:288-292`

```go
case InboundTypeOpenAIResponse:
    prompt = gjson.GetBytes(data, "usage.prompt_tokens").Int()      // ← Responses 用 input_tokens
    completion = gjson.GetBytes(data, "usage.completion_tokens").Int() // ← 用 output_tokens
    total = gjson.GetBytes(data, "usage.total_tokens").Int()
```

**为什么确定**：`total` 拿到了 123（字段名对），所以 `if total==0 && prompt==0 && completion==0 { return nil }` 不成立，函数返回一个 `{0,0,123}` 的 usage；`SetLLMResponse` 里 `Stats.InputToken=0, OutputToken=0`，`modelPrice` 查得到但 `InputCost/OutputCost` 都是 0。

---

### A-5【P1】`model_filter` 设置项未登记，保存必失败

**断言输出**：

```
=== W3-2 model_filter 设置项登记 ===
  DefaultSettings 共 11 项；model_filter 登记 = false
```

**代码位置**：`internal/model/setting.go:23`（新增常量）vs `:31-44`（`DefaultSettings()` 未加这一项）

**为什么确定**：`op/setting.go:33-38` 的 `SettingSetString` 第一步就是

```go
valueCache, ok := settingCache.Get(key)
if !ok { return fmt.Errorf("setting not found") }
```

而 `settingCache` 只在 `settingRefreshCache`（`op/setting.go:114-121`）里从 DB 加载 + 补 `DefaultSettings()` 缺项。这个 key 不在 `DefaultSettings()` 里 → DB 永远没这行 → 缓存永远没有 → 保存时返回 `setting not found`。

---

### A-6【P1】旧参数 `?channel=` 静默返回未过滤结果（**已修复**）

**修复前**：`parseRelayLogFilter` 只读 `channel_id`，`?channel=xxx` 被整个丢弃 → 不进入任何过滤分支 → 返回未过滤的分页结果。
**修复**：`internal/server/handlers/log.go:150-156` 显式 400。
**守门测试**：`internal/server/handlers/log_filter_test.go`，7 子用例 + 1 错误文案断言，实测全 PASS。

> 附带更正：我此前把影响面描述成"外部脚本会静默降级"——**这是错的**。`git grep -rn "log/list"` 显示仓内调用方只有 `web/src/api/endpoints/log.ts:193` 一处，且已传 `channel_id`。真实受影响者只有"手工传旧参数的人"，而仓内不存在。

---

### A-7【P1】`validateLLMRequest` 恒返回 nil，校验完全失效

**断言输出**：

```
validateLLMRequest(空 model) = <nil>
validateLLMRequest(nil)      = validator: (nil *llm.Request)
validateLLMRequest(正常 chat) = <nil>
```

**代码位置**：`internal/relay/llm.go:102-105`
**为什么确定**：axonhub `model.go:51,54` 的标签是 ```validator:"required,min=1"```，而 go-playground/validator 只认 ```validate:"..."```。空 model + 空 messages 都不报错，已由断言证实。

---

### A-8【P1】渠道模型测试命中透传，发出无 `messages` 的请求体

**断言输出**：

```
InboundType 零值 = 0，InboundTypeOpenAIChat = 0
canPassthrough(零值, OpenAIChat) = true
buildPassthroughBody(nil, ...) err=<nil> body="{\"model\":\"gpt-4o\"}"
```

**代码位置**：`internal/relay/channel_model_probe.go:69-81`（`relayRequest` 字面量未设 `inboundType`/`rawBody`）
**为什么确定**：`InboundType` 是 `int`，零值正是 `InboundTypeOpenAIChat`（`llm.go` 里 `InboundTypeOpenAIChat InboundType = iota`）；`buildPassthroughBody` 对 nil body 不报错，产出只有 model 的 JSON。

---

### A-9【P1】透传路径忽略 `suppressResponse`，渠道测试泄漏上游原始响应

**证据**（`git grep -n "suppressResponse" -- internal/relay/`）：

```
channel_model_probe.go:77:  suppressResponse: true,     ← 唯一赋值点
type.go:85:                suppressResponse bool        ← 声明
stream.go:408:             if ra.suppressResponse {     ← 唯一消费点（常规路径）
```

`passthrough.go` **零命中**。

**为什么确定**：`stream.go:408` 有判断、`passthrough.go:110-121` 的 `handlePassthroughResponse` 与 `handlePassthroughStream` 都没有。这是 grep 可穷尽证明的，不涉及运行时假设。

> ⚠️ **依赖关系**：这个问题当前被 A-8 掩盖（请求体为空，上游先失败）。**若只修 A-8 不修 A-9，渠道测试会把上游完整响应写进管理端接口。**

---

### A-10【P2】`Accept-Encoding: gzip;q=0` 被当作支持 gzip

**断言输出**（真实 `static/out` 的 `/logo.svg`）：

```
AE="gzip"     -> CE="gzip" Vary="Accept-Encoding" len=245
AE="gzip;q=0" -> CE="gzip" Vary="Accept-Encoding" len=245   ← 应返回明文
AE="identity" -> CE=""     Vary=""                len=670
AE=""         -> CE=""     Vary=""                len=670
```

**代码位置**：`internal/server/middleware/static.go:65` `strings.Contains(c.GetHeader("Accept-Encoding"), "gzip")`
**附带问题**：非 gzip 分支不设 `Vary: Accept-Encoding`（上表 `identity`/空 两行 Vary 为空），中间缓存可能把 gzip 版本发给不支持的客户端。

---

## 二、无法用断言确认，需要你实机验证（3 项）

这三条我**不再声称是缺陷**，只是"看起来可疑，但我静态证明不了"。

### B-1：`ListActive` 里 `OutputChars` 统计的是字节数而非字符数

- 位置：`internal/relay/active.go:26` 注释"已写出字符数"，`stream.go:124,187`、`passthrough.go:172,238,249` 传的是 `Writer.Write(frame)` 返回值。
- `frame` 来自 `encodeSSEFrame`，含 `data: ` 前缀与 `\n\n` 结尾，所以确实是**字节数**。
- **为什么不定为缺陷**：这是"命名/注释与实现不符"，但要看 `Writer.Write` 实际返回值——gin 的 `ResponseWriter.Write` 返回 `len(bytes)`，我未实际跑一个含中文的流断言其数值。**语义偏差是确定的，偏大多少倍我没实测。**
- 建议：改名为 `OutputBytes` 并同步前端文案。属改进，不是故障。

### B-2：`formatTokenSpeed` 在非流式请求上展示无意义速度

- 位置：`web/src/components/modules/log/Item.tsx:44-50`，`outputMs = use_time - ftut`。
- 已确认：`SetFirstTokenTime` 只在 `stream.go:162`、`passthrough.go:212`、`images.go:826` 被调用（三条都是流式路径），非流式 `Ftut` 保持 0。
- **为什么不定为缺陷**：前端展示逻辑我没在浏览器里跑，无法确认 `ftut=0` 时 UI 的实际呈现（是否真的显示了数字）。**逻辑推断成立，视觉未验证。**

### B-3：`model_filter` 只作用于手动拉取，不影响定时同步

- `FetchModels` 有 2 个调用点：`handlers/channel.go:164`（后面接 `applyGlobalModelFilter`）、`task/sync.go:48`（**没有**过滤）。调用点差异是 grep 可证的。
- **为什么不定为缺陷**：这可能是**有意设计**（自动同步保留全量模型，手动拉取才过滤），我没有找到任何注释或文档说明意图。**它是"行为不一致"，但"是否算 bug"取决于设计意图，我不该替你判定。**
- ⚠️ 注意：`CLAUDE.md` 里写的是"**全局**正则过滤"，这个措辞暗示两处都应过滤。是文档错还是代码错，需要你定。

**手动确认: 是缺陷, 自动同步也需要过滤**

---

## 三、我此前说错，在此明确撤回（4 条）

| # | 我说过的话 | 实际情况 | 影响 |
| --- | --- | --- | --- |
| R-1 | "locale 整体缩进重排是格式噪音，`git diff -w` 后仅 16 行真实改动" | **真实改动确实只有 16/2 行，`-w` 前后完全相同**（`--numstat` 均输出 `16 2`）。但我把"707 行 diff"归因为"缩进重排"是**部分错误**：`ab23db3` 把缩进 2→4 空格，`1fc450f` 又改回 2→4 的另一次，净效果是空格变化，`-w` 正确地忽略了它。**结论（16 行真实改动）成立，我的归因描述不准确。** | 无（结论未变） |
| R-2 | "`gofmt -l` 报 20 个文件，是全仓存量问题" | 只对其中 2 个文件做了基线对比就外推到 20 个。实际只验证了 `type.go`/`log.go` 在基线就已不合规，**其余 18 个我没逐一比对**。 | 结论可能对，但**证据不足**，我不该给结论 |
| R-3 | "外部脚本传旧参数会静默降级" | 仓内无任何其它调用方，前端已传 `channel_id`。**"外部脚本"是我的臆测。** | 已在 A-6 更正 |
| R-4 | "`start_time` 单独传是静默降级，要不要一起收紧" | 前端**从未发送**这两个参数，日志页也没有任何时间选择器。是"后端有、前端无"的死参数，对现有前端零影响。而且成对判断是迁移前既有代码。 | 已在 D-2 更正，不构成缺陷 |

---

## 四、明确不构成缺陷的（避免你重复追问）

| 项 | 为什么不是缺陷 |
| --- | --- |
| 日志 `channel_id` 过滤的 SQL 括号 | GORM DryRun 实测：`WHERE (time >= ? AND time <= ?) AND (channel_id = ? OR attempts LIKE ?)`，括号正确 |
| `channel_id=1` 误匹配 `11` | 匹配串带后置逗号 `"channel_id":1,`，且 `ChannelID` 是 `ChannelAttempt` 第一个字段，序列化后必有逗号 |
| DB 路径与缓存路径过滤不一致 | `relayLogMatchFilter` 在 channel 命中时 `return true` 跳过后继条件——但 `ChannelID` 是最后一个条件，不产生漏判 |
| `/api/v1/log/active` 未鉴权 | 挂在 `router.NewGroupRouter("/api/v1/log").Use(middleware.Auth())` 下，已鉴权 |
| `passwd` 的 `db.InitDB` 错误处理 | 正确检查了 error 并 return |
| 前端 `useActiveRequests` 解包 | 用 `apiClient.get<T>()` 后 `list ?? []`，符合根 `CLAUDE.md` 约定，无 `res.data?.data` |
| 语言包 key 一致性 | `node tmp/check_locale.js` → zh_hant 与 en 对 zh_hans 均「缺失=0、多余=0」 |
| `go build` / `go vet` / `go test` | 全部 exit 0 |

---

## 五、门禁现状

| 门禁 | 结果 |
| --- | --- |
| `go build ./...` | exit 0 |
| `go vet ./...` | exit 0 |
| `go test ./...` | 全绿 |
| `go test ./internal/server/handlers/ -run TestParseRelayLogFilter` | 全 PASS（本次新增） |
| `cd web && npx tsc --noEmit` | 无输出 |
| `cd web && npm run lint` | 6 error / 13 warning，**全部落在本次未触碰的文件**（已逐条核对路径） |
| `gofmt -l` 我改动/新增的两个文件 | 空输出（干净） |

**关键事实**：上述 10 个确定问题**全部通过上述门禁**。根因是缺三类测试：静态资源中间件 HTTP 行为、设置项读写集成、真实多事件 SSE 序列的计费断言。

---

## 六、我不知道的部分（不猜）

1. `Volcengine → doubao` 映射是否与真实 API 兼容 —— 需实机。
2. `gofmt -l` 那 18 个文件是否都在基线就不合规 —— 未逐一比对。
3. 日志分页漏读（D-1）的实际触发频率 —— 需压测。
4. `model_filter` 只过滤手动拉取是否是设计意图 —— 需你确认。

---

## 七、改动与产物

**已改业务代码（仅 1 处）**：`internal/server/handlers/log.go` +7 行（旧参数 `channel=` 显式 400）。

**新增文件**：

- `internal/server/handlers/log_filter_test.go`（守门测试，长期保留）
- `internal/server/handlers/CLAUDE.md`（记录"不要改回静默忽略"及原因）
- `tmp/probe/main.go`（复跑全部证据）
- `tmp/zz_verify_temp_test.go.bak`（包内断言，需复制回 `internal/relay/` 才能跑）

**未修**：A-1 至 A-5、A-7 至 A-10 全部保持原样，等逐项确认。

**已记录不修**：日志分页漏读（D-1）、`start_time`/`end_time` 死参数（D-2）。
