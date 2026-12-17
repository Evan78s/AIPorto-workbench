package userapi

import (
	"net/http"
	"strings"
	"time"

	"aiporto/internal/autostrategy"
	"aiporto/internal/billing"
	"aiporto/internal/branding"
	"aiporto/internal/capability"
	"aiporto/internal/modality"
	"aiporto/internal/modelkind"
	"aiporto/internal/routing"
	"aiporto/internal/util"
)

// updateProfile 修改昵称。昵称只允许非空字符串、最长 32 字符，邮箱不可改（邮箱是登录标识）。
func (a *API) updateProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Nickname string `json:"nickname"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	nickname := strings.TrimSpace(req.Nickname)
	if len([]rune(nickname)) > 32 {
		writeJSON(w, 400, map[string]string{"error": "昵称最多 32 个字符"})
		return
	}
	if !a.hasNicknameColumn(r.Context()) {
		writeJSON(w, 503, map[string]string{"error": "昵称功能需先执行数据库迁移（migrations/005_user_profile.sql），请联系管理员"})
		return
	}
	_, err := a.pg.Exec(r.Context(), `UPDATE users SET nickname=$1, updated_at=now() WHERE id=$2`,
		nickname, userIDFrom(r))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"nickname": nickname})
}

// changePassword 修改密码：必须校验旧密码，成功后吊销当前用户所有会话，要求重新登录。
// 这样可防止密码被盗后攻击者保持登录态。
func (a *API) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if len(req.NewPassword) < 8 || len(req.NewPassword) > 128 {
		writeJSON(w, 400, map[string]string{"error": "新密码长度须为 8-128 个字符"})
		return
	}
	var pwHash string
	if err := a.pg.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id=$1`,
		userIDFrom(r)).Scan(&pwHash); err != nil {
		writeJSON(w, 404, map[string]string{"error": "user not found"})
		return
	}
	if !checkPassword(pwHash, req.OldPassword) {
		writeJSON(w, 400, map[string]string{"error": "旧密码不正确"})
		return
	}
	newHash, err := hashPassword(req.NewPassword)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "hash password failed"})
		return
	}
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash=$1, updated_at=now() WHERE id=$2`,
		newHash, userIDFrom(r)); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`,
		userIDFrom(r)); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"status": "password_changed", "relogin_required": true})
}

