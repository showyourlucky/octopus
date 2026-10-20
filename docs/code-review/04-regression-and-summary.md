# 波次 4 报告：文档/记忆一致性与全局回归汇总（`54dc241`）

## 结论速览

**必修 0 项 / 潜在风险 6 项（P2）/ 验证通过 5 项**

本波次不产生新的 🔴 缺陷；产出是**跨波次汇总索引**（见下节）、文档准确性核对、死代码/残留引用反查、对外契约变更清单，以及最终门禁结果。

---

# 📋 汇总索引：本次 16 提交的全部必修项

| 编号 | 级别 | 位置 | 一句话结论 | 建议动作 |
| --- | --- | --- | --- | --- |
| **W3-1** | 🔴 **P0** | `internal/server/middleware/static.go:59-62` | 目录请求直接 `return`，**站点首页 `/` 变成 404，整个管理界面打不开** | 目录请求交回 `fileServer`（3 行改动） |
| W1-1 | 🔴 P1 | `internal/relay/channel_model_probe.go:69` | 渠道模型测试命中透传后发出无 `messages` 的请求体，测试必然 4xx 且污染熔断/自动禁用 | 补 `inboundType` + `len(rawBody) > 0` 守卫 |
| W2-3 | 🔴 P1 | `internal/relay/passthrough.go:110-121` | 透传忽略 `suppressResponse`，渠道测试会把上游原始响应写给管理端 | **必须与 W1-1 同时修**，否则修好 W1-1 会引爆此项 |
| W1-2 | 🔴 P1 | `internal/relay/metrics.go:66-91` | Anthropic 缓存写入被重复计费，实测高估可达 79% | 计费前扣掉 `CachedTokens + writeCached` |
| W2-1 | 🔴 P1 | `internal/relay/passthrough.go:191-202` | Anthropic 透传流式 `message_delta` 覆盖 `lastUsage`，输入 token 与缓存 token 归零 | 合并而非覆盖（`mergeUsage`） |
| W2-2 | 🔴 P1 | `internal/relay/passthrough.go:283-305` | OpenAI Responses 非流式用量取不到（字段名错），请求**完全不收费** | 改读 `input_tokens`/`output_tokens` |
| W3-2 | 🔴 P1 | `internal/model/setting.go:23` | `model_filter` 未登记进 `DefaultSettings()`，保存返回 500，**特性完全不可用** | 补一行默认值 |
| W3-3 | 🔴 P1 | `internal/server/handlers/channel.go:170` | `model_filter` 不作用于定时同步，与"全局过滤"承诺不符 | 下沉到 `helper.FetchModels` |
| W3-4 | 🔴 P1 | `internal/server/middleware/static.go:65` | `Accept-Encoding: gzip;q=0` 被当成支持 gzip，客户端收到解不开的响应体 | 正确解析 q 值 |
| W1-3 | 🔴 P1 | `internal/relay/llm.go:103` | `validateLLMRequest` 因 tag 名不匹配而**恒返回 nil**，说明与"与旧实现一致"不符，tool_call_id 补全丢失 | 改显式校验 |
| W1-4 | 🟡 P2 | `internal/relay/relay.go:392-409` | `truncateUpstreamBody` 按字节截断中文产生乱码 | 回退到 UTF-8 边界 |
| W1-5 | 🟡 P2 | `internal/relay/type.go:110` | `relayAttempt.hcReq` 是死字段（只写不读） | 删除 |
| W1-6 | 🟡 P2 | `internal/relay/metrics.go:230` | `filterResponseForLog` 注释仍写"过滤 images"，实现已删 | 更新注释 |
| W2-4 | 🟡 P2 | `internal/relay/passthrough.go:254-270` | reasoning-only 流被判"无有效内容"，与常规路径判定不一致 | 接受 `reasoning_content` |
| W2-5 | 🟡 P2 | `internal/relay/passthrough.go:56` | `sjson` 对非法 JSON 静默产出 `{"model":"x"}` | 前置 `json.Valid` |
| W2-6 | 🟡 P2 | `passthrough.go:126-249` vs `stream.go:55-187` | 两条流式路径平行实现，已实际产生分歧 | 抽公共函数（技术债） |
| W2-7 | 🟡 P2 | `internal/relay/passthrough.go:120` | 非流式透传日志里看不到回复内容 | 存原始 body |
| W3-5 | 🟡 P2 | `internal/server/middleware/static.go:70-95` | 每次请求实时 gzip，666KB 文件单次 13.7ms | 启动时预压缩缓存 |
| W3-6 | 🟡 P2 | `internal/server/middleware/static.go:78-93` | gzip 分支 `Range` 返回的 `Content-Range` total 是压缩后长度 | 关闭 `Accept-Ranges` |
| W3-7 | 🟡 P2 | `internal/relay/active.go:96-110` | `OutputChars` 实际是 SSE 帧字节数，前端"字符数"偏大 20~30 倍 | 改名 `OutputBytes` |
| W3-8 | 🟡 P2 | `web/src/components/modules/log/Item.tsx:45` | 非流式日志展示无意义的 token/s | `ftut <= 0` 时返回 null |
| W3-9 | 🟡 P2 | `cmd/passwd.go:31` | 密码进 shell history / 进程列表 | 加 stdin 交互兜底 |
| W4-1..6 | 🟡 P2 | 见下文"文档准确性" | `CLAUDE.md` / `internal/relay/CLAUDE.md` 有 6 处与代码不符 | 逐条修正 |

