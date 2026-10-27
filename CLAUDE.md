# 根目录工作记忆

## build.bat

- 菜单选择与前端构建确认统一使用 `set /p` 读取，避免 `choice` 在当前终端环境下出现分支误判。
- 前端构建确认规则：输入 `n` 或 `N` 时跳过前端构建，其余输入与直接回车都按构建处理。
- 批处理文件必须使用 UTF-8（无 BOM）+ CRLF 换行；仅 LF 换行会导致 `cmd.exe` 串行解析，出现标签缺失或乱码命令。
- 文件开头必须先完成路径初始化、变量配置、日志函数定义，并通过 `goto :main` 进入主流程，避免从第一个业务标签顺序执行。
- 菜单模式依赖 `:execute_build`、`:execute_release`、`:menu_return`、`:exit_script` 标签；新增菜单分支时必须同步补齐目标标签。
- 当前菜单支持：
  - `1`：仅构建 `windows/amd64`
  - `2`：仅构建 `linux/arm64`
  - `3`：执行发布构建
  - `0`：退出脚本

## 分组接口

- `POST /api/v1/group/create` 与分组改名场景遇到重复 `groups.name` 唯一约束时，需要返回中文可读提示：`分组名称已存在，请使用其他名称`，不要把底层 SQLite 约束错误直接透传给前端。

## 快速创建分组（group-template）

- `GET /api/v1/group-template/ungrouped-models`：获取所有渠道中未分组的模型列表
- `POST /api/v1/group-template/batch-create`：批量创建分组，每个分组独立配置模式和排除字段
- 正则生成规则（前端完成）：模型名以 `-`、`_`、`.` 分割，第一段=前缀，剩余=后缀，后缀中的版本号分隔符（如 `5.5`）转换为 `[._-]` 字符类，模板：`(?i)^(?!.*(排除1|排除2)).*前缀.*后缀.*$`
- 后端不生成正则：`match_regex` 为空则跳过匹配，非空则直接编译使用
- 全局开关：工具栏 Switch 控制所有分组是否自动应用正则
- 前端入口：分组页面工具栏的 Zap 图标按钮
- 事务保护：`batch-create` 使用 `op.GroupBatchCreate` 在单个事务中批量创建，任一失败则整体回滚
- ReDoS 防护：用户输入正则长度限制 512 字符（`regexMaxLen`），超长直接拒绝
- 正则 UI：复合输入框设计，左侧不可编辑区（`(?i)` + 排除词正则，灰底锁定）+ 右侧可编辑区（核心正则，可点击编辑），视觉上为同一编辑框
- 匹配预览：`ModelConfigCard` 内通过 `useMatchPreview` hook 实时匹配全量模型，显示匹配计数 + Popover 查看列表
- 正则组装：统一使用 `buildFullRegex(name, useAutoRegex, matchRegex, exclude)` 函数，`(?i)` + `buildExcludeRegex(exclude)` + 核心正则（用户自定义或 `generateCoreRegex` 自动生成），`handleBatchCreate` 与 `ModelConfigCard` 预览逻辑共用同一函数
- 前端性能：`ModelConfigCard` 使用 `React.memo`、`useMemo` 缓存正则计算和匹配预览、模型列表超过 50 条时启用 `@tanstack/react-virtual` 虚拟滚动

## 日志筛选与错误溯源

- 已合并 PR #194：日志筛选增强（后端筛选 + 可搜索下拉），支持按分组、模型、是否重试、渠道过滤
- `ChannelAttempt` 新增 `channel_key_remark` 字段，relay 记录尝试时自动写入渠道 Key 的备注
- 日志详情的尝试记录中显示 `[备注名]` 标识，方便识别具体是哪个渠道 Key 出了问题
- `ChannelKey.Remark` 为空时该字段为空字符串，前端仅在非空时显示

## API Key 模型访问类型

