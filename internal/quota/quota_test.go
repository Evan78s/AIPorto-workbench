package quota

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestEstimateCredits(t *testing.T) {
	cases := []struct {
		name   string
		tokens int
		mult   float64
		want   int
	}{
		{"baseline model", 1000, 1, 1000},
		{"pro model 3.8571x", 1000, 3.8571, 3858}, // ceil(3857.1)
		{"fraction always rounds up", 1, 1.0001, 2},
		{"zero tokens", 0, 5, 0},
		{"negative tokens", -5, 5, 0},
		{"zero multiplier falls back to 1", 100, 0, 100},
		{"negative multiplier falls back to 1", 100, -2, 100},
		{"NaN falls back to 1", 100, math.NaN(), 100},
		{"positive Inf falls back to 1", 100, math.Inf(1), 100},
		{"negative Inf falls back to 1", 100, math.Inf(-1), 100},
		{"huge multiplier saturates instead of overflowing", 1000, 1e300, int(^uint(0) >> 1)},
	}
	for _, tc := range cases {
		if got := EstimateCredits(tc.tokens, tc.mult); got != tc.want {
			t.Errorf("%s: EstimateCredits(%d, %v) = %d, want %d", tc.name, tc.tokens, tc.mult, got, tc.want)
		}
	}
}

func TestNextMonthStart(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		name string
		at   time.Time
		want time.Time
	}{
		{"mid month", time.Date(2026, 12, 3, 12, 0, 0, 0, loc), time.Date(2027, 1, 1, 0, 0, 0, 0, loc)},
		{"month end", time.Date(2026, 12, 31, 23, 59, 0, 0, loc), time.Date(2027, 1, 1, 0, 0, 0, 0, loc)},
		{"jan to feb", time.Date(2026, 1, 31, 8, 0, 0, 0, loc), time.Date(2026, 2, 1, 0, 0, 0, 0, loc)},
		{"leap year", time.Date(2028, 2, 20, 8, 0, 0, 0, loc), time.Date(2028, 3, 1, 0, 0, 0, 0, loc)},
	}
	for _, tc := range cases {
		if got := nextMonthStart(tc.at); got != tc.want.Unix() {
			t.Errorf("%s: nextMonthStart = %d (%s), want %d", tc.name, got,
				time.Unix(got, 0).In(loc).Format(time.RFC3339), tc.want.Unix())
		}
	}
	// 日重置点必须在同一天的次日零点，且早于月重置点（非月末时）。
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)
	if nextMidnight(at) >= nextMonthStart(at) {
		t.Fatal("daily reset must happen before monthly reset")
	}
}

// 守护测试：月度点数必须是真正的硬闸，且失败路径要把日点数预扣回滚。
func TestCreditLuaHasMonthlyHardGate(t *testing.T) {
	for _, s := range []string{
		"monthKey", "monthLimit", "monthReset", "monthly_credits",
		"EXPIREAT", "DECRBY', dayKey, estCredits", "daily_credits",
	} {
		if !strings.Contains(acquireLua, s) {
			t.Errorf("acquireLua is missing %q — monthly credit gate may be broken", s)
		}
	}
	for _, s := range []string{"monthKey", "monthReset", "actCredits", "INCRBY', monthKey"} {
		if !strings.Contains(settleLua, s) {
			t.Errorf("settleLua is missing %q — credit settlement may be broken", s)
		}
	}
	// 键名必须与旧版 token 计数区分，否则升级瞬间会混算两种口径。
	if !strings.HasPrefix(creditDayKeyPrefix, "gw:cr:") || !strings.HasPrefix(creditMonthKeyPrefix, "gw:cr:") {
		t.Fatalf("credit keys must not reuse the legacy gw:tok:* namespace: %q / %q",
			creditDayKeyPrefix, creditMonthKeyPrefix)
	}
}
