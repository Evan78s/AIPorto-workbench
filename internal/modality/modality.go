// Package modality 定义模型「支持的输入模态」的唯一真源。
//
// 背景：运营会上架能力分档的多模态模型——有的支持 视频/图片/音频/文本，
// 有的只支持 文本/图片。单一 model_kind（主用途 / 场景）表达不了这种组合，
// 因此给 routing_rules 加一个多值列 input_modalities（migrations/012_input_modalities.sql），
// 由运营在后台配置，网关 auto 用它做「请求所需模态 ⊆ 模型能力」的覆盖匹配。
//
// 与 modelkind 的关系：model_kind 描述「这个模型主要干什么」，用于用户端标签与筛选；
// input_modalities 描述「这个模型吃得下哪些输入」，用于 auto 挑选目标。两者正交。
// 与白标口径无关：这里不含任何厂商信息，用户端依旧统一显示 Aiporto 智港。
package modality

import "strings"

// Code 是输入模态代码，落库为 routing_rules.input_modalities 数组元素。
type Code string

const (
	Text  Code = "text"  // 纯文本输入，所有对话模型都必须具备
	Image Code = "image" // 图片输入（识图 / 多模态理解）
	Audio Code = "audio" // 音频输入
	Video Code = "video" // 视频输入
)

// Info 是下发给前端的一行模态说明。
type Info struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	Note  string `json:"note"`
}

// catalog 的顺序即后台多选与用户端能力徽标的展示顺序。Text 必须排第一：
// 它是列的默认值，也是 NormalizeSet 的兜底结果。
var catalog = []Info{
	{string(Text), "文本", "纯文本对话内容，所有模型都支持。"},
	{string(Image), "图片", "图片输入与识图问答；对话端点以 image_url / image 块传入。"},
	{string(Audio), "音频", "音频输入；需上游提供对应端点与网关协议兼容。"},
	{string(Video), "视频", "视频输入；需上游提供对应端点与网关协议兼容。"},
}

var index = func() map[string]Info {
	m := make(map[string]Info, len(catalog))
	for _, v := range catalog {
		m[v.Code] = v
	}
	return m
}()

// All 返回模态清单的副本（调用方不能改动全局顺序）。
func All() []Info {
	out := make([]Info, len(catalog))
	copy(out, catalog)
	return out
}

// IsValid 判断是否为已登记的模态代码。
func IsValid(code string) bool {
	_, ok := index[code]
	return ok
}

// Lookup 返回模态说明；未知代码返回零值。
func Lookup(code string) Info { return index[code] }

// NormalizeSet 把运营提交 / 数据库读出的数组收敛成合法、去重、有序的模态集合。
// 空集合、全非法、NULL 都兜底为 {text}：所有对话模型至少吃文本，
// 避免后台漏配让模型从 auto 候选里凭空消失。
func NormalizeSet(raw []string) []string {
	seen := map[string]bool{}
	for _, s := range raw {
		c := strings.TrimSpace(s)
		if IsValid(c) {
			seen[c] = true
		}
	}
	if len(seen) == 0 {
		return []string{string(Text)}
	}
	out := make([]string, 0, len(seen))
	for _, info := range catalog {
		if seen[info.Code] {
			out = append(out, info.Code)
		}
	}
	return out
}

// Covers 判断模型能力集合能否覆盖请求所需模态集合。
func Covers(capabilities, required []string) bool {
	have := make(map[string]bool, len(capabilities))
	for _, c := range capabilities {
		have[c] = true
	}
	for _, r := range required {
		if !have[r] {
			return false
		}
	}
	return true
}

// Sorted 返回按 catalog 顺序规范化后的副本，便于稳定比较与展示。
func Sorted(raw []string) []string { return NormalizeSet(raw) }
