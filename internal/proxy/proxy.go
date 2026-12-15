package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"aiporto/internal/auth"
	"aiporto/internal/autostrategy"
	"aiporto/internal/branding"
	"aiporto/internal/capability"
	"aiporto/internal/metering"
	"aiporto/internal/metrics"
	"aiporto/internal/modality"
	"aiporto/internal/modelkind"
	"aiporto/internal/quota"
	"aiporto/internal/routing"
	"aiporto/internal/util"
)

var usageRe = regexp.MustCompile(`"usage"\s*:\s*(\{[^}]*\})`)

// upstreamPath 把网关对外的 /v1/... 映射到厂商实际路径。
// 具体规则见 util.UpstreamPath：版本化 Base URL（/v1 /v3 /v4）不再重复拼 /v1，
// 这样火山方舟 Agent/Coding Plan、方舟按量版、智谱等都能用「标准」协议直接连上。
func upstreamPath(protocol, baseURL, incoming string) string {
	return util.UpstreamPath(protocol, baseURL, incoming)
}

type Handler struct {
	authn    *auth.Authenticator
	limiter  *quota.Limiter
	router   *routing.Router
	reporter *metering.Reporter
	client   *http.Client
}

func New(a *auth.Authenticator, l *quota.Limiter, r *routing.Router, rep *metering.Reporter, c *http.Client) *Handler {
	return &Handler{authn: a, limiter: l, router: r, reporter: rep, client: c}
}

