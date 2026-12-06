package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"aiporto/internal/store"
	"aiporto/internal/util"
)

var ErrUnauthorized = errors.New("unauthorized")

const keyPrefix = "sk-wb-"

// AuthCacheKeyPrefix 是鉴权结果缓存键前缀，完整键为 <prefix><key_hash>。
// 导出给 internal/userapi 在「套餐升级合并」后主动失效缓存：升级改了
// subscriptions.plan_id、period_start 与 api_keys 的限额三列，若等 60 秒
// 缓存 TTL 自然过期，用户升级后短时间内仍按旧额度、旧周期被拦。
// v3 起 Identity 带计费周期锚点，换前缀让升级前的旧缓存自然失效，
// 否则旧缓存反序列化出 period_start=0，会退回自然月计数器 key。
const AuthCacheKeyPrefix = "gw:auth:v3:"

type Identity struct {
	KeyID              string `json:"key_id"`
	TenantID           string `json:"tenant_id"`
	RpmLimit           int    `json:"rpm"`
	ConcurrencyLimit   int    `json:"conc"`
	DailyTokenLimit    int64  `json:"daily"`   // 语义：每日点数额度
	MonthlyCreditLimit int64  `json:"monthly"` // 语义：月度点数额度，0 = 不限制
	// PeriodStartUnix 是当前订阅计费周期锚点（支付时刻）的 unix 秒。
	// 0 / NULL 表示存量订阅，quota.CreditPeriod 会沿用自然月，行为不变。
	PeriodStartUnix int64 `json:"period_start,omitempty"`
}

type Authenticator struct {
	store  *store.Store
	pepper []byte
	ttl    time.Duration
}

func New(s *store.Store, pepper []byte, ttl time.Duration) *Authenticator {
	return &Authenticator{store: s, pepper: pepper, ttl: ttl}
}

// Authenticate 只接受 sk-wb- 前缀的 key，并且只比对 HMAC 摘要，不接触明文存储。
func (a *Authenticator) Authenticate(ctx context.Context, header string) (Identity, error) {
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if !strings.HasPrefix(token, keyPrefix) || len(token) <= len(keyPrefix)+3 {
		return Identity{}, ErrUnauthorized
	}

	hash := util.HashKey(a.pepper, token)
	cacheKey := AuthCacheKeyPrefix + hash
	if raw, err := a.store.RDB.Get(ctx, cacheKey).Bytes(); err == nil {
		var cached Identity
		if json.Unmarshal(raw, &cached) == nil && cached.KeyID != "" {
			return cached, nil
		}
	}

	var id Identity
	var expiresAt, periodStart *time.Time
	// 月度点数额度直接来自当前订阅的套餐，实时 JOIN 读取：
	// 不用改 api_keys 表、不用改支付开通流程，后台调整套餐额度后立即生效（随鉴权缓存 TTL）。
	// 列名沿用 monthly_token_limit 是历史兼容，语义已是「点数」。
	// period_start 为 NULL 时表示存量订阅，仍按自然月计周期。
	err := a.store.PG.QueryRow(ctx, `
		SELECT k.id::text, k.tenant_id::text, k.rpm_limit, k.concurrency_limit,
		       k.daily_token_limit, COALESCE(p.monthly_token_limit, 0)::bigint,
		       k.expires_at, s.period_start
		FROM api_keys k
		LEFT JOIN subscriptions s ON s.tenant_id = k.tenant_id AND s.status = 'active'
		LEFT JOIN plans p ON p.id = s.plan_id
		WHERE k.key_hash = $1 AND k.status = 'active'
	`, hash).Scan(&id.KeyID, &id.TenantID, &id.RpmLimit, &id.ConcurrencyLimit,
		&id.DailyTokenLimit, &id.MonthlyCreditLimit, &expiresAt, &periodStart)
	if err != nil {
		// 包括 pgx.ErrNoRows 在内，一律按未授权处理，不泄露 key 是否存在。
		return Identity{}, fmt.Errorf("%w: %v", ErrUnauthorized, err)
	}
	if expiresAt != nil && expiresAt.Before(time.Now()) {
		return Identity{}, ErrUnauthorized
	}
	if periodStart != nil {
		id.PeriodStartUnix = periodStart.Unix()
	}

	if raw, err := json.Marshal(id); err == nil {
		_ = a.store.RDB.Set(ctx, cacheKey, raw, a.ttl).Err()
	}
	return id, nil
}
