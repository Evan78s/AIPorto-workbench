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

// 后台「适用通道」列与写入侧形状校验都依赖 provider_hint / shape.go，
// 这里锁死 payload 不丢字段、且 chat 明确标注「全部厂商通用」。
func TestListCapabilitiesProviderHint(t *testing.T) {
	a := &API{}
	w := httptest.NewRecorder()
	a.listCapabilities(w, httptest.NewRequest("GET", "/api/admin/capabilities", nil))
	var out struct {
		Capabilities []capability.Info `json:"capabilities"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Capabilities) != 3 {
		t.Fatalf("capabilities count = %d", len(out.Capabilities))
	}
	if !strings.Contains(out.Capabilities[0].ProviderHint, "全部厂商通用") {
		t.Errorf("chat must stay unrestricted: %q", out.Capabilities[0].ProviderHint)
	}
	for _, info := range out.Capabilities[1:] {
		if !strings.Contains(info.ProviderHint, "火山方舟") {
			t.Errorf("%s provider_hint must name the ark-only scope: %q", info.Code, info.ProviderHint)
		}
	}
	// 形状判断是「能力 × 厂商」约束的唯一真源：chat 永不拦、方舟放行、其它厂商内置模板拒绝。
	if shape, _ := capability.InspectChannelShape(capability.Chat, "https://api.deepseek.com", ""); shape != capability.ShapeOK {
		t.Error("chat must never be blocked on non-ark providers")
	}
	if shape, _ := capability.InspectChannelShape(capability.ImageGeneration, "https://api.deepseek.com", ""); shape != capability.ShapeBlocked {
		t.Error("ark-only built-in template must be blocked on other providers")
	}
}

// 多条配置提醒合并成一段、空段跳过；前端用 pre-line 分段展示。
func TestJoinWarning(t *testing.T) {
	if got := joinWarning("", "  ", "通道提示", "标签提示"); got != "通道提示\n\n标签提示" {
		t.Errorf("joinWarning should join non-empty parts: %q", got)
	}
	if got := joinWarning("", " "); got != "" {
		t.Errorf("empty warnings should stay empty: %q", got)
	}
	// 「功能性质 = 图片生成」但能力仍是 chat：必须提醒运营改的是哪一列。
	if msg := capability.InspectKindCapability("image", capability.Chat); !strings.Contains(msg, "能力类型") {
		t.Errorf("kind/capability mismatch must point at capability: %q", msg)
	}
	if msg := capability.InspectKindCapability("image", capability.ImageGeneration); msg != "" {
		t.Errorf("matching pair must not warn: %q", msg)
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

// 「按次点数参考」表由 internal/capability/credits.go 唯一真源下发，
// 运营后台据此直接填 credits_per_call，不必自己查 AFP 规则再换算。
func TestListCapabilitiesPerCallPriceHints(t *testing.T) {
	a := &API{}
	w := httptest.NewRecorder()
	a.listCapabilities(w, httptest.NewRequest("GET", "/api/admin/capabilities", nil))
	var out struct {
		Hints   []capability.PerCallPriceHint `json:"per_call_price_hints"`
		Formula string                        `json:"per_call_price_formula"`
		Video   string                        `json:"per_call_video_note"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Hints) == 0 || out.Formula == "" || out.Video == "" {
		t.Fatalf("per-call price hints payload incomplete: %+v", out)
	}
	found := false
	for _, h := range out.Hints {
		if h.Model == "doubao-seedream-5.0-flash" && h.Suggested == 150_000 && h.BreakEven == 120_000 {
			found = true
		}
	}
	if !found {
		t.Error("flash hint must give 120000 break-even / 150000 suggested credits")
	}
}
