package consoleapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// 只读确认接口必须挂在双因素鉴权组内；用 GET 验证路由存在（POST 会触发
// auditWrite 落库，需要真实 pg，这里用源码断言覆盖）。
func TestDailyUsageRouteMounted(t *testing.T) {
	a := &API{}
	r := chi.NewRouter()
	a.Mount(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/admin/tenants/t-1/daily-usage", nil))
	if w.Code == http.StatusNotFound {
		t.Fatal("GET /api/admin/tenants/{id}/daily-usage is not mounted")
	}

	api, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`r.Get("/tenants/{id}/daily-usage", a.tenantDailyUsage)`,
		`r.Post("/tenants/{id}/reset-daily-usage", a.resetTenantDailyUsage)`,
	} {
		if !strings.Contains(string(api), want) {
			t.Errorf("api.go must register %q inside the admin auth group", want)
		}
	}
}

// 口径说明必须同时点明「只清日闸」与「账单不变」，否则运营会误以为删除消费记录。
func TestDailyUsageNoteStatesScope(t *testing.T) {
	for _, want := range []string{"仅清零当天日额度计数", "月/周期累计", "用量看板", "账本流水不变", "不是删除消费记录"} {
		if !strings.Contains(dailyUsageNote, want) {
			t.Errorf("dailyUsageNote must state %q", want)
		}
	}
}

// 重置必须走 quota 包同源入口，不能在后台另写一套 Redis key 或改账单表。
func TestResetUsesQuotaLimiterOnly(t *testing.T) {
	src, err := os.ReadFile("daily_usage.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, want := range []string{
		"a.limiter.ResetDayUsage",
		"a.limiter.DayUsage",
		"quota.NextMidnight",
		"reset_daily_usage",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("daily_usage.go must use %q", want)
		}
	}
	for _, forbidden := range []string{"DELETE FROM usage_logs", "UPDATE usage_logs", "billing_ledger", "CreditMonthKey"} {
		if strings.Contains(s, forbidden) {
			t.Errorf("daily_usage.go must not touch %q", forbidden)
		}
	}
}
