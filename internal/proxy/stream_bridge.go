package proxy

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"aiporto/internal/util"
)

// rewriteStreamForUpstream 把客户端的非流式请求改写成上游流式请求。
//
// 背景：带 reasoning 的模型（例如火山方舟 ark-code-latest）在 stream:false 时
// 会先思考很久才返回响应头，Go http.Transport 的 ResponseHeaderTimeout 一到就
// 判超时并返回 502 upstream unavailable。上游流式会立刻返回响应头，因此网关
// 统一向上游发 stream:true，再把 SSE 聚合回标准非流式 JSON 交给客户端。
// 这样终端用户只需 Base URL + API Key + Model，和 DeepSeek 官网一样，不必关心 stream。
//
// 顺带开启 include_usage：支持该字段的厂商会在最后一个 chunk 带上真实 token 用量；
// 不认识的厂商一般忽略，聚合函数会用本地估算兜底。
func rewriteStreamForUpstream(body []byte) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return body
	}
	obj["stream"] = json.RawMessage("true")
	if _, ok := obj["stream_options"]; !ok {
		obj["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// isSSEResponse 判断上游是否真的以 SSE 流返回。少数上游会忽略 stream:true
// 仍返回普通 JSON，此时不需要聚合，原样透传即可。
func isSSEResponse(resp *http.Response) bool {
	return strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
}

type sseUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type sseToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type aggregatedToolCall struct {
	id, typ, name string
	args          strings.Builder
}

// aggregateChatSSE 把 OpenAI 兼容的 chat.completion.chunk 流聚合成一条标准的
// chat.completion 非流式响应。返回 ok=false 表示没解析出任何有效 chunk，调用方
// 应报错而不是把 SSE 硬塞给一个期待 JSON 的客户端。
//
// 注意：reasoning_content / reasoning 属于思考过程，只用于确认流有效，绝不并入正文，
// 否则会把模型的内部推理当成答案返回给用户。
func aggregateChatSSE(raw []byte, alias string, inputTokens int) ([]byte, bool) {
	var content strings.Builder
	tools := map[int]*aggregatedToolCall{}
	finish := ""
	id := ""
	created := time.Now().Unix()
	var usage sseUsage
	seen := false

	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}

		var chunk struct {
			ID      string    `json:"id"`
			Created int64     `json:"created"`
			Usage   *sseUsage `json:"usage"`
			Choices []struct {
				Delta struct {
					Content          string             `json:"content"`
					ReasoningContent string             `json:"reasoning_content"`
					Reasoning        string             `json:"reasoning"`
					ToolCalls        []sseToolCallDelta `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &chunk) != nil {
			continue
		}
		seen = true
		if id == "" && chunk.ID != "" {
			id = chunk.ID
		}
		if chunk.Created > 0 {
			created = chunk.Created
		}
		if chunk.Usage != nil && (chunk.Usage.PromptTokens > 0 || chunk.Usage.CompletionTokens > 0) {
			usage = *chunk.Usage
		}
		for _, c := range chunk.Choices {
			content.WriteString(c.Delta.Content)
			for _, tc := range c.Delta.ToolCalls {
				acc := tools[tc.Index]
				if acc == nil {
					acc = &aggregatedToolCall{}
					tools[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.id = tc.ID
				}
				if tc.Type != "" {
					acc.typ = tc.Type
				}
				if tc.Function.Name != "" {
					acc.name = tc.Function.Name
				}
				acc.args.WriteString(tc.Function.Arguments)
			}
			if c.FinishReason != nil && *c.FinishReason != "" {
				finish = *c.FinishReason
			}
		}
	}
	if !seen {
		return nil, false
	}

	if id == "" {
		id = "chatcmpl-" + util.NewID()
	}
	if finish == "" {
		finish = "stop"
	}
	prompt := usage.PromptTokens
	if prompt <= 0 {
		prompt = inputTokens
	}
	completion := usage.CompletionTokens
	if completion <= 0 {
		completion = util.EstimateTokens(content.String())
	}

	message := map[string]any{"role": "assistant", "content": content.String()}
	if len(tools) > 0 {
		indices := make([]int, 0, len(tools))
		for i := range tools {
			indices = append(indices, i)
		}
		sort.Ints(indices)
		calls := make([]map[string]any, 0, len(indices))
		for _, i := range indices {
			tc := tools[i]
			typ := tc.typ
			if typ == "" {
				typ = "function"
			}
			tcID := tc.id
			if tcID == "" {
				tcID = "call_" + util.NewID()
			}
			calls = append(calls, map[string]any{
				"id":   tcID,
				"type": typ,
				"function": map[string]any{
					"name":      tc.name,
					"arguments": tc.args.String(),
				},
			})
		}
		message["tool_calls"] = calls
	}

	out := map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": created,
		"model":   alias,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       message,
			"finish_reason": finish,
		}},
		"usage": map[string]any{
			"prompt_tokens":     prompt,
			"completion_tokens": completion,
			"total_tokens":      prompt + completion,
		},
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, false
	}
	return b, true
}
