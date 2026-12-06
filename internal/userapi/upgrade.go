package userapi

// 套餐升级合并：按「本月剩余点数比例」补差价，并用一道护栏保证
// 「付多少比例的档差、就拿多少比例的新增额度」，防止把旧套餐用满后
// 花几毛钱升级、立刻拿到完整新套餐额度。
//
// 护栏不碰鉴权热路径、不碰 Lua 硬闸：升级成功时往当月 Redis 月计数器
// gw:cr:month:<tenantID>:<YYYYMM> 注入一个折算量 guardOffset，使
// 硬闸读到的 used 变大，等价于把本月有效上限压到「按付费比例给」。
// 月计数器 key 带 YYYYMM 且 EXPIREAT 到下月初，下个自然月自动恢复完整
// 新套餐额度，无需到期日字段、无需定时任务、无需清理逻辑。
//
// 护栏等式（这是不重演「进度条没满却 429」的关键）：
//   设 旧月额度 L_old、新月额度 L_new、本月真实已用 U、剩余比例 r=(L_old-U)/L_old
//   补差价       = (新价-旧价) × r
//   guardOffset  = L_new × (1-r) - U = U × (L_new-L_old) / L_old
//   升级后进度条 = (U + guardOffset) / L_new = 1-r = U / L_old = 升级前进度条
//   升级后本月可用 = L_new - (U+guardOffset) = r × L_new
// 即进度条百分比与升级前严格一致，可用绝对点数按 r 放大，展示与硬闸同源。

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"aiporto/internal/quota"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

const (
	orderKindPurchase = "purchase"
	orderKindUpgrade  = "upgrade"

	// minUpgradeRatio 是补差价的「最低计费比例」，防止把旧套餐几乎用满后
	// 近乎免费升级：套餐是买断制（一次付费永久生效、月额度每月重置），
	// 若 r→0 时补差价≈0，而护栏只在当月生效、下月恢复完整新套餐额度，
	// 就等于花几毛钱永久升到高档。因此计费与额度都按 max(剩余比例, 0.1)。
	// 该下限仅在「本月剩余额度 < 10%」的极端情况生效，正常升级严格按剩余
	// 点数折算；多付的部分同步多给额度（进度条只会更宽松，不会更满）。
	// 运营可改此常量：0 = 完全按用户公式，不设防；1 = 一律收全额档差。
	minUpgradeRatio = 0.1
)

var (
	ErrUpgradeNotHigher = errors.New("目标套餐必须高于当前套餐")
	ErrUpgradeBadLimits = errors.New("套餐月额度非法")
	ErrUpgradeCurrency  = errors.New("新旧套餐币种不一致")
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
// 绝不重新读取用量，避免「下单 → 支付」之间用户继续消耗点数导致金额与额度漂移。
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
	EffectiveRatio  float64 `json:"effective_ratio"`
	FullPriceDiff   float64 `json:"full_price_diff"`
	AmountDue       float64 `json:"amount_due"`
	GuardOffset     int64   `json:"guard_offset"`
	EffectiveMonth  string  `json:"effective_month"`
	Currency        string  `json:"currency"`
	FromDailyLimit  int64   `json:"from_daily_limit"`
	ToDailyLimit    int64   `json:"to_daily_limit"`
	OriginalKeyNote string  `json:"original_key_note"`
}

// computeUpgrade 是纯函数：给定新旧套餐、本月已用点数、当前时间，算出
// 补差价金额（元，精确到分）与护栏 offset（点数）。不访问 DB / Redis。
func computeUpgrade(from, to planQuote, usedCredits int64, minRatio float64, now time.Time) (upgradeMeta, error) {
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
	if minRatio < 0 {
		minRatio = 0
	}
	if minRatio > 1 {
		minRatio = 1
	}
	eff := r
	if minRatio > eff {
		eff = minRatio
	}

	fullDiff := roundMoney(to.Price - from.Price)
	amountDue := roundMoney(fullDiff * eff)

	// 护栏 offset：让升级后 (U + D) / L_new = 1 - eff，即本月可用 = eff × L_new。
	// 用 L_new*(1-eff) - U 计算，避免 U×(L_new-L_old) 的先乘溢出。
	// 先在 float 域 clamp 再转 int64，避免 float→int 越界的实现定义行为。
	d := math.Round(float64(to.Monthly)*(1-eff)) - float64(used)
	var guard int64
	switch {
	case d <= 0:
		guard = 0 // 只加不减：负 offset 等于凭空退回点数，不做（eff=1 时也为 0）
	case d >= float64(math.MaxInt64):
		guard = math.MaxInt64
	default:
		guard = int64(d)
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
		UsedCredits: used, RemainingRatio: r, EffectiveRatio: eff,
		FullPriceDiff: fullDiff, AmountDue: amountDue,
		GuardOffset: guard, EffectiveMonth: now.Format("200601"),
		Currency:        currency,
		FromDailyLimit:  from.Daily,
		ToDailyLimit:    to.Daily,
		OriginalKeyNote: "沿用原 API Key，仅合并提升套餐额度，不发放新 Key",
	}, nil
}

// guardApplies 只有「下单与支付落在同一自然月」时才注入护栏。
// 跨月支付时当月计数器已换 key、从 0 开始，再注入上月算出的 offset
// 会把折扣错误地扣到新月，反而少给额度。网关本地时区与 Redis 月 key 同源。
func guardApplies(m upgradeMeta, now time.Time) bool {
	return m.GuardOffset > 0 && m.EffectiveMonth != "" && m.EffectiveMonth == now.Format("200601")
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

// monthUsedCredits 读「本月已用点数」用于补差价核算。
// 优先读网关硬闸同源的 Redis 月计数器；Redis 不可用时降级到 usage_logs
// 账单口径，与额度页 readLimitCounters 的降级策略一致。
func (a *API) monthUsedCredits(ctx context.Context, tenantID string, now time.Time) (int64, string) {
	if a.rdb != nil {
		v, err := a.rdb.Get(ctx, quota.CreditMonthKey(tenantID, now)).Int64()
		if err == nil {
			if v < 0 {
				v = 0
			}
			return v, "redis"
		}
		if err != redis.Nil {
			// 连接级错误才降级；key 不存在（redis.Nil）就是 0，别误降级。
		} else {
			return 0, "redis"
		}
	}
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	var v float64
	if err := a.pg.QueryRow(ctx, `
		SELECT COALESCE(SUM(credits), 0)::float8
		FROM usage_logs WHERE tenant_id=$1 AND created_at >= $2`, tenantID, periodStart).Scan(&v); err != nil {
		return 0, "ledger-unavailable"
	}
	if v < 0 {
		v = 0
	}
	return int64(math.Ceil(v)), "ledger"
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

// activePlanQuote 返回租户当前生效中的套餐；无订阅返回 hasActive=false。
func (a *API) activePlanQuote(ctx context.Context, tenantID string) (planQuote, bool, error) {
	if tenantID == "" {
		return planQuote{}, false, nil
	}
	var p planQuote
	err := a.pg.QueryRow(ctx, `
		SELECT p.id::text, p.code, p.name, p.price_per_month::float8,
		       p.monthly_token_limit::bigint, p.rpm_limit, p.concurrency_limit,
		       p.daily_token_limit::bigint, btrim(p.currency)
		FROM subscriptions s JOIN plans p ON p.id = s.plan_id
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
