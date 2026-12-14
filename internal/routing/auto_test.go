package routing

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"aiporto/internal/modality"
)

func TestDetectModalities(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"plain text chat", `{"model":"auto","messages":[{"role":"user","content":"你好"}]}`, []string{"text"}},
		{"openai image_url block", `{"messages":[{"content":[{"type":"text","text":"这是什么"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA"}}]}]}`, []string{"text", "image"}},
		{"anthropic image block", `{"messages":[{"content":[{"type":"image","source":{"type":"base64","data":"AAA"}},{"type":"text","text":"描述一下"}]}]}`, []string{"text", "image"}},
		{"input_image block", `{"messages":[{"content":[{"type":"input_image","image_url":"https://x/y.png"}]}]}`, []string{"image"}},
		{"block without type", `{"messages":[{"content":[{"image_url":{"url":"https://x/y.png"}}]}]}`, []string{"image"}},
		{"input_audio block", `{"messages":[{"content":[{"type":"text","text":"转写"},{"type":"input_audio","input_audio":{"data":"AAA"}}]}]}`, []string{"text", "audio"}},
		{"video_url block", `{"messages":[{"content":[{"type":"video_url","video_url":{"url":"https://x/y.mp4"}}]}]}`, []string{"video"}},
		{"full multimodal", `{"messages":[{"content":[{"type":"text"},{"type":"image"},{"type":"audio"},{"type":"video"}]}]}`, []string{"text", "image", "audio", "video"}},
		{"unknown block stays text", `{"messages":[{"content":[{"type":"document","text":"x"}]}]}`, []string{"text"}},
		{"malformed body stays text", `not json`, []string{"text"}},
		{"empty messages stays text", `{"messages":[]}`, []string{"text"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectModalities([]byte(tc.body), ""); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DetectModalities() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectModalitiesExplicitOverride(t *testing.T) {
	body := []byte(`{"messages":[{"content":"hi"}]}`)
	cases := []struct {
		explicit string
		want     []string
	}{
		{"text,image", []string{"text", "image"}},
		{"  video , audio ", []string{"audio", "video"}},
		{"vision", []string{"image"}},
		{"not-a-kind", []string{"text"}},
		{"vision,bogus", []string{"image"}},
	}
	for _, tc := range cases {
		if got := DetectModalities(body, tc.explicit); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("explicit %q = %v, want %v", tc.explicit, got, tc.want)
		}
	}
}

func TestSupportedModalities(t *testing.T) {
	for _, m := range []string{"text", "image"} {
		if !SupportedModality(m) {
			t.Fatalf("%q should be supported", m)
		}
	}
	for _, m := range []string{"audio", "video", "", "bogus"} {
		if SupportedModality(m) {
			t.Fatalf("%q must not be supported before endpoint adaptation", m)
		}
	}
	if got := SupportedModalities(); !reflect.DeepEqual(got, []string{"text", "image"}) {
		t.Fatalf("SupportedModalities() = %v", got)
	}
}

// 补端点时只需登记一处能力，放行清单自动跟进；候选层完全不用改。
func TestEnableModalitiesExtensible(t *testing.T) {
	if SupportedModality("video") {
		t.Fatal("video must not be supported before its endpoint exists")
	}
	EnableModalities(modality.Video)
	t.Cleanup(func() {
		autoModalitiesMu.Lock()
		delete(autoSupportedModalities, string(modality.Video))
		autoModalitiesMu.Unlock()
	})
	if !SupportedModality("video") {
		t.Fatal("video should be supported right after EnableModalities")
	}
	found := false
	for _, m := range SupportedModalities() {
		if m == string(modality.Video) {
			found = true
		}
	}
	if !found {
		t.Fatalf("SupportedModalities must include the newly enabled modality: %v", SupportedModalities())
	}
	EnableModalities(modality.Code("bogus"))
	if SupportedModality("bogus") {
		t.Fatal("unknown modality must never be enabled")
	}
}

func TestPickAutoCandidates(t *testing.T) {
	routes := map[string][]route{
		"cheap-text":   {{model: "m-cheap", multiplier: 10, inputMultiplier: 1.8}},
		"expensive":    {{model: "m-expensive", multiplier: 40, inputMultiplier: 24.3}},
		"vision-model": {{model: "m-vision", multiplier: 8, inputMultiplier: 3.6}, {model: "m-vision-alt", multiplier: 30, inputMultiplier: 9}},
		"auto":         {{model: "m-manual", multiplier: 1, inputMultiplier: 0.1}},
		"no-keys":      {},
	}
	mods := map[string][]string{
		"cheap-text": {"text"}, "expensive": {"text"}, "vision-model": {"text", "image"},
	}
	got := pickAutoCandidates(routes, mods)
	if len(got) != 3 {
		t.Fatalf("want 3 candidates, got %+v", got)
	}
	if got[0].Alias != "cheap-text" || got[0].Cost != 1.8 {
		t.Fatalf("cheapest must be first, got %+v", got[0])
	}
	if !reflect.DeepEqual(got[0].Capabilities, []string{"text"}) {
		t.Fatalf("default capabilities must be {text}, got %v", got[0].Capabilities)
	}
	for _, c := range got {
		if c.Alias == "auto" {
			t.Fatal("operator-defined auto route must never be a candidate")
		}
	}
}

// 用户口径：现在没有多模态/视频模型，但后面后台会增加，auto 必须自动把新模型算入队列。
// pickAutoCandidates 完全数据驱动（routesFor 缓存 + input_modalities），
// 没有任何模型名或类型白名单，这个性质必须用测试锁死。
func TestPickAutoCandidatesFutureModalities(t *testing.T) {
	routes := map[string][]route{
		"chat-a":      {{model: "m-chat", inputMultiplier: 2}},
		"vision-a":    {{model: "m-vision", inputMultiplier: 4}},
		"full-cheap":  {{model: "m-full-1", inputMultiplier: 30}},
		"full-pricey": {{model: "m-full-2", inputMultiplier: 60}},
	}
	mods := map[string][]string{
		"chat-a":      {"text"},
		"vision-a":    {"text", "image"},
		"full-cheap":  {"text", "image", "audio", "video"},
		"full-pricey": {"text", "image", "audio", "video"},
	}
	got := pickAutoCandidates(routes, mods)
	if len(got) != 4 {
		t.Fatalf("new models must appear automatically, got %+v", got)
	}
	for _, c := range got {
		if c.Alias == "full-cheap" && !reflect.DeepEqual(c.Capabilities, []string{"text", "image", "audio", "video"}) {
			t.Fatalf("full multimodal capabilities lost: %v", c.Capabilities)
		}
	}
	if len(pickAutoCandidates(nil, nil)) != 0 {
		t.Fatal("empty routes must produce an empty pool")
	}
}

func TestAutoAliasCoverage(t *testing.T) {
	r := New(nil, nil, time.Minute, 25.5, 10, true)
	r.cache["tenant-1"] = cacheEntry{
		at:     time.Now(),
		routes: map[string][]route{},
		auto: []AutoCandidate{
			{Alias: "text-only", Cost: 1.8, Capabilities: []string{"text"}},
			{Alias: "with-image", Cost: 3.6, Capabilities: []string{"text", "image"}},
			{Alias: "full", Cost: 30, Capabilities: []string{"text", "image", "audio", "video"}},
		},
	}
	cases := []struct {
		required []string
		want     string
	}{
		{[]string{"text"}, "text-only"},
		{[]string{"text", "image"}, "with-image"},
		{[]string{"image"}, "with-image"},
	}
	for _, tc := range cases {
		got, err := r.AutoAlias(context.Background(), "tenant-1", tc.required)
		if err != nil || got != tc.want {
			t.Fatalf("AutoAlias(%v) = %q / %v, want %q", tc.required, got, err, tc.want)
		}
	}
	if _, err := r.AutoAlias(context.Background(), "tenant-1", []string{"audio"}); !errors.Is(err, ErrAutoUnsupportedModality) {
		t.Fatalf("audio should be rejected, got %v", err)
	}
	r.cache["tenant-1"] = cacheEntry{
		at: time.Now(), routes: map[string][]route{AutoAliasName: {{model: "manual"}}},
	}
	if _, err := r.AutoAlias(context.Background(), "tenant-1", []string{"text"}); !errors.Is(err, ErrAutoOff) {
		t.Fatalf("explicit auto route should turn off smart routing, got %v", err)
	}
}
