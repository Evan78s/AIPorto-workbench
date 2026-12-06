package userapi

// 升级合并的 Redis 副作用：护栏 offset 注入 + 鉴权缓存失效。
//
// 放在 DB 事务提交之后执行，用 SETNX 幂等标记保证「回调重试 / 上次进程
// 退出前未做完」都只会注入一次。预热失败时标记不落，回调重试会补做。

import (
	"context"
	"fmt"
	"time"

	"aiporto/internal/auth"
	"aiporto/internal/quota"
	"github.com/redis/go-redis/v9"
)

// upgradeAppliedTTL：幂等标记保留 40 天，覆盖「月底下单、次月初支付」的跨度，
// 之后自动清理，不会永久占用 Redis。
const upgradeAppliedTTL = 40 * 24 * time.Hour

// UpgradeGuardKeyPrefix 记录「本月因升级合并注入的折算点数」。额度页读它与
// 硬闸完全同源，用于把「本月已用」拆成「真实消耗 + 升级折算」，避免用户看到
// 已用点数突然跳变却不知道原因。key 带 YYYYMM，下月自动失效。
const UpgradeGuardKeyPrefix = "gw:upgrade:guard:"

func upgradeGuardKey(tenantID string, t time.Time) string {
	return fmt.Sprintf(UpgradeGuardKeyPrefix+"%s:%s", tenantID, t.Format("200601"))
}

// applyUpgradeGuardLua 原子完成：标记幂等 + 当月计数器注入 + 折算量留痕 + 到期对齐。
// KEYS[1]=幂等标记 KEYS[2]=当月月点数计数器 KEYS[3]=当月折算量留痕
// ARGV[1]=护栏 offset ARGV[2]=下月初 unix 秒 ARGV[3]=标记 TTL 秒
const applyUpgradeGuardLua = `
if redis.call('SETNX', KEYS[1], '1') == 0 then
  return 0
end
redis.call('EXPIRE', KEYS[1], ARGV[3])
local offset = tonumber(ARGV[1])
-- 累加而非覆盖：同一租户当月可能连续升级多次，额度页要能拆出全部折算量。
-- INCRBY 对不存在的 key 会创建并设为 offset，跨月支付 offset=0 也安全。
redis.call('INCRBY', KEYS[3], offset)
redis.call('EXPIREAT', KEYS[3], ARGV[2])
if offset > 0 then
  redis.call('INCRBY', KEYS[2], offset)
  if redis.call('TTL', KEYS[2]) < 0 then
    redis.call('EXPIREAT', KEYS[2], ARGV[2])
  end
end
return 1
`

var applyUpgradeGuardScript = redis.NewScript(applyUpgradeGuardLua)

// applyUpgradeSideEffects 在订单开通后执行，自带幂等：
//  1. 清掉该租户所有 Key 的 gw:auth:v2:* 缓存，让「月上限 JOIN 新套餐」和
//     「api_keys 三列新值」立即生效，不必等 60 秒 TTL；
//  2. 仅当支付与下单同月时，往当月月点数计数器注入护栏 offset，
//     使「付 r 比例差价 → 本月拿 r 比例新增额度」。跨月支付不注入：
//     新月计数器已换 key 从 0 开始，注入上月折算量会平白少给额度。
func (a *API) applyUpgradeSideEffects(ctx context.Context, orderNo, tenantID string, m upgradeMeta) error {
	if tenantID == "" {
		return fmt.Errorf("cannot apply upgrade side effects without tenant id: %s", orderNo)
	}
	if a.rdb == nil {
		// 没有 Redis 时网关硬闸本身也不可用，护栏无从谈起；不阻塞订单开通。
		return nil
	}

	now := time.Now()
	appliedKey := "gw:upgrade:applied:" + orderNo
	monthKey := quota.CreditMonthKey(tenantID, now)
	guardKey := upgradeGuardKey(tenantID, now)

	offset := int64(0)
	if guardApplies(m, now) {
		offset = m.GuardOffset
	}
	monthReset := quota.NextMonthStart(now).Unix()

	// 先注入护栏（含幂等标记），再清缓存：保证新加载的鉴权缓存读到的是
	// 已注入后的计数器，不会出现「缓存刷新了但折算量还没写」的窗口。
	res, err := applyUpgradeGuardScript.Run(ctx, a.rdb,
		[]string{appliedKey, monthKey, guardKey},
		offset, monthReset, int64(upgradeAppliedTTL.Seconds())).Int64()
	if err != nil {
		return fmt.Errorf("apply upgrade guard: %w", err)
	}
	_ = res // 0 表示此前已注入过，属于正常幂等路径

	// 清鉴权缓存：key_hash 就是鉴权缓存键 gw:auth:v2:<hash> 的后缀。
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
	return nil
}
