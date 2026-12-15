package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aiporto/internal/auth"
	"aiporto/internal/capability"
	"aiporto/internal/metering"
	"aiporto/internal/metrics"
	"aiporto/internal/routing"
	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
)

// 能力端点的控制头：X-Aiporto-Model 让任务查询 / 取消能指定与创建时同一条通道，
// X-Aiporto-Task-Id / X-Aiporto-Task-Action 让「不换 Base URL」的客户端在
// /v1/chat/completions 上完成视频任务轮询与取消。
// X-Aiporto-Capability-Model 回显网关实际选中的别名，客户端据此在后续轮询里带上。
// 这些头都列入 copyRequestHeaders 跳过名单，绝不透传给上游。
const (
	capabilityModelHeader      = "X-Aiporto-Model"
	capabilitySelectedHeader   = "X-Aiporto-Capability-Model"
	capabilityTaskIDHeader     = "X-Aiporto-Task-Id"
	capabilityTaskActionHeader = "X-Aiporto-Task-Action"
	capabilityCodeHeader       = "X-Aiporto-Capability"
)

// capabilityRequest 是一次能力调用的已准备好的上下文。
// 原生能力端点由 prepareCapability 构造；chat 入口分派由 dispatchCapability 直接构造
// （鉴权与 body 已经在主链路做过，不重复处理）。
type capabilityRequest struct {
	identity   auth.Identity
	body       []byte
	alias      string
	taskID     string
	adaptStyle capability.ResponseStyle // 非空表示要把响应包装成 chat 形状
}

func (h *Handler) ServeImageGenerations(w http.ResponseWriter, r *http.Request) {
	h.handleCapabilityEndpoint(w, r, capability.ImageGeneration, capability.OpCreate)
}

func (h *Handler) ServeVideoTaskCreate(w http.ResponseWriter, r *http.Request) {
	h.handleCapabilityEndpoint(w, r, capability.VideoGeneration, capability.OpCreate)
}

func (h *Handler) ServeVideoTaskList(w http.ResponseWriter, r *http.Request) {
	h.handleCapabilityEndpoint(w, r, capability.VideoGeneration, capability.OpList)
}

func (h *Handler) ServeVideoTaskGet(w http.ResponseWriter, r *http.Request) {
	h.handleCapabilityEndpoint(w, r, capability.VideoGeneration, capability.OpGet)
}

func (h *Handler) ServeVideoTaskDelete(w http.ResponseWriter, r *http.Request) {
	h.handleCapabilityEndpoint(w, r, capability.VideoGeneration, capability.OpDelete)
}

// handleCapabilityEndpoint 是原生能力端点的入口。按 body / 头 / query 里的 model
// 校正能力类型（允许客户端把视频模型打到 /v1/images/generations 这类端点上），
// 但绝不回落到 chat 链路，避免与统一分派器形成循环。
func (h *Handler) handleCapabilityEndpoint(w http.ResponseWriter, r *http.Request,
	defaultCap capability.Code, op capability.Operation) {
	cr, ok := h.prepareCapability(w, r, op)
	if !ok {
		return
	}
	cap := defaultCap
	if actual := h.router.CapabilityOf(r.Context(), cr.identity.TenantID, cr.alias); !capability.IsChat(actual) {
		cap = actual
	}
	h.serveCapability(w, r, cr, cap, op)
}

// prepareCapability 完成鉴权、读 body、提取别名与任务 ID。
// 任务 ID 优先取 chi 的 {id} 路径参数（原生端点），再取控制头 / query（chat 入口轮询）。
func (h *Handler) prepareCapability(w http.ResponseWriter, r *http.Request,
	op capability.Operation) (*capabilityRequest, bool) {
	identity, err := h.authn.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	var body []byte
	if op == capability.OpCreate {
		body, err = io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "cannot read body")
			return nil, false
		}
	}
	cr := &capabilityRequest{identity: identity, body: body, alias: modelFrom(r, body),
		taskID: chi.URLParam(r, "id")}
	if cr.taskID == "" {
		cr.taskID = taskIDFrom(r)
	}
	if cr.alias == "" && op == capability.OpCreate {
		writeError(w, http.StatusBadRequest, "missing model: capability requests must carry a routing alias")
		return nil, false
	}
	return cr, true
}

