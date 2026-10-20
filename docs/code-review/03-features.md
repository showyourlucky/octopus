# 波次 3 代码质检报告：独立特性（`fac1f1d`、`90c0d24`、`ab23db3`、`6d92870`、`1fc450f`、`a8b4a43`、`63a4407`、`d867fd8`）

> 审查范围：8 个独立特性提交，含后端 CLI / 日志筛选 / 进行中请求 / 静态资源 gzip / 前端 3 个特性。
> 审查方法：静态阅读 + 6 个定向探针实测。

## 结论速览

**必修 4 项（P0×1 / P1×3）/ 潜在风险 5 项（P2）/ 验证通过 9 项**

| 编号 | 级别 | 位置 | 一句话结论 |
| --- | --- | --- | --- |
| W3-1 | 🔴 **P0** | `internal/server/middleware/static.go:59-62` | `path.Clean("/"+...)` 对 `/` 得到 `/`，`Open("/")` 返回目录 → `st.IsDir()` 直接 `return`（不写响应不 Abort），**全站首页打不开（404）** |
| W3-2 | 🔴 P1 | `internal/model/setting.go:23` vs `:31-44` | 新增 `SettingKeyModelFilter` 未登记进 `DefaultSettings()`，`SettingSetString` 直接返回 `setting not found`（500），**`model_filter` 功能完全不可用** |
| W3-3 | 🔴 P1 | `internal/server/handlers/channel.go:170-177` | `model_filter` 只作用于 `/channel/fetch-model`，**不影响** `internal/task/sync.go` 的定时同步，两处行为不一致 |
| W3-4 | 🔴 P1 | `internal/server/middleware/static.go:65` | `strings.Contains(h, "gzip")` 把 `gzip;q=0`（明确拒绝）和 `gzip;q=0.1` 一并当作支持，向拒绝 gzip 的客户端发送 gzip 体，客户端解码失败 |
| W3-5 | 🟡 P2 | `internal/server/middleware/static.go:70-95` | 每次请求实时压缩 + `io.ReadAll` 整文件入内存；实测 666KB js 单次压缩 **13.7ms**，首屏并发请求会明显抢 CPU |
| W3-6 | 🟡 P2 | `internal/server/middleware/static.go:78-93` | gzip 分支用 `http.ServeContent` 走 `Range` → 返回 `206 + Content-Range: bytes 0-9/245`，但 `Content-Range` 的 total 是**压缩后**长度而客户端按 `Accept-Ranges` 语义理解为原文件长度，Range+gzip 组合语义混乱 |
| W3-7 | 🟡 P2 | `internal/relay/active.go:96-110` | `ListActive` 手写冒泡排序；`OutputChars` 统计的是 **SSE 帧字节数**（含 `data: `/`\n\n` 帧头），命名与语义不符，前端文案"已输出字符数"会明显偏大 |
| W3-8 | 🟡 P2 | `web/src/components/modules/log/Item.tsx:45-50` | `formatTokenSpeed` 对**非流式请求**（`ftut=0`）用总耗时当输出耗时，算出偏低且无意义的"速度"并展示在日志卡片上 |
| W3-9 | 🟡 P2 | `cmd/passwd.go:31-34` | 密码经命令行参数传入，会留在 shell history 与进程列表（`ps`/任务管理器可见） |

---

## 🔴 确认缺陷

### W3-1【P0】静态资源中间件让站点首页 404

- **位置**：`internal/server/middleware/static.go:59-62`

- **通俗解释**：
  改动前的判断是 `fileSystem.Open(c.Request.URL.Path)` —— 对 `/` 打开的是**目录**，`err == nil`，于是交给 `http.FileServer` 处理，`FileServer` 会自动把 `/` 映射到 `/index.html`，首页正常。
  改动后新增了：
  ```go
  name := path.Clean("/" + strings.TrimPrefix(c.Request.URL.Path, urlPrefix))
  f, err := fileSystem.Open(name)
  if err != nil {
      return                      // 不写响应、不 Abort → 落到 404
  }
  defer f.Close()
  st, err := f.Stat()
  if err != nil || st.IsDir() {
      return                      // 目录同样 return → 落到 404
  }
  ```
  对 `/`，`name == "/"`，`Open("/")` 成功但 `st.IsDir() == true` → 直接 `return`，既不写响应也不 `c.Abort()`，请求继续走到 gin 的 404 处理。

