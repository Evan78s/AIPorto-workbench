package userapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"aiporto/internal/quota"
	"github.com/redis/go-redis/v9"
)

// 额度页必须直接复用网关硬闸的 Redis key，否则展示的已用量会和 429 判定对不上。
func TestUserLimitsRedisKeysMatchQuota(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := time.Date(2026, 12, 5, 13, 49, 9, 0, loc)
	if got, want := quota.CreditDayKey("key-1", at), "gw:cr:day:key-1:20261205"; got != want {
		t.Errorf("CreditDayKey = %q, want %q", got, want)
	}
	if got, want := quota.CreditMonthKey("tenant-1", at), "gw:cr:month:tenant-1:202612"; got != want {
		t.Errorf("CreditMonthKey = %q, want %q", got, want)
	}
	if got, want := quota.RPMKey("key-1"), "gw:rpm:key-1"; got != want {
		t.Errorf("RPMKey = %q, want %q", got, want)
	}
	if got, want := quota.ConcKey("key-1"), "gw:conc:key-1"; got != want {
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
	if strings.Contains(q, "date_trunc") || strings.Contains(q, "now()") {
		t.Error("keys query must not use database-local now()/date_trunc for quota windows")
	}
	if !strings.Contains(q, "SUM(u.credits)") {
		t.Error("keys query must aggregate credits, not raw tokens")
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
		Daily:   userLimitsDaily{LimitPerKey: true, ExhaustedKeys: 1},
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
	} {
		if !strings.Contains(string(b), field) {
			t.Errorf("response JSON is missing %s", field)
		}
	}
}

// 逐把 Key 的额度才是硬闸口径：SQL 必须读 api_keys，不能读 plans 的模板值。
func TestUserLimitsKeysSQLUsesKeyLevelLimits(t *testing.T) {
	q := userLimitsKeysSQL
	for _, col := range []string{"k.rpm_limit", "k.concurrency_limit", "k.daily_token_limit"} {
		if !strings.Contains(q, col) {
			t.Errorf("keys query must read %s (the actual hard-gate value)", col)
		}
	}
	if strings.Contains(q, "p.rpm_limit") || strings.Contains(q, "JOIN plans") {
		t.Error("keys query must not read plan template limits as the effective value")
	}
}

// 「日额度用完」必须能被明确诊断出来，这是用户端此前看不到的核心信息。
func TestDiagnoseUserLimits(t *testing.T) {
	base := userLimitsResponse{
		Monthly: newLimitGauge(10, 100),
		Daily:   userLimitsDaily{ActiveKeys: 2, LimitPerKey: true},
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
		!strings.Contains(got[0], "本月点数已用尽") || !strings.Contains(got[1], "当日点数已用尽") {
		t.Errorf("monthly+daily exhaustion diagnosis = %v", got)
	}

	rpm := base
	rpm.Keys = []userLimitsKey{{ID: "k1", Status: "active", RPMLimit: 60, RPMUsed: 60, ConcurrencyLimit: 4}}
	if got := diagnoseUserLimits(rpm); len(got) != 1 || !strings.Contains(got[0], "RPM") {
		t.Errorf("rpm diagnosis = %v", got)
	}

	// 已停用的 Key 即使计数器到顶也不该报拦截原因。
	disabled := rpm
	disabled.Keys = []userLimitsKey{{ID: "k1", Status: "revoked", RPMLimit: 60, RPMUsed: 60}}
	if got := diagnoseUserLimits(disabled); len(got) != 0 {
		t.Errorf("revoked key must be ignored, got %v", got)
	}
}
