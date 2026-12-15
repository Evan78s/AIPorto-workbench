package consoleapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aiporto/internal/capability"
	"aiporto/internal/modality"
	"aiporto/internal/modelkind"
	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
)

// ============================================================================
// 厂商管理 / 模型路由管理
//
// 安全红线（与 seed 命令一致）：
//   1. 厂商 key 明文只在 createProviderKey 的请求体里出现一次，立刻 AES-256-GCM
//      加密入库；任何列表/详情接口都只返回 key_hint，绝不返回明文或密文。
//   2. auditWrite 中间件只记录 path/query/status，不记录 body，明文不会进审计表。
//   3. 删除一律软删除（status=archived / enabled=false），保留历史关联与审计链。
//   4. 所有 SQL 均参数化，租户级路由的 tenant_id 来自服务端校验，不接受越权值。
// ============================================================================

type providerView struct {
	ID       string `json:"id"`
	Code     string `json:"code"`
	BaseURL  string `json:"base_url"`
	Protocol string `json:"protocol"`
	Status   string `json:"status"`
	KeyCount int    `json:"key_count"`
}

// listProviders 列出所有厂商（含每个厂商的活跃 key 数量，不含 key 内容）。
func (a *API) listProviders(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT p.id::text, p.code, p.base_url, p.protocol, p.status,
		       (SELECT COUNT(*)::int FROM upstream_keys k
		        WHERE k.provider_id = p.id AND k.status = 'active')
		FROM upstream_providers p
		ORDER BY p.code`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []providerView{}
	for rows.Next() {
		var p providerView
		if err := rows.Scan(&p.ID, &p.Code, &p.BaseURL, &p.Protocol, &p.Status, &p.KeyCount); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, p)
	}
	writeJSON(w, 200, out)
}

// createProvider 新增厂商档案（code 唯一，重复则 409）。
func (a *API) createProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code     string `json:"code"`
		BaseURL  string `json:"base_url"`
		Protocol string `json:"protocol"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	req.Code = strings.ToLower(strings.TrimSpace(req.Code))
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if req.Code == "" || req.BaseURL == "" {
		writeJSON(w, 400, map[string]string{"error": "code and base_url required"})
		return
	}
	if req.Protocol == "" {
		req.Protocol = "openai_compatible"
	}
	id := util.NewID()
	_, err := a.pg.Exec(r.Context(), `
		INSERT INTO upstream_providers(id, code, base_url, protocol, status)
		VALUES($1,$2,$3,$4,'active')`, id, req.Code, req.BaseURL, req.Protocol)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			writeJSON(w, 409, map[string]string{"error": "provider code already exists"})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{"id": id, "status": "created"})
}

// updateProvider 修改厂商档案（base_url / protocol / status）。
func (a *API) updateProvider(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		BaseURL  string `json:"base_url"`
		Protocol string `json:"protocol"`
		Status   string `json:"status"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if req.BaseURL == "" {
		writeJSON(w, 400, map[string]string{"error": "base_url required"})
		return
	}
	if req.Protocol == "" {
		req.Protocol = "openai_compatible"
	}
	if req.Status == "" {
		req.Status = "active"
	}
	tag, err := a.pg.Exec(r.Context(), `
		UPDATE upstream_providers SET base_url=$1, protocol=$2, status=$3 WHERE id=$4`,
		req.BaseURL, req.Protocol, req.Status, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "provider not found"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "updated"})
}

// deleteProvider 软删除厂商：归档厂商本身，并停用其所有 key 与路由，避免流量打到已删厂商。
func (a *API) deleteProvider(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tx, err := a.pg.Begin(r.Context())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := tx.Exec(r.Context(), `UPDATE upstream_providers SET status='archived' WHERE id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE upstream_keys SET status='archived' WHERE provider_id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE routing_rules SET enabled=false WHERE provider_id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "archived"})
}

