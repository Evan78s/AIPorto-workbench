package userapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"aiporto/internal/config"
)

// 客户端配置说明的唯一真源：两类协议的地址由后端下发，前端不自己拼 /v1。
// OpenAI 兼容客户端要带 /v1，Anthropic Messages 客户端不带，二者必须同时正确。
func TestPublicConfigClientBaseURLs(t *testing.T) {
	a := &API{cfg: config.Config{PublicBaseURL: "https://gw.aiporto.net"}}
	w := httptest.NewRecorder()
	a.publicConfig(w, httptest.NewRequest(http.MethodGet, "/api/user/config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"api_base_url":       "https://gw.aiporto.net",
		"chat_path":          "/v1/chat/completions",
		"openai_base_url":    "https://gw.aiporto.net/v1",
		"anthropic_base_url": "https://gw.aiporto.net",
		"messages_path":      "/v1/messages",
	}
	for k, v := range want {
		if got, _ := out[k].(string); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	// 拼接结果必须是网关真实注册的端点，不能出现 /v1/v1 或裸 /chat/completions。
	for _, c := range []struct{ base, path, want string }{
		{out["openai_base_url"].(string), "/chat/completions", "https://gw.aiporto.net/v1/chat/completions"},
		{out["anthropic_base_url"].(string), out["messages_path"].(string), "https://gw.aiporto.net/v1/messages"},
	} {
		if got := c.base + c.path; got != c.want {
			t.Errorf("base + path = %q, want %q", got, c.want)
		}
	}
}

// PUBLIC_BASE_URL 带尾斜杠时也要归一，避免拼出 //v1。
func TestPublicConfigTrailingSlash(t *testing.T) {
	a := &API{cfg: config.Config{PublicBaseURL: "https://gw.aiporto.net/"}}
	w := httptest.NewRecorder()
	a.publicConfig(w, httptest.NewRequest(http.MethodGet, "/api/user/config", nil))
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if got := out["openai_base_url"]; got != "https://gw.aiporto.net/v1" {
		t.Errorf("openai_base_url = %v, want https://gw.aiporto.net/v1", got)
	}
}

// 未配置 PUBLIC_BASE_URL 时回退到请求 Host（本机 / 测试环境），字段名与语义不变。
func TestPublicConfigHostFallback(t *testing.T) {
	a := &API{}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/user/config", nil)
	r.Host = "localhost:8080"
	a.publicConfig(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if got := out["openai_base_url"]; got != "http://localhost:8080/v1" {
		t.Errorf("openai_base_url = %v, want http://localhost:8080/v1", got)
	}
	if got := out["anthropic_base_url"]; got != "http://localhost:8080" {
		t.Errorf("anthropic_base_url = %v, want http://localhost:8080", got)
	}
}
