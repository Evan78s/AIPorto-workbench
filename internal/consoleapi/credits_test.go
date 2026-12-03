package consoleapi

import (
	"math"
	"strings"
	"testing"
)

// 建议倍率必须与 PRICING-CONFIG.csv 的 m_B 列逐行一致（W/8 口径），
// 这样「一键采用全部建议倍率」才是安全的，而不是把额度算亏。
func TestSuggestedMultiplier(t *testing.T) {
	const baseCost = 8.0
	const fallback = 20.0
	cases := []struct {
		name    string
		in, out float64
		want    float64
	}{
		{"deepseek-flash 基准", 2.00, 8.00, 1.0000},
		{"deepseek-v4-pro", 12.00, 27.00, 3.3750},
		{"qwen-plus 输出主导", 4.80, 64.00, 8.0000},
		{"qwen3.8-flash 低价模型", 0.80, 2.70, 0.3375},
		{"glm-5.3 缓存创建主导", 8.00, 28.00, 3.5000},
		{"kimi-k3.1-pro 就高值", 13.00, 68.00, 8.5000},
		{"qwen-deep-research 最贵", 54.00, 163.00, 20.3750},
		{"空价格退回兜底", 0, 0, fallback},
		{"负价格退回兜底", -1, 5, fallback},
	}
	for _, tc := range cases {
		if got := suggestedMultiplier(tc.in, tc.out, baseCost, fallback); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: suggestedMultiplier(%v,%v,%v,%v) = %v, want %v",
				tc.name, tc.in, tc.out, baseCost, fallback, got, tc.want)
		}
	}
	// 基准 / 兜底非法时仍返回安全倍率，绝不产出 0 或负倍率。
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if got := suggestedMultiplier(9.9, 29.7, bad, fallback); got != fallback {
			t.Errorf("bad baseCost %v should fall back, got %v", bad, got)
		}
		if got := suggestedMultiplier(0, 0, baseCost, bad); got != 20 {
			t.Errorf("bad fallback %v with empty price should yield 20, got %v", bad, got)
		}
	}
}

// 聚合查询必须返回点数，且继续带租户过滤；否则运营看板会退回旧 token 口径。
func TestConsoleAggQueriesIncludeCredits(t *testing.T) {
	for name, q := range map[string]string{
		"by_model": consoleByModelSQL,
		"daily":    consoleDailySQL,
	} {
		if !strings.Contains(q, "SUM(credits)") {
			t.Errorf("%s query does not aggregate credits", name)
		}
		if !strings.Contains(q, "tenant_id = $1") {
			t.Errorf("%s query is missing tenant filter", name)
		}
	}
	if !strings.Contains(consoleMonthCreditsSQL, "SUM(credits)") ||
		!strings.Contains(consoleMonthCreditsSQL, "tenant_id = $1") {
		t.Error("console overview must aggregate credits with a tenant filter")
	}
}

// 生效兜底 = max(配置下限, 价格表最贵模型)：上架更贵模型时自动抬升，运营可核对。
func TestEffectiveFallbackMultiplier(t *testing.T) {
	cases := []struct {
		name                            string
		configured, maxConfigured, want float64
	}{
		{"空价格表用配置下限", 20, 0, 20},
		{"自动抬到全表最贵", 20, 25.5, 25.5},
		{"配置本身更高", 30, 25.5, 30},
		{"配置非法回默认", 0, 0, 20},
		{"配置 NaN 回默认", math.NaN(), 12, 20},
		{"MAX 非法忽略", 20, math.NaN(), 20},
	}
	for _, tc := range cases {
		if got := effectiveFallbackMultiplier(tc.configured, tc.maxConfigured); got != tc.want {
			t.Errorf("%s: = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// 后台提交的 0 / 负 / 非有限倍率必须收敛到兜底，绝不静默变成 1 倍。
func TestNormalizeRequestedMultiplier(t *testing.T) {
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := normalizeRequestedMultiplier(bad, 20); got != 20 {
			t.Errorf("invalid multiplier %v = %v, want fallback 20", bad, got)
		}
	}
	for _, good := range []float64{1, 0.0001, 3.375, 100} {
		if got := normalizeRequestedMultiplier(good, 20); got != good {
			t.Errorf("valid multiplier %v was rewritten to %v", good, got)
		}
	}
	if got := normalizeRequestedMultiplier(0, 0); got != 20 {
		t.Errorf("zero Config should still yield 20, got %v", got)
	}
}

func TestPricingFallbackSQL(t *testing.T) {
	for _, s := range []string{"MAX(credit_multiplier)", "COALESCE", "model_pricing"} {
		if !strings.Contains(pricingFallbackMaxSQL, s) {
			t.Errorf("pricingFallbackMaxSQL is missing %q", s)
		}
	}
}
