package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiporto/internal/auth"
	"aiporto/internal/capability"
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

// auto 只覆盖 chat 候选池，不能拿去生图 / 生视频；能力端点要给可解释的 400，
// 而不是让客户端拿到一段「我不能直接给你 png/jpg 文件」的文字回复或看不懂的 404。
func TestAutoAliasRejectedOnCapabilityEndpoint(t *testing.T) {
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
	for _, want := range []string{"auto", "chat-only", "specific generation alias", "/v1/models"} {
		if !strings.Contains(out["error"], want) {
			t.Errorf("error must explain %q: %q", want, out["error"])
		}
	}
}
