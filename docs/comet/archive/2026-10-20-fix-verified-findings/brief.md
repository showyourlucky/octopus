# Outcome

修复 `docs/code-review/00-verified-findings.md` 中已确认的管理端、透传、计费、校验、设置和模型同步缺陷，保持现有 API/CLI/数据格式兼容；已有 A-6 修复必须保留并纳入验收。

# Scope

覆盖来源文档第一节 A-1 至 A-10 的全部已确认问题；其中 A-6 已在当前工作区修复，本 change 负责保留并验证。来源文档第二节 B-3 已由用户明确确认，因此一并纳入：定时模型同步也必须应用全局 `model_filter`。

## Source coverage

来源：`docs/code-review/00-verified-findings.md`，覆盖边界为“第一节确定存在的问题”全部条目，以及第二节 B-3 用户确认内容；读取状态为 `complete`。

| 来源条目 | 读取状态 | 保留内容 | Spec 位置 | 验收 ID | 覆盖状态 | 理由 |
| --- | --- | --- | --- | --- | --- | --- |
| A-1 站点根路径 `/` | complete | 根路径返回管理界面而非 404 | verified-bugs/spec.md §A1 | A1 | covered | 用户明确要求修复已确定 bug |
| A-2 Anthropic 缓存写入重复计费 | complete | `PromptTokens` 已含缓存写入 token，不得再次按普通输入计费 | §A2 | A2 | covered | 真实断言已确认 |
| A-3 Anthropic 流式用量覆盖 | complete | 后续 `message_delta` 不能丢失前序输入用量 | §A3 | A3 | covered | 真实断言已确认 |
| A-4 OpenAI Responses 用量字段 | complete | 使用 `input_tokens`/`output_tokens` 统计输入输出 | §A4 | A4 | covered | 真实断言已确认 |
| A-5 `model_filter` 设置未登记 | complete | 设置可读取、保存并刷新缓存 | §A5 | A5 | covered | 真实断言已确认 |
| A-6 旧参数静默忽略 | complete | `channel` 旧参数显式 400，保留现有实现 | §A6 | A6 | covered | 当前工作区已有修复与守门测试 |
| A-7 LLM 请求校验失效 | complete | 使用 validator 可识别的约束，非法请求被拒绝 | §A7 | A7 | covered | 真实断言已确认 |
| A-8 渠道模型测试透传空请求体 | complete | 测试请求必须带完整可发送的消息体并走正确路径 | §A8 | A8 | covered | 真实断言已确认 |
| A-9 透传忽略 `suppressResponse` | complete | 渠道测试不得泄漏上游原始响应 | §A9 | A9 | covered | 代码路径已穷尽确认 |
| A-10 gzip 协商 | complete | `gzip;q=0` 不得压缩，响应始终正确设置 `Vary` | §A10 | A10 | covered | 真实断言已确认 |
| B-3 自动同步过滤 | complete | 定时同步与手动拉取一致应用全局 `model_filter` | §B3 | A11 | covered | 用户已明确确认设计要求 |
| B-1/B-2 | complete | 保持为未确认改进项，不纳入本次行为变更 | — | — | non-goal | 来源文档明确要求实机验证，用户未纳入 |
| 第三至七节背景、撤回和门禁记录 | complete | 作为证据和非目标参考，不新增行为要求 | — | — | background | 不改变实现范围 |

## 目录结构

### 新建

- `internal/relay/*_test.go` — 为计费、透传用量、请求校验和渠道测试补充长期守门测试（仅在现有测试组织需要时新增）。
- `internal/server/middleware/*_test.go` — 覆盖根路径和 gzip 协商行为（仅在现有测试组织需要时新增）。

### 修改

- `internal/server/middleware/static.go` — 根路径回退到 `index.html`，正确解析 `Accept-Encoding` 并设置 `Vary`。
- `internal/relay/metrics.go` — 修正 Anthropic 缓存写入计费口径。
- `internal/relay/passthrough.go` — 合并多事件流式用量、读取 OpenAI Responses 字段并尊重 `suppressResponse`。
- `internal/relay/llm.go` — 修正请求校验标签或校验调用。
- `internal/relay/channel_model_probe.go` — 构造完整渠道模型测试请求并保持响应抑制。
- `internal/model/setting.go`、相关设置缓存代码 — 登记 `model_filter` 默认设置并支持读写。
- `internal/task/sync.go` — 定时同步应用全局模型过滤。
- `internal/server/handlers/log.go` — 保留 A-6 的旧参数显式 400 行为。
- 受影响目录中的 `CLAUDE.md` — 记录新增行为约束和测试入口。

### 删除

无。

### 明确不建

- 不新增独立服务、数据库表、配置格式或前端新功能。
- 不处理 B-1/B-2、D-1/D-2 及来源文档中明确撤回的结论。

# Non-goals

- 不改变现有 API 路径、请求/响应数据格式和计费价格表定义。
- 不把未确认的性能、展示或实机兼容性问题升级为本次缺陷。
- 不回滚当前工作区已有但与本 change 无关的文件。

# Acceptance examples

- `GET /` 返回与 `GET /index.html` 同一管理入口；`gzip;q=0` 返回明文，所有静态响应包含 `Vary: Accept-Encoding`。
- Anthropic 缓存写入场景按“普通输入 + 缓存读取 + 缓存写入”各计一次；多事件 SSE 最终用量同时保留输入和输出 token。
- OpenAI Responses 的 `input_tokens`/`output_tokens` 正确进入统计；非法 LLM 请求被拒绝。
- 设置 `model_filter` 可保存并在手动拉取和定时同步中生效；渠道模型测试发送完整消息且不泄漏上游原始响应。
- `channel` 旧参数继续返回 400，现有守门测试保持通过。
