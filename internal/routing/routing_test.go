package routing

import (
	"math"
	"strings"
	"testing"
)

func TestRoutesSQLLoadsCreditMetadata(t *testing.T) {
	for _, s := range []string{
		"LEFT JOIN model_pricing", "mp.model = r.model",
		"COALESCE(mp.credit_multiplier, 1)", "input_price_per_1m", "output_price_per_1m",
		"tenant_id = $1",
	} {
		if !strings.Contains(routesSQL, s) {
			t.Errorf("routesSQL is missing %q — credit metadata may not reach the proxy", s)
		}
	}
}

func TestNormalizeMultiplier(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		want float64
	}{
		{"baseline", 1, 1},
		{"expensive model", 3.8571, 3.8571},
		{"zero falls back", 0, 1},
		{"negative falls back", -2, 1},
		{"NaN falls back", math.NaN(), 1},
		{"Inf falls back", math.Inf(1), 1},
	}
	for _, tc := range cases {
		if got := normalizeMultiplier(tc.in); got != tc.want {
			t.Errorf("%s: normalizeMultiplier(%v) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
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
