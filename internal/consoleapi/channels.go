package consoleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// channels.go —— CC Switch 风格的统一通道配置。
//
// 一个「通道」= 一个用户可见的模型别名 + 一个上游地址 + 一把 Key + 一个上游模型名。
// 后台只暴露这一层；底层仍复用 upstream_providers / upstream_keys / routing_rules，
// 所以已有数据无需迁移，高级接口也继续保留供脚本和排障使用。
//
// 关键规则：同一别名（alias）下同时只有一个通道生效，切换时自动关掉其他通道。

var errDuplicateName = errors.New("名称已存在")

// isSubscriptionPlanBaseURL 判断上游是否为火山方舟 Agent/Coding Plan 订阅套餐端点。
// 这类端点按 AFP 积分计费、只接受套餐支持清单里的模型名，且官方明确文本生成模型
// 不可用于对外 API 调用；与按量计费 /api/v3 不能混用 Key 或模型名。
func isSubscriptionPlanBaseURL(baseURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(baseURL))
	return strings.Contains(lower, "/api/plan") || strings.Contains(lower, "/api/coding")
}

// subscriptionChannelWarning 保存订阅套餐渠道时给出合规与计费提醒。
// 真实故障案例：把别名 deepseek-flash 挂在套餐端点上（「真实模型」留空后回退成别名），
// 上游返回 404 UnsupportedModel / does not support the agent plan feature。
func subscriptionChannelWarning(baseURL string) string {
	if !isSubscriptionPlanBaseURL(baseURL) {
		return ""
	}
	return "该通道指向火山方舟 Agent/Coding Plan 订阅套餐端点：官方明确文本生成模型不可用于 API 调用，在非 AI 工具中使用套餐专属 Base URL 与 Key 可能被判定为滥用，导致套餐停用或账号封禁；套餐按 AFP 积分计费、模型清单固定且不支持自动拉取模型。若这是对外售卖的用户通道，请改用按量计费端点（方舟 https://ark.cn-beijing.volces.com/api/v3 或厂商官方地址）并换用按量 Key；若确需保留，请确认「真实模型」在套餐支持清单内，并在「套餐与价格」里按该真实模型名配好倍率——漏配会走兜底倍率、用户点数暴涨。另需保持套餐在有效期内：到期或未订阅时上游会返回 400 InvalidSubscription（用「测试连接」可看到精确诊断），此时运营侧改任何配置都无效，只能去厂商控制台续费。"
}

type channelView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Alias    string `json:"alias"`
	BaseURL  string `json:"base_url"`
	Protocol string `json:"protocol"`
	Model    string `json:"model"`
	KeyHint  string `json:"key_hint"`
	Enabled  bool   `json:"enabled"`
	Priority int    `json:"priority"`
}

type channelReq struct {
	Name     string `json:"name"`
	Alias    string `json:"alias"`
	BaseURL  string `json:"base_url"`
	Protocol string `json:"protocol"`
	APIKey   string `json:"api_key"`
	Model    string `json:"model"`
	Priority int    `json:"priority"`
	Enabled  bool   `json:"enabled"`
}

func normalizeChannelReq(req *channelReq) string {
	req.Name = strings.TrimSpace(req.Name)
	req.Alias = strings.TrimSpace(req.Alias)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.Protocol = strings.TrimSpace(req.Protocol)
	req.APIKey = strings.TrimSpace(req.APIKey)
	req.Model = strings.TrimSpace(req.Model)
	if req.Name == "" || req.Alias == "" || req.BaseURL == "" {
		return "名称、模型别名和 Base URL 都不能为空"
	}
	if req.Protocol == "" {
		// 标准协议即可：util.UpstreamPath 会自动识别 Base URL 末尾的 /v1 /v3 /v4。
		req.Protocol = "openai_compatible"
	}
	if req.Protocol != "openai_compatible" &&
		req.Protocol != "openai_compatible_no_v1" &&
		!util.IsAnthropicProtocol(req.Protocol) {
		return "协议只支持 openai_compatible、openai_compatible_no_v1 或 anthropic_messages"
	}
	if req.Model == "" {
		// 订阅套餐端点不支持自动拉取模型，也不接受按量别名；留空时不能回退成别名，
		// 否则上游会返回 404 UnsupportedModel（does not support the agent plan feature）。
		if isSubscriptionPlanBaseURL(req.BaseURL) {
			return "订阅套餐（Agent/Coding Plan）端点不支持自动拉取模型，也不能把模型别名当作真实模型名：请在「真实模型」里手动填写套餐支持的名称（如 ark-code-latest、deepseek-v4-flash、deepseek-v4.1-flash、glm-5.4），或把 Base URL 改成按量计费端点"
		}
		req.Model = req.Alias
	}
	if req.Priority == 0 {
		req.Priority = 100
	}
	return ""
}

