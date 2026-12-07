package userapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"time"

	"aiporto/internal/billing"
	"aiporto/internal/config"
	"aiporto/internal/quota"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// userLimits 是 www 用户中心「额度与用量」的唯一数据源。
//
// 设计要点：
//  1. 网关真正的硬闸在 Redis（quota.Acquire），四个维度都按「租户」计数，
//     套餐 plans 是唯一的额度数值真源。只查 usage_logs 会漏掉预扣中的请求，
//     也无法解释 429，因此本接口直接读同一批 gw:cr:* / gw:rpm2:* / gw:conc2:* 键。
//  2. Redis 不可用时自动降级到 usage_logs（账单口径），页面仍可用，并标明口径差异。
//  3. 所有查询都用登录会话推导的 tenant_id，不接受前端传参。
const userLimitsPlanSQL = `
	SELECT COALESCE(p.name,'未设置'), COALESCE(p.code,''),
	       COALESCE(p.monthly_token_limit,0)::bigint, COALESCE(p.rpm_limit,0)::bigint,
	       COALESCE(p.concurrency_limit,0)::bigint, COALESCE(p.daily_token_limit,0)::bigint,
	       COALESCE(p.price_per_month,0)::float8, COALESCE(p.currency,'CNY'),
	       COALESCE(s.status,'none')
	FROM subscriptions s
	LEFT JOIN plans p ON p.id = ` + billing.EffectivePlanIDExpr + `
	WHERE s.tenant_id = $1 AND s.status = 'active'
	LIMIT 1`

// $2=本计费周期起点，$3=今日零点，都用 Go 按网关本地时区算好再传入，
// 保证账单聚合与 Redis 的日期分区（YYYYMM / YYYYMMDD）落在同一天、同一月。
// 额度数值来自 plans（套餐是唯一真源），api_keys 只提供 Key 状态与账单聚合；
// 与 auth.go 鉴权读同一份数据，避免「页面显示还有额度、实际已 429」。
// 收敛成单把 Key 后正常只有一行，LIMIT 20 只保留历史兼容。
const userLimitsKeysSQL = `
	WITH plan_limits AS (
		SELECT p.rpm_limit, p.concurrency_limit, p.daily_token_limit
		FROM subscriptions s JOIN plans p ON p.id = ` + billing.EffectivePlanIDExpr + `
		WHERE s.tenant_id = $1 AND s.status = 'active'
		LIMIT 1
	)
	SELECT k.id::text, k.key_prefix, k.status, k.created_at::text,
	       COALESCE((SELECT rpm_limit FROM plan_limits), 0)::bigint,
	       COALESCE((SELECT concurrency_limit FROM plan_limits), 0)::bigint,
	       COALESCE((SELECT daily_token_limit FROM plan_limits), 0)::bigint,
	       COALESCE(SUM(u.credits) FILTER (WHERE u.created_at >= $2), 0)::float8 AS month_credits,
	       COALESCE(SUM(u.credits) FILTER (WHERE u.created_at >= $3), 0)::float8 AS today_credits,
	       COALESCE(SUM(u.prompt_tokens + u.completion_tokens) FILTER (WHERE u.created_at >= $3), 0)::float8 AS today_tokens,
	       COALESCE(COUNT(u.id) FILTER (WHERE u.created_at >= $2), 0)::bigint AS month_requests,
	       MAX(u.created_at)::text AS last_used_at
	FROM api_keys k
	LEFT JOIN usage_logs u ON u.api_key_id = k.id
	WHERE k.tenant_id = $1
	GROUP BY k.id, k.key_prefix, k.status, k.created_at
	ORDER BY k.created_at DESC
	LIMIT 20`

// 生效倍率与 routing.routesSQL 的 GREATEST 口径一致：没配价格的模型按
// max(配置兜底倍率, 价格表当前最大倍率) 预扣。用同一个值估算单次请求预扣，
// 才能解释「进度条没到 100% 却返回 429 daily_credits」。
// 与 routing.routesSQL / consoleapi.pricingFallbackMaxSQL 同口径：
// 兜底取三类倍率最大值，避免新的客户价倍率普遍低于旧口径时把兜底降下来。
const userLimitsMaxMultiplierSQL = `SELECT COALESCE(GREATEST(MAX(credit_multiplier)::float8,
       MAX(input_multiplier)::float8, MAX(output_multiplier)::float8), 0) FROM model_pricing`