// ServeModels 实现 OpenAI 兼容的 GET /v1/models：返回当前客户 Key 所属租户可调用的全部模型别名。
// 与对话请求共用同一套路由过滤条件，保证「列表里能看到的」就一定「调得通」。
// owned_by 用品牌别名白标，不暴露上游真实厂商（与 /api/user/models 的 provider 同源）。
// 额外附带功能性质 kind / kind_label（标签文案取自 internal/modelkind，与用户端页面同源）；
// 这是 OpenAI 兼容对象的附加字段，标准客户端会忽略。类型查询失败时静默降级为不带这两个字段，
// 不让附带信息拖垮主列表。
func (h *Handler) ServeModels(w http.ResponseWriter, r *http.Request) {
	identity, err := h.authn.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	aliases, err := h.router.AvailableModels(r.Context(), identity.TenantID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "cannot list models")
		return
	}
	kinds, _ := h.router.ModelKinds(r.Context(), identity.TenantID)
	mods, _ := h.router.ModelModalities(r.Context(), identity.TenantID)
	type modelObject struct {
		ID                  string   `json:"id"`
		Object              string   `json:"object"`
		Created             int64    `json:"created"`
		OwnedBy             string   `json:"owned_by"`
		Kind                string   `json:"kind,omitempty"`
		KindLabel           string   `json:"kind_label,omitempty"`
		KindNote            string   `json:"kind_note,omitempty"`
		InputModalities     []string `json:"input_modalities,omitempty"`
		InputModalityLabels []string `json:"input_modality_labels,omitempty"`
		Capability          string   `json:"capability,omitempty"`
		CapabilityLabel     string   `json:"capability_label,omitempty"`
		CapabilityNote      string   `json:"capability_note,omitempty"`
		Endpoint            string   `json:"endpoint,omitempty"`
		CreditsPerCall      int64    `json:"credits_per_call,omitempty"`
	}
	data := make([]modelObject, 0, len(aliases))
	for _, alias := range aliases {
		obj := modelObject{ID: alias, Object: "model", Created: time.Now().Unix(), OwnedBy: branding.ProviderName}
		if code, ok := kinds[alias]; ok {
			info := modelkind.Lookup(code)
			obj.Kind, obj.KindLabel = info.Code, info.Label
		}
		if caps, ok := mods[alias]; ok {
			obj.InputModalities = modality.NormalizeSet(caps)
			for _, m := range obj.InputModalities {
				obj.InputModalityLabels = append(obj.InputModalityLabels, modality.Lookup(m).Label)
			}
		}
		data = append(data, obj)
	}
	// auto 是网关内置的虚拟别名，不对应 routing_rules 里的一行，因此 AvailableModels
	// 查不到它；开关打开且运营没有自建同名路由时，作为额外一项列出供 SDK 发现。
	if h.router.AutoEnabled() {
		exists := false
		for _, alias := range aliases {
			if alias == routing.AutoAliasName {
				exists = true
				break
			}
		}
		if !exists {
			autoMods := routing.SupportedModalities()
			autoLabels := make([]string, 0, len(autoMods))
			for _, m := range autoMods {
				autoLabels = append(autoLabels, modality.Lookup(m).Label)
			}
			data = append(data, modelObject{ID: routing.AutoAliasName, Object: "model",
				Created: time.Now().Unix(), OwnedBy: branding.ProviderName,
				Kind: "other", KindLabel: "智能路由",
				KindNote:        autostrategy.Lookup(string(h.router.Strategy(r.Context()))).UserNote,
				InputModalities: autoMods, InputModalityLabels: autoLabels,
				// 明确标成 chat：auto 不在 CapabilityModels 里，客户端按 /v1/models 的
				// capability 字段判断生图能力时，不能把它误当成「无标注的通用模型」。
				// 说明文案给出原生端点上可用 auto 的正确用法，唯一真源在 internal/capability。
				Capability:      string(capability.Chat),
				CapabilityLabel: capability.Lookup(string(capability.Chat)).Label,
				CapabilityNote:  capability.AutoCapabilityNote})
		}
	}
	// 非对话能力不在 routesFor 缓存里（能力闸只放行 chat），用独立轻量查询补进列表，
	// 并标明该调哪个端点、按次点数多少，避免 SDK 拿 /v1/chat/completions 去调生图模型。
	for _, cm := range h.router.CapabilityModels(r.Context(), identity.TenantID) {
		obj := modelObject{ID: cm.Alias, Object: "model", Created: time.Now().Unix(),
			OwnedBy: branding.ProviderName, Kind: cm.Kind, KindLabel: modelkind.Lookup(cm.Kind).Label,
			Capability: cm.Capability, CapabilityLabel: capability.Lookup(cm.Capability).Label,
			CapabilityNote: capability.Lookup(cm.Capability).ClientNote,
			Endpoint:       cm.Endpoint, CreditsPerCall: cm.CreditsPerCall}
		if caps, ok := mods[cm.Alias]; ok {
			obj.InputModalities = modality.NormalizeSet(caps)
			for _, m := range obj.InputModalities {
				obj.InputModalityLabels = append(obj.InputModalityLabels, modality.Lookup(m).Label)
			}
		}
		data = append(data, obj)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

// resolveAutoModel 把 auto 虚拟别名改写成按请求所需输入模态选中的目标别名。
// 关键：只改「交给 Resolve 的名字」，不改 model 本身——账单 model_alias 与客户端响应里
// 仍应是用户实际填的 auto，真正扣费的模型由 Resolve 返回的候选倍率与 model_resolved 决定。
// 因此整条预扣 / 结算 / 用量日志链路零改动，计费天然按切换到的模型走。
// selected 非空时由调用方写入 X-Aiporto-Auto-Model 响应头，便于复现与排查。
func (h *Handler) resolveAutoModel(r *http.Request, tenantID, requested string, body []byte) (resolveModel, selected string, err error) {
	if requested != routing.AutoAliasName {
		return requested, "", nil
	}
	required := routing.DetectModalities(body, r.Header.Get(routing.AutoKindHeader))
	for _, m := range required {
		if !routing.SupportedModality(m) {
			return requested, "", fmt.Errorf("%w: %q (gateway currently serves text and image input only; audio/video input needs endpoint adaptation)",
				routing.ErrAutoUnsupportedModality, m)
		}
	}
	target, err := h.router.AutoAlias(r.Context(), tenantID, required)
	if errors.Is(err, routing.ErrAutoOff) {
		// 开关关闭或运营自建了同名路由：按普通别名交给 Resolve 处理。
		return requested, "", nil
	}
	if errors.Is(err, routing.ErrAutoUnsupportedModality) {
		return requested, "", err
	}
	if err != nil {
		return requested, "", fmt.Errorf("auto route: %w, contact the operator to add a model covering these input modalities", routing.ErrAutoNoTarget)
	}
	return target, target, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	metrics.Requests.Add(1)

	identity, err := h.authn.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "cannot read body")
		return
	}

	// 模型名即路由：只换了 model、没换 Base URL 的生图 / 生视频请求在这里改投到
	// 对应能力端点与上游 URL，客户端 URL 不变；对话模型继续走下面的 chat 链路。
	if h.dispatchCapability(w, r, identity, body, capability.StyleOpenAI) {
		return
	}

	model, stream, inputText, err := parseRequest(body)
	if err != nil || model == "" {
		writeError(w, http.StatusBadRequest, "invalid body or missing model")
		return
	}
	inputTokens := util.EstimateTokens(inputText)

	resolveModel, autoSelected, autoErr := h.resolveAutoModel(r, identity.TenantID, model, body)
	if autoErr != nil {
		code := http.StatusNotFound
		if errors.Is(autoErr, routing.ErrAutoUnsupportedModality) {
			code = http.StatusBadRequest
		}
		writeError(w, code, autoErr.Error())
		return
	}
	if autoSelected != "" {
		w.Header().Set(routing.AutoSelectedHeader, autoSelected)
	}

	candidates, err := h.router.Resolve(r.Context(), identity.TenantID, resolveModel)
	if err != nil {
		writeError(w, http.StatusNotFound, "no route for model")
		return
	}

	requestID := util.NewID()
	// 输入 / 输出分开估算：旧口径把两者相加乘单一倍率，新口径各自乘自己的倍率。
	estimateIn := inputTokens
	estimateOut := outputPreEstimate(body)
	hold := candidates[0]
	var decision quota.Decision
	if hold.Split {
		decision, err = h.limiter.AcquireSplit(r.Context(), identity, requestID,
			estimateIn, estimateOut, hold.InputMultiplier, hold.OutputMultiplier)
	} else {
		decision, err = h.limiter.Acquire(r.Context(), identity, requestID,
			estimateIn+estimateOut, hold.Multiplier)
	}
	if err != nil {
		metrics.QuotaErrors.Add(1)
		writeError(w, http.StatusServiceUnavailable, "quota service unavailable")
		return
	}
	if !decision.Allowed {
		metrics.Rejected429.Add(1)
		w.Header().Set("Retry-After", fmt.Sprintf("%d", decision.RetryAfter))
		writeError(w, http.StatusTooManyRequests, "quota exceeded: "+decision.Reason)
		return
	}

	var promptTokens, completionTokens, statusCode, ttftMS int
	used := candidates[0]

	// 无论成功、失败还是客户端断连，都释放并发占位并把预扣校正为真实用量。
	defer func() {
		metrics.Observe(time.Since(started))
		bg := context.Background()
		actualIn, actualOut := promptTokens, completionTokens
		// 预扣口径与最终命中口径可能不同（故障转移跨越新旧配置），分别折算，
		// 结算 delta 才精确，日 / 月点数计数器不会残留或倒退。
		holdCredits := quota.EstimateCredits(estimateIn+estimateOut, hold.Multiplier)
		actCredits := quota.EstimateCredits(actualIn+actualOut, used.Multiplier)
		if hold.Split {
			holdCredits = quota.EstimateCreditsSplit(estimateIn, estimateOut, hold.InputMultiplier, hold.OutputMultiplier)
		}
		if used.Split {
			actCredits = quota.EstimateCreditsSplit(actualIn, actualOut, used.InputMultiplier, used.OutputMultiplier)
		}
		h.limiter.SettleCredits(bg, identity, requestID, holdCredits, actCredits)
		var inPrice, outPrice *float64
		if used.InputPrice != 0 || used.OutputPrice != 0 {
			in, out := used.InputPrice, used.OutputPrice
			inPrice, outPrice = &in, &out
		}
		h.reporter.Enqueue(metering.Record{
			RequestID:        requestID,
			TenantID:         identity.TenantID,
			KeyID:            identity.KeyID,
			ProviderID:       used.Provider.ID,
			UpstreamKeyID:    used.KeyID,
			ModelAlias:       model,
			ModelResolved:    used.Model,
			Endpoint:         r.URL.Path,
			Stream:           stream,
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			StatusCode:       statusCode,
			LatencyMS:        int(time.Since(started).Milliseconds()),
			TTFTMS:           ttftMS,
			CreatedAt:        time.Now().UTC(),
			Credits:          float64(actCredits),
			Multiplier:       used.Multiplier,
			InputPrice:       inPrice,
			OutputPrice:      outPrice,
			InputMultiplier:  splitSnapshot(used, true),
			OutputMultiplier: splitSnapshot(used, false),
		})
	}()

	// 客户端发非流式 chat/completions 时，网关向上游改用流式，再把 SSE 聚合回
	// 标准非流式 JSON。这样 reasoning 模型不会因迟迟不返回响应头而触发 502，
	// 终端用户也无需关心 stream:true。详见 stream_bridge.go。
	bridge := !stream && strings.HasSuffix(r.URL.Path, "/chat/completions")
	var lastErr error
	committed := false
	attempts := len(candidates)
	if attempts > 2 {
		attempts = 2 // 最多失败重试一次
	}

	for i := 0; i < attempts; i++ {
		c := candidates[i]
		used = c

		// 每个候选都要用「自己的」真实模型名改写；故障转移时不能沿用第一个候选的模型。
		upBody := rewriteModel(body, c.Model)
		if bridge {
			upBody = rewriteStreamForUpstream(upBody)
		}

		upReq, err := http.NewRequestWithContext(r.Context(), r.Method,
			strings.TrimRight(c.Provider.BaseURL, "/")+upstreamPath(c.Provider.Protocol, c.Provider.BaseURL, r.URL.Path), bytes.NewReader(upBody))
		if err != nil {
			clear(c.PlainKey)
			statusCode = 502
			continue
		}
		copyRequestHeaders(upReq.Header, r.Header)
		upReq.Header.Set("Authorization", "Bearer "+string(c.PlainKey))
		upReq.Header.Set("X-Request-Id", requestID)
		upReq.Host = ""

		resp, err := h.client.Do(upReq)
		if err != nil {
			metrics.UpstreamFailures.Add(1)
			clear(c.PlainKey)
			lastErr = err
			statusCode = 502
			continue
		}

		// 只有尚未向客户端写出任何内容时才允许重试；SSE 一旦开始输出就不可重试。
		if resp.StatusCode >= 500 && !committed && i+1 < attempts {
			metrics.UpstreamFailures.Add(1)
			resp.Body.Close()
			clear(c.PlainKey)
			statusCode = resp.StatusCode
			continue
		}

		// 非流式桥接：上游已立刻返回 SSE 响应头，这里读完整条流并聚合为
		// OpenAI 标准 chat.completion JSON，客户端完全感知不到内部用了流式。
		if bridge && resp.StatusCode >= 200 && resp.StatusCode < 300 && isSSEResponse(resp) {
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			resp.Body.Close()
			clear(c.PlainKey)
			if readErr == nil {
				if out, ok := aggregateChatSSE(raw, model, inputTokens); ok {
					bridgedCapture := newCapture(256 << 10)
					_, _ = bridgedCapture.Write(out)
					copyResponseHeaders(w.Header(), resp.Header)
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.Header().Del("Cache-Control")
					w.Header().Del("Content-Length")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(out)
					statusCode = http.StatusOK
					committed = true
					ttftMS = int(time.Since(started).Milliseconds())
					promptTokens, completionTokens = tokensFromCapture(bridgedCapture.Bytes(), inputTokens, false)
					return
				}
			}
			// 聚合失败时不能把 SSE 硬塞给期待 JSON 的客户端，返回可诊断的错误。
			statusCode = http.StatusBadGateway
			committed = true
			writeError(w, http.StatusBadGateway, "upstream unavailable: 上游流式响应无法聚合为非流式结果，请稍后重试或联系运营方核查该模型通道")
			return
		}

		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		statusCode = resp.StatusCode
		committed = true

		captured := newCapture(256 << 10)
		tee := io.TeeReader(resp.Body, captured)
		fw := &flushWriter{w: w, rc: http.NewResponseController(w)}
		buf := make([]byte, 16<<10)
		for {
			n, readErr := tee.Read(buf)
			if n > 0 {
				if ttftMS == 0 {
					ttftMS = int(time.Since(started).Milliseconds())
				}
				if _, writeErr := fw.Write(buf[:n]); writeErr != nil {
					break
				}
			}
			if readErr != nil {
				break
			}
		}
		resp.Body.Close()
		clear(c.PlainKey)

		promptTokens, completionTokens = tokensFromCapture(captured.Bytes(), inputTokens, stream)
		return
	}

	if !committed {
		if statusCode == 0 {
			statusCode = 502
		}
		writeError(w, statusCode, h.upstreamUnavailable(lastErr))
	}
}

