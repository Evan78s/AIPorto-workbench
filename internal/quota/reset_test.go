package quota

import (
	"os"
	"strings"
	"testing"
	"time"
)

// 重置当天用量只允许碰日计数这一把 key。月/周期、RPM、并发、usage_logs
// 都不在脚本里出现，否则会白送额度或抹掉真实消费记录。
func TestResetDayLuaOnlyTouchesDayCounter(t *testing.T) {
	if !strings.Contains(resetDayLua, "local dayKey   = KEYS[1]") {
		t.Error("reset script must address the single day counter key")
	}
	if !strings.Contains(resetDayLua, "redis.call('SET', dayKey, 0)") {
		t.Error("reset must set the day counter to 0")
	}
	if !strings.Contains(resetDayLua, "redis.call('EXPIREAT', dayKey, midnight)") {
		t.Error("reset must restore/keep midnight expiry, otherwise the key can leak into the next day")
	}
	for _, forbidden := range []string{"monthKey", "concKey", "rpmKey", "usage_logs", "INCRBY", "DEL"} {
		if strings.Contains(resetDayLua, forbidden) {
			t.Errorf("reset script must not touch %q", forbidden)
		}
	}
	if !strings.Contains(resetDayLua, "local before   = tonumber(redis.call('GET', dayKey) or '0')") {
		t.Error("reset must return the pre-reset value for audit/UI feedback")
	}
}

// 日期分区必须复用 CreditDayKey / nextMidnight，与 Acquire/Settle 同源。
func TestResetDayUsageUsesSharedKeyAndMidnight(t *testing.T) {
	b, err := os.ReadFile("reset.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		"CreditDayKey(tenantID, now)",
		"nextMidnight(now)",
		"l.rdb.Get(ctx, CreditDayKey(tenantID, now))",
		"err == redis.Nil",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("reset.go must use %q to stay aligned with the gateway hard gate", want)
		}
	}
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	if got, want := CreditDayKey("tenant-1", at), "gw:cr:day2:tenant-1:20261228"; got != want {
		t.Errorf("CreditDayKey = %q, want %q", got, want)
	}
}
