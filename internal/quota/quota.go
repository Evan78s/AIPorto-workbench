package quota

import (
	"context"
	"fmt"
	"math"
	"time"

	"aiporto/internal/auth"
	"github.com/redis/go-redis/v9"
)

// 单次请求的「输出 token 预扣估算」口径。proxy 取 min(max_tokens, Cap)，
// 未传 max_tokens 时用 Default；userapi 的额度诊断复用同一组常量，保证
// 页面提示的预扣点数与网关 Lua 里的 estCredits 同源，不会出现两处硬编码漂移。
const (
	PreEstimateOutputDefault = 512
	PreEstimateOutputCap     = 4096
)

// safeMultiplier 把非法倍率收敛到基准 1（绝不返回 0，那等于白送额度）。
func safeMultiplier(m float64) float64 {
	if m <= 0 || math.IsNaN(m) || math.IsInf(m, 0) {
		return 1
	}
	return m
}

// capCredits 统一做向上取整与 int 溢出封顶，两个估算函数共用。
func capCredits(credits float64) int {
	maxInt := int(^uint(0) >> 1)
	// 极大倍率不能溢出成负数，否则会绕过额度判断；封顶后 Lua 会以额度不足
	// 或安全错误拒绝请求，而不是放行。
	if credits >= float64(maxInt) || math.IsInf(credits, 0) || math.IsNaN(credits) {
		return maxInt
	}
	return int(credits)
}

// EstimateCredits 把 token 估算量按模型倍率折算成点数（旧单倍率口径）。
// 倍率 <= 0 或非法值一律按基准 1 处理；结果向上取整，保证预扣只多不少。
func EstimateCredits(tokens int, multiplier float64) int {
	if tokens <= 0 {
		return 0
	}
	return capCredits(math.Ceil(float64(tokens) * safeMultiplier(multiplier)))
}

// EstimateCreditsSplit 是「输入 / 输出分开计费」的点数估算：
//
//	credits = ceil(输入 token × m_in + 输出 token × m_out)
//
// m_in / m_out 与客户价列的语义一致（每 1 token 扣多少点）。
// 两个倍率都必须 > 0 才会进入分开计费；routing 用 NULL/0 判定回退旧口径，
// 所以这里保留 safeMultiplier 只是防御非法值，不构成业务分支。
func EstimateCreditsSplit(inputTokens, outputTokens int, mIn, mOut float64) int {
	in, out := 0, 0
	if inputTokens > 0 {
		in = inputTokens
	}
	if outputTokens > 0 {
		out = outputTokens
	}
	if in == 0 && out == 0 {
		return 0
	}
	return capCredits(math.Ceil(float64(in)*safeMultiplier(mIn) + float64(out)*safeMultiplier(mOut)))
}

// acquireScript 在一个 Lua 脚本内原子完成：RPM 计数、并发占位、
// 每日点数预扣、每月点数预扣。任何一项超限都回滚已做的变更。
//
// 重要：KEYS[3]/KEYS[4] 存的是「点数」而非原始 token，且换成新的 gw:cr:* 键名，
// 避免升级瞬间旧 gw:tok:* 里的 token 计数与新点数计数混在一起。
// 点数键前缀与旧版 gw:tok:*（token 计数）刻意不同，升级瞬间不会把两种口径混在一起。
// 键前缀与生成函数导出给 internal/userapi 复用：用户端的「额度与用量」必须
// 与网关硬闸读同一批 Redis key，否则展示的已用量会和 429 判定对不上。
//
// 额度归属：月点数本来就是租户级；日 / RPM / 并发原先按 KeyID 分区，导致
// 同一租户多把 Key 各自一份额度、数值还可能不同，日额度更被放大成 N 份。
// 现在四个维度统一按 tenantID 分区，一个账户只有一份额度。前缀加 2 与旧的
// 按 Key 计数器区分，避免切换瞬间把两种口径混读；旧键会在 TTL 内自然过期。
const (
	CreditDayKeyPrefix   = "gw:cr:day2:"
	CreditMonthKeyPrefix = "gw:cr:month:"
	RPMKeyPrefix         = "gw:rpm2:"
	ConcKeyPrefix        = "gw:conc2:"
)

