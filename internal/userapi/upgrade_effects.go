package userapi

// 升级合并的 Redis 副作用：幂等标记 + 鉴权缓存失效。
// 新口径下月计数器按 subscriptions.period_start 派生 key，升级后 key 自然
// 更换、旧 key 到期过期，月用量归零、给完整新套餐额度，不再需要注入护栏，
// 也不再有 upgrade_guard 折算量留痕。
// 放在 DB 事务提交之后执行；失败时不落标记，支付回调重试会补做。

import (
	"context"
	"fmt"
	"time"

	"aiporto/internal/auth"
)

// upgradeAppliedTTL：幂等标记保留 40 天，覆盖「月底下单、次月初支付」的跨度，
// 之后自动清理，不会永久占用 Redis。
const upgradeAppliedTTL = 40 * 24 * time.Hour

// applyUpgradeSideEffects 在订单开通后执行：
//  1. 清掉该租户所有 Key 的 gw:auth:v3:* 缓存，让「月上限 JOIN 新套餐」、
//     「api_keys 三列新值」与「新的计费周期起点」立即生效，不必等 60 秒 TTL；
//  2. 落 SETNX 幂等标记，避免回调重试重复执行。
//
// 顺序上先清缓存再落标记：清缓存失败时不落标记，重试会补做，不会出现
// 「标记已落但缓存仍是旧的、只能等 TTL」的窗口。
func (a *API) applyUpgradeSideEffects(ctx context.Context, orderNo, tenantID string, _ upgradeMeta) error {
	if tenantID == "" {
		return fmt.Errorf("cannot apply upgrade side effects without tenant id: %s", orderNo)
	}
	if a.rdb == nil {
		// 没有 Redis 时网关硬闸本身也不可用；不阻塞订单开通。
		return nil
	}

	rows, err := a.pg.Query(ctx, `
		SELECT key_hash FROM api_keys WHERE tenant_id=$1 AND status='active'`, tenantID)
	if err != nil {
		return fmt.Errorf("list key hashes for cache invalidation: %w", err)
	}
	defer rows.Close()
	cacheKeys := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return fmt.Errorf("scan key hash: %w", err)
		}
		cacheKeys = append(cacheKeys, auth.AuthCacheKeyPrefix+h)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate key hashes: %w", err)
	}
	if len(cacheKeys) > 0 {
		if err := a.rdb.Del(ctx, cacheKeys...).Err(); err != nil {
			return fmt.Errorf("invalidate auth cache: %w", err)
		}
	}

	appliedKey := "gw:upgrade:applied:" + orderNo
	if err := a.rdb.SetNX(ctx, appliedKey, "1", upgradeAppliedTTL).Err(); err != nil {
		return fmt.Errorf("mark upgrade applied: %w", err)
	}
	return nil
}
