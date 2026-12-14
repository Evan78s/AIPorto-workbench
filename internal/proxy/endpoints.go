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

	"aiporto/internal/capability"
	"aiporto/internal/metering"
	"aiporto/internal/metrics"
	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
)

// 能力端点的控制头：X-Aiporto-Model 让任务查询 / 取消能指定与创建时同一条通道，
// X-Aiporto-Capability-Model 回显网关实际选中的别名，客户端据此在后续轮询里带上。
// 前者列入 copyRequestHeaders 跳过名单，绝不透传给上游。
const (
	capabilityModelHeader      = "X-Aiporto-Model"
	capabilitySelectedHeader   = "X-Aiporto-Capability-Model"
	capabilityModelHeaderLower = "x-aiporto-model"
)

func (h *Handler) ServeImageGenerations(w http.ResponseWriter, r *http.Request) {
	h.serveCapability(w, r, capability.ImageGeneration, capability.OpCreate)
}

func (h *Handler) ServeVideoTaskCreate(w http.ResponseWriter, r *http.Request) {
	h.serveCapability(w, r, capability.VideoGeneration, capability.OpCreate)
}

func (h *Handler) ServeVideoTaskList(w http.ResponseWriter, r *http.Request) {
	h.serveCapability(w, r, capability.VideoGeneration, capability.OpList)
}

func (h *Handler) ServeVideoTaskGet(w http.ResponseWriter, r *http.Request) {
	h.serveCapability(w, r, capability.VideoGeneration, capability.OpGet)
}

func (h *Handler) ServeVideoTaskDelete(w http.ResponseWriter, r *http.Request) {
	h.serveCapability(w, r, capability.VideoGeneration, capability.OpDelete)
}

// serveCapability 是生图 / 生视频端点的统一转发与按次计费链路。
// 与 ServeHTTP（chat）刻意分开：不解析 messages、不做 SSE 聚合、不做协议转换、
// 不做故障转移（异步任务 ID 绑定通道），也不碰 token 倍率与 model_pricing。
func (h *Handler) serveCapability(w http.ResponseWriter, r *http.Request,
	cap capability.Code, op capability.Operation) {
	started := time.Now()
	metrics.Requests.Add(1)

	identity, err := h.authn.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var body []byte
	if op == capability.OpCreate {
		body, err = io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "cannot read body")
			return
		}
	}

	alias := strings.TrimSpace(r.Header.Get(capabilityModelHeader))
	if alias == "" {
		alias = strings.TrimSpace(r.URL.Query().Get("model"))
	}
	if alias == "" && op == capability.OpCreate {
		var obj struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(body, &obj) == nil {
			alias = strings.TrimSpace(obj.Model)
		}
	}
	if alias == "" && op == capability.OpCreate {
		writeError(w, http.StatusBadRequest, "missing model: capability requests must carry a routing alias")
		return
	}

	candidates, err := h.router.ResolveCapability(r.Context(), identity.TenantID, cap, alias)
	if err != nil || len(candidates) == 0 {
		writeError(w, http.StatusNotFound, "no route for capability "+string(cap)+" and model "+alias)
		return
	}
	c := candidates[0]
	defer clear(c.PlainKey)
	w.Header().Set(capabilitySelectedHeader, c.Alias)

	taskID := chi.URLParam(r, "id")
	if (op == capability.OpGet || op == capability.OpDelete) && taskID == "" {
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
		decision, acqErr := h.limiter.AcquireFixedCredits(r.Context(), identity, requestID, hold)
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
			h.limiter.SettleCredits(bg, identity, requestID, hold, actCredits)
			h.reporter.Enqueue(metering.Record{
				RequestID:     requestID,
				TenantID:      identity.TenantID,
				KeyID:         identity.KeyID,
				ProviderID:    c.Provider.ID,
				UpstreamKeyID: c.KeyID,
				ModelAlias:    c.Alias,
				ModelResolved: c.Model,
				Endpoint:      r.URL.Path,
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
	url := capability.UpstreamURL(c.Provider.BaseURL, string(cap), op, c.EndpointPath, taskID)
	upBody := []byte(nil)
	if op == capability.OpCreate {
		// 运营别名可能不同于上游真实模型名，与 chat 链路一样只改 model 字段。
		upBody = rewriteModel(body, c.Model)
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
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && billable {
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