// 内部别名：保留旧包名引用，避免改动 Lua 与既有测试。
const (
	creditDayKeyPrefix   = CreditDayKeyPrefix
	creditMonthKeyPrefix = CreditMonthKeyPrefix
)

// CreditDayKey 按「租户 ID + 网关容器本地时区的日期」分区，与 Acquire/Settle 完全一致。
func CreditDayKey(tenantID string, t time.Time) string {
	return fmt.Sprintf(CreditDayKeyPrefix+"%s:%s", tenantID, t.Format("20060102"))
}

// CreditMonthKey 按「租户 ID + 网关容器本地时区的月份」分区，是租户级硬闸。
func CreditMonthKey(tenantID string, t time.Time) string {
	return fmt.Sprintf(CreditMonthKeyPrefix+"%s:%s", tenantID, t.Format("200601"))
}

// RPMKey / ConcKey 同样按租户 ID 分区，与 Acquire/Settle 完全一致。
func RPMKey(tenantID string) string  { return RPMKeyPrefix + tenantID }
func ConcKey(tenantID string) string { return ConcKeyPrefix + tenantID }

// NextMidnight / NextMonthStart 按网关容器的本地时区计算重置点，
// 与 Lua 里的 EXPIREAT 时间一致，供用户端展示「什么时候恢复」。
func NextMidnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
}

func NextMonthStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
}

const acquireLua = `
local rpmKey     = KEYS[1]
local concKey    = KEYS[2]
local dayKey     = KEYS[3]
local monthKey   = KEYS[4]
local rpmLimit   = tonumber(ARGV[1])
local concLimit  = tonumber(ARGV[2])
local dayLimit   = tonumber(ARGV[3])
local reqID      = ARGV[4]
local now        = tonumber(ARGV[5])
local estCredits = tonumber(ARGV[6])
local midnight   = tonumber(ARGV[7])
local monthLimit = tonumber(ARGV[8])
local monthReset = tonumber(ARGV[9])

local function rollbackRPM()
  redis.call('DECR', rpmKey)
end
local function rollbackConc()
  redis.call('ZREM', concKey, reqID)
end

local rpm = redis.call('INCR', rpmKey)
if rpm == 1 then redis.call('EXPIRE', rpmKey, 60) end
if rpmLimit > 0 and rpm > rpmLimit then
  rollbackRPM()
  local ttl = redis.call('TTL', rpmKey)
  if ttl < 0 then ttl = 60 end
  return {0, 'rpm', ttl}
end

redis.call('ZREMRANGEBYSCORE', concKey, '-inf', now - 3600000)
local conc = redis.call('ZCARD', concKey)
if concLimit > 0 and conc >= concLimit then
  rollbackRPM()
  return {0, 'concurrency', 60}
end
redis.call('ZADD', concKey, now, reqID)
redis.call('PEXPIRE', concKey, 3600000)

-- 每日点数：超限则回滚 RPM 与并发占位
if estCredits > 0 then
  if dayLimit > 0 then
    local used = tonumber(redis.call('GET', dayKey) or '0')
    if used + estCredits > dayLimit then
      rollbackRPM()
      rollbackConc()
      local ttl = redis.call('TTL', dayKey)
      if ttl < 0 then ttl = midnight - math.floor(now / 1000) end
      if ttl < 1 then ttl = 1 end
      return {0, 'daily_credits', math.floor(ttl)}
    end
  end
  redis.call('INCRBY', dayKey, estCredits)
  if redis.call('TTL', dayKey) < 0 then redis.call('EXPIREAT', dayKey, midnight) end
end

-- 每月点数：真正的额度硬闸，超额直接 429，不再只展示不拦
if estCredits > 0 then
  if monthLimit > 0 then
    local used = tonumber(redis.call('GET', monthKey) or '0')
    if used + estCredits > monthLimit then
      rollbackRPM()
      rollbackConc()
      redis.call('DECRBY', dayKey, estCredits)
      local ttl = redis.call('TTL', monthKey)
      if ttl < 0 then ttl = monthReset - math.floor(now / 1000) end
      if ttl < 1 then ttl = 1 end
      return {0, 'monthly_credits', math.floor(ttl)}
    end
  end
  redis.call('INCRBY', monthKey, estCredits)
  if redis.call('TTL', monthKey) < 0 then redis.call('EXPIREAT', monthKey, monthReset) end
end
return {1, 'ok', 0}
`

