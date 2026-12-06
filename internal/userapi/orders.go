package userapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"aiporto/internal/payment"
	"aiporto/internal/quota"
	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
)

func (a *API) listPlans(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT id::text, code, name, monthly_token_limit, rpm_limit, concurrency_limit,
		       daily_token_limit, price_per_month::float8, currency
		FROM plans WHERE price_per_month > 0 ORDER BY price_per_month ASC`)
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
		out = append(out, map[string]any{
			"id": id, "code": code, "name": name,
			"monthly_token_limit": monthly, "monthly_credit_limit": monthly, "rpm_limit": rpm,
			"concurrency_limit": conc, "daily_token_limit": daily,
			"price_per_month": price, "currency": currency,
		})
	}
	writeJSON(w, 200, out)
}

func (a *API) listChannels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"channels": payment.AvailableChannels(a.providers)})
}

// createOrder 下单：金额一律由服务端按「首次购买全额 / 升级补差价 / 降级 0 元」算，
// 不接受前端传入，防止 1 分钱买高配套餐。升级单把计价快照固化进
// orders.upgrade_meta；降级单不收钱、不走支付渠道，落单即开通。
func (a *API) createOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlanID  string          `json:"plan_id"`
		Channel payment.Channel `json:"channel"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	ctx := r.Context()

	// 目标套餐必须可售（与 /user/plans 同口径）。
	to, err := a.loadPlanQuote(ctx, req.PlanID)
	if err != nil || to.Price <= 0 {
		writeJSON(w, 404, map[string]string{"error": "plan not found"})
		return
	}

	// 并发单限制：已有待支付订单不允许再下第二单。
	pending, err := a.pendingOrderExists(ctx, userIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if pending {
		writeJSON(w, 409, map[string]string{"error": "已有待支付订单，请先完成支付或取消后再下单"})
		return
	}

	res, err := a.resolveOrder(ctx, userIDFrom(r), to, time.Now())
	if err != nil {
		code, msg := orderResolutionError(err)
		writeJSON(w, code, map[string]string{"error": msg})
		return
	}

	no := newOrderNo()

	// 降级：不收钱、不创建支付渠道订单，直接落 paid 并预约下周期生效。
	if res.Kind == orderKindDowngrade {
		if err := a.createDowngradeOrder(ctx, no, userIDFrom(r), req.PlanID, res); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, map[string]any{
			"order_no": no, "amount": "0.00", "currency": res.Currency,
			"order_kind": orderKindDowngrade, "status": "paid",
			"note": "降级已提交：不收钱、沿用原 API Key，当前计费周期继续用原套餐，周期结束自动生效。",
		})
		return
	}

	provider, err := payment.Get(a.providers, req.Channel)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	amount := fmt.Sprintf("%.2f", res.Amount)
	// 对渠道下单失败要留痕为 failed，便于对账；但失败订单不阻塞重试。
	create, err := provider.CreateOrder(no, amount, res.Subject)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "create payment failed: " + err.Error()})
		return
	}
	var tenantID string
	_ = a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`, userIDFrom(r)).Scan(&tenantID)
	payloadJSON, _ := json.Marshal(map[string]string{
		"payment_url": create.PaymentURL, "qr_code": create.QRCode, "bank_info": create.BankInfo,
	})

	var metaJSON any
	if res.Meta != nil {
		b, err := json.Marshal(res.Meta)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		metaJSON = string(b)
	}

	_, err = a.pg.Exec(ctx, `
		INSERT INTO orders(id, order_no, user_id, tenant_id, plan_id, amount, currency, status,
		                   payment_channel, external_id, pay_payload, order_kind, upgrade_meta)
		VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8,$9,$10,$11,$12)`,
		util.NewID(), no, userIDFrom(r), nullableString(tenantID), req.PlanID, amount, res.Currency,
		string(req.Channel), create.ExternalID, string(payloadJSON), res.Kind, metaJSON)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	out := map[string]any{
		"order_no": no, "amount": amount, "currency": res.Currency,
		"channel": req.Channel, "payment_url": create.PaymentURL,
		"qr_code": create.QRCode, "bank_info": create.BankInfo,
		"order_kind": res.Kind,
	}
	if res.Meta != nil {
		out["upgrade"] = res.Meta
	}
	writeJSON(w, 201, out)
}

// createDowngradeOrder 落一笔 amount=0 的 paid 降级单并立即开通。
// 降级不涉及支付渠道，也不写 billing_ledger；订单只作为「购买记录」留痕。
func (a *API) createDowngradeOrder(ctx context.Context, no, userID, planID string, res orderResolution) error {
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var tenantID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`, userID).Scan(&tenantID); err != nil {
		return fmt.Errorf("没有生效的租户，无法降级")
	}
	currency := res.Currency
	if currency == "" {
		currency = "CNY"
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO orders(id, order_no, user_id, tenant_id, plan_id, amount, currency, status,
		                   payment_channel, external_id, pay_payload, order_kind, paid_at)
		VALUES($1,$2,$3,$4,$5,0,$6,'paid','manual','','',$7,now())`,
		util.NewID(), no, userID, tenantID, planID, currency, res.Kind)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// 提交后再开通：grantOrder 自己开事务，避免嵌套事务。
	// 若开通事务失败，把已落地的订单标为 failed，避免留下「已支付但未预约」的幽灵单；
	// 用户刷新报价后可重新提交降级。
	if _, _, err = a.grantOrder(ctx, no); err != nil {
		_, _ = a.pg.Exec(ctx, `
			UPDATE orders SET status='failed', updated_at=now()
			WHERE order_no=$1 AND granted_key=false`, no)
		return fmt.Errorf("降级预约未生效，请重试：%w", err)
	}
	return nil
}

func nullableString(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

type orderView struct {
	OrderNo    string       `json:"order_no"`
	Plan       string       `json:"plan"`
	Amount     float64      `json:"amount"`
	Currency   string       `json:"currency"`
	Status     string       `json:"status"`
	Channel    string       `json:"channel"`
	CreatedAt  string       `json:"created_at"`
	PaidAt     string       `json:"paid_at"`
	PayPayload string       `json:"pay_payload,omitempty"`
	OrderKind  string       `json:"order_kind"`
	Upgrade    *upgradeMeta `json:"upgrade,omitempty"`
	// credentials_status: available=可领取 / taken=已领取 / missing=未生成，需运营方补发 /
	// pending=未支付 / merged=升级或降级单已合并到原 Key，无需领取新凭据
	CredentialsStatus string `json:"credentials_status"`
}

func (a *API) listOrders(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT o.order_no, COALESCE(p.name,'-'), o.amount::float8, o.currency,
		       o.status, o.payment_channel, to_char(o.created_at,'YYYY-MM-DD HH24:MI'),
		       COALESCE(to_char(o.paid_at,'YYYY-MM-DD HH24:MI'),''), o.order_kind
		FROM orders o LEFT JOIN plans p ON p.id=o.plan_id
		WHERE o.user_id=$1 ORDER BY o.created_at DESC LIMIT 100`, userIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []orderView{}
	for rows.Next() {
		var v orderView
		if err := rows.Scan(&v.OrderNo, &v.Plan, &v.Amount, &v.Currency, &v.Status,
			&v.Channel, &v.CreatedAt, &v.PaidAt, &v.OrderKind); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if v.OrderKind == "" {
			v.OrderKind = orderKindPurchase
		}
		out = append(out, v)
	}
	writeJSON(w, 200, out)
}

