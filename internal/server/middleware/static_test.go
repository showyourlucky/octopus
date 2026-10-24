package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func TestStaticRootAndGzipNegotiation(t *testing.T) {
	files := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("index")},
		"logo.svg":   &fstest.MapFile{Data: []byte("<svg></svg>")},
	}
	handler := StaticEmbed("", files)
	for _, tc := range []struct {
		name     string
		path     string
		encoding string
		gzip     bool
	}{
		{name: "root", path: "/"},
		{name: "gzip disabled by quality", path: "/logo.svg", encoding: "gzip;q=0", gzip: false},
		{name: "gzip accepted", path: "/logo.svg", encoding: "gzip", gzip: true},
		{name: "explicit gzip overrides wildcard", path: "/logo.svg", encoding: "*;q=0,gzip;q=1", gzip: true},
		{name: "explicit gzip denial overrides wildcard", path: "/logo.svg", encoding: "*;q=1,gzip;q=0", gzip: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Accept-Encoding", tc.encoding)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = req
			handler(c)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			if (rec.Header().Get("Content-Encoding") == "gzip") != tc.gzip {
				t.Fatalf("content encoding = %q", rec.Header().Get("Content-Encoding"))
			}
			if rec.Header().Get("Vary") != "Accept-Encoding" {
				t.Fatalf("vary = %q", rec.Header().Get("Vary"))
			}
		})
	}
}
