package userapi

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"aiporto/internal/quota"
	"github.com/redis/go-redis/v9"
)

// 额度页必须直接复用网关硬闸的 Redis key，否则展示的已用量会和 429 判定对不上。
// 四个维度现在都按 tenantID 分区：同一账户的多把 Key 共用一份额度。
func TestUserLimitsRedisKeysMatchQuota(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := time.Date(2026, 12, 5, 13, 49, 9, 0, loc)
	if got, want := quota.CreditDayKey("tenant-1", at), "gw:cr:day2:tenant-1:20261205"; got != want {
		t.Errorf("CreditDayKey = %q, want %q", got, want)
	}
	if got, want := quota.CreditMonthKey("tenant-1", at), "gw:cr:month:tenant-1:202612"; got != want {
		t.Errorf("CreditMonthKey = %q, want %q", got, want)
	}
	if got, want := quota.RPMKey("tenant-1"), "gw:rpm2:tenant-1"; got != want {
		t.Errorf("RPMKey = %q, want %q", got, want)
	}
	if got, want := quota.ConcKey("tenant-1"), "gw:conc2:tenant-1"; got != want {
		t.Errorf("ConcKey = %q, want %q", got, want)
	}
	// 日/月计数必须是不同的命名空间与不同的分区维度。
	if quota.CreditDayKeyPrefix == quota.CreditMonthKeyPrefix {
		t.Fatal("day and month counters must not share a key prefix")
	}
}

// 0 = 不限制是网关 Lua 的既有语义；用户端不能把它显示成「已用尽」或「0% 剩余」。
func TestNewLimitGauge(t *testing.T) {
	cases := []struct {
		name          string
		used, limit   float64
		wantPct       float64
		wantRemaining float64
		exhausted     bool
		unlimited     bool
	}{
		{"normal", 25, 100, 25, 75, false, false},
		{"exactly at limit", 100, 100, 100, 0, true, false},
		{"over limit clamps", 180, 100, 100, 0, true, false},
		{"unlimited", 9999, 0, 0, 0, false, true},
		{"negative used clamps", -10, 100, 0, 100, false, false},
		{"fractional pct rounds", 1, 3, 33.3, 2, false, false},
	}
	for _, tc := range cases {
		g := newLimitGauge(tc.used, tc.limit)
		if g.UsedPct != tc.wantPct || g.Remaining != tc.wantRemaining ||
			g.Exhausted != tc.exhausted || g.Unlimited != tc.unlimited {
			t.Errorf("%s: gauge = %+v, want pct=%v remaining=%v exhausted=%v unlimited=%v",
				tc.name, g, tc.wantPct, tc.wantRemaining, tc.exhausted, tc.unlimited)
		}
	}
}

// 所有额度查询都必须由登录会话推导租户，且不能依赖 admin 域的 cw- 令牌。
func TestUserLimitsQueriesHaveTenantFilter(t *testing.T) {
	for name, q := range map[string]string{
		"plan":    userLimitsPlanSQL,
		"keys":    userLimitsKeysSQL,
		"balance": userLimitsBalanceSQL,
	} {
		if !strings.Contains(q, "tenant_id = $1") {
			t.Errorf("%s query is missing mandatory tenant filter", name)
		}
		if strings.Contains(q, "cw-") {
			t.Errorf("%s query must not depend on cw- console token", name)
		}
	}
}

