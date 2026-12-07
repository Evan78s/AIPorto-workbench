package consoleapi

import (
	"encoding/json"
	"fmt"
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

// pricingCustomerCoefficient 让 listPricing / pricingRouteModels / bulkPricingFromCatalog
// 共用同一对外系数 k（默认 0.9，可在 .env 覆盖），避免后台建议倍率与实际回填漂移。
func pricingCustomerCoefficient(cfg config.Config) float64 {
	k := cfg.PricingCustomerCoefficient
	if k <= 0 || math.IsNaN(k) || math.IsInf(k, 0) {
		return config.DefaultPricingCustomerCoefficient
	}
	return k
}

// suggestedSplitMultipliers 是 v7 客户价口径的建议倍率：
//
//	m_in  = k × 输入单价
//	m_out = k × 输出单价
//
// 单位天然对齐：1 元 = 100 万点，所以「每 token 扣 m 点」的数值就等于「m 元/百万 token」。
// 价格非正 / 系数非法时返回 (0,0)，表示不能生成建议，让模型继续走旧单倍率兜底，
// 绝不写出一个偏低的倍率。
func suggestedSplitMultipliers(in, out, k float64) (float64, float64) {
	if in <= 0 || out <= 0 || k <= 0 ||
		math.IsNaN(in) || math.IsNaN(out) || math.IsNaN(k) ||
		math.IsInf(in, 0) || math.IsInf(out, 0) || math.IsInf(k, 0) {
		return 0, 0
	}
	mi, mo := roundPricing6(in*k), roundPricing6(out*k)
	if mi <= 0 || mo <= 0 || math.IsInf(mi, 0) || math.IsInf(mo, 0) {
		return 0, 0
	}
	return mi, mo
}

// classifyPricingChannel 按「启用的路由」判断该真实模型走订阅套餐还是按量端点。
// 只看 enabled 路由（停用的不算），与网关 Resolve 的可见范围一致。
func classifyPricingChannel(rows []pricingRouteRow, model string) string {
	sub, payg := false, false
	for _, rr := range rows {
		if rr.model != model || !rr.enabled {
			continue
		}
		if isSubscriptionPlanBaseURL(rr.baseURL) {
			sub = true
		} else {
			payg = true
		}
	}
	switch {
	case sub && payg:
		return "mixed"
	case sub:
		return "subscription"
	case payg:
		return "payg"
	default:
		return "none"
	}
}

// pricingChannelWarning 只给提示，不自动改倍率（运营明确要求）。
// 按量通道下客户价 = 官方价 × k（k<1），毛利约为 (k−1)，缓存创建按输入价 125%
// 计费的通道亏得更多，必须由运营把该模型的两个倍率手工调到 ≥ 官方单价。
func pricingChannelWarning(kind string, k float64) string {
	switch kind {
	case "payg", "mixed":
		return fmt.Sprintf(
			"该模型存在按量计费通道：客户价按官方原价 × %.2f 售卖时，落到按量端点的流量毛利约 %.0f%%（缓存创建按输入价 125%% 计费时更差）。请到「模型价格与点数倍率」把该模型的输入 / 输出倍率手工调到 ≥ 官方单价（建议输入 ×1.25），或把这些流量改走订阅套餐通道。系统不会自动改价。",
			k, (k-1)*100)
	case "subscription":
		return fmt.Sprintf(
			"全部走订阅套餐通道：按 %.2f 系数售卖仍有充足毛利（套餐 AFP 折算成本约为官方按量价的 3%%–8%%）。注意 5 小时 / 周 / 月 AFP 共享限额，以及官方禁止把套餐文本模型用于对外 API 调用的风险。", k)
	default:
		return "该模型当前没有启用路由，倍率配置不会生效。"
	}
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

// maxPricingMultiplier 是「生效兜底倍率」的单一真源：旧单倍率、v7 输入倍率、
// 输出倍率三者取最大。必须与 routing.routesSQL、pricingFallbackMaxSQL、
// userapi.userLimitsMaxMultiplierSQL 的 GREATEST 同口径，否则运营手工把某模型
// 输入/输出倍率调高后，后台「模型路由 · 参考价提取」展示的兜底会偏低。
func maxPricingMultiplier(mult, mIn, mOut float64) float64 {
	m := mult
	for _, v := range []float64{mIn, mOut} {
		if v > m {
			m = v
		}
	}
	return m
}

const pricingRouteModelsSQL = `
	SELECT rr.model, rr.model_alias, p.code, p.base_url, rr.enabled
	FROM routing_rules rr
	JOIN upstream_providers p ON p.id = rr.provider_id
	ORDER BY rr.model, rr.model_alias`

const pricingConfiguredSQL = `
	SELECT model, input_price_per_1m::float8, output_price_per_1m::float8, credit_multiplier::float8,
	       COALESCE(input_multiplier::float8, 0), COALESCE(output_multiplier::float8, 0)
	FROM model_pricing`

// $6/$7 为可空的输入 / 输出倍率，$9=true 时显式清空两列（回滚到旧单倍率）。
// 两者都为 NULL 且 $9=false 时保留原有值，避免运营只改价格时把分开计费配置意外抹掉。
const pricingUpsertSQL = `
	INSERT INTO model_pricing(id, model, input_price_per_1m, output_price_per_1m,
	                          credit_multiplier, input_multiplier, output_multiplier, currency)
	VALUES($1,$2,$3,$4,$5,$6,$7,$8)
	ON CONFLICT (model) DO UPDATE SET input_price_per_1m=EXCLUDED.input_price_per_1m,
	output_price_per_1m=EXCLUDED.output_price_per_1m, credit_multiplier=EXCLUDED.credit_multiplier,
	currency=EXCLUDED.currency,
	input_multiplier = CASE WHEN $9::bool THEN NULL
	                        ELSE COALESCE(EXCLUDED.input_multiplier, model_pricing.input_multiplier) END,
	output_multiplier = CASE WHEN $9::bool THEN NULL
	                         ELSE COALESCE(EXCLUDED.output_multiplier, model_pricing.output_multiplier) END,
	updated_at=now()`

type pricingRouteRow struct {
	model, alias, provider, baseURL string
	enabled                         bool
}

type configuredPriceRow struct {
	in, out, mult, mIn, mOut float64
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
		if err := rows.Scan(&v.model, &v.alias, &v.provider, &v.baseURL, &v.enabled); err != nil {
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
		if err := rows.Scan(&model, &p.in, &p.out, &p.mult, &p.mIn, &p.mOut); err != nil {
			return nil, 0, err
		}
		out[model] = p
		// 三类倍率一并参与，口径与 listPricing / pricingFallbackMaxSQL 同源。
		if m := maxPricingMultiplier(p.mult, p.mIn, p.mOut); m > maxMult {
			maxMult = m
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
		entry["configured_input_multiplier"] = configured.mIn
		entry["configured_output_multiplier"] = configured.mOut
		entry["split_configured"] = configured.mIn > 0 && configured.mOut > 0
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

	k := pricingCustomerCoefficient(a.cfg)
	order, aliases, providers, enabled := groupPricingRoutes(routeRows)
	out := []map[string]any{}
	for _, model := range order {
		cp, isConfigured := configured[model]
		entry := buildPricingRouteEntry(model,
			sortedPricingKeys(aliases[model]), sortedPricingKeys(providers[model]),
			enabled[model], cp, isConfigured, baseCost, fallback)
		// v7 客户价：输入 / 输出各一个倍率，按官方按量原价 × k 建议。
		if ref, ok := lookupPricingCatalog(model); ok {
			mi, mo := suggestedSplitMultipliers(ref.InputPricePer1M, ref.OutputPricePer1M, k)
			entry["suggested_input_multiplier"] = mi
			entry["suggested_output_multiplier"] = mo
		} else {
			entry["suggested_input_multiplier"] = 0.0
			entry["suggested_output_multiplier"] = 0.0
		}
		entry["customer_coefficient"] = k
		// 只提示、不自动改价：按量通道在 k<1 时会亏，让运营自己决定是否调倍率。
		kind := classifyPricingChannel(routeRows, model)
		entry["channel_kind"] = kind
		entry["channel_warning"] = pricingChannelWarning(kind, k)
		out = append(out, entry)
	}
	writeJSON(w, 200, out)
}

type bulkPricingItem struct {
	model     string
	in, out   float64
	mult      float64 // 旧口径单倍率，保留作兜底 / 回滚开关
	mIn, mOut float64 // v7 客户价：输入 / 输出倍率
}

// selectBulkPricingItems 是纯函数，便于单测锁住一键提取的四条安全规则：
//  1. 只处理路由里真实存在的模型（按真实模型名去重）；
//  2. 默认跳过已配置的模型，不覆盖运营手工调过的价格；
//  3. 参考库无此模型时跳过，绝不按 1 倍或 0 价写入；
//  4. 方舟仅测算 / 超高价模型默认跳过。
//
// 旧单倍率一律用上游原价按 W/0.8 计算（不使用上浮 20% 的展示价）；
// v7 客户价两列按上游原价 × k 生成。coefficient 与后台展示同源。
func selectBulkPricingItems(routeRows []pricingRouteRow, configured map[string]configuredPriceRow,
	requested map[string]bool, onlyUnconfigured, includeNonProduction bool,
	baseCost, fallback, coefficient float64) ([]bulkPricingItem, []map[string]string) {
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
		mi, mo := suggestedSplitMultipliers(ref.InputPricePer1M, ref.OutputPricePer1M, coefficient)
		if mi <= 0 || mo <= 0 {
			skipped = append(skipped, map[string]string{"model": model, "reason": "原价为空或系数非法，无法生成分开计费倍率"})
			continue
		}
		items = append(items, bulkPricingItem{model: model, in: ref.InputPricePer1M, out: ref.OutputPricePer1M,
			mult: suggestedMultiplier(ref.InputPricePer1M, ref.OutputPricePer1M, baseCost, fallback),
			mIn:  mi, mOut: mo})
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
	coefficient := pricingCustomerCoefficient(a.cfg)

	items, skipped := selectBulkPricingItems(routeRows, configured, requested,
		onlyUnconfigured, req.IncludeNonProduction, baseCost, fallback, coefficient)

	tx, err := a.pg.Begin(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(r.Context())
	for _, it := range items {
		if _, err := tx.Exec(r.Context(), pricingUpsertSQL, util.NewID(), it.model, it.in, it.out,
			it.mult, it.mIn, it.mOut, "CNY", false); err != nil {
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
		"customer_coefficient":          coefficient,
	})
}