- **💣 不改会怎么样**：
  **整个 Web 管理界面打不开**。这不是边角场景：`static/out` 里只有 `index.html`（无子目录 `index.html`），所有前端路由都由 `index.html` + 客户端路由承担。实测（真实 `static/out` 嵌入产物）：

  ```
  GET  path=/                          AE="gzip"  -> 404 CE=""  len=18  body="404 page not found"
  GET  path=/                          AE=""      -> 404 CE=""  len=18  body="404 page not found"
  GET  path=/index.html                AE="gzip"  -> 200 CE="gzip" len=3981
  ```
  对照基线（`12a91825^` 实现）：
  ```
  GET  path=/                          AE="gzip"  -> 200 len=18 body="<html>INDEX</html>"
  ```

  也就是说：**直接访问 `http://host:port/` 得到 404，必须手动敲 `/index.html` 才能打开界面**；任何依赖根路径的服务/健康检查/反向代理探测都会失败。

- **✨ 改了会怎么样**：目录请求交回 `http.FileServer`（由它做 index.html 协商），只对真实文件走 gzip 分支。

- **🧪 复现条件**：任意部署，浏览器访问 `/`。

- **证据**：上方两组对比输出（`tmp/probe`），以及真实 `static/out` 目录清单（只有顶层 `index.html`，无子目录 index.html）。

- **🛠️ 建议 diff**：

```diff
--- a/internal/server/middleware/static.go
+++ b/internal/server/middleware/static.go
@@ 		defer f.Close()
 		st, err := f.Stat()
-		if err != nil || st.IsDir() {
+		if err != nil {
 			return
 		}
+		if st.IsDir() {
+			// 目录请求交给 http.FileServer，由它完成 index.html 协商（否则 "/" 会 404）。
+			fileserver.ServeHTTP(c.Writer, c.Request)
+			c.Abort()
+			return
+		}
```

---

### W3-2【P1】`model_filter` 设置项完全不可用

- **位置**：`internal/model/setting.go:23`（新增 key）、`internal/model/setting.go:31-44`（`DefaultSettings` 未加）、`internal/op/setting.go:33-38`（`SettingSetString` 的前置检查）

- **通俗解释**：
  `op.SettingSetString` 的第一步是查内存缓存：
  ```go
  valueCache, ok := settingCache.Get(key)
  if !ok {
      return fmt.Errorf("setting not found")
  }
  ```
  而 `settingCache` 只在 `settingRefreshCache`（`op/setting.go:114-121`）里被填充，且**只填充数据库里已有的记录**；数据库的初始记录来自 `model.DefaultSettings()`。`SettingKeyModelFilter` 没加进 `DefaultSettings()`，所以：
  - 数据库里永远没有这一行；
  - 缓存里永远没有这个 key；
  - `/api/v1/setting/set` 保存它 → `setting not found` → handler 返回 **500**；
  - `SettingGetString` 读取 → `("", err)`，`applyGlobalModelFilter` 里 `globalFilter, _ := ...` **忽略 err**，得到空串 → 判定"不过滤"。

- **💣 不改会怎么样**：
  前端设置页那个"全局模型过滤"输入框，用户填了正则、失焦保存 → 弹出错误（500）；即使忽略错误，刷新页面后输入框又是空的；模型列表过滤一次都没生效过。**这个特性（`6d92870`）等于没实现。**

- **✨ 改了会怎么样**：新库启动时自动写入 `model_filter = ""` 默认行，旧库升级时 `settingRefreshCache` 的补齐逻辑也会插入；保存/读取/过滤全链路通。

- **🧪 复现条件**：任意环境，设置页填 `^(gpt|claude)` 保存 → 观察网络面板 `/api/v1/setting/set` 返回 500；再刷新设置页，值为空。

- **证据（探针实测）**：
  ```
  DefaultSettings 已登记的 key 数量: 11
  key="model_filter" 是否登记进 DefaultSettings: false
  ```

- **🛠️ 建议 diff**：

```diff
--- a/internal/model/setting.go
+++ b/internal/model/setting.go
@@ 		{Key: SettingKeyEmptyResponseIsFailure, Value: "false"},  // 默认空回复不算失败
+		{Key: SettingKeyModelFilter, Value: ""},                   // 默认不过滤渠道模型列表
 	}
 }
```