func (a *API) listChannels(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT rr.id::text, p.code, rr.model_alias, p.base_url, p.protocol,
		       rr.model, COALESCE(k.key_hint,''), rr.enabled, rr.priority
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		LEFT JOIN LATERAL (
		    SELECT k.key_hint FROM upstream_keys k
		    WHERE k.provider_id = p.id AND k.status = 'active'
		      AND (k.tenant_id IS NULL OR k.tenant_id = rr.tenant_id)
		    ORDER BY k.priority, k.id LIMIT 1
		) k ON true
		ORDER BY rr.model_alias, rr.priority`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []channelView{}
	for rows.Next() {
		var c channelView
		if err := rows.Scan(&c.ID, &c.Name, &c.Alias, &c.BaseURL, &c.Protocol,
			&c.Model, &c.KeyHint, &c.Enabled, &c.Priority); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, c)
	}
	writeJSON(w, 200, out)
}

func (a *API) createChannel(w http.ResponseWriter, r *http.Request) {
	var req channelReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if msg := normalizeChannelReq(&req); msg != "" {
		writeJSON(w, 400, map[string]string{"error": msg})
		return
	}
	if req.APIKey == "" {
		writeJSON(w, 400, map[string]string{"error": "请填写 API Key"})
		return
	}
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	providerID, err := insertChannelProvider(ctx, tx, req)
	if err != nil {
		if errors.Is(err, errDuplicateName) {
			writeJSON(w, 409, map[string]string{"error": "名称已存在"})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := insertChannelKey(ctx, tx, a.masterKey, providerID, nil, req.APIKey, "通道密钥"); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	routeID := util.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO routing_rules(id, model_alias, provider_id, model, priority, enabled)
		VALUES($1,$2,$3,$4,$5,$6)`,
		routeID, req.Alias, providerID, req.Model, req.Priority, req.Enabled); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if req.Enabled {
		if _, err := tx.Exec(ctx, `
			UPDATE routing_rules SET enabled=false WHERE model_alias=$1 AND id<>$2`, req.Alias, routeID); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{
		"id": routeID, "status": "created", "warning": subscriptionChannelWarning(req.BaseURL),
	})
}

func (a *API) updateChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req channelReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if msg := normalizeChannelReq(&req); msg != "" {
		writeJSON(w, 400, map[string]string{"error": msg})
		return
	}
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var providerID string
	if err := tx.QueryRow(ctx, `SELECT provider_id::text FROM routing_rules WHERE id=$1`, id).Scan(&providerID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	var existingCode string
	if err := tx.QueryRow(ctx, `SELECT code FROM upstream_providers WHERE id=$1`, providerID).Scan(&existingCode); err != nil {
		writeJSON(w, 404, map[string]string{"error": "provider not found"})
		return
	}
	if existingCode != req.Name {
		var dup string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_providers WHERE code=$1 AND id<>$2`, req.Name, providerID).Scan(&dup); err == nil {
			writeJSON(w, 409, map[string]string{"error": "名称已存在"})
			return
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE upstream_providers SET code=$1, base_url=$2, protocol=$3, status='active' WHERE id=$4`,
		req.Name, req.BaseURL, req.Protocol, providerID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE routing_rules SET model_alias=$1, model=$2, priority=$3, enabled=$4 WHERE id=$5`,
		req.Alias, req.Model, req.Priority, req.Enabled, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if req.APIKey != "" {
		if _, err := tx.Exec(ctx, `UPDATE upstream_keys SET status='archived' WHERE provider_id=$1`, providerID); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if _, err := insertChannelKey(ctx, tx, a.masterKey, providerID, nil, req.APIKey, "通道密钥"); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.Enabled {
		if _, err := tx.Exec(ctx, `
			UPDATE routing_rules SET enabled=false WHERE model_alias=$1 AND id<>$2`, req.Alias, id); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{
		"status": "updated", "warning": subscriptionChannelWarning(req.BaseURL),
	})
}

func (a *API) activateChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var alias string
	if err := tx.QueryRow(ctx, `SELECT model_alias FROM routing_rules WHERE id=$1`, id).Scan(&alias); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE routing_rules SET enabled=false WHERE model_alias=$1`, alias); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE routing_rules SET enabled=true WHERE id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "activated"})
}

