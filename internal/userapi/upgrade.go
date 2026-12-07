package userapi

// 套餐升级合并：用户付「新套餐全价 − 旧套餐剩余价值」，升级后从支付时刻
// 起算一个完整计费周期，月用量清零、拿完整新套餐额度、沿用原 API Key。
//
// 旧套餐剩余价值按「当前计费周期剩余点数比例」折算：
//   r          = (L_old − U) / L_old，clamp 到 [0,1]
//   residual   = roundMoney(P_old × r)          旧套餐剩余价值抵扣
//   amountDue  = roundMoney(P_new − residual)   本次实付补差价
//
// 例：¥49 档剩余 31.1% → 抵扣 15.24 元，升到 ¥150 档补 ¥134.76。
// r→0（旧套餐用满）时补差价趋近新套餐全价，等于重新买一个月；
// r→1（刚买未用）时等于档差 P_new − P_old。因此天然不存在
// 「把旧套餐用满后几毛钱永久升档」的套利：不再需要最低计费比例，
// 也不需要往月计数器注入折算量的护栏（旧护栏与 upgrade_guard 已移除）。
//
// 金额在下单时按当时的已用点数固化进 orders.upgrade_meta，支付回调按快照
// 执行、不重读用量，保证用户看到的报价与实付一致；新计费周期的起点则以
// 支付时刻为准，写入 subscriptions.period_start，由 quota.CreditPeriod
// 派生月计数器 key，到期自动换 key，无需定时任务。

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"aiporto/internal/billing"
	"aiporto/internal/quota"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	orderKindPurchase  = "purchase"
	orderKindUpgrade   = "upgrade"
	orderKindDowngrade = "downgrade"
)

var (
	ErrUpgradeNotHigher = errors.New("目标套餐必须高于当前套餐")
	ErrUpgradeBadLimits = errors.New("套餐月额度非法")
	ErrUpgradeCurrency  = errors.New("新旧套餐币种不一致")
	ErrSamePlan         = errors.New("当前已是该档套餐")
)

// planQuote 是升级计价与开通所需的套餐字段快照。
type planQuote struct {
	ID       string
	Code     string
	Name     string
	Price    float64
	Monthly  int64
	RPM      int
	Conc     int
	Daily    int64
	Currency string
}

// upgradeMeta 固化在 orders.upgrade_meta：下单时算好，支付回调按这份快照执行。
// 绝不重新读取用量，避免「下单 → 支付」之间用户继续消耗点数导致金额漂移。
// 旧版字段 effective_ratio / full_price_diff / guard_offset / effective_month
// 已随护栏移除；存量订单 JSON 里若还带这些字段，反序列化时会被忽略。
type upgradeMeta struct {
	FromPlanID      string  `json:"from_plan_id"`
	FromPlanCode    string  `json:"from_plan_code"`
	FromPlanName    string  `json:"from_plan_name"`
	FromPrice       float64 `json:"from_price"`
	FromMonthly     int64   `json:"from_monthly"`
	ToPlanID        string  `json:"to_plan_id"`
	ToPlanCode      string  `json:"to_plan_code"`
	ToPlanName      string  `json:"to_plan_name"`
	ToPrice         float64 `json:"to_price"`
	ToMonthly       int64   `json:"to_monthly"`
	UsedCredits     int64   `json:"used_credits"`
	UsedSource      string  `json:"used_source"`
	RemainingRatio  float64 `json:"remaining_ratio"`
	ResidualCredit  float64 `json:"residual_credit"`
	FullPrice       float64 `json:"full_price"`
	AmountDue       float64 `json:"amount_due"`
	Currency        string  `json:"currency"`
	FromDailyLimit  int64   `json:"from_daily_limit"`
	ToDailyLimit    int64   `json:"to_daily_limit"`
	OriginalKeyNote string  `json:"original_key_note"`
}