// 余额只用于账单展示，不参与调用拦截；口径与 userUsageOverviewSQL 一致。
const userLimitsBalanceSQL = `
	SELECT COALESCE((SELECT SUM(amount)::float8 FROM billing_ledger
	    WHERE tenant_id = $1 AND entry_type IN ('recharge','refund','adjustment')), 0)
	     - COALESCE((SELECT SUM(` + userUsageCostExpr + `)::float8
	         FROM usage_logs u LEFT JOIN model_pricing mp ON mp.model = u.model_resolved
	         WHERE u.tenant_id = $1), 0)`

type userLimitsPlan struct {
	Name          string  `json:"name"`
	Code          string  `json:"code"`
	Status        string  `json:"status"`
	MonthlyLimit  float64 `json:"monthly_limit"`
	DailyLimit    float64 `json:"daily_limit"`
	RPMLimit      float64 `json:"rpm_limit"`
	Concurrency   float64 `json:"concurrency_limit"`
	PricePerMonth float64 `json:"price_per_month"`
	Currency      string  `json:"currency"`
}

type userLimitGauge struct {
	Limit     float64 `json:"limit"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
	UsedPct   float64 `json:"used_pct"`
	Exhausted bool    `json:"exhausted"`
	Unlimited bool    `json:"unlimited"`
}

type userLimitsDaily struct {
	LimitPerKey         bool    `json:"limit_per_key"`
	KeyLimit            float64 `json:"key_limit"`
	TotalUsed           float64 `json:"total_used"`
	ExhaustedKeys       int     `json:"exhausted_keys"`
	ActiveKeys          int     `json:"active_keys"`
	MaxKeyPct           float64 `json:"max_key_pct"`
	EffectiveMultiplier float64 `json:"effective_multiplier"`
	FallbackMultiplier  float64 `json:"fallback_multiplier"`
	PreholdMin          float64 `json:"prehold_min"`
	PreholdTypical      float64 `json:"prehold_typical"`
	BlockedKeys         int     `json:"blocked_keys"`
	MinRemaining        float64 `json:"min_remaining"`
	Note                string  `json:"note"`
}

// RPM / 并发是账户级瞬时值：同一账户所有 Key 共用一个上限与一个计数器，
// Used 是当前瞬时的账户合计，LimitNote 说明口径。
type userLimitsInstant struct {
	Limit     float64 `json:"limit"`
	Used      float64 `json:"used"`
	PerKey    bool    `json:"per_key"`
	LimitNote string  `json:"limit_note"`
}

type userLimitsKey struct {
	ID               string  `json:"id"`
	Prefix           string  `json:"key_prefix"`
	Status           string  `json:"status"`
	CreatedAt        string  `json:"created_at"`
	DailyLimit       float64 `json:"daily_limit"`
	DailyUsed        float64 `json:"daily_used"`
	DailyRemaining   float64 `json:"daily_remaining"`
	DailyPct         float64 `json:"daily_pct"`
	DailyExhausted   bool    `json:"daily_exhausted"`
	DailyBlocked     bool    `json:"daily_blocked"`
	DailyUnlimited   bool    `json:"daily_unlimited"`
	RPMLimit         float64 `json:"rpm_limit"`
	RPMUsed          float64 `json:"rpm_used"`
	ConcurrencyLimit float64 `json:"concurrency_limit"`
	ConcurrencyUsed  float64 `json:"concurrency_used"`
	MonthCredits     float64 `json:"month_credits"`
	TodayCredits     float64 `json:"today_credits"`
	MonthRequests    int64   `json:"month_requests"`
	LastUsedAt       *string `json:"last_used_at"`
}

type userLimitsResponse struct {
	HasTenant           bool              `json:"has_tenant"`
	ServerTime          string            `json:"server_time"`
	Timezone            string            `json:"timezone"`
	TimezoneOffsetHours int               `json:"timezone_offset_hours"`
	TimezoneLabel       string            `json:"timezone_label"`
	DailyResetAt        string            `json:"daily_reset_at"`
	DailyResetBeijing   string            `json:"daily_reset_beijing"`
	DailyResetInSeconds int64             `json:"daily_reset_in_seconds"`
	MonthlyResetAt      string            `json:"monthly_reset_at"`
	MonthlyResetBeijing string            `json:"monthly_reset_beijing"`
	BillingPeriodStart  string            `json:"billing_period_start"`
	Plan                userLimitsPlan    `json:"plan"`
	Source              string            `json:"source"`
	SourceNote          string            `json:"source_note"`
	Monthly             userLimitGauge    `json:"monthly"`
	Daily               userLimitsDaily   `json:"daily"`
	RPM                 userLimitsInstant `json:"rpm"`
	Concurrency         userLimitsInstant `json:"concurrency"`
	Balance             float64           `json:"balance"`
	Keys                []userLimitsKey   `json:"keys"`
	Diagnosis           []string          `json:"diagnosis"`
	Note                string            `json:"note"`
}

// diagnoseUserLimits 把「此刻为什么会 429」直接列出来。
// 四个维度都是账户级计数器，直接看账户汇总即可，不必逐把 Key 检查。
func diagnoseUserLimits(r userLimitsResponse) []string {
	out := []string{}
	if r.Monthly.Exhausted {
		out = append(out, "本计费周期点数已用尽：所有请求会返回 429，周期结束自动重置；想立刻继续用请升级套餐。")
	}
	if r.Daily.ExhaustedKeys > 0 {
		out = append(out, "账户当日点数已用尽：所有 API Key 的请求都会返回 429，每日零点自动恢复；想立刻继续用请升级套餐。")
	}
	// 进度条没满却照样 429：Lua 的放行条件是「已用 + 本次请求预扣 <= 上限」，
	// 不是「已用 < 上限」。剩余点数不够一次预扣时，页面看着还有额度，请求
	// 却在入口被拒。这是最常见的工单来源，必须单独诊断出来。
	if r.Daily.BlockedKeys > 0 {
		out = append(out, fmt.Sprintf(
			"账户当日剩余点数（%.0f 点）已不足以完成一次请求：网关放行条件是「已用 + 本次预扣 ≤ 上限」，预扣按（输入 token 估算 + 最多 %d 输出 token）× 当前扣点倍率 %.4f 估算，仅输出部分就需约 %.0f 点（最乐观也要 %.0f 点），输入还会叠加。所以进度条即使没到 100%% 也会返回 429 daily_credits。若该倍率明显高于 1（例如 8 或更高），说明有模型按真实上游模型名没匹配到价格行、走了兜底倍率，可用 `bash scripts/apply-pricing.sh --verify` 查看「未配价格的启用路由」。可等每日零点重置，或升级套餐提高账户额度。",
			r.Daily.MinRemaining, quota.PreEstimateOutputCap,
			r.Daily.EffectiveMultiplier, r.Daily.PreholdTypical, r.Daily.PreholdMin))
	}
	if r.RPM.Limit > 0 && r.RPM.Used >= r.RPM.Limit {
		out = append(out, "账户每分钟请求数（RPM）已达上限：60 秒滚动窗口后自动恢复，稍后重试即可。")
	}
	if r.Concurrency.Limit > 0 && r.Concurrency.Used >= r.Concurrency.Limit {
		out = append(out, "账户并发数已达上限：等正在处理的请求结束后自动恢复。")
	}
	return out
}

// newLimitGauge 统一处理「0 = 不限制」「超出上限」「百分比封顶」，
// 保证前端不会出现 >100% 或负剩余。exhausted 用 used >= limit 判定：
// Lua 是 used + 预扣 > limit 才放行，所以 used 到顶后下一次请求必然 429。
func newLimitGauge(used, limit float64) userLimitGauge {
	if limit <= 0 {
		return userLimitGauge{Used: used, Unlimited: true}
	}
	if used < 0 {
		used = 0
	}
	remaining := limit - used
	if remaining < 0 {
		remaining = 0
	}
	pct := math.Round(used/limit*1000) / 10
	if pct > 100 {
		pct = 100
	}
	return userLimitGauge{
		Limit: limit, Used: used, Remaining: remaining,
		UsedPct: pct, Exhausted: used >= limit,
	}
}

// estimationMultiplier 用今日已入账点数 / token 反算实际扣点倍率。
// 今日还没有成功入账的请求时回退到兜底倍率（保守估计）。
func estimationMultiplier(todayCredits, todayTokens, fallback float64) float64 {
	if todayTokens <= 0 || todayCredits <= 0 {
		return fallback
	}
	v := todayCredits / todayTokens
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return fallback
	}
	return v
}

// dailyKeyBlocked 判定「进度条没满但已经发不出请求」：网关按
// used + 本次预扣 > limit 拦截，所以剩余不足一次典型预扣时，即使 UsedPct
// 只有 90% 也会返回 429 daily_credits。账户已用尽由 ExhaustedKeys 单独报。
func dailyKeyBlocked(g userLimitGauge, preholdTypical float64) bool {
	return !g.Unlimited && !g.Exhausted && g.Remaining < preholdTypical
}

type userLimitsKeyRow struct {
	id, prefix, status, createdAt string
	rpm, conc, daily              int64
	monthCredits, todayCredits    float64
	todayTokens                   float64
	monthRequests                 int64
	lastUsedAt                    *string
}

// 四个维度的计数器都按 tenantID 分区：一个账户只有一份额度，
// 不再按 Key 拆成 N 份，也不再出现「多把 Key 上限不同」。
type limitCounters struct {
	month float64
	day   float64
	rpm   float64
	conc  float64
	ok    bool
}

func counterValue(c *redis.StringCmd) (float64, bool) {
	v, err := c.Int64()
	if err == redis.Nil {
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	if v < 0 {
		v = 0
	}
	return float64(v), true
}

func zcardValue(c *redis.IntCmd) (float64, bool) {
	v, err := c.Result()
	if err == redis.Nil {
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	if v < 0 {
		v = 0
	}
	return float64(v), true
}

// readLimitCounters 用一次 Pipeline 读取账户级的四个硬闸计数器。
// 日 / RPM / 并发与月点数一样按 tenantID 分区，与网关 Acquire/Settle 同源。
// 单个命令返回 redis.Nil（计数尚未产生）视为 0 且仍算成功；
// 只有连接级错误才让整批降级到账单口径。
func (a *API) readLimitCounters(ctx context.Context, tenantID string, now time.Time) limitCounters {
	out := limitCounters{}
	if a.rdb == nil {
		return out
	}
	// 月计数器 key 与网关硬闸共用 quota.CreditPeriod：存量订阅按自然月，
	// 新购 / 升级订阅按 period_start 锚点派生，升级后自动换 key、用量归零。
	anchor, _ := a.subscriptionPeriodStart(ctx, tenantID)
	monthKey, _, _ := quota.CreditPeriod(tenantID, anchor, now)
	pipe := a.rdb.Pipeline()
	monthCmd := pipe.Get(ctx, monthKey)
	dayCmd := pipe.Get(ctx, quota.CreditDayKey(tenantID, now))
	rpmCmd := pipe.Get(ctx, quota.RPMKey(tenantID))
	concCmd := pipe.ZCard(ctx, quota.ConcKey(tenantID))
	_, _ = pipe.Exec(ctx)

	var ok bool
	if out.month, ok = counterValue(monthCmd); !ok {
		return limitCounters{}
	}
	if out.day, ok = counterValue(dayCmd); !ok {
		return limitCounters{}
	}
	if out.rpm, ok = counterValue(rpmCmd); !ok {
		return limitCounters{}
	}
	if out.conc, ok = zcardValue(concCmd); !ok {
		return limitCounters{}
	}
	out.ok = true
	return out
}

func emptyUserLimits() userLimitsResponse {
	return userLimitsResponse{
		HasTenant: false,
		Plan:      userLimitsPlan{Status: "none", Name: "未购买", Currency: "CNY"},
		Monthly:   newLimitGauge(0, 0),
		Daily:     userLimitsDaily{LimitPerKey: false, Note: "购买套餐并支付成功后即可查看额度"},
		Keys:      []userLimitsKey{},
		Diagnosis: []string{},
	}
}

// userLimits 返回账户级月/日/RPM/并发四个维度，以及 Key 状态与限流诊断。
func (a *API) userLimits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	resp := emptyUserLimits()

	tenantID := a.tenantIDForUser(ctx, userIDFrom(r))
	if tenantID == "" {
		writeJSON(w, 200, resp)
		return
	}
	resp.HasTenant = true

	dayReset := quota.NextMidnight(now)
	anchor, _ := a.subscriptionPeriodStart(ctx, tenantID)
	_, periodStart, monthReset := quota.CreditPeriod(tenantID, anchor, now)
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	beijing := time.FixedZone("CST", 8*3600)
	_, offset := now.Zone()
	offsetHours := offset / 3600

	resp.ServerTime = now.Format(time.RFC3339)
	resp.Timezone = now.Location().String()
	resp.TimezoneOffsetHours = offsetHours
	resp.TimezoneLabel = fmt.Sprintf("服务器时区 %s（UTC%+d）", resp.Timezone, offsetHours)
	resp.DailyResetAt = dayReset.Format(time.RFC3339)
	resp.DailyResetBeijing = dayReset.In(beijing).Format("2006-01-02 15:04") + "（北京时间）"
	resp.DailyResetInSeconds = int64(dayReset.Sub(now).Seconds())
	if resp.DailyResetInSeconds < 0 {
		resp.DailyResetInSeconds = 0
	}
	resp.MonthlyResetAt = monthReset.Format(time.RFC3339)
	resp.MonthlyResetBeijing = monthReset.In(beijing).Format("2006-01-02 15:04") + "（北京时间）"
	resp.BillingPeriodStart = periodStart.Format(time.RFC3339)

	var planName, planCode, currency, status string
	var monthlyLimit, rpmLimit, concLimit, dailyLimit int64
	var price float64
	err := a.pg.QueryRow(ctx, userLimitsPlanSQL, tenantID).Scan(
		&planName, &planCode, &monthlyLimit, &rpmLimit, &concLimit,
		&dailyLimit, &price, &currency, &status)
	if err != nil && err != pgx.ErrNoRows {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err == pgx.ErrNoRows {
		planName, planCode, status, currency = "未设置", "", "none", "CNY"
	}
	resp.Plan = userLimitsPlan{
		Name: planName, Code: planCode, Status: status,
		MonthlyLimit: float64(monthlyLimit), DailyLimit: float64(dailyLimit),
		RPMLimit: float64(rpmLimit), Concurrency: float64(concLimit),
		PricePerMonth: price, Currency: currency,
	}

	rows, err := a.pg.Query(ctx, userLimitsKeysSQL, tenantID, periodStart, dayStart)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	keyRows := []userLimitsKeyRow{}
	for rows.Next() {
		var k userLimitsKeyRow
		if err := rows.Scan(&k.id, &k.prefix, &k.status, &k.createdAt,
			&k.rpm, &k.conc, &k.daily, &k.monthCredits, &k.todayCredits, &k.todayTokens,
			&k.monthRequests, &k.lastUsedAt); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		keyRows = append(keyRows, k)
	}
	if rows.Err() != nil {
		writeJSON(w, 500, map[string]string{"error": rows.Err().Error()})
		return
	}

	counters := a.readLimitCounters(ctx, tenantID, now)

	// 兜底倍率与 routing.routesSQL 的 GREATEST($2, MAX(credit_multiplier)) 同口径。
	var maxConfiguredMult float64
	if err := a.pg.QueryRow(ctx, userLimitsMaxMultiplierSQL).Scan(&maxConfiguredMult); err != nil {
		maxConfiguredMult = 0
	}
	fallbackMult := math.Max(a.cfg.PricingFallbackMultiplier, maxConfiguredMult)
	if math.IsNaN(fallbackMult) || math.IsInf(fallbackMult, 0) || fallbackMult <= 0 {
		// 极端降级（.env 配了非法值且价格表为空）也必须按默认兜底估算，
		// 不能用 1 倍：新口径下 1 倍会把预扣严重低估，漏报「剩余不足一次请求」。
		fallbackMult = config.DefaultPricingFallbackMultiplier
	}

	// 用「今日已入账点数 / 今日已入账 token」反算真实扣点倍率。
	// 兜底倍率在价格表导入后约为 170（= max(80, 全表最大倍率 170)），拿它估算
	// 预扣会把正常 10 倍模型误判成「剩余不足一次请求」。只有今日还没有成功
	// 入账的请求时才回退到兜底倍率（保守估计）。
	todayCredits, todayTokens := 0.0, 0.0
	for _, k := range keyRows {
		todayCredits += k.todayCredits
		todayTokens += k.todayTokens
	}
	effectiveMult := estimationMultiplier(todayCredits, todayTokens, fallbackMult)
	preholdMin := float64(quota.EstimateCredits(quota.PreEstimateOutputDefault, effectiveMult))
	preholdTypical := float64(quota.EstimateCredits(quota.PreEstimateOutputCap, effectiveMult))

	var balance float64
	_ = a.pg.QueryRow(ctx, userLimitsBalanceSQL, tenantID).Scan(&balance)
	resp.Balance = balance

	ledgerDayUsed := 0.0
	for _, k := range keyRows {
		ledgerDayUsed += k.todayCredits
	}

	// 月点数与 /usage（账单总览）、/my-plan、升级补差价共用
	// currentCycleCredits：同一周期、同一计数器，从根上避免
	// 「额度面板显示没用完、账单总览却显示 100%」两套数字打架。
	cycleUsed, cycleSource, _, _ := a.currentCycleCredits(ctx, tenantID, now)
	resp.Source = "redis"
	resp.SourceNote = "实时口径：已用点数直接读取网关限流计数器（含正在处理中的请求预扣）；请求是否放行还取决于本次请求的预扣量，详见下方 429 诊断。与「用量与账单」页的本计费周期点数同源。"
	if cycleSource != "redis" {
		resp.Source = "ledger"
		resp.SourceNote = "账单口径：限流计数器暂不可用，已用点数按当前计费周期内已入账的用量统计，可能比实时值略小。"
	}

	resp.Monthly = newLimitGauge(cycleUsed, float64(monthlyLimit))

	// 四个维度的额度数值全部来自 plans，计数器也按 tenantID 分区：
	// 一个账户只有一份额度，所有 Key 共享，不再出现「多把 Key 上限不同」。
	activeKeys := 0
	for _, k := range keyRows {
		if k.status == "active" {
			activeKeys++
		}
	}

	dayUsed := ledgerDayUsed
	if counters.ok {
		dayUsed = counters.day
	}
	dayGauge := newLimitGauge(dayUsed, float64(dailyLimit))
	dayBlocked := dailyKeyBlocked(dayGauge, preholdTypical)
	exhaustedKeys, blockedKeys := 0, 0
	if dayGauge.Exhausted {
		exhaustedKeys = 1
	} else if dayBlocked {
		blockedKeys = 1
	}

	resp.Daily = userLimitsDaily{
		LimitPerKey:         false,
		KeyLimit:            float64(dailyLimit),
		TotalUsed:           dayGauge.Used,
		ActiveKeys:          activeKeys,
		MaxKeyPct:           dayGauge.UsedPct,
		ExhaustedKeys:       exhaustedKeys,
		BlockedKeys:         blockedKeys,
		MinRemaining:        dayGauge.Remaining,
		EffectiveMultiplier: effectiveMult,
		FallbackMultiplier:  fallbackMult,
		PreholdMin:          preholdMin,
		PreholdTypical:      preholdTypical,
		Note:                "单日点数、RPM、并发都是账户级共用一份额度：同一账户下所有 API Key 共享，额度不会互相叠加，也不会各自不同。网关在请求入口先预扣本次请求点数，因此进度条未满但剩余不足一次请求时也会返回 429。",
	}

	rpmUsed, concUsed := 0.0, 0.0
	if counters.ok {
		rpmUsed, concUsed = counters.rpm, counters.conc
	}
	resp.Keys = make([]userLimitsKey, 0, len(keyRows))
	for _, k := range keyRows {
		// 计数器是账户级的：每把 Key 展示同一份账户用量，额度数值来自 plans。
		view := userLimitsKey{
			ID: k.id, Prefix: k.prefix, Status: k.status, CreatedAt: k.createdAt,
			DailyLimit: float64(k.daily), DailyUsed: dayGauge.Used,
			DailyRemaining: dayGauge.Remaining, DailyPct: dayGauge.UsedPct,
			DailyExhausted: dayGauge.Exhausted, DailyBlocked: dayBlocked, DailyUnlimited: dayGauge.Unlimited,
			RPMLimit: float64(k.rpm), RPMUsed: rpmUsed,
			ConcurrencyLimit: float64(k.conc), ConcurrencyUsed: concUsed,
			MonthCredits: k.monthCredits, TodayCredits: k.todayCredits,
			MonthRequests: k.monthRequests, LastUsedAt: k.lastUsedAt,
		}
		resp.Keys = append(resp.Keys, view)
	}
	resp.RPM.Limit = float64(rpmLimit)
	resp.RPM.Used = rpmUsed
	resp.RPM.PerKey = false
	resp.RPM.LimitNote = "RPM 是账户级瞬时值：同一账户所有 Key 共用同一上限，每分钟自动清零。"
	resp.Concurrency.Limit = float64(concLimit)
	resp.Concurrency.Used = concUsed
	resp.Concurrency.PerKey = false
	resp.Concurrency.LimitNote = "并发数是账户级瞬时值：同一账户所有 Key 共用同一上限，请求结束即释放。"
	resp.Diagnosis = diagnoseUserLimits(resp)
	resp.Note = fmt.Sprintf("点数 =（输入 + 输出 token）× 模型倍率；当前扣点倍率约 %.4f（漏配价格的模型按兜底倍率 %.4f 扣点），一次请求会先预扣至少 %.0f 点、典型约 %.0f 点（输入 token 另计），剩余不足即返回 429，按上方时间自动重置。账户余额只用于账单展示，不参与调用拦截。", effectiveMult, fallbackMult, preholdMin, preholdTypical)

	writeJSON(w, 200, resp)
}