> 补充建议：`Validate()` 的 `switch` 里也没有 `SettingKeyModelFilter` 分支（走 default 直接 `return nil`），意味着非法正则能存进库；虽然有 `applyGlobalModelFilter` 在读取时兜底报 400，但会污染设置存储。建议在 `Validate()` 里加一条 `regexp2.Compile` 预校验（与 `applyGlobalModelFilter` 保持一致的 `regexp2.ECMAScript`）。

---

### W3-3【P1】`model_filter` 不作用于定时同步，与手动拉取行为不一致

- **位置**：`internal/server/handlers/channel.go:170-177`（手动 `fetchModel` 有过滤）vs `internal/task/sync.go:48`（定时同步无过滤）

- **通俗解释**：
  `applyGlobalModelFilter` 只被 `fetchModel` handler 调用：
  ```bash
  $ git grep -n "FetchModels" -- internal/
  internal/helper/fetch.go:13:func FetchModels(...)
  internal/server/handlers/channel.go:164:  models, err := helper.FetchModels(...)   <-- 后面接 applyGlobalModelFilter
  internal/task/sync.go:48:      fetchModels, err := helper.FetchModels(ctx, channel)   <-- 没有过滤
  ```

- **💣 不改会怎么样**：
  用户以为 `model_filter` 是"全局过滤"（`CLAUDE.md` 原文："渠道拉取模型列表时的**全局**正则过滤"），实际只有手动点"拉取模型"时生效；后台每 N 小时的自动同步（`sync.go`）会把**未过滤的全量模型**写进渠道。前端手动拉取看到的是过滤后的 5 个模型，后台同步后变成 200 个，用户会认为设置"自己失效了"。

- **✨ 改了会怎么样**：两条路径口径一致。

- **🧪 复现条件**：
  1. 设置 `model_filter = ^gpt-`；
  2. 渠道页手动"拉取模型" → 只有 `gpt-*`；
  3. 等自动同步（或手动触发 `task.RUN` 的 sync）→ 渠道模型变回全量。

- **证据**：`git grep -n "FetchModels"` 输出（只有 2 个调用点，只有 1 个做了过滤）；`CLAUDE.md` 的新增段落声称"全局"。

- **🛠️ 建议 diff**：把过滤下沉到 `helper.FetchModels` 内部（这样两条路径自动一致），或在 `sync.go` 里补同样的调用。推荐前者，只改一处：

```diff
--- a/internal/helper/fetch.go
+++ b/internal/helper/fetch.go
@@ func FetchModels(ctx context.Context, request model.Channel) ([]string, error) {
-	return fetchModel, nil
+	// 全局模型过滤与具体调用方无关：手动拉取与定时同步必须口径一致。
+	return ApplyGlobalModelFilter(fetchModel)
 }
```
（把 `handlers.applyGlobalModelFilter` 挪到 `helper` 或 `relay` 层，避免 `helper` 依赖 `handlers`。）

---

### W3-4【P1】`Accept-Encoding` 判断把"明确拒绝 gzip"当成支持

- **位置**：`internal/server/middleware/static.go:65`

- **通俗解释**：
  ```go
  if strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") && gzipableExts[...] {
  ```
  `Accept-Encoding` 是带 `q` 权重的协商头。`gzip;q=0` 的意思是**明确不要 gzip**，但它包含子串 `"gzip"`，判为真。同理 `gzip;q=0.1` 会被当成完全支持（虽然结果仍可接受，但语义不对）。

- **💣 不改会怎么样**：
  声明 `Accept-Encoding: gzip;q=0` 的客户端（部分 HTTP 库、部分企业代理、`curl --compressed` 的变体配置）会收到 `Content-Encoding: gzip` 的响应体，而它明确表示不解压 → **页面白屏 / JS 解析失败**。实测：

  ```
  NEW: /_next/static/app.js  AE="gzip;q=0"  -> 200 CE="gzip"  len=41（gzip 二进制）
  OLD: /_next/static/app.js  AE="gzip;q=0"  -> 200 CE=""      len=17（明文）
  ```
  同时 `Vary: Accept-Encoding` 只在 gzip 分支设置，非 gzip 分支不设置 → 中间缓存（CDN/反代）可能把 gzip 版本发给不支持的客户端。

- **✨ 改了会怎么样**：正确解析 `q` 值，且所有分支都设 `Vary`。

- **🧪 复现条件**：`curl -H 'Accept-Encoding: gzip;q=0' http://host:port/_next/static/chunks/xxx.js` → 收到 gzip 二进制。

- **证据**：上方 OLD/NEW 对照输出。

