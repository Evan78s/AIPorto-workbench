package quota

import (
	"math"
	"os"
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
		if got := NextMonthStart(tc.at).Unix(); got != tc.want.Unix() {
			t.Errorf("%s: NextMonthStart = %d (%s), want %d", tc.name, got,
				time.Unix(got, 0).In(loc).Format(time.RFC3339), tc.want.Unix())
		}
	}
	// 日重置点必须在同一天的次日零点，且早于月重置点（非月末时）。
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)
	if nextMidnight(at) >= NextMonthStart(at).Unix() {
		t.Fatal("daily reset must happen before monthly reset")
	}
}

// 预扣估算口径必须单点定义：proxy 只能引用 quota 的常量，否则额度页
// 算出的「一次请求预扣」会和网关 Lua 里的 estCredits 漂移，429 又解释不清。
func TestPreEstimateConstantsAreSingleSourced(t *testing.T) {
	if PreEstimateOutputDefault != 512 || PreEstimateOutputCap != 4096 {
		t.Fatalf("pre-estimate constants changed: %d / %d", PreEstimateOutputDefault, PreEstimateOutputCap)
	}
	b, err := os.ReadFile("../proxy/proxy.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, s := range []string{"quota.PreEstimateOutputDefault", "quota.PreEstimateOutputCap"} {
		if !strings.Contains(src, s) {
			t.Errorf("proxy.go must reference %s instead of a hardcoded number", s)
		}
	}
	if strings.Contains(src, "out := 512") || strings.Contains(src, "out = 4096") {
		t.Error("proxy.go still has hardcoded pre-estimate numbers")
	}
}

// 故障转移时预扣用的是首个候选的倍率，实际命中的是另一个；结算必须
// 只把「当初预扣量」退回，最终计数器应等于实际用量 × 实际倍率。
func TestSettleCreditsKeepsMultipliersSeparate(t *testing.T) {
	estimate, actual := 5000, 800
	holdMult, actualMult := 1.0, 3.375
	hold, act := settleCredits(estimate, actual, holdMult, actualMult)
	if hold != 5000 {
		t.Errorf("hold credits = %d, want 5000 (first candidate's multiplier)", hold)
	}
	if act != 2700 {
		t.Errorf("actual credits = %d, want 2700 (ceil(800 * 3.375))", act)
	}
	// Lua 的 delta = act - est，计数器最终 = est + delta = act。
	if final := hold + (act - hold); final != act {
		t.Errorf("counter after settle = %d, want %d", final, act)
	}
	// 反例：误把实际倍率套到预扣上，计数器会被多退到 0（等于白用）。
	wrongHold, _ := settleCredits(estimate, actual, actualMult, actualMult)
	if wrongFinal := hold + (act - wrongHold); wrongFinal == act {
		t.Error("using one shared multiplier must not produce the same settled value")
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

// 额度归属：四个维度都按租户分区，不再按 Key 拆成 N 份。
// 前缀换成带 2 的命名空间，避免切换瞬间与旧的按 Key 计数器混读。
func TestCountersAreTenantScoped(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := time.Date(2026, 12, 5, 13, 49, 9, 0, loc)
	if got, want := CreditDayKey("tenant-9", at), "gw:cr:day2:tenant-9:20261205"; got != want {
		t.Errorf("CreditDayKey = %q, want %q", got, want)
	}
	if got, want := RPMKey("tenant-9"), "gw:rpm2:tenant-9"; got != want {
		t.Errorf("RPMKey = %q, want %q", got, want)
	}
	if got, want := ConcKey("tenant-9"), "gw:conc2:tenant-9"; got != want {
		t.Errorf("ConcKey = %q, want %q", got, want)
	}
	for name, prefix := range map[string]string{
		"day": CreditDayKeyPrefix, "rpm": RPMKeyPrefix, "conc": ConcKeyPrefix,
	} {
		if prefix == "gw:cr:day:" || prefix == "gw:rpm:" || prefix == "gw:conc:" {
			t.Errorf("%s counter still uses the legacy per-key namespace %q", name, prefix)
		}
	}
	// Acquire / Settle 必须传 TenantID，不能再用 KeyID 分区。
	b, err := os.ReadFile("quota.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, s := range []string{"RPMKey(id.TenantID)", "ConcKey(id.TenantID)", "CreditDayKey(id.TenantID, now)"} {
		if !strings.Contains(src, s) {
			t.Errorf("Acquire/Settle must use %s", s)
		}
	}
	for _, s := range []string{"RPMKey(id.KeyID)", "ConcKey(id.KeyID)", "CreditDayKey(id.KeyID"} {
		if strings.Contains(src, s) {
			t.Errorf("Acquire/Settle still partitions by key: %s", s)
		}
	}
}

// 分开计费：输入 / 输出各乘自己的倍率，且必须向上取整。
// 用 deepseek-flash 官方价 2/8、k=0.9 的客户价 1.8/7.2 做回归。
func TestEstimateCreditsSplit(t *testing.T) {
	cases := []struct {
		name      string
		in, out   int
		mIn, mOut float64
		want      int
	}{
		{"8:2 典型 Agent 请求", 800000, 200000, 1.8, 7.2, 2880000},
		{"纯输入", 100, 0, 1.8, 7.2, 180},
		{"纯输出", 0, 100, 1.8, 7.2, 720},
		{"小数向上取整", 1, 1, 1.8001, 7.2001, 10},
		{"零用量", 0, 0, 1.8, 7.2, 0},
		{"负数用量按 0", -10, -10, 1.8, 7.2, 0},
		{"非法倍率收敛到 1", 10, 10, 0, math.NaN(), 20},
		{"极大倍率封顶", 1000, 1000, 1e300, 1e300, int(^uint(0) >> 1)},
	}
	for _, tc := range cases {
		if got := EstimateCreditsSplit(tc.in, tc.out, tc.mIn, tc.mOut); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
	// 与旧单倍率对比：同一请求旧 m=10 扣 1000 万点，新口径只扣 288 万点。
	legacy := EstimateCredits(1000000, 10)
	split := EstimateCreditsSplit(800000, 200000, 1.8, 7.2)
	if legacy != 10000000 || split != 2880000 || split >= legacy {
		t.Errorf("分开计费应显著低于旧口径：legacy=%d split=%d", legacy, split)
	}
}
