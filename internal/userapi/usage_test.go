package userapi

import (
	"math"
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
			t.Errorf("%s query must not depend on legacy console token", name)
		}
	}
}

// 费用必须优先用调用时固化的价格快照，且统计里必须有点数，
// 否则改价会重算历史账单、用户中心也会退回旧的 token 口径。
func TestUserUsageQueriesUseSnapshotAndCredits(t *testing.T) {
	for name, q := range map[string]string{
		"overview": userUsageOverviewSQL,
		"daily":    userUsageDailySQL,
		"by_model": userUsageByModelSQL,
	} {
		if !strings.Contains(q, "input_price_snapshot") || !strings.Contains(q, "mp.input_price_per_1m") {
			t.Errorf("%s query must prefer price snapshots with a live-price fallback", name)
		}
		if !strings.Contains(q, "u.credits") {
			t.Errorf("%s query must aggregate credits", name)
		}
	}
	if !strings.Contains(userUsageOverviewSQL, "u.credits") || !strings.Contains(userUsageOverviewSQL, "SUM(") {
		t.Error("overview must aggregate credits for the hard quota display")
	}
}

// 账单总览必须与额度面板共用 Go 传入的周期边界，不能用数据库本地时间切窗口；
// 且 credits 不能 JOIN model_pricing（同名价格行会把点数放大成「已用 100%」）。
func TestUserUsageOverviewUsesSharedCycleBounds(t *testing.T) {
	if strings.Contains(userUsageOverviewSQL, "date_trunc") {
		t.Error("overview must not use database-local date_trunc for quota windows")
	}
	for _, p := range []string{"$2", "$3", "$4"} {
		if !strings.Contains(userUsageOverviewSQL, p) {
			t.Errorf("overview must use Go-supplied cycle bound %s", p)
		}
	}
	if strings.Count(userUsageOverviewSQL, "model_pricing") != 1 {
		t.Error("only the cost CTE may join model_pricing; credits must be aggregated from usage_logs alone")
	}
	if !strings.Contains(userUsageOverviewSQL, "period_credits") {
		t.Error("overview must expose a period-scoped credits aggregate")
	}
}

// 回归 quetaiyi999 工单：「额度与用量」显示 72.2% 没用完，
// 「本月账单总览」却显示已用 100%。根因是账单用 usage_logs 自然月累计
// （544,366 点）当分子，额度面板用网关硬闸计数器（361,096 点）。
// 修复后两处都取 currentCycleCredits，同一个 (used, limit) 必须得到同一百分比。
func TestUsageAndLimitsShareSameUsedCredits(t *testing.T) {
	used := 361096.0       // Redis 硬闸计数器（线上真实值）
	limit := 500000.0      // 当前生效套餐月点数（线上真实值）
	ledgerUsed := 544366.0 // 旧账单口径：usage_logs 自然月累计（线上真实值）

	g := newLimitGauge(used, limit)
	billPct := math.Min(100, math.Round(used/limit*1000)/10)
	if billPct != g.UsedPct {
		t.Errorf("账单总览 %.1f%% 与额度面板 %.1f%% 仍不一致", billPct, g.UsedPct)
	}
	if g.UsedPct >= 100 || g.Exhausted {
		t.Error("同源后不应再显示已用尽")
	}
	oldPct := math.Min(100, math.Round(ledgerUsed/limit*1000)/10)
	if oldPct == billPct {
		t.Error("旧账单口径与本周期口径数值相同，回归用例失效")
	}
	if oldPct < 100 {
		t.Errorf("旧账单口径应复现「已用 100%%」，got %.1f", oldPct)
	}
}
