package userapi

import (
	"context"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// 价格快照优先：改价不会重算历史账单；只有升级前的旧记录（快照为 NULL）才回退到当前价格表。
const userUsageCostExpr = `(u.prompt_tokens::numeric / 1000000.0 * COALESCE(u.input_price_snapshot, mp.input_price_per_1m, 0)
	+ u.completion_tokens::numeric / 1000000.0 * COALESCE(u.output_price_snapshot, mp.output_price_per_1m, 0))`

// 点数快照：调用时已按模型倍率固化；旧记录回退为原始 token 数（升级前按 1 倍计）。
const userUsageCreditsExpr = `COALESCE(u.credits, (u.prompt_tokens + u.completion_tokens)::numeric)`

const userUsageOverviewSQL = `WITH costs AS (
	SELECT u.created_at,
	       (u.prompt_tokens + u.completion_tokens)::bigint AS tokens,
	       ` + userUsageCreditsExpr + ` AS credits,
	       ` + userUsageCostExpr + ` AS cost
	FROM usage_logs u
	LEFT JOIN model_pricing mp ON mp.model = u.model_resolved
	WHERE u.tenant_id = $1
), ledger AS (
	SELECT COALESCE(SUM(amount), 0)::float8 AS total
	FROM billing_ledger
	WHERE tenant_id = $1 AND entry_type IN ('recharge', 'refund', 'adjustment')
)
SELECT
	COALESCE((SELECT SUM(tokens) FROM costs WHERE created_at >= date_trunc('month', now())), 0)::bigint,
	COALESCE((SELECT SUM(cost) FROM costs WHERE created_at >= date_trunc('month', now())), 0)::float8,
	COALESCE((SELECT SUM(tokens) FROM costs WHERE created_at >= date_trunc('day', now())), 0)::bigint,
	(SELECT total FROM ledger) - COALESCE((SELECT SUM(cost) FROM costs), 0)::float8,
	COALESCE((SELECT SUM(credits) FROM costs WHERE created_at >= date_trunc('month', now())), 0)::float8`

const userUsageDailySQL = `SELECT to_char(u.created_at, 'YYYY-MM-DD') AS day,
	SUM(u.prompt_tokens + u.completion_tokens)::bigint AS tokens,
	SUM(` + userUsageCreditsExpr + `)::float8 AS credits,
	SUM(` + userUsageCostExpr + `)::float8 AS cost,
	COUNT(*)::bigint AS requests
	FROM usage_logs u
	LEFT JOIN model_pricing mp ON mp.model = u.model_resolved
	WHERE u.tenant_id = $1 AND u.created_at >= now() - ($2::int * interval '1 day')
	GROUP BY 1 ORDER BY 1`

const userUsageByModelSQL = `SELECT u.model_resolved AS model,
	SUM(u.prompt_tokens + u.completion_tokens)::bigint AS tokens,
	SUM(` + userUsageCreditsExpr + `)::float8 AS credits,
	SUM(` + userUsageCostExpr + `)::float8 AS cost,
	COUNT(*)::bigint AS requests
	FROM usage_logs u
	LEFT JOIN model_pricing mp ON mp.model = u.model_resolved
	WHERE u.tenant_id = $1 AND u.created_at >= now() - ($2::int * interval '1 day')
	GROUP BY 1 ORDER BY tokens DESC`

const userRechargesSQL = `SELECT reference_id, amount::float8, currency, description, created_at::text
	FROM billing_ledger
	WHERE tenant_id = $1 AND entry_type IN ('recharge', 'refund', 'adjustment')
	ORDER BY created_at DESC LIMIT 100`

type userUsagePoint struct {
	Label    string  `json:"label"`
	Tokens   int64   `json:"tokens"`
	Credits  float64 `json:"credits"`
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
}

type userRechargeRow struct {
	ReferenceID string  `json:"reference_id"`
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency"`
	Description string  `json:"description"`
	CreatedAt   string  `json:"created_at"`
}

func parseUsageDays(raw string) int {
	days, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || days < 1 {
		return 30
	}
	if days > 365 {
		return 365
	}
	return days
}

func (a *API) tenantIDForUser(ctx context.Context, userID string) string {
	var tenantID string
	err := a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1 LIMIT 1`, userID).Scan(&tenantID)
	if err != nil {
		return ""
	}
	return tenantID
}

// userUsage 是 www 用户中心的「用量与账单」数据源。
// 只依赖用户的登录会话推导租户，完全不需要 admin 域的 cw- 控制台令牌。
func (a *API) userUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	days := parseUsageDays(r.URL.Query().Get("days"))
	tenantID := a.tenantIDForUser(ctx, userIDFrom(r))
	if tenantID == "" {
		writeJSON(w, 200, map[string]any{
			"days": days, "has_tenant": false,
			"overview": map[string]any{
				"plan": "未购买", "month_tokens": 0, "today_tokens": 0,
				"month_cost": 0, "balance": 0, "monthly_token_limit": 0, "remaining_tokens": 0,
				"monthly_credit_limit": 0, "month_credits": 0, "remaining_credits": 0,
			},
			"daily": []userUsagePoint{}, "by_model": []userUsagePoint{}, "recharges": []userRechargeRow{},
			"note": "购买套餐并支付成功后即可查看用量与账单",
		})
		return
	}

	var monthTokens, todayTokens int64
	var monthCost, balance, monthCredits float64
	if err := a.pg.QueryRow(ctx, userUsageOverviewSQL, tenantID).Scan(
		&monthTokens, &monthCost, &todayTokens, &balance, &monthCredits,
	); err != nil && err != pgx.ErrNoRows {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	var planName string
	var monthlyLimit int64
	if err := a.pg.QueryRow(ctx, `
		SELECT COALESCE(p.name, '未设置'), COALESCE(p.monthly_token_limit, 0)::bigint
		FROM subscriptions s LEFT JOIN plans p ON p.id = s.plan_id
		WHERE s.tenant_id = $1`, tenantID).Scan(&planName, &monthlyLimit); err != nil {
		planName = "未设置"
		monthlyLimit = 0
	}
	remaining := monthlyLimit - monthTokens
	if remaining < 0 {
		remaining = 0
	}
	// 点数额度是网关真正会拦截的硬闸，按倍率折算后与 Redis 月度计数同口径。
	remainingCredits := float64(monthlyLimit) - monthCredits
	if remainingCredits < 0 {
		remainingCredits = 0
	}

	points, err := a.queryUserUsagePoints(ctx, userUsageDailySQL, tenantID, days)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	byModel, err := a.queryUserUsagePoints(ctx, userUsageByModelSQL, tenantID, days)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	recharges, err := a.queryUserRecharges(ctx, tenantID)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, 200, map[string]any{
		"days": days, "has_tenant": true,
		"overview": map[string]any{
			"plan": planName, "month_tokens": monthTokens, "today_tokens": todayTokens,
			"month_cost": monthCost, "balance": balance,
			"monthly_token_limit": monthlyLimit, "remaining_tokens": remaining,
			"monthly_credit_limit": monthlyLimit, "month_credits": monthCredits,
			"remaining_credits": remainingCredits,
		},
		"daily":     points,
		"by_model":  byModel,
		"recharges": recharges,
		"note":      "费用按调用时固化的价格快照计算，改价不影响历史账单；点数按模型倍率扣减，是套餐真正的调用上限。",
	})
}

func (a *API) queryUserUsagePoints(ctx context.Context, sql, tenantID string, days int) ([]userUsagePoint, error) {
	rows, err := a.pg.Query(ctx, sql, tenantID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []userUsagePoint{}
	for rows.Next() {
		var p userUsagePoint
		if err := rows.Scan(&p.Label, &p.Tokens, &p.Credits, &p.Cost, &p.Requests); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (a *API) queryUserRecharges(ctx context.Context, tenantID string) ([]userRechargeRow, error) {
	rows, err := a.pg.Query(ctx, userRechargesSQL, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []userRechargeRow{}
	for rows.Next() {
		var row userRechargeRow
		if err := rows.Scan(&row.ReferenceID, &row.Amount, &row.Currency,
			&row.Description, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// userUsageCSV 让用户直接在 www 用户中心导出近 30 天按天汇总，避免再访问 admin 域。
func (a *API) userUsageCSV(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	days := parseUsageDays(r.URL.Query().Get("days"))
	tenantID := a.tenantIDForUser(ctx, userIDFrom(r))
	points := []userUsagePoint{}
	if tenantID != "" {
		var err error
		points, err = a.queryUserUsagePoints(ctx, userUsageDailySQL, tenantID, days)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	buf := &strings.Builder{}
	cw := csv.NewWriter(buf)
	_ = cw.Write([]string{"day", "tokens", "credits", "cost", "requests"})
	for _, p := range points {
		_ = cw.Write([]string{
			p.Label, strconv.FormatInt(p.Tokens, 10),
			strconv.FormatFloat(p.Credits, 'f', 4, 64),
			strconv.FormatFloat(p.Cost, 'f', 8, 64), strconv.FormatInt(p.Requests, 10),
		})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=aiporto-usage.csv")
	w.WriteHeader(200)
	_, _ = w.Write([]byte("\ufeff" + buf.String()))
}