// ServeMessages 实现 Anthropic Messages API 的 POST /v1/messages。
// Claude Code / CC Switch 等客户端可把 ANTHROPIC_BASE_URL 直接指向本网关，
// 用客户 Key（sk-wb-）鉴权，流量同样纳入统一限流、路由与计量，无需本地协议转换代理。
func (h *Handler) ServeMessages(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	metrics.Requests.Add(1)

	// Claude Code 用 ANTHROPIC_AUTH_TOKEN 时发 Authorization: Bearer，
	// 用 ANTHROPIC_API_KEY 时发 x-api-key；两种都接受。
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		if k := r.Header.Get("X-Api-Key"); k != "" {
			authHeader = "Bearer " + k
		}
	}
	identity, err := h.authn.Authenticate(r.Context(), authHeader)
	if err != nil {
		writeAnthropicError(w, http.StatusUnauthorized, anthropicErrBody("unauthorized: invalid Aiporto API Key"))
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, anthropicErrBody("cannot read body"))
		return
	}
	// Anthropic 入口同样按模型名分派：Claude Code 等只换 model 也能直连生图 / 生视频，
	// 响应会包装成 Anthropic message 形状，客户端 URL 与协议都不用改。
	if h.dispatchCapability(w, r, identity, body, capability.StyleAnthropic) {
		return
	}

	model, stream, inputText, err := parseAnthropicRequest(body)
	if err != nil || model == "" {
		writeAnthropicError(w, http.StatusBadRequest, anthropicErrBody("invalid body or missing model"))
		return
	}
	inputTokens := util.EstimateTokens(inputText)

	resolveModel, autoSelected, autoErr := h.resolveAutoModel(r, identity.TenantID, model, body)
	if autoErr != nil {
		code := http.StatusNotFound
		if errors.Is(autoErr, routing.ErrAutoUnsupportedModality) {
			code = http.StatusBadRequest
		}
		writeAnthropicError(w, code, anthropicErrBody(autoErr.Error()))
		return
	}
	if autoSelected != "" {
		w.Header().Set(routing.AutoSelectedHeader, autoSelected)
	}

	candidates, err := h.router.Resolve(r.Context(), identity.TenantID, resolveModel)
	if err != nil {
		writeAnthropicError(w, http.StatusNotFound, anthropicErrBody("no route for model: "+model))
		return
	}

	requestID := util.NewID()
	// 输入 / 输出分开估算：旧口径把两者相加乘单一倍率，新口径各自乘自己的倍率。
	estimateIn := inputTokens
	estimateOut := outputPreEstimate(body)
	hold := candidates[0]
	var decision quota.Decision
	if hold.Split {
		decision, err = h.limiter.AcquireSplit(r.Context(), identity, requestID,
			estimateIn, estimateOut, hold.InputMultiplier, hold.OutputMultiplier)
	} else {
		decision, err = h.limiter.Acquire(r.Context(), identity, requestID,
			estimateIn+estimateOut, hold.Multiplier)
	}
	if err != nil {
		metrics.QuotaErrors.Add(1)
		writeAnthropicError(w, http.StatusServiceUnavailable, anthropicErrBody("quota service unavailable"))
		return
	}
	if !decision.Allowed {
		metrics.Rejected429.Add(1)
		w.Header().Set("Retry-After", fmt.Sprintf("%d", decision.RetryAfter))
		writeAnthropicError(w, http.StatusTooManyRequests, anthropicErrBody("quota exceeded: "+decision.Reason))
		return
	}

	var promptTokens, completionTokens, statusCode, ttftMS int
	used := candidates[0]
	defer func() {
		metrics.Observe(time.Since(started))
		bg := context.Background()
		actualIn, actualOut := promptTokens, completionTokens
		// 预扣口径与最终命中口径可能不同（故障转移跨越新旧配置），分别折算，
		// 结算 delta 才精确，日 / 月点数计数器不会残留或倒退。
		holdCredits := quota.EstimateCredits(estimateIn+estimateOut, hold.Multiplier)
		actCredits := quota.EstimateCredits(actualIn+actualOut, used.Multiplier)
		if hold.Split {
			holdCredits = quota.EstimateCreditsSplit(estimateIn, estimateOut, hold.InputMultiplier, hold.OutputMultiplier)
		}
		if used.Split {
			actCredits = quota.EstimateCreditsSplit(actualIn, actualOut, used.InputMultiplier, used.OutputMultiplier)
		}
		h.limiter.SettleCredits(bg, identity, requestID, holdCredits, actCredits)
		var inPrice, outPrice *float64
		if used.InputPrice != 0 || used.OutputPrice != 0 {
			in, out := used.InputPrice, used.OutputPrice
			inPrice, outPrice = &in, &out
		}
		h.reporter.Enqueue(metering.Record{
			RequestID:        requestID,
			TenantID:         identity.TenantID,
			KeyID:            identity.KeyID,
			ProviderID:       used.Provider.ID,
			UpstreamKeyID:    used.KeyID,
			ModelAlias:       model,
			ModelResolved:    used.Model,
			Endpoint:         "/v1/messages",
			Stream:           stream,
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			StatusCode:       statusCode,
			LatencyMS:        int(time.Since(started).Milliseconds()),
			TTFTMS:           ttftMS,
			CreatedAt:        time.Now().UTC(),
			Credits:          float64(actCredits),
			Multiplier:       used.Multiplier,
			InputPrice:       inPrice,
			OutputPrice:      outPrice,
			InputMultiplier:  splitSnapshot(used, true),
			OutputMultiplier: splitSnapshot(used, false),
		})
	}()

	var lastErr error
	committed := false
	attempts := len(candidates)
	if attempts > 2 {
		attempts = 2
	}

	for i := 0; i < attempts; i++ {
		c := candidates[i]
		used = c
		native := util.IsAnthropicProtocol(c.Provider.Protocol)
		// 转换模式下客户端发非流式时，同样向上游改用流式再聚合，避免响应头超时。
		// 原生 Anthropic 上游的事件格式不同，保持原样透传。
		bridge := !stream && !native

		// 上游本身说 Anthropic 协议时纯透传；否则转成 OpenAI chat/completions。
		var upstreamBody []byte
		incomingPath := "/v1/messages"
		if native {
			upstreamBody = rewriteModel(body, c.Model)
		} else {
			upstreamBody, err = anthropicToOpenAI(body, c.Model)
			if err != nil {
				writeAnthropicError(w, http.StatusBadRequest, anthropicErrBody("cannot convert request: "+err.Error()))
				return
			}
			incomingPath = "/v1/chat/completions"
			if bridge {
				upstreamBody = rewriteStreamForUpstream(upstreamBody)
			}
		}

		url := strings.TrimRight(c.Provider.BaseURL, "/") +
			upstreamPath(c.Provider.Protocol, c.Provider.BaseURL, incomingPath)
		upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, bytes.NewReader(upstreamBody))
		if err != nil {
			clear(c.PlainKey)
			statusCode = 502
			continue
		}
		copyRequestHeaders(upReq.Header, r.Header)
		// 客户端自带的 Anthropic 头不能带到上游，换成上游厂商的 Key。
		upReq.Header.Del("X-Api-Key")
		upReq.Header.Del("Anthropic-Version")
		upReq.Header.Set("Content-Type", "application/json")
		upReq.Header.Set("Authorization", "Bearer "+string(c.PlainKey))
		if native {
			upReq.Header.Set("X-Api-Key", string(c.PlainKey))
			upReq.Header.Set("Anthropic-Version", "2023-06-01")
		}
		upReq.Header.Set("X-Request-Id", requestID)
		upReq.Host = ""

		resp, err := h.client.Do(upReq)
		if err != nil {
			metrics.UpstreamFailures.Add(1)
			clear(c.PlainKey)
			lastErr = err
			statusCode = 502
			continue
		}
		if resp.StatusCode >= 500 && !committed && i+1 < attempts {
			metrics.UpstreamFailures.Add(1)
			resp.Body.Close()
			clear(c.PlainKey)
			statusCode = resp.StatusCode
			continue
		}

		statusCode = resp.StatusCode
		committed = true
		captured := newCapture(256 << 10)
		rc := http.NewResponseController(w)
		fw := &flushWriter{w: w, rc: rc}
		flush := func() { _ = rc.Flush() }

		// 转换模式下的上游错误需要包成 Anthropic 格式；原生模式上游本身就是 Anthropic，原样透传。
		if !native && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_, _ = captured.Write(raw)
			resp.Body.Close()
			clear(c.PlainKey)
			writeAnthropicError(w, resp.StatusCode, raw)
			promptTokens, completionTokens = tokensFromCapture(captured.Bytes(), inputTokens, stream)
			return
		}

		// 非流式 + 转换模式：上游已立刻返回 SSE 响应头，聚合成 OpenAI 非流式 JSON
		// 后再转成 Anthropic message，客户端无需 stream:true 也不会触发 502。
		if bridge && resp.StatusCode >= 200 && resp.StatusCode < 300 && isSSEResponse(resp) {
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			resp.Body.Close()
			clear(c.PlainKey)
			if readErr == nil {
				if out, ok := aggregateChatSSE(raw, model, inputTokens); ok {
					msg := openaiToAnthropicMessage(out, model)
					if msg == nil {
						msg = out
					}
					_, _ = captured.Write(msg)
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(msg)
					statusCode = http.StatusOK
					ttftMS = int(time.Since(started).Milliseconds())
					promptTokens, completionTokens = tokensFromCapture(captured.Bytes(), inputTokens, false)
					return
				}
			}
			statusCode = http.StatusBadGateway
			writeAnthropicError(w, http.StatusBadGateway, anthropicErrBody("upstream unavailable: 上游流式响应无法聚合为非流式结果，请稍后重试或联系运营方核查该模型通道"))
			return
		}

		if native {
			copyResponseHeaders(w.Header(), resp.Header)
		} else if stream {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		} else {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)

		tee := io.TeeReader(resp.Body, captured)
		buf := make([]byte, 16<<10)

		if native {
			for {
				n, readErr := tee.Read(buf)
				if n > 0 {
					if ttftMS == 0 {
						ttftMS = int(time.Since(started).Milliseconds())
					}
					if _, writeErr := fw.Write(buf[:n]); writeErr != nil {
						break
					}
				}
				if readErr != nil {
					break
				}
			}
		} else if !stream {
			raw, _ := io.ReadAll(tee)
			out := openaiToAnthropicMessage(raw, model)
			if out == nil {
				out = raw
			}
			_, _ = fw.Write(out)
		} else {
			sse := newAnthropicSSE(fw, flush, model)
			for {
				n, readErr := tee.Read(buf)
				if n > 0 {
					if ttftMS == 0 {
						ttftMS = int(time.Since(started).Milliseconds())
					}
					if _, writeErr := sse.Write(buf[:n]); writeErr != nil {
						break
					}
				}
				if readErr != nil {
					break
				}
			}
			sse.Finish()
		}

		resp.Body.Close()
		clear(c.PlainKey)
		promptTokens, completionTokens = tokensFromCapture(captured.Bytes(), inputTokens, stream)
		return
	}

	if !committed {
		if statusCode == 0 {
			statusCode = 502
		}
		writeAnthropicError(w, statusCode, anthropicErrBody(h.upstreamUnavailable(lastErr)))
	}
}