var acquireScript = redis.NewScript(acquireLua)

// settleScript 释放并发占位，并把日/月点数预扣量一起校正为真实用量。
const settleLua = `
local dayKey     = KEYS[1]
local concKey    = KEYS[2]
local monthKey   = KEYS[3]
local reqID      = ARGV[1]
local estCredits = tonumber(ARGV[2])
local actCredits = tonumber(ARGV[3])
local midnight   = tonumber(ARGV[4])
local monthReset = tonumber(ARGV[5])

redis.call('ZREM', concKey, reqID)
local delta = actCredits - estCredits
if delta ~= 0 then
  redis.call('INCRBY', dayKey, delta)
  redis.call('INCRBY', monthKey, delta)
end
if redis.call('TTL', dayKey) < 0 then redis.call('EXPIREAT', dayKey, midnight) end
if redis.call('TTL', monthKey) < 0 then redis.call('EXPIREAT', monthKey, monthReset) end
local v = tonumber(redis.call('GET', dayKey) or '0')
if v < 0 then redis.call('SET', dayKey, 0, 'KEEPTTL') end
v = tonumber(redis.call('GET', monthKey) or '0')
if v < 0 then redis.call('SET', monthKey, 0, 'KEEPTTL') end
return v
`

var settleScript = redis.NewScript(settleLua)

type Decision struct {
	Allowed    bool
	Reason     string
	RetryAfter int
}

type Limiter struct {
	rdb redis.UniversalClient
}

func New(rdb redis.UniversalClient) *Limiter {
	return &Limiter{rdb: rdb}
}

// Acquire 的 estimate 是 token 估算量，multiplier 是本次解析到的真实模型倍率。
// 旧单倍率口径：model_pricing.input_multiplier / output_multiplier 任一为 NULL 时走这里。
func (l *Limiter) Acquire(ctx context.Context, id auth.Identity, reqID string, estimate int, multiplier float64) (Decision, error) {
	return l.acquireCredits(ctx, id, reqID, EstimateCredits(estimate, multiplier))
}

// AcquireSplit 是分开计费口径的预扣：输入与输出 token 分别估算、分别乘各自倍率。
// Lua 脚本本身不关心倍率，只看折算后的点数，因此与 Acquire 共用同一段执行逻辑。
func (l *Limiter) AcquireSplit(ctx context.Context, id auth.Identity, reqID string,
	estimateIn, estimateOut int, mIn, mOut float64) (Decision, error) {
	return l.acquireCredits(ctx, id, reqID, EstimateCreditsSplit(estimateIn, estimateOut, mIn, mOut))
}

// AcquireFixedCredits 是「按次固定点数」能力的预扣入口（生图 / 创建视频任务）。
// 与 token 倍率无关：直接把运营配置的点数交给同一段 Lua，日 / 月额度闸、RPM、
// 并发占位完全一致；结算时用 SettleCredits(bg, id, reqID, hold, actual) 校正。
// 上游失败时 actual=0，预扣全额退回；成功时 actual=hold。
func (l *Limiter) AcquireFixedCredits(ctx context.Context, id auth.Identity, reqID string, credits int) (Decision, error) {
	return l.acquireCredits(ctx, id, reqID, credits)
}

