package consoleapi

import (
	"math"
	"strings"
	"testing"
)

// README 里给出的 DeepSeek +10% 参考值必须能被这段代码原样算出来。
func TestSuggestedMultiplier(t *testing.T) {
	base := blendPrice(2.20, 8.80) // deepseek-flash：3.85 元/百万 token
	if math.Abs(base-3.85) > 1e-9 {
		t.Fatalf("baseline blend price = %v, want 3.85", base)
	}
	cases := []struct {
		name    string
		in, out float64
		want    float64
	}{
		{"baseline flash", 2.20, 8.80, 1.0000},
		{"deepseek-v4-pro", 9.90, 29.70, 3.8571},
		{"empty pricing", 0, 0, 1},
		{"negative price", -1, 5, 1},
	}
	for _, tc := range cases {
		if got := suggestedMultiplier(tc.in, tc.out, base); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: suggestedMultiplier(%v,%v,%v) = %v, want %v",
				tc.name, tc.in, tc.out, base, got, tc.want)
		}
	}
	// 没有基准（全部模型都没配价格）时一律退回 1，不能出现 0 或负倍率。
	if got := suggestedMultiplier(9.9, 29.7, 0); got != 1 {
		t.Errorf("zero baseMix should yield 1, got %v", got)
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
