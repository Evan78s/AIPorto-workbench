package routing

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"aiporto/internal/autostrategy"
	"aiporto/internal/util"
	"github.com/jackc/pgx/v5/pgxpool"
)

// 路由定时拨测（probe）：按后台配置的间隔，对每条启用路由发一个极小的、
// 答案可校验的请求，实测「效果」与「速度」两个维度，供 auto 的 A/B 策略打分。
//
// 三条红线：
//   - 拨测请求由本文件显式构造，不经过 proxy 的鉴权 / 额度 / metering 链路，
//     因此绝不写 usage_logs、绝不扣客户点数、绝不进账本；
//   - 只用 model_pricing 之外的点数倍率做费用维度，评分不影响扣点口径；
//   - 失败只记分，不阻断任何路由、不改 enabled、不动 Redis。
const (
	probePrompt    = "Reply with exactly the word PONG and nothing else."
	probeExpected  = "PONG"
	probeMaxTokens = 8
	probeTimeout   = 12 * time.Second
	probeBodyLimit = 64 << 10
	// 并发上限：拨测是后台低频任务，不能因为路由多就打满上游连接池。
	probeConcurrency = 4
	minProbeInterval = 60
	maxProbeInterval = 3600
)

// NormalizeProbeInterval 把后台提交的拨测间隔收敛到安全区间。
// 下限 60s 防止误填把上游刷爆，上限 3600s 防止评分长期不刷新；
// 写入侧（consoleapi）与读取侧（Probe.Run、LoadAutoConfig）共用。
func NormalizeProbeInterval(seconds int) int {
	if seconds < minProbeInterval || seconds > maxProbeInterval {
		return autostrategy.DefaultProbeIntervalSeconds
	}
	return seconds
}

// LoadAutoConfig 读取后台可配置的策略与拨测设置。表不存在或查询失败时
// 一律回退默认值（B 策略 / 开启 / 300s），绝不因为配置问题让智能路由停摆。
// 单一真源是 autostrategy.SelectSQL，网关、后台、用户端三处共用。
func LoadAutoConfig(ctx context.Context, pg *pgxpool.Pool) (autostrategy.Code, bool, int) {
	if pg == nil {
		return autostrategy.Default, true, autostrategy.DefaultProbeIntervalSeconds
	}
	var strategy string
	var enabled bool
	var seconds int
	if err := pg.QueryRow(ctx, autostrategy.SelectSQL).Scan(&strategy, &enabled, &seconds); err != nil {
		return autostrategy.Default, true, autostrategy.DefaultProbeIntervalSeconds
	}
	return autostrategy.Normalize(strategy), enabled, NormalizeProbeInterval(seconds)
}

type probeTarget struct {
	RouteID    string
	Alias      string
	ProviderID string
	Model      string
	BaseURL    string
	Protocol   string
	PlainKey   []byte
}

// probeTargetsSQL 取所有启用路由（含租户专属）及该厂商优先级最高的一把活跃密钥。
// DISTINCT ON (rr.id) 保证一条路由只测一次，不因多把密钥重复消耗上游额度。
const probeTargetsSQL = `
	SELECT DISTINCT ON (rr.id) rr.id::text, rr.model_alias, rr.provider_id::text,
	       rr.model, p.base_url, p.protocol, k.encrypted_key
	FROM routing_rules rr
	JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
	JOIN upstream_keys k ON k.provider_id = p.id AND k.status = 'active'
	WHERE rr.enabled = true
	  AND rr.capability = 'chat'
	ORDER BY rr.id, k.priority ASC`

type probeResult struct {
	ok        bool
	quality   int
	latencyMS int
	status    int
	errMsg    string
}

// Probe 是网关进程内的定时拨测器，由 cmd/gateway/main.go 启动。
type Probe struct {
	pg              *pgxpool.Pool
	masterKey       []byte
	client          *http.Client
	defaultInterval time.Duration
}

func NewProbe(pg *pgxpool.Pool, masterKey []byte, client *http.Client, defaultInterval time.Duration) *Probe {
	if defaultInterval <= 0 {
		defaultInterval = autostrategy.DefaultProbeIntervalSeconds * time.Second
	}
	return &Probe{pg: pg, masterKey: masterKey, client: client, defaultInterval: defaultInterval}
}