- `APIKey.ModelAccessType` 使用 `model_access_type` 序列化，默认 `group`，旧 Key 和空值必须保持只查询/请求分组模型。
- `all_channel` 类型允许 `/v1/models` 返回分组模型与启用渠道配置模型的去重集合；禁用渠道模型不能出现在 API Key 可见列表或白名单候选中，请求时仍优先匹配真实分组。
- `supported_models` 继续作为白名单：为空表示当前访问类型范围内不限制，非空时模型列表和请求都必须过滤。
- 分组外模型只在 `all_channel` 类型下按模型名精确匹配启用渠道，不自动写入分组，也不改变分组页面数据结构。

## 入站请求解析与字段类型

- `llm.Request.PromptCacheKey`（迁移 axonhub 前叫 `InternalLLMRequest.PromptCacheKey`）必须是 `*string`（OpenAI 协议中它是缓存分桶用的字符串标识），曾误写为 `*bool`，导致客户端传入字符串时反序列化报 `json: cannot unmarshal string into Go struct field InternalLLMRequest.prompt_cache_key of type bool`。新增字段时先对照上游协议确认类型。
- `parseRequest` 中入站 body 解析失败返回 `400`（调用方错误），不要返回 `500`，避免把客户端协议不兼容误报成服务端故障。

## 前端接口解包约定

- `web/src/api/client.ts` 的 `handleResponse` 已经解包标准 `ApiResponse`（返回 `data.data`），因此 `apiClient.get<T>()` 的返回值就是业务数据本身；**不要再写 `res.data?.data`**，会得到 `undefined` 并引发 TS18046。新增 hook 时直接 `const list = await apiClient.get<T[] | null>(path); return list ?? [];`

## 多语言语言包

- 新增文案必须同时补 `web/public/locale/en.json` 与 `web/public/locale/zh_hans.json`，并同步补 `zh_hant.json`；`web/src/provider/locale.tsx` 以 `zh_hans` 的 key 结构作为类型约束，缺 key 会直接让 `tsc --noEmit` 报 TS2719。
- 校验方式：`node tmp/check_locale.js`（对比 zh_hans 与 zh_hant 的 key 集合，要求缺失与多余均为 0）。

## 设置项与渠道

- `SettingKeyModelFilter`（`model_filter`）：渠道拉取模型列表时统一应用的全局正则过滤，手动拉取与定时同步（`internal/task/sync.go`）都经过 `helper.ApplyGlobalModelFilter`，两条路径口径一致；留空不过滤，不影响已保存的渠道模型。正则保存时由 `Setting.Validate()` 用 `regexp2`（ECMAScript 模式）预校验，非法正则保存即报错；使用时同样编译校验：手动拉取遇非法正则返回 `400`，定时同步跳过该渠道并记日志。
- 渠道服务商预设：`web/src/lib/channel-presets.ts` 定义预设（类型 + base_url），`Form.tsx` 选择后一键填充，纯前端逻辑，后端无对应字段。

## passwd CLI

- `cmd/passwd.go`：`octopus passwd` 不带参数时交互式输入密码（关闭回显+二次确认）；`octopus passwd <password>` 参数形式保留，但会提示密码留在 shell 历史与进程列表的风险。命令用配置初始化 DB，取第一个用户并写入哈希后的密码；改密码后必须重启运行中的服务才生效。

## 已知问题与暂不修项（2026-10 代码评审决定保留）

- 以下 4 项在代码评审中确认存在、用户决定暂不修，**不要作为新发现重复上报**；原始证据与评审报告已删除（`docs/code-review/`，git 历史可回溯）。
- 日志分页漏读：`op/log.go` `RelayLogList` 缓存+DB 两段 offset 拼接，翻页瞬间缓存刷库会跳过一批记录；要修时改游标分页（`before_id` + 前端 `getNextPageParam` 同步改）。
- 透传与常规流式平行实现：`passthrough.go`/`stream.go` 各维护一套首字计时、空响应判定与 SSE 写出；下次改流式协议时抽公共事件处理函数（如 `writeStreamFrames(events, opts)`），平时不动。
- gzip 分支 Range 语义：`middleware/static.go` 压缩响应的 `Content-Range` total 是压缩后长度，与原文件语义不一致；静态资源无 Range 下载场景，要修时设 `Accept-Ranges: none`。
- `start_time`/`end_time` 死参数：`handlers/log.go` 后端支持但前端从未接入；要做日志时间筛选时直接补前端 UI，无需改后端。
