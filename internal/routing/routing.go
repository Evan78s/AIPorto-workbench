package routing

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"aiporto/internal/capability"
	"aiporto/internal/config"
	"aiporto/internal/modality"
	"aiporto/internal/modelkind"
	"aiporto/internal/util"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNoRoute = errors.New("no route for model")

// 直接复用 config 包的单一默认值，避免「配置下限」在多处各写一份后漂移。
// routing 包仍独立做一层防御，避免调用方传入 0 / 负数时把兜底退化成「不扣点」。
const (
	defaultFallbackMultiplier = config.DefaultPricingFallbackMultiplier
	defaultBaseCostPer1M      = config.DefaultPricingBaseCostPer1M
)

type Provider struct {
	ID       string
	Code     string
	BaseURL  string
	Protocol string
}

type Candidate struct {
	Provider Provider
	Model    string
	KeyID    string
	PlainKey []byte
	KeyHint  string

	// 计费三件套随路由缓存一起加载，避免每次请求再查库：
	// Multiplier 是旧口径的单点数倍率，InputPrice/OutputPrice 是写用量日志时的价格快照。
	Multiplier  float64
	InputPrice  float64
	OutputPrice float64

	// 分开计费（v7）：客户价 = 官方按量原价 × k，输入 / 输出各一个倍率。
	// Split 为 true 时代理层用 InputMultiplier/OutputMultiplier 分别折算点数；
	// false 表示 model_pricing 两列任一为 NULL，完全回退旧 Multiplier 口径。
	Split            bool
	InputMultiplier  float64
	OutputMultiplier float64
}

type upstreamKey struct {
	id     string
	enc    []byte
	hint   string
	weight int
}

type route struct {
	provider         Provider
	model            string
	keys             []upstreamKey
	multiplier       float64
	inputPrice       float64
	outputPrice      float64
	split            bool
	inputMultiplier  float64
	outputMultiplier float64
}

type cacheEntry struct {
	at     time.Time
	routes map[string][]route
	// auto 是按倍率排好的候选池（别名 + 成本 + 支持的输入模态），由 pickAutoCandidates 算出。
	// 与 routes 同一份缓存一起刷新，auto 请求不会额外产生数据库查询。
	auto []AutoCandidate
	// capabilities 是「别名 → 能力类型」的索引，包含全部启用路由（不限 chat）。
	// 统一分派器据此在缓存内判断「这个模型该切到哪个上游 URL」，命中时不产生额外 SQL。
	capabilities map[string]capability.Code
}

type Router struct {
	pg        *pgxpool.Pool
	masterKey []byte
	ttl       time.Duration

	// 未在 model_pricing 配价格的模型，按 max(fallbackMultiplier, 全表最大倍率) 扣点，
	// 成本快照按「生效倍率 × baseCostPer1M」写入：既不免费，账单也不会虚高盈利。
	fallbackMultiplier float64
	baseCostPer1M      float64
	autoEnabled        bool

	mu       sync.Mutex
	cache    map[string]cacheEntry
	counters sync.Map // string -> *atomic.Uint64
}

func New(pg *pgxpool.Pool, masterKey []byte, ttl time.Duration, fallbackMultiplier, baseCostPer1M float64, autoEnabled bool) *Router {
	if fallbackMultiplier <= 0 || math.IsNaN(fallbackMultiplier) || math.IsInf(fallbackMultiplier, 0) {
		fallbackMultiplier = defaultFallbackMultiplier
	}
	if baseCostPer1M <= 0 || math.IsNaN(baseCostPer1M) || math.IsInf(baseCostPer1M, 0) {
		baseCostPer1M = defaultBaseCostPer1M
	}
	return &Router{
		pg:                 pg,
		masterKey:          masterKey,
		ttl:                ttl,
		fallbackMultiplier: fallbackMultiplier,
		baseCostPer1M:      baseCostPer1M,
		autoEnabled:        autoEnabled,
		cache:              make(map[string]cacheEntry),
	}
}

