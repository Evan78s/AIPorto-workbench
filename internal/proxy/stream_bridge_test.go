package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRewriteStreamForUpstream(t *testing.T) {
	in := []byte(`{"model":"ark-code-latest","stream":false,"messages":[{"role":"user","content":"hi"}]}`)
	got := rewriteStreamForUpstream(in)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(got, &obj); err != nil {
		t.Fatalf("改写后的请求体不是合法 JSON：%v", err)
	}
	if string(obj["stream"]) != "true" {
		t.Fatalf("stream 应为 true，实际 %s", obj["stream"])
	}
	if string(obj["model"]) != `"ark-code-latest"` {
		t.Fatalf("真实模型名应被保留，实际 %s", obj["model"])
	}
	if _, ok := obj["stream_options"]; !ok {
		t.Fatal("应自动带上 stream_options.include_usage 以便拿到真实用量")
	}
}

func TestIsSSEResponse(t *testing.T) {
	sse := &http.Response{Header: http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}}}
	if !isSSEResponse(sse) {
		t.Fatal("text/event-stream 应识别为 SSE")
	}
	jsonResp := &http.Response{Header: http.Header{"Content-Type": []string{"application/json"}}}
	if isSSEResponse(jsonResp) {
		t.Fatal("普通 JSON 不应识别为 SSE，应保持原样透传")
	}
}

// 真实线上形态：方舟 reasoning 模型先吐 reasoning_content，再吐 content，
// 最后 finish_reason + 独立 usage chunk + [DONE]。
func TestAggregateChatSSE(t *testing.T) {
	raw := strings.Join([]string{
		`data: {"id":"02179abc","created":1796189908,"choices":[{"delta":{"role":"assistant","reasoning_content":"我先想想"},"index":0}],"usage":null}`,
		`data: {"choices":[{"delta":{"content":"养生"},"index":0}],"usage":null}`,
		`data: {"choices":[{"delta":{"content":"新店，自然好气色。"},"index":0}],"usage":null}`,
		`data: {"choices":[{"delta":{"content":""},"finish_reason":"stop","index":0}],"usage":null}`,
		`data: {"choices":[],"usage":{"prompt_tokens":21,"completion_tokens":9}}`,
		`data: [DONE]`,
		"",
	}, "\n")

	out, ok := aggregateChatSSE([]byte(raw), "ark-code-latest", 20)
	if !ok {
		t.Fatal("应能聚合出非流式响应")
	}
	var resp struct {
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("聚合结果不是合法 JSON：%v", err)
	}
	if resp.Object != "chat.completion" {
		t.Fatalf("object 应为 chat.completion，实际 %q", resp.Object)
	}
	if resp.Model != "ark-code-latest" {
		t.Fatalf("model 应回显客户请求的别名，实际 %q", resp.Model)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices 长度应为 1，实际 %d", len(resp.Choices))
	}
	want := "养生新店，自然好气色。"
	if resp.Choices[0].Message.Content != want {
		t.Fatalf("正文应为 %q，实际 %q（reasoning_content 绝不能混进正文）", want, resp.Choices[0].Message.Content)
	}
	if resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish_reason 应为 stop，实际 %q", resp.Choices[0].FinishReason)
	}
	if resp.Usage.PromptTokens != 21 || resp.Usage.CompletionTokens != 9 || resp.Usage.TotalTokens != 30 {
		t.Fatalf("usage 未正确回填：%+v", resp.Usage)
	}
	// 桥接分支用 tokensFromCapture 做计量，必须能直接吃到聚合结果里的 usage。
	prompt, completion := tokensFromCapture(out, 20, false)
	if prompt != 21 || completion != 9 {
		t.Fatalf("计量解析错误：prompt=%d completion=%d", prompt, completion)
	}
}

func TestAggregateChatSSEEstimatedUsage(t *testing.T) {
	raw := "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"},\"index\":0}]}\n\ndata: [DONE]\n"
	out, ok := aggregateChatSSE([]byte(raw), "m", 12)
	if !ok {
		t.Fatal("应能聚合")
	}
	var resp struct {
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	_ = json.Unmarshal(out, &resp)
	if resp.Usage.PromptTokens != 12 {
		t.Fatalf("上游没给 usage 时应回退到输入估算，实际 %d", resp.Usage.PromptTokens)
	}
	if resp.Usage.CompletionTokens <= 0 {
		t.Fatal("输出 token 应做估算兜底")
	}
}

func TestAggregateChatSSEToolCalls(t *testing.T) {
	raw := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"index":0}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"北京\"}"}}]},"index":0}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls","index":0}]}`,
		`data: [DONE]`,
		"",
	}, "\n")
	out, ok := aggregateChatSSE([]byte(raw), "m", 10)
	if !ok {
		t.Fatal("应能聚合工具调用流")
	}
	var resp struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("聚合结果不是合法 JSON：%v", err)
	}
	if len(resp.Choices) != 1 || len(resp.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("工具调用应合并为 1 条，实际 %+v", resp.Choices)
	}
	tc := resp.Choices[0].Message.ToolCalls[0]
	if tc.ID != "call_1" || tc.Function.Name != "get_weather" {
		t.Fatalf("工具调用元信息丢失：%+v", tc)
	}
	if tc.Function.Arguments != `{"city":"北京"}` {
		t.Fatalf("分片 arguments 未正确拼接：%q", tc.Function.Arguments)
	}
	if resp.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("finish_reason 应为 tool_calls，实际 %q", resp.Choices[0].FinishReason)
	}
	// 转换模式会把聚合结果再交给 openaiToAnthropicMessage，必须能识别。
	if openaiToAnthropicMessage(out, "m") == nil {
		t.Fatal("聚合结果应能被 openaiToAnthropicMessage 识别")
	}
}

func TestAggregateChatSSENoValidChunk(t *testing.T) {
	if _, ok := aggregateChatSSE([]byte("not an sse stream"), "m", 1); ok {
		t.Fatal("没有有效 chunk 时应返回 false，让调用方报错而不是返回空 JSON")
	}
}
