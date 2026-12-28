package capability

import "math"

// 火山方舟「按量计费」与「Agent Plan 套餐通道」的成本对比与后台配置指引。
// 唯一真源：官方两页
//   - 按量计费模型价格 https://docs.volcengine.com/docs/ark/model-pricing?lang=zh （2026-12-28 复核）
//   - 套餐概览 https://ark.volcengine.com/region:cn-beijing/docs/agent-plan-personal-plan-overview
//   - 套餐内 AFP 抵扣规则 https://ark.volcengine.com/region:cn-beijing/docs/agent-plan-personal-afp-credits-billing-rules （更新 2026-12-27）
//
// 这里只做「运营该怎么配」的换算与展示，不参与网关任何计费路径。
// 单位约定：价格一律「元/百万 token」，用量一律「百万 token（M token）」，
// 与 model_pricing 的 input_price_per_1m / output_price_per_1m 同口径。

const (
	// arkAFPYuan 与 AFYuanPerAFP 同源：四档套餐的 AFP 单价完全相同。
	arkAFPYuan = AFYuanPerAFP
	// arkAFPPerMillionTokens 由 AFP 公式反推：总 token × 系数 / 10000 = AFP，
	// 所以 1 百万 token 消耗 (1e6 / 10000) × 系数 = 100 × 系数 AFP，
	// 成本 = 100 × 系数 × 0.002 = 0.2 × 系数 元/百万 token。
	arkAFPPerMillionTokens = 1e6 / 10000.0
	// 8:2 输入输出混合是本项目统一的按量成本口径（PRICING-STRATEGY.md §5）。
	arkInputShare  = 0.8
	arkOutputShare = 0.2
)

// ArkPlanTier 是 Agent Plan 个人版的一档套餐。
type ArkPlanTier struct {
	Code           string  `json:"code"`
	Name           string  `json:"name"`
	PricePerMonth  float64 `json:"price_per_month"`
	MonthlyAFP     int64   `json:"monthly_afp"`
	WeeklyAFP      int64   `json:"weekly_afp"`
	FiveHourAFP    int64   `json:"five_hour_afp"`
	DailyAFP       int64   `json:"daily_afp"`
	VideoSupported bool    `json:"video_supported"`
	Projects       string  `json:"projects"`
	Note           string  `json:"note"`
}

// ArkPlanTiers 返回官方四档（价格 / 额度 / 限额，2026-12-28 复核）。
// 关键：四档「月费 ÷ 月 AFP」都等于 0.002 元/AFP，单位成本完全相同；
// Medium 与 Large 的差别只在总额度、三级限额、是否支持视频与建议项目数。
func ArkPlanTiers() []ArkPlanTier {
	return []ArkPlanTier{
		{Code: "small", Name: "Small", PricePerMonth: 40, MonthlyAFP: 20000,
			WeeklyAFP: 7000, FiveHourAFP: 2000, DailyAFP: 10000,
			VideoSupported: false, Projects: "单项目", Note: "仅供轻量化体验，不支持视频生成"},
		{Code: "medium", Name: "Medium（M）", PricePerMonth: 200, MonthlyAFP: 100000,
			WeeklyAFP: 35000, FiveHourAFP: 10000, DailyAFP: 50000,
			VideoSupported: false, Projects: "1–2 个项目", Note: "不支持视频生成；文本单位成本与 L 相同"},
		{Code: "large", Name: "Large（L）", PricePerMonth: 500, MonthlyAFP: 250000,
			WeeklyAFP: 87500, FiveHourAFP: 25000, DailyAFP: 125000,
			VideoSupported: true, Projects: "2+ 个项目", Note: "支持视频生成；限额为 M 的 2.5 倍"},
		{Code: "max", Name: "Max", PricePerMonth: 1000, MonthlyAFP: 500000,
			WeeklyAFP: 175000, FiveHourAFP: 50000, DailyAFP: 250000,
			VideoSupported: true, Projects: "2+ 个项目", Note: "支持视频生成与 Computer Use Agent"},
	}
}

// arkTextModel 是一行文本模型核对数据：有效 AFP 系数 + 官方按量原价。
// 系数取「输入不含音频」档；原系数非 0 表示当前是限时折扣价。
// 按量原价取高峰时段 / 最高输入长度分段 / 缓存未命中的贵列，
// 与 PRICING-CONFIG.csv「方舟按量 /api/v3」组一致；两者都为 0 表示官方按量页无报价。
type arkTextModel struct {
	model, note           string
	coef, originalCoef    float64
	paygInput, paygOutput float64
}