// Run 阻塞运行，直到 ctx 取消。每轮重新读一次配置，后台改策略 / 开关 / 间隔
// 不需要重启网关；首轮立即执行，让新上架模型尽快拿到实测评分。
func (p *Probe) Run(ctx context.Context) {
	for {
		_, enabled, seconds := LoadAutoConfig(ctx, p.pg)
		if enabled {
			p.RunOnce(ctx)
		}
		interval := time.Duration(NormalizeProbeInterval(seconds)) * time.Second
		if interval <= 0 {
			interval = p.defaultInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (p *Probe) targets(ctx context.Context) []probeTarget {
	if p.pg == nil {
		return nil
	}
	rows, err := p.pg.Query(ctx, probeTargetsSQL)
	if err != nil {
		log.Printf("auto probe: list routes failed: %v", err)
		return nil
	}
	defer rows.Close()
	out := []probeTarget{}
	for rows.Next() {
		var t probeTarget
		var enc []byte
		if err := rows.Scan(&t.RouteID, &t.Alias, &t.ProviderID, &t.Model, &t.BaseURL, &t.Protocol, &enc); err != nil {
			log.Printf("auto probe: scan route failed: %v", err)
			return out
		}
		plain, err := util.DecryptKey(p.masterKey, enc)
		if err != nil {
			log.Printf("auto probe: decrypt key failed for route %s: %v", t.RouteID, err)
			continue
		}
		t.PlainKey = plain
		out = append(out, t)
	}
	return out
}

// RunOnce 对所有目标跑一轮拨测，并发受限、每条独立超时；结果逐条落库。
func (p *Probe) RunOnce(ctx context.Context) {
	targets := p.targets(ctx)
	if len(targets) == 0 {
		return
	}
	sem := make(chan struct{}, probeConcurrency)
	var wg sync.WaitGroup
	for _, t := range targets {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(t probeTarget) {
			defer wg.Done()
			defer func() { <-sem }()
			res := p.call(ctx, t)
			p.record(ctx, t, res)
		}(t)
	}
	wg.Wait()
	log.Printf("auto probe: checked %d routes", len(targets))
}

func (p *Probe) call(ctx context.Context, t probeTarget) probeResult {
	callCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	start := time.Now()

	incoming := "/v1/chat/completions"
	var body map[string]any
	if util.IsAnthropicProtocol(t.Protocol) {
		incoming = "/v1/messages"
		body = map[string]any{
			"model": t.Model, "max_tokens": probeMaxTokens,
			"messages": []map[string]any{{"role": "user", "content": probePrompt}},
		}
	} else {
		body = map[string]any{
			"model": t.Model, "max_tokens": probeMaxTokens, "stream": false, "temperature": 0,
			"messages": []map[string]any{{"role": "user", "content": probePrompt}},
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return probeResult{latencyMS: int(time.Since(start).Milliseconds()), errMsg: "marshal probe request"}
	}
	url := strings.TrimRight(t.BaseURL, "/") + util.UpstreamPath(t.Protocol, t.BaseURL, incoming)
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return probeResult{latencyMS: int(time.Since(start).Milliseconds()), errMsg: "build probe request"}
	}
	req.Header.Set("Content-Type", "application/json")
	if util.IsAnthropicProtocol(t.Protocol) {
		req.Header.Set("x-api-key", string(t.PlainKey))
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+string(t.PlainKey))
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return probeResult{
			latencyMS: int(time.Since(start).Milliseconds()),
			errMsg:    truncate(trimControl(err.Error()), 180),
		}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, probeBodyLimit))
	latency := int(time.Since(start).Milliseconds())
	res := probeResult{latencyMS: latency, status: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.errMsg = "upstream " + resp.Status + ": " + truncate(trimControl(string(raw)), 160)
		return res
	}
	// 2xx 还要校验答案：能连通但完全不听指令的通道，效果分只能给部分分。
	text := probeResponseText(raw, util.IsAnthropicProtocol(t.Protocol))
	if strings.Contains(strings.ToUpper(strings.TrimSpace(text)), probeExpected) {
		res.ok, res.quality = true, 100
	} else {
		res.quality = 60
		res.errMsg = "unexpected probe answer"
	}
	return res
}

// probeResponseText 从两种协议的响应里取出文本内容，兼容 content 为数组的 Anthropic 格式。
func probeResponseText(raw []byte, anthropic bool) string {
	if anthropic {
		var v struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &v) == nil {
			parts := make([]string, 0, len(v.Content))
			for _, c := range v.Content {
				parts = append(parts, c.Text)
			}
			return strings.Join(parts, " ")
		}
		return ""
	}
	var v struct {
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &v) != nil || len(v.Choices) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(v.Choices[0].Message.Content, &s) == nil {
		return s
	}
	return string(v.Choices[0].Message.Content)
}

// record 用指数平滑（α=0.3）累积评分：首个样本直接采用本次结果，
// 之后新样本占 30%，避免一次抖动把通道永久打死，也避免长期故障一直显示满分。
// 只更新 route_probe_results，绝不写 usage_logs / billing_ledger / Redis。
const probeUpsertSQL = `
	INSERT INTO route_probe_results(route_id, model_alias, provider_id, model,
	    quality_score, avg_latency_ms, avg_ttft_ms, sample_count,
	    last_ok, last_status, last_error, checked_at)
	VALUES($1,$2,$3,$4,$5,$6,0,1,$7,$8,$9,now())
	ON CONFLICT (route_id) DO UPDATE SET
	    model_alias = EXCLUDED.model_alias,
	    provider_id = EXCLUDED.provider_id,
	    model = EXCLUDED.model,
	    quality_score = CASE WHEN route_probe_results.sample_count = 0
	        THEN EXCLUDED.quality_score
	        ELSE ROUND(0.7 * route_probe_results.quality_score + 0.3 * EXCLUDED.quality_score)::int END,
	    avg_latency_ms = CASE WHEN route_probe_results.sample_count = 0
	        THEN EXCLUDED.avg_latency_ms
	        ELSE ROUND(0.7 * route_probe_results.avg_latency_ms + 0.3 * EXCLUDED.avg_latency_ms)::int END,
	    avg_ttft_ms = EXCLUDED.avg_ttft_ms,
	    sample_count = route_probe_results.sample_count + 1,
	    last_ok = EXCLUDED.last_ok,
	    last_status = EXCLUDED.last_status,
	    last_error = EXCLUDED.last_error,
	    checked_at = now()`

func (p *Probe) record(ctx context.Context, t probeTarget, res probeResult) {
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := p.pg.Exec(writeCtx, probeUpsertSQL,
		t.RouteID, t.Alias, t.ProviderID, t.Model, res.quality, res.latencyMS,
		res.ok, res.status, res.errMsg); err != nil {
		log.Printf("auto probe: record route %s failed: %v", t.RouteID, err)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// trimControl 去掉错误串里的换行 / 制表符，避免审计与后台展示被长文本撑坏。
func trimControl(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
