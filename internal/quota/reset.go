package quota

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// DayUsage 读取租户当天的点数计数，与网关 Acquire/Settle 和用户端 /quota 同源。
// key 尚未产生（今天一次都没调用）时返回 0；只有连接级错误才返回 err。
func (l *Limiter) DayUsage(ctx context.Context, tenantID string, now time.Time) (int64, error) {
	if l == nil || l.rdb == nil {
		return 0, fmt.Errorf("quota redis is not configured")
	}
	v, err := l.rdb.Get(ctx, CreditDayKey(tenantID, now)).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if v < 0 {
		v = 0
	}
	return v, nil
}

// resetDayLua 只操作当天点数计数这一把 key，不触碰月/周期计数、RPM、并发、
// usage_logs 或账本。运营后台「重置当天用量」放行的是日额度硬闸，不是抹掉真实消费。
//
// 保留当天午夜过期：先 SET 0，再在 TTL 丢失时按 same-midnight 补 EXPIREAT，
// 避免重置后 key 变成永不过期、或跨日残留到明天。
const resetDayLua = `
local dayKey   = KEYS[1]
local midnight = tonumber(ARGV[1])
local before   = tonumber(redis.call('GET', dayKey) or '0')
redis.call('SET', dayKey, 0)
if redis.call('TTL', dayKey) < 0 then redis.call('EXPIREAT', dayKey, midnight) end
return before
`

var resetDayScript = redis.NewScript(resetDayLua)

// ResetDayUsage 把租户当天的点数计数归零，返回重置前的点数供审计与界面回显。
// 与 acquire/settle 共用 CreditDayKey 和 nextMidnight，保证日期分区与时区一致。
func (l *Limiter) ResetDayUsage(ctx context.Context, tenantID string, now time.Time) (int64, error) {
	if l == nil || l.rdb == nil {
		return 0, fmt.Errorf("quota redis is not configured")
	}
	keys := []string{CreditDayKey(tenantID, now)}
	args := []any{nextMidnight(now)}
	v, err := resetDayScript.Run(ctx, l.rdb, keys, args...).Int64()
	if err != nil {
		return 0, err
	}
	if v < 0 {
		v = 0
	}
	return v, nil
}