// ServeCountTokens 是 Anthropic 的 token 计数端点，Claude Code 在长上下文场景会调用。
// 用本地保守估算，不发上游请求，避免额外往返。
func (h *Handler) ServeCountTokens(w http.ResponseWriter, r *http.Request) {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		if k := r.Header.Get("X-Api-Key"); k != "" {
			authHeader = "Bearer " + k
		}
	}
	if _, err := h.authn.Authenticate(r.Context(), authHeader); err != nil {
		writeAnthropicError(w, http.StatusUnauthorized, anthropicErrBody("unauthorized"))
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"input_tokens": util.EstimateTokens(string(body))})
}

func parseRequest(body []byte) (model string, stream bool, inputText string, err error) {
	var obj map[string]json.RawMessage
	if err = json.Unmarshal(body, &obj); err != nil {
		return
	}
	if v, ok := obj["model"]; ok {
		_ = json.Unmarshal(v, &model)
	}
	if v, ok := obj["stream"]; ok {
		_ = json.Unmarshal(v, &stream)
	}
	inputText = string(obj["messages"])
	return
}

func outputPreEstimate(body []byte) int {
	var obj struct {
		MaxTokens int `json:"max_tokens"`
	}
	_ = json.Unmarshal(body, &obj)
	out := quota.PreEstimateOutputDefault
	if obj.MaxTokens > 0 {
		out = obj.MaxTokens
	}
	if out > quota.PreEstimateOutputCap {
		out = quota.PreEstimateOutputCap
	}
	return out
}

