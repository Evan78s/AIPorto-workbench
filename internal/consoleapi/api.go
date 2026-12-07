package consoleapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aiporto/internal/config"
	"aiporto/internal/util"
	"aiporto/internal/version"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 下面这些 SQL 是客户控制台访问数据的唯一入口。
// 每一条都必须带 tenant_id = $1，单元测试会逐条校验，防止漏加租户过滤。
const (
	consoleOverviewSQL = `SELECT
		COALESCE((SELECT SUM(prompt_tokens + completion_tokens) FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= date_trunc('month', now())), 0)::bigint,
		COALESCE((SELECT SUM(cost) FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= date_trunc('month', now())), 0)::float8,
		COALESCE((SELECT SUM(prompt_tokens + completion_tokens) FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= date_trunc('day', now())), 0)::bigint,
		COALESCE(b.balance, 0)::float8
		FROM v_tenant_balance b WHERE b.tenant_id = $1`

	consoleByModelSQL = `SELECT model_resolved AS label,
		SUM(prompt_tokens + completion_tokens)::bigint AS tokens,
		SUM(credits)::float8 AS credits,
		SUM(cost)::float8 AS cost, COUNT(*)::bigint AS requests
		FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= $2
		GROUP BY model_resolved ORDER BY tokens DESC`

	consoleDailySQL = `SELECT to_char(created_at, 'YYYY-MM-DD') AS label,
		SUM(prompt_tokens + completion_tokens)::bigint AS tokens,
		SUM(credits)::float8 AS credits,
		SUM(cost)::float8 AS cost, COUNT(*)::bigint AS requests
		FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= $2
		GROUP BY 1 ORDER BY 1`

	consoleMonthCreditsSQL = `SELECT COALESCE(SUM(credits), 0)::float8 FROM v_usage_cost
		WHERE tenant_id = $1 AND created_at >= date_trunc('month', now())`

	consoleKeysSQL = `SELECT id::text, name, key_prefix, status, rpm_limit, concurrency_limit,
		daily_token_limit, COALESCE(last_used_at::text, ''), created_at::text
		FROM api_keys WHERE tenant_id = $1 ORDER BY created_at DESC`

	consoleRechargesSQL = `SELECT reference_id, amount::float8, currency, description, created_at::text
		FROM billing_ledger WHERE tenant_id = $1 AND entry_type IN ('recharge','refund','adjustment')
		ORDER BY created_at DESC`

	consoleUsageExportSQL = `SELECT request_id::text, to_char(created_at, 'YYYY-MM-DD HH24:MI:SS'), model_resolved,
		endpoint, prompt_tokens, completion_tokens, status_code, latency_ms, ttft_ms, cost::float8
		FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= $2 AND created_at < $3
		ORDER BY created_at DESC`

	consoleBillExportSQL = `SELECT to_char(created_at, 'YYYY-MM-DD') AS day, model_resolved,
		SUM(prompt_tokens)::bigint, SUM(completion_tokens)::bigint, SUM(cost)::float8
		FROM v_usage_cost WHERE tenant_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY 1, 2 ORDER BY 1, 2`

	consoleSnippetModelsSQL = `SELECT rr.model_alias
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		WHERE rr.enabled = true
		  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
		  AND EXISTS (SELECT 1 FROM upstream_keys k
		              WHERE k.provider_id = p.id AND k.status = 'active')
		GROUP BY rr.model_alias
		ORDER BY MIN(rr.priority), rr.model_alias`
)

type ctxKey string

const tenantCtxKey ctxKey = "tenant_id"

type API struct {
	pg         *pgxpool.Pool
	pepper     []byte
	masterKey  []byte // 上游厂商 key 的 AES-GCM 主密钥，仅用于加密入库，绝不外泄
	adminUser  string
	adminPass  string
	totpSecret string
	lowBalance float64
	cfg        config.Config // 只读配置：支付状态接口需要，私钥字段绝不序列化输出
}

func New(pg *pgxpool.Pool, cfg config.Config) *API {
	return &API{
		pg:         pg,
		pepper:     cfg.KeyPepper,
		masterKey:  cfg.MasterKey,
		adminUser:  cfg.AdminUser,
		adminPass:  cfg.AdminPassword,
		totpSecret: cfg.AdminTOTPSecret,
		lowBalance: cfg.AlertLowBalance,
		cfg:        cfg,
	}
}

