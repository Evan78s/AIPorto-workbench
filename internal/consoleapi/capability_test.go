package consoleapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"aiporto/internal/capability"
)

func TestNormalizeRouteCapability(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		bad  bool
	}{
		{"", "chat", false},
		{" chat ", "chat", false},
		{"image_generation", "image_generation", false},
		{" video_generation ", "video_generation", false},
		{"vision", "", true},
		{"chat_with_video", "", true},
	} {
		got, msg := normalizeRouteCapability(tc.in)
		if tc.bad {
			if msg == "" {
				t.Errorf("normalizeRouteCapability(%q) should reject", tc.in)
			}
			continue
		}
		if msg != "" || got != tc.want {
			t.Errorf("normalizeRouteCapability(%q) = (%q,%q), want %q", tc.in, got, msg, tc.want)
		}
	}
}

func TestNormalizeRouteEndpointRejectsFullURL(t *testing.T) {
	// chat 忽略覆盖值（它走 UpstreamPath 的既有规则）。
	if p, msg := normalizeRouteEndpoint("chat", "https://ark.cn-beijing.volces.com/api/plan/v3"); msg != "" || p != "" {
		t.Errorf("chat must ignore endpoint override: p=%q msg=%q", p, msg)
	}
	bad := "https://ark.cn-beijing.volces.com/api/plan/v3/images/generations"
	if _, msg := normalizeRouteEndpoint("image_generation", bad); msg == "" {
		t.Error("full endpoint URL must be rejected: it belongs to the provider base_url")
	}
	if p, msg := normalizeRouteEndpoint("image_generation", " /images/generations "); msg != "" || p != "/images/generations" {
		t.Errorf("relative override rejected: p=%q msg=%q", p, msg)
	}
	if p, msg := normalizeRouteEndpoint("video_generation", ""); msg != "" || p != "" {
		t.Errorf("empty override must fall back to built-in template: p=%q msg=%q", p, msg)
	}
}

func TestListCapabilitiesPayload(t *testing.T) {
	a := &API{}
	w := httptest.NewRecorder()
	a.listCapabilities(w, httptest.NewRequest("GET", "/api/admin/capabilities", nil))
	if w.Code != 200 {
		t.Fatalf("status = %d", w.Code)
	}
	var out struct {
		Capabilities []capability.Info   `json:"capabilities"`
		BaseURLHints []map[string]string `json:"base_url_hints"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Capabilities) != 3 || out.Capabilities[0].Code != "chat" {
		t.Fatalf("capabilities payload drifted: %+v", out.Capabilities)
	}
	if len(out.BaseURLHints) != 2 || out.BaseURLHints[0]["url"] != capability.DefaultBaseURL {
		t.Fatal("Agent Plan must be the recommended base URL")
	}
	body := w.Body.String()
	for _, want := range []string{"/images/generations", "/contents/generations/tasks", "per_call", "/v1/images/generations"} {
		if !strings.Contains(body, want) {
			t.Errorf("capabilities payload missing %q", want)
		}
	}
}
