package consoleapi

import (
	"encoding/csv"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"aiporto/internal/config"
)

// 内置参考库必须与 PRICING-CONFIG.csv 逐行一致。
// 后端运行时不打包 CSV，若改了 CSV 却没跑 scripts/gen-pricing-catalog.py，
// 后台「上游原价」就会显示旧价，这个测试必须拦住。
func TestPricingCatalogMatchesCSV(t *testing.T) {
	f, err := os.Open("../../PRICING-CONFIG.csv")
	if err != nil {
		t.Fatalf("open PRICING-CONFIG.csv: %v", err)
	}
	defer f.Close()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read CSV: %v", err)
	}
	if len(records) < 2 {
		t.Fatalf("CSV 只有 %d 行，缺少数据", len(records))
	}
	data := records[1:]
	if len(data) != len(pricingCatalog) {
		t.Fatalf("CSV %d 行数据，内置参考库 %d 行（改 CSV 后请重新生成）", len(data), len(pricingCatalog))
	}
	for i, rec := range data {
		e := pricingCatalog[i]
		line := i + 2
		if e.Model != rec[0] {
			t.Errorf("第 %d 行：模型名 %q != CSV %q", line, e.Model, rec[0])
			continue
		}
		in, _ := strconv.ParseFloat(rec[1], 64)
		out, _ := strconv.ParseFloat(rec[2], 64)
		mult, _ := strconv.ParseFloat(rec[3], 64)
		if math.Abs(e.InputPricePer1M-in) > 1e-9 || math.Abs(e.OutputPricePer1M-out) > 1e-9 ||
			math.Abs(e.CreditMultiplier-mult) > 1e-9 {
			t.Errorf("第 %d 行 %q：内置价/倍率与 CSV 不一致", line, e.Model)
		}
		if e.Group != rec[6] || e.PriceBasis != rec[7] {
			t.Errorf("第 %d 行 %q：分组或取价依据与 CSV 不一致", line, e.Model)
		}
		wantProduction := !strings.Contains(rec[6], "仅测算") && rec[0] != "qwen-deep-research"
		if e.Production != wantProduction {
			t.Errorf("第 %d 行 %q：Production=%v，期望 %v（应与 apply-pricing.sh 排除项一致）",
				line, e.Model, e.Production, wantProduction)
		}
	}
}

func TestPricingCatalogProductionSplit(t *testing.T) {
	prod, non := 0, 0
	for _, e := range pricingCatalog {
		if e.Production {
			prod++
		} else {
			non++
		}
	}
	if prod != 63 || non != 9 {
		t.Errorf("内置参考库分组异常：生产 %d（应 63）、非生产 %d（应 9）", prod, non)
	}
}

func TestPricingCatalogLookup(t *testing.T) {
	ref, ok := lookupPricingCatalog("deepseek-flash")
	if !ok || ref.InputPricePer1M != 2 || ref.OutputPricePer1M != 8 || !ref.Production {
		t.Fatalf("基准模型查找失败：%+v ok=%v", ref, ok)
	}
	ark, ok := lookupPricingCatalog("doubao-seed-2.0-mini")
	if !ok || ark.Production {
		t.Error("方舟仅测算行应能查到原价，但必须标记 Production=false")
	}
	if _, ok := lookupPricingCatalog("my-private-model"); ok {
		t.Error("参考库不该命中未收录的模型")
	}
}

// 上浮 20% 只能进展示字段，绝不能进倍数：m = W/0.8 本身已含 20% 毛利率，
// 再乘 1.2 会让客户点数平白多消耗 20%（双重加价）。
func TestPricingCatalogMarkupIsDisplayOnly(t *testing.T) {
	const baseCost = 0.8
	fallback := config.DefaultPricingFallbackMultiplier
	if pricingCatalogMarkup != 1.2 {
		t.Fatalf("markup = %v, want 1.2", pricingCatalogMarkup)
	}
	entry := buildPricingRouteEntry("deepseek-flash", []string{"ds"}, []string{"deepseek"}, true,
		configuredPriceRow{}, false, baseCost, fallback)
	if got := entry["markup_20_input"].(float64); math.Abs(got-2.4) > 1e-9 {
		t.Errorf("上浮 20%% 输入参考价 = %v, want 2.4", got)
	}
	if got := entry["markup_20_output"].(float64); math.Abs(got-9.6) > 1e-9 {
		t.Errorf("上浮 20%% 输出参考价 = %v, want 9.6", got)
	}
	if got := entry["suggested_multiplier"].(float64); math.Abs(got-10.0) > 1e-9 {
		t.Errorf("建议倍率被上浮价污染：= %v, want 10.0（W/0.8，用上游原价）", got)
	}
	// 明确断言「误用上浮价」会得到不同结果，防止有人把 markup 接进公式后测试仍通过。
	if marked := suggestedMultiplier(2*pricingCatalogMarkup, 8*pricingCatalogMarkup, baseCost, fallback); math.Abs(marked-10.0) < 1e-9 {
		t.Error("上浮价算出的倍率竟与原价相同，本测试失去防护意义")
	}

	// 参考库无记录：不能给出偏低的倍率，必须退回兜底，让运营手工填写。
	missing := buildPricingRouteEntry("my-private-model", nil, nil, true,
		configuredPriceRow{}, false, baseCost, fallback)
	if missing["reference"] != nil {
		t.Error("无参考价时 reference 应为 null")
	}
	if got := missing["suggested_multiplier"].(float64); got != fallback {
		t.Errorf("无参考价时建议倍率 = %v, want 兜底 %v", got, fallback)
	}

	// 已配置模型：状态与已保存价格要带回页面，方便对照参考价。
	saved := buildPricingRouteEntry("deepseek-flash", nil, nil, true,
		configuredPriceRow{in: 3, out: 9, mult: 2}, true, baseCost, fallback)
	if saved["configured"] != true || saved["configured_multiplier"].(float64) != 2 {
		t.Error("已配置模型的保存值未回填到响应")
	}
}