// 账单聚合的时间边界必须由 Go 传参（与 Redis 日期分区同一时区），
// 不能用数据库 now()/date_trunc：DB session 时区可能与网关容器不一致。
func TestUserLimitsKeysSQLUsesServerTimeBounds(t *testing.T) {
	q := userLimitsKeysSQL
	if !strings.Contains(q, "$2") || !strings.Contains(q, "$3") {
		t.Fatal("keys query must take period-start and day-start from the server")
	}
	if strings.Contains(q, "date_trunc") {
		t.Error("keys query must not use database-local date_trunc for quota windows")
	}
	// now() 只允许用于「降级预约是否到期」的判断（billing.EffectivePlanIDExpr），
	// 账单聚合窗口仍必须由 Go 传 $2/$3；剔除这一处后不应再有数据库本地时间。
	withoutPlanExpr := strings.ReplaceAll(q, "now() >= s.pending_effective_at", "")
	if strings.Contains(withoutPlanExpr, "now()") {
		t.Error("keys query must not use database-local now() for quota windows")
	}
	if !strings.Contains(q, "SUM(u.credits)") {
		t.Error("keys query must aggregate credits, not raw tokens")
	}
	if !strings.Contains(q, "today_tokens") {
		t.Error("keys query must aggregate today's tokens to derive the observed credit multiplier")
	}
}

// 重置点必须与 quota.Lua 的 EXPIREAT 一致：日重置早于月重置，且倒计时为正。
func TestUserLimitsResetWindows(t *testing.T) {
	for _, loc := range []*time.Location{time.UTC, time.FixedZone("CST", 8*3600)} {
		at := time.Date(2026, 12, 5, 13, 49, 9, 0, loc)
		day, month := quota.NextMidnight(at), quota.NextMonthStart(at)
		if !day.Before(month) {
			t.Errorf("%s: daily reset %s must be before monthly reset %s", loc, day, month)
		}
		if s := int64(day.Sub(at).Seconds()); s <= 0 || s > 86400 {
			t.Errorf("%s: daily countdown = %d, want (0, 86400]", loc, s)
		}
	}
}

// Redis 计数键尚未产生时返回 redis.Nil，必须按 0 处理且不能触发整页降级。
func TestCounterValueTreatsNilAsZero(t *testing.T) {
	ctx := context.Background()
	c := redis.NewStringCmd(ctx)
	c.SetErr(redis.Nil)
	if v, ok := counterValue(c); !ok || v != 0 {
		t.Errorf("redis.Nil should yield (0, true), got (%v, %v)", v, ok)
	}
	c2 := redis.NewStringCmd(ctx)
	c2.SetVal("-5")
	if v, ok := counterValue(c2); !ok || v != 0 {
		t.Errorf("negative counter must clamp to 0, got (%v, %v)", v, ok)
	}
	c3 := redis.NewStringCmd(ctx)
	c3.SetErr(context.DeadlineExceeded)
	if _, ok := counterValue(c3); ok {
		t.Error("connection-level error must force ledger fallback")
	}
}

// 前端依赖的字段必须稳定；漏字段会让「日额度已用尽」提示静默消失。
func TestUserLimitsResponseJSONFields(t *testing.T) {
	resp := userLimitsResponse{
		HasTenant: true, Source: "redis",
		Monthly: newLimitGauge(90, 100),
		Daily:   userLimitsDaily{LimitPerKey: false, ExhaustedKeys: 1},
		Keys:    []userLimitsKey{{ID: "k1", DailyExhausted: true}},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		`"has_tenant"`, `"server_time"`, `"timezone"`, `"daily_reset_at"`,
		`"daily_reset_beijing"`, `"monthly_reset_at"`, `"billing_period_start"`,
		`"source"`, `"monthly"`, `"remaining"`, `"exhausted"`, `"unlimited"`,
		`"daily"`, `"limit_per_key"`, `"exhausted_keys"`, `"rpm"`, `"concurrency"`,
		`"balance"`, `"keys"`, `"daily_used"`, `"daily_limit"`, `"rpm_used"`,
		`"concurrency_used"`, `"last_used_at"`, `"active_keys"`, `"max_key_pct"`,
		`"per_key"`, `"limit_note"`, `"diagnosis"`,
		`"effective_multiplier"`, `"fallback_multiplier"`, `"prehold_min"`, `"prehold_typical"`,
		`"blocked_keys"`, `"min_remaining"`, `"daily_blocked"`,
	} {
		if !strings.Contains(string(b), field) {
			t.Errorf("response JSON is missing %s", field)
		}
	}
}

