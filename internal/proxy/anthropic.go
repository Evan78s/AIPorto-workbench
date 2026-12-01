package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"aiporto/internal/util"
)

// 本文件实现 Anthropic Messages API 与 OpenAI Chat Completions 的双向转换。
// 设计目标：Claude Code / CC Switch 等只认 Anthropic 协议的客户端可以直连网关，
// 不再需要本地代理做协议转换；同时保留统一鉴权、限流、路由与计量。
//
// 两种工作模式（由选中通道的 protocol 决定）：
//   - anthropic_messages：上游本身说 Anthropic 协议（如火山方舟 Agent Plan /api/plan），
//     网关只改写 model 与鉴权头，请求体/响应体原样透传，零转换损耗。
//   - 其余协议（OpenAI 兼容）：网关把 Anthropic 请求转成 chat/completions 转发，
//     再把上游响应（含 SSE 流式、工具调用）转回 Anthropic 格式。

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	Source    json.RawMessage `json:"source,omitempty"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	Stream        bool               `json:"stream"`
	System        json.RawMessage    `json:"system"`
	Messages      []anthropicMessage `json:"messages"`
	Temperature   *float64           `json:"temperature"`
	TopP          *float64           `json:"top_p"`
	StopSequences []string           `json:"stop_sequences"`
	Tools         []anthropicTool    `json:"tools"`
	ToolChoice    json.RawMessage    `json:"tool_choice"`
}

// parseAnthropicRequest 沿用 parseRequest 的返回值形状，便于主流程复用。
// inputText 直接用完整请求体做保守估算（含 system / tools / 历史消息）。
func parseAnthropicRequest(body []byte) (model string, stream bool, inputText string, err error) {
	var req struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err = json.Unmarshal(body, &req); err != nil {
		return
	}
	return req.Model, req.Stream, string(body), nil
}

// parseContentBlocks 兼容 content 为字符串或 content block 数组两种写法。
func parseContentBlocks(raw json.RawMessage) []contentBlock {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []contentBlock{{Type: "text", Text: s}}
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) == nil {
		return blocks
	}
	return nil
}

// contentText 把任意 content 值折叠成纯文本（工具结果、system 等复用）。
func contentText(raw json.RawMessage) string {
	var sb strings.Builder
	for _, b := range parseContentBlocks(raw) {
		if b.Type == "text" || b.Type == "" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func openAIImagePart(b contentBlock) any {
	var src struct {
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
	}
	if json.Unmarshal(b.Source, &src) == nil && src.Data != "" {
		if src.MediaType == "" {
			src.MediaType = "image/png"
		}
		return map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": "data:" + src.MediaType + ";base64," + src.Data,
			},
		}
	}
	return nil
}

// anthropicToOpenAI 把 /v1/messages 请求体改写成 /v1/chat/completions 请求体。
// resolved 是路由解析后的上游真实模型名。
func anthropicToOpenAI(body []byte, resolved string) ([]byte, error) {
	var req anthropicRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}

	messages := make([]any, 0, len(req.Messages)+1)
	if sys := contentText(req.System); sys != "" {
		messages = append(messages, map[string]any{"role": "system", "content": sys})
	}

	for _, m := range req.Messages {
		blocks := parseContentBlocks(m.Content)
		textParts := make([]string, 0, 1)
		imageParts := make([]any, 0)
		toolUses := make([]contentBlock, 0)
		toolResults := make([]contentBlock, 0)

		for _, b := range blocks {
			switch b.Type {
			case "tool_result":
				toolResults = append(toolResults, b)
			case "tool_use":
				toolUses = append(toolUses, b)
			case "image":
				if part := openAIImagePart(b); part != nil {
					imageParts = append(imageParts, part)
				}
			case "thinking", "redacted_thinking":
				// OpenAI 上游没有对应结构，丢弃即可，不影响对话语义。
			default:
				if b.Text != "" {
					textParts = append(textParts, b.Text)
				}
			}
		}

		// tool_result 在 OpenAI 协议里必须是独立的 role=tool 消息。
		for _, tr := range toolResults {
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tr.ToolUseID,
				"content":      contentText(tr.Content),
			})
		}

		if len(textParts) == 0 && len(imageParts) == 0 && len(toolUses) == 0 {
			continue
		}

		var content any = strings.Join(textParts, "")
		if len(imageParts) > 0 {
			arr := make([]any, 0, len(imageParts)+1)
			if s := strings.Join(textParts, ""); s != "" {
				arr = append(arr, map[string]any{"type": "text", "text": s})
			}
			arr = append(arr, imageParts...)
			content = arr
		}

		msg := map[string]any{"role": m.Role, "content": content}
		if len(toolUses) > 0 {
			calls := make([]any, 0, len(toolUses))
			for _, tu := range toolUses {
				args := "{}"
				if len(tu.Input) > 0 {
					args = string(tu.Input)
				}
				id := tu.ID
				if id == "" {
					id = "toolu_" + util.NewID()
				}
				calls = append(calls, map[string]any{
					"id":   id,
					"type": "function",
					"function": map[string]any{
						"name":      tu.Name,
						"arguments": args,
					},
				})
			}
			msg["tool_calls"] = calls
		}
		messages = append(messages, msg)
	}

	out := map[string]any{
		"model":    resolved,
		"stream":   req.Stream,
		"messages": messages,
	}
	if req.MaxTokens > 0 {
		out["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.StopSequences) > 0 {
		out["stop"] = req.StopSequences
	}
	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  schema,
				},
			})
		}
		out["tools"] = tools
	}
	if len(req.ToolChoice) > 0 {
		var tc struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if json.Unmarshal(req.ToolChoice, &tc) == nil {
			switch tc.Type {
			case "auto":
				out["tool_choice"] = "auto"
			case "any":
				out["tool_choice"] = "required"
			case "tool":
				out["tool_choice"] = map[string]any{
					"type":     "function",
					"function": map[string]any{"name": tc.Name},
				}
			}
		}
	}
	return json.Marshal(out)
}

func mapFinishReason(reason string) string {
	switch reason {
	case "stop", "content_filter":
		return "end_turn"
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	default:
		return "end_turn"
	}
}

// openaiToAnthropicMessage 把非流式 chat/completions 响应转成 Anthropic message。
// 返回 nil 表示不是可识别的对话响应，调用方应原样透传。
func openaiToAnthropicMessage(raw []byte, alias string) []byte {
	var resp struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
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
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &resp) != nil || len(resp.Choices) == 0 {
		return nil
	}

	choice := resp.Choices[0]
	content := make([]any, 0, 1)
	if choice.Message.Content != "" {
		content = append(content, map[string]any{"type": "text", "text": choice.Message.Content})
	}
	for _, tc := range choice.Message.ToolCalls {
		input := map[string]any{}
		if tc.Function.Arguments != "" {
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &input)
		}
		id := tc.ID
		if id == "" {
			id = "toolu_" + util.NewID()
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    id,
			"name":  tc.Function.Name,
			"input": input,
		})
	}

	out := map[string]any{
		"id":            "msg_" + util.NewID(),
		"type":          "message",
		"role":          "assistant",
		"model":         alias,
		"content":       content,
		"stop_reason":   mapFinishReason(choice.FinishReason),
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  resp.Usage.PromptTokens,
			"output_tokens": resp.Usage.CompletionTokens,
		},
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return b
}

// anthropicErrBody 把一条消息包装成 Anthropic 风格的错误体，供 writeAnthropicError 复用。
func anthropicErrBody(message string) []byte {
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": message}})
	return b
}

// writeAnthropicError 把上游错误包装成 Anthropic 的 {"type":"error","error":{...}} 结构，
// 避免 Claude Code 收到 OpenAI 风格错误体后显示误导性的「模型不可用」。
func writeAnthropicError(w http.ResponseWriter, status int, raw []byte) {
	var oe struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &oe) == nil && oe.Error.Message != "" {
		msg = oe.Error.Message
	}
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	typ := "api_error"
	switch status {
	case 400:
		typ = "invalid_request_error"
	case 401, 403:
		typ = "authentication_error"
	case 404:
		typ = "not_found_error"
	case 429:
		typ = "rate_limit_error"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]any{"type": typ, "message": msg},
	})
}

type openAIChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// anthropicSSE 把上游 OpenAI SSE 逐块转换成 Anthropic Messages SSE 事件序列。
// 它是 io.Writer，可按任意字节边界喂入，内部按行缓冲，保持真正的流式（首字不等待完整响应）。
type anthropicSSE struct {
	sink      io.Writer
	flush     func()
	pending   []byte
	alias     string
	id        string
	started   bool
	finished  bool
	blockIdx  int
	blockOpen bool
	blockType string
	toolIdx   map[int]int
	stopWhy   string
	inTokens  int
	outTokens int
	textBuf   strings.Builder
}

func newAnthropicSSE(sink io.Writer, flush func(), alias string) *anthropicSSE {
	return &anthropicSSE{
		sink:     sink,
		flush:    flush,
		alias:    alias,
		id:       "msg_" + util.NewID(),
		blockIdx: -1,
		toolIdx:  make(map[int]int),
	}
}

func (s *anthropicSSE) emit(event string, payload any) {
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(s.sink, "event: %s\ndata: %s\n\n", event, b)
	s.flush()
}

func (s *anthropicSSE) start() {
	if s.started {
		return
	}
	s.started = true
	s.emit("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            s.id,
			"type":          "message",
			"role":          "assistant",
			"model":         s.alias,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  s.inTokens,
				"output_tokens": 0,
			},
		},
	})
}

func (s *anthropicSSE) closeBlock() {
	if !s.blockOpen {
		return
	}
	s.emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": s.blockIdx})
	s.blockOpen = false
	s.blockType = ""
}

func (s *anthropicSSE) openTextBlock() {
	if s.blockOpen && s.blockType == "text" {
		return
	}
	s.start()
	s.closeBlock()
	s.blockIdx++
	s.blockOpen = true
	s.blockType = "text"
	s.emit("content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         s.blockIdx,
		"content_block": map[string]any{"type": "text", "text": ""},
	})
}

func (s *anthropicSSE) openToolBlock(callIdx int, id, name string) int {
	if idx, ok := s.toolIdx[callIdx]; ok && s.blockOpen && s.blockType == "tool_use" && s.blockIdx == idx {
		return idx
	}
	s.start()
	s.closeBlock()
	s.blockIdx++
	s.blockOpen = true
	s.blockType = "tool_use"
	s.toolIdx[callIdx] = s.blockIdx
	s.emit("content_block_start", map[string]any{
		"type":  "content_block_start",
		"index": s.blockIdx,
		"content_block": map[string]any{
			"type":  "tool_use",
			"id":    id,
			"name":  name,
			"input": map[string]any{},
		},
	})
	return s.blockIdx
}

func (s *anthropicSSE) onChunk(raw []byte) {
	// [DONE] 之后若还有残留数据，不应再产生新的 content block。
	if s.finished {
		return
	}
	var c openAIChunk
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	s.start()
	if c.Usage.PromptTokens > 0 {
		s.inTokens = c.Usage.PromptTokens
	}
	if c.Usage.CompletionTokens > 0 {
		s.outTokens = c.Usage.CompletionTokens
	}
	if len(c.Choices) == 0 {
		return
	}
	ch := c.Choices[0]
	if ch.Delta.Content != "" {
		s.openTextBlock()
		s.textBuf.WriteString(ch.Delta.Content)
		s.emit("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.blockIdx,
			"delta": map[string]any{"type": "text_delta", "text": ch.Delta.Content},
		})
	}
	for _, tc := range ch.Delta.ToolCalls {
		id := tc.ID
		if id == "" {
			id = "toolu_" + util.NewID()
		}
		idx := s.openToolBlock(tc.Index, id, tc.Function.Name)
		if tc.Function.Arguments != "" {
			s.emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Function.Arguments},
			})
		}
	}
	if ch.FinishReason != "" {
		s.stopWhy = mapFinishReason(ch.FinishReason)
	}
}

func (s *anthropicSSE) onLine(line string) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if payload == "" {
		return
	}
	if payload == "[DONE]" {
		s.Finish()
		return
	}
	s.onChunk([]byte(payload))
}

func (s *anthropicSSE) Write(p []byte) (int, error) {
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(s.pending[:i]), "\r")
		s.pending = s.pending[i+1:]
		s.onLine(line)
	}
	return len(p), nil
}

// Finish 补齐 Anthropic 事件序列的收尾部分；重复调用安全。
func (s *anthropicSSE) Finish() {
	if s.finished {
		return
	}
	s.finished = true
	if len(s.pending) > 0 {
		line := strings.TrimSpace(string(s.pending))
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload != "" && payload != "[DONE]" {
				s.onChunk([]byte(payload))
			}
		}
		s.pending = nil
	}
	s.start()
	s.closeBlock()
	if s.stopWhy == "" {
		s.stopWhy = "end_turn"
	}
	if s.outTokens == 0 {
		s.outTokens = util.EstimateTokens(s.textBuf.String())
	}
	s.emit("message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   s.stopWhy,
			"stop_sequence": nil,
		},
		"usage": map[string]any{"output_tokens": s.outTokens},
	})
	s.emit("message_stop", map[string]any{"type": "message_stop"})
}
