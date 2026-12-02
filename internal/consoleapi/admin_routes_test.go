package consoleapi

import (
	"os"
	"strings"
	"testing"
)

// admin 域是运营域：根路径必须直达运营后台登录页，且 /console 侧栏必须
// 无条件保留进后台的入口。历史上曾把入口改成「仅已登录时显示」，导致
// 运营方打开 admin 根域名被拦在 cw- 令牌页、完全找不到登录入口。
func TestAdminDomainLoginEntryIsAlwaysReachable(t *testing.T) {
	app, err := os.ReadFile("../../frontend/src/App.jsx")
	if err != nil {
		t.Fatalf("read App.jsx: %v", err)
	}
	if strings.Count(string(app), `to="/admin"`) < 2 {
		t.Errorf("root path and fallback must both redirect to /admin, got:\n%s", app)
	}
	if strings.Contains(string(app), `to="/console"`) {
		t.Errorf("root path must not redirect to /console (that page requires a cw- token):\n%s", app)
	}

	console, err := os.ReadFile("../../frontend/src/console/ConsoleApp.jsx")
	if err != nil {
		t.Fatalf("read ConsoleApp.jsx: %v", err)
	}
	if !strings.Contains(string(console), `to="/admin"`) {
		t.Error("/console sidebar must always expose a link to /admin")
	}
	if strings.Contains(string(console), "hasAdminSession && (") {
		t.Error("/console admin entry must not be gated behind an existing admin session")
	}
}
