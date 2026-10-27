package relay

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateUpstreamBody(t *testing.T) {
	// 空 body
	if got := truncateUpstreamBody(nil); got != "(empty)" {
		t.Errorf("empty body = %q", got)
	}
	// 短文本原样返回
	if got := truncateUpstreamBody([]byte("  hello  ")); got != "hello" {
		t.Errorf("short body = %q", got)
	}
	// 截断点落在多字节字符中间时回退到 UTF-8 边界，不产生非法字节序列
	var sb strings.Builder
	for i := 0; i < 700; i++ {
		sb.WriteString("你好") // 每个汉字 3 字节、每次重复 6 字节，共 4200 字节；2000 处切在某个汉字的中间
	}
	got := truncateUpstreamBody([]byte(sb.String()))
	if !strings.HasSuffix(got, "...(truncated)") {
		t.Errorf("truncated body should have suffix, got %q", got[len(got)-20:])
	}
	cut := strings.TrimSuffix(got, "...(truncated)")
	if !utf8.ValidString(cut) {
		t.Errorf("truncated body is not valid UTF-8")
	}
	if len(cut) > 2000 {
		t.Errorf("cut = %d bytes, want <= 2000", len(cut))
	}
}
