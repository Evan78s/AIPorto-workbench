package proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aiporto/internal/routing"
)

func TestResolveAutoModelPassthrough(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
	body := []byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"hi"}]}`)
	resolveModel, selected, err := h.resolveAutoModel(r, "tenant-1", "deepseek-flash", body)
	if err != nil || selected != "" || resolveModel != "deepseek-flash" {
		t.Fatalf("non-auto model must pass through untouched, got %q / %q / %v", resolveModel, selected, err)
	}
}

func TestResolveAutoModelRejectsUnsupportedModality(t *testing.T) {
	h := &Handler{} // 未适配的模态在 AutoAlias 之前就被拦下，不需要真实 Router
	for _, modality := range []string{"audio", "video", "text,audio", "vision,video"} {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
		r.Header.Set(routing.AutoKindHeader, modality)
		_, _, err := h.resolveAutoModel(r, "tenant-1", routing.AutoAliasName,
			[]byte(`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`))
		if !errors.Is(err, routing.ErrAutoUnsupportedModality) {
			t.Fatalf("modality %q should be rejected, got %v", modality, err)
		}
	}
}

func TestAutoControlHeadersNotForwarded(t *testing.T) {
	src := http.Header{}
	src.Set("Authorization", "Bearer sk-wb-x")
	src.Set(routing.AutoKindHeader, "vision")
	src.Set(routing.AutoSelectedHeader, "some-model")
	src.Set("X-Request-Id", "keep-me")
	dst := http.Header{}
	copyRequestHeaders(dst, src)
	if dst.Get(routing.AutoKindHeader) != "" || dst.Get(routing.AutoSelectedHeader) != "" {
		t.Fatalf("gateway control headers leaked upstream: %v", dst)
	}
	if dst.Get("Authorization") != "" {
		t.Fatal("authorization must never be forwarded")
	}
	if dst.Get("X-Request-Id") != "keep-me" {
		t.Fatalf("ordinary headers must still be forwarded: %v", dst)
	}
}
