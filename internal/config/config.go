package config

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// defaultUpstreamHeaderTimeout 是等待上游返回响应头的默认时长。
// 15s 对普通对话够用，但带 reasoning 的模型（如方舟 ark-code-latest）在非流式请求下
// 会先思考很久才返回响应头，15s 会被 http.Transport 判为超时并返回 502 upstream unavailable。
// 流式请求上游会立刻返回响应头，不受此限制。可在 .env 用 UPSTREAM_HEADER_TIMEOUT 覆盖。
const defaultUpstreamHeaderTimeout = 120 * time.Second

const (
	// DefaultPricingBaseCostPer1M 是「每 1 点允许的上游成本上界」，单位元/百万点。
	// 售价口径固定为 1 元 = 1,000,000 点（1 元/百万点），保底毛利率 20%，
	// 因此成本上界 = 1 × (1 − 0.20) = 0.8 元/百万点。
	// 倍率公式 m = W / 0.8，W = max(1.25 × 输入价, 输出价)（元/百万 token）：
	// 基准模型 deepseek-flash W=8 → m=10，即 1 token = 10 点。
	// 导出给 consoleapi / routing 共用，避免各处硬编码漂移。见 PRICING-STRATEGY.md。
	DefaultPricingBaseCostPer1M = 0.8

	// DefaultPricingFallbackMultiplier 是「未在 model_pricing 配价格的模型」的兜底倍率下限。
	// 取 PRICING-CONFIG.csv 生产 63 行的 P95（约 80），而不是全表最贵值（170）：
	// 旧口径（1 元 = 10 万点）用 8，换算到「1 元 = 100 万点」后整体 ×10。
	//
	// 防亏不靠这个下限，而靠 routing.routesSQL 的 GREATEST(该值, 全表最大倍率)：
	//   价格表未导入（空表）          -> 生效 80，降级期不再一发请求就 429
	//   价格表已导入（当前最大 170）   -> 生效 170，仍覆盖最贵模型，不会亏本
	//   个别模型漏配                  -> 按上述生效值扣点，由 apply-pricing.sh --verify ① 发现
	//
	// 健康态下兜底根本不触发，它只是保险丝；导出给 consoleapi / routing 共用，避免四处漂移。
	// 可在 .env 用 PRICING_FALLBACK_MULTIPLIER 覆盖，改后需重启网关。
	DefaultPricingFallbackMultiplier = 80.0

	// DefaultPricingCustomerCoefficient 是「对外定价系数 k」：客户价 = 官方按量原价 × k，
	// 输入 / 输出各算一个倍率（m_in = k × 输入单价，m_out = k × 输出单价）。
	// k=0.9 表示对外比官方按量价便宜 10%。全量走 Agent/Coding Plan 订阅套餐时
	// 上游 AFP 折算成本约为按量原价的 3%–8%，仍有约 93% 毛利；若流量落到按量端点，
	// 0.9 倍会亏约 11%，后台与 apply-pricing.sh --verify 会提醒运营手工调高倍率。
	// 可在 .env 用 PRICING_CUSTOMER_COEFFICIENT 覆盖，改后需重启网关并回填倍率。
	DefaultPricingCustomerCoefficient = 0.9

	// 包内别名：config_test.go 沿用小写名，避免测试与默认值脱钩。
	defaultPricingBaseCostPer1M       = DefaultPricingBaseCostPer1M
	defaultPricingFallbackMultiplier  = DefaultPricingFallbackMultiplier
	defaultPricingCustomerCoefficient = DefaultPricingCustomerCoefficient
)