// myPlan 我的套餐详情：套餐额度 + 本月用量（含剩余），以及客户 Key 数量。
// 用量直接查 usage_logs，不依赖 v_usage_cost 视图，避免旧库未建视图时报错。
func (a *API) myPlan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var tenantID string
	if err := a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`,
		userIDFrom(r)).Scan(&tenantID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "tenant not found"})
		return
	}
	var planName, planCode string
	var monthlyLimit, rpmLimit, concLimit, dailyLimit int64
	var price float64
	var currency, status string
	err := a.pg.QueryRow(ctx, `
		SELECT COALESCE(p.name,'未设置'), COALESCE(p.code,''),
		       COALESCE(p.monthly_token_limit,0)::bigint, COALESCE(p.rpm_limit,0)::bigint,
		       COALESCE(p.concurrency_limit,0)::bigint, COALESCE(p.daily_token_limit,0)::bigint,
		       COALESCE(p.price_per_month,0)::float8, COALESCE(p.currency,'CNY'),
		       COALESCE(s.status,'none')
		FROM subscriptions s
		LEFT JOIN plans p ON p.id=`+billing.EffectivePlanIDExpr+`
		WHERE s.tenant_id=$1 AND s.status='active'
		LIMIT 1`, tenantID).
		Scan(&planName, &planCode, &monthlyLimit, &rpmLimit, &concLimit, &dailyLimit, &price, &currency, &status)
	if err != nil {
		// 没有订阅记录也要给用户一个可用响应，而不是报错。
		writeJSON(w, 200, map[string]any{
			"plan": "未购买", "status": "none", "monthly_token_limit": 0,
			"monthly_credit_limit": 0, "month_tokens": 0, "remaining_tokens": 0,
			"month_credits": 0, "remaining_credits": 0, "key_count": 0,
		})
		return
	}
	// 与 /limits、/usage、升级补差价共用 currentCycleCredits：同一计费周期、
	// 同一计数器，避免「我的套餐」再给出第三套已用点数。
	cycleUsed, creditsSource, periodStart, periodEnd := a.currentCycleCredits(ctx, tenantID, time.Now())
	var monthTokens int64
	_ = a.pg.QueryRow(ctx, `
		SELECT COALESCE(SUM(prompt_tokens + completion_tokens),0)::bigint
		FROM usage_logs
		WHERE tenant_id=$1 AND created_at >= $2 AND created_at < $3`,
		tenantID, periodStart, periodEnd).Scan(&monthTokens)
	monthCredits := cycleUsed
	var keyCount int
	_ = a.pg.QueryRow(ctx, `SELECT COUNT(*)::int FROM api_keys WHERE tenant_id=$1 AND status='active'`, tenantID).Scan(&keyCount)
	remaining := monthlyLimit - monthTokens
	if remaining < 0 {
		remaining = 0
	}
	// 点数额度才是真正拦截调用的硬闸；remaining_credits 与 Redis 月度计数同口径。
	remainingCredits := float64(monthlyLimit) - monthCredits
	if remainingCredits < 0 {
		remainingCredits = 0
	}
	writeJSON(w, 200, map[string]any{
		"tenant_id": tenantID, "plan": planName, "plan_code": planCode, "status": status,
		"monthly_token_limit": monthlyLimit, "month_tokens": monthTokens, "remaining_tokens": remaining,
		"monthly_credit_limit": monthlyLimit, "month_credits": monthCredits,
		"remaining_credits": remainingCredits,
		"rpm_limit":         rpmLimit, "concurrency_limit": concLimit, "daily_token_limit": dailyLimit,
		"price_per_month": price, "currency": currency, "key_count": keyCount,
		"credits_source":       creditsSource,
		"billing_period_start": periodStart.Format(time.RFC3339),
		"monthly_reset_at":     periodEnd.Format(time.RFC3339),
	})
}

// listModels 返回当前用户可调用的全部模型：后台接入的模型别名 + 真实模型 + 白标厂商名
// + 功能性质（文本 / 图片 / 视频 …）+ 支持的输入模态集合。
// 过滤口径与网关完全一致（路由启用、厂商 active、至少一把活跃 key、全局或本租户专属），
// 保证用户端「能看到的」一定「调得通」。同一别名挂多个上游通道会各占一行，前端按别名聚合。
// 白标口径：模型名已做 alias → 真实模型映射，厂商编号同样映射为品牌别名
// （branding.ProviderName），不向客户暴露 deepseek / ark 等上游通道编号；
// 真实厂商编号仍留在 SQL 里参与去重与排序，运营后台接口不受影响。
// 功能性质 / 输入模态由运营在「模型路由」配置（model_kind / input_modalities），
// 标签文案统一取 internal/modelkind、internal/modality；同时下发 kinds 与 modalities
// 清单，供前端做筛选与图例，避免前端硬编码一套映射。
func (a *API) listModels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var tenantID string
	if err := a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`,
		userIDFrom(r)).Scan(&tenantID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "tenant not found"})
		return
	}
	rows, err := a.pg.Query(ctx, `
		SELECT DISTINCT rr.model_alias, rr.model, p.code, rr.priority,
		       COALESCE(rr.model_kind, 'text'),
		       COALESCE(rr.input_modalities, ARRAY['text']::text[]),
		       COALESCE(rr.capability, 'chat'), rr.credits_per_call
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id=rr.provider_id AND p.status='active'
		WHERE rr.enabled = true
		  AND (rr.tenant_id IS NULL OR rr.tenant_id = $1)
		  AND EXISTS (SELECT 1 FROM upstream_keys k
		              WHERE k.provider_id=p.id AND k.status='active')
		ORDER BY rr.model_alias, rr.priority, p.code`, tenantID)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	type modelView struct {
		Alias               string   `json:"alias"`
		Model               string   `json:"model"`
		Provider            string   `json:"provider"`
		Priority            int      `json:"priority"`
		Kind                string   `json:"kind"`
		KindLabel           string   `json:"kind_label"`
		KindNote            string   `json:"kind_note"`
		InputModalities     []string `json:"input_modalities"`
		InputModalityLabels []string `json:"input_modality_labels"`
		Capability          string   `json:"capability"`
		CapabilityLabel     string   `json:"capability_label"`
		CapabilityNote      string   `json:"capability_note,omitempty"`
		Endpoint            string   `json:"endpoint,omitempty"`
		CreditsPerCall      int64    `json:"credits_per_call,omitempty"`
	}
	models := []modelView{}
	operatorAutoRoute := false
	for rows.Next() {
		var m modelView
		if err := rows.Scan(&m.Alias, &m.Model, &m.Provider, &m.Priority, &m.Kind,
			&m.InputModalities, &m.Capability, &m.CreditsPerCall); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		// p.code 只参与 SQL 去重 / 排序；对外把厂商编号映射成品牌别名。
		m.Provider = branding.ProviderName
		info := modelkind.Lookup(m.Kind)
		m.Kind, m.KindLabel, m.KindNote = info.Code, info.Label, info.Note
		m.InputModalities = modality.NormalizeSet(m.InputModalities)
		m.InputModalityLabels = make([]string, 0, len(m.InputModalities))
		for _, code := range m.InputModalities {
			m.InputModalityLabels = append(m.InputModalityLabels, modality.Lookup(code).Label)
		}
		// 能力类型决定网关内部切到哪个上游端点；客户端 URL 始终不用改。
		// 文案（含「只换 model 即可」的提示）与端点路径的唯一真源是 internal/capability。
		capCode := capability.Normalize(m.Capability)
		m.Capability = string(capCode)
		m.CapabilityLabel = capability.Lookup(string(capCode)).Label
		m.CapabilityNote = capability.Lookup(string(capCode)).ClientNote
		m.Endpoint = capability.ExternalPath(capCode, capability.OpCreate)
		if capability.IsChat(capCode) {
			m.CreditsPerCall = 0
		}
		if m.Alias == routing.AutoAliasName {
			operatorAutoRoute = true
		}
		models = append(models, m)
	}
	// auto 是网关内置的虚拟别名，不在 routing_rules 里，SQL 查不到，需额外注入一行。
	// 运营自建了同名真实路由时不注入，以运营配置为准（与网关 AutoAlias 的 ErrAutoOff 一致）。
	// kind 复用 other 的筛选归类，label 单独写「智能路由」，前端不新增映射。
	if a.cfg.AutoRouteEnabled && !operatorAutoRoute {
		strategy, _, _ := routing.LoadAutoConfig(r.Context(), a.pg)
		models = append(models, modelView{
			Alias: routing.AutoAliasName, Model: "按场景自动选择", Provider: branding.ProviderName,
			Priority: -1, Kind: string(modelkind.Other), KindLabel: "智能路由",
			KindNote:        autostrategy.Lookup(string(strategy)).UserNote,
			Capability:      string(capability.Chat),
			CapabilityLabel: capability.Lookup(string(capability.Chat)).Label,
			Endpoint:        capability.ExternalPath(capability.Chat, capability.OpCreate),
			InputModalities: routing.SupportedModalities(),
			InputModalityLabels: func() []string {
				out := []string{}
				for _, code := range routing.SupportedModalities() {
					out = append(out, modality.Lookup(code).Label)
				}
				return out
			}(),
		})
	}
	writeJSON(w, 200, map[string]any{
		"models": models, "kinds": modelkind.All(), "modalities": modality.All(),
	})
}

