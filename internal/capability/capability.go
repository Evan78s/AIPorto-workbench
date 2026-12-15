// Package capability 定义「能力端点」的唯一真源。
//
// 背景：火山方舟 Agent Plan 的生图、生视频不走 /chat/completions，而是版本化
// Base URL 之后的独立路径；视频还是异步任务。若把完整端点 URL 填进
// upstream_providers.base_url，网关会把它当前缀再拼客户端路径，必然拼坏。
// 因此拆成两层：base_url 只放版本根，能力路径模板放本包（后台可覆盖）。
//
// 与白标口径无关：这里描述的是「用哪个端点、怎么计费」，不含厂商信息。
// 与 model_kind 正交：model_kind 是展示给用户的功能性质标签，capability 是
// 网关侧真正的端点/计费分流闸；两者都由运营在「模型路由」逐条配置。
package capability

import "strings"

// Code 是能力类型代码，落库为 routing_rules.capability。
type Code string

const (
	Chat            Code = "chat"             // 对话 / 文本生成，走 /v1/chat/completions，按 token 倍率计费
	ImageGeneration Code = "image_generation" // 图片生成，走 /v1/images/generations，按次扣点
	VideoGeneration Code = "video_generation" // 视频生成，走 /v1/contents/generations/tasks，异步任务 + 按次扣点
)

// Operation 是一次能力调用的动作。视频任务需要 create / get / delete / list 四种。
type Operation string

const (
	OpCreate Operation = "create"
	OpGet    Operation = "get"
	OpDelete Operation = "delete"
	OpList   Operation = "list"
)

// DefaultBaseURL 是火山方舟 Agent Plan 的 SDK 专属 Base URL（主力通道）。
// PaygBaseURL 是按量端点；两者的能力路径模板完全相同，切换只换这一项与 Key。
const (
	DefaultBaseURL = "https://ark.cn-beijing.volces.com/api/plan/v3"
	PaygBaseURL    = "https://ark.cn-beijing.volces.com/api/v3"
)

// AutoCapabilityNote 是 /v1/models 里 auto 虚拟别名的能力说明唯一真源。
// auto 在 chat 入口只做对话智能调度，在原生能力端点上则按该能力的优先级挑一个具体别名。
const AutoCapabilityNote = "auto 是智能路由虚拟别名：在 /v1/chat/completions 上只从对话 / 文本模型里按所需输入模态挑选，不参与生图 / 生视频，实际选中别名见 X-Aiporto-Auto-Model。要生成图片或视频，请把 model 换成具体生图 / 生视频别名；也可把 model=auto 打到 /v1/images/generations 或 /v1/contents/generations/tasks 原生端点，网关会按该能力的优先级自动挑一个别名，选中结果见 X-Aiporto-Capability-Model 与 X-Aiporto-Auto-Model。"

// MaxCreditsPerCall 是一次生图 / 创建视频任务允许配置的最大点数（1 亿点 = 100 元）。
// 只做防御，避免运营手滑多打一个 0 把客户额度一次打穿。
const MaxCreditsPerCall int64 = 100_000_000

// Info 是下发给前端的一行能力说明。
type Info struct {
	Code         string `json:"code"`
	Label        string `json:"label"`
	Note         string `json:"note"`
	Endpoint     string `json:"endpoint"`      // 网关对外主端点
	PathTemplate string `json:"path_template"` // 相对 base_url 的上游路径模板
	Async        bool   `json:"async"`
	Billing      string `json:"billing"` // tokens=token 倍率 / per_call=按次固定点数
	CreditNote   string `json:"credit_note"`
	// ClientNote 是「客户端要不要改 URL」的唯一真源，下发到后台卡片、
	// /api/user/models 与 /v1/models，前端不另写映射。
	ClientNote string `json:"client_note"`
	// ProviderHint 是「这条能力适用于哪些厂商通道」的唯一真源。
	// 生图 / 生视频的内置模板与请求体格式是方舟专属，后台需显式提示运营。
	ProviderHint string `json:"provider_hint"`
}