type Config struct {
	ListenAddr            string
	DatabaseURL           string
	RedisAddr             string
	RedisPassword         string
	RedisDB               int
	KeyPepper             []byte
	MasterKey             []byte
	UpstreamTimeout       time.Duration
	UpstreamHeaderTimeout time.Duration
	MeteringBatchSize     int
	MeteringFlush         time.Duration
	AuthCacheTTL          time.Duration
	RouteCacheTTL         time.Duration
	AdminUser             string
	AdminPassword         string
	AdminTOTPSecret       string
	AlertLowBalance       float64

	// AutoRouteEnabled 打开网关内置的 auto 虚拟别名（智能路由）：按请求场景
	// 把 auto 改写成该场景下最便宜的可用模型别名，计费仍按实际命中的模型。
	// 默认开启；运营自建了名为 auto 的真实路由时以该路由为准。
	// 可在 .env 用 AUTO_ROUTE_ENABLED=false 关闭，改后需重启网关。
	AutoRouteEnabled bool

	// 点数制兜底：未配置 model_pricing 的模型按 FallbackMultiplier 扣点，
	// 并按「生效倍率 × BaseCostPer1M」写入成本快照，保证账单不虚高盈利。
	// BaseCostPer1M 同时是后台「建议倍率」的固定基准，取代旧的「全表最便宜混合价」。
	PricingFallbackMultiplier float64
	PricingBaseCostPer1M      float64

	// PricingCustomerCoefficient 是后台「建议倍率」的对外系数 k：
	// 建议输入倍率 = k × 输入单价，建议输出倍率 = k × 输出单价。
	// 它只影响后台建议值与一键回填，不参与网关扣点；网关读 model_pricing 的实际两列。
	PricingCustomerCoefficient float64

	// B 方案：用户端。
	// UserPortalURL 是用户站点的公网地址（如 https://www.aiporto.net），用于生成回跳链接。
	// PublicBaseURL 是网关对外的公网地址（如 https://gw.aiporto.net），用于拼支付回调地址。
	UserPortalURL string
	PublicBaseURL string

	// SMTP：验证码邮件。TLSMode 取 none / starttls / ssl。
	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass string
	SMTPFrom string
	SMTPTLS  string

	// 支付宝：私钥与支付宝公钥都是 base64(PEM) 形式，避免 .env 多行值。
	AlipayEnabled    bool
	AlipayAppID      string
	AlipayPrivateKey []byte
	AlipayPublicKey  []byte
	AlipayNotifyURL  string
	AlipayReturnURL  string

	// 微信支付 v3：商户私钥为 base64(PEM)，APIv3Key 为 32 字节 base64。
	WechatEnabled        bool
	WechatAppID          string
	WechatMchID          string
	WechatAPIV3Key       []byte
	WechatCertSerialNo   string
	WechatPrivateKey     []byte
	WechatPlatformPubKey []byte // 微信支付平台公钥（验回调签名用），base64(PEM)
	WechatNotifyURL      string
}