// splitSnapshot 固化本次实际使用的输入 / 输出倍率到用量日志。
// 旧单倍率口径返回 nil（写库为 NULL），历史账单不会被新列误读。
func splitSnapshot(c routing.Candidate, input bool) *float64 {
	if !c.Split {
		return nil
	}
	v := c.OutputMultiplier
	if input {
		v = c.InputMultiplier
	}
	return &v
}

func rewriteModel(body []byte, resolved string) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return body
	}
	b, err := json.Marshal(resolved)
	if err != nil {
		return body
	}
	obj["model"] = b
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

func copyRequestHeaders(dst, src http.Header) {
	// x-aiporto-* 是网关自己消费的控制头，绝不透传给上游厂商，避免污染上游请求。
	skip := map[string]bool{"authorization": true, "content-length": true, "transfer-encoding": true,
		"connection": true, "host": true, "x-api-key": true,
		"x-aiporto-model": true, "x-aiporto-task-id": true, "x-aiporto-task-action": true,
		"x-aiporto-kind": true, "x-aiporto-auto-model": true}
	for k, values := range src {
		if skip[strings.ToLower(k)] {
			continue
		}
		for _, v := range values {
			dst.Add(k, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header) {
	skip := map[string]bool{"content-length": true, "transfer-encoding": true, "connection": true, "content-encoding": true}
	for k, values := range src {
		if skip[strings.ToLower(k)] {
			continue
		}
		for _, v := range values {
			dst.Add(k, v)
		}
	}
}

type flushWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f *flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	_ = f.rc.Flush()
	return n, err
}

type capture struct {
	buf []byte
	max int
}

func newCapture(max int) *capture { return &capture{max: max} }

func (c *capture) Write(p []byte) (int, error) {
	c.buf = append(c.buf, p...)
	if len(c.buf) > c.max {
		c.buf = append([]byte(nil), c.buf[len(c.buf)-c.max:]...)
	}
	return len(p), nil
}

func (c *capture) Bytes() []byte { return c.buf }

func tokensFromCapture(raw []byte, inputTokens int, stream bool) (int, int) {
	s := string(raw)
	if m := usageRe.FindStringSubmatch(s); len(m) > 1 {
		// OpenAI 用 prompt_tokens/completion_tokens，Anthropic 用 input_tokens/output_tokens。
		var u struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
			Input      int `json:"input_tokens"`
			Output     int `json:"output_tokens"`
		}
		if json.Unmarshal([]byte(m[1]), &u) == nil {
			if u.Prompt+u.Completion > 0 {
				return u.Prompt, u.Completion
			}
			if u.Input+u.Output > 0 {
				return u.Input, u.Output
			}
		}
	}
	return inputTokens, util.EstimateTokens(extractContent(s, stream))
}

// extractContent 兼容四种响应形态，保证原生 Anthropic 透传时也能估算出输出 token。
func extractContent(raw string, stream bool) string {
	var sb strings.Builder
	if !stream {
		var obj struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(raw), &obj) == nil {
			for _, c := range obj.Choices {
				sb.WriteString(c.Message.Content)
			}
		}
		if sb.Len() == 0 {
			var am struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal([]byte(raw), &am) == nil {
				for _, c := range am.Content {
					sb.WriteString(c.Text)
				}
			}
		}
		return sb.String()
	}

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" || payload == "" {
			continue
		}
		var obj struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		// 只有确实含 choices 时才算 OpenAI chunk；否则继续尝试 Anthropic 事件，
		// 因为未知字段在 json.Unmarshal 时不会报错、容易把 Anthropic payload 误吞。
		if json.Unmarshal([]byte(payload), &obj) == nil && len(obj.Choices) > 0 {
			for _, c := range obj.Choices {
				sb.WriteString(c.Delta.Content)
			}
			continue
		}
		// Anthropic 原生透传时的 content_block_delta 事件。
		var delta struct {
			Type  string `json:"type"`
			Delta struct {
				Text string `json:"text"`
			} `json:"delta"`
		}
		if json.Unmarshal([]byte(payload), &delta) == nil && delta.Type == "content_block_delta" {
			sb.WriteString(delta.Delta.Text)
		}
	}
	return sb.String()
}

