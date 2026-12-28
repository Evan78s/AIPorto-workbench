package capability

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// 四档套餐的 AFP 单价必须完全相同，这是「M 与 L 单位成本一样」结论的前提。
func TestArkPlanTiersSameUnitCost(t *testing.T) {
	plans := ArkPlanTiers()
	if len(plans) != 4 {
		t.Fatalf("应有 4 档套餐，实际 %d", len(plans))
	}
	for _, p := range plans {
		if got := p.PricePerMonth / float64(p.MonthlyAFP); !near(got, AFYuanPerAFP) {
			t.Errorf("%s 的 AFP 单价 = %v，期望 %v", p.Code, got, AFYuanPerAFP)
		}
	}
	var m, l ArkPlanTier
	for _, p := range plans {
		if p.Code == "medium" {
			m = p
		}
		if p.Code == "large" {
			l = p
		}
	}
	if m.PricePerMonth != 200 || m.MonthlyAFP != 100000 || m.VideoSupported {
		t.Errorf("Medium 档数据异常：%+v", m)
	}
	if l.PricePerMonth != 500 || l.MonthlyAFP != 250000 || !l.VideoSupported {
		t.Errorf("Large 档数据异常：%+v", l)
	}
	if m.FiveHourAFP != 10000 || l.FiveHourAFP != 25000 {
		t.Error("5 小时限额与官方套餐概览不一致")
	}
}

func TestBuildArkChannelGuideMath(t *testing.T) {
	g := BuildArkChannelGuide(0.9)
	if !near(g.CustomerCoefficient, 0.9) || !near(g.AFPYuanPerUnit, 0.002) {
		t.Fatalf("系数 / AFP 单价错误：%+v", g)
	}
	if len(g.ConfigSteps) < 4 || len(g.Warnings) < 3 || len(g.Models) < 15 {
		t.Errorf("指引内容缺失：steps=%d warnings=%d models=%d", len(g.ConfigSteps), len(g.Warnings), len(g.Models))
	}
	byModel := map[string]ArkChannelComparison{}
	for _, c := range g.Models {
		byModel[c.Model] = c
	}

	// deepseek-v4.1-flash：AFP 系数 0.75（原 2.5），按量 2/8，8:2 混合 3.20。
	c, ok := byModel["deepseek-v4.1-flash"]
	if !ok {
		t.Fatal("缺少 deepseek-v4.1-flash 对比行")
	}
	if !near(c.AFPCoefficient, 0.75) || !near(c.OriginalCoefficient, 2.5) {
		t.Errorf("AFP 系数错误：%+v", c)
	}
	if !near(c.SubscriptionCostPer1M, 0.15) || !near(c.PaygBlendedCostPer1M, 3.20) || !near(c.CustomerPricePer1M, 2.88) {
		t.Errorf("成本换算错误：%+v", c)
	}
	if !near(c.PaygMarginPct, -10) {
		t.Errorf("按量通道毛利应为 -10%%，实际 %v", c.PaygMarginPct)
	}
	if !near(c.SubscriptionMarginPct, 94.7917) {
		t.Errorf("套餐通道毛利错误：%v", c.SubscriptionMarginPct)
	}
	if !near(c.MediumMonthlyTokensM, 1333.3333) || !near(c.LargeMonthlyTokensM, 3333.3333) {
		t.Errorf("M/L 月额可换 token 错误：M=%v L=%v", c.MediumMonthlyTokensM, c.LargeMonthlyTokensM)
	}
	if !near(c.PaygTokensForMediumFeeM, 62.5) || !near(c.PaygTokensForLargeFeeM, 156.25) {
		t.Errorf("同月费按量可换 token 错误：%v / %v", c.PaygTokensForMediumFeeM, c.PaygTokensForLargeFeeM)
	}

	// doubao-seed-2.0-mini：0.25 → 套餐 0.05 元/百万 token，M 月额可换 4000 M token。
	mini := byModel["doubao-seed-2.0-mini"]
	if !near(mini.SubscriptionCostPer1M, 0.05) || !near(mini.MediumMonthlyTokensM, 4000) ||
		!near(mini.LargeMonthlyTokensM, 10000) {
		t.Errorf("min 档换算错误：%+v", mini)
	}

	// 官方按量页无报价的模型不能生成客户价 / 按量可换量。
	none := byModel["kimi-k2.8-preview"]
	if none.HasPaygPrice || none.CustomerPricePer1M != 0 || none.PaygTokensForMediumFeeM != 0 {
		t.Errorf("无按量报价模型不应给出按量成本：%+v", none)
	}
	// 但套餐侧仍应能算出可换 token（系数 4.8 → M 208.33 M token）。
	if !near(none.MediumMonthlyTokensM, 208.3333) {
		t.Errorf("无按量报价模型的套餐换算错误：%v", none.MediumMonthlyTokensM)
	}
}
