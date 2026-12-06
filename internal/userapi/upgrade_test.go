package userapi

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func testQuote(code string, price float64, monthly int64) planQuote {
	return planQuote{
		ID: "id-" + code, Code: code, Name: "套餐" + code,
		Price: price, Monthly: monthly, RPM: 60, Conc: 4,
		Daily: 10_000_000, Currency: "CNY",
	}
}

// 生产真实三档：入门 5000万点 ¥50、标准 3亿点 ¥300、专业 10亿点 ¥1000。
func threeTiers(t *testing.T) (starter, standard, pro planQuote) {
	t.Helper()
	return testQuote("starter", 50, 50_000_000),
		testQuote("standard", 300, 300_000_000),
		testQuote("pro", 1000, 1_000_000_000)
}

func TestComputeUpgradeRemainingRatioAndAmount(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, time.FixedZone("CST", 8*3600))

	// 入门版本月已用 2000 万点（40%），剩余比例 0.6。
	m, err := computeUpgrade(starter, standard, 20_000_000, 0, now)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if math.Abs(m.RemainingRatio-0.6) > 1e-9 {
		t.Errorf("remaining_ratio = %v, want 0.6", m.RemainingRatio)
	}
	if math.Abs(m.FullPriceDiff-250) > 1e-9 {
		t.Errorf("full_price_diff = %v, want 250", m.FullPriceDiff)
	}
	// 补差价 = 250 × 0.6 = 150
	if math.Abs(m.AmountDue-150) > 1e-9 {
		t.Errorf("amount_due = %v, want 150", m.AmountDue)
	}
	if m.EffectiveMonth != "202612" {
		t.Errorf("effective_month = %q, want 202612", m.EffectiveMonth)
	}
	if m.GuardOffset <= 0 {
		t.Errorf("guard_offset should be positive, got %d", m.GuardOffset)
	}
}

// 护栏等式：升级后进度条百分比必须等于升级前，且本月可用 = eff × L_new。
// 这是「进度条没满却 429」不再被升级动作触发的核心不变量。
func TestComputeUpgradeGuardEquation(t *testing.T) {
	starter, standard, pro := threeTiers(t)
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	cases := []struct {
		name string
		from planQuote
		to   planQuote
		used int64
		minR float64
	}{
		{"入门→标准 已用40%", starter, standard, 20_000_000, 0},
		{"入门→标准 已用98%", starter, standard, 49_000_000, 0},
		{"标准→专业 已用30%", standard, pro, 90_000_000, 0},
		{"入门→专业 跨级 已用50%", starter, pro, 25_000_000, 0},
		{"入门→标准 已用98% 带下限0.1", starter, standard, 49_000_000, 0.1},
		{"入门→标准 未使用", starter, standard, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := computeUpgrade(c.from, c.to, c.used, c.minR, now)
			if err != nil {
				t.Fatalf("computeUpgrade: %v", err)
			}
			beforePct := float64(c.used) / float64(c.from.Monthly)
			afterUsed := float64(c.used + m.GuardOffset)
			afterPct := afterUsed / float64(c.to.Monthly)
			// 无计费下限 (eff=r) 时进度条与升级前严格一致；设了下限时
			// eff>r，用户多付钱多拿额度，进度条只会更宽松，绝不能更满。
			wantAfterPct := 1 - m.EffectiveRatio
			if math.Abs(afterPct-wantAfterPct) > 1e-6 {
				t.Errorf("进度条不等于 1-eff：%.6f, want %.6f (eff=%v, guard=%d)",
					afterPct, wantAfterPct, m.EffectiveRatio, m.GuardOffset)
			}
			if afterPct > beforePct+1e-6 {
				t.Errorf("升级后进度条比升级前更满：%.6f → %.6f", beforePct, afterPct)
			}
			if c.minR == 0 && math.Abs(beforePct-afterPct) > 1e-6 {
				t.Errorf("无下限时应严格连续：升级前 %.6f → 升级后 %.6f", beforePct, afterPct)
			}
			available := float64(c.to.Monthly) - afterUsed
			wantAvailable := m.EffectiveRatio * float64(c.to.Monthly)
			if math.Abs(available-wantAvailable) > 2 {
				t.Errorf("本月可用 = %.0f, want %.0f (eff=%v)",
					available, wantAvailable, m.EffectiveRatio)
			}
			// 付 eff 比例差价：amountDue ≈ fullDiff × eff，精确到分。
			wantAmount := roundMoney(m.FullPriceDiff * m.EffectiveRatio)
			if math.Abs(m.AmountDue-wantAmount) > 0.011 {
				t.Errorf("amount_due = %v, want %v", m.AmountDue, wantAmount)
			}
		})
	}
}