- **🛠️ 建议 diff**（Gin 自带协商工具，最省事）：

```diff
--- a/internal/server/middleware/static.go
+++ b/internal/server/middleware/static.go
@@ 		c.Header("Cache-Control", "public, max-age=31536000, immutable")
+		// 必须始终声明 Vary，否则中间缓存可能把 gzip 版本发给不支持的客户端。
+		c.Header("Vary", "Accept-Encoding")
 
 		// 客户端支持 gzip 且文件类型可压缩时，返回 gzip 压缩版本。
-		if strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") && gzipableExts[strings.ToLower(path.Ext(name))] {
+		// 注意：不能只用 strings.Contains 判断，"gzip;q=0" 表示客户端明确拒绝 gzip。
+		if gzipableExts[strings.ToLower(path.Ext(name))] && acceptsGzip(c.GetHeader("Accept-Encoding")) {
```

```go
// acceptsGzip 按 RFC 9110 解析 Accept-Encoding，只有 gzip 的 q 值大于 0 才算支持。
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		name := strings.TrimSpace(fields[0])
		if name != "gzip" && name != "*" {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			f = strings.TrimSpace(f)
			if v, ok := strings.CutPrefix(f, "q="); ok {
				if parsed, err := strconv.ParseFloat(v, 64); err == nil {
					q = parsed
				}
			}
		}
		return q > 0
	}
	return false
}
```

---

## 🟡 潜在风险与不合理之处

### W3-5：每请求实时 gzip 的 CPU 开销

- **位置**：`internal/server/middleware/static.go:70-95`
- **实测数据**（真实 `static/out`，5 次取中位）：

  | 文件 | 原始 | gzip 后 | 单次压缩耗时 |
  | --- | --- | --- | --- |
  | `_next/static/chunks/3baf3be8833fd46a.js` | 666,043 B | 114,148 B | **13.67 ms** |
  | `_next/static/chunks/6c35fb8c7dade471.js` | 424,324 B | 112,296 B | **13.96 ms** |
  | `_next/static/chunks/ebaf7c4b0f6571bd.css` | 99,778 B | 17,415 B | 2.99 ms |
  | `index.html` | 17,919 B | 3,981 B | <1 ms |

- **具体触发场景**：首次打开页面会并发请求 5~10 个 js/css，累计 CPU 约 **50~100ms**；并发用户数多时这些 CPU 全在请求路径上，且每次请求都重算（无缓存）。此外 `io.ReadAll(f)` 把整文件读进内存，666KB × 并发数 是额外内存放大。
- **对比**：`immutable` + 一年缓存能缓解重复访问，但**冷启动与首次访问（含每个新用户）都要付这份开销**，且 `.map` 文件（sourcemap）也可能被请求、体积更大。
- **建议**：启动时（或首次请求时 `sync.Once`）预压缩并缓存 `map[string][]byte`；文件来自 `embed.FS`，内容不可变，天然适合预计算。对 666KB 文件 13.7ms 的收益是 6 倍体积减少，值得做一次而不是每次做。

### W3-6：gzip 分支下 `Range` 语义混乱

- **位置**：`internal/server/middleware/static.go:78-93`
- **实测**：
  ```
  Range  /logo.svg -> 206 Content-Range="bytes 0-9/245" CE="gzip" len=10
  ```
  `245` 是**压缩后**长度，但客户端看到 `206 + Content-Range` 会按原始资源长度理解。当前站点资源没有通过 Range 请求的（视频/大文件），实际影响低，故 P2。
- **建议**：gzip 分支显式删掉 `Accept-Ranges`（`c.Header("Accept-Ranges", "none")`）或忽略 Range（服务端返回 200 全量）。

### W3-7：`active.go` 的排序与 `OutputChars` 语义

- **排序**：`ListActive`（`active.go:96-110`）手写 O(n²) 冒泡。请求数极少（同时进行中的请求数），性能无影响，但可以用 `slices.SortFunc` 三行表达同样语义。属风格问题，**在不改其他代码的前提下可以不动**。
- **`OutputChars` 语义偏差**（`active.go` 注释"已写出字符数"、前端文案 `active.outputChars: "{count} chars out"`）：
  实际累加的是 `ra.c.Writer.Write(frame)` 的返回值，`frame` 是 `encodeSSEFrame(ev)` 的输出，含 `data: ` 前缀、`event: ` 行和 `\n\n` 结尾。以 `{"choices":[{"delta":{"content":"你好"}}]}` 为例，客户端只看到 2 个汉字，但计数是约 50 字节。**前端展示的"已输出字符数"会偏大 20~30 倍**。
