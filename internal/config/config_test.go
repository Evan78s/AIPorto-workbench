package config

import (
	"encoding/base64"
	"os"
	"testing"
	"time"
)

// 带 reasoning 的上游在非流式请求下会先思考很久才返回响应头。
// 默认值曾误设为 15s，导致长文案请求报 502 upstream unavailable；锁定下界防止回退。
func TestDefaultUpstreamHeaderTimeout(t *testing.T) {
	if defaultUpstreamHeaderTimeout < 60*time.Second {
		t.Fatalf("defaultUpstreamHeaderTimeout = %v，至少应为 60s，否则推理型模型非流式请求会 502", defaultUpstreamHeaderTimeout)
	}
}

func TestUpstreamHeaderTimeoutEnvOverride(t *testing.T) {
	old, had := os.LookupEnv("UPSTREAM_HEADER_TIMEOUT")
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("UPSTREAM_HEADER_TIMEOUT", old)
		} else {
			_ = os.Unsetenv("UPSTREAM_HEADER_TIMEOUT")
		}
	})
	if err := os.Setenv("UPSTREAM_HEADER_TIMEOUT", "45s"); err != nil {
		t.Fatal(err)
	}
	if got := envDuration("UPSTREAM_HEADER_TIMEOUT", defaultUpstreamHeaderTimeout); got != 45*time.Second {
		t.Fatalf("envDuration = %v, want 45s", got)
	}
	if err := os.Setenv("UPSTREAM_HEADER_TIMEOUT", "not-a-duration"); err != nil {
		t.Fatal(err)
	}
	if got := envDuration("UPSTREAM_HEADER_TIMEOUT", defaultUpstreamHeaderTimeout); got != defaultUpstreamHeaderTimeout {
		t.Fatalf("非法值应回退默认值，得到 %v", got)
	}
}

// setPricingTestEnv 补齐 Load() 的必需变量，避免测试依赖本机 .env。
// 传空字符串表示「未配置」，由 Load 使用默认值。
func setPricingTestEnv(t *testing.T, fallback, base string) {
	t.Helper()
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	t.Setenv("DATABASE_URL", "postgres://127.0.0.1/aiporto_test")
	t.Setenv("API_KEY_PEPPER_B64", key)
	t.Setenv("UPSTREAM_MASTER_KEY_B64", key)
	t.Setenv("PRICING_FALLBACK_MULTIPLIER", fallback)
	t.Setenv("PRICING_BASE_COST_PER_1M", base)
}

func TestPricingFallbackDefaults(t *testing.T) {
	setPricingTestEnv(t, "", "")
	c, err := Load()
	if err != nil {
		t.Fatalf("Load with defaults: %v", err)
	}
	if c.PricingFallbackMultiplier != defaultPricingFallbackMultiplier ||
		c.PricingBaseCostPer1M != defaultPricingBaseCostPer1M {
		t.Fatalf("defaults = %v / %v, want %v / %v",
			c.PricingFallbackMultiplier, c.PricingBaseCostPer1M,
			defaultPricingFallbackMultiplier, defaultPricingBaseCostPer1M)
	}
	// 默认是温和兜底（≈P95），防亏不靠它本身：routing 的 GREATEST(配置值, 全表最大倍率)
	// 会在价格表导入后自动抬到最贵模型（当前 170），健康态下兜底根本不触发。
	// 这里只守住「有限正数且不过度惩罚」的边界，见 credits_test.go 的防亏断言。
	if c.PricingFallbackMultiplier <= 0 || c.PricingFallbackMultiplier > 100 {
		t.Fatalf("default fallback multiplier %v should be a mild positive value (<=100)", c.PricingFallbackMultiplier)
	}
}

func TestPricingFallbackEnvOverride(t *testing.T) {
	setPricingTestEnv(t, "25.5", "10")
	c, err := Load()
	if err != nil {
		t.Fatalf("Load with overrides: %v", err)
	}
	if c.PricingFallbackMultiplier != 25.5 || c.PricingBaseCostPer1M != 10 {
		t.Fatalf("overrides = %v / %v, want 25.5 / 10", c.PricingFallbackMultiplier, c.PricingBaseCostPer1M)
	}
}