// 用户示例：把旧套餐几乎用满再升级，护栏必须让「花小钱拿满额度」不成立。
func TestComputeUpgradeNoArbitrageWhenNearlyExhausted(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	m, err := computeUpgrade(starter, standard, 49_000_000, 0, now)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if m.AmountDue > 10 {
		t.Errorf("已用98%%时补差价应很低，got %v", m.AmountDue)
	}
	// 不设护栏时本月可用会是 3亿-4900万=2.51亿；护栏后必须 ≈ r×L_new = 0.02×3亿=600万。
	available := float64(standard.Monthly - (49_000_000 + m.GuardOffset))
	if available > 10_000_000 {
		t.Errorf("护栏失效：花 %.2f 元却拿到 %.0f 点可用额度", m.AmountDue, available)
	}
}

// 付全额差价（已用=0 或 minRatio=1）时不注入护栏，用户拿完整新套餐额度。
func TestComputeUpgradeFullDiffNoGuard(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	m, err := computeUpgrade(starter, standard, 0, 0, now)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if m.GuardOffset != 0 {
		t.Errorf("U=0 时 guard_offset 应为 0, got %d", m.GuardOffset)
	}
	if math.Abs(m.AmountDue-250) > 1e-9 {
		t.Errorf("U=0 时应付全额档差 250, got %v", m.AmountDue)
	}
	m2, err := computeUpgrade(starter, standard, 49_000_000, 1, now)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if m2.GuardOffset != 0 {
		t.Errorf("minRatio=1 时 guard_offset 应为 0, got %d", m2.GuardOffset)
	}
	if math.Abs(m2.AmountDue-250) > 1e-9 {
		t.Errorf("minRatio=1 时应付全额档差 250, got %v", m2.AmountDue)
	}
}

func TestComputeUpgradeRejectsInvalidUpgrade(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	now := time.Now()
	if _, err := computeUpgrade(standard, starter, 0, 0, now); !errors.Is(err, ErrUpgradeNotHigher) {
		t.Errorf("降级应返回 ErrUpgradeNotHigher, got %v", err)
	}
	if _, err := computeUpgrade(starter, starter, 0, 0, now); !errors.Is(err, ErrUpgradeNotHigher) {
		t.Errorf("同档应返回 ErrUpgradeNotHigher, got %v", err)
	}
	samePrice := standard
	samePrice.Price = starter.Price
	if _, err := computeUpgrade(starter, samePrice, 0, 0, now); !errors.Is(err, ErrUpgradeNotHigher) {
		t.Errorf("价格未提高应拒绝, got %v", err)
	}
	bad := standard
	bad.Monthly = 0
	if _, err := computeUpgrade(starter, bad, 0, 0, now); !errors.Is(err, ErrUpgradeBadLimits) {
		t.Errorf("额度<=0 应返回 ErrUpgradeBadLimits, got %v", err)
	}
	usd := standard
	usd.Currency = "USD"
	if _, err := computeUpgrade(starter, usd, 0, 0, now); !errors.Is(err, ErrUpgradeCurrency) {
		t.Errorf("币种不一致应返回 ErrUpgradeCurrency, got %v", err)
	}
}

func TestComputeUpgradeClampsUsed(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	now := time.Now()
	m, err := computeUpgrade(starter, standard, 999_000_000, 0, now)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if m.RemainingRatio != 0 {
		t.Errorf("U 超过旧额度时 remaining_ratio 应 clamp 到 0, got %v", m.RemainingRatio)
	}
	if m.AmountDue != 0 {
		t.Errorf("r=0 时补差价应为 0, got %v", m.AmountDue)
	}
	neg, err := computeUpgrade(starter, standard, -5, 0, now)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if neg.RemainingRatio != 1 {
		t.Errorf("负数 U 应 clamp 到 0, remaining_ratio=1, got %v", neg.RemainingRatio)
	}
}

func TestGuardAppliesOnlySameMonth(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	dec := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	m, _ := computeUpgrade(starter, standard, 20_000_000, 0, dec)
	if !guardApplies(m, dec) {
		t.Error("同月应注入护栏")
	}
	jan := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	if guardApplies(m, jan) {
		t.Error("跨月不应注入护栏")
	}
	// guard=0 的订单任何月份都不注入。
	zero, _ := computeUpgrade(starter, standard, 0, 0, dec)
	if guardApplies(zero, dec) {
		t.Error("guard_offset=0 时不应注入")
	}
}

func TestUpgradeMetaJSONFields(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	m, err := computeUpgrade(starter, standard, 20_000_000, 0, time.Now())
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, k := range []string{
		"from_plan_id", "to_plan_id", "used_credits", "remaining_ratio",
		"effective_ratio", "amount_due", "guard_offset", "effective_month",
		"to_monthly", "original_key_note",
	} {
		if !strings.Contains(s, `"`+k+`"`) {
			t.Errorf("upgrade_meta 缺少字段 %q", k)
		}
	}
}

func TestRoundMoney(t *testing.T) {
	cases := map[float64]float64{
		150.004: 150, 150.005: 150.01, 0.004: 0, 96.774: 96.77,
		249.999: 250, 1.005: 1.01,
	}
	for in, want := range cases {
		if got := roundMoney(in); math.Abs(got-want) > 1e-9 {
			t.Errorf("roundMoney(%v) = %v, want %v", in, got, want)
		}
	}
}