// modelFrom 按 X-Aiporto-Model → ?model= → body.model 的优先级取别名。
// 原生能力端点与统一分派器共用，保证「同一个 model 走到同一条通道」。
func modelFrom(r *http.Request, body []byte) string {
	if v := strings.TrimSpace(r.Header.Get(capabilityModelHeader)); v != "" {
		return v
	}
	if v := strings.TrimSpace(r.URL.Query().Get("model")); v != "" {
		return v
	}
	if len(body) > 0 {
		var obj struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(body, &obj) == nil {
			return strings.TrimSpace(obj.Model)
		}
	}
	return ""
}

func taskIDFrom(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get(capabilityTaskIDHeader)); v != "" {
		return v
	}
	return strings.TrimSpace(r.URL.Query().Get("task_id"))
}

// taskOperation 从控制头 / query 解析「不换 URL 的视频任务动作」。
// 无任务动作时返回 OpCreate（普通生成请求）。
func taskOperation(r *http.Request) (capability.Operation, string) {
	action := strings.ToLower(strings.TrimSpace(r.Header.Get(capabilityTaskActionHeader)))
	if action == "" {
		action = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("action")))
	}
	id := taskIDFrom(r)
	switch action {
	case "list":
		return capability.OpList, ""
	case "delete", "cancel":
		return capability.OpDelete, id
	case "get", "status":
		return capability.OpGet, id
	}
	if id != "" {
		return capability.OpGet, id
	}
	return capability.OpCreate, ""
}

// capabilityLookupAlias 把 auto 虚拟别名折算成能力路由的查询条件。
// 返回空字符串时 capabilityRoutesSQL 的 ($3::text = ” OR ...) 分支生效，
// 给出该能力下按「租户专属优先 → priority → alias → key.priority」排好的全部候选，
// 由 serveCapability 只取第一条；能力本身由端点确定，不需要猜测 prompt 意图。
func capabilityLookupAlias(alias string) (string, bool) {
	if alias == routing.AutoAliasName {
		return "", true
	}
	return alias, false
}

