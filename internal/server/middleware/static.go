package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"path"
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
		if err != nil || st.IsDir() {
			return
		}

		c.Header("Cache-Control", "public, max-age=31536000, immutable")

		// 客户端支持 gzip 且文件类型可压缩时，返回 gzip 压缩版本。
		if strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") && gzipableExts[strings.ToLower(path.Ext(name))] {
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
