package consoleapi

import (
	"os"
	"strings"
	"testing"
)

// admin 域是纯运营域：根路径与兜底都必须直达运营后台登录页。
// 运营侧遗留的客户控制台（需 cw- 令牌的租户数据页）已整体下线，
// 前端不得再出现该入口或页面组件，避免运营方被拦在无法登录的死页。
func TestAdminDomainHasNoConsoleEntry(t *testing.T) {
	app, err := os.ReadFile("../../frontend/src/App.jsx")
	if err != nil {
		t.Fatalf("read App.jsx: %v", err)
	}
	if strings.Count(string(app), `to="/admin"`) < 2 {
		t.Errorf("root path and fallback must both redirect to /admin, got:\n%s", app)
	}
	for _, forbidden := range []string{"/console", "ConsoleApp"} {
		if strings.Contains(string(app), forbidden) {
			t.Errorf("App.jsx must not reference removed console page %q:\n%s", forbidden, app)
		}
	}

	admin, err := os.ReadFile("../../frontend/src/admin/AdminApp.jsx")
	if err != nil {
		t.Fatalf("read AdminApp.jsx: %v", err)
	}
	if strings.Contains(string(admin), "/console") {
		t.Errorf("admin sidebar must not link to the removed console page:\n%s", admin)
	}
}
