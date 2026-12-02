# internal/task 工作记忆

## 自动同步模型

- `SyncModelsTask` 在调用上游获取模型前必须同时判断：
  - `channel.AutoSync == true`
  - `channel.Enabled == true`
- 未启动/禁用渠道只记录调试日志并跳过，不参与上游模型获取、渠道模型更新、自动分组和本轮价格表同步统计。
- 自动同步获取模型后必须复用 `helper.ApplyGlobalModelFilter`，与手动拉取使用同一全局 `model_filter` 规则。
- 决策渠道（`OutboundTypeSystemOne` / `OutboundTypeCloudflareWorkersAI`）的 `/models` 端点不保证存在：`FetchModels` 对它仍走标准 OpenAI 拉取，失败时静默降级为空列表（不报错），模型名可手填；`SyncModelsTask` 遇到决策渠道本轮拉到空列表时必须跳过同步，避免把上游临时故障当成「模型全部下线」而删掉渠道模型和分组关联。