func arkTextModels() []arkTextModel {
	return []arkTextModel{
		{"doubao-seed-2.0-mini", "输入含音频系数 2.5，此处取不含音频", 0.25, 0, 0.80, 8.00},
		{"deepseek-v4-flash", "即将下线", 0.5, 0, 3.00, 9.00},
		{"doubao-seed-2.1-lite", "输入含音频系数 4.5，此处取不含音频", 0.5, 0, 0.80, 2.70},
		{"glm-5.3-flash", "", 0.5, 0, 0.80, 2.80},
		{"deepseek-v4.1-flash-economy", "AFP 规则页标注已更新至 1214 版本", 0.6, 2, 1.60, 6.40},
		{"kimi-k3.2-flash", "官方按量页无报价，勿手工填低价", 0.75, 1, 0, 0},
		{"deepseek-v4.1-flash", "AFP 规则页名为 deepseek-v4.1-flash-1214", 0.75, 2.5, 2.00, 8.00},
		{"minimax-m4", "官方按量页无报价，勿手工填低价", 1.6, 2, 0, 0},
		{"doubao-seed-evolving", "官方表格已降至 2（示例仍用 2.5）", 2, 2.5, 3.00, 15.00},
		{"doubao-seed-2.2-turbo", "", 2, 0, 3.00, 15.00},
		{"coze-2.2-turbo", "", 2, 0, 3.00, 15.00},
		{"doubao-seed-2.1-pro", "", 2.5, 0, 6.00, 30.00},
		{"kimi-k3.1-pro", "", 3.5, 7, 13.00, 68.00},
		{"glm-5.4", "", 3.6, 4.5, 8.00, 28.00},
		{"glm-5.3", "即将下线；按量价取 GLM-5.2 同价", 4.5, 0, 8.00, 28.00},
		{"kimi-k2.8-preview", "即将下线；官方按量页无报价", 4.8, 8, 0, 0},
		{"deepseek-v4-pro", "CSV 按「就高」取 12/27，方舟按量为 9/27", 5.5, 0, 12.00, 27.00},
	}
}

// ArkChannelComparison 是一个模型在「按量 / 套餐」两条通道下的成本对比。
// SubscriptionCost 对 M 与 L 完全相同（AFP 单价一致），区别只在可换总量。
type ArkChannelComparison struct {
	Model                   string  `json:"model"`
	AFPCoefficient          float64 `json:"afp_coefficient"`
	OriginalCoefficient     float64 `json:"original_coefficient"`
	SubscriptionCostPer1M   float64 `json:"subscription_cost_per_1m"`
	PaygInput               float64 `json:"payg_input"`
	PaygOutput              float64 `json:"payg_output"`
	PaygBlendedCostPer1M    float64 `json:"payg_blended_cost_per_1m"`
	CustomerPricePer1M      float64 `json:"customer_price_per_1m"`
	SubscriptionMarginPct   float64 `json:"subscription_margin_pct"`
	PaygMarginPct           float64 `json:"payg_margin_pct"`
	CostRatioPct            float64 `json:"cost_ratio_pct"`
	MediumMonthlyTokensM    float64 `json:"medium_monthly_tokens_m"`
	LargeMonthlyTokensM     float64 `json:"large_monthly_tokens_m"`
	PaygTokensForMediumFeeM float64 `json:"payg_tokens_for_medium_fee_m"`
	PaygTokensForLargeFeeM  float64 `json:"payg_tokens_for_large_fee_m"`
	HasPaygPrice            bool    `json:"has_payg_price"`
	Note                    string  `json:"note"`
}

// ArkChannelGuide 是后台「方舟通道成本对比与配置指引」卡片的完整下发内容。
type ArkChannelGuide struct {
	Updated             string                 `json:"updated"`
	SourceNote          string                 `json:"source_note"`
	AFPYuanPerUnit      float64                `json:"afp_yuan_per_unit"`
	CustomerCoefficient float64                `json:"customer_coefficient"`
	Formula             string                 `json:"formula"`
	Headline            string                 `json:"headline"`
	Plans               []ArkPlanTier          `json:"plans"`
	Models              []ArkChannelComparison `json:"models"`
	ConfigSteps         []string               `json:"config_steps"`
	Warnings            []string               `json:"warnings"`
}

