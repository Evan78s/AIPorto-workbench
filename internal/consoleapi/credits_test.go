package consoleapi

import (
	"encoding/csv"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"aiporto/internal/config"
)

// 建议倍率必须与 PRICING-CONFIG.csv 的 m_B 列逐行一致（W/0.8 口径），
// 这样「一键采用全部建议倍率」才是安全的，而不是把额度算亏。
func TestSuggestedMultiplier(t *testing.T) {
	const baseCost = 0.8
	const fallback = config.DefaultPricingFallbackMultiplier
	cases := []struct {
		name    string
		in, out float64
		want    float64
	}{
		{"deepseek-flash 基准", 2.00, 8.00, 10.0000},
		{"deepseek-v4-pro", 12.00, 27.00, 33.7500},
		{"qwen-plus 输出主导", 4.80, 64.00, 80.0000},
		{"qwen3.8-flash 低价模型", 0.80, 2.70, 3.3750},
		{"glm-5.3 缓存创建主导", 8.00, 28.00, 35.0000},
		{"kimi-k3.1-pro 就高值", 13.00, 68.00, 85.0000},
		{"qwen-deep-research 最贵", 54.00, 163.00, 203.7500},
		{"空价格退回兜底", 0, 0, fallback},
		{"负价格退回兜底", -1, 5, fallback},
	}
	for _, tc := range cases {
		if got := suggestedMultiplier(tc.in, tc.out, baseCost, fallback); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: suggestedMultiplier(%v,%v,%v,%v) = %v, want %v",
				tc.name, tc.in, tc.out, baseCost, fallback, got, tc.want)
		}
	}
	// 基准 / 兜底非法时仍返回安全倍率，绝不产出 0 或负倍率。
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if got := suggestedMultiplier(9.9, 29.7, bad, fallback); got != fallback {
			t.Errorf("bad baseCost %v should fall back, got %v", bad, got)
		}
		if got := suggestedMultiplier(0, 0, baseCost, bad); got != config.DefaultPricingFallbackMultiplier {
			t.Errorf("bad fallback %v with empty price should yield %v, got %v",
				bad, config.DefaultPricingFallbackMultiplier, got)
		}
	}
}

// 聚合查询必须返回点数，且继续带租户过滤；否则运营看板会退回旧 token 口径。
func TestConsoleAggQueriesIncludeCredits(t *testing.T) {
	for name, q := range map[string]string{
		"by_model": consoleByModelSQL,
		"daily":    consoleDailySQL,
	} {
		if !strings.Contains(q, "SUM(credits)") {
			t.Errorf("%s query does not aggregate credits", name)
		}
		if !strings.Contains(q, "tenant_id = $1") {
			t.Errorf("%s query is missing tenant filter", name)
		}
	}
	if !strings.Contains(consoleMonthCreditsSQL, "SUM(credits)") ||
		!strings.Contains(consoleMonthCreditsSQL, "tenant_id = $1") {
		t.Error("console overview must aggregate credits with a tenant filter")
	}
}

