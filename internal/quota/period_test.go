package quota

import (
	"strings"
	"testing"
	"time"
)

var cst = time.FixedZone("CST", 8*3600)

// 存量订阅（period_start 为 NULL）必须继续用自然月 YYYYMM key，行为零变化。
func TestCreditPeriodNaturalMonthWhenNoAnchor(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, cst)
	key, start, end := CreditPeriod("t1", time.Time{}, now)
	if !strings.HasPrefix(key, CreditMonthKeyPrefix) || !strings.HasSuffix(key, ":202612") {
		t.Errorf("存量订阅应沿用自然月 key, got %q", key)
	}
	if start.Day() != 1 || start.Hour() != 0 || start.Month() != time.December {
		t.Errorf("周期起点应为当月 1 号零点, got %v", start)
	}
	wantEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, cst)
	if !end.Equal(wantEnd) {
		t.Errorf("周期结束 = %v, want %v", end, wantEnd)
	}
}

// 新购 / 升级订阅按支付时刻起算一个日历月。
func TestCreditPeriodAnchoredToPaymentTime(t *testing.T) {
	anchor := time.Date(2026, 12, 6, 14, 27, 0, 0, cst)
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, cst)
	key, start, end := CreditPeriod("t1", anchor, now)
	if !strings.HasPrefix(key, CreditCycleKeyPrefix) {
		t.Errorf("有锚点订阅应使用 cycle key, got %q", key)
	}
	if !start.Equal(anchor) {
		t.Errorf("周期起点 = %v, want 支付时刻 %v", start, anchor)
	}
	wantEnd := time.Date(2027, 1, 6, 14, 27, 0, 0, cst)
	if !end.Equal(wantEnd) {
		t.Errorf("周期结束 = %v, want %v", end, wantEnd)
	}
}

// 跨周期必须换 key：升级后月用量归零正是靠这一点，不需要 DEL 计数器。
func TestCreditPeriodKeyChangesAtBoundary(t *testing.T) {
	anchor := time.Date(2026, 12, 6, 14, 27, 0, 0, cst)
	before := time.Date(2027, 1, 6, 14, 26, 59, 0, cst)
	after := time.Date(2027, 1, 6, 14, 27, 0, 0, cst)
	k1, _, e1 := CreditPeriod("t1", anchor, before)
	k2, s2, e2 := CreditPeriod("t1", anchor, after)
	if k1 == k2 {
		t.Error("跨周期必须换 key，否则升级后用量不会归零")
	}
	if !s2.Equal(e1) {
		t.Errorf("第二周期起点应紧接第一周期结束: %v / %v", s2, e1)
	}
	wantE2 := time.Date(2027, 2, 6, 14, 27, 0, 0, cst)
	if !e2.Equal(wantE2) {
		t.Errorf("第二周期结束 = %v, want %v", e2, wantE2)
	}
}

// 月末锚点：1/31 → 2/28 → 3/31，clamp 到月末且不逐月累积漂移。
func TestCycleBoundsMonthEndClamp(t *testing.T) {
	anchor := time.Date(2026, 1, 31, 10, 0, 0, 0, cst)
	cases := []struct {
		now       time.Time
		wantStart time.Time
		wantEnd   time.Time
	}{
		{
			time.Date(2026, 2, 10, 10, 0, 0, 0, cst),
			time.Date(2026, 1, 31, 10, 0, 0, 0, cst),
			time.Date(2026, 2, 28, 10, 0, 0, 0, cst),
		},
		{
			time.Date(2026, 3, 10, 10, 0, 0, 0, cst),
			time.Date(2026, 2, 28, 10, 0, 0, 0, cst),
			time.Date(2026, 3, 31, 10, 0, 0, 0, cst),
		},
	}
	for _, c := range cases {
		s, e := cycleBounds(anchor, c.now)
		if !s.Equal(c.wantStart) || !e.Equal(c.wantEnd) {
			t.Errorf("now=%v 周期 = [%v, %v], want [%v, %v]",
				c.now, s, e, c.wantStart, c.wantEnd)
		}
	}
}

// 时钟回拨 / 未来锚点不能给出过去的时间段。
func TestCycleBoundsFutureAnchor(t *testing.T) {
	anchor := time.Date(2027, 1, 1, 0, 0, 0, 0, cst)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, cst)
	s, e := cycleBounds(anchor, now)
	if !s.Equal(anchor) || !e.After(s) {
		t.Errorf("未来锚点周期异常: [%v, %v]", s, e)
	}
}