func roundArk(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// BuildArkChannelGuide 用传入的对外系数 k 生成对比与指引；k 与后台建议倍率同源。
func BuildArkChannelGuide(k float64) ArkChannelGuide {
	plans := ArkPlanTiers()
	var medium, large ArkPlanTier
	for _, p := range plans {
		if p.Code == "medium" {
			medium = p
		}
		if p.Code == "large" {
			large = p
		}
	}
	g := ArkChannelGuide{
		Updated:             "2026-12-28",
		SourceNote:          "官方来源：火山方舟「模型价格」（按量 /api/v3）、「套餐概览」、「套餐内 AFP 抵扣规则」（更新 2026-12-27）。按量原价取高峰 / 最高输入长度档 / 缓存未命中；混合成本按输入 8 : 输出 2。",
		AFPYuanPerUnit:      arkAFPYuan,
		CustomerCoefficient: k,
		Formula:             "套餐成本(元/百万 token) = 0.2 × AFP 系数；按量成本 = 0.8 × 输入单价 + 0.2 × 输出单价；客户价 = k × 按量成本；1 元 = 100 万点。",
		Headline:            "四档套餐的 AFP 单价都是 0.002 元/AFP，所以 M 与 L 的单位成本完全一样；区别只在月额度、三级限额、是否支持视频与建议项目数。客户价倍率一律按「官方按量原价 × k」填，不要按套餐折算价填。",
		Plans:               plans,
		ConfigSteps: []string{
			"① 先定通道：在「模型路由」看该模型的厂商 Base URL。订阅套餐通道（ark.*.volces.com + /api/plan/v3、/api/coding/v3）走 AFP；按量通道走 /api/v3。同一模型两种通道并存时按「按量」配，才不会在故障转移时亏本。",
			"② 填价格：在「模型价格与点数倍率」里，输入单价 / 输出单价按本页「按量原价」列填，输入 / 输出倍率按「官方价 × k」填（下方「模型路由 · 参考价提取」可一键采用）。没有官方按量报价的模型不要手工填低价，让它走兜底倍率。",
			"③ 定额度：套餐的月点数按售价换算（1 元 = 100 万点），日点数由月点数 ÷ 20 自动派生，无需填写。",
			"④ 生图 / 生视频不走 token 倍率：在「模型路由」的能力路由里填 credits_per_call，参考「能力类型与按次点数」表的「建议点数」列，按官方最高档定。",
			"⑤ 复核：跑 bash scripts/apply-pricing.sh --verify，按⑦把仍会亏本的模型倍率手工调到 ≥ 官方单价（建议输入 ×1.25 覆盖缓存创建）。",
		},
		Warnings: []string{
			"AFP 限时折扣会变：当前 deepseek-v4.1-flash 0.75（原 2.5）、-economy 0.6（原 2）、kimi-k3.1-pro 3.5（原 7）、glm-5.4 3.6（原 4.5）、kimi-k3.2-flash 0.75（原 1）。折扣结束后套餐成本会涨，但客户价倍率按按量价填，不受影响。",
			"套餐通道有 5 小时 / 周 / 月三级共享限额（M：1 万 / 3.5 万 / 10 万 AFP；L：2.5 万 / 8.75 万 / 25 万 AFP），超限即 429，全部客户同时受影响；开启超额后付费后边际成本就是官方按量价。",
			"官方明文禁止把订阅套餐里的文本生成模型与向量化模型用于对外 API 调用，滥用会导致订阅停用或账号封禁；TPM 也按「Small 单项目 / M 1–2 个项目 / L 2+ 项目」定档，额度看着够但实际用不满。",
			"Small / Medium 不支持视频生成，需要视频能力至少 Large；官方按量页新增的 doubao-seedance-2.6 / 2.6-flash 不在 AFP 抵扣规则里，套餐通道不支持，按次点数须按按量端点估算。",
		},
	}
	for _, m := range arkTextModels() {
		c := ArkChannelComparison{
			Model:                 m.model,
			AFPCoefficient:        m.coef,
			OriginalCoefficient:   m.originalCoef,
			SubscriptionCostPer1M: roundArk(arkAFPPerMillionTokens * arkAFPYuan * m.coef),
			PaygInput:             m.paygInput,
			PaygOutput:            m.paygOutput,
			HasPaygPrice:          m.paygInput > 0 && m.paygOutput > 0,
			Note:                  m.note,
		}
		blended := arkInputShare*m.paygInput + arkOutputShare*m.paygOutput
		c.PaygBlendedCostPer1M = roundArk(blended)
		c.CustomerPricePer1M = roundArk(k * blended)
		if c.CustomerPricePer1M > 0 {
			c.SubscriptionMarginPct = roundArk(100 * (c.CustomerPricePer1M - c.SubscriptionCostPer1M) / c.CustomerPricePer1M)
		}
		c.PaygMarginPct = roundArk(100 * (k - 1))
		if blended > 0 {
			c.CostRatioPct = roundArk(100 * c.SubscriptionCostPer1M / blended)
			c.PaygTokensForMediumFeeM = roundArk(medium.PricePerMonth / blended)
			c.PaygTokensForLargeFeeM = roundArk(large.PricePerMonth / blended)
		}
		// 月 AFP / (100 × 系数) = 可换的百万 token 数
		c.MediumMonthlyTokensM = roundArk(float64(medium.MonthlyAFP) / (arkAFPPerMillionTokens * m.coef))
		c.LargeMonthlyTokensM = roundArk(float64(large.MonthlyAFP) / (arkAFPPerMillionTokens * m.coef))
		g.Models = append(g.Models, c)
	}
	return g
}
