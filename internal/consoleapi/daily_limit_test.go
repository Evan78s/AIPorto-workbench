package consoleapi

import (
	"os"
	"strings"
	"testing"
)

func TestDailyCreditLimitDerivedFromMonthly(t *testing.T) {
	cases := []struct {
		monthly int64
		want    int64
	}{
		{0, 0},
		{-100, 0},
		{1, 1},
		{19, 1},
		{20, 1},
		{21, 1},
		{100, 5},
		{1_000_000, 50_000},
		{50_000_000, 2_500_000},
		{300_000_000, 15_000_000},
		{1_000_000_000, 50_000_000},
	}
	for _, c := range cases {
		if got := DailyCreditLimit(c.monthly); got != c.want {
			t.Errorf("DailyCreditLimit(%d) = %d, want %d", c.monthly, got, c.want)
		}
	}
	if DailyCreditDivisor != 20 {
		t.Fatalf("日闸除数被改成了 %d，运营口径是月额度 / 20", DailyCreditDivisor)
	}
}

// 写入 plans.daily_token_limit 的地方必须一律走 DailyCreditLimit，
// 不能再用请求体里手填的 DailyTokenLimit，否则后台与鉴权硬闸会分叉。
func TestDailyLimitWritersUseDerivedValue(t *testing.T) {
	src, err := os.ReadFile("api.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, forbidden := range []string{
		"req.DailyTokenLimit, req.PricePerMonth",
		"req.ConcurrencyLimit, req.DailyTokenLimit, req.PricePerMonth",
		"req.RpmLimit, req.ConcurrencyLimit, req.DailyTokenLimit)",
	} {
		if strings.Contains(s, forbidden) {
			t.Errorf("api.go 仍有手填日额度写入点：%s", forbidden)
		}
	}
	for _, want := range []string{
		"DailyCreditLimit(req.MonthlyTokenLimit)",
		"DailyCreditLimit(monthly)",
		"\"daily_token_limit\":   daily",
		"daily, req.PricePerMonth, id",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("api.go 缺少派生写入点 %q", want)
		}
	}
}

// 迁移与一键配置脚本必须同口径，避免升级顺序不同导致日额度回到旧值。
func TestDailyLimitOpsFilesAgree(t *testing.T) {
	mig, err := os.ReadFile("../../migrations/015_daily_limit_derived.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mig), "monthly_token_limit / 20") {
		t.Error("迁移 015 未按 monthly / 20 派生日额度")
	}
	sh, err := os.ReadFile("../../scripts/apply-pricing.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\"starter|入门版|50000000|2500000|",
		"\"standard|标准版|300000000|15000000|",
		"\"pro|专业版|1000000000|50000000|",
	} {
		if !strings.Contains(string(sh), want) {
			t.Errorf("apply-pricing.sh 三档套餐日额度未按 /20 派生，缺少 %q", want)
		}
	}
}
