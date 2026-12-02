package proxy

import (
	"errors"
	"strings"
	"testing"
)

func TestUpstreamPath(t *testing.T) {
	cases := []struct {
		name     string
		protocol string
		baseURL  string
		incoming string
		want     string
	}{
		{"default keeps v1", "openai_compatible", "https://api.deepseek.com", "/v1/chat/completions", "/v1/chat/completions"},
		{"empty keeps v1", "", "", "/v1/chat/completions", "/v1/chat/completions"},
		{"explicit no_v1 strips v1", "openai_compatible_no_v1", "https://api.deepseek.com", "/v1/chat/completions", "/chat/completions"},
		{"explicit no_v1 other endpoint", "openai_compatible_no_v1", "", "/v1/models", "/models"},
		{"explicit no_v1 idempotent", "openai_compatible_no_v1", "", "/chat/completions", "/chat/completions"},
		{"agent plan v3 auto strips v1", "openai_compatible", "https://ark.cn-beijing.volces.com/api/plan/v3", "/v1/chat/completions", "/chat/completions"},
		{"coding plan v3 auto strips v1", "openai_compatible", "https://ark.cn-beijing.volces.com/api/coding/v3/", "/v1/chat/completions", "/chat/completions"},
		{"ark pay as you go v3 auto strips v1", "openai_compatible", "https://ark.cn-beijing.volces.com/api/v3", "/v1/chat/completions", "/chat/completions"},
		{"openai base v1 idempotent", "openai_compatible", "https://api.openai.com/v1", "/v1/chat/completions", "/chat/completions"},
		{"zhipu v4 auto strips v1", "openai_compatible", "https://open.bigmodel.cn/api/paas/v4", "/v1/models", "/models"},
		{"v1beta is not versioned", "openai_compatible", "https://x.com/v1beta", "/v1/chat/completions", "/v1/chat/completions"},
		{"anthropic agent plan keeps v1 messages", "anthropic_messages", "https://ark.cn-beijing.volces.com/api/plan", "/v1/messages", "/v1/messages"},
		{"anthropic official v1 base strips v1", "anthropic_messages", "https://api.anthropic.com/v1", "/v1/messages", "/messages"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := upstreamPath(tc.protocol, tc.baseURL, tc.incoming); got != tc.want {
				t.Fatalf("upstreamPath(%q, %q, %q) = %q, want %q", tc.protocol, tc.baseURL, tc.incoming, got, tc.want)
			}
		})
	}
}

// 502 不能只回一句裸的 upstream unavailable，否则终端用户和运营方都无法自查。
func TestUpstreamUnavailableMessage(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, "upstream unavailable"},
		{"response header timeout", errors.New("net/http: timeout awaiting response headers"), "stream:true"},
		{"deadline", errors.New("context deadline exceeded (Client.Timeout exceeded while awaiting headers)"), "UPSTREAM_HEADER_TIMEOUT"},
		{"client canceled", errors.New("context canceled"), "断开"},
		{"connection refused", errors.New("dial tcp: connection refused"), "核查"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := upstreamUnavailableMessage(tc.err)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("upstreamUnavailableMessage(%v) = %q，期望包含 %q", tc.err, got, tc.want)
			}
		})
	}
}
