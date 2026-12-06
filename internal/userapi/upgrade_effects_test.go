package userapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// 升级订单详情必须带 order_kind / upgrade / credentials_status 与新口径金额构成，
// 前端据此把「领取密钥」换成「已沿用原 Key」并展示抵扣明细。
func TestOrderViewUpgradeJSONFields(t *testing.T) {
	m, err := computeUpgrade(
		testQuote("starter", 50, 50_000_000),
		testQuote("standard", 300, 300_000_000),
		20_000_000)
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
		`"amount_due"`, `"residual_credit"`, `"full_price"`, `"original_key_note"`,
	} {
		if !strings.Contains(s, k) {
			t.Errorf("升级订单 JSON 缺少 %s", k)
		}
	}
	for _, k := range []string{`"guard_offset"`, `"effective_ratio"`} {
		if strings.Contains(s, k) {
			t.Errorf("升级订单 JSON 仍残留护栏字段 %s", k)
		}
	}
}

// 月额度用尽的诊断不再提「升级折算量」（新口径不注入护栏）。
func TestDiagnoseMonthlyExhaustedText(t *testing.T) {
	r := userLimitsResponse{Monthly: newLimitGauge(100, 100)}
	got := strings.Join(diagnoseUserLimits(r), "\n")
	if !strings.Contains(got, "本计费周期点数已用尽") {
		t.Errorf("缺少本计费周期用尽说明: %s", got)
	}
	if !strings.Contains(got, "想立刻继续用请升级套餐") {
		t.Errorf("普通用户的升级提示被改动: %s", got)
	}
	if strings.Contains(got, "升级折算") {
		t.Errorf("诊断不应再出现已移除的折算量: %s", got)
	}
}

// 额度响应不再暴露 upgrade_guard，前端 QuotaPanel 也已移除对应卡片。
func TestUserLimitsResponseHasNoUpgradeGuardField(t *testing.T) {
	b, err := json.Marshal(userLimitsResponse{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "upgrade_guard") {
		t.Error("额度响应仍带 upgrade_guard 字段")
	}
}

// 订单快照的说明必须点明「从支付时刻起算」，避免运营仍按次月 1 号理解。
func TestUpgradeMetaNoteMentionsPaymentPeriod(t *testing.T) {
	starter, standard, _ := threeTiers(t)
	m, err := computeUpgrade(starter, standard, 20_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.OriginalKeyNote, "支付时刻") || !strings.Contains(m.OriginalKeyNote, "沿用原 API Key") {
		t.Errorf("升级说明口径不对: %q", m.OriginalKeyNote)
	}
}
