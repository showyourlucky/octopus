package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// parseRelayLogFilter 的守门测试。
// 重点：旧参数 channel=（按渠道名）必须被显式拒绝，不能静默返回全量日志。
func TestParseRelayLogFilterRejectsDeprecatedChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name    string
		query   string
		wantErr bool
		// wantNil 表示"没有任何筛选条件"，即返回全量日志
		wantNil bool
	}{
		{name: "无筛选条件返回全量", query: "/api/v1/log/list", wantNil: true},
		{name: "channel_id 正常过滤", query: "/api/v1/log/list?channel_id=1"},
		{name: "channel_id 非数字应报错", query: "/api/v1/log/list?channel_id=abc", wantErr: true},
		{name: "旧参数 channel 必须报错", query: "/api/v1/log/list?channel=openai", wantErr: true},
		{name: "旧参数 channel 空值视为未传", query: "/api/v1/log/list?channel=", wantNil: true},
		{name: "新旧参数混用仍必须报错", query: "/api/v1/log/list?group=gpt&channel=openai", wantErr: true},
		{name: "retried 非布尔应报错", query: "/api/v1/log/list?retried=maybe", wantErr: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest("GET", c.query, nil)

			filter, err := parseRelayLogFilter(ctx)

			if c.wantErr {
				if err == nil {
					t.Fatalf("期望报错但通过了；filter=%+v", filter)
				}
				return
			}
			if err != nil {
				t.Fatalf("不期望报错但得到: %v", err)
			}
			if c.wantNil && filter != nil {
				t.Fatalf("期望返回 nil（不过滤）但得到 filter=%+v", filter)
			}
		})
	}
}

// 旧参数被拒绝时，错误信息必须明确指出替代参数，避免调用方还要去翻文档。
func TestParseRelayLogFilterDeprecatedChannelMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	ctx.Request = httptest.NewRequest("GET", "/api/v1/log/list?channel=openai", nil)

	_, err := parseRelayLogFilter(ctx)
	if err == nil {
		t.Fatal("期望报错")
	}
	msg := err.Error()
	for _, keyword := range []string{"channel_id", "弃用"} {
		if !strings.Contains(msg, keyword) {
			t.Errorf("错误信息缺少关键字 %q，实际为: %s", keyword, msg)
		}
	}
}
