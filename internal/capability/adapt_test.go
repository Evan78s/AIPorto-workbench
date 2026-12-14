package capability

import (
	"encoding/json"
	"strings"
	"testing"
)

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("not a JSON object: %v (%s)", err, string(b))
	}
	return m
}

// 只换 model、仍打在 /v1/chat/completions 的请求体，必须被补成能力原生格式。
func TestAdaptBodyFromChatMessages(t *testing.T) {
	chat := []byte(`{"model":"seedream","messages":[{"role":"system","content":"ignore"},{"role":"user","content":"画一只猫"}],"stream":true,"max_tokens":64,"size":"2K"}`)

	img := decode(t, AdaptBody(ImageGeneration, chat))
	if img["prompt"] != "画一只猫" {
		t.Fatalf("image prompt not extracted: %+v", img)
	}
	if img["size"] != "2K" {
		t.Error("native capability parameters must survive adaptation")
	}
	for _, k := range []string{"messages", "stream", "max_tokens"} {
		if _, ok := img[k]; ok {
			t.Errorf("chat-only field %q must be removed", k)
		}
	}
	if img["model"] != "seedream" {
		t.Error("model must be preserved for rewriteModel")
	}

	vid := decode(t, AdaptBody(VideoGeneration, chat))
	parts, ok := vid["content"].([]any)
	if !ok || len(parts) != 1 {
		t.Fatalf("video content not built: %+v", vid)
	}
	part := parts[0].(map[string]any)
	if part["type"] != "text" || part["text"] != "画一只猫" {
		t.Errorf("video text part wrong: %+v", part)
	}
	if vid["duration"] != nil {
		t.Error("unused native fields must not be invented")
	}
}

// 图生图 / 图生视频：messages 里的图片块必须转成上游认识的形式。
func TestAdaptBodyCarriesImages(t *testing.T) {
	chat := []byte(`{"model":"x","messages":[{"role":"user","content":[{"type":"text","text":"把这只猫变成油画"},{"type":"image_url","image_url":{"url":"https://example.com/cat.png"}}]}]}`)

	img := decode(t, AdaptBody(ImageGeneration, chat))
	if img["prompt"] != "把这只猫变成油画" {
		t.Error("text part lost")
	}
	urls, ok := img["image"].([]any)
	if !ok || len(urls) != 1 || urls[0] != "https://example.com/cat.png" {
		t.Errorf("image input not adapted: %+v", img)
	}

	vid := decode(t, AdaptBody(VideoGeneration, chat))
	parts := vid["content"].([]any)
	if len(parts) != 2 || parts[1].(map[string]any)["type"] != "image_url" {
		t.Errorf("video image block missing: %+v", vid)
	}
}

// 已经是 OpenAI images API / 方舟原生格式的请求必须原样放行（幂等）。
func TestAdaptBodyIsIdempotent(t *testing.T) {
	native := []byte(`{"model":"seedream","prompt":"一只猫","size":"2K","response_format":"b64_json"}`)
	if got := string(AdaptBody(ImageGeneration, native)); got != string(native) {
		t.Errorf("native image body must pass through unchanged, got %s", got)
	}
	vid := []byte(`{"model":"seedance","content":[{"type":"text","text":"海浪"}],"duration":5}`)
	if got := string(AdaptBody(VideoGeneration, vid)); got != string(vid) {
		t.Errorf("native video body must pass through unchanged, got %s", got)
	}
	if got := string(AdaptBody(Chat, native)); got != string(native) {
		t.Error("chat capability must never rewrite the body")
	}
	if got := AdaptBody(ImageGeneration, []byte(`not json`)); string(got) != "not json" {
		t.Error("invalid JSON must be left alone for the upstream to reject")
	}
}

// 从 chat 入口分派来的成功响应要包装成客户端能读的形状，且不丢原始对象。
func TestAdaptResponseShapes(t *testing.T) {
	up := []byte(`{"data":[{"url":"https://example.com/a.png","revised_prompt":"a cat"}],"created":1}`)
	openai := decode(t, AdaptResponse(ImageGeneration, OpCreate, "seedream", up, StyleOpenAI))
	if openai["object"] != "chat.completion" || openai["model"] != "seedream" {
		t.Errorf("not a chat.completion: %+v", openai)
	}
	choices := openai["choices"].([]any)
	content := choices[0].(map[string]any)["message"].(map[string]any)["content"].(string)
	if !strings.Contains(content, "![") || !strings.Contains(content, "a cat") {
		t.Errorf("image result not readable by chat clients: %q", content)
	}
	if openai["aiporto_capability"] == nil {
		t.Error("raw upstream object must be preserved in aiporto_capability")
	}

	anthropic := decode(t, AdaptResponse(ImageGeneration, OpCreate, "seedream", up, StyleAnthropic))
	if anthropic["type"] != "message" || anthropic["stop_reason"] != "end_turn" {
		t.Errorf("not an anthropic message: %+v", anthropic)
	}
	blocks := anthropic["content"].([]any)
	if !strings.Contains(blocks[0].(map[string]any)["text"].(string), "![") {
		t.Error("anthropic text block must carry the image markdown")
	}

	task := []byte(`{"id":"cgt-123","status":"running"}`)
	got := string(AdaptResponse(VideoGeneration, OpCreate, "seedance", task, StyleOpenAI))
	if !strings.Contains(got, "cgt-123") || !strings.Contains(got, "X-Aiporto-Task-Id") {
		t.Errorf("video create response must explain polling on the same URL: %s", got)
	}
}