- **建议**：改名为 `OutputBytes`（后端字段与前端文案同步），或在计数处减去帧头开销统计 `len(ev.Data)`。改字段名会影响 API 契约，建议直接改名并在前端同步（该接口是本次新增，无历史兼容包袱）。

### W3-8：非流式日志的 token/s 无意义

- **位置**：`web/src/components/modules/log/Item.tsx:44-50`
- **具体触发场景**：
  ```ts
  const outputMs = log.use_time - log.ftut;
  if (log.output_tokens <= 0 || outputMs <= 0) return null;
  ```
  非流式请求 `SetFirstTokenTime` 从未被调用（只有 `stream.go:159` 和 `passthrough.go:213` 在流式里调用），`RelayLog.Ftut` 保持 0 → `outputMs = use_time`。于是"输出速度"= `output_tokens / 总耗时`，把网络往返、排队、上游首字节延迟全算进了"输出时间"，得到的值系统性偏低且与流式的"速度"不可比。
- **建议 diff**：

```diff
 function formatTokenSpeed(log: { output_tokens: number; use_time: number; ftut: number }): string | null {
+    // 首字时间为 0 说明是非流式请求，没有"输出阶段"的概念，不展示速度。
+    if (log.ftut <= 0) return null;
     const outputMs = log.use_time - log.ftut;
     if (log.output_tokens <= 0 || outputMs <= 0) return null;
```

### W3-9：`passwd` 密码经命令行参数传入

- **位置**：`cmd/passwd.go:18-34`
- **具体触发场景**：`octopus passwd MySecret123`：
  - 留在 `~/.bash_history`（或 PowerShell `PSReadLine` 历史）；
  - 出现在 `ps aux` / `tasklist` 的命令行里，同机其他用户可见；
  - 进入容器编排/CI 的日志。
- **性质**：这是运维 CLI 的常见权衡（`mysqladmin -p` 也是同类问题），且已由 `cobra.ExactArgs(1)` + 空串校验保证基本可用性。定为 P2 而非 P1：需要攻击者已能在同机观察进程列表（此时往往已具备更高权限）。
- **建议**：增加交互式兜底——不带参数时从 stdin 读取（`golang.org/x/term.ReadPassword`），参数形式保留但输出一次性告警。这样既能用 `passwd`（交互）也能用 `passwd <pw>`（脚本）。

---

## ✅ 已验证无问题

1. **`90c0d24` 的 SQL 括号正确**：`query.Where("channel_id = ? OR attempts LIKE ?")` 与时间条件组合后，GORM 自动加括号。实测 DryRun 生成的 SQL：
   ```
   SELECT * FROM `relay_logs` WHERE (time >= ? AND time <= ?) AND (channel_id = ? OR attempts LIKE ?)
   ```
   **没有 OR 吃掉 AND 的优先级问题**。
