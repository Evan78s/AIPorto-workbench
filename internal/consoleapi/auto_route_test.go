package consoleapi

import (
	"strings"
	"testing"

	"aiporto/internal/modality"
	"aiporto/internal/routing"
)

// 后台状态 SQL 的口径必须与 internal/routing.pickAutoCandidates 一致，
// 否则后台显示的候选池与网关真正会选的模型会漂移。
// 同时它必须按 input_modalities 动态取能力集合（而非写死模态白名单），
// 这样运营后来在后台新增的多模态模型才会自动出现在状态卡片里。
func TestAutoRouteStatusSQLShape(t *testing.T) {
	for _, want := range []string{
		"COALESCE(rr.input_modalities, ARRAY['text']::text[])",
		"NULLIF(GREATEST(mp.input_multiplier::float8, 0), 0)",
		"NULLIF(GREATEST(mp.credit_multiplier::float8, 0), 0)",
		"$1::float8",
		"p.status = 'active'",
		"k.status = 'active'",
		"rr.enabled = true",
		"rr.model_alias <> 'auto'",
		"GROUP BY",
		"ORDER BY mult, alias",
	} {
		if !strings.Contains(autoRouteStatusSQL, want) {
			t.Errorf("autoRouteStatusSQL missing %q", want)
		}
	}
	for _, forbidden := range []string{
		"model_kind IN", "model_kind =", "modalities IN", "AND kind",
	} {
		if strings.Contains(autoRouteStatusSQL, forbidden) {
			t.Errorf("autoRouteStatusSQL must not whitelist kinds, found %q", forbidden)
		}
	}
}

// 后台下发的 supported_modalities 必须与网关能力表同源，不能各写一份。
func TestAutoRouteStatusModalitiesShared(t *testing.T) {
	mods := routing.SupportedModalities()
	if len(mods) == 0 || mods[0] != string(modality.Text) {
		t.Fatalf("text must be first supported modality, got %v", mods)
	}
	for _, m := range mods {
		if !routing.SupportedModality(m) {
			t.Errorf("SupportedModalities() returned %q but SupportedModality() rejects it", m)
		}
	}
}
