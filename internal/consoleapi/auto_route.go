package consoleapi

import (
	"net/http"

	"aiporto/internal/modelkind"
	"aiporto/internal/routing"
)

// autoRouteStatusSQL 列出每个功能性质下的可用别名及「贵不贵」的排序键，供运营后台
// 展示 auto 智能路由此刻会切到哪些模型。口径与 internal/routing.pickAutoAliases 一致：
// 分开计费（v7）优先用 input_multiplier，NULL / 0 时回退旧 credit_multiplier，
// 两者都没配则用 $1 兜底倍率；按 (最小倍率, 别名) 升序取第一个作为首选。
// 过滤条件沿用路由口径（enabled、厂商 active、有活跃密钥），这里看的是全局路由，
// 不含租户专属维度：后台展示的是「默认会怎么选」，租户专属路由可能让个别客户不同。
// 与网关一样不改 routesSQL 计费热路径，也不新增表。
const autoRouteStatusSQL = `
	WITH eff AS (
		SELECT rr.model_alias AS alias,
		       COALESCE(rr.model_kind, 'text') AS kind,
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
		GROUP BY rr.model_alias, COALESCE(rr.model_kind, 'text')
	)
	SELECT kind, alias, mult FROM eff ORDER BY kind, mult, alias
`

// autoRouteStatus 是只读状态接口：运营在「模型路由」页能看到 auto 开关、已就绪的场景、
// 各场景首选别名与候选数量。不做任何写入，也不改变网关行为。
//
// 后台新增模型后，这条 SQL 会按 model_kind 自动多出一行（或并入已有场景的候选），
// 与网关 pickAutoAliases 同源，因此运营能立刻看到新模型「已算入队列」。
// ready 区分两种状态：已就绪 = 网关端点已能承接、auto 会真的选它；
// 待端点适配 = 模型已在候选队列里，但当前端点还调不通，显式指定会返回 400。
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

	type target struct {
		Kind       string  `json:"kind"`
		KindLabel  string  `json:"kind_label"`
		Alias      string  `json:"alias"`
		Multiplier float64 `json:"multiplier"`
		Candidates int     `json:"candidates"`
		Ready      bool    `json:"ready"`
	}
	seen := map[string]*target{}
	order := []string{}
	for rows.Next() {
		var kind, alias string
		var mult float64
		if err := rows.Scan(&kind, &alias, &mult); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		t, ok := seen[kind]
		if !ok {
			info := modelkind.Lookup(kind)
			t = &target{
				Kind: info.Code, KindLabel: info.Label,
				Ready: routing.SupportedAutoKind(info.Code),
			}
			seen[kind] = t
			order = append(order, kind)
		}
		t.Candidates++
		if t.Alias == "" {
			t.Alias, t.Multiplier = alias, mult
		}
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	targets := make([]target, 0, len(order))
	for _, k := range order {
		targets = append(targets, *seen[k])
	}
	writeJSON(w, 200, map[string]any{
		"enabled":               a.cfg.AutoRouteEnabled && !explicit,
		"configured":            a.cfg.AutoRouteEnabled,
		"alias":                 routing.AutoAliasName,
		"explicit_route_exists": explicit,
		"supported_kinds":       routing.SupportedAutoKinds(),
		"kinds":                 modelkind.All(),
		"targets":               targets,
	})
}