func (l *Limiter) acquireCredits(ctx context.Context, id auth.Identity, reqID string, estCredits int) (Decision, error) {
	now := time.Now()
	midnight := nextMidnight(now)
	monthKey, monthReset := creditPeriodForIdentity(id, now)
	keys := []string{
		RPMKey(id.TenantID),
		ConcKey(id.TenantID),
		CreditDayKey(id.TenantID, now),
		monthKey,
	}
	args := []any{id.RpmLimit, id.ConcurrencyLimit, id.DailyTokenLimit, reqID,
		now.UnixMilli(), estCredits, midnight, id.MonthlyCreditLimit, monthReset}

	vals, err := acquireScript.Run(ctx, l.rdb, keys, args...).Slice()
	if err != nil {
		return Decision{}, err
	}
	if len(vals) < 3 {
		return Decision{}, fmt.Errorf("unexpected acquire result length %d", len(vals))
	}
	ok, _ := vals[0].(int64)
	reason, _ := vals[1].(string)
	retry, _ := vals[2].(int64)
	return Decision{Allowed: ok == 1, Reason: reason, RetryAfter: int(retry)}, nil
}

// Settle 使用 context.Background()，因为客户端断开后 request context 可能已取消。
//
// holdMultiplier 必须是 Acquire 时实际用于预扣的倍率（candidates[0]），
// actualMultiplier 是请求最终命中的候选倍率（故障转移时可能与前者不同）。
// 若两者混用同一个倍率重算预扣量，delta 会多退/少退一个差额，日、月计数器
// 会永久残留这部分点数，表现为「额度没用多少却开始 429」。
func (l *Limiter) Settle(ctx context.Context, id auth.Identity, reqID string, estimate, actual int, holdMultiplier, actualMultiplier float64) {
	hold, act := settleCredits(estimate, actual, holdMultiplier, actualMultiplier)
	l.settleWithCredits(ctx, id, reqID, hold, act)
}

// SettleSplit 是分开计费口径的结算。故障转移时预扣用的是首个候选的两组倍率，
// 实际命中的可能是另一组；两组分别折算，delta 才不会在日/月计数器里残留点数。
func (l *Limiter) SettleSplit(ctx context.Context, id auth.Identity, reqID string,
	estimateIn, estimateOut, actualIn, actualOut int,
	holdMIn, holdMOut, usedMIn, usedMOut float64) {
	hold := EstimateCreditsSplit(estimateIn, estimateOut, holdMIn, holdMOut)
	act := EstimateCreditsSplit(actualIn, actualOut, usedMIn, usedMOut)
	l.settleWithCredits(ctx, id, reqID, hold, act)
}

// SettleCredits 直接传入已经折算好的预扣点数与实际点数。代理层在故障转移
// 跨越「新旧两种计费口径」的候选时用这个入口：预扣按当时的口径算，实际按
// 最终命中的口径算，两者可以不同，delta 仍然精确。
func (l *Limiter) SettleCredits(ctx context.Context, id auth.Identity, reqID string, holdCredits, actCredits int) {
	l.settleWithCredits(ctx, id, reqID, holdCredits, actCredits)
}

func (l *Limiter) settleWithCredits(ctx context.Context, id auth.Identity, reqID string, holdCredits, actCredits int) {
	now := time.Now()
	midnight := nextMidnight(now)
	monthKey, monthReset := creditPeriodForIdentity(id, now)
	keys := []string{
		CreditDayKey(id.TenantID, now),
		ConcKey(id.TenantID),
		monthKey,
	}
	args := []any{reqID, holdCredits, actCredits, midnight, monthReset}
	_, _ = settleScript.Run(ctx, l.rdb, keys, args...).Result()
}

// settleCredits 把「当初预扣的量」与「实际用量」分别按各自的倍率折算。
// 故障转移时 Acquire 用的是首个候选的倍率，实际命中的可能是另一个；
// 二者共用一个倍率会让 delta 算错，日/月计数器永久残留或退回点数。
func settleCredits(estimate, actual int, holdMultiplier, actualMultiplier float64) (int, int) {
	return EstimateCredits(estimate, holdMultiplier), EstimateCredits(actual, actualMultiplier)
}

func nextMidnight(t time.Time) int64 { return NextMidnight(t).Unix() }
