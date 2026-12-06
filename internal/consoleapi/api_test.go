package consoleapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 客户控制台的每一条查询都必须带租户过滤；新增 SQL 常量时本测试会自动覆盖。
func TestConsoleQueriesHaveTenantFilter(t *testing.T) {
	queries := map[string]string{
		"overview":       consoleOverviewSQL,
		"by_model":       consoleByModelSQL,
		"daily":          consoleDailySQL,
		"keys":           consoleKeysSQL,
		"recharges":      consoleRechargesSQL,
		"usage_export":   consoleUsageExportSQL,
		"bill_export":    consoleBillExportSQL,
		"snippet_models": consoleSnippetModelsSQL,
	}
	for name, q := range queries {
		if !strings.Contains(q, "tenant_id = $1") {
			t.Errorf("%s query is missing mandatory tenant filter: %s", name, q)
		}
	}
}

func TestTenantComesFromContextOnly(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/console/overview", nil)
	if got := tenantIDFrom(req); got != "" {
		t.Fatalf("expected empty tenant from unauthenticated request, got %q", got)
	}
	req = req.WithContext(context.WithValue(req.Context(), tenantCtxKey, "t_only_me"))
	if got := tenantIDFrom(req); got != "t_only_me" {
		t.Fatalf("expected t_only_me, got %q", got)
	}
}

// CSV 导出列是白名单：不得包含 prompt 正文、客户 key 或租户信息。
func TestCSVExportAllowlist(t *testing.T) {
	row := UsageExportRow{
		RequestID: "req-1", CreatedAt: "2026-11-23 10:00:00", Model: "demo-model",
		Endpoint: "/v1/chat/completions", PromptTokens: 10, CompletionTokens: 20,
		StatusCode: 200, LatencyMS: 123, TTFTMS: 45, Cost: 0.12345678,
	}
	data := RenderUsageCSV([]UsageExportRow{row})
	records, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"request_id", "created_at", "model", "endpoint",
		"prompt_tokens", "completion_tokens", "status_code", "latency_ms", "ttft_ms", "cost"}
	if strings.Join(records[0], ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected header: %v", records[0])
	}
	joined := strings.ToLower(string(data))
	for _, forbidden := range []string{"prompt_text", "messages", "api_key", "tenant_id", "sk-wb-"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("CSV contains forbidden field/value %q", forbidden)
		}
	}
}

func TestRangeDates(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/console/usage/daily?days=7", nil)
	from, to := rangeDates(req)
	if to.Sub(from) < 6*24*time.Hour {
		t.Fatalf("expected at least 7 days range, got %v", to.Sub(from))
	}
	req = httptest.NewRequest("GET", "/api/console/usage/daily?days=9999", nil)
	from, to = rangeDates(req)
	if to.Sub(from) > 366*24*time.Hour {
		t.Fatalf("days must be capped at 365, got %v", to.Sub(from))
	}
}

// 审计只写元数据：即便请求体里带着一次性明文 key，也不能进入 audit_logs.detail。
func TestAuditDetailNeverContainsBodyOrAuth(t *testing.T) {
	body := `{"name":"x","api_key_plaintext":"sk-wb-SHOULD_NOT_APPEAR","password":"SECRET"}`
	req := httptest.NewRequest("POST", "/api/admin/tenants?plan_code=basic", strings.NewReader(body))
	req.Header.Set("Authorization", "Basic dXNlcjpzZWNyZXQ=")
	raw, err := json.Marshal(AuditDetail(req, 201, 7))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.ToLower(string(raw))
	for _, forbidden := range []string{"sk-wb-", "secret", "password", "dXNlcjpzZWNyZXQ=", "api_key_plaintext"} {
		if strings.Contains(joined, strings.ToLower(forbidden)) {
			t.Errorf("audit detail leaked %q: %s", forbidden, joined)
		}
	}
}

// 通道别名必须允许与厂商真实模型名完全相同，用户端才能直接显示可辨识的官方名。
func TestChannelAliasMayEqualModelName(t *testing.T) {
	req := channelReq{
		Name:    "DeepSeek 主力",
		Alias:   "deepseek-chat",
		BaseURL: " https://api.deepseek.com/ ",
		Model:   "deepseek-chat",
	}
	if msg := normalizeChannelReq(&req); msg != "" {
		t.Fatalf("alias equal to model name must be accepted, got: %s", msg)
	}
	if req.Alias != "deepseek-chat" || req.Model != "deepseek-chat" {
		t.Fatalf("normalize changed alias/model: alias=%q model=%q", req.Alias, req.Model)
	}

	// 真实模型留空时默认同别名：别名本身就是官方名也要正常工作。
	// 用按量端点验证——订阅套餐端点不允许把别名当作真实模型名（见下方断言）。
	blankModel := channelReq{Name: "官方直连", Alias: "deepseek-chat", BaseURL: "https://api.deepseek.com"}
	if msg := normalizeChannelReq(&blankModel); msg != "" {
		t.Fatalf("model defaulting to alias failed: %s", msg)
	}
	if blankModel.Model != blankModel.Alias {
		t.Fatalf("expected model=%q, got %q", blankModel.Alias, blankModel.Model)
	}

	// 订阅套餐端点不支持自动拉取模型，留空不能回退成别名，否则上游会返回 404 UnsupportedModel。
	planBlank := channelReq{Name: "方舟套餐", Alias: "ark-code-latest", BaseURL: "https://ark.cn-beijing.volces.com/api/plan/v3"}
	if msg := normalizeChannelReq(&planBlank); msg == "" {
		t.Fatal("subscription plan channel must reject blank model instead of falling back to alias")
	}
}

// 客户控制台的调用示例必须使用公网 /v1 地址，不能写死 127.0.0.1。
func TestSnippetAPIBase(t *testing.T) {
	cases := []struct {
		public string
		target string
		want   string
	}{
		{"https://gw.aiporto.net", "https://www.aiporto.net/console", "https://gw.aiporto.net/v1"},
		{"https://gw.aiporto.net/v1/", "https://www.aiporto.net/console", "https://gw.aiporto.net/v1"},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8081/console", "http://127.0.0.1:8080/v1"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", tc.target, nil)
		if got := snippetAPIBase(tc.public, req); got != tc.want {
			t.Errorf("snippetAPIBase(%q) = %q, want %q", tc.public, got, tc.want)
		}
	}

	req := httptest.NewRequest("GET", "http://www.aiporto.net/console", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	if got := snippetAPIBase("", req); got != "https://www.aiporto.net/v1" {
		t.Fatalf("expected HTTPS request host fallback, got %q", got)
	}
}