// Mount 挂载管理/控制台 API。extra 用于在管理员双因素鉴权组内追加路由（如用户端订单管理）。
func (a *API) Mount(r chi.Router, extra ...func(chi.Router)) {
	r.Route("/api/admin", func(r chi.Router) {
		// 审计在最外层：鉴权失败的写尝试同样留痕。
		r.Use(a.auditWrite)
		// 登录两步本身不需要会话，但会被审计。
		r.Post("/auth/login", a.adminLogin)
		r.Post("/auth/verify", a.adminVerify)
		r.Group(func(r chi.Router) {
			r.Use(a.adminAuth)
			r.Get("/tenants", a.listTenants)
			r.Post("/tenants", a.createTenant)
			r.Post("/tenants/{id}/keys", a.issueKey)
			r.Get("/tenants/{id}/keys", a.adminListKeys)
			r.Put("/tenants/{id}/quota", a.updateQuota)
			r.Get("/plans", a.listPlans)
			r.Post("/plans", a.createPlan)
			r.Put("/plans/{id}", a.updatePlan)
			r.Delete("/plans/{id}", a.deletePlan)
			r.Get("/pricing", a.listPricing)
			r.Get("/pricing/route-models", a.pricingRouteModels)
			r.Post("/pricing/bulk", a.bulkPricingFromCatalog)
			r.Get("/pricing-fallback", a.pricingFallback)
			r.Delete("/pricing/{id}", a.deletePricing)
			r.Get("/payment/status", a.paymentStatus)
			r.Get("/system/version", a.systemVersion)
			r.Get("/usage", a.adminUsage)
			r.Get("/ledger", a.adminLedger)
			r.Post("/recharge", a.recharge)
			r.Get("/alerts", a.alerts)
			r.Put("/pricing", a.upsertPricing)
			// 厂商与模型路由管理（网页配置厂商 key，替代 seed 命令）
			r.Get("/providers", a.listProviders)
			r.Post("/providers", a.createProvider)
			r.Put("/providers/{id}", a.updateProvider)
			r.Delete("/providers/{id}", a.deleteProvider)
			r.Get("/providers/{id}/keys", a.listProviderKeys)
			r.Get("/providers/{id}/models", a.fetchProviderModels)
			r.Post("/providers/{id}/keys", a.createProviderKey)
			r.Delete("/provider-keys/{id}", a.deleteProviderKey)
			r.Get("/routes", a.listRoutes)
			r.Post("/routes", a.createRoute)
			r.Put("/routes/{id}", a.updateRoute)
			r.Delete("/routes/{id}", a.deleteRoute)
			// CC Switch 风格的统一通道：新增简易设置页使用，旧三层接口与页面继续保留。
			r.Get("/channels", a.listChannels)
			r.Post("/channels", a.createChannel)
			r.Put("/channels/{id}", a.updateChannel)
			r.Post("/channels/{id}/activate", a.activateChannel)
			r.Post("/channels/{id}/models", a.channelModels)
			r.Post("/channels/{id}/test", a.testChannel)
			r.Delete("/channels/{id}", a.deleteChannel)
			for _, fn := range extra {
				if fn != nil {
					fn(r)
				}
			}
		})
	})
	r.Route("/api/console", func(r chi.Router) {
		r.Use(a.auditWrite)
		r.Use(a.consoleAuth)
		r.Get("/overview", a.consoleOverview)
		r.Get("/usage/by-model", a.consoleByModel)
		r.Get("/usage/daily", a.consoleDaily)
		r.Get("/keys", a.consoleKeys)
		r.Post("/keys/{id}/disable", a.consoleDisableKey)
		r.Post("/keys/rotate", a.consoleRotateKey)
		r.Get("/recharges", a.consoleRecharges)
		r.Get("/export/usage.csv", a.exportUsage)
		r.Get("/export/bill.csv", a.exportBill)
		r.Get("/snippets", a.snippets)
	})
}

func (a *API) consoleAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if !strings.HasPrefix(token, "cw-") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid console token"})
			return
		}
		hash := util.HashKey(a.pepper, "console:"+token)
		var tenantID string
		err := a.pg.QueryRow(r.Context(),
			`SELECT tenant_id::text FROM console_tokens WHERE token_hash = $1 AND status = 'active'`, hash).Scan(&tenantID)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid console token"})
			return
		}
		_, _ = a.pg.Exec(r.Context(), `UPDATE console_tokens SET last_used_at = now() WHERE token_hash = $1`, hash)
		ctx := context.WithValue(r.Context(), tenantCtxKey, tenantID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func tenantIDFrom(r *http.Request) string {
	v, _ := r.Context().Value(tenantCtxKey).(string)
	return v
}

type querier interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (a *API) insertAPIKey(ctx context.Context, q querier, tenantID string, rpm, conc int, daily int64) (string, error) {
	plain := "sk-wb-" + randomHex(16)
	_, err := q.Exec(ctx, `
		INSERT INTO api_keys(id, tenant_id, name, key_prefix, key_hash, rpm_limit, concurrency_limit, daily_token_limit)
		VALUES($1, $2, $3, $4, $5, $6, $7, $8)
	`, util.NewID(), tenantID, "issued-by-admin", plain[:12], util.HashKey(a.pepper, plain), rpm, conc, daily)
	return plain, err
}

func (a *API) insertConsoleToken(ctx context.Context, q querier, tenantID, name string) (string, error) {
	plain := "cw-" + randomHex(24)
	_, err := q.Exec(ctx, `
		INSERT INTO console_tokens(id, tenant_id, token_hash, name) VALUES($1, $2, $3, $4)
	`, util.NewID(), tenantID, util.HashKey(a.pepper, "console:"+plain), name)
	return plain, err
}

// ---------------- 运营后台 ----------------

type tenantRow struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Status      string  `json:"status"`
	Plan        string  `json:"plan"`
	Balance     float64 `json:"balance"`
	MonthTokens int64   `json:"month_tokens"`
	MonthCost   float64 `json:"month_cost"`
	ActiveKeys  int64   `json:"active_keys"`
}

