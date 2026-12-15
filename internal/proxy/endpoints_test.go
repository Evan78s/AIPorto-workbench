package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiporto/internal/auth"
	"aiporto/internal/capability"
	"aiporto/internal/routing"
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

// auto 在原生能力端点上折算成「该能力下按优先级排好的全部候选」（空别名），
// 能力由端点确定、不猜测 prompt 意图；具体别名原样不动。
func TestCapabilityLookupAlias(t *testing.T) {
	if got, auto := capabilityLookupAlias(routing.AutoAliasName); got != "" || !auto {
		t.Errorf("auto must map to the empty lookup alias: got %q auto=%v", got, auto)
	}
	for _, alias := range []string{"doubao-seedream-5.0-flash", "doubao-seedance-2.5", "deepseek-chat"} {
		if got, auto := capabilityLookupAlias(alias); got != alias || auto {
			t.Errorf("specific alias %q must stay unchanged: got %q auto=%v", alias, got, auto)
		}
	}
}

// /v1/models 的 auto 说明必须同时讲清「chat 入口不行」与「原生能力端点可用」，
// 并给出两个回显头，客户端才不会把「没有生图功能」当成死路。
func TestAutoCapabilityNote(t *testing.T) {
	for _, want := range []string{"/v1/chat/completions", "/v1/images/generations",
		"/v1/contents/generations/tasks", "X-Aiporto-Capability-Model", "X-Aiporto-Auto-Model"} {
		if !strings.Contains(capability.AutoCapabilityNote, want) {
			t.Errorf("auto capability note missing %q", want)
		}
	}
	if routing.AutoSelectedHeader != "X-Aiporto-Auto-Model" {
		t.Error("auto selected header drifted")
	}
}

// 无路由时（例如单测里的空 Handler）给可解释的 400，而不是 panic 或看不懂的 404。
func TestAutoAliasOnCapabilityEndpointWithoutRouter(t *testing.T) {
	h := &Handler{}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/images/generations", nil)
	cr := &capabilityRequest{identity: auth.Identity{}, alias: "auto"}
	h.serveCapability(w, r, cr, capability.ImageGeneration, capability.OpCreate)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	var out map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"image_generation", "specific generation alias", "/v1/models"} {
		if !strings.Contains(out["error"], want) {
			t.Errorf("error must explain %q: %q", want, out["error"])
		}
	}
}