func (a *API) deleteChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var providerID string
	if err := tx.QueryRow(ctx, `SELECT provider_id::text FROM routing_rules WHERE id=$1`, id).Scan(&providerID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE routing_rules SET enabled=false WHERE id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_keys SET status='archived' WHERE provider_id=$1`, providerID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_providers SET status='archived' WHERE id=$1`, providerID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "deleted"})
}

// testChannel 用通道当前配置（地址/协议/Key/真实模型）发一条最小对话请求，
// 让运营方在后台一键确认「厂商是否真的接通」。这是判断连通性最可靠的方式——
// 拉取模型列表对订阅制上游（Agent Plan / Coding Plan）本就不适用。
func (a *API) testChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var baseURL, protocol, model, keyHint string
	var encKey []byte
	// 与 listChannels / 网关路由保持一致的取 Key 条件：租户专属优先，且不过滤掉全局 Key。
	err := a.pg.QueryRow(r.Context(), `
		SELECT p.base_url, p.protocol, rr.model,
		       COALESCE(k.encrypted_key, ''::bytea), COALESCE(k.key_hint, '')
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id=rr.provider_id AND p.status='active'
		LEFT JOIN LATERAL (
		    SELECT encrypted_key, key_hint FROM upstream_keys
		    WHERE provider_id=p.id AND status='active'
		      AND (tenant_id IS NULL OR tenant_id=rr.tenant_id)
		    ORDER BY priority, id LIMIT 1
		) k ON true
		WHERE rr.id=$1`, id).Scan(&baseURL, &protocol, &model, &encKey, &keyHint)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "通道不存在或厂商已停用"})
		return
	}
	if len(encKey) == 0 {
		writeJSON(w, 400, map[string]string{"error": "该通道没有可用的 API Key，请先在通道里填写 Key"})
		return
	}
	plain, err := util.DecryptKey(a.masterKey, encKey)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "key decrypt failed"})
		return
	}
	defer clear(plain)

	// 与网关 proxy.upstreamPath 保持一致的 URL 拼接规则（版本化 Base URL 不再多拼 /v1）。
	// 原生 Anthropic 上游走 /v1/messages，OpenAI 兼容上游走 /v1/chat/completions。
	native := util.IsAnthropicProtocol(protocol)
	incomingPath := "/v1/chat/completions"
	if native {
		incomingPath = "/v1/messages"
	}
	path := util.UpstreamPath(protocol, baseURL, incomingPath)
	url := strings.TrimRight(baseURL, "/") + path

	payload, _ := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
		"max_tokens": 1,
		"stream":     false,
	})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请求地址无效: " + err.Error()})
		return
	}
	req.Header.Set("Authorization", "Bearer "+string(plain))
	req.Header.Set("Content-Type", "application/json")
	if native {
		req.Header.Set("X-Api-Key", string(plain))
		req.Header.Set("Anthropic-Version", "2023-06-01")
	}

	start := time.Now()
	client := &http.Client{Timeout: 25 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, 200, map[string]any{
			"ok": false, "url": url, "model": model, "key_hint": keyHint,
			"error":    "连接上游失败：" + err.Error() + "。请检查 Base URL 是否正确、服务器能否访问该地址。",
			"diagnose": "服务器无法连到上游，通常是地址写错、DNS 解析失败或网络不通；订阅制套餐请确认用的是专属 Base URL。",
		})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	elapsed := time.Since(start).Milliseconds()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, 200, map[string]any{
			"ok": false, "url": url, "status": resp.StatusCode, "model": model, "key_hint": keyHint,
			"error":    "上游返回 " + resp.Status + "：" + string(body[:min(len(body), 500)]),
			"diagnose": diagnoseUpstreamStatus(resp.StatusCode, string(body)),
		})
		return
	}
	// 2xx 也可能被某些网关用 JSON error 包装，解析出合法响应结构才算真正通。
	// OpenAI 返回 choices[].message.content；Anthropic 返回 type=message + content[].text。
	var parsed struct {
		Type    string `json:"type"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	parseErr := json.Unmarshal(body, &parsed)
	reply := ""
	if len(parsed.Choices) > 0 {
		reply = parsed.Choices[0].Message.Content
	} else {
		for _, c := range parsed.Content {
			reply += c.Text
		}
	}
	valid := parseErr == nil && (len(parsed.Choices) > 0 || parsed.Type == "message" || len(parsed.Content) > 0)
	if !valid {
		writeJSON(w, 200, map[string]any{
			"ok": false, "url": url, "status": resp.StatusCode, "model": model, "key_hint": keyHint,
			"error":    "上游返回 200 但内容不是有效对话响应：" + string(body[:min(len(body), 500)]),
			"diagnose": "可能模型名不对，或协议选错了（Anthropic 原生上游要选 anthropic_messages，OpenAI 兼容上游选标准）。请确认「真实模型名」与协议。",
		})
		return
	}
	note := "连接成功，厂商已接通。用户端现在可以选用这个通道的模型名。"
	if native {
		note = "连接成功，厂商已接通（Anthropic 原生协议）。Claude Code 可把 ANTHROPIC_BASE_URL 直接指向网关，无需 CC Switch 转换。"
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "url": url, "status": resp.StatusCode, "key_hint": keyHint,
		"model": parsed.Model, "elapsed_ms": elapsed,
		"reply":   reply,
		"message": note,
	})
}

// diagnoseUpstreamStatus 把上游状态码翻译成可操作的中文诊断。
func diagnoseUpstreamStatus(status int, body string) string {
	lower := strings.ToLower(body)
	switch {
	// 官方错误码（volcengine.com/docs/6359/1282849）：HTTP 400 / Forbidden /
	// InvalidSubscription = Agent Plan 或 Coding Plan 套餐未订阅或已过期。
	// 必须放在泛化分支之前，否则会被「请检查 Base URL 与真实模型名」误导，
	// 运营会去改地址或模型名，而真正要做的是给账号续费。
	case strings.Contains(lower, "invalidsubscription") ||
		strings.Contains(lower, "does not have a valid") ||
		strings.Contains(lower, "subscription has expired"):
		return "这是火山方舟订阅套餐本身的状态问题，不是 aiporto 网关、Base URL、协议、模型名或 Key 格式错误：官方错误码 InvalidSubscription 明确表示套餐未订阅或已过期（账号没有有效的 Agent Plan / Coding Plan 订阅），请求已被上游在校验订阅时拒绝（网关原样透传）。处理：① 打开报错里的 console.volcengine.com 链接，用报错中给出的账号 ID 核对套餐到期时间与权益状态，过期就续费，控制台状态同步最长约 5 分钟；② 确认续费的是当前实际调用的账号 / 空间（多账号或续错空间很常见），并且使用的是该订阅的专属 Key——Agent Plan 与常规方舟按量密钥体系隔离，混用会报 401 AuthenticationError 而不是本错误；③ 若套餐有效仍报错，核对当前套餐是否包含图片生成 / 视频生成能力（能力未包含一般报 403 无权限）。订阅恢复前，运营侧改任何 aiporto 配置都不会让这条通道可用。"
	case status == 401 || status == 403:
		return "鉴权失败：这把 API Key 对该厂商无效、过期或不属于它。请到该厂商官网重新生成一把 Key，粘贴时不要带 Bearer 前缀或空格。注意：不同厂商的 Key 不能通用——火山方舟的 Key 在 DeepSeek 一定报 401，订阅制套餐还要用专属 Key，不能混用普通方舟 Key。"
	case status == 404 && (strings.Contains(lower, "unsupportedmodel") ||
		strings.Contains(lower, "agent plan feature") ||
		strings.Contains(lower, "coding plan") ||
		strings.Contains(lower, "82379/2366394")):
		return "这是火山方舟 Agent/Coding Plan 订阅套餐端点拒绝了模型，不是地址写错、也不是 Key 失效：套餐只接受它支持清单里的模型名，当前「真实模型」不在清单内（典型如 deepseek-flash、deepseek-chat 这类按量别名，会返回 UnsupportedModel / does not support the agent plan feature）。处理：① 把该通道 Base URL 换成按量计费端点（方舟 https://ark.cn-beijing.volces.com/api/v3 或 DeepSeek 官方 https://api.deepseek.com）并换用对应的按量 Key，「真实模型」填该端点真实存在的模型 ID，同时在「套餐与价格」里按新真实模型名配好倍率、用 --verify ① 确认没有漏配；② 或把「真实模型」改成套餐清单内的名称（如 ark-code-latest、deepseek-v4-flash、deepseek-v4.1-flash、glm-5.4）并同步核对倍率。注意：官方明确订阅套餐的文本生成模型不可用于对外 API 调用，用于对外售卖有套餐停用/封号风险，不建议作为生产上游。"
	case status == 404:
		return "地址或模型名不对：检查 Base URL（OpenAI 兼容的订阅制方舟用 /api/plan/v3 或 /api/coding/v3，按量计费用 /api/v3；Anthropic 原生用 /api/plan 或 /api/coding，不带 /v3），以及「真实模型名」是否为套餐支持的名称、协议是否与地址配套。当前版本会自动识别 /v1 /v3 /v4 结尾的地址；若仍失败，确认服务器已更新。"
	case status == 429:
		return "被上游限流：Key 可用，但请求太频繁或额度用尽。稍后重试，或检查套餐余量。"
	case status >= 500:
		return "上游服务暂时不可用，不是你的配置问题。稍后重试。"
	case strings.Contains(lower, "model"):
		return "很可能是「真实模型名」填错了。请用套餐文档里的模型名（如 ark-code-latest、doubao-seed-2.1-pro）。"
	default:
		return "请对照上游错误原文检查 Base URL、协议（是否拼 /v1）与真实模型名。"
	}
}

func (a *API) channelModels(w http.ResponseWriter, r *http.Request) {
	var providerID string
	if err := a.pg.QueryRow(r.Context(), `
		SELECT provider_id::text FROM routing_rules WHERE id=$1`, chi.URLParam(r, "id")).
		Scan(&providerID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	a.modelsForProvider(w, r.Context(), providerID)
}

func insertChannelProvider(ctx context.Context, tx pgx.Tx, req channelReq) (string, error) {
	id := util.NewID()
	_, err := tx.Exec(ctx, `
		INSERT INTO upstream_providers(id, code, base_url, protocol, status)
		VALUES($1,$2,$3,$4,'active')`, id, req.Name, req.BaseURL, req.Protocol)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			return "", errDuplicateName
		}
		return "", err
	}
	return id, nil
}

func insertChannelKey(ctx context.Context, tx pgx.Tx, masterKey []byte, providerID string, tenantID any, plain, name string) (string, error) {
	enc, err := util.EncryptKey(masterKey, []byte(plain))
	if err != nil {
		return "", err
	}
	id := util.NewID()
	_, err = tx.Exec(ctx, `
		INSERT INTO upstream_keys(id, provider_id, tenant_id, name, encrypted_key, key_hint, priority, weight, status)
		VALUES($1,$2,$3,$4,$5,$6,100,1,'active')`,
		id, providerID, tenantID, name, enc, util.KeyHint(plain))
	if err != nil {
		return "", err
	}
	return id, nil
}
