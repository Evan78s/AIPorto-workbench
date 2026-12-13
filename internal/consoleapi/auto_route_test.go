package consoleapi

import (
	"strings"
	"testing"
)

// 后台状态 SQL 的口径必须与 internal/routing.pickAutoAliases 一致，
// 否则后台显示的首选模型与网关真正会切到的模型会漂移。
func TestAutoRouteStatusSQLShape(t *testing.T) {
	for _, want := range []string{
		"COALESCE(rr.model_kind, 'text')",
		"NULLIF(GREATEST(mp.input_multiplier::float8, 0), 0)",
		"NULLIF(GREATEST(mp.credit_multiplier::float8, 0), 0)",
		"$1::float8",
		"p.status = 'active'",
		"k.status = 'active'",
		"rr.enabled = true",
		"rr.model_alias <> 'auto'",
		"GROUP BY",
		"ORDER BY kind, mult, alias",
	} {
		if !strings.Contains(autoRouteStatusSQL, want) {
			t.Errorf("autoRouteStatusSQL missing %q", want)
		}
	}
}
