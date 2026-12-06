package quota

// 计费周期：新购 / 升级的订阅带 subscriptions.period_start（支付时刻），
// 月点数计数器按「当前周期起点」派生 key，到期自动换 key、旧 key 自然过期，
// 因此升级后月用量归零、拿完整新套餐额度，无需 DEL 计数器、无需定时任务。
// 存量订阅 period_start 为 NULL 时沿用原来的自然月 YYYYMM key，行为零变化。
//
// 周期按日历月推进（1/31 → 2/28 → 3/31，月末 clamp 且始终以原始锚点为
// 基准，不累积漂移），对应用户理解的「从支付那天起算一个月」。

import (
	"fmt"
	"time"

	"aiporto/internal/auth"
)

const CreditCycleKeyPrefix = "gw:cr:cycle:"

// CreditPeriod 返回租户当前计费周期的月点数计数器 key 与周期起止时间。
// periodStart 为零值时沿用自然月；否则按日历月推进锚点。
// 网关硬闸、用户端额度页、升级补差价核算必须共用本函数，保证三者同源。
func CreditPeriod(tenantID string, periodStart, now time.Time) (key string, start, end time.Time) {
	if periodStart.IsZero() {
		s := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		return CreditMonthKey(tenantID, now), s, s.AddDate(0, 1, 0)
	}
	s, e := cycleBounds(periodStart, now)
	return fmt.Sprintf(CreditCycleKeyPrefix+"%s:%d", tenantID, s.Unix()), s, e
}

// creditPeriodForIdentity 给 Acquire / Settle 用：把 Identity 上的 unix 锚点
// 转成时间，返回计数器 key 与周期结束的 unix 秒（Lua 的 EXPIREAT）。
func creditPeriodForIdentity(id auth.Identity, now time.Time) (string, int64) {
	var anchor time.Time
	if id.PeriodStartUnix > 0 {
		anchor = time.Unix(id.PeriodStartUnix, 0)
	}
	key, _, end := CreditPeriod(id.TenantID, anchor, now)
	return key, end.Unix()
}

// cycleBounds 求 now 落在锚点之后的第几个日历月周期，返回该周期起止。
func cycleBounds(anchor, now time.Time) (start, end time.Time) {
	anchor = anchor.In(now.Location())
	if !now.After(anchor) {
		// 时钟回拨 / 未来锚点：直接用第一个周期，避免给出过去的时间段。
		return anchor, addCalendarMonth(anchor, 1)
	}
	months := (now.Year()-anchor.Year())*12 + int(now.Month()-anchor.Month())
	if months < 0 {
		months = 0
	}
	s := addCalendarMonth(anchor, months)
	if s.After(now) {
		months--
		if months < 0 {
			months = 0
		}
		s = addCalendarMonth(anchor, months)
	}
	e := addCalendarMonth(anchor, months+1)
	if !e.After(s) {
		e = s.AddDate(0, 1, 0)
	}
	return s, e
}

// addCalendarMonth 从原始锚点加 n 个日历月，目标月没有该日时 clamp 到月末。
// Go 的 AddDate 会把 1/31 + 1 个月算成 3/3；这里按「目标月第一天 +
// min(原日, 目标月月末)」显式处理，且始终以 anchor 为基准，不逐月累积。
func addCalendarMonth(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	first := time.Date(y, m+time.Month(n), 1,
		t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	lastDay := first.AddDate(0, 1, -1).Day()
	day := d
	if day > lastDay {
		day = lastDay
	}
	return time.Date(first.Year(), first.Month(), day,
		t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
}
