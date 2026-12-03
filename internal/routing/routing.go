package routing

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"aiporto/internal/util"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNoRoute = errors.New("no route for model")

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
	// Multiplier 是该真实模型的点数倍率，InputPrice/OutputPrice 是写用量日志时的价格快照。
	Multiplier  float64
	InputPrice  float64
	OutputPrice float64
}

type upstreamKey struct {
	id     string
	enc    []byte
	hint   string
	weight int
}

type route struct {
	provider    Provider
	model       string
	keys        []upstreamKey
	multiplier  float64
	inputPrice  float64
	outputPrice float64
}

type cacheEntry struct {
	at     time.Time
	routes map[string][]route
}

type Router struct {
	pg        *pgxpool.Pool
	masterKey []byte
	ttl       time.Duration

	mu       sync.Mutex
	cache    map[string]cacheEntry
	counters sync.Map // string -> *atomic.Uint64
}

func New(pg *pgxpool.Pool, masterKey []byte, ttl time.Duration) *Router {
	return &Router{
		pg:        pg,
		masterKey: masterKey,
		ttl:       ttl,
		cache:     make(map[string]cacheEntry),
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
				Provider:    rt.provider,
				Model:       rt.model,
				KeyID:       k.id,
				PlainKey:    plain,
				KeyHint:     k.hint,
				Multiplier:  rt.multiplier,
				InputPrice:  rt.inputPrice,
				OutputPrice: rt.outputPrice,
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

// normalizeMultiplier 把非法倍率收敛到基准 1，防止额度被放大或被负数抵扣。
func normalizeMultiplier(m float64) float64 {
	if m <= 0 || math.IsNaN(m) || math.IsInf(m, 0) {
		return 1
	}
	return m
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

// routesSQL 同时加载路由与计费三件套（点数倍率 + 输入/输出单价），
// 随路由缓存刷新，避免每次请求再查库。倍率按真实模型名 r.model 关联；
// LEFT JOIN 保证没配价格的模型仍可路由，只是倍率按 1、费用按 0。
const routesSQL = `
		SELECT r.model_alias, r.priority,
		       p.id::text, p.code, p.base_url, p.protocol, r.model,
		       k.id::text, k.encrypted_key, k.key_hint, k.weight,
		       COALESCE(mp.credit_multiplier, 1)::float8,
		       COALESCE(mp.input_price_per_1m, 0)::float8,
		       COALESCE(mp.output_price_per_1m, 0)::float8
		FROM routing_rules r
		JOIN upstream_providers p ON p.id = r.provider_id AND p.status = 'active'
		JOIN upstream_keys k ON k.provider_id = p.id AND k.status = 'active'
		LEFT JOIN model_pricing mp ON mp.model = r.model
		WHERE r.enabled = true AND (r.tenant_id IS NULL OR r.tenant_id = $1)
		ORDER BY (r.tenant_id IS NULL) ASC, r.priority ASC, r.model_alias ASC, k.priority ASC
	`

func (r *Router) routesFor(ctx context.Context, tenantID string) (map[string][]route, error) {
	if e, ok := r.cache[tenantID]; ok && time.Since(e.at) < r.ttl {
		return e.routes, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.cache[tenantID]; ok && time.Since(e.at) < r.ttl {
		return e.routes, nil
	}

	rows, err := r.pg.Query(ctx, routesSQL, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make(map[string][]route)
	for rows.Next() {
		var alias, providerID, code, baseURL, protocol, model, keyID, hint string
		var priority, weight int
		var multiplier, inputPrice, outputPrice float64
		var enc []byte
		if err := rows.Scan(&alias, &priority, &providerID, &code, &baseURL, &protocol, &model,
			&keyID, &enc, &hint, &weight, &multiplier, &inputPrice, &outputPrice); err != nil {
			return nil, err
		}
		// 倍率异常值兜底：不配价格 / 填 0 或负数时按基准 1 处理，绝不让额度被放大或负数抵扣。
		multiplier = normalizeMultiplier(multiplier)
		idx := -1
		for i := range result[alias] {
			if result[alias][i].provider.ID == providerID {
				idx = i
				break
			}
		}
		if idx < 0 {
			result[alias] = append(result[alias], route{
				provider:    Provider{ID: providerID, Code: code, BaseURL: baseURL, Protocol: protocol},
				model:       model,
				multiplier:  multiplier,
				inputPrice:  inputPrice,
				outputPrice: outputPrice,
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

	r.cache[tenantID] = cacheEntry{at: time.Now(), routes: result}
	return result, nil
}
