package consoleapi

import (
	"net/http"

	"aiporto/internal/modality"
	"aiporto/internal/routing"
)

// autoRouteStatusSQL 列出可用别名、各自支持的输入模态与「贵不贵」的排序键，
// 供运营后台展示 auto 候选池。口径与 internal/routing.pickAutoCandidates 一致：
// 分开计费（v7）优先用 input_multiplier，NULL / 0 时回退旧 credit_multiplier，
// 两者都没配则用 $1 兜底倍率；按 (最小倍率, 别名) 升序，与网关覆盖匹配的遍历顺序相同。
// 过滤条件沿用路由口径（enabled、厂商 active、有活跃密钥），这里看的是全局路由，
// 不含租户专属维度：后台展示的是「默认候选池」，租户专属路由可能让个别客户不同。
// 与网关一样不改 routesSQL 计费热路径，也不新增表。
const autoRouteStatusSQL = `
	WITH eff AS (
		SELECT rr.model_alias AS alias,
		       COALESCE(rr.input_modalities, ARRAY['text']::text[]) AS modalities,
		       MIN(COALESCE(NULLIF(GREATEST(mp.input_multiplier::float8, 0), 0),
		                    NULLIF(GREATEST(mp.credit_multiplier::float8, 0), 0),
		                    $1::float8)) AS mult
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		LEFT JOIN model_pricing mp ON mp.model = rr.model
		WHERE rr.enabled = true
		  AND rr.model_alias <> 'auto'
		  AND EXISTS (SELECT 1 FROM upstream_keys k
		              WHERE k.provider_id = p.id AND k.status = 'active')
		GROUP BY rr.model_alias, COALESCE(rr.input_modalities, ARRAY['text']::text[])
	)
	SELECT alias, modalities, mult FROM eff ORDER BY mult, alias
`

// autoRouteStatus 是只读状态接口：运营在「模型路由」页能看到 auto 开关、
// 已登记的输入模态、以及按倍率排好的候选池（每个候选带能力集合）。
// 不做任何写入，也不改变网关行为。
//
// 后台新增模型后，这条 SQL 会自动多出一行，与网关 pickAutoCandidates 同源，
// 因此运营能立刻看到新模型「已算入队列」。pending 列出该模型能力里
// 网关端点还没适配的模态：这些能力先入队，端点补齐并登记后自动可用。
func (a *API) autoRouteStatus(w http.ResponseWriter, r *http.Request) {
	var explicit bool
	if err := a.pg.QueryRow(r.Context(),
		`SELECT EXISTS(SELECT 1 FROM routing_rules WHERE model_alias = $1 AND enabled = true)`,
		routing.AutoAliasName).Scan(&explicit); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	rows, err := a.pg.Query(r.Context(), autoRouteStatusSQL, a.cfg.PricingFallbackMultiplier)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()

	type candidate struct {
		Alias          string   `json:"alias"`
		Modalities     []string `json:"modalities"`
		ModalityLabels []string `json:"modality_labels"`
		Multiplier     float64  `json:"multiplier"`
		Pending        []string `json:"pending"`
		Ready          bool     `json:"ready"`
	}
	candidates := []candidate{}
	for rows.Next() {
		var alias string
		var mods []string
		var mult float64
		if err := rows.Scan(&alias, &mods, &mult); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		mods = modality.NormalizeSet(mods)
		labels := make([]string, 0, len(mods))
		pending := []string{}
		for _, m := range mods {
			labels = append(labels, modality.Lookup(m).Label)
			if !routing.SupportedModality(m) {
				pending = append(pending, m)
			}
		}
		candidates = append(candidates, candidate{
			Alias: alias, Modalities: mods, ModalityLabels: labels,
			Multiplier: mult, Pending: pending, Ready: len(pending) == 0,
		})
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"enabled":               a.cfg.AutoRouteEnabled && !explicit,
		"configured":            a.cfg.AutoRouteEnabled,
		"alias":                 routing.AutoAliasName,
		"explicit_route_exists": explicit,
		"supported_modalities":  routing.SupportedModalities(),
		"modalities":            modality.All(),
		"candidates":            candidates,
	})
}
