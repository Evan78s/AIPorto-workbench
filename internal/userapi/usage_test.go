package userapi

import (
	"strings"
	"testing"
)

func TestParseUsageDays(t *testing.T) {
	cases := map[string]int{
		"":      30,
		"7":     7,
		"365":   365,
		"9999":  365,
		"0":     30,
		"-3":    30,
		"abc":   30,
		"  14 ": 14,
	}
	for raw, want := range cases {
		if got := parseUsageDays(raw); got != want {
			t.Errorf("parseUsageDays(%q) = %d, want %d", raw, got, want)
		}
	}
}

// www 用户中心的用量查询必须从登录会话推导 tenant_id，不能接受前端传入的租户参数。
func TestUserUsageQueriesHaveTenantFilter(t *testing.T) {
	queries := map[string]string{
		"overview":  userUsageOverviewSQL,
		"daily":     userUsageDailySQL,
		"by_model":  userUsageByModelSQL,
		"recharges": userRechargesSQL,
	}
	for name, q := range queries {
		if !strings.Contains(q, "tenant_id = $1") && !strings.Contains(q, "tenant_id=$1") {
			t.Errorf("%s query is missing mandatory tenant filter", name)
		}
		if strings.Contains(q, "cw-") {
			t.Errorf("%s query must not depend on cw- console token", name)
		}
	}
}
