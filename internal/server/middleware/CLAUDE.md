# internal/server/middleware 工作记忆

## 静态资源

- 根路径 `/` 打开目录时必须回退到 `index.html`，不能让 Gin 落到 404。
- gzip 只在 `Accept-Encoding` 明确允许且质量值大于 0 时启用；所有静态响应都设置 `Vary: Accept-Encoding`。
- `Accept-Encoding` 同时出现明确编码和 `*` 时，明确编码的质量值优先于通配符。
- 回归测试位于 `static_test.go`，修改协商逻辑后必须运行 middleware 测试。
- 生产路径 `StaticEmbed` 在启动时用 `buildGzipCache` 把全部可压缩文件预压缩一次并缓存，请求命中缓存直接回发压缩字节；`StaticLocal`（开发模式）不预压缩，仍走实时压缩。修改压缩逻辑时两条路径都要考虑。