2. **`90c0d24` 的前缀误匹配已被避开**：匹配串是 `%"channel_id":1,%`（后置逗号），`ChannelAttempt` 的 `channel_id` 是**第一个字段**（`internal/model/log.go:16`）所以后面必有逗号。`channel_id=11` 的记录里序列化是 `"channel_id":11,`，不会匹配 `"channel_id":1,`。GORM `serializer:json` 用标准 `encoding/json`，字段顺序＝struct 声明顺序，稳定。
3. **`90c0d24` 的 DB 路径与缓存路径行为一致**：`relayLogMatchFilter`（`op/log.go:316-324`）先比 `log.ChannelId`，再遍历 `attempt.ChannelID`；与 SQL 的 `channel_id = ? OR attempts LIKE ?` 语义等价。**注意**：`relayLogMatchFilter` 在 channel 命中时直接 `return true`，跳过了后续条件——但 `ChannelID` 是 `switch` 式的**最后一个**过滤条件（其后只有 `return true`），因此不产生漏判。
4. **`ab23db3` 的锁使用正确**：`RegisterActive`/`UpdateActiveTarget`/`AddActiveOutput`/`UnregisterActive`/`ListActive` 全部成对加解锁；`ListActive` 在锁内做深拷贝（`cp := *r`），返回后不再触碰共享 map，无 data race。`defer UnregisterActive(req.activeID)` 在 `Handler` 里紧随 `RegisterActive`，覆盖所有 return 路径与 panic（panic 由 `gin.CustomRecovery` 捕获前会执行 defer）。
5. **`ab23db3` 的鉴权正确**：`/api/v1/log/active` 挂在 `router.NewGroupRouter("/api/v1/log").Use(middleware.Auth())` 下（`handlers/log.go:22-38`），未带 token 会 401。与同在组内的 `/list`、`/clear`、`/stream-token` 一致（`/stream` 单独成组并用一次性 token，属既有设计）。
6. **`d867fd8` 前端解包正确**：`useActiveRequests` 用 `const list = await apiClient.get<ActiveRequest[] | null>(...); return list ?? [];`，符合根 `CLAUDE.md` 的"不要再写 `res.data?.data`"约定。
7. **语言包一致性**：`node tmp/check_locale.js` → `zh_hant` 缺失 0 多余 0、`en` 缺失 0 多余 0。`ab23db3`/`1fc450f` 的整体重排后 key 集合无漂移。
8. **`fac1f1d` 的 CLI 骨架正确**：`cobra.ExactArgs(1)` + `args[0] == ""` 双重校验；`conf.Load(cfgFile)` → `db.InitDB` → `defer db.Close()` 顺序正确；与 `startCmd` 共用 `cfgFile` 包级变量是 cobra 惯用法（两个命令各注册自己的 `--config` flag，不会冲突）。DB 无用户时 `First(&user)` 返回 `gorm.ErrRecordNotFound` 并被包裹成 `failed to load user: ...`，可读。
9. **`63a4407` 预设不覆盖用户已有配置**：`Form.tsx` 的 `onValueChange` 只改 `type` 与 `base_urls[0].url`（保留其余 base_urls 的 delay 等字段），不动 `keys`/`custom_header`。一键填充范围合理。

---

## 🚫 已排除的噪音（不计入结论）

- **`ab23db3`（707/702 行）与 `1fc450f`（716/716 行）的 locale 改动**：`git diff -w` 后 `web/public/locale/` 全范围真实改动仅 **18 行/文件**，其余为整体缩进重排（JSON 缩进从 2 空格改为其它宽度）。**格式噪音，不占缺陷名额。**
- **`npm run lint` 的 6 error / 13 warning**：逐条核对后全部位于本波次未触碰的文件（`animate-ui/primitives/*`、`channel/BatchImportModal.tsx`、`channel/ModelTestDialog.tsx`、`group/QuickCreateDialog.tsx`、`setting/Info.tsx`）。`channel/Form.tsx` 只有 6 条既存的 `'e' is defined but never used` 与 `'channelId' is defined but never used` warning，**不是本次新增的预设选择器引入的**。
- **`gofmt -l` 的 20 个文件**：见波次 1 说明，属全仓存量。

---

## 📊 门禁结果

| 门禁 | 命令 | 结果 | 备注 |
| --- | --- | --- | --- |
| 编译 | `go build ./...` | ✅ 无输出 | |
| 静态检查 | `go vet ./...` | ✅ 无输出 | |
| 单测 | `go test ./...` | ✅ 全绿 | 本波次 4 个缺陷**均无对应单测覆盖** |
| 格式 | `gofmt -l internal cmd` | ⚠️ 20 文件（存量） | |
| 前端类型 | `npx tsc --noEmit` | ✅ 无输出 | |
| 前端 lint | `npm run lint` | ⚠️ 6 error / 13 warning（全在未触碰文件） | |
| 语言包 | `node tmp/check_locale.js` | ✅ 缺失=0、多余=0 | |

> 关键观察：W3-1（首页 404）、W3-2（设置写不进去）、W3-4（gzip;q=0 误判）三者都能通过全部门禁——因为没有静态资源中间件的测试，也没有设置项读写的集成测试。这正是"门禁绿 ≠ 功能对"的典型地带。

---

## ⚠️ 范围外提示

同前两波次：工作区既有未提交的 `go.mod`/`go.sum`（sonic 升级）与未跟踪文件不计入结论。

---

## 🧾 临时产物

`tmp/probe/main.go` 在本波次被依次重写为 4 个探针（static 中间件行为对照、gzip 性能量化、GORM SQL 生成、DefaultSettings 登记检查），最终合并为一个可直接复跑的汇总探针（`go run ./tmp/probe`，一次输出 W3-1/W3-4/W3-5/W3-2 与 SQL 括号对照）。所有证据输出已摘录进本报告。
