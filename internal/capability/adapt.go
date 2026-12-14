package capability

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"aiporto/internal/util"
)

// AdaptBody 把「对话格式」的请求体补成目标能力的原生格式，且保持幂等。
//
// 背景：客户端只把 Base URL 指向 aiporto、把 model 换成生图 / 生视频别名时，
// 请求仍打在 /v1/chat/completions，body 是 {"model":..., "messages":[...]}。
// 上游方舟要求生图用 prompt / image、生视频用 content[]，所以网关在这一层做最小转换。
// 已经按 OpenAI images API 或方舟原生格式发来的请求（带 prompt / content）原样放行。
//
// 只删明确的 chat 专属字段，其余字段（size / n / response_format / duration /
// resolution / ratio / watermark / seed / draft 等）原样保留，方便运营与客户端透传参数。
func AdaptBody(code Code, body []byte) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return body
	}
	switch Normalize(string(code)) {
	case ImageGeneration:
		if _, ok := obj["prompt"]; ok {
			return body
		}
		text, images := textAndImages(obj["messages"])
		if text == "" && len(images) == 0 {
			return body
		}
		if text != "" {
			obj["prompt"] = mustJSON(text)
		}
		if len(images) > 0 {
			if _, exists := obj["image"]; !exists {
				obj["image"] = mustJSON(images)
			}
		}
	case VideoGeneration:
		if _, ok := obj["content"]; ok {
			return body
		}
		text, images := textAndImages(obj["messages"])
		if text == "" && len(images) == 0 {
			return body
		}
		parts := make([]map[string]any, 0, 1+len(images))
		if text != "" {
			parts = append(parts, map[string]any{"type": "text", "text": text})
		}
		for _, u := range images {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": u}})
		}
		obj["content"] = mustJSON(parts)
	default:
		return body
	}
	for _, k := range []string{"messages", "stream", "stream_options", "max_tokens",
		"max_completion_tokens", "temperature", "top_p", "presence_penalty",
		"frequency_penalty", "tools", "tool_choice", "stop"} {
		delete(obj, k)
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}

// textAndImages 从 chat 的 messages 里取出最后一条 user 文本与其携带的图片 URL，
// 兼容 content 为字符串与多模态块数组两种 OpenAI / Anthropic 写法。
func textAndImages(raw json.RawMessage) (string, []string) {
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return "", nil
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "" && msgs[i].Role != "user" {
			continue
		}
		var s string
		if json.Unmarshal(msgs[i].Content, &s) == nil {
			if t := strings.TrimSpace(s); t != "" {
				return t, nil
			}
			continue
		}
		var parts []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
			Source struct {
				Data string `json:"data"`
			} `json:"source"`
		}
		if json.Unmarshal(msgs[i].Content, &parts) != nil {
			continue
		}
		var text strings.Builder
		images := []string{}
		for _, p := range parts {
			if (p.Type == "text" || p.Type == "") && p.Text != "" {
				text.WriteString(p.Text)
				text.WriteString("\n")
			}
			if u := p.ImageURL.URL; u != "" {
				images = append(images, u)
			}
			if p.Source.Data != "" {
				images = append(images, "data:image/jpeg;base64,"+p.Source.Data)
			}
		}
		if t := strings.TrimSpace(text.String()); t != "" || len(images) > 0 {
			return t, images
		}
	}
	return "", nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// ResponseStyle 决定把能力响应包装成哪种客户端能读懂的形状。
type ResponseStyle string

const (
	StyleOpenAI    ResponseStyle = "openai"    // /v1/chat/completions
	StyleAnthropic ResponseStyle = "anthropic" // /v1/messages
)

// AdaptResponse 把成功的生图 / 生视频响应包装成 chat 形状，让「只换了 model、
// 没换 Base URL」的 agent 也能直接读到结果。原始上游对象完整放在 aiporto_capability
// 附加字段里，标准客户端忽略它，需要解析任务 ID / 图片列表的程序不会丢数据。
// 非 2xx 响应由调用方原样透传（OpenAI 风格 error 对象），不在这里包装。
func AdaptResponse(code Code, op Operation, alias string, upstream []byte, style ResponseStyle) []byte {
	var raw map[string]any
	if err := json.Unmarshal(upstream, &raw); err != nil {
		raw = map[string]any{"raw": string(upstream)}
	}
	text := capabilityText(Normalize(string(code)), op, raw)
	id := util.NewID()
	var out map[string]any
	switch style {
	case StyleAnthropic:
		out = map[string]any{
			"id": "msg_" + id, "type": "message", "role": "assistant", "model": alias,
			"content":     []any{map[string]any{"type": "text", "text": text}},
			"stop_reason": "end_turn", "stop_sequence": nil,
			"usage":                   map[string]any{"input_tokens": 0, "output_tokens": 0},
			"aiporto_capability":      raw,
			"aiporto_capability_code": string(code),
		}
	default:
		out = map[string]any{
			"id": "chatcmpl-" + id, "object": "chat.completion",
			"created": time.Now().Unix(), "model": alias,
			"choices": []any{map[string]any{
				"index": 0, "message": map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop"}},
			"usage":                   map[string]any{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
			"aiporto_capability":      raw,
			"aiporto_capability_code": string(code),
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return upstream
	}
	return b
}

// capabilityText 生成给 agent 读的正文：图片直接给可渲染的 markdown，
// 视频任务给状态摘要 + 原始 JSON + 仍用原 URL 轮询的提示。
func capabilityText(code Code, op Operation, raw map[string]any) string {
	if code == ImageGeneration {
		lines := []string{}
		if data, ok := raw["data"].([]any); ok {
			for _, item := range data {
				m, _ := item.(map[string]any)
				if m == nil {
					continue
				}
				if u, ok := m["url"].(string); ok && u != "" {
					lines = append(lines, "![生成的图片]("+u+")")
				} else if b, ok := m["b64_json"].(string); ok && b != "" {
					lines = append(lines, "![生成的图片](data:image/png;base64,"+b+")")
				}
				if rp, ok := m["revised_prompt"].(string); ok && rp != "" {
					lines = append(lines, rp)
				}
			}
		}
		if len(lines) == 0 {
			pretty, _ := json.MarshalIndent(raw, "", "  ")
			return "图片生成已完成，响应中未包含图片地址。原始响应：\n" + string(pretty)
		}
		return strings.Join(lines, "\n\n")
	}

	label := map[Operation]string{
		OpCreate: "视频生成任务已创建", OpGet: "视频生成任务状态",
		OpList: "视频生成任务列表", OpDelete: "视频生成任务取消结果",
	}[op]
	if label == "" {
		label = "视频生成任务响应"
	}
	pretty, _ := json.MarshalIndent(raw, "", "  ")
	hint := ""
	if op == OpCreate {
		hint = "\n\n轮询进度：仍在当前 Base URL 上请求，带 `X-Aiporto-Task-Id`（或 `?task_id=`）与同一个 model；取消加 `X-Aiporto-Task-Action: delete`。查询与取消不扣点。"
	}
	return fmt.Sprintf("%s：\n%s%s", label, string(pretty), hint)
}