// fetchProviderModels 从厂商的 OpenAI 兼容 /models 端点拉取模型 ID，
// 供后台「模型路由」下拉选择，避免手抄模型名出错。
// 只用该厂商的一把 active key，且密钥不出本机：解密后直接放到请求头。
func (a *API) fetchProviderModels(w http.ResponseWriter, r *http.Request) {
	a.modelsForProvider(w, r.Context(), chi.URLParam(r, "id"))
}

// subscriptionModelsHint 识别订阅制上游（其 base_url 带固定路径段），
// 这类上游不提供 OpenAI /models 端点，模型名由套餐约定。
// 返回非空字符串时，调用方应直接把引导展示给用户，不再发注定失败的请求。
func subscriptionModelsHint(baseURL string) string {
	lower := strings.ToLower(baseURL)
	switch {
	case strings.Contains(lower, "/api/plan"):
		return "这是火山方舟 Agent Plan（订阅套餐），不支持自动拉取模型列表。请在「真实模型」里手动填写套餐内的模型名，例如 ark-code-latest、doubao-seed-evolving；完整可选模型见火山引擎控制台「Agent Plan → 支持模型」。两种接法二选一：① OpenAI 兼容（普通 Agent）用 https://ark.cn-beijing.volces.com/api/plan/v3 + 协议「标准」；② Anthropic 原生（让 Claude Code 直连网关、零协议转换）用 https://ark.cn-beijing.volces.com/api/plan + 协议「Anthropic Messages 原生」。"
	case strings.Contains(lower, "/api/coding"):
		return "这是火山方舟 Coding Plan（订阅套餐），不支持自动拉取模型列表。请在「真实模型」里手动填写套餐内的模型名，例如 ark-code-latest、doubao-seed-2.1-pro；两种接法：① OpenAI 兼容用 https://ark.cn-beijing.volces.com/api/coding/v3 + 协议「标准」；② Anthropic 原生（Claude Code 直连网关）用 https://ark.cn-beijing.volces.com/api/coding + 协议「Anthropic Messages 原生」。"
	default:
		return ""
	}
}

