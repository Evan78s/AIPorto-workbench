package consoleapi

import (
	"strings"
	"testing"

	"aiporto/internal/autostrategy"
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
		"ORDER BY eff.mult, eff.alias",
		"route_probe_results",
		"MAX(pr.quality_score)",
		"LEFT JOIN probe ON probe.alias = eff.alias",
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

// 后台策略清单必须来自 internal/autostrategy，不能前端另写一份；
// 且候选池排序用 RankAutoPool，与网关 AutoAlias 完全同源。
func TestAutoRouteStrategySharedSource(t *testing.T) {
	strategies := autostrategy.All()
	if len(strategies) != 2 {
		t.Fatalf("want A and B, got %+v", strategies)
	}
	if strategies[0].Code != string(autostrategy.QualitySpeed) || strategies[1].Code != string(autostrategy.QualityCost) {
		t.Fatalf("strategy order drifted: %+v", strategies)
	}
	inputs := []routing.PoolInput{
		{Alias: "cheap-slow", Cost: 1.8, Capabilities: []string{"text"}, Probe: routing.ProbeScore{Quality: 95, LatencyMS: 900, Samples: 5}},
		{Alias: "fast-pricey", Cost: 24.3, Capabilities: []string{"text"}, Probe: routing.ProbeScore{Quality: 95, LatencyMS: 120, Samples: 5}},
	}
	if got := routing.RankAutoPool(inputs, autostrategy.QualitySpeed)[0].Alias; got != "fast-pricey" {
		t.Fatalf("status card must rank by the same strategy as gateway, A gave %s", got)
	}
	if got := routing.RankAutoPool(inputs, autostrategy.QualityCost)[0].Alias; got != "cheap-slow" {
		t.Fatalf("status card must rank by the same strategy as gateway, B gave %s", got)
	}
}

// 配置写入只碰单行表，且幂等；绝不改路由 / 价格 / 用量数据。
func TestAutoRouteConfigUpsertSQLShape(t *testing.T) {
	if !strings.Contains(autoRouteConfigUpsertSQL, "ON CONFLICT (id) DO UPDATE") {
		t.Error("config write must be idempotent")
	}
	for _, forbidden := range []string{"routing_rules", "model_pricing", "usage_logs", "billing_ledger"} {
		if strings.Contains(autoRouteConfigUpsertSQL, forbidden) {
			t.Errorf("config SQL must not touch %s", forbidden)
		}
	}
	if !strings.Contains(autostrategy.SelectSQL, "auto_route_config") {
		t.Error("SelectSQL must read the same config table")
	}
}
