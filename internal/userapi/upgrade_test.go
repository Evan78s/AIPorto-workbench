package userapi

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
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

// 用户报障案例：¥49 档当前周期剩 31.1% → 抵扣 15.24 元，
// 升到 ¥150 档应补 150 − 15.24 = ¥134.76，而不是「档差 × 比例」的 ¥31.41。
func TestComputeUpgradeUserExample(t *testing.T) {
	from := testQuote("old", 49, 100_000_000)
	to := testQuote("new", 150, 300_000_000)
	m, err := computeUpgrade(from, to, 68_900_000)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if math.Abs(m.RemainingRatio-0.311) > 1e-9 {
		t.Errorf("remaining_ratio = %v, want 0.311", m.RemainingRatio)
	}
	if math.Abs(m.ResidualCredit-15.24) > 1e-9 {
		t.Errorf("residual_credit = %v, want 15.24", m.ResidualCredit)
	}
	if math.Abs(m.FullPrice-150) > 1e-9 {
		t.Errorf("full_price = %v, want 150", m.FullPrice)
	}
	if math.Abs(m.AmountDue-134.76) > 1e-9 {
		t.Errorf("amount_due = %v, want 134.76", m.AmountDue)
	}
	oldWay := roundMoney((to.Price - from.Price) * 0.311)
	if math.Abs(m.AmountDue-oldWay) < 1 {
		t.Errorf("仍按旧的「档差 × 比例」计价：%.2f，应为 %.2f", m.AmountDue, 134.76)
	}
}

// 公式两端：刚买未用 (r=1) 只补档差；用满 (r=0) 等于按新套餐全价重新买一个月。
// 后者正是新口径天然防套利的原因，不需要最低计费比例或折算护栏。
func TestComputeUpgradeFormulaEndpoints(t *testing.T) {
	starter, standard, pro := threeTiers(t)
	cases := []struct {
		name string
		from planQuote
		to   planQuote
		used int64
		want float64
	}{
		{"刚买未用 → 只补档差", starter, standard, 0, 250},
		{"用满 → 新套餐全价", starter, standard, 50_000_000, 300},
		{"跨级刚买未用 → 档差", starter, pro, 0, 950},
		{"跨级用满 → 新套餐全价", starter, pro, 50_000_000, 1000},
		{"标准→专业 已用30%", standard, pro, 90_000_000, 790}, // 1000 − 300×0.7
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := computeUpgrade(c.from, c.to, c.used)
			if err != nil {
				t.Fatalf("computeUpgrade: %v", err)
			}
			wantResidual := roundMoney(c.from.Price * m.RemainingRatio)
			if math.Abs(m.ResidualCredit-wantResidual) > 1e-9 {
				t.Errorf("residual_credit = %v, want %v", m.ResidualCredit, wantResidual)
			}
			wantAmount := roundMoney(c.to.Price - wantResidual)
			if math.Abs(m.AmountDue-wantAmount) > 1e-9 {
				t.Errorf("amount_due = %v, want %v", m.AmountDue, wantAmount)
			}
			if math.Abs(m.AmountDue-c.want) > 0.011 {
				t.Errorf("amount_due = %v, want %v", m.AmountDue, c.want)
			}
			if m.AmountDue <= 0 {
				t.Error("补差价必须为正，支付回调会因金额异常拒绝")
			}
		})
	}
}

// 旧套餐几乎用满时不再能用几毛钱永久升档：r→0 时补差价趋近全价。
func TestComputeUpgradeNoArbitrageWhenNearlyExhausted(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	m, err := computeUpgrade(starter, standard, 49_000_000)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if m.AmountDue < 290 {
		t.Errorf("已用 98%% 时补差价应接近新套餐全价 ¥300，got %.2f", m.AmountDue)
	}
}

func TestComputeUpgradeRejectsInvalidUpgrade(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	if _, err := computeUpgrade(standard, starter, 0); !errors.Is(err, ErrUpgradeNotHigher) {
		t.Errorf("降级应返回 ErrUpgradeNotHigher, got %v", err)
	}
	if _, err := computeUpgrade(starter, starter, 0); !errors.Is(err, ErrUpgradeNotHigher) {
		t.Errorf("同档应返回 ErrUpgradeNotHigher, got %v", err)
	}
	samePrice := standard
	samePrice.Price = starter.Price
	if _, err := computeUpgrade(starter, samePrice, 0); !errors.Is(err, ErrUpgradeNotHigher) {
		t.Errorf("价格未提高应拒绝, got %v", err)
	}
	bad := standard
	bad.Monthly = 0
	if _, err := computeUpgrade(starter, bad, 0); !errors.Is(err, ErrUpgradeBadLimits) {
		t.Errorf("额度<=0 应返回 ErrUpgradeBadLimits, got %v", err)
	}
	usd := standard
	usd.Currency = "USD"
	if _, err := computeUpgrade(starter, usd, 0); !errors.Is(err, ErrUpgradeCurrency) {
		t.Errorf("币种不一致应返回 ErrUpgradeCurrency, got %v", err)
	}
}

