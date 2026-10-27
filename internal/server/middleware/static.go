package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"

	"time"

	"github.com/gin-gonic/gin"
)

func StaticEmbed(urlPrefix string, embedFS fs.FS) gin.HandlerFunc {
	// 启动时把全部可压缩静态资源预压缩一次并缓存，
	// 请求时直接回发缓存结果，避免每次请求实时压缩造成的堆峰值与 CPU 开销。
	return static(urlPrefix, http.FS(embedFS), buildGzipCache(embedFS))
}

func StaticLocal(urlPrefix string, localPath string) gin.HandlerFunc {
	// 本地目录（开发模式）不预压缩，请求时仍走实时压缩。
	return static(urlPrefix, http.Dir(localPath), nil)
}

// 可压缩的内容类型（按扩展名判断）
var gzipableExts = map[string]bool{
	".html": true,
	".js":   true,
	".mjs":  true,
	".css":  true,
	".json": true,
	".xml":  true,
	".svg":  true,
	".txt":  true,
	".map":  true,
}

// gzipCacheEntry 预压缩缓存条目：压缩后的完整字节 + 原始文件信息（供 ServeContent 计算 Content-Length）。
type gzipCacheEntry struct {
	data    []byte
	name    string
	modTime time.Time
}

// buildGzipCache 遍历文件系统，把所有可压缩文件压缩一次后按路径缓存。
// 返回 nil 表示没有可缓存内容（或遍历失败），请求时回退到实时压缩。
func buildGzipCache(embedFS fs.FS) map[string]*gzipCacheEntry {
	cache := make(map[string]*gzipCacheEntry)
	err := fs.WalkDir(embedFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !gzipableExts[strings.ToLower(path.Ext(p))] {
			return nil
		}
		data, err := fs.ReadFile(embedFS, p)
		if err != nil {
			return nil // 单个文件读取失败不影响其余文件的缓存
		}
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(data); err != nil {
			return nil
		}
		if err := gz.Close(); err != nil {
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return nil
		}
		// 路径统一加前导 "/"，与 static() 里的 name 口径一致
		cache["/"+p] = &gzipCacheEntry{data: buf.Bytes(), name: d.Name(), modTime: st.ModTime()}
		return nil
	})
	if err != nil || len(cache) == 0 {
		return nil
	}
	return cache
}

func static(urlPrefix string, fileSystem http.FileSystem, gzipCache map[string]*gzipCacheEntry) gin.HandlerFunc {
	fileserver := http.FileServer(fileSystem)
	if urlPrefix != "" {
		fileserver = http.StripPrefix(urlPrefix, fileserver)
	}
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api") {
			c.Next()
			return
		}
		name := path.Clean("/" + strings.TrimPrefix(c.Request.URL.Path, urlPrefix))
		f, err := fileSystem.Open(name)
		if err != nil {
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return
		}
		if st.IsDir() {
			f.Close()
			name = path.Join(name, "index.html")
			f, err = fileSystem.Open(name)
			if err != nil {
				return
			}
			defer f.Close()
			st, err = f.Stat()
			if err != nil || st.IsDir() {
				return
			}
		}

		c.Header("Cache-Control", "public, max-age=31536000, immutable")

		// 客户端支持 gzip 且文件类型可压缩时，返回 gzip 压缩版本。
		c.Header("Vary", "Accept-Encoding")
		if acceptsEncoding(c.GetHeader("Accept-Encoding"), "gzip") && gzipableExts[strings.ToLower(path.Ext(name))] {
			// 预压缩缓存命中：直接回发缓存的压缩字节，不再实时压缩。
			if entry, ok := gzipCache[name]; ok {
				c.Header("Content-Encoding", "gzip")
				http.ServeContent(c.Writer, c.Request, entry.name, entry.modTime, bytes.NewReader(entry.data))
				c.Abort()
				return
			}
			data, err := io.ReadAll(f)
			if err == nil {
				var buf bytes.Buffer
				gz := gzip.NewWriter(&buf)
				if _, err := gz.Write(data); err == nil {
					if err := gz.Close(); err == nil {
						c.Header("Content-Encoding", "gzip")
						c.Header("Vary", "Accept-Encoding")
						// 用压缩后的数据走 ServeContent，保证 Content-Length 正确。
						http.ServeContent(c.Writer, c.Request, st.Name(), st.ModTime(), bytes.NewReader(buf.Bytes()))
						c.Abort()
						return
					}
				}
			}
		}

		fileserver.ServeHTTP(c.Writer, c.Request)
		c.Abort()
	}
}

// acceptsEncoding 按 HTTP quality 值判断客户端是否真正接受指定编码。
func acceptsEncoding(header, encoding string) bool {
	var wildcardQuality float64
	var wildcardSeen bool
	var explicitQuality float64
	var explicitSeen bool
	for _, item := range strings.Split(strings.ToLower(header), ",") {
		parts := strings.Split(strings.TrimSpace(item), ";")
		name := strings.TrimSpace(parts[0])
		if name != encoding && name != "*" {
			continue
		}
		quality := 1.0
		for _, param := range parts[1:] {
			keyValue := strings.SplitN(strings.TrimSpace(param), "=", 2)
			if len(keyValue) == 2 && strings.TrimSpace(keyValue[0]) == "q" {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(keyValue[1]), 64)
				if err != nil {
					return false
				}
				quality = parsed
			}
		}
		if name == encoding {
			explicitQuality = quality
			explicitSeen = true
		} else {
			wildcardQuality = quality
			wildcardSeen = true
		}
	}
	if explicitSeen {
		return explicitQuality > 0
	}
	return wildcardSeen && wildcardQuality > 0
}
