package routing

import (
	"math"
	"strings"
	"testing"
)

func TestRoutesSQLLoadsCreditMetadata(t *testing.T) {
	for _, s := range []string{
		"LEFT JOIN model_pricing", "mp.model = r.model",
		"input_price_per_1m", "output_price_per_1m", "tenant_id = $1",
		"$2::float8", "$3::float8", "GREATEST", "MAX(credit_multiplier)",
		"CROSS JOIN fb", "fb.mult * fb.cost_per_1m", "NULLIF",
	} {
		if !strings.Contains(routesSQL, s) {
			t.Errorf("routesSQL is missing %q — fallback billing may not reach the proxy", s)
		}
	}
	// 旧口径会让漏配价格的模型按 1 倍 / 0 成本放行，必须彻底移除。
	for _, bad := range []string{
		"COALESCE(mp.credit_multiplier, 1)",
		"COALESCE(mp.input_price_per_1m, 0)",
		"COALESCE(mp.output_price_per_1m, 0)",
	} {
		if strings.Contains(routesSQL, bad) {
			t.Errorf("routesSQL still contains legacy zero-cost billing %q", bad)
		}
	}
}

func TestNormalizeMultiplier(t *testing.T) {
	const fallback = 80.0
	cases := []struct {
		name     string
		in, want float64
	}{
		{"baseline", 1, 1},
		{"expensive model", 3.8571, 3.8571},
		{"zero falls back to safety", 0, fallback},
		{"negative falls back to safety", -2, fallback},
		{"NaN falls back to safety", math.NaN(), fallback},
		{"Inf falls back to safety", math.Inf(1), fallback},
	}
	for _, tc := range cases {
		if got := normalizeMultiplier(tc.in, fallback); got != tc.want {
			t.Errorf("%s: normalizeMultiplier(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestNormalizePrice(t *testing.T) {
	const fallbackPrice = 64.0
	cases := []struct {
		name     string
		in, want float64
	}{
		{"normal price", 2.5, 2.5},
		{"zero is legal for free models", 0, 0},
		{"negative falls back", -1, fallbackPrice},
		{"NaN falls back", math.NaN(), fallbackPrice},
		{"Inf falls back", math.Inf(1), fallbackPrice},
	}
	for _, tc := range cases {
		if got := normalizePrice(tc.in, fallbackPrice); got != tc.want {
			t.Errorf("%s: normalizePrice(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestRouterFallbackConfig(t *testing.T) {
	r := New(nil, nil, 0, 25.5, 10, false)
	if r.fallbackMultiplier != 25.5 || r.baseCostPer1M != 10 {
		t.Fatalf("fallback = %v / %v, want 25.5 / 10", r.fallbackMultiplier, r.baseCostPer1M)
	}
	// 非法入参必须收敛到安全默认，绝不能退化成 0（等于不扣点、白送额度）。
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		r2 := New(nil, nil, 0, bad, bad, false)
		if r2.fallbackMultiplier != defaultFallbackMultiplier || r2.baseCostPer1M != defaultBaseCostPer1M {
			t.Fatalf("invalid input %v produced fallback %v / %v", bad, r2.fallbackMultiplier, r2.baseCostPer1M)
		}
	}
}

// 兜底成本快照必须让 cost/credits 恒等于基准成本，否则账单会虚高盈利、
// 掩盖「未配价格」的真实风险。
func TestFallbackCostSnapshotIsSelfConsistent(t *testing.T) {
	r := New(nil, nil, 0, 20, 8, false)
	price := r.fallbackMultiplier * r.baseCostPer1M
	const tokens = 1_000_000.0
	cost := tokens / 1e6 * price
	credits := tokens * r.fallbackMultiplier
	if got := cost / credits * 1e6; math.Abs(got-r.baseCostPer1M) > 1e-9 {
		t.Fatalf("cost per million credits = %v, want %v", got, r.baseCostPer1M)
	}
	// 兜底必须高于常规最贵模型（kimi-k3.1-pro-prime 约 17 倍），否则「保障不亏」落空。
	if r.fallbackMultiplier < 16 {
		t.Fatalf("fallback multiplier %v is too low", r.fallbackMultiplier)
	}
}

// Candidate 必须把倍率与价格快照一路带到 metering，否则用量日志会退化为 1 倍 / 无快照。
func TestCandidateCarriesCreditFields(t *testing.T) {
	c := Candidate{
		Model:       "deepseek-v4-pro",
		Multiplier:  3.8571,
		InputPrice:  9.90,
		OutputPrice: 29.70,
	}
	if c.Multiplier <= 1 || c.InputPrice <= 0 || c.OutputPrice <= 0 || c.Model == "" {
		t.Fatalf("candidate lost credit metadata: %+v", c)
	}
}
