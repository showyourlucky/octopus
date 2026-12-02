# internal\relay 目录说明

- `relay.go` 负责主文本请求的转发、流式响应透传、重试与空响应判定。
- 处理流式 SSE 时，`empty stream response` 仍以“是否真正向客户端产出有效流内容”为准，不要把 `choices=[]`、仅 `usage` 或其他纯元数据 chunk 视为有效回复。
- 遇到中间态空 chunk 时，不应把它误当成有效内容；若整个流最终都没有产出有效内容，仍应返回空响应失败。
- 为了让空流仍可进入现有重试链路，首个有效内容出现前的 SSE 元数据事件需要先缓冲，确认非空后再一次性向客户端回放。
- 协议差异统一依赖 outbound adapter 先把 OpenAI Responses、Anthropic Messages、Gemini 等流事件映射到 `llm.Response`，空回复测试也应优先覆盖“原始事件 -> 统一结构 -> 判空”这条链路。
- 修改该目录代码时，优先保持现有重试、首 token 超时、非流式超时和适配器调用顺序不变，避免破坏渠道切换行为。
- 分组 `non_stream_time_out` 仅作用于非流式请求的整段尝试（发送 + 读响应），0 表示不限制；超时后应返回可重试错误以便切换渠道。

## 渠道 Key 负载方式

- `key_load_balance_mode` 默认值为 `failover`，空值或未知值也应按故障转移处理。
- `failover` 按 Key ID 稳定排序，优先使用第一个可用 Key；只有该 Key 失败且启用多 Key 重试时，才继续尝试后续 Key。
- `round_robin` 仍按 `LastUseTimeStamp` 升序选择最久未使用的 Key；`random` 仍在请求前随机打乱候选 Key。

## 分组外模型精确匹配

- API Key 为 `all_channel` 且请求模型不是分组名时，relay 会按模型名精确匹配启用渠道，并构造运行时临时分组继续复用现有迭代器、重试、熔断和日志链路。
- 临时分组使用故障转移语义；某渠道请求该模型失败后，`balancer` 会记录近期失败并在 `circuit_breaker_cooldown` 冷却期内把该渠道排到后面。
- 近期失败只影响分组外模型的候选排序，不直接禁用渠道；真实分组仍完全遵循分组自身的模式、优先级、权重和会话保持设置。

## 渠道模型测试

- 管理端渠道模型测试通过 `relay.ProbeChannelModel` 固定单个渠道发起真实非流式 Chat 请求，必须复用现有出站适配、Key 选择、熔断、统计、日志与自动禁用 Key 逻辑。
- 测试请求的日志 `request_api_key_name` 固定为 `渠道测试`，并且不能调用 `StatsAPIKeyUpdate`，避免计入设置页平台 API Key 统计。
- 测试请求会计入总统计、渠道统计、日志、熔断和自动禁用 Key；这是设计行为，不要改成无副作用探测。
- 管理端测试响应只返回测试摘要，不能把上游原始响应直接写给前端接口；relay 中使用 `suppressResponse` 控制这一点。
- 透传流式 usage 必须合并多个事件，Anthropic 的 `message_delta` 不能覆盖此前输入 token；OpenAI Responses 使用 `input_tokens`/`output_tokens`。
- Anthropic `PromptTokens` 已包含缓存写入 token，计费时必须先扣除缓存读取和写入部分再按普通输入价格计算。
- Anthropic 的 usage 可能位于顶层 `usage` 或 `message.usage`，两处必须读取相同的缓存字段。
- 渠道测试请求体必须使用 JSON 编码器构造，不能把模型名直接拼进 JSON 字符串。
- Embedding 请求使用 `req.Embedding`，不要求 `Messages` 非空；聊天类请求仍必须包含消息。
- `ProbeChannelModel(c, channel, model, keyID *int)` 第四个参数用于锁定单 Key 精确测试。非 nil 时通过 `relayRequest.forceKeyID` 传到 `executeRelay`，由 relay 在 `GetCandidateKeys` 之后过滤候选并强制 `maxAttempts = 1`，绕过渠道 `EnableMultiKeyRetry` 的跨 Key 重试。**不要尝试在 handler 层通过修改 `channel.Keys` 实现锁定**——`executeRelay` 会用 `op.ChannelGet(item.ChannelID, ...)` 从缓存重新加载完整 channel，handler 的修改会被静默覆盖（这是一个已踩过的坑）。


## System One 决策请求