**必修合计：P0×1、P1×9、P2×14。**

**建议修复顺序**（考虑依赖关系）：
1. W3-1（首页 404，阻断所有其他验证）
2. W3-2 + W1-1 + W2-3（三个一组：`model_filter` 生效、渠道测试能跑、且不泄漏上游响应）
3. W2-1 + W2-2 + W1-2（计费三件套，一起验证）
4. W3-4 + W1-3 + W3-3
5. 其余 P2

---

## 🔍 文档/记忆准确性核对（`54dc241`）

全部 6 处不一致均为**文档描述与代码实际行为不符**，属记忆污染——后续维护者依此行动会踩坑。

### W4-1：`internal/relay/CLAUDE.md:42` 函数名错误

- **文档**："入站协议与渠道出站类型一致时（`isPassthrough`）跳过统一模型两次转换"
- **代码实际**：函数名是 `canPassthrough`，`git grep -n "isPassthrough"` 在整个仓库**只有 `CLAUDE.md` 自己两处**（`:42`、`:44`）。
- **后果**：按文档 grep `isPassthrough` 找不到任何实现。
- **建议**：把两处 `isPassthrough` 改为 `canPassthrough`。

### W4-2：`internal/relay/CLAUDE.md:7` 引用已删除的类型

- **文档**："协议差异统一依赖 outbound adapter 先把 ... 流事件映射到 `InternalLLMResponse`"
- **代码实际**：`InternalLLMResponse` 已随 `internal/transformer/` 整体删除，现为 `llm.Response`（`git grep -n InternalLLMResponse` 只命中该文档行）。
- **建议**：改为 `llm.Response`。

### W4-3：根 `CLAUDE.md:51` 引用已删除的类型

- **文档**："`InternalLLMRequest.PromptCacheKey` 必须是 `*string` ..."
- **代码实际**：`InternalLLMRequest` 已删除；现类型是 `llm.Request`，`PromptCacheKey` 仍是 `*string`（`model.go:130` `PromptCacheKey *string \`json:"prompt_cache_key,omitzero"\``），**这条经验本身依然有效**，只是类型名过时。
- **建议**：把 `InternalLLMRequest` 改为 `llm.Request`，保留经验内容（这正是"记忆"的价值）。

### W4-4：根 `CLAUDE.md` 新段落称 `model_filter` 是"全局"过滤

- **文档**："渠道拉取模型列表时的全局正则过滤"、"只在 `fetchModel` 拉列表时过滤，不影响已保存的渠道模型"
- **代码实际**：确实只在 `fetchModel` 生效——**但同一段里"全局"与"只在 fetchModel"自相矛盾**，且未说明定时同步（`internal/task/sync.go:48`）不过滤。这与 W3-3 是同一个问题的两面。
- **建议**：修好 W3-3 后，把文档改为"手动拉取与定时同步都过滤"；若不修 W3-3，则把"全局"改为"仅手动拉取"。

### W4-5：根 `CLAUDE.md` 的 `model_filter` 校验描述不成立