// upstreamUnavailableMessage 把「网关连不上上游」转成可自查的提示。
// 最常见的原因是带 reasoning 的上游在非流式请求下迟迟不返回响应头，触发
// http.Transport 的 ResponseHeaderTimeout；裸的 "upstream unavailable" 会让
// 终端用户和运营方都不知道该查哪里。
func upstreamUnavailableMessage(lastErr error) string {
	if lastErr == nil {
		return "upstream unavailable"
	}
	low := strings.ToLower(lastErr.Error())
	if strings.Contains(low, "timeout") || strings.Contains(low, "awaiting headers") ||
		strings.Contains(low, "deadline exceeded") {
		return "upstream unavailable: 等待上游响应超时。网关已自动改用上游流式（stream:true）并聚合，若仍超时说明上游通道不可达或长时间挂起；请运营方核查该模型通道的上游地址、密钥与配额，并确认 .env 的 UPSTREAM_HEADER_TIMEOUT 没有残留 15s 旧值（会覆盖代码默认 120s）"
	}
	if strings.Contains(low, "context canceled") {
		return "upstream unavailable: 客户端已断开连接，上游请求被取消"
	}
	return "upstream unavailable: 网关未能连接上游，请联系运营方核查该模型通道的上游地址与密钥"
}

// upstreamUnavailable 在通用诊断后附上网关当前实际生效的响应头超时值。
// 服务器 .env 里残留的 UPSTREAM_HEADER_TIMEOUT=15s 会覆盖代码默认 120s，
// 把实际值写进报错能让运营方一眼看出问题，不必猜。
func (h *Handler) upstreamUnavailable(lastErr error) string {
	msg := upstreamUnavailableMessage(lastErr)
	if h.client != nil {
		if tr, ok := h.client.Transport.(*http.Transport); ok && tr.ResponseHeaderTimeout > 0 {
			msg += fmt.Sprintf("（当前 UPSTREAM_HEADER_TIMEOUT=%s；修改 .env 后必须 docker compose up -d --force-recreate 才生效）", tr.ResponseHeaderTimeout)
		}
	}
	return msg
}

func writeError(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
