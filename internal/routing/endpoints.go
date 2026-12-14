package routing

import (
	"context"
	"errors"

	"aiporto/internal/capability"
	"aiporto/internal/modelkind"
	"aiporto/internal/util"
)

// ErrCapabilityNoRoute 表示某个能力下找不到可用路由（含没有可解密的上游 Key）。
var ErrCapabilityNoRoute = errors.New("no route for capability")

// EndpointCandidate 是能力端点解析出的一条候选。
// 与对话链路的 Candidate 完全分离：不带 token 倍率 / 价格快照，
// 只带「相对 base_url 的路径覆盖模板」与「按次点数」。
type EndpointCandidate struct {
	Provider       Provider
	Model          string
	KeyID          string
	PlainKey       []byte
	Alias          string
	EndpointPath   string
	CreditsPerCall int64
}

// capabilityRoutesSQL 按 (能力, 别名) 取启用路由与可用密钥。
// 与 routesSQL 的关键差异：这里按 capability 过滤，且不使用 model_pricing；
// 计费走按次点数，绝不让生图 / 生视频路由进入 chat 的 token 计费热路径。
// $3 为空时返回该能力下全部启用路由（按优先级），供任务查询 / 取消取默认通道。
const capabilityRoutesSQL = `
	SELECT rr.model_alias, rr.model, COALESCE(rr.endpoint_path, ''), rr.credits_per_call,
	       p.id::text, p.code, p.base_url, p.protocol, k.id::text, k.encrypted_key
	FROM routing_rules rr
	JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
	JOIN upstream_keys k ON k.provider_id = p.id AND k.status = 'active'
	WHERE rr.enabled = true
	  AND rr.capability = $2::text
	  AND ($3::text = '' OR rr.model_alias = $3)
	  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
	  AND (k.tenant_id IS NULL OR k.tenant_id = rr.tenant_id)
	ORDER BY (rr.tenant_id IS NULL) ASC, rr.priority ASC, rr.model_alias ASC, k.priority ASC`

// CapabilityModel 是 /v1/models 与用户端「可用模型」用来说明「这个模型该调哪个端点」的一行。
type CapabilityModel struct {
	Alias          string
	Capability     string
	Endpoint       string
	Kind           string
	CreditsPerCall int64
}

// capabilityModelsSQL 列出非 chat 能力的可用别名，过滤条件与 AvailableModels 一致。
// 只加 capability 维度，不改 routesSQL 计费热路径。
const capabilityModelsSQL = `
	SELECT DISTINCT ON (rr.model_alias) rr.model_alias,
	       COALESCE(rr.capability, 'chat'), COALESCE(rr.model_kind, 'text'), rr.credits_per_call
	FROM routing_rules rr
	JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
	WHERE rr.enabled = true
	  AND rr.capability <> 'chat'
	  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
	  AND EXISTS (SELECT 1 FROM upstream_keys k
	              WHERE k.provider_id = p.id AND k.status = 'active')
	ORDER BY rr.model_alias, (rr.tenant_id IS NULL) ASC, rr.priority ASC`

// CapabilityModels 返回非对话能力的别名及其对外端点；查询失败时返回空切片，
// 不阻断 /v1/models 主列表（与 ModelKinds 的降级口径一致）。
func (r *Router) CapabilityModels(ctx context.Context, tenantID string) []CapabilityModel {
	out := []CapabilityModel{}
	if r.pg == nil {
		return out
	}
	rows, err := r.pg.Query(ctx, capabilityModelsSQL, tenantID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var m CapabilityModel
		if err := rows.Scan(&m.Alias, &m.Capability, &m.Kind, &m.CreditsPerCall); err != nil {
			return out
		}
		code := capability.Normalize(m.Capability)
		m.Capability = string(code)
		m.Endpoint = capability.ExternalPath(code, capability.OpCreate)
		m.Kind = modelkind.Normalize(m.Kind)
		out = append(out, m)
	}
	return out
}

// ResolveCapability 返回按优先级排好的能力端点候选。
// 独立轻量 SQL，不复用 routesFor 缓存（能力端点调用频次低，且不能污染计费缓存）。
// 明文 Key 只在内存里存在到请求结束，调用方必须 clear。
func (r *Router) ResolveCapability(ctx context.Context, tenantID string, cap capability.Code, alias string) ([]EndpointCandidate, error) {
	code := capability.Normalize(string(cap))
	if capability.IsChat(code) {
		return nil, errors.New("chat capability must go through Resolve")
	}
	if r.pg == nil {
		return nil, ErrCapabilityNoRoute
	}
	rows, err := r.pg.Query(ctx, capabilityRoutesSQL, tenantID, string(code), alias)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EndpointCandidate{}
	for rows.Next() {
		var c EndpointCandidate
		var enc []byte
		if err := rows.Scan(&c.Alias, &c.Model, &c.EndpointPath, &c.CreditsPerCall,
			&c.Provider.ID, &c.Provider.Code, &c.Provider.BaseURL, &c.Provider.Protocol,
			&c.KeyID, &enc); err != nil {
			return nil, err
		}
		plain, err := util.DecryptKey(r.masterKey, enc)
		if err != nil {
			continue
		}
		c.PlainKey = plain
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrCapabilityNoRoute
	}
	return out, nil
}
