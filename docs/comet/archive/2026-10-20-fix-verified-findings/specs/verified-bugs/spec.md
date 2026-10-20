# 已确认缺陷修复规格

## A1：站点根路径

静态资源中间件收到 `/` 时必须提供 `index.html`，不能因打开到目录而让 Gin 落到 404；已有文件路径仍按原逻辑返回。

## A2：Anthropic 缓存写入计费

Anthropic `PromptTokens` 已包含普通输入、缓存写入和缓存读取 token。计算输入成本时，缓存写入 token 不得同时按普通输入价格和 `CacheWrite` 价格重复计费；缓存读取仍按 `CacheRead` 价格计费。

## A3：Anthropic 流式用量合并

透传流式响应收到多个带 usage 的事件时，后续只包含输出侧字段的 `message_delta` 不得覆盖此前的输入侧用量。最终统计必须保留已知的 prompt/cache token，并使用最新的 completion/output token。

## A4：OpenAI Responses 用量

`InboundTypeOpenAIResponse` 的非流式 usage 必须读取 `usage.input_tokens`、`usage.output_tokens` 和 `usage.total_tokens`，并将输入、输出 token 与成本写入统计。

## A5：`model_filter` 设置登记

`model_filter` 必须存在于默认设置集合和设置缓存中，支持读取、保存及刷新；未登记设置不得再出现 `setting not found`。

## A6：旧日志参数

日志列表收到旧参数 `channel` 时必须返回 400，并提示使用 `channel_id`；不得静默忽略该参数。现有实现和守门测试不得回退。

## A7：LLM 请求校验

LLM 请求校验必须使用 validator 实际识别的标签或等效规则。空模型、空消息等违反既定请求约束的输入必须返回校验错误；合法请求继续通过。

## A8：渠道模型测试请求

渠道模型测试构造的 relay 请求必须包含正确的入站类型、原始请求体和可发送消息内容，不能依赖零值 `InboundTypeOpenAIChat` 与 nil body 生成只有 `model` 字段的请求。

## A9：透传响应抑制

渠道模型测试设置 `suppressResponse` 时，透传的非流式和流式路径都必须抑制上游原始响应，仅返回管理端测试摘要或既有约定结果。

## A10：gzip 协商

静态资源仅在客户端明确接受 gzip（质量值大于 0）时压缩。`gzip;q=0` 必须返回未压缩内容；无论是否压缩，响应都必须包含 `Vary: Accept-Encoding`。

## A11：定时模型同步过滤

定时同步获取模型后必须应用与手动拉取相同的全局 `model_filter`，被过滤的模型不得写入同步结果、自动分组或后续价格同步输入。

## 兼容性约束

- 保持现有公开 API、数据库结构、价格配置和日志字段兼容。
- 复用项目既有测试和错误处理模式，不引入新的架构层。
- 所有受影响目录的关键流程保留中文注释和可诊断错误信息。

## 验收映射

| 验收 ID | 验收条件 |
| --- | --- |
| A1 | 根路径提供 index；非 gzip/`q=0` 与 gzip 响应内容和头部正确 |
| A2 | 缓存写入 token 不重复计费，缓存读取仍正确计费 |
| A3 | 多事件流式最终 usage 保留输入并更新输出 |
| A4 | Responses input/output/total 字段映射正确 |
| A5 | `model_filter` 设置可登记、保存、读取和刷新 |
| A6 | `channel` 返回 400，`channel_id` 正常过滤 |
| A7 | 非法请求失败，合法请求通过 |
| A8 | 渠道模型测试请求包含消息体并走正确类型 |
| A9 | `suppressResponse` 在两种透传路径都生效 |
| A10 | gzip 质量值正确解析且始终设置 Vary |
| A11 | 手动拉取和定时同步使用同一全局模型过滤 |