func (a *API) listTenants(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT t.id::text, t.name, t.status, COALESCE(p.name, '未设置'),
		       COALESCE(b.balance,0)::float8, COALESCE(b.month_tokens,0)::bigint,
		       COALESCE(b.month_cost,0)::float8,
		       (SELECT COUNT(*)::bigint FROM api_keys k WHERE k.tenant_id=t.id AND k.status='active')
		FROM tenants t
		LEFT JOIN subscriptions s ON s.tenant_id=t.id
		LEFT JOIN plans p ON p.id=s.plan_id
		LEFT JOIN v_tenant_balance b ON b.tenant_id=t.id
		WHERE t.status <> 'archived' ORDER BY t.created_at DESC`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []tenantRow{}
	for rows.Next() {
		var t tenantRow
		if err := rows.Scan(&t.ID, &t.Name, &t.Status, &t.Plan, &t.Balance, &t.MonthTokens, &t.MonthCost, &t.ActiveKeys); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, t)
	}
	writeJSON(w, 200, out)
}

type createTenantReq struct {
	Name              string `json:"name"`
	PlanCode          string `json:"plan_code"`
	RpmLimit          int    `json:"rpm_limit"`
	ConcurrencyLimit  int    `json:"concurrency_limit"`
	DailyTokenLimit   int64  `json:"daily_token_limit"`
	MonthlyTokenLimit int64  `json:"monthly_token_limit"`
}

func (a *API) createTenant(w http.ResponseWriter, r *http.Request) {
	var req createTenantReq
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, 400, map[string]string{"error": "name is required"})
		return
	}
	if req.RpmLimit <= 0 || req.ConcurrencyLimit <= 0 || req.DailyTokenLimit <= 0 {
		writeJSON(w, 400, map[string]string{"error": "limits must be positive"})
		return
	}

	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	tenantID := util.NewID()
	if _, err := tx.Exec(ctx, `INSERT INTO tenants(id, name) VALUES($1,$2)`, tenantID, req.Name); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	planCode := strings.TrimSpace(req.PlanCode)
	if planCode == "" {
		planCode = "plan-" + randomHex(6)
		monthly := req.MonthlyTokenLimit
		if monthly <= 0 {
			monthly = 1000000
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO plans(id, code, name, monthly_token_limit, rpm_limit, concurrency_limit, daily_token_limit)
			VALUES($1,$2,$3,$4,$5,$6,$7)
		`, util.NewID(), planCode, req.Name+" 默认套餐", monthly, req.RpmLimit, req.ConcurrencyLimit, req.DailyTokenLimit); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	var planID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM plans WHERE code=$1`, planCode).Scan(&planID); err != nil {
		writeJSON(w, 400, map[string]string{"error": "plan code not found"})
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO subscriptions(id, tenant_id, plan_id) VALUES($1,$2,$3)`, util.NewID(), tenantID, planID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	apiKey, err := a.insertAPIKey(ctx, tx, tenantID, req.RpmLimit, req.ConcurrencyLimit, req.DailyTokenLimit)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	consoleToken, err := a.insertConsoleToken(ctx, tx, tenantID, "默认控制台令牌")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{
		"tenant_id":               tenantID,
		"api_key_plaintext":       apiKey,
		"console_token_plaintext": consoleToken,
		"note":                    "两项明文只返回这一次，请立即保存",
	})
}

func (a *API) issueKey(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "id")
	var req struct {
		RpmLimit         int   `json:"rpm_limit"`
		ConcurrencyLimit int   `json:"concurrency_limit"`
		DailyTokenLimit  int64 `json:"daily_token_limit"`
	}
	if err := decodeJSON(r, &req); err != nil || req.RpmLimit <= 0 || req.ConcurrencyLimit <= 0 || req.DailyTokenLimit <= 0 {
		writeJSON(w, 400, map[string]string{"error": "positive rpm_limit, concurrency_limit, daily_token_limit required"})
		return
	}
	plain, err := a.insertAPIKey(r.Context(), a.pg, tenantID, req.RpmLimit, req.ConcurrencyLimit, req.DailyTokenLimit)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{"api_key_plaintext": plain, "note": "只返回这一次"})
}

func (a *API) adminListKeys(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT id::text, name, key_prefix, status, rpm_limit, concurrency_limit,
		       daily_token_limit, COALESCE(last_used_at::text,''), created_at::text
		FROM api_keys WHERE tenant_id=$1 ORDER BY created_at DESC`, chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	writeJSON(w, 200, scanKeys(rows))
}

type quotaReq struct {
	PlanID            string `json:"plan_id"`
	MonthlyTokenLimit int64  `json:"monthly_token_limit"`
	RpmLimit          int    `json:"rpm_limit"`
	ConcurrencyLimit  int    `json:"concurrency_limit"`
	DailyTokenLimit   int64  `json:"daily_token_limit"`
}

func (a *API) updateQuota(w http.ResponseWriter, r *http.Request) {
	var req quotaReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	tenantID := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	override, _ := json.Marshal(map[string]any{
		"monthly_token_limit": req.MonthlyTokenLimit,
		"rpm_limit":           req.RpmLimit,
		"concurrency_limit":   req.ConcurrencyLimit,
		"daily_token_limit":   req.DailyTokenLimit,
	})
	_, err = tx.Exec(ctx, `
		UPDATE subscriptions SET plan_id = COALESCE(NULLIF($2,''), plan_id), quota_override=$3::jsonb, updated_at=now()
		WHERE tenant_id=$1`, tenantID, req.PlanID, string(override))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if req.RpmLimit > 0 && req.ConcurrencyLimit > 0 && req.DailyTokenLimit > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE api_keys SET rpm_limit=$2, concurrency_limit=$3, daily_token_limit=$4
			WHERE tenant_id=$1 AND status='active'`, tenantID, req.RpmLimit, req.ConcurrencyLimit, req.DailyTokenLimit); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "updated"})
}

func (a *API) listPlans(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT id::text, code, name, monthly_token_limit, rpm_limit, concurrency_limit,
		       daily_token_limit, price_per_month::float8, currency FROM plans ORDER BY created_at`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, code, name, currency string
		var monthly int64
		var rpm, conc int
		var daily int64
		var price float64
		if err := rows.Scan(&id, &code, &name, &monthly, &rpm, &conc, &daily, &price, &currency); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, map[string]any{"id": id, "code": code, "name": name,
			"monthly_token_limit": monthly, "monthly_credit_limit": monthly,
			"rpm_limit": rpm, "concurrency_limit": conc,
			"daily_token_limit": daily, "price_per_month": price, "currency": currency})
	}
	writeJSON(w, 200, out)
}

func (a *API) createPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code              string  `json:"code"`
		Name              string  `json:"name"`
		MonthlyTokenLimit int64   `json:"monthly_token_limit"`
		RpmLimit          int     `json:"rpm_limit"`
		ConcurrencyLimit  int     `json:"concurrency_limit"`
		DailyTokenLimit   int64   `json:"daily_token_limit"`
		PricePerMonth     float64 `json:"price_per_month"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Code == "" || req.Name == "" {
		writeJSON(w, 400, map[string]string{"error": "code and name required"})
		return
	}
	_, err := a.pg.Exec(r.Context(), `
		INSERT INTO plans(id, code, name, monthly_token_limit, rpm_limit, concurrency_limit, daily_token_limit, price_per_month)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (code) DO UPDATE SET name=EXCLUDED.name, monthly_token_limit=EXCLUDED.monthly_token_limit,
		rpm_limit=EXCLUDED.rpm_limit, concurrency_limit=EXCLUDED.concurrency_limit,
		daily_token_limit=EXCLUDED.daily_token_limit, price_per_month=EXCLUDED.price_per_month
	`, util.NewID(), req.Code, req.Name, req.MonthlyTokenLimit, req.RpmLimit, req.ConcurrencyLimit, req.DailyTokenLimit, req.PricePerMonth)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{"status": "saved"})
}