// publicConfig 下发前端需要的公开配置。私钥、密钥一律不返回。
// 网关地址优先取 PUBLIC_BASE_URL，未配置时回退到当前请求的 Host（便于本机/测试环境）。
func (a *API) publicConfig(w http.ResponseWriter, r *http.Request) {
	baseURL := strings.TrimSpace(a.cfg.PublicBaseURL)
	if baseURL == "" {
		scheme := "https"
		if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "http"
		}
		baseURL = scheme + "://" + r.Host
	}
	// 两类客户端的地址由后端一次算好下发，前端不再各自拼 /v1，避免「带不带 /v1」
	// 的歧义。api_base_url / chat_path 保留原语义，兼容存量前端与调用方。
	root := strings.TrimRight(baseURL, "/")
	writeJSON(w, 200, map[string]any{
		"api_base_url":       root,
		"chat_path":          "/v1/chat/completions",
		"openai_base_url":    root + "/v1",
		"anthropic_base_url": root,
		"messages_path":      "/v1/messages",
	})
}

// keyInfo 返回当前用户的 API Key 列表（不返回明文/哈希），含每把 Key 本月用量。
// 用量按 usage_logs.api_key_id 聚合，只统计本月，供「模型配置」页一屏展示。
func (a *API) keyInfo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var tenantID string
	if err := a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`,
		userIDFrom(r)).Scan(&tenantID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "tenant not found"})
		return
	}
	// 「本月」一律指当前计费周期，与 /limits、/usage 同源；不再用 DB 本地时间的自然月。
	_, _, periodStart, periodEnd := a.currentCycleCredits(ctx, tenantID, time.Now())
	rows, err := a.pg.Query(ctx, `
		SELECT k.id::text, k.key_prefix, k.status, k.created_at::text,
		       COALESCE(SUM(u.prompt_tokens + u.completion_tokens),0)::bigint AS month_tokens,
		       COUNT(u.id)::bigint AS requests,
		       MAX(u.created_at)::text AS last_used_at
		FROM api_keys k
		LEFT JOIN usage_logs u
		       ON u.api_key_id = k.id
		      AND u.created_at >= $2 AND u.created_at < $3
		WHERE k.tenant_id=$1
		GROUP BY k.id, k.key_prefix, k.status, k.created_at
		ORDER BY k.created_at DESC LIMIT 20`, tenantID, periodStart, periodEnd)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	type keyView struct {
		ID          string  `json:"id"`
		Prefix      string  `json:"key_prefix"`
		Status      string  `json:"status"`
		CreatedAt   string  `json:"created_at"`
		MonthTokens int64   `json:"month_tokens"`
		Requests    int64   `json:"requests"`
		LastUsedAt  *string `json:"last_used_at"`
	}
	keys := []keyView{}
	for rows.Next() {
		var k keyView
		var lastUsed *string
		if err := rows.Scan(&k.ID, &k.Prefix, &k.Status, &k.CreatedAt,
			&k.MonthTokens, &k.Requests, &lastUsed); err != nil {
			continue
		}
		k.LastUsedAt = lastUsed
		keys = append(keys, k)
	}
	writeJSON(w, 200, map[string]any{"keys": keys})
}

// createKey 只在「账户一把 Key 都没有」时兜底创建一把。
// 一个账户只保留一把 API Key：多把 Key 会让额度看起来各自不同，也与
// 「升级 / 降级沿用原 Key」冲突。已有 Key 时请到「API Key」页轮换。
// 校验登录密码 + 生效订阅，限额从套餐读取，明文只返回一次。
func (a *API) createKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if req.Password == "" {
		writeJSON(w, 400, map[string]string{"error": "请输入当前登录密码"})
		return
	}
	ctx := r.Context()
	uid := userIDFrom(r)
	var pwHash string
	if err := a.pg.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1`, uid).Scan(&pwHash); err != nil {
		writeJSON(w, 404, map[string]string{"error": "user not found"})
		return
	}
	if !checkPassword(pwHash, req.Password) {
		writeJSON(w, 400, map[string]string{"error": "当前密码不正确"})
		return
	}
	var tenantID string
	if err := a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`, uid).Scan(&tenantID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "tenant not found"})
		return
	}
	// 限额从生效订阅的套餐读取；无生效套餐则不允许创建，避免绕过付费。
	var rpm, conc int
	var daily int64
	if err := a.pg.QueryRow(ctx, `
		SELECT p.rpm_limit, p.concurrency_limit, p.daily_token_limit
		FROM subscriptions s JOIN plans p ON p.id=`+billing.EffectivePlanIDExpr+`
		WHERE s.tenant_id=$1 AND s.status='active'`, tenantID).
		Scan(&rpm, &conc, &daily); err != nil {
		writeJSON(w, 403, map[string]string{"error": "没有生效的套餐，请先购买后再创建 Key"})
		return
	}
	var activeCount int
	_ = a.pg.QueryRow(ctx, `SELECT COUNT(*)::int FROM api_keys WHERE tenant_id=$1 AND status='active'`, tenantID).Scan(&activeCount)
	if activeCount >= 1 {
		writeJSON(w, 409, map[string]string{"error": "一个账户只保留一把 API Key；如需更换请到「API Key」页轮换"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "自助创建"
	}
	plain := "sk-wb-" + randomHex(16)
	if _, err := a.pg.Exec(ctx, `
		INSERT INTO api_keys(id, tenant_id, name, key_prefix, key_hash, rpm_limit, concurrency_limit, daily_token_limit)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		util.NewID(), tenantID, name, plain[:12], util.HashKey(a.pepper, plain), rpm, conc, daily); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]any{
		"api_key_plaintext": plain,
		"note":              "新 Key 已创建，明文只返回这一次，请立即保存",
	})
}

