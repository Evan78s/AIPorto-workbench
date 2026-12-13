package routing

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"

	"aiporto/internal/modelkind"
)

const (
	// AutoAliasName 是网关内置的「智能路由」虚拟别名：它不对应 routing_rules 里的某一行，
	// 而是在调用 Resolve 之前按请求场景改写成某个真实别名，从而复用原有路由与计费链路。
	// 之所以不用 routing_rules 里加一行来表示：一行路由的语义是
	// 「别名 → 单个厂商 + 真实模型」，没有「按场景挑模型」的表达能力。
	AutoAliasName = "auto"

	// AutoKindHeader 允许客户端显式声明场景（如 image / video），供以后接入新端点时使用。
	// 该头只在网关内消费，copyRequestHeaders 会把它加入跳过列表，绝不透传给上游。
	AutoKindHeader = "X-Aiporto-Kind"

	// AutoSelectedHeader 回显本次智能路由实际选中的别名，便于客户端复现与排查。
	// 用户传的是 auto，但真正扣点的是被选中的模型，光看账单不容易反推。
	AutoSelectedHeader = "X-Aiporto-Auto-Model"
)

var (
	// ErrAutoOff 表示智能路由不接管本次请求：开关关闭，或运营自己配了名为 auto 的真实路由。
	// 调用方应把 model 原样交给 Resolve（后者可能命中运营自建的路由，也可能 404）。
	ErrAutoOff = errors.New("auto routing not active")

	// ErrAutoNoTarget 表示该场景下没有任何可用别名，连文本兜底都没有。
	ErrAutoNoTarget = errors.New("no available model for auto route")

	// ErrAutoUnsupportedKind 表示客户端显式指定了当前端点承接不了的场景（如 image / video）。
	// 必须明确报错，不能静默回落到文本模型让用户误以为在生图 / 生视频。
	ErrAutoUnsupportedKind = errors.New("auto route: scenario not supported by this endpoint")
)

// autoEndpointKinds 是「网关当前已具备端点与协议能力」的场景集合，
// 是 SupportedAutoKind / SupportedAutoKinds / 后台状态卡片的唯一真源。
//
// 为什么要单独一张能力表，而不是把模型种类写死在 auto 里：
// 候选池（pickAutoAliases）本来就是数据驱动的——运营在后台新增一条路由并选好
// model_kind，路由缓存刷新后该模型会自动进入对应场景的候选队列，无需改代码。
// 但「进队列」不等于「能调用」：生图 / 生视频需要独立端点、请求协议与按次计费，
// 现在的对话端点接不住。所以把「能不能被 auto 选中」交给这张端点能力表决定，
// 两件事解耦：加模型是运营的日常操作，补端点才需要改代码。
//
// 将来接入生图 / 生视频端点时，只需在 cmd/gateway/main.go 注册端点的同一处
// 调用 EnableAutoKinds(modelkind.Image, modelkind.Video) 登记能力：
// 新模型早已在队列里，登记后 auto 立刻会把它们纳入最便宜候选的选择，
// 候选选择、场景放行、后台状态卡片、用户端清单全自动跟进，选择逻辑一行都不用改。
var (
	autoKindsMu       sync.RWMutex
	autoEndpointKinds = map[string]bool{
		string(modelkind.Text):   true,
		string(modelkind.Vision): true,
	}
)

// EnableAutoKinds 登记新增端点可承接的场景（幂等、只增不减）。
// 应在网关启动、任何请求进来之前调用；之后能力表只读。
// 只接受 modelkind 已登记的类型代码，避免把能力放行到一个根本没有标签的场景。
func EnableAutoKinds(kinds ...modelkind.Kind) {
	autoKindsMu.Lock()
	defer autoKindsMu.Unlock()
	for _, k := range kinds {
		if modelkind.IsValid(string(k)) {
			autoEndpointKinds[string(k)] = true
		}
	}
}

// SupportedAutoKind 判断网关当前端点能否承接这个场景。
// 网关只实现 /v1/chat/completions 与 /v1/messages 两个对话端点，上游路径原样透传、
// token 从响应 usage 里取；图片生成 / 视频生成是另一套端点与异步任务协议，
// 现在接不住。显式指定这些场景必须明确报错，不能静默回落到文本模型让用户以为在生图。
// 注意不能用 Normalize：它把未知代码收敛成 text，会让非法场景被误判为已支持。
func SupportedAutoKind(kind string) bool {
	autoKindsMu.RLock()
	defer autoKindsMu.RUnlock()
	return autoEndpointKinds[strings.TrimSpace(kind)]
}

// SupportedAutoKinds 按 modelkind 的展示顺序返回已就绪的场景代码，
// 供运营后台状态接口下发，避免后台与网关各写一份清单后漂移。
func SupportedAutoKinds() []string {
	autoKindsMu.RLock()
	defer autoKindsMu.RUnlock()
	out := make([]string, 0, len(autoEndpointKinds))
	for _, info := range modelkind.All() {
		if autoEndpointKinds[info.Code] {
			out = append(out, info.Code)
		}
	}
	return out
}