func TestComputeUpgradeClampsUsed(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	m, err := computeUpgrade(starter, standard, 999_000_000)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if m.RemainingRatio != 0 {
		t.Errorf("U 超过旧额度时 remaining_ratio 应 clamp 到 0, got %v", m.RemainingRatio)
	}
	if math.Abs(m.AmountDue-standard.Price) > 1e-9 {
		t.Errorf("r=0 时应按新套餐全价收费, got %v", m.AmountDue)
	}
	neg, err := computeUpgrade(starter, standard, -5)
	if err != nil {
		t.Fatalf("computeUpgrade: %v", err)
	}
	if neg.RemainingRatio != 1 {
		t.Errorf("负数 U 应 clamp 到 0, remaining_ratio=1, got %v", neg.RemainingRatio)
	}
	if math.Abs(neg.AmountDue-(standard.Price-starter.Price)) > 1e-9 {
		t.Errorf("r=1 时应只补档差, got %v", neg.AmountDue)
	}
}

// upgrade_meta 必须带新口径字段，且不再出现旧护栏字段，
// 避免支付回调或前端误读残留的 guard_offset。
func TestUpgradeMetaJSONFields(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	m, err := computeUpgrade(starter, standard, 20_000_000)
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
		"residual_credit", "full_price", "amount_due", "to_monthly", "original_key_note",
	} {
		if !strings.Contains(s, `"`+k+`"`) {
			t.Errorf("upgrade_meta 缺少字段 %q", k)
		}
	}
	for _, k := range []string{"guard_offset", "effective_ratio", "full_price_diff", "effective_month"} {
		if strings.Contains(s, `"`+k+`"`) {
			t.Errorf("upgrade_meta 仍残留已移除的护栏字段 %q", k)
		}
	}
}

func TestRoundMoney(t *testing.T) {
	cases := map[float64]float64{
		150.004: 150, 150.005: 150.01, 0.004: 0, 96.774: 96.77,
		249.999: 250, 1.005: 1.01, 15.239: 15.24,
	}
	for in, want := range cases {
		if got := roundMoney(in); math.Abs(got-want) > 1e-9 {
			t.Errorf("roundMoney(%v) = %v, want %v", in, got, want)
		}
	}
}

// 回归 quetaiyi999 工单：存量订阅挂在遗留套餐 pro-monthly 上，
// price_per_month=0、月点数 500000（旧口径），本周期已用 361096 点。
// 直接用 0 元算 → residual=0、实付=新套餐全价，用户看到的就是
// 「升级补差价的价格没有计算」。用最近一笔实付订单 ¥49 还原旧套餐
// 月费后，剩余 27.7808% 应抵扣 ¥13.61，升 ¥50 档实付 ¥36.39。
func TestComputeUpgradeWithLegacyPlanPaidPrice(t *testing.T) {
	from := planQuote{
		ID: "plan-8d8a324359bd119edf60fbc4fe859474", Code: "pro-monthly", Name: "专业版",
		Price: 0, Monthly: 500000, Daily: 20000, Currency: "CNY",
	}
	to := planQuote{
		ID: "0b6f6087-865d-4b5c-ba7a-3893ec271fed", Code: "starter", Name: "入门版",
		Price: 50, Monthly: 50_000_000, Daily: 2_000_000, Currency: "CNY",
	}
	used := int64(361096)

	broken, err := computeUpgrade(from, to, used)
	if err != nil {
		t.Fatalf("computeUpgrade(price=0): %v", err)
	}
	if broken.ResidualCredit != 0 || broken.AmountDue != 50 {
		t.Fatalf("旧套餐价格为 0 应复现「抵扣 0、实付全价」，got residual=%.2f due=%.2f",
			broken.ResidualCredit, broken.AmountDue)
	}

	// legacyPlanPaidPrice 从该用户最近一笔 paid 订单取到的实收金额（¥49）。
	from.Price = 49
	fixed, err := computeUpgrade(from, to, used)
	if err != nil {
		t.Fatalf("computeUpgrade(price=49): %v", err)
	}
	if math.Abs(fixed.RemainingRatio-0.277808) > 1e-6 {
		t.Errorf("remaining_ratio = %v, want 0.277808", fixed.RemainingRatio)
	}
	if math.Abs(fixed.ResidualCredit-13.61) > 1e-9 {
		t.Errorf("旧套餐剩余价值抵扣 = %.2f, want 13.61", fixed.ResidualCredit)
	}
	if math.Abs(fixed.AmountDue-36.39) > 1e-9 {
		t.Errorf("升 ¥50 档实付补差价 = %.2f, want 36.39", fixed.AmountDue)
	}
	if fixed.AmountDue <= 0 || fixed.AmountDue >= to.Price {
		t.Errorf("补差价应落在 (0, 新套餐全价) 之间，got %.2f", fixed.AmountDue)
	}
}