// Resolve 返回按优先级与加权轮询排好序的候选列表；调用方最多使用两个候选（最多重试一次）。
func (r *Router) Resolve(ctx context.Context, tenantID, model string) ([]Candidate, error) {
	routes, err := r.routesFor(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	selected := routes[model]
	if len(selected) == 0 {
		return nil, ErrNoRoute
	}

	out := make([]Candidate, 0, 4)
	for _, rt := range selected {
		if len(rt.keys) == 0 {
			continue
		}
		counterKey := tenantID + "|" + model + "|" + rt.provider.ID
		v, _ := r.counters.LoadOrStore(counterKey, &atomic.Uint64{})
		tick := v.(*atomic.Uint64).Add(1) - 1
		start := pickByWeight(rt.keys, tick)

		for i := 0; i < len(rt.keys); i++ {
			k := rt.keys[(start+i)%len(rt.keys)]
			plain, err := util.DecryptKey(r.masterKey, k.enc)
			if err != nil {
				continue
			}
			out = append(out, Candidate{
				Provider:         rt.provider,
				Model:            rt.model,
				KeyID:            k.id,
				PlainKey:         plain,
				KeyHint:          k.hint,
				Multiplier:       rt.multiplier,
				InputPrice:       rt.inputPrice,
				OutputPrice:      rt.outputPrice,
				Split:            rt.split,
				InputMultiplier:  rt.inputMultiplier,
				OutputMultiplier: rt.outputMultiplier,
			})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no decryptable upstream key")
	}
	return out, nil
}

// AvailableModels 返回该租户当前可调用的全部模型别名（去重、字典序）。
// 过滤条件与 Resolve 完全一致：只返回已启用、厂商 active、且有可用密钥的路由，
// 保证「用户端能看到的」与「实际能调通的」一一对应。
func (r *Router) AvailableModels(ctx context.Context, tenantID string) ([]string, error) {
	routes, err := r.routesFor(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(routes))
	for alias, rts := range routes {
		for _, rt := range rts {
			if len(rt.keys) > 0 {
				seen[alias] = struct{}{}
				break
			}
		}
	}
	out := make([]string, 0, len(seen))
	for alias := range seen {
		out = append(out, alias)
	}
	sort.Strings(out)
	return out, nil
}

// ModelKinds 返回该租户可调用别名的功能性质（alias → kind code），供 GET /v1/models 附带下发。
// 过滤条件与 AvailableModels / routesFor 完全一致，只是额外带出运营配置的 model_kind；
// 单独走一条轻量 SQL，不复用 routesFor 缓存，避免改动计费热路径 routesSQL 的列数与 Scan 顺序。
// 同一别名多路由时取「租户专属优先、其次优先级数字最小」的一条，与路由选择口径一致。
// 调用方应容忍查询失败（降级为不带类型字段），不阻断主列表。
func (r *Router) ModelKinds(ctx context.Context, tenantID string) (map[string]string, error) {
	rows, err := r.pg.Query(ctx, `
		SELECT DISTINCT ON (rr.model_alias) rr.model_alias, COALESCE(rr.model_kind, 'text')
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		WHERE rr.enabled = true
		  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
		  AND EXISTS (SELECT 1 FROM upstream_keys k
		              WHERE k.provider_id = p.id AND k.status = 'active')
		ORDER BY rr.model_alias, (rr.tenant_id IS NULL) ASC, rr.priority ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var alias, kind string
		if err := rows.Scan(&alias, &kind); err != nil {
			return nil, err
		}
		out[alias] = modelkind.Normalize(kind)
	}
	return out, rows.Err()
}

// ModelModalities 返回该租户可调用别名的「支持的输入模态集合」（alias → 模态代码数组）。
// 过滤条件与 AvailableModels / routesFor 完全一致，只是额外带出运营配置的 input_modalities；
// 单独走一条轻量 SQL，不复用 routesFor 缓存，避免改动计费热路径 routesSQL 的列数与 Scan 顺序。
// 同一别名多路由时取「租户专属优先、其次优先级数字最小」的一条，与路由选择口径一致。
// 读取侧用 modality.NormalizeSet 兜底（空 / 脏数据 / NULL 一律按 {text}），
// 调用方应容忍查询失败（降级为全 {text}），不阻断正常路由与计费。
func (r *Router) ModelModalities(ctx context.Context, tenantID string) (map[string][]string, error) {
	rows, err := r.pg.Query(ctx, `
		SELECT DISTINCT ON (rr.model_alias) rr.model_alias,
		       COALESCE(rr.input_modalities, ARRAY['text']::text[])
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		WHERE rr.enabled = true
		  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
		  AND EXISTS (SELECT 1 FROM upstream_keys k
		              WHERE k.provider_id = p.id AND k.status = 'active')
		ORDER BY rr.model_alias, (rr.tenant_id IS NULL) ASC, rr.priority ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var alias string
		var mods []string
		if err := rows.Scan(&alias, &mods); err != nil {
			return nil, err
		}
		out[alias] = modality.NormalizeSet(mods)
	}
	return out, rows.Err()
}

// normalizeMultiplier 把非法倍率收敛到「兜底倍率」而不是基准 1：
// 价格表里被误填成 0 / 负数的模型若按 1 倍扣点，等于把额度白送出去。
func normalizeMultiplier(m, fallback float64) float64 {
	if m <= 0 || math.IsNaN(m) || math.IsInf(m, 0) {
		return fallback
	}
	return m
}

// normalizePrice 只拦截负数与非有限值；0 是合法的（免费 / 自有模型），会保留。
func normalizePrice(p, fallbackPrice float64) float64 {
	if p < 0 || math.IsNaN(p) || math.IsInf(p, 0) {
		return fallbackPrice
	}
	return p
}

func pickByWeight(keys []upstreamKey, tick uint64) int {
	total := 0
	for _, k := range keys {
		total += k.weight
	}
	if total <= 0 {
		return 0
	}
	n := int(tick % uint64(total))
	for i, k := range keys {
		if n < k.weight {
			return i
		}
		n -= k.weight
	}
	return 0
}

// routesSQL 同时加载路由与计费三件套（点数倍率 + 输入/输出单价），随路由缓存刷新。
// 倍率按真实模型名 r.model 关联；LEFT JOIN 保证没配价格的模型仍可路由。
//
// 兜底（关键防亏）：未配价格 / 倍率被填成 0 的模型，改用 fb CTE 的值——
//
//	倍率     = max(配置下限, 价格表当前最大倍率)   ← 上架更贵模型时自动抬升
//	成本快照 = 生效倍率 × 每点成本上界             ← cost/credits 恒等于基准成本
//
// 这样「路由放行了但价格表漏配」不再等于客户照常扣点、上游成本记 0。
//
// 依赖 PostgreSQL 的 GREATEST/LEAST「忽略 NULL」语义（与 MySQL 不同）：mp 未配置时
// GREATEST(NULL, 0) = 0 → NULLIF(..., 0) = NULL → COALESCE 命中 fb.mult；
// 倍率填 0 / 负数也走同一分支。请勿改成标准 SQL 风格的 NULL 传播写法。
// $1=tenant_id  $2=兜底倍率下限  $3=每点成本上界（元/百万点）
//
// v7 分开计费：额外带出 input_multiplier / output_multiplier 两列，未回填（NULL）时为 0，
// Go 侧据此判定回退旧单倍率。fb.mult 同时取三类倍率的最大值，保证新列上架后
// 漏配价格的模型仍按最贵口径扣点，不会因为新列普遍比旧列低而降低兜底。
const routesSQL = `
		WITH fb AS (
			SELECT GREATEST($2::float8,
			                COALESCE((SELECT MAX(credit_multiplier)::float8 FROM model_pricing), 0),
			                COALESCE((SELECT MAX(input_multiplier)::float8 FROM model_pricing), 0),
			                COALESCE((SELECT MAX(output_multiplier)::float8 FROM model_pricing), 0)) AS mult,
			       $3::float8 AS cost_per_1m
		)
		SELECT r.model_alias, r.priority,
		       p.id::text, p.code, p.base_url, p.protocol, r.model,
		       k.id::text, k.encrypted_key, k.key_hint, k.weight,
		       COALESCE(NULLIF(GREATEST(mp.credit_multiplier::float8, 0), 0), fb.mult),
		       COALESCE(mp.input_price_per_1m::float8, fb.mult * fb.cost_per_1m),
		       COALESCE(mp.output_price_per_1m::float8, fb.mult * fb.cost_per_1m),
		       COALESCE(GREATEST(mp.input_multiplier::float8, 0), 0),
		       COALESCE(GREATEST(mp.output_multiplier::float8, 0), 0)
		FROM routing_rules r
		JOIN upstream_providers p ON p.id = r.provider_id AND p.status = 'active'
		JOIN upstream_keys k ON k.provider_id = p.id AND k.status = 'active'
		CROSS JOIN fb
		LEFT JOIN model_pricing mp ON mp.model = r.model
		WHERE r.enabled = true AND (r.tenant_id IS NULL OR r.tenant_id = $1)
		  AND r.capability = 'chat'
		ORDER BY (r.tenant_id IS NULL) ASC, r.priority ASC, r.model_alias ASC, k.priority ASC
	`

func (r *Router) routesFor(ctx context.Context, tenantID string) (map[string][]route, error) {
	if e, ok := r.cache[tenantID]; ok && time.Since(e.at) < r.ttl {
		return e.routes, nil
	}
	// 无连接池时（单测 / 降级）不 panic，交给调用方兜底；
	// CapabilityOf 会因此收敛为 chat，存量对话行为不变。
	if r.pg == nil {
		return nil, ErrNoRoute
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.cache[tenantID]; ok && time.Since(e.at) < r.ttl {
		return e.routes, nil
	}

	// 兜底值随参数下发给 SQL，不在 Go 里拼字符串，避免类型推断与注入问题。
	rows, err := r.pg.Query(ctx, routesSQL, tenantID, r.fallbackMultiplier, r.baseCostPer1M)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	fallbackPrice := r.fallbackMultiplier * r.baseCostPer1M
	result := make(map[string][]route)
	for rows.Next() {
		var alias, providerID, code, baseURL, protocol, model, keyID, hint string
		var priority, weight int
		var multiplier, inputPrice, outputPrice, splitIn, splitOut float64
		var enc []byte
		if err := rows.Scan(&alias, &priority, &providerID, &code, &baseURL, &protocol, &model,
			&keyID, &enc, &hint, &weight, &multiplier, &inputPrice, &outputPrice,
			&splitIn, &splitOut); err != nil {
			return nil, err
		}
		// 倍率异常值兜底：漏配价格 / 填 0 或负数时按兜底倍率处理，绝不让额度被放大或负数抵扣。
		// 成本快照为负数会让 v_usage_cost 虚高盈利，同样收敛到兜底成本。
		multiplier = normalizeMultiplier(multiplier, r.fallbackMultiplier)
		inputPrice = normalizePrice(inputPrice, fallbackPrice)
		outputPrice = normalizePrice(outputPrice, fallbackPrice)
		// 只有两列都为正才切换到分开计费；任一为 NULL/0/负数都属于「未回填」，
		// 按旧单倍率执行，保证迁移前后的灰度与回滚都安全。
		split := splitIn > 0 && splitOut > 0 && !math.IsNaN(splitIn) && !math.IsNaN(splitOut) &&
			!math.IsInf(splitIn, 0) && !math.IsInf(splitOut, 0)
		if !split {
			splitIn, splitOut = 0, 0
		}
		idx := -1
		for i := range result[alias] {
			if result[alias][i].provider.ID == providerID {
				idx = i
				break
			}
		}
		if idx < 0 {
			result[alias] = append(result[alias], route{
				provider:         Provider{ID: providerID, Code: code, BaseURL: baseURL, Protocol: protocol},
				model:            model,
				multiplier:       multiplier,
				inputPrice:       inputPrice,
				outputPrice:      outputPrice,
				split:            split,
				inputMultiplier:  splitIn,
				outputMultiplier: splitOut,
			})
			idx = len(result[alias]) - 1
		}
		result[alias][idx].keys = append(result[alias][idx].keys, upstreamKey{
			id:     keyID,
			enc:    append([]byte(nil), enc...),
			hint:   hint,
			weight: weight,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 顺带构建 auto 候选池：按当前策略加权打分排好的「别名 + 支持的输入模态」列表，
	// 与路由共用同一 TTL 缓存。ModelModalities / AutoProbeScores / LoadAutoConfig 都走
	// 独立轻量查询（与 AvailableModels 同过滤条件），任一失败都静默降级为「中性分」，
	// 仍不影响正常路由与计费；关闭开关时不给计费热路径多加查询。
	// 计费链路零改动：这里只决定候选顺序，扣点仍由 Resolve 命中的真实模型倍率决定。
	var auto []AutoCandidate
	if r.autoEnabled {
		mods, _ := r.ModelModalities(ctx, tenantID)
		probes := r.AutoProbeScores(ctx, tenantID)
		strategy, _, _ := LoadAutoConfig(ctx, r.pg)
		auto = pickAutoCandidates(result, mods, probes, strategy)
	}
	// 能力索引与路由共用同一 TTL：新增 / 停用模型、改能力类型后，最多 ROUTE_CACHE_TTL
	// 就会反映到分派器上，无需重启，也不给单次请求加查询。
	caps := r.loadCapabilityIndex(ctx, tenantID)
	r.cache[tenantID] = cacheEntry{at: time.Now(), routes: result, auto: auto, capabilities: caps}
	return result, nil
}