// modelListURLs 根据 base_url 与协议生成候选的模型列表地址，按顺序逐个尝试。
// 各厂商约定并不统一：OpenAI 系是 /v1/models，火山方舟按量计费是 /api/v3/models，
// 有的运营方把 /v1 写进了 base_url。旧实现只试一个固定路径，厂稍一 variation 就 404。
func modelListURLs(baseURL, protocol string) []string {
	norm := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if norm == "" {
		return nil
	}
	primary, secondary := "/v1/models", "/models"
	if protocol == "openai_compatible_no_v1" || util.HasVersionedBaseURL(baseURL) {
		primary, secondary = "/models", "/v1/models"
	}
	out := []string{}
	seen := map[string]bool{}
	add := func(u string) {
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	// 运营方可能把完整 models 端点直接填进了 base_url
	if strings.HasSuffix(norm, "/models") {
		return []string{norm}
	}
	addPath := func(p string) {
		// base 已以 /v1 结尾时不要拼成 /v1/v1/models
		if strings.HasSuffix(norm, "/v1") && p == "/v1/models" {
			add(norm + "/models")
		} else {
			add(norm + p)
		}
	}
	addPath(primary)
	addPath(secondary)
	return out
}

// modelsForProvider 是拉取模型列表的公共实现，供旧的厂商页和新的统一通道页复用。
func (a *API) modelsForProvider(w http.ResponseWriter, ctx context.Context, pid string) {
	var baseURL, protocol string
	var encKey []byte
	// encrypted_key 是 bytea，必须按 []byte 扫描；写成 ::text 会得到 "\x..." 十六进制字符串，
	// 再转 []byte 就变成 ASCII 文本，DecryptKey 必然报 "key decrypt failed"。
	err := a.pg.QueryRow(ctx, `
		SELECT p.base_url, p.protocol,
		       COALESCE((SELECT k.encrypted_key FROM upstream_keys k
		                 WHERE k.provider_id=p.id AND k.status='active'
		                 ORDER BY k.priority, k.id LIMIT 1), ''::bytea)
		FROM upstream_providers p WHERE p.id=$1`, pid).Scan(&baseURL, &protocol, &encKey)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "provider not found"})
		return
	}
	if len(encKey) == 0 {
		writeJSON(w, 400, map[string]string{"error": "该厂商还没有可用的密钥，请先在「密钥」里添加"})
		return
	}
	// Anthropic Messages 原生协议没有 /models 端点，无需尝试注定失败的请求。
	if util.IsAnthropicProtocol(protocol) {
		writeJSON(w, 400, map[string]string{"error": "Anthropic Messages 原生协议没有 /models 端点，不支持自动拉取模型列表。请在「真实模型」里手动填写上游套餐支持的模型名（如 ark-code-latest），然后用「测试连接」验证。"})
		return
	}
	// 订阅制上游（火山方舟 Agent Plan / Coding Plan 等）不提供 /models 端点，
	// 模型名由套餐约定、需在配置文件里静态指定。直接发请求只会得到 401/404，
	// 这里提前返回可操作的引导，避免用户对着晦涩的上游报错猜。
	if hint := subscriptionModelsHint(baseURL); hint != "" {
		writeJSON(w, 400, map[string]string{"error": hint})
		return
	}
	plain, err := util.DecryptKey(a.masterKey, encKey)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "key decrypt failed"})
		return
	}
	defer clear(plain)

	urls := modelListURLs(baseURL, protocol)
	if len(urls) == 0 {
		writeJSON(w, 400, map[string]string{"error": "invalid base_url"})
		return
	}
	client := &http.Client{Timeout: 20 * time.Second}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	attempts := []string{}
	firstStatus := 0
	firstBody := ""
	succeeded := false
	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			attempts = append(attempts, u+" -> invalid url")
			continue
		}
		req.Header.Set("Authorization", "Bearer "+string(plain))
		resp, err := client.Do(req)
		if err != nil {
			attempts = append(attempts, u+" -> "+err.Error())
			continue
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			attempts = append(attempts, u+" -> 读取响应失败")
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if firstStatus == 0 {
				firstStatus = resp.StatusCode
				firstBody = string(b[:min(len(b), 500)])
			}
			attempts = append(attempts, resp.Status)
			continue
		}
		if err := json.Unmarshal(b, &parsed); err != nil {
			attempts = append(attempts, u+" -> JSON 无法解析")
			continue
		}
		succeeded = true
		break
	}
	if !succeeded {
		msg := "拉取模型失败"
		if firstStatus > 0 {
			msg += "（上游返回 " + http.StatusText(firstStatus) + " " + strconv.Itoa(firstStatus) + "）：" +
				diagnoseUpstreamStatus(firstStatus, firstBody)
		} else {
			msg += "（无法连接上游）：请检查 Base URL 是否正确、服务器能否访问该地址。"
		}
		msg += " 已试地址：" + strings.Join(attempts, "、")
		writeJSON(w, 502, map[string]string{"error": msg})
		return
	}
	models := []string{}
	seen := map[string]bool{}
	for _, d := range parsed.Data {
		if d.ID != "" && !seen[d.ID] {
			seen[d.ID] = true
			models = append(models, d.ID)
		}
	}
	if len(models) == 0 {
		writeJSON(w, 502, map[string]string{"error": "上游没有返回任何模型，可能该厂商不支持 /models 接口"})
		return
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

type providerKeyView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	KeyHint  string `json:"key_hint"`
	Priority int    `json:"priority"`
	Weight   int    `json:"weight"`
	Status   string `json:"status"`
	TenantID string `json:"tenant_id"`
}

// listProviderKeys 列出某厂商的 key——只返回 hint，绝不返回明文或密文。
func (a *API) listProviderKeys(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	rows, err := a.pg.Query(r.Context(), `
		SELECT id::text, name, key_hint, priority, weight, status, COALESCE(tenant_id::text,'')
		FROM upstream_keys WHERE provider_id=$1 ORDER BY priority, id`, pid)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []providerKeyView{}
	for rows.Next() {
		var k providerKeyView
		if err := rows.Scan(&k.ID, &k.Name, &k.KeyHint, &k.Priority, &k.Weight, &k.Status, &k.TenantID); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, k)
	}
	writeJSON(w, 200, out)
}

