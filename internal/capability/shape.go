package capability

import (
	"net/url"
	"strings"
)

// ChannelShape 是「能力 × 厂商 Base URL」是否配套的判断结果。
// 内置能力路径模板与请求体适配是火山方舟专属，其它厂商没有这个限制，
// 因此写入侧必须显式拦住误配，而不是等客户调用时拿到一个拼坏的上游地址。
type ChannelShape int

const (
	// ShapeOK：chat 能力（所有厂商通用）或方舟版本化端点。
	ShapeOK ChannelShape = iota
	// ShapeWarning：非方舟端点但运营填了 endpoint_path 覆盖，允许保存；
	// 请求体 / 响应适配仍是方舟格式，能不能真用取决于端点适配。
	ShapeWarning
	// ShapeBlocked：非方舟端点且使用内置方舟路径模板，必然拼坏，拒绝保存。
	ShapeBlocked
)

// arkVersionRoots 是官方方舟的版本化 Base URL 路径（不含能力路径）。
// Agent Plan / Coding Plan 与按量端点的能力路径模板完全相同。
var arkVersionRoots = map[string]bool{
	"/api/v3":        true,
	"/api/plan/v3":   true,
	"/api/coding/v3": true,
	"/api/plan":      true,
	"/api/coding":    true,
}

// IsArkVersionRoot 判断厂商 Base URL 是否为火山方舟的版本化根地址。
// 只认官方 ark.*.volces.com 域名 + 已知版本根路径；填了完整端点路径
// （如 /api/plan/v3/images/generations）不算，仍属于 base_url 的误用。
func IsArkVersionRoot(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	arkHost := host == "ark.cn-beijing.volces.com" ||
		(strings.HasPrefix(host, "ark.") && strings.HasSuffix(host, ".volces.com"))
	if !arkHost {
		return false
	}
	return arkVersionRoots[strings.TrimRight(u.Path, "/")]
}

// InspectChannelShape 是该约束的唯一真源，供后台新增 / 编辑路由共用。
// cap 为 chat 时完全不检查（其它服务商没有这个限制）；
// 非 chat 且已填 endpoint_path 覆盖时放行但给 warning（保留扩展能力）；
// 非 chat 且用内置模板、厂商又不是方舟时拒绝写入。
func InspectChannelShape(cap Code, baseURL, endpointPath string) (ChannelShape, string) {
	code := Normalize(string(cap))
	if IsChat(code) {
		return ShapeOK, ""
	}
	if IsArkVersionRoot(baseURL) {
		return ShapeOK, ""
	}
	if strings.TrimSpace(endpointPath) != "" {
		return ShapeWarning,
			"该厂商 Base URL 不是方舟版本化端点，但已填「端点路径覆盖」，允许保存。" +
				"注意：请求体与响应适配（internal/capability/adapt.go）仍是方舟生图 / 生视频格式，" +
				"其它厂商要真正可用需先做端点适配，不能只改路径。"
	}
	return ShapeBlocked,
		"「" + Lookup(string(code)).Label + "」的内置路径模板与请求体格式是火山方舟专属，" +
			"但所选厂商的 Base URL 不是方舟版本根（/api/plan/v3、/api/coding/v3 或 /api/v3）；" +
			"直接保存会把方舟能力路径拼到该地址上必然调用失败。" +
			"处理：① 把厂商换成方舟版本化端点并绑专属 / 按量 Key；" +
			"② 或在本页填「端点路径覆盖」并确认该厂商请求体格式与现有适配兼容。" +
			"其它服务商的对话能力不受影响，保持「对话与文本生成」即可。"
}

// InspectKindCapability 是「功能性质 × 能力类型」一致性的唯一真源。
//
// 两者正交：modelkind 只是用户端「可用模型」的展示 / 筛选标签，capability 才是
// 网关对外端点、上游路径与计费方式的分流闸。改「功能性质」不会改变任何 URL，
// 运营却常误以为改了它就能启用生图 / 生视频，于是出现「标签是图片生成、端点仍是
// /v1/chat/completions、调用真走 chat 链路」的半配置状态。这里只回 warning 不阻断，
// 既不改存量数据，也不影响只改启停 / 优先级的操作。
//
// 为避免 capability 包反向依赖 modelkind，这里只比较 modelkind 的稳定代码
// （image / video），文案里的功能性质标签由调用方语境给出。
func InspectKindCapability(kind string, cap Code) string {
	code := Normalize(string(cap))
	switch strings.TrimSpace(kind) {
	case "image":
		if code != ImageGeneration {
			return "「功能性质」标成了图片生成，但「能力类型」仍是「" + Lookup(string(code)).Label +
				"」：功能性质只改用户端标签与筛选，不改变调用地址；网关对外端点与实际上游路径都由「能力类型」决定。" +
				"要真正启用生图，请把「能力类型」改成「图片生成」并填「按次点数」。"
		}
	case "video":
		if code != VideoGeneration {
			return "「功能性质」标成了视频生成，但「能力类型」仍是「" + Lookup(string(code)).Label +
				"」：功能性质只改用户端标签与筛选，不改变调用地址；网关对外端点与实际上游路径都由「能力类型」决定。" +
				"要真正启用生视频，请把「能力类型」改成「视频生成」并填「按次点数」。"
		}
	default:
		if !IsChat(code) {
			return "「能力类型」已是「" + Lookup(string(code)).Label +
				"」，但「功能性质」没同步改成图片生成 / 视频生成，用户端「可用模型」的标签会与网关端点不一致。" +
				"建议同步修改功能性质（该字段只影响展示与筛选，不影响调用地址与计费）。"
		}
	}
	return ""
}
