// Package autostrategy 定义 auto 智能路由的「智能调度策略」唯一真源。
//
// 运营在后台「模型路由 / auto 智能路由」里选 A 或 B，全站统一：
//
//	A 效果 + 速度：基于「效果 + 速度」双维度智能匹配算力与模型组合
//	B 效果 + 费用：基于「效果 + 费用」双维度智能匹配算力与模型组合
//
// 两个维度都不由运营手填、也不按模型名推断，而是由网关对每条启用路由做
// 定时拨测实测（internal/routing/probe.go）：效果 = 近期成功率，速度 = 近期延迟；
// 费用沿用 model_pricing 的点数倍率。策略本身落 auto_route_config 单行表，
// 随路由缓存刷新生效，不需要重启网关。
package autostrategy

import "strings"

// Code 是策略代码，落库为 auto_route_config.strategy。
type Code string

const (
	// QualitySpeed 是 A：效果 + 速度。
	QualitySpeed Code = "quality_speed"
	// QualityCost 是 B：效果 + 费用，也是默认值，与旧版「最便宜优先」行为衔接。
	QualityCost Code = "quality_cost"
)

// Default 是策略默认值。迁移 013 的默认行与读取侧失败兜底都用它。
const Default = QualityCost

const (
	// QualityWeight 是「效果」维度权重：两种策略都以效果为先。
	QualityWeight = 0.6
	// SecondWeight 是第二维度（速度 / 省钱）权重。
	SecondWeight = 0.4
	// NeutralScore 是「还没有拨测样本」时的中性分。
	// 不给 0（会让新上架模型永远排最后）、也不给 100（会让没验证过的模型抢先），
	// 且所有候选都无样本时两种策略都会退化成按点数倍率排序，不改变上线前行为。
	NeutralScore = 50.0
	// MinUsableQuality 是「效果可用」的下限：拨测成功率长期低于该值的通道
	// 即使极快或极便宜，也不能排到健康通道前面（但仍保留为覆盖匹配的兜底候选）。
	// 取 NeutralScore 是为了让「尚未拨测」的新模型不会被当成不健康而压到最后。
	MinUsableQuality = 50.0
)

// Info 是下发给后台卡片与用户端的一行策略说明。
type Info struct {
	Code          string   `json:"code"`
	Name          string   `json:"name"`
	Label         string   `json:"label"`
	Description   string   `json:"description"`
	Dimensions    []string `json:"dimensions"`
	QualityWeight float64  `json:"quality_weight"`
	SecondWeight  float64  `json:"second_weight"`
	SecondLabel   string   `json:"second_label"`
	UserNote      string   `json:"user_note"`
	ProbeNote     string   `json:"probe_note"`
}

// catalog 的顺序即后台单选项展示顺序：A 在前、B 在后（与需求描述一致）。
var catalog = []Info{
	{
		Code: string(QualitySpeed), Name: "智能调度模型", Label: "效果 + 速度",
		Description:   "基于「效果 + 速度」双维度智能匹配算力与模型组合",
		Dimensions:    []string{"效果", "速度"},
		QualityWeight: QualityWeight, SecondWeight: SecondWeight,
		SecondLabel: "速度",
		UserNote:    "智能调度模型，基于「效果 + 速度」双维度智能匹配算力与模型组合；效果与速度均由网关定时拨测实际通道得出，优先选择效果好、响应快的可用模型，点数按实际切换到的模型计费。",
		ProbeNote:   "效果分来自近期拨测成功率（含指令遵循校验），速度分来自近期响应延迟在候选池内的相对归一化；两者均由网关定时实测，无需运营填写。",
	},
	{
		Code: string(QualityCost), Name: "智能调度模型", Label: "效果 + 费用",
		Description:   "基于「效果 + 费用」双维度智能匹配算力与模型组合",
		Dimensions:    []string{"效果", "费用"},
		QualityWeight: QualityWeight, SecondWeight: SecondWeight,
		SecondLabel: "省钱",
		UserNote:    "智能调度模型，基于「效果 + 费用」双维度智能匹配算力与模型组合；效果由网关定时拨测实际通道得出，费用取模型点数倍率，优先选择效果好、更省点数的可用模型，点数按实际切换到的模型计费。",
		ProbeNote:   "效果分来自近期拨测成功率（含指令遵循校验），省钱分来自点数倍率在候选池内的相对归一化；效果由网关定时实测，无需运营填写。",
	},
}

var index = func() map[string]Info {
	m := make(map[string]Info, len(catalog))
	for _, v := range catalog {
		m[v.Code] = v
	}
	return m
}()

// SelectSQL 是读取单行配置的统一口径，网关路由缓存、后台状态接口、用户端共用。
// 表不存在（迁移未跑）时调用方应容忍查询失败并回退 Default。
const SelectSQL = `SELECT strategy, probe_enabled, probe_interval_seconds FROM auto_route_config WHERE id = TRUE`

// DefaultProbeIntervalSeconds 是拨测默认间隔，与 013 迁移默认值一致。
// 下限在写入侧校验（见 consoleapi.normalizeAutoRouteConfig），避免刷爆上游。
const DefaultProbeIntervalSeconds = 300

// All 返回策略清单的副本（调用方不能改动全局顺序）。
func All() []Info {
	out := make([]Info, len(catalog))
	copy(out, catalog)
	return out
}

// IsValid 判断是否为已登记的策略代码。
func IsValid(code string) bool {
	_, ok := index[strings.TrimSpace(code)]
	return ok
}

// Normalize 把非法 / 空值收敛为 Default，绝不因为脏配置让智能路由停摆。
func Normalize(code string) Code {
	c := Code(strings.TrimSpace(code))
	if _, ok := index[string(c)]; ok {
		return c
	}
	return Default
}

// Lookup 返回策略说明；未知代码返回默认值那一行。
func Lookup(code string) Info {
	if info, ok := index[string(Normalize(code))]; ok {
		return info
	}
	return index[string(Default)]
}

// clamp 把任意数值收敛到 0–100，供各维度归一化使用。
func clamp(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// Relative 把「越小越好」的原始指标（延迟 / 点数倍率）在候选池内归一化成
// 0–100 的越高越好分值：最小值得 100、最大值得 0；池内只有一个值时给 100。
// min/max 由调用方在整个候选池上算好，保证后台卡片与网关挑选完全同口径。
func Relative(value, min, max float64) float64 {
	if max <= min {
		return 100
	}
	return clamp(100 * (max - value) / (max - min))
}

// Quality 把拨测成功率平滑值（0–100）收敛成效果分。
// 没有样本时不惩罚也不奖励，给中性分：新上架模型在首轮拨测前仍能参与覆盖匹配。
func Quality(score float64, samples int) float64 {
	if samples <= 0 {
		return NeutralScore
	}
	return clamp(score)
}

// Speed 把近期延迟平滑值归一化成速度分；无样本时给中性分。
func Speed(avgLatencyMS float64, samples int, min, max float64) float64 {
	if samples <= 0 || avgLatencyMS <= 0 {
		return NeutralScore
	}
	return Relative(avgLatencyMS, min, max)
}

// Usable 判断效果分是否达到「可用」下限，供候选池排序时优先健康通道。
func Usable(quality float64) bool { return quality >= MinUsableQuality }

// Score 按策略把「效果 + 第二维度」加权成总分，越高越优先。
// 平手时由调用方按点数倍率升序、别名升序稳定收敛。
func Score(code Code, quality, speed, thrift float64) float64 {
	second := thrift
	if Normalize(string(code)) == QualitySpeed {
		second = speed
	}
	return QualityWeight*clamp(quality) + SecondWeight*clamp(second)
}
