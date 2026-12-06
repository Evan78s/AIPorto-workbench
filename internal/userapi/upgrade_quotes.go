package userapi

// 下单判定与升级报价：把「首次购买 / 升级合并」的识别、补差价计算、
// 并发单检查集中到一处，createOrder 与前端报价预览接口共用同一套口径。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"aiporto/internal/quota"
)

// orderResolution 是一次下单（或报价）的完整判定结果。
type orderResolution struct {
	Kind       string       // purchase / upgrade
	Amount     float64      // 本次实收金额（元，精确到分）
	Currency   string       // CNY 等
	Subject    string       // 支付渠道商品名
	From       planQuote    // 升级时的旧套餐；首次购买为零值
	HasActive  bool         // 是否已有生效中的订阅
	Meta       *upgradeMeta // 仅升级单有值，将固化进 orders.upgrade_meta
	UsedSource string
}

// resolveOrder 判定对目标套餐 to 应走首次购买还是升级合并，并算出实收金额。
// 首次购买：全额月费、发新 Key。
// 升级合并：新套餐全价 − 旧套餐剩余价值抵扣，沿用原 Key；金额在下单时按
// 当时的已用点数固化，支付后从该时刻起算一个完整计费周期。
func (a *API) resolveOrder(ctx context.Context, userID string, to planQuote, now time.Time) (orderResolution, error) {
	res := orderResolution{Currency: to.Currency, Subject: "Aiporto 智港 · " + to.Name}
	if res.Currency == "" {
		res.Currency = "CNY"
	}

	tenantID := a.tenantIDForUser(ctx, userID)
	from, hasActive, err := a.activePlanQuote(ctx, tenantID)
	if err != nil {
		return res, err
	}
	if !hasActive {
		// 首次购买：全额，沿用原有发 Key 流程。
		res.Kind = orderKindPurchase
		res.Amount = roundMoney(to.Price)
		return res, nil
	}

	res.Kind = orderKindUpgrade
	res.HasActive = true
	res.From = from
	res.Subject = fmt.Sprintf("Aiporto 智港 · 升级补差价 · %s → %s", from.Name, to.Name)

	used, source := a.monthUsedCredits(ctx, tenantID, now)
	res.UsedSource = source
	m, err := computeUpgrade(from, to, used)
	if err != nil {
		return res, err
	}
	m.UsedSource = source
	res.Meta = &m
	res.Amount = m.AmountDue
	res.Currency = m.Currency
	if res.Amount <= 0 {
		return res, fmt.Errorf("补差价计算结果异常（¥%.2f），请稍后重试或联系运营方", res.Amount)
	}
	return res, nil
}

// pendingOrderExists 限制并发单：已有待支付订单时不允许再下第二单，
// 避免用户同时持有多笔待支付订单，付款后开通口径互相覆盖。
func (a *API) pendingOrderExists(ctx context.Context, userID string) (bool, error) {
	var n int
	err := a.pg.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM orders
		WHERE user_id=$1 AND status='pending'`, userID).Scan(&n)
	return n > 0, err
}

// upgradeQuotes 给「选择套餐」页一次性返回所有可售套餐的实付报价。
// 已登录且有生效订阅时，高于当前档的套餐显示补差价，同档/低档标为不可升级。
func (a *API) upgradeQuotes(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	userID := userIDFrom(r)

	rows, err := a.pg.Query(ctx, `
		SELECT id::text, code, name, price_per_month::float8, monthly_token_limit::bigint,
		       rpm_limit, concurrency_limit, daily_token_limit::bigint, btrim(currency)
		FROM plans WHERE price_per_month > 0 ORDER BY price_per_month ASC`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	plans := []planQuote{}
	for rows.Next() {
		var p planQuote
		if err := rows.Scan(&p.ID, &p.Code, &p.Name, &p.Price, &p.Monthly,
			&p.RPM, &p.Conc, &p.Daily, &p.Currency); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	out := []map[string]any{}
	for _, p := range plans {
		q := map[string]any{
			"plan_id": p.ID, "code": p.Code, "name": p.Name,
			"full_price": roundMoney(p.Price), "monthly_limit": p.Monthly,
			"currency": p.Currency,
		}
		res, err := a.resolveOrder(ctx, userID, p, now)
		if err != nil {
			// 同档 / 降级 / 币种不一致：标为不可升级，不阻断整页。
			q["order_kind"] = "unavailable"
			q["reason"] = upgradeReason(err)
			q["amount"] = 0
			out = append(out, q)
			continue
		}
		q["order_kind"] = res.Kind
		q["amount"] = res.Amount
		q["has_active"] = res.HasActive
		if res.HasActive {
			q["current_plan"] = map[string]any{
				"id": res.From.ID, "code": res.From.Code, "name": res.From.Name,
				"price": res.From.Price, "monthly_limit": res.From.Monthly,
			}
			q["used_credits"] = res.Meta.UsedCredits
			q["used_source"] = res.UsedSource
		}
		if res.Meta != nil {
			m := res.Meta
			q["upgrade"] = map[string]any{
				"full_price":         m.FullPrice,
				"residual_credit":    m.ResidualCredit,
				"from_price":         m.FromPrice,
				"remaining_ratio":    m.RemainingRatio,
				"from_monthly":       m.FromMonthly,
				"to_monthly":         m.ToMonthly,
				"from_name":          m.FromPlanName,
				"to_name":            m.ToPlanName,
				"amount_due":         m.AmountDue,
				"full_monthly_limit": m.ToMonthly,
				"note":               "沿用原 API Key；旧套餐剩余价值抵扣后按新套餐全价补差，支付成功后从该时刻起算完整一个月、月用量清零并给完整新套餐额度",
			}
		}
		out = append(out, q)
	}

	// 当前订阅的计费周期（升级前的周期）：存量订阅为自然月，新购/升级过的
	// 订阅按 period_start 锚点推进。升级后的新周期起点无法预知，以支付时刻为准。
	tenantID := a.tenantIDForUser(ctx, userID)
	anchor, _ := a.subscriptionPeriodStart(ctx, tenantID)
	_, periodStart, periodEnd := quota.CreditPeriod(tenantID, anchor, now)
	writeJSON(w, 200, map[string]any{
		"quotes":               out,
		"billing_period_start": periodStart.Format(time.RFC3339),
		"monthly_reset_at":     periodEnd.Format(time.RFC3339),
		"period_anchored":      !anchor.IsZero(),
		"server_time":          now.Format(time.RFC3339),
	})
}

func upgradeReason(err error) string {
	switch {
	case errors.Is(err, ErrUpgradeNotHigher):
		return "当前已是该档或更高档套餐，只能升级到更高档"
	case errors.Is(err, ErrUpgradeBadLimits):
		return "套餐额度配置异常，请联系运营方"
	case errors.Is(err, ErrUpgradeCurrency):
		return "新旧套餐币种不一致，无法升级"
	default:
		return "暂不可升级：" + err.Error()
	}
}

// orderResolutionError 把计价错误映射成 HTTP 状态码与用户可读文案。
func orderResolutionError(err error) (int, string) {
	switch {
	case errors.Is(err, ErrUpgradeNotHigher),
		errors.Is(err, ErrUpgradeBadLimits),
		errors.Is(err, ErrUpgradeCurrency):
		return 400, upgradeReason(err)
	default:
		return 500, err.Error()
	}
}
