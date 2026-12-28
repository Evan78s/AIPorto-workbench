package consoleapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"aiporto/internal/quota"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// 运营后台「重置当天用量」只放行日额度硬闸，不抹掉真实消费。
// 这三条口径必须同时成立，UI 与接口文案都从这里取，避免运营误以为账单被清空：
//  1. 只操作 quota.CreditDayKey 这一把 Redis key（日点数计数）；
//  2. 月/周期累计、RPM、并发、usage_logs、v_usage_cost、账本流水一律不动，已用总量不变；
//  3. 用户端 /quota 的「今日已用」与网关 429 日闸读同一把 key，因此会同步归零。
const dailyUsageNote = "仅清零当天日额度计数（放行当天可用限制 / 429 日闸）；月/周期累计、用量看板、账本流水不变，已用总量不变，不是删除消费记录，也不是白送月额度。"

type dailyUsageResponse struct {
	TenantID    string `json:"tenant_id"`
	TenantName  string `json:"tenant_name"`
	Date        string `json:"date"`
	Timezone    string `json:"timezone"`
	UsedCredits int64  `json:"used_credits"`
	AutoResetAt string `json:"auto_reset_at"`
	Note        string `json:"note"`
}

// tenantDailyUsageScope 校验租户存在并统一计算日期/时区口径。
// 日期分区按网关容器本地时区（生产 compose 为 UTC），与 quota.CreditDayKey 完全一致。
func (a *API) tenantDailyUsageScope(w http.ResponseWriter, r *http.Request) (dailyUsageResponse, time.Time, bool) {
	id := chi.URLParam(r, "id")
	out := dailyUsageResponse{TenantID: id, Note: dailyUsageNote}
	var name string
	err := a.pg.QueryRow(r.Context(), `SELECT name FROM tenants WHERE id=$1 AND status <> 'archived'`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "tenant not found"})
		return out, time.Time{}, false
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return out, time.Time{}, false
	}
	out.TenantName = name
	// 同一个 now 贯穿「展示 → 确认 → 重置」，避免跨午夜时日期分区错位。
	now := time.Now()
	zone, offset := now.Zone()
	out.Date = now.Format("2006-01-02")
	out.Timezone = fmt.Sprintf("%s (UTC%+d)", zone, offset/3600)
	out.AutoResetAt = quota.NextMidnight(now).Format(time.RFC3339)
	return out, now, true
}

// tenantDailyUsage 展示当前日点数计数，供重置前确认「要清掉多少」。
func (a *API) tenantDailyUsage(w http.ResponseWriter, r *http.Request) {
	out, now, ok := a.tenantDailyUsageScope(w, r)
	if !ok {
		return
	}
	if a.limiter == nil {
		writeJSON(w, 503, map[string]string{"error": "quota redis is not configured"})
		return
	}
	used, err := a.limiter.DayUsage(r.Context(), out.TenantID, now)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "读取当天用量失败：" + err.Error()})
		return
	}
	out.UsedCredits = used
	writeJSON(w, 200, out)
}

// resetTenantDailyUsage 清零当天日点数计数，返回重置前/后的点数。
// 审计：除了 auditWrite 的通用写留痕，另落一条业务审计记下清掉的点数，便于追溯滥用。
func (a *API) resetTenantDailyUsage(w http.ResponseWriter, r *http.Request) {
	out, now, ok := a.tenantDailyUsageScope(w, r)
	if !ok {
		return
	}
	if a.limiter == nil {
		writeJSON(w, 503, map[string]string{"error": "quota redis is not configured"})
		return
	}
	before, err := a.limiter.ResetDayUsage(r.Context(), out.TenantID, now)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "重置当天用量失败：" + err.Error()})
		return
	}
	a.writeResetAudit(r, out, before)
	writeJSON(w, 200, map[string]any{
		"tenant_id":     out.TenantID,
		"tenant_name":   out.TenantName,
		"date":          out.Date,
		"timezone":      out.Timezone,
		"before":        before,
		"after":         0,
		"auto_reset_at": out.AutoResetAt,
		"note":          out.Note,
		"status":        "reset",
	})
}

func (a *API) writeResetAudit(r *http.Request, out dailyUsageResponse, before int64) {
	actor, _ := a.auditActor(r)
	detail, _ := json.Marshal(map[string]any{
		"path":    r.URL.Path,
		"date":    out.Date,
		"before":  before,
		"after":   0,
		"note":    dailyUsageNote,
		"outcome": "success",
	})
	_, _ = a.pg.Exec(context.Background(), `
		INSERT INTO audit_logs(request_id, actor, actor_ip, user_agent, action,
		                      target_type, target_id, tenant_id, detail, status_code)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		r.Header.Get("X-Request-Id"), actor, clientIP(r), r.UserAgent(),
		"reset_daily_usage", "tenant", out.TenantID, nullable(out.TenantID), string(detail), http.StatusOK)
}