func (a *API) getOrder(w http.ResponseWriter, r *http.Request) {
	no := chi.URLParam(r, "id")
	var v orderView
	var hasPending bool
	var takenAt *time.Time
	var metaRaw *string
	err := a.pg.QueryRow(r.Context(), `
		SELECT o.order_no, COALESCE(p.name,'-'), o.amount::float8, o.currency,
		       o.status, o.payment_channel, to_char(o.created_at,'YYYY-MM-DD HH24:MI'),
		       COALESCE(to_char(o.paid_at,'YYYY-MM-DD HH24:MI'),''), o.pay_payload,
		       (o.pending_credentials IS NOT NULL AND length(o.pending_credentials) > 0),
		       o.credentials_taken_at, o.order_kind, o.upgrade_meta::text
		FROM orders o LEFT JOIN plans p ON p.id=o.plan_id
		WHERE o.order_no=$1 AND o.user_id=$2`, no, userIDFrom(r)).
		Scan(&v.OrderNo, &v.Plan, &v.Amount, &v.Currency, &v.Status,
			&v.Channel, &v.CreatedAt, &v.PaidAt, &v.PayPayload, &hasPending, &takenAt,
			&v.OrderKind, &metaRaw)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "order not found"})
		return
	}
	if v.OrderKind == "" {
		v.OrderKind = orderKindPurchase
	}
	if metaRaw != nil && *metaRaw != "" {
		var m upgradeMeta
		if json.Unmarshal([]byte(*metaRaw), &m) == nil {
			v.Upgrade = &m
		}
	}
	switch {
	case v.Status != "paid":
		v.CredentialsStatus = "pending"
	case v.OrderKind == orderKindUpgrade || v.OrderKind == orderKindDowngrade:
		// 升级 / 降级合并：沿用原 API Key，不发放也不领取新凭据。
		v.CredentialsStatus = "merged"
	case hasPending:
		v.CredentialsStatus = "available"
	case takenAt != nil:
		v.CredentialsStatus = "taken"
	default:
		v.CredentialsStatus = "missing" // 已支付但凭据从未生成，需运营方补发
	}
	writeJSON(w, 200, v)
}