// catalog 的顺序即后台下拉框与用户端提示的展示顺序。
// Chat 必须排第一：它是存量路由的默认值，也是 Normalize 的兜底结果。
var catalog = []Info{
	{string(Chat), "对话与文本生成",
		"文本生成、多轮对话、代码与推理；走 /v1/chat/completions，按 token 倍率扣点，参与 auto 智能路由与定时拨测。",
		"/v1/chat/completions", "/chat/completions", false, "tokens",
		"点数 = ceil(输入 token × 输入倍率 + 输出 token × 输出倍率)",
		"客户端 Base URL 不用改，POST /v1/chat/completions 即可。",
		"全部厂商通用，无通道限制。"},
	{string(ImageGeneration), "图片生成",
		"文生图 / 图生图，同步返回图片；走 /v1/images/generations。套餐通道按 AFP 抵扣系数（输出像素档、输入/输出图张数）计费，按量通道按元/张计费，两者都没有 token 概念。",
		"/v1/images/generations", "/images/generations", false, "per_call",
		"按次固定点数，由本页「按次点数」配置；1 AFP = 0.002 元 = 2,000 点，按官方最高抵扣系数换算并覆盖 20% 毛利，避免高价分辨率亏本",
		"客户端 Base URL 和 /v1/chat/completions 都不用改，只把 model 换成该别名，网关自动切到图片生成端点；也可直接用 OpenAI 兼容的 /v1/images/generations。",
		"火山方舟专属（/api/plan/v3、/api/coding/v3 或 /api/v3）；其它厂商需填端点路径覆盖并确认请求体格式兼容。"},
	{string(VideoGeneration), "视频生成",
		"文生视频 / 图生视频，异步任务：POST 创建、GET /{id} 轮询、DELETE /{id} 取消。套餐通道按「消耗 token / 10,000 × AFP 抵扣系数」（系数按分辨率、是否含视频输入分档），按量通道按元/M token × usage.completion_tokens；两种通道都以 token 用量为基础。",
		"/v1/contents/generations/tasks", "/contents/generations/tasks", true, "per_call",
		"仅创建任务时按次扣一次点；查询 / 列表 / 取消不扣点。按官方价格示例估算目标规格单条成本后换算成固定点数，并覆盖 20% 毛利",
		"客户端 Base URL 和 /v1/chat/completions 都不用改，只把 model 换成该别名，网关自动切到视频任务端点；轮询仍在原 URL 上带 X-Aiporto-Task-Id（或 ?task_id=），取消加 X-Aiporto-Task-Action: delete，均不扣点。",
		"火山方舟专属（/api/plan/v3、/api/coding/v3 或 /api/v3）；其它厂商需填端点路径覆盖并确认请求体格式兼容。"},
}

var index = func() map[string]Info {
	m := make(map[string]Info, len(catalog))
	for _, v := range catalog {
		m[v.Code] = v
	}
	return m
}()

// All 返回能力清单的副本（调用方不能改动全局顺序）。
func All() []Info {
	out := make([]Info, len(catalog))
	copy(out, catalog)
	return out
}

// BaseURLHints 下发运营填 upstream_providers.base_url 时的推荐值。
// 主力是 Agent Plan，按量端点仅用于少数按量通道；两者共用同一套路径模板。
func BaseURLHints() []map[string]string {
	return []map[string]string{
		{"label": "Agent Plan 专属（推荐，主力）", "url": DefaultBaseURL,
			"note": "需用 Agent Plan 专属 API Key；混用其他方舟 Key 会调用失败或产生后付费额外费用。官方明确文本生成模型不可用于对外 API 调用，非 AI 工具中使用专属 Base URL 与 Key 可能被判定为滥用。"},
		{"label": "方舟按量", "url": PaygBaseURL,
			"note": "需用按量 API Key；按量计费、无套餐额度限制，适合对外售卖的少数高单价通道。"},
	}
}

func IsValid(code string) bool {
	_, ok := index[strings.TrimSpace(code)]
	return ok
}

// Normalize 把空值 / 未知代码收敛成默认「对话」，保证存量与脏数据不炸链路。
func Normalize(code string) Code {
	c := Code(strings.TrimSpace(code))
	if _, ok := index[string(c)]; ok {
		return c
	}
	return Chat
}

func Lookup(code string) Info { return index[string(Normalize(code))] }

func IsChat(code Code) bool { return Normalize(string(code)) == Chat }

