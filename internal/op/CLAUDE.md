# internal/op 工作记忆

## 渠道复制

- `ChannelCopy(id, name, ctx)` 只负责取源渠道 + 名称唯一性校验，字段映射在纯函数 `buildChannelCopy`（便于单测，无需 DB/缓存）。
- 副本固定以**未启用**（`Enabled=false`）落地，不继承源渠道的启用状态：新建的副本还没进过分组、也没探过 base_url 延迟，直接启用会出现「模型列表里看得到、请求却打不到它」的隐性状态，交给用户确认配置后手动开启。
- 副本继承其余全部配置与 Key 凭据/备注，运行期状态（状态码、最后使用、花费、自动禁用计数、禁用时刻、渠道统计）清零；**被自动禁用的 Key 要重置为启用**——`AutoBanCount` 归零后自动启用扫描器不会再命中这类 Key，不重置就永久失效。
- `buildChannelCopy` 有守门测试 `channel_copy_test.go`：用反射遍历 `Channel` 全部字段，新增字段若忘在 `buildChannelCopy` 里同步会直接失败。给 `model.Channel` 加字段时先改这里。
- 名称不可用（为空或重名）一律返回哨兵错误 `ErrChannelNameUnavailable`，handler 用 `errors.Is` 映射成 400：这是用户输入问题，不是服务端故障，别回 500。查重与插入之间没有锁，`ChannelCreate` 报错后要按库里实际情况再判一次，把 SQL 唯一约束报错换成同一条可读提示。

## 端点路径覆盖（endpoint_path）

- 入库前一律走 `normalizeEndpointPath`（创建与更新两处）：去首尾空白，非空时保证以 `/` 开头。
- 原因是出站库用「BaseURL + EndpointPath」字符串直接相加，不做补斜杠；用户填 `v1/decide` 会拼出 `https://host/v1decide`，只在上游 404 时才暴露。
- 归一化有表驱动守门测试 `channel_endpoint_path_test.go`（空值 / 纯空白 / 缺斜杠 / 带首尾空白 / 单斜杠）。
## 渠道类型与候选池

- `ChannelLLMList` 返回的 `LLMChannel` 带 `ChannelType`：分组编辑页据此把决策/向量模型挡在对话分组候选池之外。新增渠道类型时确认前端过滤档位仍能归位（未知类型按 chat 处理）。
- `APIKeyVisibleModels` 在 `all_channel` 模式下只能合并启用渠道的模型；`ChannelLLMList` 会返回 `Enabled` 字段，调用方需要按实际可请求能力过滤。
- 禁用渠道独有模型不能出现在 `/v1/models` 或 API Key 白名单候选中，否则会出现列表可见但 relay 精确匹配返回 `model not found` 的不一致。
- 修改全渠道模型逻辑时要同步覆盖 `APIKeyVisibleModels` 的回归测试，避免破坏 `group` 模式和 `supported_models` 白名单行为。