// computeUpgrade 是纯函数：给定新旧套餐与当前周期已用点数，算出
// 「新套餐全价 − 旧套餐剩余价值」的补差价金额（元，精确到分）。
// 不访问 DB / Redis，也不读时钟；周期起点由支付时刻另行记录。
func computeUpgrade(from, to planQuote, usedCredits int64) (upgradeMeta, error) {
	if from.Monthly <= 0 || to.Monthly <= 0 {
		return upgradeMeta{}, ErrUpgradeBadLimits
	}
	if to.Price <= from.Price || to.Monthly <= from.Monthly {
		return upgradeMeta{}, fmt.Errorf("%w：%s(¥%.2f/%d点) → %s(¥%.2f/%d点)",
			ErrUpgradeNotHigher, from.Name, from.Price, from.Monthly, to.Name, to.Price, to.Monthly)
	}
	if from.Currency != "" && to.Currency != "" && from.Currency != to.Currency {
		return upgradeMeta{}, fmt.Errorf("%w：%s → %s", ErrUpgradeCurrency, from.Currency, to.Currency)
	}

	used := usedCredits
	if used < 0 {
		used = 0
	}
	// 剩余比例 clamp 到 [0,1]：U 超过旧额度（并发误差 / 后台调额）时按 0 处理。
	r := float64(from.Monthly-used) / float64(from.Monthly)
	if r < 0 {
		r = 0
	}
	if r > 1 {
		r = 1
	}

	residual := roundMoney(from.Price * r)
	fullPrice := roundMoney(to.Price)
	amountDue := roundMoney(fullPrice - residual)
	// 价格表异常时不允许出现负金额（支付回调会因 amount mismatch 拒绝）。
	if amountDue < 0 {
		amountDue = 0
	}

	currency := from.Currency
	if currency == "" {
		currency = to.Currency
	}
	return upgradeMeta{
		FromPlanID: from.ID, FromPlanCode: from.Code, FromPlanName: from.Name,
		FromPrice: from.Price, FromMonthly: from.Monthly,
		ToPlanID: to.ID, ToPlanCode: to.Code, ToPlanName: to.Name,
		ToPrice: to.Price, ToMonthly: to.Monthly,
		UsedCredits: used, RemainingRatio: r,
		ResidualCredit: residual, FullPrice: fullPrice, AmountDue: amountDue,
		Currency:        currency,
		FromDailyLimit:  from.Daily,
		ToDailyLimit:    to.Daily,
		OriginalKeyNote: "沿用原 API Key，从支付时刻起算完整新套餐周期，不发放新 Key",
	}, nil
}

// roundMoney 稳健地舍入到分。直接 math.Round(v*100) 会被浮点表示坑到：
// 1.005 实际是 1.00499999…，乘 100 得 100.4999… → Round 后是 1.00 而非 1.01。
// 补一个远小于「半分」的 epsilon，只对恰好落在 .005 边界上的值起作用。
// 必须与支付回调 normalizeAmount 的 %.2f 口径一致，否则会 amount mismatch。
func roundMoney(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100+1e-9) / 100
}

// subscriptionPeriodStart 读当前订阅的计费周期锚点；NULL（存量订阅）返回零值，
// quota.CreditPeriod 会据此沿用自然月，保证存量用户行为完全不变。
func (a *API) subscriptionPeriodStart(ctx context.Context, tenantID string) (time.Time, error) {
	if tenantID == "" {
		return time.Time{}, nil
	}
	var ps *time.Time
	if err := a.pg.QueryRow(ctx, `
		SELECT period_start FROM subscriptions
		WHERE tenant_id=$1 AND status='active'`, tenantID).Scan(&ps); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	if ps == nil {
		return time.Time{}, nil
	}
	return *ps, nil
}