- **文档**："使用 `regexp2`（ECMAScript 模式）编译，非法正则返回 `400`"
- **代码实际**：`fetchModel` 里 `applyGlobalModelFilter` 确实会在非法正则时返回 400；但 `model.Validate()`（`internal/model/setting.go:58` 起）**没有 `SettingKeyModelFilter` 分支**，所以非法正则**能存进库**（如果 W3-2 修好后），只是每次拉取模型时才报 400。语义上"保存时校验"与"使用时校验"不同。
- **建议**：文档补一句"保存时不校验，拉取模型时才校验并返回 400"，或在 `Validate()` 里补校验使其名副其实。

### W4-6：`internal/relay/CLAUDE.md:46` 与 `active.go` 注释的"字符数"表述

- **文档/注释**：`active.go:26` 注释"已写出字符数（流式累计）"、`CLAUDE.md:45` "流式写出行时累加 `OutputChars`"
- **代码实际**：累加的是 `Writer.Write(encodeSSEFrame(ev))` 返回的字节数（见 W3-7）。
- **建议**：随 W3-7 一并改为"字节数"。

> ✅ 文档中**准确**的部分（已验证）：`middleware.Auth()` 保护 `/active`（`handlers/log.go:22`）；"登记表不能用于并发控制或取消"（代码确实只读展示）；locale key 校验方式 `node tmp/check_locale.js`（脚本已创建并跑通）；"改密码后必须重启服务才生效"（`passwd` 只写库，运行中进程的 user 缓存在 `op.UserInit`）；"`ParamOverride`/query 透传/`detectStreamError` 在透传路径仍生效"（`passthrough.go:65-72` 三个调用都在）。

---

## 🔍 死代码与残留引用反查

| 反查项 | 命令 | 结果 |
| --- | --- | --- |
| `internal/transformer` | `git grep -n "internal/transformer"` | ✅ 仅 2 处**注释性说明**（`internal/model/channel.go:10`、`internal/relay/llm.go:4`），无代码依赖 |
| `InternalLLMRequest` / `InternalLLMResponse` | `git grep -n` | ⚠️ 3 处，全在**文档/注释**里（`CLAUDE.md:51`、`internal/relay/CLAUDE.md:7`、`llm.go:102`）→ 见 W4-2/W4-3 |
| `AnthropicUsage` | `git grep -n` | ✅ 0 处，已彻底移除 |
| `CacheCreationInputTokens` | `git grep -n` | ✅ 0 处，已彻底移除（改为 `WriteCached*`） |
| `outbound.OutboundType*` | `git grep -n "outbound\.Outbound"` | ✅ 0 处，全部改为 `model.OutboundType*` |
| `filter.Channel`（旧字段） | `git grep -n "filter.Channel\b"` | ✅ 0 处，已全部改为 `ChannelID`，无残留调用点 |
| `isPassthrough` | `git grep -n` | ⚠️ 2 处，全在 `internal/relay/CLAUDE.md` → 见 W4-1 |

**结论**：代码层清理干净，残留只在文档层（这正是 `54dc241` 该修而未修的）。

---

## 🔍 对外契约变更清单（合并本次全部行为变更）

| # | 变更 | 位置 | 兼容层 | 影响 |
| --- | --- | --- | --- | --- |
| 1 | `GET /api/v1/log/list` 的 `channel` 查询参数 → `channel_id`（名称→ID） | `handlers/log.go:144-156` | ✅ 已加 | **破坏性**（名称→ID）。原实现会**静默忽略**旧参数并返回全量日志；**已修复**为显式 `400` + 指明替代参数。前端已同步（`log.ts:188` 传 `channel_id`），仓内无其它调用点 |
| 2 | `model.RelayLogListFilter.Channel *string` → `.ChannelID *int` | `model/log.go:52` | ❌ 无 | Go API 破坏性变更；仓内无残留调用点（已验证） |
| 3 | 新增 `GET /api/v1/log/active` | `handlers/log.go:34-37` | ✅ 新增 | 在 `middleware.Auth()` 组内，需鉴权 |
| 4 | 新增设置项 `model_filter` (`SettingKeyModelFilter`) | `model/setting.go:23` | ⚠️ 半成品 | 见 W3-2：未登记默认值 → 完全不可用 |
| 5 | 新增 CLI `octopus passwd <password>` | `cmd/passwd.go` | ✅ 新增 | 与 `start` 共用 `--config`（各自注册，无冲突） |
| 6 | `getOutbound` 不再缓存 transformer | `relay/llm.go:70-90` | ✅ 内部实现 | 修掉了"改渠道配置后仍走旧 baseURL/key"的 bug；每次构造开销极小 |
| 7 | 入站 body 解析失败 `500` → `400` | `relay/relay.go:328-334` | ✅ 修正 | 客户端协议错误不再误报为服务端故障 |
| 8 | `RelayLog.Error` 新增上游 body 片段（截断 2000 字节） | `relay/relay.go:376-378` | ✅ 增强 | DB 字段变长；中文可能乱码（W1-4） |
| 9 | 渠道类型 `OutboundType` 从 `internal/transformer/outbound` 移到 `internal/model` | `model/channel.go:9-25` | ❌ 无 | 包路径破坏性变更，仓内已全部改完 |
| 10 | 静态资源新增 gzip 压缩 | `middleware/static.go` | ⚠️ 有缺陷 | 首页 404（W3-1）、`q=0` 误判（W3-4） |