- 决策请求（`POST /v1/systemone` → `InboundTypeSystemOne`）只能走决策渠道（`IsDecisionChannelType`）；chat / embedding / decision 三类互斥，不要放宽成「兜底 chat 渠道」。
- 单批题数上限按渠道配置 `Channel.DecisionBatchSize`（0 = 不分批）。**分组规则只作用于请求，不作用于批次**：
  1. `relay.Handler` 用 `minDecisionBatchLimit`（组内最小非零上限，0 = 组内没人限制）判断「这单会不会超过某个渠道的上限」；会超才进分批路径，否则整单直发走常规故障转移。为什么必须判：直发落到吃不下整单的渠道会吃 400，而 400 计入 `AutoBanKeyFailures` 会把健康 Key 算成故障。
  2. 进了分批路径后，`handleSystemOneBatched` 按平衡器（故障转移/轮询/加权等分组的排序）**只取一个**决策渠道，切分、并发、多 Key 重试全部在这个渠道内部完成；切多大看**该渠道自己的**上限（`systemOneBatchesFor`：0 或 ≥ 整单 → 整单一批）。**只出一批时不要套子请求**：用 `req.newPinnedSingleBatchRequest(channel.ID)` 复制一份请求再 `executeRelay(...)` 走普通请求路径，日志/统计/响应写法与不分批请求完全一致，也不需要 summary 日志（套一层子请求只会给这种「本来不用切」的请求多写一条日志）。不要用组内最小值切批：那会把本可整单直发的大上限渠道白切（state 重复计费、延迟叠加）。**不要再写死 16 这类常量。**
  3. 该渠道的批次**全部失败**时才整单换下一个渠道，并按新渠道的上限**重新切分**（已完成的批次不混用）。
- 绝对不允许「同一请求的各批落在不同渠道」——同一份 state 的答案必须来自同一个决策模型；无论单批直发还是分批子请求，都靠 `relayRequest.pinChannelID` + `executeRelay` 的 `break` 保证该渠道失败后不自行接力到别的渠道（换渠道由 `handleSystemOneBatched` 的循环按分组顺序决定）。
- 单个渠道内部按题名排序切批、并发上限 4（`systemOneBatchConcurrency`），每批独立走 `executeRelay`（`suppressResponse=true`）；单批遇到可重试错误（408/429/5xx/网络错误）时原地最多尝试 3 次（`systemOneBatchMaxAttempts`；若渠道已启用多 Key 重试且存在多个可用 Key，外层收敛为 1 次避免乘法叠加），4xx 硬错与 `context.Canceled` 不重试；任一批彻底失败立刻置位 `failed` 触发早停，跳过排队中的其余批次以便快速切换下一渠道。`relayAttempt.attempt()` 包装 `fwdErr` 时必须使用 `%w` 保留 `*httpclient.Error` 错误链，否则 4xx 状态码判定会失效。该渠道全部批次成功后按题名合并 answers 与 usage，一次性写回客户端，缺题/重复题同样算失败。
- 出站构造走 `getOutboundWithEndpoint(typ, baseURL, apiKey, endpointPath)`：决策渠道的 `Channel.EndpointPath` 会透传给 typesafe / cloudflare 出站的 `EndpointPath`（覆盖默认 `/systemone` 与 CF 的 `run` 前缀），其他渠道类型忽略该参数。注意填了覆盖路径后库不再自动补 `/v1`，版本段要自己写全；但 base_url 已以 `/v1` 结尾时，路径里重复的 `/v1` 会被 `dedupeVersionPath` 自动剥掉（预设 base_url 都带 `/v1`，避免用户照提示填 `/v1/decide` 时拼成 `/v1/v1/decide`）。测试里继续用三参的 `getOutbound` 包装即可。
- 只有上游不回 usage 时才用 `estimateSystemOneInputTokens` 估算（state + questions 序列化后计数），口径只求量级正确。
- 决策请求不支持流式（库内 inbound 直接拒绝），分批路径也固定一次性写非流式 JSON。
- 分批时日志是「每批一条 relay 日志 + 一条整单 summary」：summary 里带 `questions`/`batches`/`batch_size`/锁定的渠道名/usage 合计/`usage_estimated`，别只留每批日志。（整单锁定同一渠道，所以 summary 只打一个 `channel` 字段就够。）
- 失败记账不能按批次各记一次：分批共用一块 `failureClaim`（`relayRequest.failureClaim`，由 `relaySystemOneBatches` 创建后由子请求继承），一次客户端请求里只有最先失败的那一批会累计到熔断计数、渠道 `RequestFailed` 统计与 `AutoBanKeyFailures`。单批直发（`newPinnedSingleBatchRequest`）必须把 `failureClaim` 置 nil，保证正常记账。
- 分批请求的客户端取消与不分批路径一致：`errors.Is(err, context.Canceled) && ctx.Err() != nil` 时**不写响应体**，只记一条日志后返回，不要回 502。
- 上游不回 usage 时本地估算的用量必须在 `RelayMetrics.UsageEstimated` 打标，落库到 `relay_log.usage_estimated`；估算值不是计费依据，不要让它和上游真实 usage 混在一起无法区分。
## 渠道 Key 自动启用

