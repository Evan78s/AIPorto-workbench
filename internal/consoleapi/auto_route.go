package consoleapi

import (
	"net/http"
	"time"

	"aiporto/internal/autostrategy"
	"aiporto/internal/modality"
	"aiporto/internal/routing"
)

// autoRouteStatusSQL 列出可用别名、各自支持的输入模态、点数倍率与拨测实测值，
// 供运营后台展示 auto 候选池。口径与 internal/routing.pickAutoCandidates 一致：
// 分开计费（v7）优先用 input_multiplier，NULL / 0 时回退旧 credit_multiplier，
// 两者都没配则用 $1 兜底倍率；拨测值按别名取「最好效果 / 最低延迟」，
// 与网关 AutoProbeScores 完全相同，再由 RankAutoPool 统一打分排序。
// 过滤条件沿用路由口径（enabled、厂商 active、有活跃密钥），这里看的是全局路由，
// 不含租户专属维度：后台展示的是「默认候选池」，租户专属路由可能让个别客户不同。
// 与网关一样不改 routesSQL 计费热路径，也不新增模型名 / 类型白名单。
const autoRouteStatusSQL = `
	WITH probe AS (
		SELECT rr.model_alias AS alias,
		       MAX(pr.quality_score)::float8 AS quality,
		       COALESCE(MIN(NULLIF(pr.avg_latency_ms, 0)), 0)::float8 AS latency,
		       MAX(pr.sample_count)::int AS samples,
		       MAX(pr.checked_at) AS checked_at
		FROM routing_rules rr
		JOIN route_probe_results pr ON pr.route_id = rr.id::text AND pr.sample_count > 0
		WHERE rr.enabled = true AND rr.capability = 'chat'
		GROUP BY rr.model_alias
	), eff AS (
		SELECT rr.model_alias AS alias,
		       COALESCE(rr.input_modalities, ARRAY['text']::text[]) AS modalities,
		       MIN(COALESCE(NULLIF(GREATEST(mp.input_multiplier::float8, 0), 0),
		                    NULLIF(GREATEST(mp.credit_multiplier::float8, 0), 0),
		                    $1::float8)) AS mult
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		LEFT JOIN model_pricing mp ON mp.model = rr.model
		WHERE rr.enabled = true
		  AND rr.capability = 'chat'
		  AND rr.model_alias <> 'auto'
		  AND EXISTS (SELECT 1 FROM upstream_keys k
		              WHERE k.provider_id = p.id AND k.status = 'active')
		GROUP BY rr.model_alias, COALESCE(rr.input_modalities, ARRAY['text']::text[])
	)
	SELECT eff.alias, eff.modalities, eff.mult,
	       COALESCE(probe.quality, 0)::float8, COALESCE(probe.latency, 0)::float8,
	       COALESCE(probe.samples, 0)::int, probe.checked_at
	FROM eff LEFT JOIN probe ON probe.alias = eff.alias
	ORDER BY eff.mult, eff.alias
`

// autoRouteStatus 是只读状态接口：运营在「模型路由」页能看到 auto 开关、
// 当前智能调度策略（A 效果+速度 / B 效果+费用）、拨测设置，以及按该策略
// 加权打分排好的候选池（每行带效果 / 速度 / 省钱 / 总分与拨测样本数）。
// 打分复用 routing.RankAutoPool，与网关 AutoAlias 真正会选的顺序完全一致。
//
// 后台新增模型后，这条 SQL 会自动多出一行，因此运营能立刻看到新模型
// 「已算入队列」，首轮拨测前拿中性分，不排最后也不抢第一。pending 列出
// 该模型能力里网关端点还没适配的模态：这些能力先入队，端点补齐后自动可用。
func (a *API) autoRouteStatus(w http.ResponseWriter, r *http.Request) {
	var explicit bool
	if err := a.pg.QueryRow(r.Context(),
		`SELECT EXISTS(SELECT 1 FROM routing_rules WHERE model_alias = $1 AND enabled = true)`,
		routing.AutoAliasName).Scan(&explicit); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	strategy, probeEnabled, interval := routing.LoadAutoConfig(r.Context(), a.pg)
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
		Quality        float64  `json:"quality"`
		Speed          float64  `json:"speed"`
		Thrift         float64  `json:"thrift"`
		Score          float64  `json:"score"`
		LatencyMS      float64  `json:"latency_ms"`
		Samples        int      `json:"samples"`
		CheckedAt      string   `json:"checked_at,omitempty"`
		Pending        []string `json:"pending"`
		Ready          bool     `json:"ready"`
		Usable         bool     `json:"usable"`
	}
	type probeMeta struct {
		labels    []string
		pending   []string
		checkedAt string
		latencyMS float64
	}
	inputs := []routing.PoolInput{}
	meta := map[string]probeMeta{}
	for rows.Next() {
		var alias string
		var mods []string
		var mult, quality, latency float64
		var samples int
		var checkedAt *time.Time
		if err := rows.Scan(&alias, &mods, &mult, &quality, &latency, &samples, &checkedAt); err != nil {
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
		at := ""
		if checkedAt != nil {
			at = checkedAt.UTC().Format(time.RFC3339)
		}
		meta[alias] = probeMeta{labels: labels, pending: pending, checkedAt: at, latencyMS: latency}
		inputs = append(inputs, routing.PoolInput{
			Alias: alias, Cost: mult, Capabilities: mods,
			Probe: routing.ProbeScore{Quality: quality, LatencyMS: latency, Samples: samples},
		})
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	candidates := []candidate{}
	for _, c := range routing.RankAutoPool(inputs, strategy) {
		m := meta[c.Alias]
		candidates = append(candidates, candidate{
			Alias: c.Alias, Modalities: c.Capabilities, ModalityLabels: m.labels,
			Multiplier: c.Cost, Quality: c.Quality, Speed: c.Speed, Thrift: c.Thrift,
			Score: c.Score, Samples: c.Samples, LatencyMS: m.latencyMS,
			CheckedAt: m.checkedAt, Pending: m.pending, Ready: len(m.pending) == 0, Usable: c.Usable,
		})
	}
	writeJSON(w, 200, map[string]any{
		"enabled":                a.cfg.AutoRouteEnabled && !explicit,
		"configured":             a.cfg.AutoRouteEnabled,
		"alias":                  routing.AutoAliasName,
		"explicit_route_exists":  explicit,
		"supported_modalities":   routing.SupportedModalities(),
		"modalities":             modality.All(),
		"strategy":               string(strategy),
		"strategies":             autostrategy.All(),
		"strategy_info":          autostrategy.Lookup(string(strategy)),
		"probe_enabled":          probeEnabled,
		"probe_interval_seconds": interval,
		"candidates":             candidates,
	})
}