func TestPricingBaseCost(t *testing.T) {
	def := config.DefaultPricingBaseCostPer1M
	if got := pricingBaseCost(config.Config{PricingBaseCostPer1M: def}); got != def {
		t.Errorf("default base cost = %v, want %v", got, def)
	}
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if got := pricingBaseCost(config.Config{PricingBaseCostPer1M: bad}); got != def {
			t.Errorf("bad base cost %v = %v, want %v", bad, got, def)
		}
	}
	if got := pricingBaseCost(config.Config{PricingBaseCostPer1M: 6.5}); got != 6.5 {
		t.Errorf("custom base cost = %v, want 6.5", got)
	}
}

func TestGroupPricingRoutes(t *testing.T) {
	rows := []pricingRouteRow{
		{model: "m1", alias: "a1", provider: "p1", enabled: false},
		{model: "m1", alias: "a2", provider: "p2", enabled: true},
		{model: "m1", alias: "a1", provider: "p1", enabled: false},
		{model: "m2", alias: "b1", provider: "p1", enabled: false},
	}
	order, aliases, providers, enabled := groupPricingRoutes(rows)
	if len(order) != 2 || order[0] != "m1" || order[1] != "m2" {
		t.Fatalf("order = %v, want [m1 m2]", order)
	}
	if got := strings.Join(sortedPricingKeys(aliases["m1"]), ","); got != "a1,a2" {
		t.Errorf("aliases = %q, want a1,a2", got)
	}
	if got := strings.Join(sortedPricingKeys(providers["m1"]), ","); got != "p1,p2" {
		t.Errorf("providers = %q, want p1,p2", got)
	}
	if !enabled["m1"] || enabled["m2"] {
		t.Error("启用状态应按「任一启用路由」聚合")
	}
}

// 一键提取的四条安全规则：不覆盖已配置、跳过仅测算、跳过参考库缺失、
// 且倍率按上游原价 W/0.8 算（不受上浮 20% 影响）。
func TestSelectBulkPricingItems(t *testing.T) {
	const baseCost = 0.8
	fallback := config.DefaultPricingFallbackMultiplier
	routes := []pricingRouteRow{
		{model: "deepseek-flash", alias: "ds", provider: "p1", enabled: true},
		{model: "kimi-k3.1-pro-prime", alias: "kimi", provider: "p2", enabled: true},
		{model: "doubao-seed-2.0-mini", alias: "doubao", provider: "p3", enabled: true},
		{model: "my-private-model", alias: "c", provider: "p4", enabled: true},
		{model: "qwen-plus", alias: "q", provider: "p5", enabled: true},
	}
	configured := map[string]configuredPriceRow{"qwen-plus": {in: 4.8, out: 64, mult: 80}}

	items, skipped := selectBulkPricingItems(routes, configured, nil, true, false, baseCost, fallback)
	if len(items) != 2 || len(skipped) != 3 {
		t.Fatalf("默认应保存 2 个、跳过 3 个，实际 saved=%d skipped=%d", len(items), len(skipped))
	}
	if items[0].model != "deepseek-flash" || math.Abs(items[0].mult-10.0) > 1e-9 {
		t.Errorf("基准模型倍率 = %v, want 10.0", items[0].mult)
	}
	if items[1].model != "kimi-k3.1-pro-prime" || math.Abs(items[1].mult-170.0) > 1e-9 {
		t.Errorf("最贵模型倍率 = %v, want 170.0", items[1].mult)
	}
	if math.Abs(items[0].in-2.0) > 1e-9 || math.Abs(items[0].out-8.0) > 1e-9 {
		t.Error("写入价格必须是上游原价，不能用上浮 20% 展示价")
	}

	// 指定 models 时只处理指定模型。
	items2, _ := selectBulkPricingItems(routes, nil, map[string]bool{"qwen-plus": true}, true, false, baseCost, fallback)
	if len(items2) != 1 || items2[0].model != "qwen-plus" {
		t.Errorf("models 过滤失效：%v", items2)
	}
	// 显式 include_non_production 后，仅测算行也可写入（仍跳过参考库缺失）。
	items3, _ := selectBulkPricingItems(routes, nil, nil, true, true, baseCost, fallback)
	if len(items3) != 4 {
		t.Errorf("include_non_production 应保存 4 个，实际 %d", len(items3))
	}
	// only_unconfigured=false 时才允许覆盖已配置价格。
	items4, _ := selectBulkPricingItems(routes, configured, nil, false, false, baseCost, fallback)
	if len(items4) != 3 {
		t.Errorf("覆盖模式下应保存 3 个，实际 %d", len(items4))
	}
}

func TestPricingCatalogSQL(t *testing.T) {
	for _, s := range []string{"routing_rules", "upstream_providers", "rr.model", "rr.model_alias", "p.code", "rr.enabled"} {
		if !strings.Contains(pricingRouteModelsSQL, s) {
			t.Errorf("pricingRouteModelsSQL is missing %q", s)
		}
	}
	for _, s := range []string{"model_pricing", "credit_multiplier::float8"} {
		if !strings.Contains(pricingConfiguredSQL, s) {
			t.Errorf("pricingConfiguredSQL is missing %q", s)
		}
	}
	for _, s := range []string{"INSERT INTO model_pricing", "ON CONFLICT (model)", "DO UPDATE SET", "updated_at=now()"} {
		if !strings.Contains(pricingUpsertSQL, s) {
			t.Errorf("pricingUpsertSQL is missing %q", s)
		}
	}
}
