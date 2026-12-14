package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"aiporto/internal/autostrategy"
	"aiporto/internal/modality"
)

const (
	// AutoAliasName 是网关内置的「智能路由」虚拟别名：它不对应 routing_rules 里的某一行，
	// 而是在调用 Resolve 之前按请求所需模态改写成某个真实别名，复用原有路由与计费链路。
	// 之所以不用 routing_rules 里加一行来表示：一行路由的语义是
	// 「别名 → 单个厂商 + 真实模型」，没有「按场景挑模型」的表达能力。
	AutoAliasName = "auto"

	// AutoKindHeader 允许客户端显式声明所需模态（逗号分隔，如 text,image），
	// 兼容旧值 vision（映射为 image）。该头只在网关内消费，copyRequestHeaders
	// 会把它加入跳过列表，绝不透传给上游。
	AutoKindHeader = "X-Aiporto-Kind"

	// AutoSelectedHeader 回显本次智能路由实际选中的别名，便于客户端复现与排查。
	// 用户传的是 auto，但真正扣点的是被选中的模型，光看账单不容易反推。
	AutoSelectedHeader = "X-Aiporto-Auto-Model"
)

var (
	// ErrAutoOff 表示智能路由不接管本次请求：开关关闭，或运营自己配了名为 auto 的真实路由。
	// 调用方应把 model 原样交给 Resolve（后者可能命中运营自建的路由，也可能 404）。
	ErrAutoOff = errors.New("auto routing not active")

	// ErrAutoNoTarget 表示没有任何可用模型能覆盖请求所需模态。
	// 必须明确报错，绝不静默挑一个不支持该模态的模型（上游只会回一个莫名的 4xx）。
	ErrAutoNoTarget = errors.New("no available model covering the requested input modalities")

	// ErrAutoUnsupportedModality 表示请求需要的输入模态，网关当前端点还没适配。
	// 必须明确报错，不能静默回落到文本模型让用户以为在传音频 / 视频。
	ErrAutoUnsupportedModality = errors.New("auto route: input modality not supported by this endpoint")
)

// autoSupportedModalities 是「网关当前端点与协议能承接的输入模态」集合，
// 是 SupportedModality / SupportedModalities / 后台状态卡片的唯一真源。
//
// 与候选池解耦：候选池（pickAutoCandidates）完全数据驱动，运营在后台新增模型并
// 标好 input_modalities，路由缓存刷新后自动入池、参与覆盖匹配，无需改代码。
// 但「入池」不等于「能调用」：音频 / 视频输入需要上游端点与网关协议兼容，
// 现在接不住。所以把放行交给这张能力表，加模型是运营日常操作，补端点才需要改代码。
//
// 将来适配音频 / 视频端点时，只需在 cmd/gateway/main.go 调一次
// EnableModalities(modality.Audio, modality.Video) 登记能力：
// 新模型早已在池里，登记后 auto 立刻会把它们纳入选择，挑选逻辑与计费链路一行不用改。
var (
	autoModalitiesMu        sync.RWMutex
	autoSupportedModalities = map[string]bool{
		string(modality.Text):  true,
		string(modality.Image): true,
	}
)

// EnableModalities 登记新增端点可承接的输入模态（幂等、只增不减）。
// 应在网关启动、任何请求进来之前调用；之后能力表只读。
func EnableModalities(codes ...modality.Code) {
	autoModalitiesMu.Lock()
	defer autoModalitiesMu.Unlock()
	for _, c := range codes {
		if modality.IsValid(string(c)) {
			autoSupportedModalities[string(c)] = true
		}
	}
}

// SupportedModality 判断网关当前端点能否承接这个输入模态。
func SupportedModality(code string) bool {
	autoModalitiesMu.RLock()
	defer autoModalitiesMu.RUnlock()
	return autoSupportedModalities[strings.TrimSpace(code)]
}

