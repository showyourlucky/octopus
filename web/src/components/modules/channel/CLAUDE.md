# 渠道模块工作记忆

## 渠道 Key 识别

- 渠道表单的每个 Key 行必须显示只读 ID 标签：已保存 Key 显示 `ID: xxx`，新建未保存 Key 显示“保存后生成 ID”。
- 渠道详情查看态的 Key 列表也必须显示 `ID: xxx`，用户不进入编辑也能把日志中的 `key_id=xxx` 对应到具体 Key 行。
- 日志中的 `key_id=xxx` 需要能回到渠道详情或编辑弹窗中快速定位到对应 Key 行，因此不要隐藏或移除 `CardContent.tsx`、`Form.tsx` 中的 Key ID 标签。
- 不要用真实 Key 内容或后四位作为主要识别方式，避免泄露敏感信息；备注用于人类可读名称，Key ID 用于精确定位。
- 编辑弹框使用 `md:max-w-3xl`，Key 行桌面端使用 `md:flex-nowrap`，避免加入 Key ID 标签后删除按钮被挤到下一行；移动端仍允许换行保证可用。

## 渠道详情弹层性能

- 点击卡片打开详情时不要用 animate-ui `Tabs` 做查看/编辑切换：`TabsContents` 会同时挂载两个 pane，打开瞬间就会 mount 整份 `ChannelForm`，再叠加 `height` spring 和 `filter: blur()`，会把 `MorphingDialog` 的共享布局动画卡死。
- 查看/编辑用 `isEditing` 条件渲染；`ChannelForm` 只在点「编辑」后挂载。`formData` 仍放在 `CardContent`，取消编辑再进入时保留未保存改动。
- `MorphingDialogDescription` 必须 `disableLayoutAnimation`：只让卡片外壳参与 `layoutId` 变形，统计和 Key 列表不要参与共享布局测量。
- 详情弹层定高（`h-[min(90vh,52rem)] flex flex-col overflow-hidden`），标题 `shrink-0`，内容区内部滚动；查看态底部「编辑 / 删除」贴在弹层底部，不要再给内容套 `max-h-[60vh]`。

## Key 负载方式说明

- 新建渠道默认 `key_load_balance_mode` 为 `failover`，不要再把前端默认值改回 `round_robin`。
- 负载方式下拉框必须包含 `failover`、`round_robin`、`random`，并在下方展示当前选中模式的详细说明。
- 说明文案可能较长，表单中使用固定最大高度和 `overflow-y-auto` 展示，避免编辑弹窗被长说明撑高。

## 渠道模型测试入口

- 每张渠道卡片内的 Flask 图标按钮打开 `ModelTestDialog`，点击按钮必须 `stopPropagation`，避免误触发卡片详情弹层。
- 测试弹层只展示当前渠道 `model` 与 `custom_model` 合并去重后的模型；白名单 `testableChannelTypes` 除 Chat 类外**必须包含决策渠道**（`ChannelType.SystemOne` / `CloudflareWorkersAI`），后端 `ProbeChannelModel` 会按类型分流成决策请求，漏掉前端就永远点不到。
- 该测试会触发真实上游请求，结果会进入现有日志、统计、熔断和自动禁用 Key 逻辑；前端状态文案需要明确这是“真实模型请求”。
- 弹层包含 Key 选择器：默认选中第一个 `enabled && channel_key` 不为空的 Key，显示文本沿用 `ID: xxx (备注)` / `ID: xxx` 约定，便于和日志 `key_id=xxx` 对应；选中值通过 `key_id` 透传后端，由 handler 把 `channel.Keys` 收敛为该 Key 后再走 relay。
- 弹层另含「允许其他 Key 接力」Switch：默认 OFF 走精确单 Key 诊断；ON 时禁用 Key 选择器并**不传** `key_id`，由后端走渠道默认负载策略 + `enable_multi_key_retry` 自然工作。开关 ON 时如果渠道本身没开多 Key 重试，效果只是起点 Key 由 balancer 决定，不会触发跨 Key 重试——文案需明确这点。
- 不要尝试在 handler 层重排 `channel.Keys` 来"指定 Key 优先 + 失败回退"：`Channel.GetCandidateKeys()` 会按 `key_load_balance_mode` 重排（failover 按 ID 升序、round_robin 按 LastUseTimeStamp、random 随机），handler 的重排会被覆盖。更关键的是 `executeRelay` 会通过 `op.ChannelGet` 从缓存重新加载完整 channel，handler 层任何对 `channel.Keys` 的收敛都会被静默覆盖。Key 锁定必须由后端 `relayRequest.forceKeyID` 在 relay 层执行——见 `internal/relay/CLAUDE.md` 渠道模型测试段。前端只需把 `key_id` 透传给 `/api/v1/channel/test-model`。
- 弹层使用两个独立的 `useEffect`：**Effect 1 只依赖 `open` 状态**负责打开时 `resetTestState()`、关闭时清空 `selectedKeyId` 和 `allowKeyFallback`；**Effect 2 依赖 `enabledKeys`** 但只在"当前选中已失效"时回到首个 Key。不要把这两件事合到一个依赖 `enabledKeys` 的 effect 里——`useTestChannelModel.onSettled` 会 `invalidate ['channels','list']`，导致 `channel.keys` 引用变化，合并写法会把刚出来的成功/失败结果立刻擦掉。
- `StatusBox` 内文本必须使用 `min-w-0 break-all wrap-anywhere` + 外层 `max-w-full overflow-hidden`，否则错误信息中的长 URL 或无空格字符串会突破 Dialog 边界。Tailwind v4 中正确 utility 是 `wrap-anywhere`（不是 `overflow-wrap-anywhere`）。

