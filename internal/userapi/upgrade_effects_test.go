package userapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 护栏 Lua 必须同时做到：SETNX 幂等、折算量 INCRBY 累加、月计数器与折算
// 留痕都 EXPIREAT 到下月初。少任何一条都会导致「回调重试重复扣」或
// 「下月不恢复完整额度」。
func TestApplyUpgradeGuardLua(t *testing.T) {
	for _, s := range []string{
		"SETNX", "INCRBY", "EXPIREAT", "KEYS[3]", "ARGV[2]",
	} {
		if !strings.Contains(applyUpgradeGuardLua, s) {
			t.Errorf("护栏 Lua 缺少 %q", s)
		}
	}
	if !strings.Contains(applyUpgradeGuardLua, "if redis.call('SETNX', KEYS[1], '1') == 0 then") {
		t.Error("护栏 Lua 缺少 SETNX 幂等短路，回调重试会重复注入")
	}
	// 折算量必须是累加，覆盖「同一租户当月连续升级两次」。
	if !strings.Contains(applyUpgradeGuardLua, "redis.call('INCRBY', KEYS[3], offset)") {
		t.Error("折算量留痕必须 INCRBY 累加，不能用 SET 覆盖")
	}
}

// 留痕 key 带 YYYYMM，跨月自动失效；且与月计数器同一月份口径。
func TestUpgradeGuardKeyUsesMonthPartition(t *testing.T) {
	dec := time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC)
	jan := time.Date(2027, 1, 1, 0, 1, 0, 0, time.UTC)
	a, b := upgradeGuardKey("t1", dec), upgradeGuardKey("t1", jan)
	if a == b {
		t.Error("跨月必须换 key，否则下月无法自动恢复完整额度")
	}
	if !strings.HasSuffix(a, ":202612") || !strings.HasSuffix(b, ":202701") {
		t.Errorf("留痕 key 月份分区错误: %s / %s", a, b)
	}
	if !strings.HasPrefix(a, UpgradeGuardKeyPrefix) {
		t.Errorf("留痕 key 前缀错误: %s", a)
	}
	if upgradeGuardKey("t1", dec) != upgradeGuardKey("t1", dec) {
		t.Error("同月同租户的 key 必须稳定")
	}
}

// 升级订单详情必须带 order_kind / upgrade / credentials_status，
// 前端据此把「领取密钥」换成「已沿用原 Key」。
func TestOrderViewUpgradeJSONFields(t *testing.T) {
	m, err := computeUpgrade(
		testQuote("starter", 50, 50_000_000),
		testQuote("standard", 300, 300_000_000),
		20_000_000, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := orderView{
		OrderNo: "AP1", OrderKind: orderKindUpgrade,
		CredentialsStatus: "merged", Upgrade: &m,
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, k := range []string{
		`"order_kind"`, `"credentials_status"`, `"upgrade"`, `"merged"`,
		`"amount_due"`, `"guard_offset"`, `"original_key_note"`,
	} {
		if !strings.Contains(s, k) {
			t.Errorf("升级订单 JSON 缺少 %s", k)
		}
	}
}

// 升级单诊断不能出现「想立刻继续用请升级套餐」（用户刚升级过）。
func TestDiagnoseUpgradeGuardExhausted(t *testing.T) {
	r := userLimitsResponse{
		Monthly:      newLimitGauge(100, 100),
		UpgradeGuard: userLimitsUpgradeGuard{Active: true, GuardOffset: 40, RealUsed: 60},
	}
	got := strings.Join(diagnoseUserLimits(r), "\n")
	if !strings.Contains(got, "升级折算") {
		t.Errorf("缺少升级折算说明: %s", got)
	}
	if strings.Contains(got, "想立刻继续用请升级套餐") {
		t.Errorf("刚升级的用户不该被提示再升级: %s", got)
	}
	if !strings.Contains(got, "次月 1 号自动恢复完整新套餐额度") {
		t.Errorf("缺少次月恢复说明: %s", got)
	}
}

// 未升级用户保持原有诊断文案，避免回归。
func TestDiagnoseNoUpgradeKeepsOriginalText(t *testing.T) {
	r := userLimitsResponse{Monthly: newLimitGauge(100, 100)}
	got := strings.Join(diagnoseUserLimits(r), "\n")
	if !strings.Contains(got, "想立刻继续用请升级套餐") {
		t.Errorf("普通用户的诊断文案被改动: %s", got)
	}
}

// 额度响应必须稳定携带 upgrade_guard 字段（前端 QuotaPanel 依赖）。
func TestUserLimitsUpgradeGuardJSONFields(t *testing.T) {
	r := userLimitsResponse{UpgradeGuard: userLimitsUpgradeGuard{Active: true}}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{
		`"upgrade_guard"`, `"active"`, `"guard_offset"`,
		`"real_used"`, `"next_month_full"`, `"note"`,
	} {
		if !strings.Contains(string(b), k) {
			t.Errorf("额度响应缺少 %s", k)
		}
	}
}
