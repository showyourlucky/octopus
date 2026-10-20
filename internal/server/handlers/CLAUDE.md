# internal\server\handlers 目录说明

## 日志列表筛选参数

- `GET /api/v1/log/list` 的渠道筛选用 `channel_id`（渠道 ID），**不再接受** `channel`（渠道名）。
- `parseRelayLogFilter` 对旧参数 `channel=` 显式返回 `400`，错误文案提示改用 `channel_id`。**不要改回静默忽略**：忽略旧参数会让调用方以为筛选生效、实际拿到未过滤的全量日志，属于最隐蔽的一类错误。
- 改名的原因：渠道名可重命名且历史上不保证唯一，按名字筛选会漏掉改名前的历史日志；`ChannelAttempt.ChannelID` 与 `RelayLog.ChannelId` 都是稳定 ID。
- `start_time` 与 `end_time` **必须成对传入**，只传一个会被忽略（返回全量）。这是迁移前既有行为，不是本次引入。
- 守门测试：`internal/server/handlers/log_filter_test.go`（覆盖无筛选、正常过滤、非数字、旧参数、旧参数空值、新旧混用、非布尔 retried）。