// 套餐是唯一额度真源：SQL 必须从 plans 读四个维度，不能读 api_keys 的旧快照，
// 否则「多把 Key 上限不同」又会回来，且展示与鉴权口径不一致。
func TestUserLimitsKeysSQLUsesPlanLimits(t *testing.T) {
	q := userLimitsKeysSQL
	for _, col := range []string{"k.rpm_limit", "k.concurrency_limit", "k.daily_token_limit"} {
		if strings.Contains(q, col) {
			t.Errorf("keys query must not read %s (api_keys 开通快照已废弃)", col)
		}
	}
	for _, s := range []string{"plan_limits", "JOIN plans", "p.rpm_limit", "p.concurrency_limit", "p.daily_token_limit"} {
		if !strings.Contains(q, s) {
			t.Errorf("keys query must read plan limit %q", s)
		}
	}
}

// 生效倍率必须与 routing.routesSQL 的 GREATEST($2, MAX(...)) 同口径：
// 漏配价格的模型按兜底倍率扣点，额度页要用同一个值估算单次预扣。
func TestUserLimitsMaxMultiplierSQLMatchesRouting(t *testing.T) {
	q := userLimitsMaxMultiplierSQL
	for _, s := range []string{"MAX(credit_multiplier)", "COALESCE", "model_pricing"} {
		if !strings.Contains(q, s) {
			t.Errorf("max-multiplier query missing %q", s)
		}
	}
	b, err := os.ReadFile("../routing/routing.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "GREATEST($2::float8") ||
		!strings.Contains(string(b), "MAX(credit_multiplier)") {
		t.Error("routing fallback no longer uses GREATEST(config, MAX(credit_multiplier))")
	}
}

// 复现真实工单（当时默认兜底还是 20）：日额度 100,000 点、已用 90,540（91%），
// 一次请求仅输出部分就预扣 81,920 点，剩余 9,460 点根本不够 → 429 daily_credits。
func TestDiagnoseUserLimitsPreholdBlocksBeforeFullBar(t *testing.T) {
	mult := 20.0
	preholdMin := float64(quota.EstimateCredits(quota.PreEstimateOutputDefault, mult))
	preholdTypical := float64(quota.EstimateCredits(quota.PreEstimateOutputCap, mult))
	if preholdMin != 10240 || preholdTypical != 81920 {
		t.Fatalf("prehold = %.0f / %.0f, want 10240 / 81920", preholdMin, preholdTypical)
	}
	remaining := float64(100000 - 90540) // 9460
	if remaining >= preholdTypical {
		t.Fatal("fixture no longer reproduces a 429 with a 91% progress bar")
	}

	resp := userLimitsResponse{
		Monthly: newLimitGauge(96766, 1000000),
		Daily: userLimitsDaily{
			ActiveKeys: 1, ExhaustedKeys: 0, MaxKeyPct: 90.5,
			EffectiveMultiplier: mult, PreholdMin: preholdMin, PreholdTypical: preholdTypical,
			BlockedKeys: 1, MinRemaining: remaining,
		},
		Keys: []userLimitsKey{{ID: "k1", Status: "active", RPMLimit: 60, ConcurrencyLimit: 4}},
	}
	got := diagnoseUserLimits(resp)
	if len(got) != 1 {
		t.Fatalf("expected exactly one diagnosis, got %v", got)
	}
	for _, s := range []string{"daily_credits", "100%", "预扣", "81920", "9460", "兜底倍率"} {
		if !strings.Contains(got[0], s) {
			t.Errorf("diagnosis missing %q: %s", s, got[0])
		}
	}
}

// 预扣估算必须用「今日实际扣点倍率」，不能用兜底倍率：价格表导入后
// 生效兜底约为 170（= max(80, 全表最大倍率)），拿它估算仍会把正常 10 倍模型误判成「剩余不足一次请求」。
func TestEstimationMultiplier(t *testing.T) {
	cases := []struct {
		name                      string
		credits, tokens, fallback float64
		want                      float64
	}{
		{"baseline 1x", 4527, 4527, 20, 1},
		{"fallback 20x reproduced", 90540, 4527, 20, 20},
		{"sub-1x cheap model", 156.25, 10000, 20, 0.015625},
		{"no successful request today falls back", 0, 0, 20, 20},
		{"tokens only falls back", 0, 100, 20, 20},
		{"credits only falls back", 100, 0, 20, 20},
		{"NaN guard", math.NaN(), 100, 20, 20},
	}
	for _, tc := range cases {
		if got := estimationMultiplier(tc.credits, tc.tokens, tc.fallback); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: estimationMultiplier = %v, want %v", tc.name, got, tc.want)
		}
	}
	// 旧口径（1 元 = 10 万点）工单回归：1 倍观测值算出的典型预扣（4096）应远小于
	// 当时 20 倍兜底的 81920，这正是「不误报」的关键。数值为历史快照，不随新口径缩放。
	if p := quota.EstimateCredits(quota.PreEstimateOutputCap, 1); p != 4096 {
		t.Errorf("1x typical prehold = %d, want 4096", p)
	}
	if p := quota.EstimateCredits(quota.PreEstimateOutputCap, 20); p != 81920 {
		t.Errorf("20x typical prehold = %d, want 81920", p)
	}
}

func TestDailyKeyBlocked(t *testing.T) {
	cases := []struct {
		name    string
		gauge   userLimitGauge
		prehold float64
		want    bool
	}{
		{"91% but remaining 9460 < 81920", newLimitGauge(90540, 100000), 81920, true},
		{"healthy 10%", newLimitGauge(10000, 100000), 81920, false},
		{"exhausted is reported separately", newLimitGauge(100000, 100000), 81920, false},
		{"unlimited never blocked", newLimitGauge(999999, 0), 81920, false},
		{"remaining equals prehold: Lua uses >, still allowed", newLimitGauge(18080, 100000), 81920, false},
	}
	for _, tc := range cases {
		if got := dailyKeyBlocked(tc.gauge, tc.prehold); got != tc.want {
			t.Errorf("%s: blocked = %v, want %v (gauge %+v)", tc.name, got, tc.want, tc.gauge)
		}
	}
}

// 「日额度用完」必须能被明确诊断出来，这是用户端此前看不到的核心信息。
func TestDiagnoseUserLimits(t *testing.T) {
	base := userLimitsResponse{
		Monthly: newLimitGauge(10, 100),
		Daily:   userLimitsDaily{ActiveKeys: 2, LimitPerKey: false},
		Keys: []userLimitsKey{
			{ID: "k1", Prefix: "sk-wb-aaa", Status: "active", RPMLimit: 60, ConcurrencyLimit: 4},
		},
		Diagnosis: []string{},
	}
	if got := diagnoseUserLimits(base); len(got) != 0 {
		t.Fatalf("healthy state must have no diagnosis, got %v", got)
	}

	exhausted := base
	exhausted.Monthly = newLimitGauge(100, 100)
	exhausted.Daily.ExhaustedKeys = 1
	if got := diagnoseUserLimits(exhausted); len(got) != 2 ||
		!strings.Contains(got[0], "本计费周期点数已用尽") || !strings.Contains(got[1], "当日点数已用尽") {
		t.Errorf("monthly+daily exhaustion diagnosis = %v", got)
	}

	// RPM / 并发是账户级瞬时值，直接看账户汇总而不是逐把 Key。
	rpm := base
	rpm.RPM = userLimitsInstant{Limit: 60, Used: 60}
	if got := diagnoseUserLimits(rpm); len(got) != 1 || !strings.Contains(got[0], "RPM") {
		t.Errorf("rpm diagnosis = %v", got)
	}

	// 未到上限时不应报拦截原因。
	healthy := rpm
	healthy.RPM.Used = 59
	if got := diagnoseUserLimits(healthy); len(got) != 0 {
		t.Errorf("below RPM limit must have no diagnosis, got %v", got)
	}
}
