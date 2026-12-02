package op

import "testing"

// TestNormalizeEndpointPath 守门「端点路径覆盖」的入库形态。
// 出站库是 BaseURL + EndpointPath 直接相加，缺前导斜杠会拼出畸形 URL，
// 因此入库前必须统一成以 "/" 开头（空值保持空，表示回退出站默认路径）。
func TestNormalizeEndpointPath(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "空值保持空", in: "", want: ""},
		{name: "纯空白视为空", in: "   ", want: ""},
		{name: "标准路径原样保留", in: "/v1/decide", want: "/v1/decide"},
		{name: "缺前导斜杠补齐", in: "v1/decide", want: "/v1/decide"},
		{name: "首尾空白被裁掉", in: "  decide  ", want: "/decide"},
		{name: "只有斜杠原样保留", in: "/", want: "/"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeEndpointPath(tc.in); got != tc.want {
				t.Fatalf("normalizeEndpointPath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
