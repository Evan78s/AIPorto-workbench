package consoleapi

import (
	"strings"
	"testing"

	"aiporto/internal/modelkind"
	"aiporto/internal/routing"
)

// 后台状态 SQL 的口径必须与 internal/routing.pickAutoAliases 一致，
// 否则后台显示的首选模型与网关真正会切到的模型会漂移。
// 同时它必须按 model_kind 动态分组（而非写死场景白名单），
// 这样运营后来在后台新增的生图 / 生视频模型才会自动出现在状态卡片里。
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
	for _, forbidden := range []string{
		"model_kind IN", "model_kind =", "kind IN (", "AND kind",
	} {
		if strings.Contains(autoRouteStatusSQL, forbidden) {
			t.Errorf("autoRouteStatusSQL must not whitelist kinds, found %q", forbidden)
		}
	}
}

// 后台下发的 supported_kinds 必须与网关能力表同源，不能各写一份。
func TestAutoRouteStatusKindsShared(t *testing.T) {
	kinds := routing.SupportedAutoKinds()
	if len(kinds) == 0 || kinds[0] != string(modelkind.Text) {
		t.Fatalf("text must be first supported kind, got %v", kinds)
	}
	for _, k := range kinds {
		if !routing.SupportedAutoKind(k) {
			t.Errorf("SupportedAutoKinds() returned %q but SupportedAutoKind() rejects it", k)
		}
	}
}