// rotateKey 用户自助轮换 API Key：验证登录密码后停用当前所有 active key，
// 按「当前生效套餐」的额度签发新 key（不继承旧 Key 的开通快照，否则轮换后
// 仍停留在旧套餐值）。明文只返回这一次，数据库只存 HMAC 摘要。
// 一个账户轮换前后始终只有一把 active Key。
func (a *API) rotateKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if req.Password == "" {
		writeJSON(w, 400, map[string]string{"error": "请输入当前登录密码"})
		return
	}
	ctx := r.Context()
	uid := userIDFrom(r)
	var pwHash string
	if err := a.pg.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1`, uid).Scan(&pwHash); err != nil {
		writeJSON(w, 404, map[string]string{"error": "user not found"})
		return
	}
	if !checkPassword(pwHash, req.Password) {
		writeJSON(w, 400, map[string]string{"error": "当前密码不正确"})
		return
	}
	var tenantID string
	if err := a.pg.QueryRow(ctx, `SELECT id::text FROM tenants WHERE owner_user_id=$1`, uid).Scan(&tenantID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "tenant not found"})
		return
	}

	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var rpm, conc int
	var daily int64
	// 额度数值从当前生效套餐读取，不再从「最近一把旧 Key」继承快照。
	if err := tx.QueryRow(ctx, `
		SELECT p.rpm_limit, p.concurrency_limit, p.daily_token_limit
		FROM subscriptions s JOIN plans p ON p.id=`+billing.EffectivePlanIDExpr+`
		WHERE s.tenant_id=$1 AND s.status='active'`, tenantID).
		Scan(&rpm, &conc, &daily); err != nil {
		writeJSON(w, 400, map[string]string{"error": "没有生效的套餐，请先购买套餐"})
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE api_keys SET status='revoked', revoked_at=now()
		WHERE tenant_id=$1 AND status='active'`, tenantID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	plain := "sk-wb-" + randomHex(16)
	if _, err := tx.Exec(ctx, `
		INSERT INTO api_keys(id, tenant_id, name, key_prefix, key_hash, rpm_limit, concurrency_limit, daily_token_limit)
		VALUES($1,$2,'自助轮换',$3,$4,$5,$6,$7)`,
		util.NewID(), tenantID, plain[:12], util.HashKey(a.pepper, plain), rpm, conc, daily); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	// 清掉未领取的旧凭据，避免用户之后再领取到已停用的 Key。
	if _, err := tx.Exec(ctx, `
		UPDATE orders SET pending_credentials=NULL, credentials_taken_at=now()
		WHERE user_id=$1 AND pending_credentials IS NOT NULL`, uid); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]any{
		"api_key_plaintext": plain,
		"note":              "旧 Key 已立即停用，新 Key 只返回这一次",
	})
}