// updatePlan 修改套餐（列表里的「编辑」按钮）。不改 code：code 是套餐唯一标识，改了会让已订阅租户失配。
func (a *API) updatePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Name              string  `json:"name"`
		MonthlyTokenLimit int64   `json:"monthly_token_limit"`
		RpmLimit          int     `json:"rpm_limit"`
		ConcurrencyLimit  int     `json:"concurrency_limit"`
		DailyTokenLimit   int64   `json:"daily_token_limit"`
		PricePerMonth     float64 `json:"price_per_month"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Name == "" {
		writeJSON(w, 400, map[string]string{"error": "name required"})
		return
	}
	tag, err := a.pg.Exec(r.Context(), `
		UPDATE plans SET name=$1, monthly_token_limit=$2, rpm_limit=$3, concurrency_limit=$4,
		daily_token_limit=$5, price_per_month=$6 WHERE id=$7`,
		req.Name, req.MonthlyTokenLimit, req.RpmLimit, req.ConcurrencyLimit,
		req.DailyTokenLimit, req.PricePerMonth, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "plan not found"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "updated"})
}

// deletePlan 删除套餐。已被订阅或订单引用的套餐不允许删除，避免历史订单/账单断裂。
func (a *API) deletePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var subs, orders int
	if err := a.pg.QueryRow(r.Context(),
		`SELECT (SELECT count(*)::int FROM subscriptions WHERE plan_id=$1),
		        (SELECT count(*)::int FROM orders WHERE plan_id=$1)`, id).Scan(&subs, &orders); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if subs > 0 || orders > 0 {
		writeJSON(w, 409, map[string]string{"error": fmt.Sprintf("套餐已被 %d 个订阅、%d 个订单引用，不能删除；可把月费改为 0 让它从购买页下架", subs, orders)})
		return
	}
	tag, err := a.pg.Exec(r.Context(), `DELETE FROM plans WHERE id=$1`, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "plan not found"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "deleted"})
}

type aggRow struct {
	Label    string  `json:"label"`
	Tokens   int64   `json:"tokens"`
	Credits  float64 `json:"credits"`
	Cost     float64 `json:"cost"`
	Requests int64   `json:"requests"`
}

func (a *API) adminUsage(w http.ResponseWriter, r *http.Request) {
	from, to := rangeDates(r)
	group := r.URL.Query().Get("group")
	dimension := "to_char(created_at, 'YYYY-MM-DD')"
	switch group {
	case "tenant":
		dimension = "tenant_id"
	case "model":
		dimension = "model_resolved"
	}
	sql := fmt.Sprintf(`SELECT %s AS label, SUM(prompt_tokens+completion_tokens)::bigint,
		SUM(credits)::float8, SUM(cost)::float8, COUNT(*)::bigint FROM v_usage_cost
		WHERE created_at >= $1 AND created_at < $2`, dimension)
	args := []any{from, to}
	if tid := r.URL.Query().Get("tenant_id"); tid != "" {
		sql += " AND tenant_id = $3"
		args = append(args, tid)
	}
	sql += " GROUP BY label ORDER BY label"
	a.writeAgg(w, r, sql, args...)
}

func (a *API) adminLedger(w http.ResponseWriter, r *http.Request) {
	sql := `SELECT reference_id, amount::float8, currency, description, created_at::text
		FROM billing_ledger WHERE 1=1`
	args := []any{}
	if tid := r.URL.Query().Get("tenant_id"); tid != "" {
		sql += " AND tenant_id = $1"
		args = append(args, tid)
	}
	sql += " ORDER BY created_at DESC LIMIT 500"
	rows, err := a.pg.Query(r.Context(), sql, args...)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var ref, currency, desc, created string
		var amount float64
		if err := rows.Scan(&ref, &amount, &currency, &desc, &created); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, map[string]any{"reference_id": ref, "amount": amount, "currency": currency,
			"description": desc, "created_at": created})
	}
	writeJSON(w, 200, out)
}

func (a *API) recharge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID    string  `json:"tenant_id"`
		Amount      float64 `json:"amount"`
		Note        string  `json:"note"`
		ReferenceID string  `json:"reference_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.TenantID == "" || req.Amount <= 0 {
		writeJSON(w, 400, map[string]string{"error": "tenant_id and positive amount required"})
		return
	}
	ref := strings.TrimSpace(req.ReferenceID)
	if ref == "" {
		ref = "R-" + util.NewID()
	}
	_, err := a.pg.Exec(r.Context(), `
		INSERT INTO billing_ledger(tenant_id, entry_type, amount, reference_id, description)
		VALUES($1,'recharge',$2,$3,$4)
	`, req.TenantID, req.Amount, ref, req.Note)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			writeJSON(w, 409, map[string]string{"error": "reference_id already exists"})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{"reference_id": ref, "status": "recharged"})
}

type alert struct {
	Type       string  `json:"type"`
	TenantID   string  `json:"tenant_id"`
	Message    string  `json:"message"`
	Value      float64 `json:"value"`
	Threshold  float64 `json:"threshold"`
	DetectedAt string  `json:"detected_at"`
}

