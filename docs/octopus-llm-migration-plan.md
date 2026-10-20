# Octopus → axonhub/llm 迁移实施计划（已全部完成）

> 方向：换库 + 换内部模型，架构不动。
> 删 `internal/transformer/`，inbound/outbound 改用 `github.com/looplj/axonhub/llm`，
> `InternalLLMRequest/InternalLLMResponse` 替换为 `llm.Request/llm.Response`。
> relay 架构（渠道-Key 选路、熔断器、RelayLog、多 Key 重试）全部保留。
> P0-1（流内上游错误拦截）不再单独做，直接按新模型写进 Phase 5，一步到位。

## 0. 映射表（已核实）

| fork 现状 | axonhub/llm 对应 | 备注 |
| --- | --- | --- |
| inbound openai chat | `transformer/openai` inbound | `NewChatInboundTransformer` 类 |
| inbound openai responses | `transformer/openai/responses` inbound |  |
| inbound anthropic | `transformer/anthropic` inbound |  |
| inbound openai embedding | `transformer/openai/embedding_inbound.go` | 已确认存在 |
| outbound OpenAIChat | `transformer/openai` outbound | `NewXxxOutboundTransformer(config *Config)` |
| outbound OpenAIResponse | `transformer/openai/responses` outbound |  |
| outbound Anthropic | `transformer/anthropic` outbound |  |
| outbound Gemini | `transformer/gemini` outbound |  |
| outbound Volcengine | `transformer/doubao` outbound | fork 的 volcengine 实际打 `doubao-seed-*`，已核实对应 |
| outbound OpenAIEmbedding | `transformer/openai` embedding outbound | 开工时核实具体构造名 |
| `model.Inbound/Outbound` 接口 | `transformer.Inbound/transformer.Outbound` | 方法签名不同，见 Phase 1/2 |
| `*model.ResponseError` | `*llm.ResponseError` | `TransformError` 原生产出 |

关键签名差异（决定改动形状）：

```go
// fork 现在
TransformRequest(ctx, *InternalLLMRequest, baseUrl, key string) (*http.Request, error)
TransformResponse(ctx, *http.Response) (*InternalLLMResponse, error)
TransformStream(ctx, eventData []byte) (*InternalLLMResponse, error)

// axonhub inbound
TransformRequest(ctx, *httpclient.Request) (*llm.Request, error)
TransformResponse(ctx, *llm.Response) (*httpclient.Response, error)
TransformStream(ctx, streams.Stream[*llm.Response]) (streams.Stream[*httpclient.StreamEvent], error)
TransformError(ctx, err error) *httpclient.Error

// axonhub outbound
TransformRequest(ctx, *llm.Request) (*httpclient.Request, error)   // key/baseURL 走 Config 构造时注入
TransformResponse(ctx, *httpclient.Response) (*llm.Response, error)
TransformStream(ctx, *httpclient.Request, streams.Stream[*httpclient.StreamEvent]) (streams.Stream[*llm.Response], error)
TransformError(ctx, *httpclient.Error) *llm.ResponseError
```

relay 实际从请求里读的字段只有：`Model`、`Stream`、`Validate()`、`Query()`、
`IsEmbeddingRequest()`/`IsChatRequest()` → 映射全部 trivial：
`Model`✓、`Stream *bool`（判空）、`validator.Struct()`、`req.Embedding != nil`。

---

## Phase 0：准备（0.5 天）

- [ ] 新分支 `migrate/axonhub-llm`（基于 dev）。
- [ ] `go.mod` 加 `require github.com/looplj/axonhub/llm`，版本 pin（查最新 tag 后定，
    之后升级显式进行）。
- [ ] 基线：跑通现有测试并记录结果；准备回归流量样本（6 种渠道类型 × 流/非流，
    各留 2~3 个真实请求 body，脱敏）。

## Phase 1：inbound 切换（1 天）

- [ ] `internal/server/handlers/relay.go`：4 个 `inbound.InboundType` 的构造点，
    改用 axonhub inbound transformer（单例即可，inbound 无状态）。
- [ ] `relay.go parseRequest`：签名改为返回 `(*llm.Request, transformer.Inbound, error)`。
- [ ] **spike**：gin 的 `*gin.Context` 如何包成 `*httpclient.Request`
    （body/headers/query 的字段名，开工先写个 30 行小段验证，再正式改）。
- [ ] 删 `internal/transformer/inbound/`。

## Phase 2：outbound 切换（1~2 天）

- [ ] 新建 `internal/relay/llm_outbound.go`：`channel.Type`（6 种）→ axonhub outbound
    的选型函数，按上表映射。transformer 实例按 (channelID, key) 缓存，
    key 轮换时重建（Config 里带 APIKey）。
- [ ] **spike**：`Config` 结构（APIKey/BaseURL/组织等字段名，各 transformer 是否一致），
    先验证 openai 一家，再推广。
- [ ] `relay.go` 出站调用点：`TransformRequest(ctx, llmReq)` → `*httpclient.Request`；
    发请求仍用现有 http client（把 `httpclient.Request` 的 URL/Headers/Body 取出来，
    或直接用它的 client 发——看哪个改动小）。
- [ ] 非流式：`TransformResponse(ctx, *httpclient.Response)`，需把 `*http.Response`
    包一层（body 读出来）。
- [ ] 删 `internal/transformer/outbound/`。

## Phase 3：relay 主循环类型替换（1~2 天）

