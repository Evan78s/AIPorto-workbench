package consoleapi

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"sort"

	"aiporto/internal/config"
	"aiporto/internal/util"
)

// pricingCatalogEntry 是内置「上游原价参考库」的一行，数据由
// scripts/gen-pricing-catalog.py 从 PRICING-CONFIG.csv 生成。
// 价格是上游成本原价（元/百万 token），不含任何加价；溢价只体现在套餐售价。
// Production=false 的行为方舟 Medium 仅测算或建议不上架的超高价模型，
// 与 scripts/apply-pricing.sh 的默认排除项一致，一键提取时跳过。
type pricingCatalogEntry struct {
	Model            string  `json:"model"`
	InputPricePer1M  float64 `json:"input_price_per_1m"`
	OutputPricePer1M float64 `json:"output_price_per_1m"`
	CreditMultiplier float64 `json:"credit_multiplier"`
	Group            string  `json:"group"`
	PriceBasis       string  `json:"price_basis"`
	Production       bool    `json:"production"`
}

// pricingCatalogMarkup 仅用于「上浮 20% 参考价」的展示，不参与倍率计算。
// 现有 m = W / 0.8 已含 20% 毛利率（成本上界 0.8、售价 1 元/百万点），再乘 1.2 会双重加价，
// 让客户点数平白多消耗 20%。此处只把「原价 ×1.2」作为参考价并列展示。
const pricingCatalogMarkup = 1.2

// pricingBaseCost 让 listPricing / pricingRouteModels / bulkPricingFromCatalog
// 三处共用同一基准，避免 .env 改了 PRICING_BASE_COST_PER_1M 后建议倍率漂移。
func pricingBaseCost(cfg config.Config) float64 {
	base := cfg.PricingBaseCostPer1M
	if base <= 0 || math.IsNaN(base) || math.IsInf(base, 0) {
		return config.DefaultPricingBaseCostPer1M
	}
	return base
}

func lookupPricingCatalog(model string) (pricingCatalogEntry, bool) {
	for _, e := range pricingCatalog {
		if e.Model == model {
			return e, true
		}
	}
	return pricingCatalogEntry{}, false
}

func roundPricing6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func sortedPricingKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

const pricingRouteModelsSQL = `
	SELECT rr.model, rr.model_alias, p.code, rr.enabled
	FROM routing_rules rr
	JOIN upstream_providers p ON p.id = rr.provider_id
	ORDER BY rr.model, rr.model_alias`

const pricingConfiguredSQL = `
	SELECT model, input_price_per_1m::float8, output_price_per_1m::float8, credit_multiplier::float8
	FROM model_pricing`

const pricingUpsertSQL = `
	INSERT INTO model_pricing(id, model, input_price_per_1m, output_price_per_1m, credit_multiplier, currency)
	VALUES($1,$2,$3,$4,$5,$6)
	ON CONFLICT (model) DO UPDATE SET input_price_per_1m=EXCLUDED.input_price_per_1m,
	output_price_per_1m=EXCLUDED.output_price_per_1m, credit_multiplier=EXCLUDED.credit_multiplier,
	currency=EXCLUDED.currency, updated_at=now()`

type pricingRouteRow struct {
	model, alias, provider string
	enabled                bool
}

type configuredPriceRow struct {
	in, out, mult float64
}

