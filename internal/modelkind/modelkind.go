// Package modelkind 定义模型「功能性质」的唯一真源。
//
// 背景：用户端「可用模型」需要说明每个模型是文本、图片、视频还是其他能力，
// 但这类信息不存在于价格表或上游通道里，只能由运营在后台配置路由时指定。
// 类型代码存入 routing_rules.model_kind（migrations/011_model_kind.sql），
// 由 /api/user/models、GET /v1/models 与运营后台共用本包的标签与说明，
// 避免前后端各写一份映射后漂移。
//
// 与白标口径无关：这里描述的是「模型能做什么」，不含任何厂商信息；
// 用户端依旧统一显示 Aiporto 智港，不下发真实厂商编号。
package modelkind

import "strings"

// Kind 是模型功能性质代码，落库为 routing_rules.model_kind。
type Kind string

const (
	Text      Kind = "text"      // 文本对话 / 生成 / 代码 / 推理
	Vision    Kind = "vision"    // 图片等模态的理解与问答（输入侧多模态）
	Image     Kind = "image"     // 图片生成（输出侧）
	Video     Kind = "video"     // 视频生成
	Audio     Kind = "audio"     // 语音识别 / 合成
	Embedding Kind = "embedding" // 向量嵌入
	Other     Kind = "other"     // 其他能力
)

// Info 是下发给前端的一行类型说明。
type Info struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	Note  string `json:"note"`
}

// catalog 的顺序即前端筛选器与后台下拉框的展示顺序。
// Text 必须排第一：它是存量路由的默认值，也是 Normalize 的兜底结果。
// Note 里对非对话类能力点明端点前提，避免用户误以为列表里出现就能直接调。
var catalog = []Info{
	{string(Text), "文本对话", "文本生成、多轮对话、代码与推理；用 /v1/chat/completions 调用。"},
	{string(Vision), "图片理解", "支持图片等多模态输入的识图与问答；用 /v1/chat/completions 调用。"},
	{string(Image), "图片生成", "文生图 / 图生图，输出图片；需上游提供图片生成端点并由运营确认网关已兼容。"},
	{string(Video), "视频生成", "文生视频 / 图生视频，输出视频；需上游提供视频生成端点并由运营确认网关已兼容。"},
	{string(Audio), "语音", "语音识别 / 语音合成等音频能力；需上游提供对应端点。"},
	{string(Embedding), "向量嵌入", "把文本转成向量，用于检索与 RAG；需上游提供嵌入端点。"},
	{string(Other), "其他", "其他能力，具体调用方式以接入指南为准。"},
}

var index = func() map[string]Info {
	m := make(map[string]Info, len(catalog))
	for _, v := range catalog {
		m[v.Code] = v
	}
	return m
}()

// All 返回类型清单的副本（调用方不能改动全局顺序）。
func All() []Info {
	out := make([]Info, len(catalog))
	copy(out, catalog)
	return out
}

// IsValid 判断是否为已登记的类型代码。
func IsValid(code string) bool {
	_, ok := index[code]
	return ok
}

// Normalize 把空值 / 未知代码收敛成默认「文本对话」，
// 保证后台漏配、存量数据异常或旧版前端提交时用户端不会显示空标签。
func Normalize(code string) string {
	c := strings.TrimSpace(code)
	if IsValid(c) {
		return c
	}
	return string(Text)
}

// Lookup 返回规范化后的类型说明；未知代码按 Text 处理。
func Lookup(code string) Info {
	return index[Normalize(code)]
}