**已修复（本次落地）**：`parseRelayLogFilter` 现在显式拒绝旧参数 `?channel=xxx` 并返回 400（错误信息指明改用 `channel_id`），不再静默返回全量日志。守门测试见 `internal/server/handlers/log_filter_test.go`（7 个子用例 + 1 个错误文案断言）。仓内实际调用 `/api/v1/log/list` 的只有 `web/src/api/endpoints/log.ts:193` 一处，且已传 `channel_id`，因此本次改动不影响前端。`start_time`/`end_time` 必须成对传入是迁移前既有行为（`12a91825^` 已如此），未在本次引入，不擅自改动。

---

## 🚫 已排除的噪音（最终确认）

1. **locale 整体重排**：`ab23db3`（en 707/-702、zh_hans 707/-702）+ `1fc450f`（各 716/-716），`git diff -w 12a91825^..HEAD -- web/public/locale/` 后真实改动仅 **18 行/文件**（3 文件共 54 行）。**格式噪音，不占缺陷名额。**
2. **`gofmt -l internal cmd` 输出 20 个文件**：与基线 `12a91825^` 对比后确认 `internal/relay/type.go`、`internal/model/log.go` 迁移前就已不合规，其余为仓库既存风格漂移。**属存量问题，不对历史代码提重构建议。**
3. **`npm run lint` 6 error / 13 warning**：逐条核对路径，全部落在本次未触碰的文件。
4. **`287b2c1` 的弱断言测试**：`TestStreamRoundTrip` 只断言 `n > 0`，但仍能捕捉"根本产不出事件"的破坏性回归，属可接受的冒烟测试层级，不算"假通过"。

---

## 📊 最终门禁结果（全量重跑）

| 门禁 | 命令 | 结果 | 备注 |
| --- | --- | --- | --- |
| 编译 | `go build ./...` | ✅ exit 0，无输出 | |
| 静态检查 | `go vet ./...` | ✅ exit 0，无输出 | |
| 单测（全仓） | `go test ./...` | ✅ exit 0 | `helper`/`model`/`op`/`relay`/`relay/balancer`/`task` 全 ok |
| 单测（relay 单独） | `go test ./internal/relay/ -v` | ✅ `ok ... 1.553s` | 12 个测试全 PASS |
| 格式 | `gofmt -l internal cmd` | ⚠️ 20 文件 | 存量噪音（见上） |
| 前端类型 | `cd web && npx tsc --noEmit` | ✅ 无输出 | |
| 前端 lint | `cd web && npm run lint` | ⚠️ 6 error / 13 warning | 全在未触碰文件 |
| 语言包 | `node tmp/check_locale.js` | ✅ 缺失=0、多余=0 | zh_hant↔zh_hans、en↔zh_hans 双向一致 |

**门禁与结论的关系**：本次 10 个 P1 级缺陷**全部通过上述门禁**。根因是项目缺少三类测试：静态资源中间件的 HTTP 行为测试、设置项读写的集成测试、以及真实多事件 SSE 序列的计费断言（现有 `TestExtractUsage` 用的是单字段最小 JSON）。建议后续补这三类守门测试，尤其是"首页能打开"这种最基础的一条。

---

## 📌 已记录待办（本次不修，用户明确决定）

### D-1：日志分页在缓存刷写时漏读（既有代码，非本次引入）