// currentCycleCredits 是「当前计费周期已用点数」的唯一取数入口。
// /limits（额度面板）、/usage（账单总览）、/my-plan、升级补差价四处共用，
// 从根上消除「额度页显示没用完、账单总览却显示 100%」这类两套数字打架：
//   - 周期边界一律由 quota.CreditPeriod 按网关本地时区派生（存量订阅=自然月，
//     新购/升级订阅=支付锚点周期），不再用数据库 date_trunc('month', now())；
//   - 优先读网关硬闸同源的 Redis 计数器（含正在处理请求的预扣），与 429 判定同位；
//   - Redis 不可用时降级到 usage_logs，且严格限定 [周期起点, 周期终点)，
//     不把升级/换 key 之前的历史用量算进本周期。
func (a *API) currentCycleCredits(ctx context.Context, tenantID string, now time.Time) (used float64, source string, start, end time.Time) {
	anchor, _ := a.subscriptionPeriodStart(ctx, tenantID)
	monthKey, start, end := quota.CreditPeriod(tenantID, anchor, now)
	if a.rdb != nil {
		v, err := a.rdb.Get(ctx, monthKey).Int64()
		if err == nil {
			if v < 0 {
				v = 0
			}
			return float64(v), "redis", start, end
		}
		if err == redis.Nil {
			// key 还没产生就是 0，不要误降级到账单口径。
			return 0, "redis", start, end
		}
		// 只有连接级错误才降级到账单口径。
	}
	var v float64
	if err := a.pg.QueryRow(ctx, `
		SELECT COALESCE(SUM(credits), 0)::float8
		FROM usage_logs
		WHERE tenant_id=$1 AND created_at >= $2 AND created_at < $3`, tenantID, start, end).Scan(&v); err != nil {
		return 0, "ledger-unavailable", start, end
	}
	if v < 0 {
		v = 0
	}
	return v, "ledger", start, end
}

// monthUsedCredits 是补差价核算用的整数版本，保持既有调用点签名不变。
func (a *API) monthUsedCredits(ctx context.Context, tenantID string, now time.Time) (int64, string) {
	used, source, _, _ := a.currentCycleCredits(ctx, tenantID, now)
	return int64(math.Ceil(used)), source
}

// legacyPlanPaidPrice 兜底取「旧套餐实付价」：存量订阅可能挂在历史遗留套餐上
// （plans 表被重建后旧行仍在、price_per_month=0），此时按公式算会得到
// residual=0、实付=新套餐全价，用户看到的就是「补差价没计算」。
// 用该用户最近一笔已支付订单的实收金额还原旧套餐月费，才能算出真正的抵扣。
// 取不到时返回 ok=false，由 resolveOrder 明确告警，避免给出误导性报价。
func (a *API) legacyPlanPaidPrice(ctx context.Context, userID string) (float64, bool) {
	var amount float64
	err := a.pg.QueryRow(ctx, `
		SELECT amount::float8 FROM orders
		WHERE user_id=$1 AND status='paid' AND amount > 0
		ORDER BY COALESCE(paid_at, created_at) DESC, created_at DESC
		LIMIT 1`, userID).Scan(&amount)
	if err != nil || amount <= 0 {
		return 0, false
	}
	return roundMoney(amount), true
}

// loadPlanQuote 读套餐计价字段。currency 用 btrim 去掉 CHAR(3) 的尾部空格。
func (a *API) loadPlanQuote(ctx context.Context, planID string) (planQuote, error) {
	var p planQuote
	err := a.pg.QueryRow(ctx, `
		SELECT id::text, code, name, price_per_month::float8,
		       monthly_token_limit::bigint, rpm_limit, concurrency_limit,
		       daily_token_limit::bigint, btrim(currency)
		FROM plans WHERE id=$1`, planID).Scan(
		&p.ID, &p.Code, &p.Name, &p.Price, &p.Monthly,
		&p.RPM, &p.Conc, &p.Daily, &p.Currency)
	return p, err
}

// activePlanQuote 返回租户「当前生效」中的套餐；无订阅返回 hasActive=false。
// 用 billing.EffectivePlanIDExpr：降级预约到期后自动按低档报价，
// 否则用户会看到旧高档价格却已被硬闸按低档拦。
func (a *API) activePlanQuote(ctx context.Context, tenantID string) (planQuote, bool, error) {
	if tenantID == "" {
		return planQuote{}, false, nil
	}
	var p planQuote
	err := a.pg.QueryRow(ctx, `
		SELECT p.id::text, p.code, p.name, p.price_per_month::float8,
		       p.monthly_token_limit::bigint, p.rpm_limit, p.concurrency_limit,
		       p.daily_token_limit::bigint, btrim(p.currency)
		FROM subscriptions s JOIN plans p ON p.id = `+billing.EffectivePlanIDExpr+`
		WHERE s.tenant_id=$1 AND s.status='active'
		LIMIT 1`, tenantID).Scan(
		&p.ID, &p.Code, &p.Name, &p.Price, &p.Monthly,
		&p.RPM, &p.Conc, &p.Daily, &p.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return planQuote{}, false, nil
	}
	if err != nil {
		return planQuote{}, false, err
	}
	return p, true, nil
}
