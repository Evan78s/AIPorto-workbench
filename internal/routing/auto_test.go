package routing

import (
	"testing"

	"aiporto/internal/modelkind"
)

func TestDetectKindTextAndVision(t *testing.T) {
	cases := []struct {
		name string
		body string
		want modelkind.Kind
	}{
		{"plain text chat", `{"model":"auto","messages":[{"role":"user","content":"你好"}]}`, modelkind.Text},
		{"openai image_url block", `{"model":"auto","messages":[{"role":"user","content":[{"type":"text","text":"这是什么"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA"}}]}]}`, modelkind.Vision},
		{"anthropic image block", `{"model":"auto","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAA"}},{"type":"text","text":"描述一下"}]}]}`, modelkind.Vision},
		{"input_image block", `{"model":"auto","messages":[{"role":"user","content":[{"type":"input_image","image_url":"https://x/y.png"}]}]}`, modelkind.Vision},
		{"block without type", `{"model":"auto","messages":[{"role":"user","content":[{"image_url":{"url":"https://x/y.png"}}]}]}`, modelkind.Vision},
		{"unknown block stays text", `{"model":"auto","messages":[{"role":"user","content":[{"type":"document","text":"x"}]}]}`, modelkind.Text},
		{"malformed body stays text", `not json`, modelkind.Text},
		{"empty messages stays text", `{"model":"auto","messages":[]}`, modelkind.Text},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectKind([]byte(tc.body), ""); got != tc.want {
				t.Fatalf("DetectKind() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectKindExplicitOverride(t *testing.T) {
	body := []byte(`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	if got := DetectKind(body, "image"); got != modelkind.Image {
		t.Fatalf("explicit image = %q, want image", got)
	}
	if got := DetectKind(body, "  video  "); got != modelkind.Video {
		t.Fatalf("explicit video = %q, want video", got)
	}
	// 非法值不能覆盖自动识别，也不能把场景变成未知代码。
	if got := DetectKind(body, "not-a-kind"); got != modelkind.Text {
		t.Fatalf("invalid explicit = %q, want text", got)
	}
}

func TestSupportedAutoKind(t *testing.T) {
	for _, k := range []string{"text", "vision"} {
		if !SupportedAutoKind(k) {
			t.Fatalf("%q should be supported", k)
		}
	}
	for _, k := range []string{"image", "video", "audio", "embedding", "other", "", "bogus"} {
		if SupportedAutoKind(k) {
			t.Fatalf("%q must not be supported on chat/messages endpoints", k)
		}
	}
}

func TestPickAutoAliases(t *testing.T) {
	routes := map[string][]route{
		"cheap-text":   {{model: "m-cheap", multiplier: 10, inputMultiplier: 1.8}},
		"expensive":    {{model: "m-expensive", multiplier: 40, inputMultiplier: 24.3}},
		"vision-model": {{model: "m-vision", multiplier: 8, inputMultiplier: 3.6}, {model: "m-vision-alt", multiplier: 30, inputMultiplier: 9}},
		"auto":         {{model: "m-manual", multiplier: 1, inputMultiplier: 0.1}},
		"no-keys":      {},
	}
	kinds := map[string]string{
		"cheap-text": "text", "expensive": "text", "vision-model": "vision",
	}
	got := pickAutoAliases(routes, kinds)
	if got["text"] != "cheap-text" {
		t.Fatalf("text target = %q, want cheap-text", got["text"])
	}
	if got["vision"] != "vision-model" {
		t.Fatalf("vision target = %q, want vision-model", got["vision"])
	}
	if _, ok := got["auto"]; ok {
		t.Fatal("operator-defined auto route must never be a candidate")
	}
	if len(got) != 2 {
		t.Fatalf("unexpected kinds: %v", got)
	}
}

func TestPickAutoAliasesFallbacks(t *testing.T) {
	// model_kind 缺省（老数据）按 text 处理；分开计费两列未回填时回退旧单倍率。
	routes := map[string][]route{
		"legacy": {{model: "m-legacy", multiplier: 12}},
		"v7":     {{model: "m-v7", multiplier: 99, inputMultiplier: 5}},
		"tied-a": {{model: "m-a", multiplier: 5}},
		"tied-b": {{model: "m-b", multiplier: 5}},
	}
	got := pickAutoAliases(routes, nil)
	if got["text"] != "tied-a" {
		t.Fatalf("tie must break by alias, got %q", got["text"])
	}
	if len(got) != 1 {
		t.Fatalf("all rows should collapse into text, got %v", got)
	}
	if pickAutoAliases(nil, nil)["text"] != "" {
		t.Fatal("empty routes must produce no target")
	}
}