func TestPricingFallbackRejectsInvalidValues(t *testing.T) {
	for _, v := range []string{"0", "-1", "NaN", "Inf", "+Inf", "-Inf", "1001"} {
		t.Run("multiplier="+v, func(t *testing.T) {
			setPricingTestEnv(t, v, "0.8")
			if _, err := Load(); err == nil {
				t.Fatalf("PRICING_FALLBACK_MULTIPLIER=%q must be rejected", v)
			}
		})
		t.Run("base="+v, func(t *testing.T) {
			setPricingTestEnv(t, "80", v)
			if _, err := Load(); err == nil {
				t.Fatalf("PRICING_BASE_COST_PER_1M=%q must be rejected", v)
			}
		})
	}
	// 非数字字符串由 envFloat 回退默认值，不应报错。
	t.Run("garbage falls back", func(t *testing.T) {
		setPricingTestEnv(t, "abc", "xyz")
		c, err := Load()
		if err != nil {
			t.Fatalf("non-numeric should fall back to defaults: %v", err)
		}
		if c.PricingFallbackMultiplier != defaultPricingFallbackMultiplier ||
			c.PricingBaseCostPer1M != defaultPricingBaseCostPer1M {
			t.Fatalf("non-numeric did not fall back: %v / %v", c.PricingFallbackMultiplier, c.PricingBaseCostPer1M)
		}
	})
}

// v7 对外定价系数 k：客户价 = 官方按量原价 × k，默认 0.9（比官方便宜 10%）。
// k 非法时建议倍率会变成 0 或把客户点数放大到离谱，必须在 Load() 阶段拒绝。
func TestPricingCustomerCoefficient(t *testing.T) {
	setPricingTestEnv(t, "", "")
	c, err := Load()
	if err != nil {
		t.Fatalf("Load with defaults: %v", err)
	}
	if c.PricingCustomerCoefficient != defaultPricingCustomerCoefficient {
		t.Fatalf("默认 k = %v，应为 %v", c.PricingCustomerCoefficient, defaultPricingCustomerCoefficient)
	}
	// 显式锁死 0.9：k 一旦变化，PRICING-CONFIG.csv 的建议倍率与全部定价文档都要同步复核。
	if defaultPricingCustomerCoefficient != 0.9 {
		t.Fatalf("对外系数已变更为 %v，需同步复核建议倍率与定价文档", defaultPricingCustomerCoefficient)
	}

	t.Setenv("PRICING_CUSTOMER_COEFFICIENT", "0.75")
	c, err = Load()
	if err != nil {
		t.Fatalf("Load with k override: %v", err)
	}
	if c.PricingCustomerCoefficient != 0.75 {
		t.Fatalf("env override k = %v, want 0.75", c.PricingCustomerCoefficient)
	}

	for _, v := range []string{"0", "-1", "NaN", "Inf", "+Inf", "-Inf", "10.1", "1001"} {
		t.Run("k="+v, func(t *testing.T) {
			setPricingTestEnv(t, "80", "0.8")
			t.Setenv("PRICING_CUSTOMER_COEFFICIENT", v)
			if _, err := Load(); err == nil {
				t.Fatalf("PRICING_CUSTOMER_COEFFICIENT=%q must be rejected", v)
			}
		})
	}
	// 非数字字符串由 envFloat 回退默认值，不应报错。
	t.Run("garbage falls back", func(t *testing.T) {
		setPricingTestEnv(t, "80", "0.8")
		t.Setenv("PRICING_CUSTOMER_COEFFICIENT", "abc")
		c, err := Load()
		if err != nil {
			t.Fatalf("non-numeric should fall back to default k: %v", err)
		}
		if c.PricingCustomerCoefficient != defaultPricingCustomerCoefficient {
			t.Fatalf("non-numeric did not fall back: %v", c.PricingCustomerCoefficient)
		}
	})
}