func Load() (Config, error) {
	loadDotEnv("")
	c := Config{
		ListenAddr:            envDefault("GATEWAY_LISTEN_ADDR", ":8080"),
		DatabaseURL:           os.Getenv("DATABASE_URL"),
		RedisAddr:             envDefault("REDIS_ADDR", "127.0.0.1:6379"),
		RedisPassword:         os.Getenv("REDIS_PASSWORD"),
		RedisDB:               envInt("REDIS_DB", 0),
		UpstreamTimeout:       envDuration("UPSTREAM_TIMEOUT", 10*time.Minute),
		UpstreamHeaderTimeout: envDuration("UPSTREAM_HEADER_TIMEOUT", defaultUpstreamHeaderTimeout),
		MeteringBatchSize:     envInt("METERING_BATCH_SIZE", 200),
		MeteringFlush:         envDuration("METERING_FLUSH_INTERVAL", time.Second),
		AuthCacheTTL:          envDuration("AUTH_CACHE_TTL", 60*time.Second),
		RouteCacheTTL:         envDuration("ROUTE_CACHE_TTL", 5*time.Second),
		AdminUser:             os.Getenv("ADMIN_USER"),
		AdminPassword:         os.Getenv("ADMIN_PASSWORD"),
		AdminTOTPSecret:       os.Getenv("ADMIN_TOTP_SECRET"),
		AlertLowBalance:       envFloat("ALERT_LOW_BALANCE_THRESHOLD", 100),
		AutoRouteEnabled:      envBool("AUTO_ROUTE_ENABLED", true),

		PricingFallbackMultiplier:  envFloat("PRICING_FALLBACK_MULTIPLIER", defaultPricingFallbackMultiplier),
		PricingBaseCostPer1M:       envFloat("PRICING_BASE_COST_PER_1M", defaultPricingBaseCostPer1M),
		PricingCustomerCoefficient: envFloat("PRICING_CUSTOMER_COEFFICIENT", defaultPricingCustomerCoefficient),

		UserPortalURL: strings.TrimRight(os.Getenv("USER_PORTAL_URL"), "/"),
		PublicBaseURL: strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/"),

		SMTPHost: os.Getenv("SMTP_HOST"),
		SMTPPort: envInt("SMTP_PORT", 587),
		SMTPUser: os.Getenv("SMTP_USER"),
		SMTPPass: os.Getenv("SMTP_PASS"),
		SMTPFrom: os.Getenv("SMTP_FROM"),
		SMTPTLS:  envDefault("SMTP_TLS", "starttls"),

		AlipayEnabled:   envBool("ALIPAY_ENABLED", false),
		AlipayAppID:     os.Getenv("ALIPAY_APP_ID"),
		AlipayNotifyURL: os.Getenv("ALIPAY_NOTIFY_URL"),
		AlipayReturnURL: os.Getenv("ALIPAY_RETURN_URL"),

		WechatEnabled:      envBool("WECHAT_ENABLED", false),
		WechatAppID:        os.Getenv("WECHAT_APP_ID"),
		WechatMchID:        os.Getenv("WECHAT_MCH_ID"),
		WechatCertSerialNo: os.Getenv("WECHAT_CERT_SERIAL_NO"),
		WechatNotifyURL:    os.Getenv("WECHAT_NOTIFY_URL"),
	}

	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required")
	}
	if c.MeteringBatchSize < 1 {
		return c, fmt.Errorf("METERING_BATCH_SIZE must be positive")
	}
	// 兜底倍率与基准成本必须是有限正数：0 / 负数会让未配价格的模型白送额度，
	// NaN / Inf 会污染全部点数计算；上限防止误填一个大到无意义的数。
	if c.PricingFallbackMultiplier <= 0 || math.IsNaN(c.PricingFallbackMultiplier) ||
		math.IsInf(c.PricingFallbackMultiplier, 0) || c.PricingFallbackMultiplier > 1000 {
		return c, fmt.Errorf("PRICING_FALLBACK_MULTIPLIER must be a finite number in (0, 1000]")
	}
	if c.PricingBaseCostPer1M <= 0 || math.IsNaN(c.PricingBaseCostPer1M) ||
		math.IsInf(c.PricingBaseCostPer1M, 0) || c.PricingBaseCostPer1M > 1000 {
		return c, fmt.Errorf("PRICING_BASE_COST_PER_1M must be a finite number in (0, 1000]")
	}
	// 系数必须 > 0 且有限；上限 10 防止误填把客户点数放大到离谱。
	if c.PricingCustomerCoefficient <= 0 || math.IsNaN(c.PricingCustomerCoefficient) ||
		math.IsInf(c.PricingCustomerCoefficient, 0) || c.PricingCustomerCoefficient > 10 {
		return c, fmt.Errorf("PRICING_CUSTOMER_COEFFICIENT must be a finite number in (0, 10]")
	}

	var err error
	if c.KeyPepper, err = decodeKey("API_KEY_PEPPER_B64"); err != nil {
		return c, err
	}
	if c.MasterKey, err = decodeKey("UPSTREAM_MASTER_KEY_B64"); err != nil {
		return c, err
	}

	// 用户端：注册登录需要 SMTP；支付渠道按需启用，未启用时走对公转账后台确认。
	if c.SMTPHost != "" {
		if c.SMTPFrom == "" {
			return c, fmt.Errorf("SMTP_FROM is required when SMTP_HOST is set")
		}
		switch c.SMTPTLS {
		case "none", "starttls", "ssl":
		default:
			return c, fmt.Errorf("SMTP_TLS must be one of none/starttls/ssl")
		}
	}
	if c.AlipayEnabled {
		if c.AlipayAppID == "" {
			return c, fmt.Errorf("ALIPAY_APP_ID is required when ALIPAY_ENABLED=true")
		}
		if c.AlipayPrivateKey, err = decodeKeyMaterial("ALIPAY_PRIVATE_KEY_B64"); err != nil {
			return c, err
		}
		if c.AlipayPublicKey, err = decodeKeyMaterial("ALIPAY_PUBLIC_KEY_B64"); err != nil {
			return c, err
		}
	}
	if c.WechatEnabled {
		if c.WechatAppID == "" || c.WechatMchID == "" || c.WechatCertSerialNo == "" {
			return c, fmt.Errorf("WECHAT_APP_ID, WECHAT_MCH_ID, WECHAT_CERT_SERIAL_NO are required when WECHAT_ENABLED=true")
		}
		if c.WechatAPIV3Key, err = decodeKey("WECHAT_API_V3_KEY_B64"); err != nil {
			return c, err
		}
		if c.WechatPrivateKey, err = decodeKeyMaterial("WECHAT_PRIVATE_KEY_B64"); err != nil {
			return c, err
		}
		if c.WechatPlatformPubKey, err = decodeKeyMaterial("WECHAT_PLATFORM_PUBLIC_KEY_B64"); err != nil {
			return c, err
		}
	}
	return c, nil
}

// decodeKeyMaterial 解码任意长度的 base64 密钥材料（PEM 私钥/公钥），不打印内容。
func decodeKeyMaterial(name string) ([]byte, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid base64: %w", name, err)
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("%s is empty", name)
	}
	return b, nil
}

// loadDotEnv 读取当前目录下的 .env；已由 shell 导出的变量优先。
// 值不要加引号，也不要在行尾写注释。
func loadDotEnv(path string) {
	if path == "" {
		path = ".env"
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		if key == "" || os.Getenv(key) != "" {
			continue
		}
		_ = os.Setenv(key, strings.TrimSpace(parts[1]))
	}
}

func decodeKey(name string) ([]byte, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return nil, fmt.Errorf("%s is required", name)
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid base64: %w", name, err)
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("%s must decode to exactly 32 bytes, got %d", name, len(b))
	}
	return b, nil
}

func envDefault(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func envBool(name string, fallback bool) bool {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func envInt(name string, fallback int) int {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envFloat(name string, fallback float64) float64 {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return f
}

func envDuration(name string, fallback time.Duration) time.Duration {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}