// createProviderKey 新增厂商 key：明文只从请求体读取一次，加密后入库；响应不含明文。
func (a *API) createProviderKey(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "id")
	var req struct {
		Plain    string `json:"plain_key"`
		Name     string `json:"name"`
		TenantID string `json:"tenant_id"`
		Priority int    `json:"priority"`
		Weight   int    `json:"weight"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	req.Plain = strings.TrimSpace(req.Plain)
	if req.Plain == "" {
		writeJSON(w, 400, map[string]string{"error": "plain_key required"})
		return
	}
	// 校验厂商存在且未归档
	var status string
	if err := a.pg.QueryRow(r.Context(), `SELECT status FROM upstream_providers WHERE id=$1`, pid).Scan(&status); err != nil || status != "active" {
		writeJSON(w, 400, map[string]string{"error": "provider not found or archived"})
		return
	}
	// 租户归属：填了必须存在；留空则全局共享
	var tenantArg any
	if strings.TrimSpace(req.TenantID) != "" {
		var exists string
		if err := a.pg.QueryRow(r.Context(), `SELECT id::text FROM tenants WHERE id=$1`, req.TenantID).Scan(&exists); err != nil {
			writeJSON(w, 400, map[string]string{"error": "tenant_id not found"})
			return
		}
		tenantArg = req.TenantID
	}
	if req.Priority == 0 {
		req.Priority = 100
	}
	if req.Weight <= 0 {
		req.Weight = 1
	}
	if req.Name == "" {
		req.Name = "upstream-key"
	}
	enc, err := util.EncryptKey(a.masterKey, []byte(req.Plain))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "encrypt failed"})
		return
	}
	id := util.NewID()
	_, err = a.pg.Exec(r.Context(), `
		INSERT INTO upstream_keys(id, provider_id, tenant_id, name, encrypted_key, key_hint, priority, weight, status)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,'active')`,
		id, pid, tenantArg, req.Name, enc, util.KeyHint(req.Plain), req.Priority, req.Weight)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// 绝不回显明文，只回 hint
	writeJSON(w, 201, map[string]string{"id": id, "key_hint": util.KeyHint(req.Plain), "status": "created"})
}

// deleteProviderKey 软删除厂商 key。
func (a *API) deleteProviderKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, err := a.pg.Exec(r.Context(), `UPDATE upstream_keys SET status='archived' WHERE id=$1`, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "key not found"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "archived"})
}

type routeView struct {
	ID                  string   `json:"id"`
	TenantID            string   `json:"tenant_id"`
	ModelAlias          string   `json:"model_alias"`
	ProviderID          string   `json:"provider_id"`
	Provider            string   `json:"provider_code"`
	Model               string   `json:"model"`
	Priority            int      `json:"priority"`
	Enabled             bool     `json:"enabled"`
	ModelKind           string   `json:"model_kind"`
	ModelKindLabel      string   `json:"model_kind_label"`
	InputModalities     []string `json:"input_modalities"`
	InputModalityLabels []string `json:"input_modality_labels"`
	Capability          string   `json:"capability"`
	CapabilityLabel     string   `json:"capability_label"`
	EndpointPath        string   `json:"endpoint_path"`
	CreditsPerCall      int64    `json:"credits_per_call"`
}

// listRoutes 列出所有模型路由，带厂商代号、功能性质与支持的输入模态。
// 两类配置都由运营在路由上配置（011_model_kind.sql / 012_input_modalities.sql），
// 标签文案与用户端共用 internal/modelkind、internal/modality，避免前后端各写一份映射。
func (a *API) listRoutes(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT rr.id::text, COALESCE(rr.tenant_id::text,''), rr.model_alias,
		       rr.provider_id::text, p.code, rr.model, rr.priority, rr.enabled,
		       COALESCE(rr.model_kind, 'text'),
		       COALESCE(rr.input_modalities, ARRAY['text']::text[]),
		       COALESCE(rr.capability, 'chat'), COALESCE(rr.endpoint_path, ''), rr.credits_per_call
		FROM routing_rules rr JOIN upstream_providers p ON p.id = rr.provider_id
		ORDER BY rr.model_alias, (rr.tenant_id IS NULL) DESC, rr.priority`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []routeView{}
	for rows.Next() {
		var v routeView
		if err := rows.Scan(&v.ID, &v.TenantID, &v.ModelAlias, &v.ProviderID, &v.Provider, &v.Model,
			&v.Priority, &v.Enabled, &v.ModelKind, &v.InputModalities,
			&v.Capability, &v.EndpointPath, &v.CreditsPerCall); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		v.ModelKind = modelkind.Normalize(v.ModelKind)
		v.ModelKindLabel = modelkind.Lookup(v.ModelKind).Label
		v.InputModalities = modality.NormalizeSet(v.InputModalities)
		v.InputModalityLabels = make([]string, 0, len(v.InputModalities))
		for _, m := range v.InputModalities {
			v.InputModalityLabels = append(v.InputModalityLabels, modality.Lookup(m).Label)
		}
		v.Capability = string(capability.Normalize(v.Capability))
		v.CapabilityLabel = capability.Lookup(v.Capability).Label
		out = append(out, v)
	}
	writeJSON(w, 200, out)
}