// serveCapability 是生图 / 生视频端点的统一转发与按次计费链路。
// 与 ServeHTTP（chat）刻意分开：不解析 messages 做 token 估算、不做 SSE 聚合、
// 不做协议转换、不做故障转移（异步任务 ID 绑定通道），也不碰 model_pricing。
func (h *Handler) serveCapability(w http.ResponseWriter, r *http.Request, cr *capabilityRequest,
	cap capability.Code, op capability.Operation) {
	started := time.Now()
	metrics.Requests.Add(1)

	// auto 在原生能力端点上可用：能力由端点（defaultCap）确定，不需要猜测 prompt 意图。
	// chat 入口完全不变：dispatchCapability 对 auto 按 chat 兜底，走原链路 +
	// resolveAutoModel（候选池有 capability='chat' 闸），这里绝不做意图猜测。
	// 因此「选 auto 在 /v1/chat/completions 发生图 prompt」仍只会得到对话模型的文字回答，
	// 而生图 / 生视频端点上的 auto 会按该能力的优先级自动挑一个具体别名。
	if h.router == nil {
		writeError(w, http.StatusBadRequest,
			"no "+string(cap)+" route configured; set model to a specific generation alias (see the capability field in GET /v1/models)")
		return
	}
	lookupAlias, autoCapability := capabilityLookupAlias(cr.alias)
	// 运营若自建了名为 auto 的真实能力路由，精确匹配优先（与 chat 链路 ErrAutoOff 一致），
	// 不折算成「该能力下按优先级挑第一条」；CapabilityOf 走 TTL 缓存内 O(1) 判断。
	if autoCapability && !capability.IsChat(h.router.CapabilityOf(r.Context(), cr.identity.TenantID, cr.alias)) {
		lookupAlias, autoCapability = cr.alias, false
	}
	candidates, err := h.router.ResolveCapability(r.Context(), cr.identity.TenantID, cap, lookupAlias)
	if err != nil || len(candidates) == 0 {
		writeError(w, http.StatusNotFound, "no route for capability "+string(cap)+" and model "+cr.alias)
		return
	}
	c := candidates[0]
	// 空别名会解出多条候选，明文 Key 用完要全部清掉，不只清命中的那条。
	defer func() {
		for i := range candidates {
			clear(candidates[i].PlainKey)
		}
	}()
	w.Header().Set(capabilitySelectedHeader, c.Alias)
	w.Header().Set(capabilityCodeHeader, string(cap))
	if autoCapability {
		w.Header().Set(routing.AutoSelectedHeader, c.Alias)
	}

	if (op == capability.OpGet || op == capability.OpDelete) && cr.taskID == "" {
		writeError(w, http.StatusBadRequest, "missing task id")
		return
	}

	billable := capability.Billable(cap, op)
	hold := 0
	var requestID string
	var statusCode int
	actCredits := 0
	if billable {
		if c.CreditsPerCall <= 0 {
			writeError(w, http.StatusBadRequest,
				"credits_per_call is not configured for this capability route; ask the operator to set a per-call price")
			return
		}
		hold = int(c.CreditsPerCall)
		requestID = util.NewID()
		decision, acqErr := h.limiter.AcquireFixedCredits(r.Context(), cr.identity, requestID, hold)
		if acqErr != nil {
			metrics.QuotaErrors.Add(1)
			writeError(w, http.StatusServiceUnavailable, "quota service unavailable")
			return
		}
		if !decision.Allowed {
			metrics.Rejected429.Add(1)
			w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfter))
			writeError(w, http.StatusTooManyRequests, "quota exceeded: "+decision.Reason)
			return
		}
		// 上游受理成功才真正扣点；失败 / 网络错误全额退回，与 chat 链路的
		// 「按真实用量结算」口径一致。视频任务创建成功即扣一次，后续轮询不再扣。
		defer func() {
			bg := context.Background()
			h.limiter.SettleCredits(bg, cr.identity, requestID, hold, actCredits)
			h.reporter.Enqueue(metering.Record{
				RequestID:     requestID,
				TenantID:      cr.identity.TenantID,
				KeyID:         cr.identity.KeyID,
				ProviderID:    c.Provider.ID,
				UpstreamKeyID: c.KeyID,
				ModelAlias:    c.Alias,
				ModelResolved: c.Model,
				Endpoint:      capability.ExternalPath(cap, op),
				StatusCode:    statusCode,
				LatencyMS:     int(time.Since(started).Milliseconds()),
				CreatedAt:     time.Now().UTC(),
				Credits:       float64(actCredits),
				Multiplier:    0, // 按次能力没有 token 倍率，快照写 0 而不是伪造倍率
			})
		}()
	}

	method := http.MethodPost
	switch op {
	case capability.OpList, capability.OpGet:
		method = http.MethodGet
	case capability.OpDelete:
		method = http.MethodDelete
	}
	url := capability.UpstreamURL(c.Provider.BaseURL, string(cap), op, c.EndpointPath, cr.taskID)
	upBody := []byte(nil)
	if op == capability.OpCreate {
		// 客户端可能只换了 model、仍打在 /v1/chat/completions：把 messages 补成
		// 该能力的原生字段（prompt / content[]），已是原生格式时原样放行。
		// 运营别名可能不同于上游真实模型名，与 chat 链路一样只改 model 字段。
		upBody = rewriteModel(capability.AdaptBody(cap, cr.body), c.Model)
	}
	upReq, err := http.NewRequestWithContext(r.Context(), method, url, bytes.NewReader(upBody))
	if err != nil {
		writeError(w, http.StatusBadGateway, "cannot build upstream request")
		return
	}
	copyRequestHeaders(upReq.Header, r.Header)
	upReq.Header.Set("Authorization", "Bearer "+string(c.PlainKey))
	upReq.Header.Set("X-Request-Id", requestIDOrNew(requestID))
	upReq.Host = ""

	resp, err := h.client.Do(upReq)
	if err != nil {
		metrics.UpstreamFailures.Add(1)
		writeError(w, http.StatusBadGateway, "upstream unavailable")
		return
	}
	defer resp.Body.Close()
	statusCode = resp.StatusCode
	copyResponseHeaders(w.Header(), resp.Header)

	// 从 chat 入口分派来的请求，把成功响应包装成该客户端能读的 chat 形状；
	// 上游报错时原样透传 OpenAI 风格 error 对象，不掩盖真实错误。
	adapt := cr.adaptStyle != "" && statusCode >= 200 && statusCode < 300
	if adapt {
		up, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if readErr == nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(statusCode)
			_, _ = w.Write(capability.AdaptResponse(cap, op, cr.alias, up, cr.adaptStyle))
		} else {
			adapt = false
		}
	}
	if !adapt {
		w.WriteHeader(statusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 32<<20))
	}
	if statusCode >= 200 && statusCode < 300 && billable {
		actCredits = hold
	}
	metrics.Observe(time.Since(started))
}

func requestIDOrNew(id string) string {
	if id != "" {
		return id
	}
	return util.NewID()
}
