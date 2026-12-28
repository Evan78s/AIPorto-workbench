package capability

import "math"

// 本文件是「按次点数怎么从官方价格换算出来」的唯一真源，仅在运营后台下发。
// 用户端 /api/user/models 与 /v1/models 用各自的精简结构体，不含这里的模型名与厂商信息。
//
// 官方口径（AFP 规则页更新时间 2026-12-27；按量价 2026-12-28 复核）：
//   - 火山方舟「模型价格」https://docs.volcengine.com/docs/ark/model-pricing?lang=zh
//     按量 /api/v3：文本按元/M token；图片按元/张；视频按元/M token × 消耗 token
//     （准确用量以 usage.completion_tokens 为准）。
//   - Agent Plan「套餐内 AFP 抵扣规则」
//     https://ark.volcengine.com/region:cn-beijing/docs/agent-plan-personal-afp-credits-billing-rules
//     套餐通道统一用 AFP：图片 = ∑(输入图张数 × 系数) + ∑(输出图张数 × 系数)；
//     视频 = 消耗 token / 10,000 × 抵扣系数；文本 = (输入 token × 系数 + 输出 token × 系数) / 10,000。
//
// 因此「没有 token 概念」只对图片成立：视频在两种通道下都以 token 用量为基础，
// 只是套餐通道再乘一个 AFP 抵扣系数。网关按次扣点无法复现这种精细化计费，
// 只能按最高档定一个固定点数，避免高价规格亏本。
const (
	// AFYuanPerAFP 是 Agent Plan 四档套餐统一的 AFP 单价（元/AFP），见 PRICING-STRATEGY.md §11.3。
	AFYuanPerAFP = 0.002
	// CreditsPerYuan 与 internal/config 的售价口径一致：1 元 = 100 万点。
	CreditsPerYuan = 1_000_000
	// PricingCostCeilingPer1M 是成本上界（元/百万点），售价 1 元/百万点 → +25% 覆盖 20% 毛利。
	// 与 config.DefaultPricingBaseCostPer1M 同口径，这里只用于给运营算「建议点数」。
	PricingCostCeilingPer1M = 0.8
)

// AFPCredits 把 AFP 抵扣量换算成「不亏本」的按次点数（向上取整）。
// 1 AFP = 0.002 元 = 2,000 点。
func AFPCredits(afp float64) int64 {
	if afp <= 0 || math.IsNaN(afp) || math.IsInf(afp, 0) {
		return 0
	}
	return int64(math.Ceil(afp * AFYuanPerAFP * CreditsPerYuan))
}

// AFPCreditsWithMargin 在保本点数上覆盖项目既定的 20% 毛利（售价 = 成本 / 0.8）。
// 运营填「按次点数」时直接用这个值，不必自己查 AFP 规则再换算。
func AFPCreditsWithMargin(afp float64) int64 {
	if afp <= 0 || math.IsNaN(afp) || math.IsInf(afp, 0) {
		return 0
	}
	return int64(math.Ceil(afp * AFYuanPerAFP * CreditsPerYuan / PricingCostCeilingPer1M))
}

// PerCallPriceHint 是运营后台「按次点数参考」表的一行。
type PerCallPriceHint struct {
	Model          string `json:"model"`
	Capability     string `json:"capability"`
	Condition      string `json:"condition"`
	AFPCoefficient string `json:"afp_coefficient"`
	BreakEven      int64  `json:"break_even_credits"`
	Suggested      int64  `json:"suggested_credits"`
	Note           string `json:"note"`
}

// PerCallPriceHints 返回官方 AFP 抵扣规则的图片档位参考（规则页 2026-12-27 更新）。
// 只列能直接换算成固定点数的图片行；视频行单独由 PerCallPriceFormula 给公式，
// 因为视频 AFP 还要乘消耗 token，写死一个点数会误导运营。
func PerCallPriceHints() []PerCallPriceHint {
	rows := []struct {
		model, condition, coef, note string
		afp                          float64
	}{
		{"doubao-seedream-5.0-flash", "每张成功生成的输出图", "60 AFP/张",
			"无像素分档，单次生成单图；当前 400 报错的这条路由可直接填建议值", 60},
		{"doubao-seedream-5-0-pro", "单图生成 ≤ 2.61M 像素", "150 AFP/张",
			"输入图首张免费，第 2 张起 10 AFP/张（约 +2.5 万点/张）", 150},
		{"doubao-seedream-5-0-pro", "单图生成 > 2.61M 像素", "300 AFP/张",
			"最高输出档；按最高档定才不会在 2K/4K 图上亏本", 300},
		{"doubao-seedream-5-0-pro", "图层拆分 > 2.61M 像素", "150 AFP/张",
			"图层拆分场景的输出档", 150},
		{"doubao-seedream-5-0-pro", "图层拆分 ≤ 2.61M 像素", "75 AFP/张",
			"图层拆分场景最低档；按次固定点数只能取本模型最高档 300 AFP/张", 75},
		{"doubao-seedream-5.5", "输出 4.63M < 像素 ≤ 8.30M", "260 AFP/张",
			"最高输出档；按次点数应按此档定，否则 8K 图会亏本", 260},
		{"doubao-seedream-5.5", "输出 2.61M < 像素 ≤ 4.63M", "115 AFP/张",
			"输入图 25 AFP/张（约 +6.25 万点/张），按输出图张数累加", 115},
		{"doubao-seedream-5.5", "输出 ≤ 2.61M 像素", "65 AFP/张",
			"输入图 25 AFP/张，按输出图张数累加", 65},
	}
	out := make([]PerCallPriceHint, 0, len(rows))
	for _, r := range rows {
		out = append(out, PerCallPriceHint{
			Model:          r.model,
			Capability:     string(ImageGeneration),
			Condition:      r.condition,
			AFPCoefficient: r.coef,
			BreakEven:      AFPCredits(r.afp),
			Suggested:      AFPCreditsWithMargin(r.afp),
			Note:           r.note,
		})
	}
	return out
}

// PerCallPriceFormula 是「按次点数」换算口径的文案，后台卡片与文档共用。
const PerCallPriceFormula = "1 AFP = 0.002 元 = 2,000 点（1 元 = 100 万点）；保本点数 = AFP 系数 × 2,000，建议点数 = 保本点数 ÷ 0.8（覆盖 20% 毛利）。"

// PerCallVideoPriceNote 说明视频为什么不能直接套图片的点数表。
const PerCallVideoPriceNote = "视频不是固定 AFP/次：套餐通道 AFP = 消耗 token / 10,000 × 抵扣系数，按量通道 = 元/M token × usage.completion_tokens。最高抵扣系数是 doubao-seedance-2.5 的 1080p 不含视频 385（480p/720p 不含视频 350，4K 不含视频 130，系数反而更低但 token 用量按像素面积涨）。先按官方价格示例估算目标规格的单条视频成本，再乘 100 万点/元并除以 0.8 填成固定点数；官方仅对成功生成的视频计费，与网关「受理成功才扣一次、失败全额退回」一致。2026-12-28 复核：官方按量页新增 doubao-seedance-2.6 / 2.6-flash（2.6-flash 限时 8 折，480p 最低约 0.24 元/秒），但 AFP 规则页仍只列 2.0 / 2.5 系列，即套餐通道不支持 2.6；路由若指向 2.6，按次点数必须按按量端点的「元/M token × usage.completion_tokens」估算，不能套 AFP 系数。"