// listModelKinds 下发「功能性质」下拉选项；选项文案的唯一真源在 internal/modelkind。
func (a *API) listModelKinds(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"kinds": modelkind.All()})
}

// listModalities 下发「支持的输入模态」多选选项；唯一真源在 internal/modality。
func (a *API) listModalities(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"modalities": modality.All()})
}

// listCapabilities 下发「能力类型」下拉与 Base URL 推荐值；唯一真源在 internal/capability。
// 端点路径模板、中文标签、按次计费说明都由后端给，前端不另写一份映射。
func (a *API) listCapabilities(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"capabilities":           capability.All(),
		"base_url_hints":         capability.BaseURLHints(),
		"per_call_price_hints":   capability.PerCallPriceHints(),
		"per_call_price_formula": capability.PerCallPriceFormula,
		"per_call_video_note":    capability.PerCallVideoPriceNote,
	})
}

type routeReq struct {
	TenantID        string   `json:"tenant_id"`
	ModelAlias      string   `json:"model_alias"`
	ProviderID      string   `json:"provider_id"`
	Model           string   `json:"model"`
	Priority        int      `json:"priority"`
	ModelKind       string   `json:"model_kind"`
	InputModalities []string `json:"input_modalities"`
	Capability      string   `json:"capability"`
	EndpointPath    string   `json:"endpoint_path"`
	CreditsPerCall  int64    `json:"credits_per_call"`
	// channelWarning 由 validateRouteReq 填充，仅用于响应里回显，不接收客户端输入。
	channelWarning string
}

// normalizeRouteKind 校验运营提交的功能性质：留空按默认 text，
// 明确写了非法代码则报错（不静默吞掉，避免脏数据直接落到用户端）。
func normalizeRouteKind(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return string(modelkind.Text), ""
	}
	if !modelkind.IsValid(raw) {
		return "", "invalid model_kind: " + raw
	}
	return raw, ""
}

// normalizeRouteModalities 校验运营提交的输入模态集合：留空按默认 {text}，
// 明确写了非法代码则报错（不静默吞掉，避免脏数据影响 auto 的覆盖匹配）。
func normalizeRouteModalities(raw []string) ([]string, string) {
	for _, m := range raw {
		if !modality.IsValid(strings.TrimSpace(m)) {
			return nil, "invalid input_modality: " + m
		}
	}
	return modality.NormalizeSet(raw), ""
}

// normalizeRouteCapability 校验能力类型：留空按默认 chat，非法代码明确报错。
// 能力是端点 / 计费 / auto / 拨测的分流闸，绝不能静默吞掉非法值。
func normalizeRouteCapability(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return string(capability.Chat), ""
	}
	if !capability.IsValid(raw) {
		return "", "invalid capability: " + raw
	}
	return string(capability.Normalize(raw)), ""
}