// readPricingRouteRows 读出路由列表。按真实模型名去重合并的动作放在纯函数里，
// 便于单测覆盖「同一模型多条路由/多别名」的情况。
func (a *API) readPricingRouteRows(r *http.Request) ([]pricingRouteRow, error) {
	rows, err := a.pg.Query(r.Context(), pricingRouteModelsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pricingRouteRow{}
	for rows.Next() {
		var v pricingRouteRow
		if err := rows.Scan(&v.model, &v.alias, &v.provider, &v.enabled); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (a *API) readConfiguredPrices(r *http.Request) (map[string]configuredPriceRow, float64, error) {
	rows, err := a.pg.Query(r.Context(), pricingConfiguredSQL)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := map[string]configuredPriceRow{}
	maxMult := 0.0
	for rows.Next() {
		var model string
		var p configuredPriceRow
		if err := rows.Scan(&model, &p.in, &p.out, &p.mult); err != nil {
			return nil, 0, err
		}
		out[model] = p
		if p.mult > maxMult {
			maxMult = p.mult
		}
	}
	return out, maxMult, rows.Err()
}

// groupPricingRoutes 按真实模型名去重，聚合别名、厂商与「是否有任一启用路由」。
func groupPricingRoutes(rows []pricingRouteRow) ([]string, map[string]map[string]bool, map[string]map[string]bool, map[string]bool) {
	order := []string{}
	seen := map[string]bool{}
	aliases := map[string]map[string]bool{}
	providers := map[string]map[string]bool{}
	enabled := map[string]bool{}
	for _, rr := range rows {
		if !seen[rr.model] {
			seen[rr.model] = true
			order = append(order, rr.model)
			aliases[rr.model] = map[string]bool{}
			providers[rr.model] = map[string]bool{}
		}
		aliases[rr.model][rr.alias] = true
		providers[rr.model][rr.provider] = true
		if rr.enabled {
			enabled[rr.model] = true
		}
	}
	return order, aliases, providers, enabled
}

// buildPricingRouteEntry 是纯函数，便于单测锁住两条容易改错的规则：
//  1. 上浮 20% 只写进 markup_20_* 展示字段，绝不进入 suggested_multiplier；
//  2. 参考库没有该模型时，建议倍率退回兜底，绝不给出偏低的 1 倍。
func buildPricingRouteEntry(model string, aliases, providers []string, enabled bool,
	configured configuredPriceRow, isConfigured bool, baseCost, fallback float64) map[string]any {
	entry := map[string]any{
		"model":               model,
		"aliases":             aliases,
		"providers":           providers,
		"enabled":             enabled,
		"configured":          isConfigured,
		"fallback_multiplier": fallback,
	}
	if isConfigured {
		entry["configured_input"] = configured.in
		entry["configured_output"] = configured.out
		entry["configured_multiplier"] = configured.mult
	}
	ref, hasRef := lookupPricingCatalog(model)
	if !hasRef {
		entry["reference"] = nil
		entry["suggested_multiplier"] = fallback
		return entry
	}
	entry["reference"] = ref
	entry["markup_20_input"] = roundPricing6(ref.InputPricePer1M * pricingCatalogMarkup)
	entry["markup_20_output"] = roundPricing6(ref.OutputPricePer1M * pricingCatalogMarkup)
	// 用上游原价按 W/0.8 算，不用上浮价：m = W/0.8 本身已含 20% 毛利率。
	entry["suggested_multiplier"] = suggestedMultiplier(ref.InputPricePer1M, ref.OutputPricePer1M, baseCost, fallback)
	return entry
}

// pricingRouteModels 给后台「模型价格与点数倍率」页提供按路由模型对齐的视图：
// 列出真实模型名、别名/厂商、内置参考库的上游原价、上浮 20% 参考价（仅展示）、
// W/0.8 建议倍率，以及该模型是否已在 model_pricing 保存价格。
// 参考价来自编译进二进制的内置库，不依赖运行时读取 CSV，也不调用上游 /models
// （厂商该端点只返回模型名，不返回价格）。
func (a *API) pricingRouteModels(w http.ResponseWriter, r *http.Request) {
	routeRows, err := a.readPricingRouteRows(r)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	configured, maxMult, err := a.readConfiguredPrices(r)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	baseCost := pricingBaseCost(a.cfg)
	fallback := effectiveFallbackMultiplier(a.cfg.PricingFallbackMultiplier, maxMult)

	order, aliases, providers, enabled := groupPricingRoutes(routeRows)
	out := []map[string]any{}
	for _, model := range order {
		cp, isConfigured := configured[model]
		out = append(out, buildPricingRouteEntry(model,
			sortedPricingKeys(aliases[model]), sortedPricingKeys(providers[model]),
			enabled[model], cp, isConfigured, baseCost, fallback))
	}
	writeJSON(w, 200, out)
}

type bulkPricingItem struct {
	model   string
	in, out float64
	mult    float64
}

// selectBulkPricingItems 是纯函数，便于单测锁住一键提取的四条安全规则：
//  1. 只处理路由里真实存在的模型（按真实模型名去重）；
//  2. 默认跳过已配置的模型，不覆盖运营手工调过的价格；
//  3. 参考库无此模型时跳过，绝不按 1 倍或 0 价写入；
//  4. 方舟仅测算 / 超高价模型默认跳过。
//
// 倍率一律用上游原价按 W/0.8 计算，不使用上浮 20% 的展示价。
func selectBulkPricingItems(routeRows []pricingRouteRow, configured map[string]configuredPriceRow,
	requested map[string]bool, onlyUnconfigured, includeNonProduction bool,
	baseCost, fallback float64) ([]bulkPricingItem, []map[string]string) {
	items := []bulkPricingItem{}
	skipped := []map[string]string{}
	order, _, _, _ := groupPricingRoutes(routeRows)
	for _, model := range order {
		if len(requested) > 0 && !requested[model] {
			continue
		}
		if onlyUnconfigured {
			if _, ok := configured[model]; ok {
				skipped = append(skipped, map[string]string{"model": model, "reason": "已配置价格，未覆盖"})
				continue
			}
		}
		ref, ok := lookupPricingCatalog(model)
		if !ok {
			skipped = append(skipped, map[string]string{"model": model, "reason": "内置参考库无此模型价格，需手工填写"})
			continue
		}
		if !ref.Production && !includeNonProduction {
			skipped = append(skipped, map[string]string{"model": model, "reason": "仅测算 / 不建议上架，已跳过"})
			continue
		}
		items = append(items, bulkPricingItem{model: model, in: ref.InputPricePer1M, out: ref.OutputPricePer1M,
			mult: suggestedMultiplier(ref.InputPricePer1M, ref.OutputPricePer1M, baseCost, fallback)})
	}
	return items, skipped
}

// bulkPricingFromCatalog 是「一键提取各模型价格」的后端实现：把内置参考库里
// 核对过的上游原价，按 W/0.8 建议倍率单事务写入 model_pricing。
// 默认只处理「尚未配置的路由模型」，已配置的不覆盖，避免误改运营手工调过的价格；
// 方舟仅测算与 qwen-deep-research 默认跳过，需显式 include_non_production 才写入。
func (a *API) bulkPricingFromCatalog(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Models               []string `json:"models"`
		OnlyUnconfigured     *bool    `json:"only_unconfigured"`
		IncludeNonProduction bool     `json:"include_non_production"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil && err != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	onlyUnconfigured := true
	if req.OnlyUnconfigured != nil {
		onlyUnconfigured = *req.OnlyUnconfigured
	}
	requested := map[string]bool{}
	for _, m := range req.Models {
		requested[m] = true
	}

	routeRows, err := a.readPricingRouteRows(r)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	configured, maxMult, err := a.readConfiguredPrices(r)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	baseCost := pricingBaseCost(a.cfg)
	fallback := effectiveFallbackMultiplier(a.cfg.PricingFallbackMultiplier, maxMult)

	items, skipped := selectBulkPricingItems(routeRows, configured, requested,
		onlyUnconfigured, req.IncludeNonProduction, baseCost, fallback)

	tx, err := a.pg.Begin(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(r.Context())
	for _, it := range items {
		if _, err := tx.Exec(r.Context(), pricingUpsertSQL, util.NewID(), it.model, it.in, it.out, it.mult, "CNY"); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"saved":                         len(items),
		"skipped":                       len(skipped),
		"skipped_reasons":               skipped,
		"base_cost_per_1m":              baseCost,
		"effective_fallback_multiplier": fallback,
	})
}