// Operations 返回该能力支持的动作，供网关注册端点与后台校验使用。
func Operations(code Code) []Operation {
	switch Normalize(string(code)) {
	case VideoGeneration:
		return []Operation{OpCreate, OpList, OpGet, OpDelete}
	case ImageGeneration:
		return []Operation{OpCreate}
	default:
		return []Operation{OpCreate}
	}
}

// PathTemplate 返回某能力某动作、相对 base_url 的上游路径模板。
// 无对应动作时返回空串，调用方必须拒绝而不是拼一个错误地址。
// {id} 由网关用 URL 里的任务 ID 替换；模板永远不带版本号，版本号只在 base_url。
func PathTemplate(code Code, op Operation) string {
	switch Normalize(string(code)) {
	case Chat:
		if op == OpCreate {
			return "/chat/completions"
		}
	case ImageGeneration:
		if op == OpCreate {
			return "/images/generations"
		}
	case VideoGeneration:
		switch op {
		case OpCreate, OpList:
			return "/contents/generations/tasks"
		case OpGet, OpDelete:
			return "/contents/generations/tasks/{id}"
		}
	}
	return ""
}

// ExternalPath 返回网关对外的端点路径（用于 /v1/models 与用户端展示）。
func ExternalPath(code Code, op Operation) string {
	switch Normalize(string(code)) {
	case Chat:
		if op == OpCreate {
			return "/v1/chat/completions"
		}
	case ImageGeneration:
		if op == OpCreate {
			return "/v1/images/generations"
		}
	case VideoGeneration:
		switch op {
		case OpCreate, OpList:
			return "/v1/contents/generations/tasks"
		case OpGet, OpDelete:
			return "/v1/contents/generations/tasks/{id}"
		}
	}
	return ""
}

// Billable 判断该动作是否需要扣点。对话走 chat 链路按 token 计费，这里只管能力端点：
// 生图与创建视频任务按次扣一次，查询 / 列表 / 取消绝不重复扣。
func Billable(code Code, op Operation) bool {
	if IsChat(code) {
		return false
	}
	return op == OpCreate && PathTemplate(code, op) != ""
}

// ValidateEndpointPath 校验运营填写的覆盖路径。留空表示用内置模板；
// 填了必须是相对路径，绝不接收完整 URL（完整 URL 属于 base_url 的误用）。
// 返回规范化路径与错误信息。
func ValidateEndpointPath(_ Code, raw string) (string, string) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", ""
	}
	if !strings.HasPrefix(p, "/") {
		return "", "endpoint_path 必须以 / 开头，且只能是相对 base_url 的路径"
	}
	if strings.Contains(p, "://") || strings.Contains(p, "?") || strings.Contains(p, "#") {
		return "", "endpoint_path 只能填相对路径，不能填完整 URL 或带查询串；版本根请配在厂商的 Base URL"
	}
	if len(p) > 200 {
		return "", "endpoint_path 过长（上限 200 字符）"
	}
	return p, ""
}

// ValidateCreditsPerCall 校验按次点数：对话能力忽略（走 token 倍率），
// 非对话能力允许 0（表示尚未配置，网关会拒绝调用而不是免费放行）。
func ValidateCreditsPerCall(code Code, n int64) string {
	if IsChat(code) {
		return ""
	}
	if n < 0 {
		return "credits_per_call 不能为负数"
	}
	if n > MaxCreditsPerCall {
		return "credits_per_call 超出上限"
	}
	return ""
}

// UpstreamPath 返回相对 base_url 的最终上游路径。
// override 是运营为该能力配置的主路径模板（留空则用内置 create 模板）；
// 查询 / 取消视频任务时由网关在主路径后追加 /{taskID}，因此运营不需要写 {id} 占位。
// 这里刻意不调用 util.UpstreamPath：能力端点不拼客户端路径，也不做 /v1 剥离。
func UpstreamPath(code Code, op Operation, override, taskID string) string {
	base := strings.TrimRight(strings.TrimSpace(override), "/")
	if base == "" {
		base = strings.TrimRight(PathTemplate(code, OpCreate), "/")
	}
	if op == OpGet || op == OpDelete {
		return base + "/" + taskID
	}
	return base
}

// UpstreamURL 把版本根与能力路径拼成最终上游地址。
func UpstreamURL(baseURL, code string, op Operation, override, taskID string) string {
	path := UpstreamPath(Normalize(code), op, override, taskID)
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/" + strings.TrimLeft(path, "/")
}