// normalizeRouteEndpoint 校验上游能力路径覆盖：只能是相对 base_url 的路径，
// 完整 URL 属于 base_url 的误用（拼客户端路径必然出错）。chat 能力忽略该值。
func normalizeRouteEndpoint(cap, raw string) (string, string) {
	if capability.IsChat(capability.Code(cap)) {
		return "", ""
	}
	p, msg := capability.ValidateEndpointPath(capability.Code(cap), raw)
	return p, msg
}

// validateRouteReq 校验路由请求：别名/模型/厂商必填，tenant_id 留空=全局，填了必须存在。
// 返回 (tenantArg, errorMsg)；errorMsg 非空表示校验失败。
func (a *API) validateRouteReq(r *http.Request, req *routeReq) (any, string) {
	req.ModelAlias = strings.TrimSpace(req.ModelAlias)
	req.Model = strings.TrimSpace(req.Model)
	req.ProviderID = strings.TrimSpace(req.ProviderID)
	kind, errMsg := normalizeRouteKind(req.ModelKind)
	if errMsg != "" {
		return nil, errMsg
	}
	req.ModelKind = kind
	mods, errMsg := normalizeRouteModalities(req.InputModalities)
	if errMsg != "" {
		return nil, errMsg
	}
	req.InputModalities = mods
	capCode, errMsg := normalizeRouteCapability(req.Capability)
	if errMsg != "" {
		return nil, errMsg
	}
	req.Capability = capCode
	endpoint, errMsg := normalizeRouteEndpoint(capCode, req.EndpointPath)
	if errMsg != "" {
		return nil, errMsg
	}
	req.EndpointPath = endpoint
	if errMsg := capability.ValidateCreditsPerCall(capability.Code(capCode), req.CreditsPerCall); errMsg != "" {
		return nil, errMsg
	}
	if capability.IsChat(capability.Code(capCode)) {
		req.CreditsPerCall = 0 // chat 永远走 token 倍率，不落按次点数
	}
	if req.ModelAlias == "" || req.Model == "" || req.ProviderID == "" {
		return nil, "model_alias, provider_id and model required"
	}
	var pstatus, pbaseURL string
	if err := a.pg.QueryRow(r.Context(), `SELECT status, base_url FROM upstream_providers WHERE id=$1`, req.ProviderID).Scan(&pstatus, &pbaseURL); err != nil || pstatus != "active" {
		return nil, "provider not found or archived"
	}
	// 内置能力路径模板与请求体适配是火山方舟专属：写入侧显式拦住「能力 × 厂商」误配，
	// 不要等客户调用时拿到一个拼坏的上游地址。唯一真源在 internal/capability/shape.go。
	shape, shapeMsg := capability.InspectChannelShape(capability.Code(capCode), pbaseURL, req.EndpointPath)
	if shape == capability.ShapeBlocked {
		return nil, shapeMsg
	}
	if shape == capability.ShapeWarning {
		req.channelWarning = shapeMsg
	}
	// 「功能性质」只改展示标签，「能力类型」才决定端点。运营改错列时立刻提醒，
	// 不要等用户端出现「图片生成」标签配 /v1/chat/completions 端点才被发现。
	if kindMsg := capability.InspectKindCapability(req.ModelKind, capability.Code(capCode)); kindMsg != "" {
		req.channelWarning = joinWarning(req.channelWarning, kindMsg)
	}
	if req.Priority == 0 {
		req.Priority = 100
	}
	if strings.TrimSpace(req.TenantID) == "" {
		return nil, "" // 全局路由：tenant_id = NULL
	}
	var exists string
	if err := a.pg.QueryRow(r.Context(), `SELECT id::text FROM tenants WHERE id=$1`, req.TenantID).Scan(&exists); err != nil {
		return nil, "tenant_id not found"
	}
	return req.TenantID, ""
}

