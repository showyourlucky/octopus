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

	"github.com/gin-gonic/gin"
)

func StaticEmbed(urlPrefix string, embedFS fs.FS) gin.HandlerFunc {
	fs := http.FS(embedFS)
	return static(urlPrefix, fs)
}

func StaticLocal(urlPrefix string, localPath string) gin.HandlerFunc {
	fs := http.Dir(localPath)
	return static(urlPrefix, fs)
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

func static(urlPrefix string, fileSystem http.FileSystem) gin.HandlerFunc {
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
			// 压缩失败则回退到普通方式（文件指针已读完，需重新打开）。
			if f2, err := fileSystem.Open(name); err == nil {
				defer f2.Close()
				if st2, err := f2.Stat(); err == nil && !st2.IsDir() {
					http.ServeContent(c.Writer, c.Request, st2.Name(), st2.ModTime(), f2)
					c.Abort()
					return
				}
			}
			return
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