// SupportedModalities 按 modality 的展示顺序返回已就绪的模态代码，
// 供运营后台状态接口下发，避免后台与网关各写一份清单后漂移。
func SupportedModalities() []string {
	autoModalitiesMu.RLock()
	defer autoModalitiesMu.RUnlock()
	out := make([]string, 0, len(autoSupportedModalities))
	for _, info := range modality.All() {
		if autoSupportedModalities[info.Code] {
			out = append(out, info.Code)
		}
	}
	return out
}

// inputBlockModalities 把 OpenAI / Anthropic 对话请求里的 content block 类型
// 映射到输入模态。只登记有明确含义的块；document 等无对应能力的块忽略，
// 误判会把请求送到更贵的模型上，反而违背 auto「少花钱」的初衷。
var inputBlockModalities = map[string]string{
	"text":        string(modality.Text),
	"image_url":   string(modality.Image),
	"input_image": string(modality.Image),
	"image":       string(modality.Image),
	"input_audio": string(modality.Audio),
	"audio":       string(modality.Audio),
	"video_url":   string(modality.Video),
	"input_video": string(modality.Video),
	"video":       string(modality.Video),
}

// contentFieldModalities 兼容少数客户端省略 type、直接给字段的写法。
var contentFieldModalities = map[string]string{
	"image_url": string(modality.Image),
	"image":     string(modality.Image),
	"audio":     string(modality.Audio),
	"video":     string(modality.Video),
}

// DetectModalities 从请求体提取「这次需要哪些输入模态」。
// explicit（AutoKindHeader，逗号分隔）优先并做兼容映射（vision → image）；
// 自动识别解析 messages[].content 的 block 数组，OpenAI 与 Anthropic 共用这一份解析。
// 识别不到任何模态时兜底为 {text}。
func DetectModalities(body []byte, explicit string) []string {
	if got := parseExplicitModalities(explicit); len(got) > 0 {
		return got
	}
	found := map[string]bool{}
	var req struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err == nil {
		for _, m := range req.Messages {
			// content 为纯字符串时 Unmarshal 到 slice 会失败，按文本处理。
			var blocks []map[string]json.RawMessage
			if err := json.Unmarshal(m.Content, &blocks); err != nil {
				found[string(modality.Text)] = true
				continue
			}
			for _, b := range blocks {
				var t string
				_ = json.Unmarshal(b["type"], &t)
				if code, ok := inputBlockModalities[strings.ToLower(t)]; ok {
					found[code] = true
					continue
				}
				for field, code := range contentFieldModalities {
					if _, ok := b[field]; ok && !strings.EqualFold(t, "text") {
						found[code] = true
					}
				}
			}
		}
	}
	if len(found) == 0 {
		found[string(modality.Text)] = true
	}
	return modality.NormalizeSet(mapKeys(found))
}