// createRoute 新增模型路由。同一 (tenant_id, model_alias, provider_id) 已存在则 409。
func (a *API) createRoute(w http.ResponseWriter, r *http.Request) {
	var req routeReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	tenantArg, errMsg := a.validateRouteReq(r, &req)
	if errMsg != "" {
		writeJSON(w, 400, map[string]string{"error": errMsg})
		return
	}
	id := util.NewID()
	_, err := a.pg.Exec(r.Context(), `
		INSERT INTO routing_rules(id, tenant_id, model_alias, provider_id, model, priority, enabled,
		                          model_kind, input_modalities, capability, endpoint_path, credits_per_call)
		VALUES($1,$2,$3,$4,$5,$6,true,$7,$8::text[],$9::text,NULLIF($10::text,''),$11::bigint)`,
		id, tenantArg, req.ModelAlias, req.ProviderID, req.Model, req.Priority,
		req.ModelKind, req.InputModalities, req.Capability, req.EndpointPath, req.CreditsPerCall)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			writeJSON(w, 409, map[string]string{"error": "route already exists"})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	resp := map[string]string{"id": id, "status": "created"}
	if req.channelWarning != "" {
		resp["warning"] = req.channelWarning
	}
	writeJSON(w, 201, resp)
}

// joinWarning 合并多条配置提醒；前端用 pre-line 展示，空段自动跳过。
func joinWarning(parts ...string) string {
	out := []string{}
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, strings.TrimSpace(p))
		}
	}
	return strings.Join(out, "\n\n")
}

// capabilityChannelShape 给出「编辑后最终生效的能力 × 厂商 × 功能性质」是否配套。
// 返回 (warning, errorMsg)。各 Arg 为 nil 表示本次请求没传该字段
// （启停按钮只带 enabled），此时用 DB 现值；都没变时直接跳过检查——
// 既不因为一次启停把生图路由悄悄改到不兼容的通道上，也不因为库里已有的
// 历史误配而把「停用」按钮堵死（停用只是让它不生效，不是写入新配置）。
// 查询失败一律跳过检查，交给后续 UPDATE 报 404 / FK 错误，保持原有行为。
func (a *API) capabilityChannelShape(r *http.Request, routeID, providerID string, kindArg, capArg, endpointArg any) (string, string) {
	var dbCap, dbEndpoint, dbKind, dbProviderID, baseURL string
	if err := a.pg.QueryRow(r.Context(),
		`SELECT COALESCE(capability,'chat'), COALESCE(endpoint_path,''), COALESCE(model_kind,'text'), provider_id FROM routing_rules WHERE id=$1`,
		routeID).Scan(&dbCap, &dbEndpoint, &dbKind, &dbProviderID); err != nil {
		return "", ""
	}
	if kindArg == nil && capArg == nil && endpointArg == nil && dbProviderID == providerID {
		return "", "" // 纯启停 / 改 model、priority：能力、路径、标签、厂商都没动
	}
	if err := a.pg.QueryRow(r.Context(),
		`SELECT base_url FROM upstream_providers WHERE id=$1`, providerID).Scan(&baseURL); err != nil {
		return "", ""
	}
	capCode := dbCap
	if s, ok := capArg.(string); ok {
		capCode = s
	}
	endpoint := dbEndpoint
	if s, ok := endpointArg.(string); ok {
		endpoint = s
	}
	shape, msg := capability.InspectChannelShape(capability.Code(capCode), baseURL, endpoint)
	var warning string
	switch shape {
	case capability.ShapeBlocked:
		return "", msg
	case capability.ShapeWarning:
		warning = msg
	}
	kindCode := dbKind
	if s, ok := kindArg.(string); ok {
		kindCode = s
	}
	return joinWarning(warning, capability.InspectKindCapability(kindCode, capability.Code(capCode))), ""
}

