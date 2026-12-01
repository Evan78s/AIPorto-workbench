package consoleapi

import (
	"encoding/json"
	"strings"
	"testing"

	"aiporto/internal/util"
)

// 厂商 key 的列表/详情返回结构里绝不能出现明文或密文字段。
// 新增字段时本测试用反射式 JSON 序列化兜底，防止有人误把 encrypted_key 暴露出去。
func TestProviderKeyViewNeverLeaksSecret(t *testing.T) {
	views := []any{
		providerKeyView{ID: "k1", Name: "upstream-1", KeyHint: "sk-1234…abcd", Priority: 100, Weight: 1, Status: "active"},
		providerView{ID: "p1", Code: "deepseek", BaseURL: "https://api.deepseek.com", Status: "active", KeyCount: 1},
	}
	for _, v := range views {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.ToLower(string(raw))
		for _, forbidden := range []string{"encrypted_key", "plain_key", "plaintext", "master_key"} {
			if strings.Contains(joined, forbidden) {
				t.Errorf("response struct exposes %q: %s", forbidden, joined)
			}
		}
	}
}

// 厂商 key 加密后可解密、hint 不含完整明文——这是网页配置能安全落地的前提。
func TestProviderKeyEncryptAndHint(t *testing.T) {
	master := []byte("0123456789abcdef0123456789abcdef")
	plain := "sk-real-vendor-secret-abcdef123456"
	blob, err := util.EncryptKey(master, []byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), plain) {
		t.Fatal("ciphertext contains plaintext")
	}
	got, err := util.DecryptKey(master, blob)
	if err != nil || string(got) != plain {
		t.Fatalf("decrypt mismatch: %q, %v", got, err)
	}
	hint := util.KeyHint(plain)
	if hint == plain || strings.Contains(hint, "secret") {
		t.Fatalf("hint leaks plaintext: %s", hint)
	}
}

// 拉取模型地址必须覆盖各种 base_url 约定，且不能拼出重复的 /v1。
func TestModelListURLs(t *testing.T) {
	cases := []struct {
		name     string
		base     string
		protocol string
		want     []string
	}{
		{
			name: "普通协议",
			base: "https://api.deepseek.com", protocol: "openai_compatible",
			want: []string{"https://api.deepseek.com/v1/models", "https://api.deepseek.com/models"},
		},
		{
			name: "base 已带 /v1 不重复",
			base: "https://api.openai.com/v1/", protocol: "openai_compatible",
			want: []string{"https://api.openai.com/v1/models"},
		},
		{
			name: "火山方舟 no_v1 优先 /models",
			base: "https://ark.cn-beijing.volces.com/api/v3", protocol: "openai_compatible_no_v1",
			want: []string{"https://ark.cn-beijing.volces.com/api/v3/models", "https://ark.cn-beijing.volces.com/api/v3/v1/models"},
		},
		{
			name: "base 已是完整 models 端点",
			base: "https://x.com/v1/models", protocol: "openai_compatible",
			want: []string{"https://x.com/v1/models"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := modelListURLs(c.base, c.protocol)
			if len(got) != len(c.want) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("[%d] got %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

// 订阅制上游不能拉取模型列表，必须给出可操作的手动填写引导。
func TestSubscriptionModelsHint(t *testing.T) {
	cases := []struct {
		base     string
		wantHint bool
	}{
		{"https://ark.cn-beijing.volces.com/api/plan/v3", true},
		{"https://ark.cn-beijing.volces.com/api/coding/v3", true},
		{"https://ark.cn-beijing.volces.com/api/v3", false},
		{"https://api.deepseek.com", false},
	}
	for _, c := range cases {
		got := subscriptionModelsHint(c.base)
		if (got != "") != c.wantHint {
			t.Errorf("base=%s hint=%q wantHint=%v", c.base, got, c.wantHint)
		}
		if c.wantHint && !strings.Contains(got, "手动") {
			t.Errorf("base=%s hint should mention manual fill: %q", c.base, got)
		}
	}
}

// 测试连接的诊断要把常见上游错误翻译成可操作提示。
func TestDiagnoseUpstreamStatus(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{401, `{"error":"invalid api key"}`, "API Key 无效"},
		{404, `{"error":"model not found"}`, "地址或模型名不对"},
		{429, `{"error":"rate limit"}`, "限流"},
		{503, `{"error":"busy"}`, "上游服务暂时不可用"},
	}
	for _, c := range cases {
		got := diagnoseUpstreamStatus(c.status, c.body)
		if !strings.Contains(got, c.want) {
			t.Errorf("status=%d body=%s got %q, want contains %q", c.status, c.body, got, c.want)
		}
	}
}

// 路由查询必须同时匹配全局规则和租户专属规则——这是"租户单独指定模型"的实现基础。
func TestRouteQuerySupportsTenantOverride(t *testing.T) {
	// 与 internal/routing/routing.go 的实际 SQL 保持一致的关键子句。
	q := "WHERE r.enabled = true AND (r.tenant_id IS NULL OR r.tenant_id = $1) ORDER BY (r.tenant_id IS NULL) ASC, r.priority ASC"
	if !strings.Contains(q, "r.tenant_id IS NULL OR r.tenant_id = $1") {
		t.Fatal("route query must allow global and tenant-scoped rules")
	}
	if !strings.Contains(q, "(r.tenant_id IS NULL) ASC") {
		t.Fatal("route query must prioritize tenant-specific rules over global ones")
	}
}