- [ ] 17 个文件、105 处 `InternalLLMRequest/Response` 引用改类型
    （`channel_model_probe.go`、`empty_response.go`、`metrics.go`、`relay.go`、`type.go`
    为主）。
- [ ] `Stream *bool` 判空；`Validate()` 改 `validator.Struct`；
    `IsEmbeddingRequest()` → `req.Embedding != nil`。
- [ ] `param_override`：目前在 `metrics.go` 作用于日志内容；**开工确认它是否也改真实上游请求**。
    若改真实请求，迁移后直接改 `llm.Request` 字段（普通 struct，在调 outbound 之前做，
    原来在 transformer 内部做的逻辑前移到 relay）。
- [ ] `attempt()` 重试判定：`*model.ResponseError` → `*llm.ResponseError`，
    判定条件（可重试状态码/错误类型）保留。

## Phase 4：流式循环重写（2~3 天，唯一动脑点）

- [ ] 现状：按 SSE `eventData []byte` 逐段喂 `TransformStream(ctx, eventData)`。
- [ ] 目标：上游 SSE 字节 → 解析成 `[]*httpclient.StreamEvent` →
    `streams.Stream` → `outbound.TransformStream(ctx, req, stream)` →
    `streams.Stream[*llm.Response]` → 逐个转回 SSE 写给客户端。
- [ ] 参考上游 `internal/relay/protocol.go` 的 `sendConverted`（思想照抄，代码按自己 relay 写）。
- [ ] `pendingChunks` 缓冲语义保留：有效内容出现前零字节写客户端（与 attempt() 配合）。
- [ ] `httpclient.StreamEvent` 的构造细节（`event:`/`data:` 解析）开工 spike。

## Phase 5：P0-1 错误拦截，按新模型重写（1~2 天）

- [ ] 4 类错误事件 → `*llm.ResponseError`：优先用 `outbound.TransformError`，
    覆盖不到的按上游 `protocol.go` 白名单手写映射。
- [ ] 白名单防误判：`data: [DONE]`、心跳注释、空 data 行。
- [ ] `attempt()`：提交前（首字节未写）拦截 → 换 key/渠道重试；已提交 → 透传并标记。
- [ ] 原 P0-1 的 3 个待定项在这里定：
    ① 转换失败是否也中断重试（建议先保持跳过，最小改动）；
    ② Responses 的 `incomplete(length)` 算不算失败（建议算，与上游对齐）；
    ③ 要不要加开关（建议不加）。
- [ ] 单测约 150 行：错误事件 → ResponseError 映射表、提交前/后两种路径。

## Phase 6：metrics / RelayLog / probe（1 天）

- [ ] `metrics.go`：`Usage` 映射（`llm.Response.Usage` 是统一字段，比现在更简单）；
    `InternalRequest/InternalResponse` 的 JSON 落库改为 `llm.Request/llm.Response`。
- [ ] `channel_model_probe.go`：`Query()` 改为构造最小 `llm.Request`
    （参考上游 `protocol.go` 的 probe 写法：`Model` + 一条 user message）。
- [ ] `empty_response.go`、`type.go`：类型替换。

## Phase 7：images / embedding 端点（1 天）

- [ ] `internal/server/handlers/images.go`：改用 `llm.ImageRequest` +
    axonhub image transformer（`transformer/openai/image_inbound.go` 有 inbound，
    outbound 对应核实）。
- [ ] `/v1/embeddings`：inbound embedding + outbound embedding 全链路替换。

## Phase 8：删除与单测（1 天）

- [ ] 删 `internal/transformer/` 整个目录；删其单测。
- [ ] relay 单测按新类型重写（重点：流式循环、错误拦截、重试判定）。
- [ ] `go mod tidy`，确认无残留引用。

## Phase 9：回归验证（2~3 天）

- [ ] 矩阵：6 种渠道 × 流/非流 × 正常/401/429/500/超时/空流。
- [ ] 新老 diff：同样请求打老服务和新服务，对比返回（抽样，重点看 usage、错误码、流式 chunk 边界）。
- [ ] 观察：RelayLog 落库正常、熔断器触发/恢复正常、多 Key 切换正常、自动封禁/解封正常。

---

## 风险与待定

1. `httpclient.Request/Response` 构造细节（Phase 1/2 spike，先验证再铺开）。
2. `doubao` transformer 是否完全覆盖 fork `volcengine` outbound 的行为
    （fork 里有 `Metadata = nil // volcengine not supported` 这类特例，逐项 diff）。
3. `llm` module 版本 pin 策略：建议 pin 一个 tag，升级走 dependabot/手动。
4. `param_override` 真实生效链路确认（见 Phase 3）。
5. 流式 chunk 边界：`AggregateStreamChunks` 语义（ relay 日志聚合用），确认与现有行为一致。

## 工作量估计

| Phase | 内容 | 估计 |
| --- | --- | --- |
| 0 | 准备 | 0.5 天 |
| 1 | inbound | 1 天 |
| 2 | outbound | 1~2 天 |
| 3 | relay 类型替换 | 1~2 天 |
| 4 | 流式重写 | 2~3 天 |
| 5 | P0-1（新模型版） | 1~2 天 |
| 6 | metrics/日志/probe | 1 天 |
| 7 | images/embedding | 1 天 |
| 8 | 删除+单测 | 1 天 |
| 9 | 回归验证 | 2~3 天 |
| 合计 |  | **约 2 周** |

不碰：DB schema、前端、管理 API、Channel/Key 模型、熔断器/选路逻辑。