// parseExplicitModalities 解析显式场景头。兼容旧的 modelkind 值：
// text/vision/image/video/audio 中 vision 映射为 image（旧语义是「图片理解」）。
func parseExplicitModalities(explicit string) []string {
	e := strings.TrimSpace(explicit)
	if e == "" {
		return nil
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(e, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == "vision" {
			p = string(modality.Image)
		}
		if modality.IsValid(p) {
			seen[p] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return modality.NormalizeSet(mapKeys(seen))
}

func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// autoCostKey 是「这个别名大概多贵」的排序键，仅用于 auto 打分与平手裁决，
// 不参与扣点。分开计费（v7）优先用输入倍率，未回填时回退旧单倍率。
func autoCostKey(rt route) float64 {
	if rt.inputMultiplier > 0 {
		return rt.inputMultiplier
	}
	return rt.multiplier
}

// ProbeScore 是某别名下拨测结果的「最优可达值」：同一别名挂多条通道时，
// 取最好的效果分与最低的延迟，与成本取最小倍率的口径一致。
// Samples 为 0 表示该别名还没有拨测样本，打分时给中性分。
type ProbeScore struct {
	Quality   float64
	LatencyMS float64
	Samples   int
}

// PoolInput 是候选池的一行原始输入。网关（routesFor 缓存）与运营后台状态卡片
// （autoRouteStatusSQL）都构造它并交给 RankAutoPool，保证两处打分完全同口径。
type PoolInput struct {
	Alias        string
	Cost         float64
	Capabilities []string
	Probe        ProbeScore
}

// AutoCandidate 是 auto 候选池里排好序的一行。
// Capabilities 来自运营配置的 routing_rules.input_modalities（读取侧兜底 {text}）；
// Quality / Speed / Thrift / Score 是按当前策略加权打出的分数，仅用于挑选，不参与扣点。
type AutoCandidate struct {
	Alias        string
	Cost         float64
	Capabilities []string
	Quality      float64
	Speed        float64
	Thrift       float64
	Score        float64
	Samples      int
	// Usable 是效果健康闸：低于 autostrategy.MinUsableQuality 的通道排到健康通道后，
	// 但仍留在池里作为覆盖匹配的兜底，绝不因为打分被剔除。
	Usable bool
}

// RankAutoPool 按当前策略给候选池打分并排序：总分降序，平手时点数倍率升序、别名升序。
// 归一化用的 min/max 在**整个候选池**上计算，所以「速度分」「省钱分」是相对分，
// 与 internal/autostrategy 的口径一致；后台卡片与网关 AutoAlias 共用本函数。
// 纯函数，便于单测；不给每次请求加查询。
func RankAutoPool(inputs []PoolInput, strategy autostrategy.Code) []AutoCandidate {
	minCost, maxCost := math.Inf(1), math.Inf(-1)
	minLat, maxLat := math.Inf(1), math.Inf(-1)
	for _, in := range inputs {
		if in.Cost > 0 {
			minCost, maxCost = math.Min(minCost, in.Cost), math.Max(maxCost, in.Cost)
		}
		if in.Probe.Samples > 0 && in.Probe.LatencyMS > 0 {
			minLat, maxLat = math.Min(minLat, in.Probe.LatencyMS), math.Max(maxLat, in.Probe.LatencyMS)
		}
	}
	if math.IsInf(minCost, 1) {
		minCost, maxCost = 0, 0
	}
	if math.IsInf(minLat, 1) {
		minLat, maxLat = 0, 0
	}
	out := make([]AutoCandidate, 0, len(inputs))
	for _, in := range inputs {
		q := autostrategy.Quality(in.Probe.Quality, in.Probe.Samples)
		s := autostrategy.Speed(in.Probe.LatencyMS, in.Probe.Samples, minLat, maxLat)
		th := autostrategy.Relative(in.Cost, minCost, maxCost)
		out = append(out, AutoCandidate{
			Alias:        in.Alias,
			Cost:         in.Cost,
			Capabilities: modality.NormalizeSet(in.Capabilities),
			Quality:      q,
			Speed:        s,
			Thrift:       th,
			Score:        autostrategy.Score(strategy, q, s, th),
			Samples:      in.Probe.Samples,
			Usable:       autostrategy.Usable(q),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Usable != out[j].Usable {
			return out[i].Usable
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Cost != out[j].Cost {
			return out[i].Cost < out[j].Cost
		}
		return out[i].Alias < out[j].Alias
	})
	return out
}

// pickAutoCandidates 把 routesFor 缓存、ModelModalities 与拨测评分合成候选池。
// 完全数据驱动：后台新增路由并勾好输入模态、配好价格后自动入队，无模型名/类型白名单。
// 不改 routesSQL 计费热路径、不给每次请求加查询。
func pickAutoCandidates(routes map[string][]route, modalities map[string][]string,
	probes map[string]ProbeScore, strategy autostrategy.Code) []AutoCandidate {
	inputs := make([]PoolInput, 0, len(routes))
	for alias, rts := range routes {
		if alias == AutoAliasName || len(rts) == 0 {
			continue
		}
		cost := math.Inf(1)
		for _, rt := range rts {
			if c := autoCostKey(rt); c > 0 && c < cost {
				cost = c
			}
		}
		if math.IsInf(cost, 1) {
			continue
		}
		inputs = append(inputs, PoolInput{
			Alias:        alias,
			Cost:         cost,
			Capabilities: modality.NormalizeSet(modalities[alias]),
			Probe:        probes[alias],
		})
	}
	return RankAutoPool(inputs, strategy)
}

// autoProbeScoresSQL 读取拨测评分：与 ModelModalities / AvailableModels 相同的过滤条件，
// 只保留该租户可见、仍启用、厂商与密钥都活跃的路由，避免停用通道的陈旧数据影响挑选。
// 独立轻量查询，不改 routesSQL 计费热路径；失败时调用方降级为「无样本」。
const autoProbeScoresSQL = `
	SELECT rr.model_alias,
	       MAX(pr.quality_score)::float8,
	       COALESCE(MIN(NULLIF(pr.avg_latency_ms, 0)), 0)::float8,
	       MAX(pr.sample_count)::int
	FROM routing_rules rr
	JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
	JOIN route_probe_results pr ON pr.route_id = rr.id::text AND pr.sample_count > 0
	WHERE rr.enabled = true
	  AND rr.capability = 'chat'
	  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
	  AND EXISTS (SELECT 1 FROM upstream_keys k
	              WHERE k.provider_id = p.id AND k.status = 'active')
	GROUP BY rr.model_alias`

// AutoProbeScores 返回 alias → 拨测评分。查询失败时返回空 map（全中性分），
// 不阻断正常路由与计费；缓存刷新时调用一次，不给每次请求加数据库查询。
func (r *Router) AutoProbeScores(ctx context.Context, tenantID string) map[string]ProbeScore {
	out := map[string]ProbeScore{}
	if r.pg == nil {
		return out
	}
	rows, err := r.pg.Query(ctx, autoProbeScoresSQL, tenantID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var alias string
		var p ProbeScore
		if err := rows.Scan(&alias, &p.Quality, &p.LatencyMS, &p.Samples); err != nil {
			return out
		}
		out[alias] = p
	}
	return out
}

// AutoAlias 返回该租户在「请求所需模态」下应当改写成哪个真实别名。
// 匹配规则：请求所需集合 ⊆ 模型能力集合，在满足者里取倍率最低的（候选已按倍率排好）。
// 不覆盖就明确报错，绝不静默挑一个不支持该模态的模型。
// 目标来自与 routesFor 同 TTL 的缓存快照，不会给每次 auto 请求加一次数据库查询。
func (r *Router) AutoAlias(ctx context.Context, tenantID string, required []string) (string, error) {
	if !r.autoEnabled {
		return "", ErrAutoOff
	}
	required = modality.NormalizeSet(required)
	for _, m := range required {
		if !SupportedModality(m) {
			return "", fmt.Errorf("%w: %q (gateway currently serves text and image input only; audio/video needs endpoint adaptation)",
				ErrAutoUnsupportedModality, m)
		}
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
	for _, c := range e.auto {
		if modality.Covers(c.Capabilities, required) {
			return c.Alias, nil
		}
	}
	return "", ErrAutoNoTarget
}

// AutoEnabled 供 /v1/models 与后台状态接口判断是否把 auto 作为虚拟别名列出来。
func (r *Router) AutoEnabled() bool { return r.autoEnabled }

// Strategy 返回当前生效的智能调度策略，供 /v1/models 下发与策略同源的说明文案。
// 与 LoadAutoConfig 共用一条 SQL，失败时回退默认策略（B）。
func (r *Router) Strategy(ctx context.Context) autostrategy.Code {
	s, _, _ := LoadAutoConfig(ctx, r.pg)
	return s
}
