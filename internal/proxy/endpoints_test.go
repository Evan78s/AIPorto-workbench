package proxy

import (
	"net/http"
	"testing"
)

// 能力端点的控制头只由网关消费，绝不能透传给上游厂商。
func TestCapabilityModelHeaderIsNotForwarded(t *testing.T) {
	src := http.Header{}
	src.Set("X-Aiporto-Model", "doubao-seedream")
	src.Set("X-Aiporto-Kind", "text")
	src.Set("Authorization", "Bearer sk-wb-x")
	src.Set("X-Trace", "keep-me")
	dst := http.Header{}
	copyRequestHeaders(dst, src)
	if dst.Get("X-Aiporto-Model") != "" {
		t.Error("X-Aiporto-Model must never reach the upstream")
	}
	if dst.Get("X-Aiporto-Kind") != "" || dst.Get("Authorization") != "" {
		t.Error("gateway control headers must stay gateway-only")
	}
	if dst.Get("X-Trace") != "keep-me" {
		t.Error("ordinary client headers must still be forwarded")
	}
}
