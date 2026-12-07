package consoleapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// rangeDates 仍被运营后台「用量看板」使用，days 上限必须锁住。
func TestRangeDates(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/admin/usage?days=7", nil)
	from, to := rangeDates(req)
	if to.Sub(from) < 6*24*time.Hour {
		t.Fatalf("expected at least 7 days range, got %v", to.Sub(from))
	}
	req = httptest.NewRequest("GET", "/api/admin/usage?days=9999", nil)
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