// visionBlockTypes 是 OpenAI / Anthropic 对话请求里「输入侧多模态」的 content block 类型。
// 只包含识图类输入，不含 document / input_audio：它们没有对应的上架模型，误判会把请求
// 送到一个更贵的视觉模型上，反而违背 auto「少花钱」的初衷。
var visionBlockTypes = map[string]bool{
	"image_url":   true,
	"input_image": true,
	"image":       true,
}

// DetectKind 从请求体判定场景。explicit（AutoKindHeader）优先，但只采信已登记的类型代码；
// 自动识别保守：只有明确看到图片类 content block 才判 Vision，其余一律 Text。
// OpenAI 与 Anthropic 的 messages[].content 都支持「字符串或 block 数组」两种写法，
// 因此这一份解析同时覆盖两个端点，不需要各写一套。
func DetectKind(body []byte, explicit string) modelkind.Kind {
	e := strings.TrimSpace(explicit)
	if e != "" && modelkind.IsValid(e) {
		return modelkind.Kind(e)
	}
	if hasVisionContent(body) {
		return modelkind.Vision
	}
	return modelkind.Text
}

func hasVisionContent(body []byte) bool {
	var req struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return false
	}
	for _, m := range req.Messages {
		// content 为纯字符串时 Unmarshal 到 slice 会失败，直接跳过。
		var blocks []map[string]json.RawMessage
		if err := json.Unmarshal(m.Content, &blocks); err != nil {
			continue
		}
		for _, b := range blocks {
			var t string
			_ = json.Unmarshal(b["type"], &t)
			if visionBlockTypes[strings.ToLower(t)] {
				return true
			}
			// 少数客户端省略 type，直接给 image_url / image 字段。
			if _, ok := b["image_url"]; ok {
				return true
			}
			if _, ok := b["image"]; ok && !strings.EqualFold(t, "text") {
				return true
			}
		}
	}
	return false
}

// autoCostKey 是「这个别名大概多贵」的排序键，仅用于 auto 挑最便宜的目标，
// 不参与扣点。分开计费（v7）优先用输入倍率，未回填时回退旧单倍率。
func autoCostKey(rt route) float64 {
	if rt.inputMultiplier > 0 {
		return rt.inputMultiplier
	}
	return rt.multiplier
}

// pickAutoAliases 按功能性质挑出每个场景最便宜的可用别名。
// 纯函数，便于单测；输入来自 routesFor 缓存（已按 enabled / active 厂商 / 有密钥过滤）
// 与 ModelKinds（routing_rules.model_kind），不新增表、不改 routesSQL 计费热路径。
// 同一别名挂多条通道时取其中最小的倍率作为排序键；倍率相同按别名升序保证结果稳定。
func pickAutoAliases(routes map[string][]route, kinds map[string]string) map[string]string {
	type candidate struct {
		alias string
		cost  float64
	}
	byKind := make(map[string][]candidate)
	for alias, rts := range routes {
		if alias == AutoAliasName || len(rts) == 0 {
			continue
		}
		code := modelkind.Normalize(kinds[alias])
		cost := math.Inf(1)
		for _, rt := range rts {
			if c := autoCostKey(rt); c > 0 && c < cost {
				cost = c
			}
		}
		if math.IsInf(cost, 1) {
			continue
		}
		byKind[code] = append(byKind[code], candidate{alias: alias, cost: cost})
	}
	out := make(map[string]string, len(byKind))
	for code, list := range byKind {
		sort.Slice(list, func(i, j int) bool {
			if list[i].cost != list[j].cost {
				return list[i].cost < list[j].cost
			}
			return list[i].alias < list[j].alias
		})
		out[code] = list[0].alias
	}
	return out
}

// AutoAlias 返回该租户在指定场景下应当改写成哪个真实别名。
// 目标别名来自与 routesFor 同 TTL 的缓存快照，因此不会给每次 auto 请求加一次数据库查询。
// 场景没有对应模型时回落 Text；连文本模型都没有则返回 ErrAutoNoTarget。
func (r *Router) AutoAlias(ctx context.Context, tenantID, kind string) (string, error) {
	if !r.autoEnabled {
		return "", ErrAutoOff
	}
	if _, err := r.routesFor(ctx, tenantID); err != nil {
		return "", err
	}
	r.mu.Lock()
	e := r.cache[tenantID]
	r.mu.Unlock()
	// 运营自己配了名为 auto 的真实路由时，以运营配置为准，智能逻辑完全不介入。
	if len(e.routes[AutoAliasName]) > 0 {
		return "", ErrAutoOff
	}
	code := modelkind.Normalize(kind)
	if a := e.auto[code]; a != "" {
		return a, nil
	}
	if code != string(modelkind.Text) {
		if a := e.auto[string(modelkind.Text)]; a != "" {
			return a, nil
		}
	}
	return "", ErrAutoNoTarget
}

// AutoEnabled 供 /v1/models 与后台状态接口判断是否把 auto 作为虚拟别名列出来。
func (r *Router) AutoEnabled() bool { return r.autoEnabled }

// AutoTargets 返回该租户各场景当前会选中的别名快照（后台状态展示用，只读缓存）。
func (r *Router) AutoTargets(ctx context.Context, tenantID string) (map[string]string, error) {
	if _, err := r.routesFor(ctx, tenantID); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.cache[tenantID].auto))
	for k, v := range r.cache[tenantID].auto {
		out[k] = v
	}
	return out, nil
}
