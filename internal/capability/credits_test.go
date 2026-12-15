package capability

import (
	"math"
	"strings"
	"testing"
)

// 官方 AFP 规则（2026-12-15）：1 AFP = 0.002 元 = 2,000 点；
// 建议点数在保本上覆盖 20% 毛利（÷0.8），与 config 的成本上界同口径。
func TestAFPToCredits(t *testing.T) {
	for _, tc := range []struct {
		afp       float64
		breakEven int64
		suggested int64
	}{
		{60, 120_000, 150_000},  // doubao-seedream-5.0-flash，当前生图路由
		{150, 300_000, 375_000}, // seedream-5-0-pro ≤2.61M / 图层拆分高档
		{300, 600_000, 750_000}, // seedream-5-0-pro >2.61M，最高输出档
		{65, 130_000, 162_500},  // seedream-5.5 ≤2.61M
		{115, 230_000, 287_500}, // seedream-5.5 2.61M~4.63M
		{10, 20_000, 25_000},    // pro 第 2 张输入图起
		{25, 50_000, 62_500},    // 5.5 每张输入图
	} {
		if got := AFPCredits(tc.afp); got != tc.breakEven {
			t.Errorf("AFPCredits(%v) = %d, want %d", tc.afp, got, tc.breakEven)
		}
		if got := AFPCreditsWithMargin(tc.afp); got != tc.suggested {
			t.Errorf("AFPCreditsWithMargin(%v) = %d, want %d", tc.afp, got, tc.suggested)
		}
	}
	for _, bad := range []float64{0, -1, math.Inf(1), math.NaN()} {
		if AFPCredits(bad) != 0 || AFPCreditsWithMargin(bad) != 0 {
			t.Errorf("non-positive AFP must yield 0: %v", bad)
		}
	}
}

func TestPerCallPriceHints(t *testing.T) {
	hints := PerCallPriceHints()
	if len(hints) == 0 {
		t.Fatal("per-call price hints must not be empty")
	}
	flashSeen := false
	for _, h := range hints {
		if h.Model == "" || h.Condition == "" || h.AFPCoefficient == "" ||
			h.Capability != string(ImageGeneration) || h.BreakEven <= 0 || h.Suggested < h.BreakEven ||
			h.Suggested > MaxCreditsPerCall {
			t.Errorf("incomplete or out-of-range hint: %+v", h)
		}
		if h.Model == "doubao-seedream-5.0-flash" {
			flashSeen = true
			if h.Suggested != 150_000 {
				t.Errorf("flash suggested credits = %d, want 150000", h.Suggested)
			}
		}
	}
	if !flashSeen {
		t.Error("hints must cover doubao-seedream-5.0-flash (the route that triggered the 400)")
	}
	if !strings.Contains(PerCallPriceFormula, "2,000") || !strings.Contains(PerCallPriceFormula, "0.8") {
		t.Error("formula text must state the AFP→points conversion and margin")
	}
	// 视频不是固定 AFP/次，必须明说 token 用量与 usage.completion_tokens。
	if !strings.Contains(PerCallVideoPriceNote, "usage.completion_tokens") ||
		!strings.Contains(PerCallVideoPriceNote, "消耗 token") {
		t.Error("video note must explain the token-based pricing of both channels")
	}
}