func (a *API) alerts(w http.ResponseWriter, r *http.Request) {
	out := []alert{}
	now := time.Now().Format(time.RFC3339)

	rows, err := a.pg.Query(r.Context(), `SELECT tenant_id::text, balance::float8 FROM v_tenant_balance WHERE balance < $1`, a.lowBalance)
	if err == nil {
		for rows.Next() {
			var tid string
			var bal float64
			if rows.Scan(&tid, &bal) == nil {
				out = append(out, alert{"low_balance", tid,
					fmt.Sprintf("余额 %.2f 低于阈值 %.2f", bal, a.lowBalance), bal, a.lowBalance, now})
			}
		}
		rows.Close()
	}

	rows, err = a.pg.Query(r.Context(), `
		SELECT tenant_id::text, today::float8, avg7::float8 FROM (
			SELECT c.tenant_id,
			       SUM(c.prompt_tokens+c.completion_tokens)::float8 AS today,
			       COALESCE((SELECT AVG(d.tokens) FROM (
			           SELECT SUM(u.prompt_tokens+u.completion_tokens) AS tokens
			           FROM v_usage_cost u
			           WHERE u.created_at >= now() - interval '7 days' AND u.created_at < date_trunc('day', now())
			           GROUP BY date_trunc('day', u.created_at)
			       ) d), 0) AS avg7
			FROM v_usage_cost c WHERE c.created_at >= date_trunc('day', now())
			GROUP BY c.tenant_id
		) s WHERE avg7 > 1000 AND today > 3 * avg7`)
	if err == nil {
		for rows.Next() {
			var tid string
			var today, avg float64
			if rows.Scan(&tid, &today, &avg) == nil {
				out = append(out, alert{"usage_spike", tid,
					fmt.Sprintf("今日 token %.0f，超过近 7 日均值 %.0f 的 3 倍", today, avg), today, avg * 3, now})
			}
		}
		rows.Close()
	}

	rows, err = a.pg.Query(r.Context(), `
		SELECT tenant_id::text,
		       COUNT(*) FILTER (WHERE created_at >= date_trunc('day', now()))::float8 AS today,
		       COUNT(*) FILTER (WHERE created_at >= date_trunc('day', now()) - interval '1 day'
		                          AND created_at < date_trunc('day', now()))::float8 AS yesterday
		FROM usage_logs WHERE created_at >= date_trunc('day', now()) - interval '1 day'
		GROUP BY tenant_id
		HAVING COUNT(*) FILTER (WHERE created_at >= date_trunc('day', now())) > 10
		   AND COUNT(*) FILTER (WHERE created_at >= date_trunc('day', now())) >
		       3 * COUNT(*) FILTER (WHERE created_at >= date_trunc('day', now()) - interval '1 day'
		                              AND created_at < date_trunc('day', now()))`)
	if err == nil {
		for rows.Next() {
			var tid string
			var today, yesterday float64
			if rows.Scan(&tid, &today, &yesterday) == nil {
				out = append(out, alert{"upstream_429_surge", tid,
					fmt.Sprintf("今日 429 次数 %.0f，昨日同期 %.0f", today, yesterday), today, yesterday * 3, now})
			}
		}
		rows.Close()
	}
	writeJSON(w, 200, out)
}