// updateRoute 修改路由的目标模型/厂商/优先级/启停。
func (a *API) updateRoute(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		ProviderID      string    `json:"provider_id"`
		Model           string    `json:"model"`
		Priority        int       `json:"priority"`
		Enabled         *bool     `json:"enabled"`
		ModelKind       *string   `json:"model_kind"`
		InputModalities *[]string `json:"input_modalities"`
		Capability      *string   `json:"capability"`
		EndpointPath    *string   `json:"endpoint_path"`
		CreditsPerCall  *int64    `json:"credits_per_call"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	req.ProviderID = strings.TrimSpace(req.ProviderID)
	if req.Model == "" || req.ProviderID == "" {
		writeJSON(w, 400, map[string]string{"error": "provider_id and model required"})
		return
	}
	// model_kind 用指针：旧版前端 / 启停按钮不带这个字段时保持原值，
	// 绝不因为一次「停用 / 启用」把图片生成模型悄悄重置成文本对话。
	var kindArg any
	if req.ModelKind != nil {
		kind, errMsg := normalizeRouteKind(*req.ModelKind)
		if errMsg != "" {
			writeJSON(w, 400, map[string]string{"error": errMsg})
			return
		}
		kindArg = kind
	}
	// input_modalities 同样用指针：启停路由不传该字段时保持原值，
	// 绝不因为一次「停用 / 启用」把多模态模型悄悄重置成仅文本。
	var modsArg any
	if req.InputModalities != nil {
		mods, errMsg := normalizeRouteModalities(*req.InputModalities)
		if errMsg != "" {
			writeJSON(w, 400, map[string]string{"error": errMsg})
			return
		}
		modsArg = mods
	}
	// capability / endpoint_path / credits_per_call 同样用指针：启停按钮不传时保持原值，
	// 绝不因为一次「停用 / 启用」把生图模型悄悄改回对话、或把按次点数清零。
	var capArg any
	if req.Capability != nil {
		capCode, errMsg := normalizeRouteCapability(*req.Capability)
		if errMsg != "" {
			writeJSON(w, 400, map[string]string{"error": errMsg})
			return
		}
		capArg = capCode
	}
	var endpointArg any
	if req.EndpointPath != nil {
		p, errMsg := capability.ValidateEndpointPath(capability.ImageGeneration, *req.EndpointPath)
		if errMsg != "" {
			writeJSON(w, 400, map[string]string{"error": errMsg})
			return
		}
		endpointArg = p // 空串 = 清空覆盖、回退内置模板
	}
	var creditsArg any
	if req.CreditsPerCall != nil {
		// 用任意非 chat 能力做区间校验（这里只校验数值上下限，与能力无关）。
		if errMsg := capability.ValidateCreditsPerCall(capability.ImageGeneration, *req.CreditsPerCall); errMsg != "" {
			writeJSON(w, 400, map[string]string{"error": errMsg})
			return
		}
		creditsArg = *req.CreditsPerCall
	}
	// 能力 × 厂商形状校验：capability / endpoint_path / provider_id 任一变化都要重查，
	// 用「编辑后最终生效」的值判断，避免把方舟专属能力挂到不兼容的通道上。
	channelWarning, shapeErr := a.capabilityChannelShape(r, id, req.ProviderID, kindArg, capArg, endpointArg)
	if shapeErr != "" {
		writeJSON(w, 400, map[string]string{"error": shapeErr})
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.Priority == 0 {
		req.Priority = 100
	}
	tag, err := a.pg.Exec(r.Context(), `
		UPDATE routing_rules SET provider_id=$1, model=$2, priority=$3, enabled=$4,
		       model_kind=COALESCE($5::text, model_kind),
		       input_modalities=COALESCE($6::text[], input_modalities),
		       capability=COALESCE($7::text, capability),
		       endpoint_path=CASE WHEN $8::text IS NULL THEN endpoint_path
		                          WHEN $8::text = '' THEN NULL
		                          ELSE $8::text END,
		       credits_per_call=COALESCE($9::bigint, credits_per_call) WHERE id=$10`,
		req.ProviderID, req.Model, req.Priority, enabled, kindArg, modsArg,
		capArg, endpointArg, creditsArg, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "route not found"})
		return
	}
	resp := map[string]string{"status": "updated"}
	if channelWarning != "" {
		resp["warning"] = channelWarning
	}
	writeJSON(w, 200, resp)
}

// deleteRoute 硬删除路由（路由本身无敏感数据，且需即时从路由表消失）。
func (a *API) deleteRoute(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, err := a.pg.Exec(r.Context(), `DELETE FROM routing_rules WHERE id=$1`, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, 404, map[string]string{"error": "route not found"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "deleted"})
}