## 自动启用已禁用 Key

- 渠道编辑表单在「启用多Key重试」块下方新增「自动启用已禁用Key」开关与策略配置区（`Form.tsx`）。
- 策略：固定延迟 / 每日定点 / 指数退避，对应 `auto_enable_strategy` 的 `fixed` / `daily` / `backoff`。
- 数值统一按**分钟**整数存储（`auto_enable_delay_min` / `auto_enable_backoff_max_min`），UI 提供 分钟/小时/天 单位下拉换算；切换单位只改变显示数值，不改变已存分钟数。
- 单位下拉的初始值必须按已存分钟数自动挑选（`pickBestUnit`，天 > 小时 > 分钟且优先整除，否则回退分钟），**不要硬编码默认小时/天**——否则 3 分钟存成 3 后重开表单会以“小时”显示并四舍五入成 0。
- 每日定点时间内部存储为 `00:00`–`23:59`（`auto_enable_daily_time`）；UI 显示 "24:00" 表示凌晨零点，输入 "24:00" 时存储转 "00:00"，默认显示 "24:00"。
- 新增 locale 文案命名遵循 `autoEnable*` 前缀，参考 `enableMultiKeyRetry` / `autoBanKeyFailures` 的命名风格；新建与编辑（Create.tsx / CardContent.tsx）都要带上这 5 个字段，编辑态仅 diff 变更字段。

## 决策渠道（System One / Cloudflare Workers AI）

- 表单里的「决策单批题目上限」（`decision_batch_size`）只在 `isDecisionChannelType(type)` 为真时展示，默认 0 = 不分批；后端按分组内启用中的决策渠道取最小非零值切批。
- 新建（`Create.tsx`）与编辑（`CardContent.tsx`）都必须带上 `decision_batch_size`；编辑态只在改动时才写进 `UpdateChannelRequest`。
- `ChannelType.CloudflareWorkersAI` 的 base_url 是账号级 OpenAI 兼容根地址 `/accounts/<id>/ai/v1`，默认值里带 `ACCOUNT_ID` 占位符：提交前必须用 `hasPlaceholderAccountId()` 拦下并提示替换，否则只会在真正转发时报 404。
- CF 预设（`lib/channel-presets.ts`）与 `Form.tsx` 的 `DEFAULT_BASE_URLS` 必须同时以 `/ai/v1` 结尾：出站构造会 `TrimSuffix("/v1")` 再拼 `/run/{model}`（转发路径不变），而「刷新模型」用的是原始 base_url + `/models`，少了 `/v1` 会静默拉到空列表。
- 「决策单批题目上限」输入框里 0 要显示成空串（`value={... === 0 ? '' : ...}`）、空值解析回 0：否则用户删空后值会回弹，接着输入会被拼成 166 这类错数字。
- 渠道预设（`lib/channel-presets.ts`）里决策渠道复用同一 `ChannelType.SystemOne`，只换 base_url（Jev 官方 / SubQ Snap / 阿里云 / 本地 Kev），不要再新增渠道类型。预设的 `decision_batch_size` 只给**已知上游硬上限**的平台填（Clef 64、阿里云 decision-model 16），未公开上限的平台留空 = 0 不分批（切批会让每批重复计 state 输入 token，越切越贵）。
- 「端点路径覆盖」（`endpoint_path`）同样只对决策渠道展示：留空用出站默认路径（System One `/systemone`、CF `run`），填了就**不再自动补 `/v1`**，base_url 必须自己写全。它用于接非标准挂载点（AutoTrust `/v1/decide`、vLLM 自定义路径），后端在 `getOutboundWithEndpoint` 里透传给 `typesafe` / `cloudflare` 出站的 `EndpointPath`。
- 决策渠道卡片头部在渠道名右侧显示琥珀色「决策 / Decision」徽标（`channel.card.decisionBadge`），条件同样是 `isDecisionChannelType(channel.type)`；徽标带 Tooltip 说明具体类型，避免把只接 `/v1/systemone` 的渠道误加进对话分组。

## 渠道复制

- 卡片头部的 `Copy` 图标按钮打开 `CopyChannelDialog`（同目录），只填新名称，点击事件必须 `stopPropagation`，避免误开详情弹层。
- 复制在**服务端**完成（`POST /api/v1/channel/copy` → `op.ChannelCopy` → `buildChannelCopy`），前端只提交 `{ id, name }`：配置继承、Key 运行期状态清零等规则只保留一处实现，新增渠道字段时不用改前端。
- 副本固定以**未启用**状态创建（后端 `buildChannelCopy` 写死 `Enabled=false`）：卡片上的开关是关的，用户确认配置后再手动开启；前端不要"帮忙"把它改成继承源渠道状态。
- 副本继承其余全部配置与 Key 凭据/备注；运行期状态（状态码、最后使用、花费、自动禁用计数、禁用时刻、渠道统计）一律清零；被**自动禁用**的 Key 在副本里重新启用，人工禁用的保持禁用。
- 名称走渠道唯一索引，重名校验在服务端（大小写不敏感）完成，前端不要自己查列表判断是否重名。
- 复制规则有守门测试 `internal/op/channel_copy_test.go`（反射遍历 `Channel` 全部字段），给 `model.Channel` 加字段后必须同步 `buildChannelCopy`，否则测试会失败。
