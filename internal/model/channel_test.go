package model

import "testing"

func TestNormalizeKeyLoadBalanceMode(t *testing.T) {
	tests := []struct {
		name string
		mode string
		want string
	}{
		{name: "空值默认故障转移", mode: "", want: KeyLoadBalanceModeFailover},
		{name: "未知值默认故障转移", mode: "unknown", want: KeyLoadBalanceModeFailover},
		{name: "保留故障转移", mode: KeyLoadBalanceModeFailover, want: KeyLoadBalanceModeFailover},
		{name: "保留轮询", mode: KeyLoadBalanceModeRoundRobin, want: KeyLoadBalanceModeRoundRobin},
		{name: "保留随机", mode: KeyLoadBalanceModeRandom, want: KeyLoadBalanceModeRandom},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeKeyLoadBalanceMode(tt.mode); got != tt.want {
				t.Fatalf("NormalizeKeyLoadBalanceMode(%q) = %q, want %q", tt.mode, got, tt.want)
			}
		})
	}
}

func TestGetCandidateKeysFailoverSortsByKeyID(t *testing.T) {
	channel := Channel{
		KeyLoadBalanceMode: KeyLoadBalanceModeFailover,
		Keys: []ChannelKey{
			{ID: 30, Enabled: true, ChannelKey: "key-30"},
			{ID: 10, Enabled: true, ChannelKey: "key-10"},
			{ID: 20, Enabled: true, ChannelKey: "key-20"},
		},
	}

	got := channel.GetCandidateKeys()
	assertKeyIDs(t, got, []int{10, 20, 30})
}

func TestGetCandidateKeysRoundRobinSortsByLastUseThenID(t *testing.T) {
	channel := Channel{
		KeyLoadBalanceMode: KeyLoadBalanceModeRoundRobin,
		Keys: []ChannelKey{
			{ID: 30, Enabled: true, ChannelKey: "key-30", LastUseTimeStamp: 200},
			{ID: 20, Enabled: true, ChannelKey: "key-20", LastUseTimeStamp: 100},
			{ID: 10, Enabled: true, ChannelKey: "key-10", LastUseTimeStamp: 100},
		},
	}

	got := channel.GetCandidateKeys()
	assertKeyIDs(t, got, []int{10, 20, 30})
}

func assertKeyIDs(t *testing.T, keys []ChannelKey, want []int) {
	t.Helper()
	if len(keys) != len(want) {
		t.Fatalf("候选 Key 数量 = %d, want %d", len(keys), len(want))
	}
	for i := range want {
		if keys[i].ID != want[i] {
			t.Fatalf("候选 Key[%d].ID = %d, want %d", i, keys[i].ID, want[i])
		}
	}
}

func TestStripURLMarker(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://open.bigmodel.cn/api/paas/v4#", "https://open.bigmodel.cn/api/paas/v4"},
		{"https://ark.cn-beijing.volces.com/api/v3##", "https://ark.cn-beijing.volces.com/api/v3"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1"},
		{"https://api.openai.com/v1/", "https://api.openai.com/v1"},
		{"", ""},
	}
	for _, c := range cases {
		if got := StripURLMarker(c.in); got != c.want {
			t.Errorf("StripURLMarker(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestChannelCapabilitySetsAreDisjoint 守门三类请求能力集合必须互斥：
// 同一个渠道类型不能既算 chat 又算 decision（或 embedding），否则 relay 的
// 三路分发会在兼容性检查里出现「两个分支同时成立」的歧义。
func TestChannelCapabilitySetsAreDisjoint(t *testing.T) {
	all := map[OutboundType]string{
		OutboundTypeOpenAIChat:          "OpenAIChat",
		OutboundTypeOpenAIResponse:      "OpenAIResponse",
		OutboundTypeAnthropic:           "Anthropic",
		OutboundTypeGemini:              "Gemini",
		OutboundTypeVolcengine:          "Volcengine",
		OutboundTypeOpenAIEmbedding:     "OpenAIEmbedding",
		OutboundTypeSystemOne:           "SystemOne",
		OutboundTypeCloudflareWorkersAI: "CloudflareWorkersAI",
	}
	for typ, name := range all {
		capabilities := 0
		if IsChatChannelType(typ) {
			capabilities++
		}
		if IsEmbeddingChannelType(typ) {
			capabilities++
		}
		if IsDecisionChannelType(typ) {
			capabilities++
		}
		if capabilities != 1 {
			t.Errorf("渠道类型 %s(%d) 命中 %d 类能力，要求恰好命中 1 类", name, typ, capabilities)
		}
	}

	// 反向断言：决策渠道绝不能被当成 chat 渠道兜底，chat 渠道也不能承接决策请求。
	for _, typ := range []OutboundType{OutboundTypeSystemOne, OutboundTypeCloudflareWorkersAI} {
		if IsChatChannelType(typ) || IsEmbeddingChannelType(typ) {
			t.Errorf("决策渠道类型 %d 不应支持 chat / embedding", typ)
		}
	}
	if IsDecisionChannelType(OutboundTypeOpenAIChat) || IsDecisionChannelType(OutboundTypeOpenAIEmbedding) {
		t.Error("chat / embedding 渠道不应支持决策请求")
	}
}