func (a *API) upsertPricing(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model            string   `json:"model"`
		Input1M          float64  `json:"input_price_per_1m"`
		Output1M         float64  `json:"output_price_per_1m"`
		CreditMultiplier float64  `json:"credit_multiplier"`
		Currency         string   `json:"currency"`
		InputMultiplier  *float64 `json:"input_multiplier"`
		OutputMultiplier *float64 `json:"output_multiplier"`
		ClearSplit       bool     `json:"clear_split"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Model == "" {
		writeJSON(w, 400, map[string]string{"error": "model required"})
		return
	}
	if req.Input1M < 0 || req.Output1M < 0 || math.IsNaN(req.Input1M) || math.IsNaN(req.Output1M) ||
		math.IsInf(req.Input1M, 0) || math.IsInf(req.Output1M, 0) {
		writeJSON(w, 400, map[string]string{"error": "prices must be finite non-negative numbers"})
		return
	}
	// 分开计费的两个倍率必须成对：只填一个会让路由落回旧口径，页面与网关不一致。
	if !req.ClearSplit && (req.InputMultiplier == nil) != (req.OutputMultiplier == nil) {
		writeJSON(w, 400, map[string]string{"error": "input_multiplier and output_multiplier must be provided together"})
		return
	}
	var mIn, mOut any
	if !req.ClearSplit && req.InputMultiplier != nil {
		mi, mo := *req.InputMultiplier, *req.OutputMultiplier
		if mi <= 0 || mo <= 0 || math.IsNaN(mi) || math.IsNaN(mo) ||
			math.IsInf(mi, 0) || math.IsInf(mo, 0) {
			writeJSON(w, 400, map[string]string{"error": "split multipliers must be finite positive numbers"})
			return
		}
		mIn, mOut = mi, mo
	}
	currency := req.Currency
	if currency == "" {
		currency = "CNY"
	}
	// 倍率必须为有限正数。留空 / 0 / 负数一律收敛到「兜底倍率」而不是基准 1：
	// 按 1 倍保存会让该模型以最低价扣点，在真实成本未知的情况下最容易亏。
	mult := normalizeRequestedMultiplier(req.CreditMultiplier, a.cfg.PricingFallbackMultiplier)
	_, err := a.pg.Exec(r.Context(), pricingUpsertSQL, util.NewID(), req.Model, req.Input1M, req.Output1M,
		mult, mIn, mOut, currency, req.ClearSplit)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "saved"})
}

// pricingFallbackMaxSQL 供后台展示生效兜底倍率；COALESCE 保证空价格表时返回 0。
// 生效兜底 = 三类倍率（旧单倍率 + 新输入/输出倍率）中的最大值，
// 保证新客户价普遍低于旧口径时，漏配价格的模型仍按最贵口径扣点。
const pricingFallbackMaxSQL = `SELECT COALESCE(GREATEST(MAX(credit_multiplier)::float8,
       MAX(input_multiplier)::float8, MAX(output_multiplier)::float8), 0) FROM model_pricing`

// effectiveFallbackMultiplier 与 routing.routesSQL 里的 GREATEST 口径一致：
// 生效兜底 = max(配置下限, 价格表当前最大倍率)，上架更贵模型时自动抬升。
func effectiveFallbackMultiplier(configured, maxConfigured float64) float64 {
	if configured <= 0 || math.IsNaN(configured) || math.IsInf(configured, 0) {
		configured = config.DefaultPricingFallbackMultiplier // config.Load 已校验；此处防御零值 Config
	}
	if maxConfigured < 0 || math.IsNaN(maxConfigured) || math.IsInf(maxConfigured, 0) {
		maxConfigured = 0
	}
	return math.Max(configured, maxConfigured)
}

// normalizeRequestedMultiplier 把后台提交的非法倍率收敛到兜底倍率。
// 抽成纯函数便于单测：绝不返回 1 或 0，那等于给该模型开低价白名单。
func normalizeRequestedMultiplier(m, configured float64) float64 {
	if m <= 0 || math.IsNaN(m) || math.IsInf(m, 0) {
		return effectiveFallbackMultiplier(configured, 0)
	}
	return m
}

// suggestedMultiplier 按定价方案的「最坏单 token 成本」口径折算建议倍率：
//
//	W = max(1.25 × 输入价, 输出价)   // 1.25 覆盖显式缓存创建按输入价 125% 计费
//	m = W ÷ baseCost                 // baseCost 固定为每点成本上界（默认 0.8 元/百万点）
//
// 旧的「3:1 混合价 ÷ 全表最便宜混合价」在高输出占比的 Agent 请求下会亏本，
// 且基准随价格表浮动，加入低价模型后会把全表倍率整体重算。此处改为固定基准，
// 与 PRICING-CONFIG.csv 的 m_B 列完全一致，可安全用于「一键采用」。
// 精度必须与 model_pricing.credit_multiplier 的 NUMERIC(12,6) 及 CSV 的 6 位小数一致：
// 旧实现只保留 4 位，会把 qwen-mt-flash 的 0.243750 写成 0.2438，
// 导致「一键采用」后与 CSV 对不上、后台显示的倍率与导入值不同。
// 价格为空 / 非正 / 非有限时返回兜底倍率，绝不给出偏低的倍率。
func suggestedMultiplier(in, out, baseCost, fallback float64) float64 {
	if fallback <= 0 || math.IsNaN(fallback) || math.IsInf(fallback, 0) {
		fallback = config.DefaultPricingFallbackMultiplier
	}
	if in < 0 || out < 0 || baseCost <= 0 ||
		math.IsNaN(in) || math.IsNaN(out) || math.IsNaN(baseCost) ||
		math.IsInf(in, 0) || math.IsInf(out, 0) || math.IsInf(baseCost, 0) {
		return fallback
	}
	w := math.Max(1.25*in, out)
	if w <= 0 || math.IsInf(w, 0) {
		return fallback
	}
	return math.Round(w/baseCost*1e6) / 1e6
}

// pricingFallback 让后台直接看到当前生效的兜底倍率与记账成本，
// 避免「以为配了价格、其实漏配」而不自知。
func (a *API) pricingFallback(w http.ResponseWriter, r *http.Request) {
	var maxMult float64
	if err := a.pg.QueryRow(r.Context(), pricingFallbackMaxSQL).Scan(&maxMult); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	effective := effectiveFallbackMultiplier(a.cfg.PricingFallbackMultiplier, maxMult)
	base := pricingBaseCost(a.cfg)
	writeJSON(w, 200, map[string]any{
		"effective_multiplier":      effective,
		"configured_minimum":        a.cfg.PricingFallbackMultiplier,
		"max_configured_multiplier": maxMult,
		"base_cost_per_1m":          base,
		"fallback_price_per_1m":     effective * base,
		"customer_coefficient":      pricingCustomerCoefficient(a.cfg),
	})
}

// listPricing 列出已配置的模型价格与点数倍率，并按固定基准给出「建议倍率」。
func (a *API) listPricing(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT id::text, model, input_price_per_1m::float8, output_price_per_1m::float8,
		       credit_multiplier::float8,
		       COALESCE(input_multiplier::float8, 0), COALESCE(output_multiplier::float8, 0), currency
		FROM model_pricing ORDER BY model`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	type pricingRow struct {
		id, model, currency string
		in, out, mult       float64
		mIn, mOut           float64
	}
	list := []pricingRow{}
	for rows.Next() {
		var p pricingRow
		if err := rows.Scan(&p.id, &p.model, &p.in, &p.out, &p.mult, &p.mIn, &p.mOut, &p.currency); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		list = append(list, p)
	}
	maxMult := 0.0
	for _, p := range list {
		if m := maxPricingMultiplier(p.mult, p.mIn, p.mOut); m > maxMult {
			maxMult = m
		}
	}
	baseCost := pricingBaseCost(a.cfg)
	fallback := effectiveFallbackMultiplier(a.cfg.PricingFallbackMultiplier, maxMult)
	k := pricingCustomerCoefficient(a.cfg)
	out := []map[string]any{}
	for _, p := range list {
		suggested := suggestedMultiplier(p.in, p.out, baseCost, fallback)
		sIn, sOut := suggestedSplitMultipliers(p.in, p.out, k)
		out = append(out, map[string]any{"id": p.id, "model": p.model,
			"input_price_per_1m": p.in, "output_price_per_1m": p.out,
			"credit_multiplier": p.mult, "suggested_multiplier": suggested, "currency": p.currency,
			"input_multiplier": p.mIn, "output_multiplier": p.mOut,
			"suggested_input_multiplier": sIn, "suggested_output_multiplier": sOut,
			"split_configured": p.mIn > 0 && p.mOut > 0, "customer_coefficient": k})
	}
	writeJSON(w, 200, out)
}

func (a *API) deletePricing(w http.ResponseWriter, r *http.Request) {
	tag, err := a.pg.Exec(r.Context(), `DELETE FROM model_pricing WHERE id=$1`, chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "pricing not found"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "deleted"})
}

