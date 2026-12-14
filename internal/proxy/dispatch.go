package proxy

import (
	"net/http"

	"aiporto/internal/auth"
	"aiporto/internal/capability"
)

// dispatchCapability 实现「模型名即路由」：客户端的 Base URL 完全不用改，
// 只要把 model 换成后台配好的生图 / 生视频别名，网关就把它改投到该能力的
// 上游 URL 与按次计费链路；对话模型一律原样走 chat 链路，行为零变化。
//
// 放在鉴权与读 body 之后、parseRequest（token 估算 / 预扣）之前，因此：
//   - 能力请求不会进入 chat 的 token 倍率、SSE 聚合、Anthropic 协议转换、故障转移；
//   - 没有 HTTP 重定向，客户端看到的仍是最初那个 aiporto URL；
//   - 能力判断走 routesFor 的 TTL 缓存，缓存命中时没有额外数据库查询。
//
// 返回 true 表示本次请求已被能力链路接管，调用方应立即 return。
func (h *Handler) dispatchCapability(w http.ResponseWriter, r *http.Request,
	identity auth.Identity, body []byte, style capability.ResponseStyle) bool {
	alias := modelFrom(r, body)
	if alias == "" {
		return false
	}
	cap := h.router.CapabilityOf(r.Context(), identity.TenantID, alias)
	if capability.IsChat(cap) {
		return false
	}
	op, taskID := taskOperation(r)
	cr := &capabilityRequest{
		identity:   identity,
		alias:      alias,
		taskID:     taskID,
		adaptStyle: style,
	}
	// 任务查询 / 列表 / 取消不带请求体，也就不该按 create 计费或改写 body。
	if op == capability.OpCreate {
		cr.body = body
	}
	h.serveCapability(w, r, cr, cap, op)
	return true
}
