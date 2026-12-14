package consoleapi

import (
	"net/http"
	"strings"

	"aiporto/internal/autostrategy"
	"aiporto/internal/routing"
)

// autoRouteConfigUpsertSQL 只写单行配置表，不碰路由、价格、额度、订单与用量。
// 默认值行由 013 迁移插入，这里用 upsert 兼容「迁移尚未跑到但后台已提交」的情况。
const autoRouteConfigUpsertSQL = `
	INSERT INTO auto_route_config(id, strategy, probe_enabled, probe_interval_seconds)
	VALUES(TRUE, $1, $2, $3)
	ON CONFLICT (id) DO UPDATE SET
	    strategy = EXCLUDED.strategy,
	    probe_enabled = EXCLUDED.probe_enabled,
	    probe_interval_seconds = EXCLUDED.probe_interval_seconds,
	    updated_at = now()`

// updateAutoRouteConfig 是后台「模型路由 / auto 智能路由」卡片的写入接口：
// 选择 A（效果+速度）或 B（效果+费用），并可开关 / 调整路由定时拨测间隔。
// 策略与间隔都做白名单 / 区间校验，非法值直接 400，绝不写脏配置。
// 保存后随路由缓存（ROUTE_CACHE_TTL，默认 5s）生效，无需重启网关。
func (a *API) updateAutoRouteConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Strategy             string `json:"strategy"`
		ProbeEnabled         *bool  `json:"probe_enabled"`
		ProbeIntervalSeconds *int   `json:"probe_interval_seconds"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	cur, curEnabled, curInterval := routing.LoadAutoConfig(r.Context(), a.pg)
	strategy := cur
	if s := strings.TrimSpace(req.Strategy); s != "" {
		if !autostrategy.IsValid(s) {
			writeJSON(w, 400, map[string]string{"error": "invalid auto route strategy: " + s})
			return
		}
		strategy = autostrategy.Normalize(s)
	}
	enabled := curEnabled
	if req.ProbeEnabled != nil {
		enabled = *req.ProbeEnabled
	}
	interval := curInterval
	if req.ProbeIntervalSeconds != nil {
		interval = routing.NormalizeProbeInterval(*req.ProbeIntervalSeconds)
	}
	if _, err := a.pg.Exec(r.Context(), autoRouteConfigUpsertSQL,
		string(strategy), enabled, interval); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"status":                 "updated",
		"strategy":               string(strategy),
		"strategies":             autostrategy.All(),
		"strategy_info":          autostrategy.Lookup(string(strategy)),
		"probe_enabled":          enabled,
		"probe_interval_seconds": interval,
	})
}