// paymentStatus 只暴露渠道开关状态与回调地址，绝不返回任何私钥。
func (a *API) paymentStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"alipay_enabled":  a.cfg.AlipayEnabled,
		"alipay_app_id":   a.cfg.AlipayAppID,
		"alipay_notify":   a.alipayNotifyURL(),
		"wechat_enabled":  a.cfg.WechatEnabled,
		"wechat_mch_id":   a.cfg.WechatMchID,
		"wechat_notify":   a.wechatNotifyURL(),
		"manual_enabled":  true,
		"public_base_url": a.cfg.PublicBaseURL,
		"user_portal_url": a.cfg.UserPortalURL,
	})
}

func (a *API) alipayNotifyURL() string {
	if a.cfg.AlipayNotifyURL != "" {
		return a.cfg.AlipayNotifyURL
	}
	return strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/api/user/pay/alipay/notify"
}

func (a *API) wechatNotifyURL() string {
	if a.cfg.WechatNotifyURL != "" {
		return a.cfg.WechatNotifyURL
	}
	return strings.TrimRight(a.cfg.PublicBaseURL, "/") + "/api/user/pay/wechat/notify"
}

// ---------------- 客户控制台 ----------------

type keyRow struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	KeyPrefix        string `json:"key_prefix"`
	Status           string `json:"status"`
	RpmLimit         int    `json:"rpm_limit"`
	ConcurrencyLimit int    `json:"concurrency_limit"`
	DailyTokenLimit  int64  `json:"daily_token_limit"`
	LastUsedAt       string `json:"last_used_at"`
	CreatedAt        string `json:"created_at"`
}

func scanKeys(rows pgx.Rows) []keyRow {
	out := []keyRow{}
	for rows.Next() {
		var k keyRow
		if err := rows.Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.Status, &k.RpmLimit,
			&k.ConcurrencyLimit, &k.DailyTokenLimit, &k.LastUsedAt, &k.CreatedAt); err != nil {
			return out
		}
		out = append(out, k)
	}
	return out
}

func (a *API) consoleOverview(w http.ResponseWriter, r *http.Request) {
	tid := tenantIDFrom(r)
	var monthTokens, todayTokens int64
	var monthCost, balance float64
	err := a.pg.QueryRow(r.Context(), consoleOverviewSQL, tid).Scan(&monthTokens, &monthCost, &todayTokens, &balance)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	var planName string
	var monthlyLimit int64
	_ = a.pg.QueryRow(r.Context(), `
		SELECT COALESCE(p.name,'未设置'), COALESCE(p.monthly_token_limit,0)::bigint
		FROM subscriptions s LEFT JOIN plans p ON p.id=s.plan_id WHERE s.tenant_id=$1`, tid).Scan(&planName, &monthlyLimit)
	remaining := monthlyLimit - monthTokens
	if remaining < 0 {
		remaining = 0
	}
	// 月度点数直接聚合 v_usage_cost.credits（视图列数与 002 保持一致，不新增视图列）。
	var monthCredits float64
	if err := a.pg.QueryRow(r.Context(), consoleMonthCreditsSQL, tid).Scan(&monthCredits); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	remainingCredits := float64(monthlyLimit) - monthCredits
	if remainingCredits < 0 {
		remainingCredits = 0
	}
	writeJSON(w, 200, map[string]any{
		"tenant_id": tid, "plan": planName, "month_tokens": monthTokens,
		"month_cost": monthCost, "today_tokens": todayTokens, "balance": balance,
		"monthly_token_limit": monthlyLimit, "remaining_tokens": remaining,
		"monthly_credit_limit": monthlyLimit, "month_credits": monthCredits,
		"remaining_credits": remainingCredits,
	})
}

func (a *API) consoleByModel(w http.ResponseWriter, r *http.Request) {
	from, _ := rangeDates(r)
	a.writeAgg(w, r, consoleByModelSQL, tenantIDFrom(r), from)
}

func (a *API) consoleDaily(w http.ResponseWriter, r *http.Request) {
	from, _ := rangeDates(r)
	a.writeAgg(w, r, consoleDailySQL, tenantIDFrom(r), from)
}

func (a *API) consoleKeys(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), consoleKeysSQL, tenantIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	writeJSON(w, 200, scanKeys(rows))
}

func (a *API) consoleDisableKey(w http.ResponseWriter, r *http.Request) {
	tag, err := a.pg.Exec(r.Context(), `
		UPDATE api_keys SET status='revoked', revoked_at=now()
		WHERE id=$1 AND tenant_id=$2 AND status='active'`, chi.URLParam(r, "id"), tenantIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "key not found or already disabled"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "disabled"})
}