// 生效兜底 = max(配置下限, 价格表最贵模型)：配置下限设为 80 后，防亏靠「自动抬升」兜住，
// 而不是靠下限本身高到覆盖所有模型。
func TestEffectiveFallbackMultiplier(t *testing.T) {
	def := config.DefaultPricingFallbackMultiplier
	cases := []struct {
		name                            string
		configured, maxConfigured, want float64
	}{
		{"空价格表用配置下限", def, 0, def},
		{"自动抬到全表最贵", def, 255.0, 255.0},
		{"配置本身更高", 300, 255.0, 300},
		{"配置非法回默认", 0, 0, def},
		{"配置 NaN 由最大倍率兜住", math.NaN(), 255, 255},
		{"MAX 非法忽略", def, math.NaN(), def},
	}
	for _, tc := range cases {
		if got := effectiveFallbackMultiplier(tc.configured, tc.maxConfigured); got != tc.want {
			t.Errorf("%s: = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// 降默认兜底不能破坏「不亏本」：价格表导入后全表最贵约 170 倍，
// GREATEST 必须把生效兜底自动抬到 170，而不是停在 80。
func TestFallbackDefaultStillCoversMostExpensiveModel(t *testing.T) {
	const mostExpensive = 170.0 // kimi-k3.1-pro-prime，PRICING-CONFIG.csv 生产行最大倍率
	got := effectiveFallbackMultiplier(config.DefaultPricingFallbackMultiplier, mostExpensive)
	if got != mostExpensive {
		t.Fatalf("effective fallback = %v, want %v（会亏本）", got, mostExpensive)
	}
}

// 后台提交的 0 / 负 / 非有限倍率必须收敛到兜底，绝不静默变成 1 倍。
func TestNormalizeRequestedMultiplier(t *testing.T) {
	def := config.DefaultPricingFallbackMultiplier
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := normalizeRequestedMultiplier(bad, def); got != def {
			t.Errorf("invalid multiplier %v = %v, want fallback %v", bad, got, def)
		}
	}
	for _, good := range []float64{1, 0.0001, 3.375, 100} {
		if got := normalizeRequestedMultiplier(good, def); got != good {
			t.Errorf("valid multiplier %v was rewritten to %v", good, got)
		}
	}
	if got := normalizeRequestedMultiplier(0, 0); got != def {
		t.Errorf("zero Config should still yield %v, got %v", def, got)
	}
}

func TestPricingFallbackSQL(t *testing.T) {
	for _, s := range []string{"MAX(credit_multiplier)", "COALESCE", "model_pricing"} {
		if !strings.Contains(pricingFallbackMaxSQL, s) {
			t.Errorf("pricingFallbackMaxSQL is missing %q", s)
		}
	}
}

// TestPricingConfigCSVIsConsistent 把「配置清单」与「代码公式」双向锁死：
// 任何一侧改了倍率、精度或公式，另一侧没跟上都会让测试失败。
// 这也是 scripts/apply-pricing.sh 导入前的前置校验依据。
func TestPricingConfigCSVIsConsistent(t *testing.T) {
	const baseCost = 0.8
	const fallback = config.DefaultPricingFallbackMultiplier
	f, err := os.Open("../../PRICING-CONFIG.csv")
	if err != nil {
		t.Fatalf("open PRICING-CONFIG.csv: %v", err)
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = 8
	header, err := r.Read()
	if err != nil {
		t.Fatalf("read header: %v", err)
	}
	// CSV 带 UTF-8 BOM，否则第一列名会是 "\ufeffmodel"。
	header[0] = strings.TrimPrefix(header[0], "\ufeff")
	wantHeader := []string{"model", "input_price_per_1m", "output_price_per_1m",
		"credit_multiplier", "credit_multiplier_plan_a", "currency", "group", "price_basis"}
	for i, w := range wantHeader {
		if header[i] != w {
			t.Fatalf("CSV 第 %d 列应为 %q，实际 %q（列结构变了，导入脚本需同步）", i+1, w, header[i])
		}
	}

	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("read CSV: %v", err)
	}
	if len(records) != 72 {
		t.Errorf("CSV 应有 72 行数据，实际 %d 行", len(records))
	}

	var production, ark, research int
	seen := map[string]bool{}
	for i, rec := range records {
		line := i + 2
		model := rec[0]
		if seen[model] {
			t.Errorf("第 %d 行：模型 %q 重复（同名跨上游必须去重后就高）", line, model)
		}
		seen[model] = true

		in, err1 := strconv.ParseFloat(rec[1], 64)
		out, err2 := strconv.ParseFloat(rec[2], 64)
		mult, err3 := strconv.ParseFloat(rec[3], 64)
		planA, err4 := strconv.ParseFloat(rec[4], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			t.Errorf("第 %d 行 %q：价格或倍率不是合法数字", line, model)
			continue
		}
		if rec[5] != "CNY" {
			t.Errorf("第 %d 行 %q：币种应为 CNY，实际 %q", line, model, rec[5])
		}
		if in < 0 || out < 0 || mult <= 0 {
			t.Errorf("第 %d 行 %q：价格必须非负、倍率必须为正", line, model)
		}

		// 本方案采用的倍率：必须与后台「一键采用」完全同口径、同精度。
		if got := suggestedMultiplier(in, out, baseCost, fallback); math.Abs(got-mult) > 1e-9 {
			t.Errorf("第 %d 行 %q：credit_multiplier=%v，但公式算出 %v（精度或公式漂移）", line, model, mult, got)
		}
		// 备选方案 A 也必须自洽（W/0.35，6 位小数）。
		w := math.Max(1.25*in, out)
		if got := math.Round(w/0.35*1e6) / 1e6; math.Abs(got-planA) > 1e-9 {
			t.Errorf("第 %d 行 %q：credit_multiplier_plan_a=%v，但 W/0.35=%v", line, model, planA, got)
		}

		switch {
		case strings.Contains(rec[6], "仅测算"):
			ark++
		case model == "qwen-deep-research":
			research++
		default:
			production++
		}
	}
	if production != 63 || ark != 8 || research != 1 {
		t.Errorf("分组计数异常：生产 %d（应 63）、方舟仅测算 %d（应 8）、超高价排除 %d（应 1）",
			production, ark, research)
	}

	// 同名跨上游必须已按「就高」值收敛，不能残留便宜的方舟测算价。
	for model, wantMult := range map[string]float64{
		"deepseek-v4.1-flash": 10.0,
		"kimi-k3.1-pro":       85.0,
		"glm-5.3":             35.0,
	} {
		for _, rec := range records {
			if rec[0] == model {
				if got, _ := strconv.ParseFloat(rec[3], 64); math.Abs(got-wantMult) > 1e-9 {
					t.Errorf("同名模型 %q 未按就高值配置：倍率 %v，期望 %v", model, got, wantMult)
				}
				if strings.Contains(rec[6], "仅测算") {
					t.Errorf("同名模型 %q 不应标记为仅测算", model)
				}
			}
		}
	}
}

// TestApplyPricingScriptPlanConstants 确保一键配置脚本的三档套餐与手册 §0 一致：
// 月费 ¥50 / ¥300 / ¥1,000，额度 > 0，且脚本走幂等 upsert 而非每次覆盖运营调整。
func TestApplyPricingScriptPlanConstants(t *testing.T) {
	script, err := os.ReadFile("../../scripts/apply-pricing.sh")
	if err != nil {
		t.Fatalf("open scripts/apply-pricing.sh: %v", err)
	}
	s := string(script)
	for _, row := range []string{
		"starter|入门版|50000000|2000000|30|2|50",
		"standard|标准版|300000000|10000000|60|4|300",
		"pro|专业版|1000000000|35000000|120|8|1000",
	} {
		if !strings.Contains(s, row) {
			t.Errorf("脚本缺少套餐常量 %q（与 PRICING-SETUP.md §0 不一致）", row)
		}
	}
	for _, guard := range []string{"ON CONFLICT", "BEGIN;", "COMMIT;", "--apply", "--dry-run",
		"daily_token_limit < p.daily_token_limit"} {
		if !strings.Contains(s, guard) {
			t.Errorf("脚本缺少安全项 %q", guard)
		}
	}
}

// TestNewPointStandardIsEconomicallyEquivalent 锁住「1 元 = 1,000,000 点」口径：
// 售价 1 元/百万点、成本上界 0.8 元/百万点 → 保底毛利 20%；且客户每个 token 的
// 实际花费与旧口径（售价 10 元/百万点 + m=W/8）完全相同，只是名义点数放大 10 倍。
func TestNewPointStandardIsEconomicallyEquivalent(t *testing.T) {
	const sellPricePer1M = 1.0
	base := config.DefaultPricingBaseCostPer1M
	fallback := config.DefaultPricingFallbackMultiplier
	if math.Abs(base-sellPricePer1M*0.8) > 1e-9 {
		t.Fatalf("成本上界 %v 与「售价 1 元/百万点 × 80%%」不符，保底毛利不再是 20%%", base)
	}

	// 基准模型：新口径 m=10，客户每百万 token 花 1×10=10 元；旧口径 m=1、售价 10 也是 10 元。
	newMult := suggestedMultiplier(2, 8, base, fallback)
	if math.Abs(newMult-10) > 1e-9 {
		t.Fatalf("基准模型倍率 = %v, want 10", newMult)
	}
	if math.Abs(newMult*sellPricePer1M-10.0) > 1e-9 {
		t.Errorf("客户每百万 token 花费变为 %v 元，与旧口径 10 元不等价", newMult*sellPricePer1M)
	}

	// 三档套餐月费 / 月点数必须恒等于 1 元/百万点，且月点数同步 ×10。
	for _, p := range [][2]float64{{50, 50000000}, {300, 300000000}, {1000, 1000000000}} {
		if got := p[0] / p[1] * 1e6; math.Abs(got-sellPricePer1M) > 1e-9 {
			t.Errorf("月费 ¥%v / %v 点 = %v 元/百万点，want %v", p[0], p[1], got, sellPricePer1M)
		}
	}

	// --verify ⑥/⑦ 必须与「按量通道只提示、不自动改价」一致：
	// ⑥ 只能拦截把倍率调低到 原价 × k 以下（会亏本），不能要求严格等于；
	// ⑦ 只列「仍会亏本」的模型，运营调高倍率后应自动消失。
	// 否则运营按提示改完倍率，验收脚本会一直报警，等于把提示变成噪音。
	script, err := os.ReadFile("../../scripts/apply-pricing.sh")
	if err != nil {
		t.Fatalf("read apply-pricing.sh: %v", err)
	}
	sql := string(script)
	if !strings.Contains(sql, "⑥ 分开计费倍率下限") {
		t.Error("⑥ 应为「倍率下限」（只拦调低），否则按量通道手工调高会误报")
	}
	if strings.Contains(sql, "abs(input_multiplier - round(") {
		t.Error("⑥ 不应用 abs(...) 判等，那会把合法手工价当成错误")
	}
	if !strings.Contains(sql, "input_multiplier < round(input_price_per_1m * __CUSTOMER_K__, 6)") {
		t.Error("⑥ 必须按下限比较，允许调高")
	}
	if !strings.Contains(sql, "⑦ 按量计费通道中仍会亏本") || !strings.Contains(sql, "min_in_no_loss") {
		t.Error("⑦ 必须是「仍会亏本」清单并给出不亏下限倍率")
	}
	if !strings.Contains(sql, "mp.input_multiplier < mp.input_price_per_1m * 1.25") {
		t.Error("⑦ 必须在倍率达标后不再列出该模型")
	}

	// 不亏证明：任意模型 W/m ≤ 0.8 元/百万点，售价 1 元/百万点因此保底毛利 ≥ 20%。
	f, err := os.Open("../../PRICING-CONFIG.csv")
	if err != nil {
		t.Fatalf("open PRICING-CONFIG.csv: %v", err)
	}
	defer f.Close()
	records, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("read CSV: %v", err)
	}
	for i, rec := range records[1:] {
		in, err1 := strconv.ParseFloat(rec[1], 64)
		out, err2 := strconv.ParseFloat(rec[2], 64)
		mult, err3 := strconv.ParseFloat(rec[3], 64)
		if err1 != nil || err2 != nil || err3 != nil || mult <= 0 {
			t.Fatalf("第 %d 行 %q 数据非法", i+2, rec[0])
		}
		w := math.Max(1.25*in, out)
		if costPerPoint := w / mult; costPerPoint > base+1e-5 {
			t.Errorf("第 %d 行 %q：每点成本上界 %v > %v，会亏本", i+2, rec[0], costPerPoint, base)
		}
	}
}