- relay.go 自动禁用点：触发禁用时 `AutoBanCount++`、写入 `DisabledAt=now`，remark 格式保持 ` [Auto banned: %d failures]` 不变。
- `internal/task/auto_enable_key.go` 扫描器每 5 分钟（启动即跑一次）遍历内存渠道缓存，对满足 `!Enabled && AutoBanCount>0` 的 Key 按渠道策略（fixed / daily / backoff）自动启用：置 `Enabled=true`（**AutoBanCount 保留不归零**，保留退避语义）、重置熔断器 `balancer.ResetCircuit(channelID, keyID)`（清理该 key 全部 model 维度条目，否则 `Iterator.SkipCircuitBreak` 会继续跳过它）、走 `op.ChannelKeyEnableIfDue`（内存缓存 + 脏标记路径，落库仍由优雅停机 `SaveCache` 触发）。
- 手动改 Key 状态（`KeysToUpdate` 中 `Enabled` 非 nil）会把 `AutoBanCount` 清零；渠道开关 false→true 会把该渠道所有自动禁用 Key 的 `DisabledAt` 重置为当前时刻（计时重新开始，不补启用）。
- 并发正确性：`op.ChannelKeyUpdate` / `op.ChannelKeyEnableIfDue` 通过 `channelCacheMu` 串行化 `channelCache` 的读-改-写，避免并发更新互相覆盖（lost update）——扫描器自动启用与 relay 对同渠道其它 Key 的更新并发时，启用结果不会被旧快照覆盖。`enableKey` 不再就地修改传入的 key；实际启用由 `ChannelKeyEnableIfDue` 在锁内以最新状态复核「仍禁用 + 已到期」后原子完成。
- 渠道编辑/开关（`ChannelUpdate` / `ChannelEnabled`）在事务前先 `ChannelKeySaveDB` 落库运行时 Key 状态，避免随后的缓存重载把内存态（自动禁用/自动启用）回滚。
- 存量/手动禁用的 Key 因 `AutoBanCount=0` 永远不会被扫描器自动启用。

## 同协议透传（passthrough）

- `passthrough.go`：入站协议与渠道出站类型一致时（`canPassthrough`）跳过统一模型两次转换，直接把客户端原始 `rawBody` 换掉 `model` 后转发；流式按需注入 `stream_options.include_usage`（仅 OpenAI chat）以便尾部事件取用量。
- 透传仍复用常规路径的地址/鉴权（先 `outAdapter.TransformRequest` 拿 URL 与头）、query 透传、`ParamOverride`、请求头复制，以及 `detectStreamError` 的流内错误拦截与计费统计；只有 JSON 编解码被跳过。
- 透传非流式响应写回客户端后，日志指标仍需通过 `outAdapter.TransformResponse` 构造完整统一响应；透传流式结束时也要聚合原始事件后再写入指标。转换失败时才回退为只提取 usage，避免日志出现 `choices=[]` 丢失正文。
- 流式有效内容判定必须同时覆盖 `reasoning_content` 和 `reasoning`；否则推理增量会被误当成启动元数据缓存，等普通文本出现后才成批输出。
- 透传不支持路径要显式回落：新增 inbound/outbound 组合时先确认 `canPassthrough` 白名单，未列入则自动走统一模型转换，不要默认放行。

## 进行中请求可视化

- `active.go`：内存登记（`RegisterActive` / `UnregisterActive` / `ListActive`），流式写出行时累加 `OutputBytes`（SSE 帧字节数，含帧头开销，前端文案为"已输出 N 字节"）；`GET /api/v1/log/active` 由前端 3 秒轮询展示，不含取消与 SSE。
- 尝试轮数口径与日志 `attempts` 一致：真实转发走 `UpdateActiveTarget`（会重置 `FirstTokenAt`，重试时不残留「已出首字」徽标），熔断/禁用/无Key 等跳过走 `SkipActiveAttempt`，两者都递增 `AttemptNum`，由 `executeRelay` 内的 `skipActive` 闭包统一调用。
- 渠道自定义头占位符 `{client_header:xxx}` 统一在**客户端原始请求头**上取值（`relay.go copyHeaders` 与 `images.go copyHeadersToUpstream` 两处一致），不受 hop-by-hop 过滤影响；不要从已过滤的出站头取，否则引用 `authorization` 会拿到空串（relay 路径）或渠道 Key（images 路径，Authorization 已被覆盖）。
- 该登记表只是展示用途，不能用于并发控制或取消；不要在热路径上加锁范围过大的操作。

## 客户端断开与渠道失败

- 流式请求复用入站 `Request.Context()`；客户端或反向代理断开会使上游读取返回 `context.Canceled`。
- `streamErr` 与 `relayAttempt.attempt` 必须识别该场景并直接返回 `context.Canceled`，跳过渠道失败统计、熔断和 Key 自动禁用，避免把下游断开误判为上游故障。
- 流式转发在统一完成哨兵（上游 `data: [DONE]` → `llm.DoneResponse`）处即截断收尾（`doneSentinelCutStream`），不等上游 EOF：usage/finish 事件均在哨兵之前到达，客户端 SDK 读到哨兵就会拆除连接，等 EOF 会与拆除竞速导致误记取消并丢账。不发 `[DONE]` 的上游保持 EOF 收尾路径不变。