func (a *API) consoleRotateKey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tid := tenantIDFrom(r)
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var rpm, conc int
	var daily int64
	if err := tx.QueryRow(ctx, `
		SELECT rpm_limit, concurrency_limit, daily_token_limit FROM api_keys
		WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT 1`, tid).Scan(&rpm, &conc, &daily); err != nil {
		writeJSON(w, 400, map[string]string{"error": "no existing key to rotate"})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE api_keys SET status='revoked', revoked_at=now()
		WHERE tenant_id=$1 AND status='active'`, tid); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	plain, err := a.insertAPIKey(ctx, tx, tid, rpm, conc, daily)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{"api_key_plaintext": plain, "note": "旧 key 已停用，新明文只显示这一次"})
}

func (a *API) consoleRecharges(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), consoleRechargesSQL, tenantIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var ref, currency, desc, created string
		var amount float64
		if err := rows.Scan(&ref, &amount, &currency, &desc, &created); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, map[string]any{"reference_id": ref, "amount": amount, "currency": currency,
			"description": desc, "created_at": created})
	}
	writeJSON(w, 200, out)
}

// UsageExportRow 是导出的白名单字段：没有 prompt、没有 key、没有租户信息。
type UsageExportRow struct {
	RequestID        string
	CreatedAt        string
	Model            string
	Endpoint         string
	PromptTokens     int
	CompletionTokens int
	StatusCode       int
	LatencyMS        int
	TTFTMS           int
	Cost             float64
}

func RenderUsageCSV(rows []UsageExportRow) []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"request_id", "created_at", "model", "endpoint",
		"prompt_tokens", "completion_tokens", "status_code", "latency_ms", "ttft_ms", "cost"})
	for _, r := range rows {
		_ = w.Write([]string{
			r.RequestID, r.CreatedAt, r.Model, r.Endpoint,
			strconv.Itoa(r.PromptTokens), strconv.Itoa(r.CompletionTokens),
			strconv.Itoa(r.StatusCode), strconv.Itoa(r.LatencyMS),
			strconv.Itoa(r.TTFTMS), strconv.FormatFloat(r.Cost, 'f', 8, 64),
		})
	}
	w.Flush()
	return b.Bytes()
}

func (a *API) exportUsage(w http.ResponseWriter, r *http.Request) {
	from, to := rangeDates(r)
	rows, err := a.pg.Query(r.Context(), consoleUsageExportSQL, tenantIDFrom(r), from, to)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []UsageExportRow{}
	for rows.Next() {
		var x UsageExportRow
		if err := rows.Scan(&x.RequestID, &x.CreatedAt, &x.Model, &x.Endpoint,
			&x.PromptTokens, &x.CompletionTokens, &x.StatusCode, &x.LatencyMS, &x.TTFTMS, &x.Cost); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, x)
	}
	writeCSV(w, "usage.csv", RenderUsageCSV(out))
}

func (a *API) exportBill(w http.ResponseWriter, r *http.Request) {
	from, to := rangeDates(r)
	rows, err := a.pg.Query(r.Context(), consoleBillExportSQL, tenantIDFrom(r), from, to)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	var b bytes.Buffer
	cw := csv.NewWriter(&b)
	_ = cw.Write([]string{"day", "model", "prompt_tokens", "completion_tokens", "cost"})
	for rows.Next() {
		var day, model string
		var p, c int64
		var cost float64
		if err := rows.Scan(&day, &model, &p, &c, &cost); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		_ = cw.Write([]string{day, model, strconv.FormatInt(p, 10), strconv.FormatInt(c, 10),
			strconv.FormatFloat(cost, 'f', 8, 64)})
	}
	cw.Flush()
	writeCSV(w, "bill.csv", b.Bytes())
}

func snippetAPIBase(publicBaseURL string, r *http.Request) string {
	base := strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if base == "" {
		scheme := "https"
		if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "http"
		}
		base = scheme + "://" + r.Host
	}
	if !util.HasVersionedBaseURL(base) {
		base += "/v1"
	}
	return base
}

func (a *API) snippets(w http.ResponseWriter, r *http.Request) {
	apiBase := snippetAPIBase(a.cfg.PublicBaseURL, r)
	chatURL := apiBase + "/chat/completions"

	models := []string{}
	rows, err := a.pg.Query(r.Context(), consoleSnippetModelsSQL, tenantIDFrom(r))
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var alias string
			if rows.Scan(&alias) == nil && strings.TrimSpace(alias) != "" {
				models = append(models, alias)
			}
		}
	}
	model := "<模型名>"
	if len(models) > 0 {
		model = models[0]
	}

	payload, _ := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": "你好"}},
	})
	curl := fmt.Sprintf("curl -X POST %q \\\n"+
		"  -H %q \\\n"+
		"  -H %q \\\n"+
		"  -d %q",
		chatURL,
		"Authorization: Bearer <YOUR_API_KEY>",
		"Content-Type: application/json",
		string(payload))
	python := fmt.Sprintf("import os, requests\n\n"+
		"r = requests.post(\n"+
		"    %q,\n"+
		"    headers={\"Authorization\": \"Bearer \" + os.environ[\"WB_API_KEY\"]},\n"+
		"    json=%s,\n"+
		"    timeout=180,\n"+
		")\n"+
		"r.raise_for_status()\n"+
		"print(r.json()[\"choices\"][0][\"message\"][\"content\"])",
		chatURL, string(payload))

	note := "三项配置：API Base URL 填 " + apiBase + "，API Key 填 sk-wb- 开头的客户 Key，Model 填下方可用模型名。" +
		"cw- 令牌只用于登录本控制台，不要填给 Agent。模型名可在用户端「可用模型」页复制；网关会自动处理流式桥接，示例无需写 stream:true。"
	writeJSON(w, 200, map[string]any{
		"api_base_url": apiBase,
		"model":        model,
		"models":       models,
		"curl":         curl,
		"python":       python,
		"note":         note,
	})
}

// ---------------- 公共工具 ----------------

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeCSV(w http.ResponseWriter, filename string, data []byte) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+filename)
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func (a *API) writeAgg(w http.ResponseWriter, r *http.Request, sql string, args ...any) {
	rows, err := a.pg.Query(r.Context(), sql, args...)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []aggRow{}
	for rows.Next() {
		var x aggRow
		if err := rows.Scan(&x.Label, &x.Tokens, &x.Credits, &x.Cost, &x.Requests); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, x)
	}
	writeJSON(w, 200, out)
}

// systemVersion 返回当前构建版本与升级命令。只做只读展示，不执行任何系统操作。
func (a *API) systemVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{
		"version":        version.Get(),
		"update_command": "cd /www/docker/aiporto && bash scripts/update.sh",
		"install_dir":    "/www/docker/aiporto",
	})
}

func rangeDates(r *http.Request) (time.Time, time.Time) {
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 365 {
			days = n
		}
	}
	layout := "2006-01-02"
	if from := r.URL.Query().Get("from"); from != "" {
		if t, err := time.ParseInLocation(layout, from, time.Local); err == nil {
			return t, time.Now()
		}
	}
	return time.Now().AddDate(0, 0, -days), time.Now()
}