// cancelOrder 只允许取消 pending 订单，已支付订单要走退款流程。
func (a *API) cancelOrder(w http.ResponseWriter, r *http.Request) {
	no := chi.URLParam(r, "id")
	tag, err := a.pg.Exec(r.Context(), `
		UPDATE orders SET status='cancelled', updated_at=now()
		WHERE order_no=$1 AND user_id=$2 AND status='pending'`, no, userIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 409, map[string]string{"error": "order cannot be cancelled"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "cancelled"})
}

// 支付成功后调用：事务内 FOR UPDATE 保证回调重复到达也只开通一次。
//
// 首次购买（purchase）：全额月费，新建租户 / 订阅 / API Key / 控制台令牌，
// 明文加密暂存一次供用户领取。
// 升级合并（upgrade）：沿用原 API Key，只把订阅指到新套餐并重开计费周期；
// 不新建 Key、不新建令牌、不写 pending_credentials。
// 降级（downgrade）：不收钱、不重开周期、不清零用量、沿用原 Key；只写
// subscriptions.pending_plan_id + pending_effective_at，由
// billing.EffectivePlanIDExpr 在当前周期结束时自动切到低档。
// 四个维度的额度都由 auth.go 实时 JOIN plans，api_keys 的三列快照不参与鉴权。
func (a *API) grantOrder(ctx context.Context, orderNo string) (apiKey, consoleToken string, err error) {
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback(ctx)

	var userID, tenantID, planID, status, orderKind string
	var granted bool
	var metaRaw *string
	err = tx.QueryRow(ctx, `
		SELECT user_id::text, COALESCE(tenant_id::text,''), plan_id::text, status,
		       granted_key, order_kind, upgrade_meta::text
		FROM orders WHERE order_no=$1 FOR UPDATE`, orderNo).
		Scan(&userID, &tenantID, &planID, &status, &granted, &orderKind, &metaRaw)
	if err != nil {
		return "", "", err
	}
	if status != "paid" {
		return "", "", fmt.Errorf("order is not paid")
	}
	if granted {
		// 幂等：已经开通过，不再重复发 key。但升级单的鉴权缓存清理与幂等标记
		// 可能在上次进程退出时未做完，这里补一次（内部自带幂等标记）。
		if orderKind == orderKindUpgrade && metaRaw != nil && *metaRaw != "" {
			var m upgradeMeta
			if json.Unmarshal([]byte(*metaRaw), &m) == nil {
				_ = a.applyUpgradeSideEffects(ctx, orderNo, tenantID, m)
			}
		}
		return "", "", nil
	}
	if orderKind == "" {
		orderKind = orderKindPurchase
	}

	var meta *upgradeMeta
	if orderKind == orderKindUpgrade {
		if metaRaw == nil || *metaRaw == "" {
			return "", "", fmt.Errorf("upgrade order missing upgrade_meta: %s", orderNo)
		}
		var m upgradeMeta
		if err := json.Unmarshal([]byte(*metaRaw), &m); err != nil {
			return "", "", fmt.Errorf("invalid upgrade_meta: %w", err)
		}
		meta = &m
		if tenantID == "" {
			return "", "", fmt.Errorf("upgrade order missing tenant_id: %s", orderNo)
		}
	} else if orderKind == orderKindDowngrade {
		if tenantID == "" {
			return "", "", fmt.Errorf("downgrade order missing tenant_id: %s", orderNo)
		}
	} else if tenantID == "" {
		tenantID = util.NewID()
		if _, err := tx.Exec(ctx, `
			INSERT INTO tenants(id, name, owner_user_id) VALUES($1,$2,$3)
			ON CONFLICT (owner_user_id) WHERE owner_user_id IS NOT NULL DO NOTHING`,
			tenantID, "用户-"+userID, userID); err != nil {
			return "", "", err
		}
		var realID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`, userID).Scan(&realID); err != nil {
			return "", "", err
		}
		tenantID = realID
	}

	// 订阅：一个租户一条。新购 / 升级清空预约降级并 period_start=now() 重开
	// 一个完整计费周期；降级不动 plan_id、不动 period_start，只写预约字段，
	// 由 billing.EffectivePlanIDExpr 在当前周期结束时自动切到低档。
	// 存量订阅未被新购/升级订单触及，period_start 仍为 NULL（绝不回填）。
	if orderKind == orderKindDowngrade {
		anchor, _ := a.subscriptionPeriodStart(ctx, tenantID)
		_, _, periodEnd := quota.CreditPeriod(tenantID, anchor, time.Now())
		if _, err := tx.Exec(ctx, `
			UPDATE subscriptions
			   SET pending_plan_id=$2, pending_effective_at=$3, updated_at=now()
			 WHERE tenant_id=$1 AND status='active'`, tenantID, planID, periodEnd); err != nil {
			return "", "", err
		}
	} else {
		if _, err := tx.Exec(ctx, `
			INSERT INTO subscriptions(id, tenant_id, plan_id, status, period_start)
			VALUES($1,$2,$3,'active',now())
			ON CONFLICT (tenant_id) DO UPDATE SET plan_id=EXCLUDED.plan_id,
			    status='active', period_start=now(),
			    pending_plan_id=NULL, pending_effective_at=NULL, updated_at=now()`,
			util.NewID(), tenantID, planID); err != nil {
			return "", "", err
		}
	}

	description := "套餐开通"
	if orderKind == orderKindUpgrade {
		// 四个维度的额度全部由 auth.go 实时 JOIN plans 读取，api_keys 上的
		// 三列只是开通快照、不再参与鉴权，因此升级无需回写它们。
		description = "套餐升级补差价"
		if _, err := tx.Exec(ctx, `
			UPDATE orders SET tenant_id=$2, granted_key=true,
			    pending_credentials=NULL, credentials_taken_at=NULL, updated_at=now()
			WHERE order_no=$1`, orderNo, tenantID); err != nil {
			return "", "", err
		}
	} else if orderKind == orderKindDowngrade {
		// 降级同样沿用原 Key、不发新凭据；订单直接标记已开通。
		description = "套餐降级（下周期生效）"
		if _, err := tx.Exec(ctx, `
			UPDATE orders SET tenant_id=$2, granted_key=true,
			    pending_credentials=NULL, credentials_taken_at=NULL, updated_at=now()
			WHERE order_no=$1`, orderNo, tenantID); err != nil {
			return "", "", err
		}
	} else {
		// 首次购买：客户 key 与控制台令牌，HMAC 存摘要，明文只返回本次。
		apiKey = "sk-wb-" + randomHex(16)
		if _, err := tx.Exec(ctx, `
			INSERT INTO api_keys(id, tenant_id, name, key_prefix, key_hash, rpm_limit, concurrency_limit, daily_token_limit)
			SELECT $1, $2, '开通赠送', $3, $4, p.rpm_limit, p.concurrency_limit, p.daily_token_limit
			FROM plans p WHERE p.id=$5`, util.NewID(), tenantID, apiKey[:12],
			util.HashKey(a.pepper, apiKey), planID); err != nil {
			return "", "", err
		}
		consoleToken = "cw-" + randomHex(24)
		if _, err := tx.Exec(ctx, `
			INSERT INTO console_tokens(id, tenant_id, token_hash, name)
			VALUES($1,$2,$3,'开通赠送')`, util.NewID(), tenantID,
			util.HashKey(a.pepper, "console:"+consoleToken)); err != nil {
			return "", "", err
		}
		credentials, err := util.EncryptKey(a.masterKey, []byte("API_KEY="+apiKey+"\nCONSOLE_TOKEN="+consoleToken))
		if err != nil {
			return "", "", err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE orders SET tenant_id=$2, granted_key=true, pending_credentials=$3, updated_at=now()
			WHERE order_no=$1`, orderNo, tenantID, credentials); err != nil {
			return "", "", err
		}
	}

	// 流水：reference_id 用订单号，天然幂等。升级单 amount 已是补差价；
	// 降级单 amount=0，不写无意义的 0 元流水。
	if orderKind != orderKindDowngrade {
		if _, err := tx.Exec(ctx, `
			INSERT INTO billing_ledger(tenant_id, entry_type, amount, reference_id, description, created_by)
			VALUES($1,'recharge',(SELECT amount FROM orders WHERE order_no=$2),$2,$3,'user-portal')
			ON CONFLICT (reference_id) DO NOTHING`, tenantID, orderNo, description); err != nil {
			return "", "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", err
	}

	if meta != nil {
		// DB 已提交，Redis 副作用失败不能回滚订单，返回错误让支付回调重试，
		// 重试会走上面的 granted 幂等分支补做（Lua 的 SETNX 保证不重复注入）。
		if err := a.applyUpgradeSideEffects(ctx, orderNo, tenantID, *meta); err != nil {
			return apiKey, consoleToken, fmt.Errorf("upgrade granted but redis side effects pending: %w", err)
		}
	}
	return apiKey, consoleToken, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
