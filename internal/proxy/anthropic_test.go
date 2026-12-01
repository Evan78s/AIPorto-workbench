package proxy

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseAnthropicRequest(t *testing.T) {
	model, stream, text, err := parseAnthropicRequest([]byte(`{"model":"deepseek-flash","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if model != "deepseek-flash" || !stream || text == "" {
		t.Fatalf("unexpected parse result: model=%q stream=%v textLen=%d", model, stream, len(text))
	}
	if _, _, _, err := parseAnthropicRequest([]byte(`not-json`)); err == nil {
		t.Fatal("expected invalid JSON to fail")
	}
}

func TestAnthropicToOpenAI(t *testing.T) {
	body := []byte(`{
		"model":"deepseek-flash",
		"max_tokens":1024,
		"stream":true,
		"system":[{"type":"text","text":"你是助手"}],
		"messages":[
			{"role":"user","content":"你好"},
			{"role":"assistant","content":[
				{"type":"text","text":"我来查"},
				{"type":"tool_use","id":"t1","name":"search","input":{"q":"天气"}}
			]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"t1","content":"晴"}
			]}
		],
		"tools":[{"name":"search","description":"搜索","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}],
		"tool_choice":{"type":"auto"},
		"stop_sequences":["STOP"]
	}`)
	out, err := anthropicToOpenAI(body, "deepseek-chat")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Model       string           `json:"model"`
		Stream      bool             `json:"stream"`
		MaxTokens   int              `json:"max_tokens"`
		Messages    []map[string]any `json:"messages"`
		Tools       []map[string]any `json:"tools"`
		ToolChoice  any              `json:"tool_choice"`
		Stop        []string         `json:"stop"`
		Temperature any              `json:"temperature"`
	}
	if json.Unmarshal(out, &got) != nil {
		t.Fatalf("converted body is not JSON: %s", out)
	}
	if got.Model != "deepseek-chat" || !got.Stream || got.MaxTokens != 1024 {
		t.Fatalf("basic fields wrong: %+v", got)
	}
	if len(got.Messages) != 4 {
		t.Fatalf("want 4 messages (system/user/assistant/tool), got %d: %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0]["role"] != "system" || got.Messages[0]["content"] != "你是助手" {
		t.Fatalf("system message wrong: %+v", got.Messages[0])
	}
	if got.Messages[1]["content"] != "你好" {
		t.Fatalf("user message wrong: %+v", got.Messages[1])
	}
	assistant := got.Messages[2]
	if assistant["content"] != "我来查" {
		t.Fatalf("assistant text wrong: %+v", assistant)
	}
	calls, ok := assistant["tool_calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("tool_calls missing: %+v", assistant)
	}
	call := calls[0].(map[string]any)
	if call["id"] != "t1" {
		t.Fatalf("tool_call id wrong: %+v", call)
	}
	fn := call["function"].(map[string]any)
	if fn["name"] != "search" || fn["arguments"] != `{"q":"天气"}` {
		t.Fatalf("tool_call function wrong: %+v", fn)
	}
	toolMsg := got.Messages[3]
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "t1" || toolMsg["content"] != "晴" {
		t.Fatalf("tool result message wrong: %+v", toolMsg)
	}
	if len(got.Tools) != 1 {
		t.Fatalf("tools missing: %+v", got.Tools)
	}
	fnTool := got.Tools[0]["function"].(map[string]any)
	params := fnTool["parameters"].(map[string]any)
	if params["type"] != "object" {
		t.Fatalf("tool schema wrong: %+v", params)
	}
	if got.ToolChoice != "auto" {
		t.Fatalf("tool_choice wrong: %v", got.ToolChoice)
	}
	if len(got.Stop) != 1 || got.Stop[0] != "STOP" {
		t.Fatalf("stop wrong: %+v", got.Stop)
	}
	if _, err := anthropicToOpenAI([]byte(`bad`), "x"); err == nil {
		t.Fatal("expected invalid JSON to fail")
	}
}

func TestAnthropicToOpenAIStringSystemAndThinking(t *testing.T) {
	body := []byte(`{
		"model":"a","max_tokens":16,
		"system":"系统提示",
		"messages":[{"role":"assistant","content":[
			{"type":"thinking","thinking":"内部思考"},
			{"type":"text","text":"正式回答"}
		]}]
	}`)
	out, err := anthropicToOpenAI(body, "real-model")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Messages []map[string]any `json:"messages"`
	}
	if json.Unmarshal(out, &got) != nil {
		t.Fatal(string(out))
	}
	if len(got.Messages) != 2 {
		t.Fatalf("want system + assistant, got %d", len(got.Messages))
	}
	if got.Messages[0]["content"] != "系统提示" {
		t.Fatalf("string system not extracted: %+v", got.Messages[0])
	}
	if strings.Contains(string(out), "内部思考") {
		t.Fatal("thinking block should be dropped for OpenAI upstream")
	}
	if got.Messages[1]["content"] != "正式回答" {
		t.Fatalf("text block wrong: %+v", got.Messages[1])
	}
}

func TestOpenAIToAnthropicMessage(t *testing.T) {
	raw := []byte(`{
		"id":"chatcmpl-1",
		"choices":[{"message":{
			"content":"你好",
			"tool_calls":[{"id":"t1","function":{"name":"search","arguments":"{\"q\":\"x\"}"}}]
		},"finish_reason":"tool_calls"}],
		"usage":{"prompt_tokens":10,"completion_tokens":5}
	}`)
	out := openaiToAnthropicMessage(raw, "deepseek-flash")
	if out == nil {
		t.Fatal("conversion returned nil")
	}
	var got struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Model   string `json:"model"`
		Content []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			ID    string         `json:"id"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(out, &got) != nil {
		t.Fatal(string(out))
	}
	if got.Type != "message" || got.Role != "assistant" || got.Model != "deepseek-flash" {
		t.Fatalf("envelope wrong: %+v", got)
	}
	if len(got.Content) != 2 || got.Content[0].Text != "你好" {
		t.Fatalf("content wrong: %+v", got.Content)
	}
	tu := got.Content[1]
	if tu.Type != "tool_use" || tu.ID != "t1" || tu.Name != "search" || tu.Input["q"] != "x" {
		t.Fatalf("tool_use block wrong: %+v", tu)
	}
	if got.StopReason != "tool_use" {
		t.Fatalf("stop_reason wrong: %q", got.StopReason)
	}
	if got.Usage.InputTokens != 10 || got.Usage.OutputTokens != 5 {
		t.Fatalf("usage wrong: %+v", got.Usage)
	}
	if openaiToAnthropicMessage([]byte(`{"choices":[]}`), "x") != nil {
		t.Fatal("empty choices should return nil")
	}
}

func TestMapFinishReason(t *testing.T) {
	cases := map[string]string{
		"stop": "end_turn", "length": "max_tokens",
		"tool_calls": "tool_use", "function_call": "tool_use", "content_filter": "end_turn",
	}
	for in, want := range cases {
		if got := mapFinishReason(in); got != want {
			t.Errorf("mapFinishReason(%q)=%q want %q", in, got, want)
		}
	}
}

func TestAnthropicSSEStream(t *testing.T) {
	var buf bytes.Buffer
	sse := newAnthropicSSE(&buf, func() {}, "deepseek-flash")
	chunks := `data: {"choices":[{"delta":{"content":"你"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"content":"好"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}` + "\n\n" +
		`data: [DONE]` + "\n\n"
	// 按 7 字节的小分片喂入，验证跨块行缓冲不会截断事件。
	for i := 0; i < len(chunks); i += 7 {
		end := i + 7
		if end > len(chunks) {
			end = len(chunks)
		}
		if _, err := sse.Write([]byte(chunks[i:end])); err != nil {
			t.Fatal(err)
		}
	}
	sse.Finish()
	got := buf.String()
	for _, event := range []string{
		"event: message_start", "event: content_block_start",
		"event: content_block_delta", "event: content_block_stop",
		"event: message_delta", "event: message_stop",
	} {
		if !strings.Contains(got, event) {
			t.Errorf("missing %s in:\n%s", event, got)
		}
	}
	if !strings.Contains(got, `"text":"你"`) || !strings.Contains(got, `"text":"好"`) {
		t.Errorf("text deltas missing in:\n%s", got)
	}
	if !strings.Contains(got, `"stop_reason":"end_turn"`) {
		t.Errorf("stop_reason missing in:\n%s", got)
	}
	if !strings.Contains(got, `"output_tokens":2`) {
		t.Errorf("upstream usage not forwarded in:\n%s", got)
	}
	// 事件序列必须以 message_stop 收尾，且只出现一次。
	if strings.Count(got, "event: message_stop") != 1 {
		t.Fatalf("message_stop should appear exactly once:\n%s", got)
	}
}

func TestAnthropicSSEToolCalls(t *testing.T) {
	var buf bytes.Buffer
	sse := newAnthropicSSE(&buf, func() {}, "deepseek-flash")
	chunks := `data: {"choices":[{"delta":{"content":"查一下"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t1","function":{"name":"search","arguments":""}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":"}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" +
		`data: [DONE]` + "\n\n"
	_, _ = sse.Write([]byte(chunks))
	sse.Finish()
	got := buf.String()
	for _, want := range []string{
		`"type":"tool_use"`, `"name":"search"`, `"type":"input_json_delta"`,
		`"stop_reason":"tool_use"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
	if strings.Count(got, "event: content_block_start") != 2 {
		t.Fatalf("want text + tool_use blocks, got:\n%s", got)
	}
	if strings.Count(got, "event: content_block_stop") != 2 {
		t.Fatalf("want 2 block stops, got:\n%s", got)
	}
}

func TestAnthropicSSEFinishIdempotent(t *testing.T) {
	var buf bytes.Buffer
	sse := newAnthropicSSE(&buf, func() {}, "m")
	_, _ = sse.Write([]byte(`data: {"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}` + "\n\n"))
	sse.Finish()
	sse.Finish()
	if strings.Count(buf.String(), "event: message_stop") != 1 {
		t.Fatalf("Finish should be idempotent:\n%s", buf.String())
	}
}

func TestTokensFromAnthropicCapture(t *testing.T) {
	raw := []byte(`{"type":"message","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":12,"output_tokens":7}}`)
	p, c := tokensFromCapture(raw, 1, false)
	if p != 12 || c != 7 {
		t.Fatalf("anthropic usage not parsed: prompt=%d completion=%d", p, c)
	}
	// OpenAI usage 仍然优先。
	raw2 := []byte(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":4}}`)
	p, c = tokensFromCapture(raw2, 1, false)
	if p != 3 || c != 4 {
		t.Fatalf("openai usage regression: prompt=%d completion=%d", p, c)
	}
}

func TestExtractContentAnthropicStream(t *testing.T) {
	raw := `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"你"}}` + "\n\n" +
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"好"}}` + "\n\n"
	if got := extractContent(raw, true); got != "你好" {
		t.Fatalf("anthropic stream content = %q", got)
	}
	if got := extractContent(`{"content":[{"type":"text","text":"abc"}]}`, false); got != "abc" {
		t.Fatalf("anthropic non-stream content = %q", got)
	}
}