- **位置**：`internal/op/log.go:220-244`（`RelayLogList` 的 cache + DB 两段 offset 拼接，关键在 `cacheCount` 与 `dbOffset`）
- **现象**：第 1 页从内存缓存取（`cacheCount=20`）。若两次翻页之间 `RelayLogAdd` 攒满 20 条触发 `relayLogFlushToDB`，缓存清空、`cacheCount` 变 0；第 2 页算 `dbOffset = offset - cacheCount = 20 - 0 = 20`，正好跳过刚刷入 DB 的那 20 条。
- **结果**：**漏读**（不是重复）。前端 `useLogs` 有 `seen` 去重（`log.ts:206` 起），能挡重复挡不住漏，表现为"往下翻日志中间少一截"。
- **定性**：offset 分页遇到翻页期间数据集增删的经典问题。`git show 12a91825^:internal/op/log.go` 确认该算法**迁移前已存在**，不在 16 提交范围内。
- **用户决定**：影响不大，暂不修（用户评审时决定）。
- **后续修复方向**（任选其一）：
  1. **游标分页**：`before_id` = 上一页最后一条的 `id`，彻底免疫插入/刷写漂移；需同步改前端 `useInfiniteQuery` 的 `getNextPageParam` 与 SSE 实时插入逻辑。
  2. **翻页前 flush 缓存**，或把 `cacheCount` 快照与 `dbOffset` 绑定到同一游标；改动小，但仍有窗口期。

### D-2：`start_time` / `end_time` 是后端死参数，前端从未接入

- **位置**：后端 `internal/server/handlers/log.go:49-72`（读参并校验）；前端 `web/src/api/endpoints/log.ts`（`useLogs` 的 `params` 未 set 这两个字段）
- **事实**：
  - 后端支持时间范围筛选，但**必须成对传入**，只传一个会被静默忽略（`if startTimeStr != "" && endTimeStr != ""`）。
  - 前端日志页**没有任何时间选择器**（`web/src/components/modules/log/` 下搜不到 `startTime`/`endTime`/DateRange/TimeRange）。
  - `LogListParams`（`log.ts:61-71`）声明了 `start_time?`/`end_time?`，但**全仓无人引用**；`useLogs` 实际用的是 `LogFilters`。
- **结论**：时间筛选是"后端有、前端无"的死参数。对现有前端行为**零影响**（一个都不传）。
- **定性**：`git show 12a91825^` 确认成对判断迁移前已存在，不在 16 提交范围内。
- **用户决定**：暂不处理（当前日志页无此需求）。
- **若将来要做**：后端已就绪，只需前端补 `LogFilters` 字段 + `params.set` + 日期范围 UI + `logsInfiniteQueryKey` 带上两字段，属新特性而非修 bug。若要防未来误用，可把"成对"改成显式 400。

## ⚠️ 范围外提示（不影响本次结论）

- 工作区未提交：`go.mod` / `go.sum`（`bytedance/sonic` 1.14.2 → 1.15.3）。全部门禁均在此状态下通过，证明该升级不破坏编译/测试；但不属于 16 个提交的审查范围。
- 未跟踪：`.gitattributes`、`.stfolder/`、`.stignore`、`build.bat`、`delete/`、`octopus-llm-migration-plan.md`、`tmp/`（本次交付的探针与脚本所在地）。
- `docs/code-review/` 为本次交付物（4 份报告），非临时代码。

---

## 🧾 临时产物清单

| 路径 | 用途 | 处置 |
| --- | --- | --- |
| `tmp/check_locale.js` | 语言包 key 集合双向校验 | **保留**（根 `CLAUDE.md` 已登记为复跑方式） |
| `tmp/probe/main.go` | 各波次定向探针（4 个版本迭代） | **保留在 `tmp/`**，最终版本一次性输出 W3-1/W3-4/W3-5/W3-2/90c0d24 五项证据（`go run ./tmp/probe` 可直接复跑） |
| `tmp/gofmtbase/` | 从基线 `12a91825^` 提取的 gofmt 对照文件 | 保留（体积小，便于复跑存量判定） |

业务代码仅做了一处改动：`internal/server/handlers/log.go`（契约 #1 的旧参数 `channel=` 改为显式 400，+7 行），配套守门测试 `internal/server/handlers/log_filter_test.go`。其余全部缺陷**未修改代码**，修复建议以 diff 片段形式写在对应报告中，待逐项确认。
