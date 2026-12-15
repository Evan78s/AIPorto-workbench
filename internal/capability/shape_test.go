package capability

import "testing"

func TestIsArkVersionRoot(t *testing.T) {
	for _, good := range []string{
		DefaultBaseURL,
		PaygBaseURL,
		"https://ark.cn-beijing.volces.com/api/coding/v3",
		"https://ark.cn-beijing.volces.com/api/plan",
		"https://ark.cn-beijing.volces.com/api/v3/",
		"https://ark.ap-southeast.volces.com/api/v3",
	} {
		if !IsArkVersionRoot(good) {
			t.Errorf("should accept ark version root %q", good)
		}
	}
	for _, bad := range []string{
		"",
		"https://api.deepseek.com",
		"https://api.deepseek.com/v1",
		"https://ark.cn-beijing.volces.com/api/plan/v3/images/generations", // 完整端点 ≠ 版本根
		"https://ark.cn-beijing.volces.com/api/v4",
		"ark.cn-beijing.volces.com/api/v3", // 缺 scheme
		"https://evil.com/api/v3",
	} {
		if IsArkVersionRoot(bad) {
			t.Errorf("should reject %q", bad)
		}
	}
}

func TestInspectChannelShape(t *testing.T) {
	// chat 对任何厂商都不检查：其它服务商没有这个限制。
	for _, base := range []string{"https://api.deepseek.com", DefaultBaseURL, ""} {
		shape, msg := InspectChannelShape(Chat, base, "")
		if shape != ShapeOK || msg != "" {
			t.Errorf("chat must never be constrained: base=%q shape=%v msg=%q", base, shape, msg)
		}
	}
	// 方舟版本根 + 内置模板：放行。
	for _, code := range []Code{ImageGeneration, VideoGeneration} {
		for _, base := range []string{DefaultBaseURL, PaygBaseURL} {
			shape, msg := InspectChannelShape(code, base, "")
			if shape != ShapeOK || msg != "" {
				t.Errorf("ark channel must pass: %s %s shape=%v msg=%q", code, base, shape, msg)
			}
		}
	}
	// 非方舟 + 内置模板：拒绝，且提示要怎么修。
	for _, code := range []Code{ImageGeneration, VideoGeneration} {
		shape, msg := InspectChannelShape(code, "https://api.deepseek.com", "")
		if shape != ShapeBlocked || msg == "" {
			t.Errorf("built-in ark template on other provider must be blocked: %s shape=%v", code, shape)
		}
		for _, want := range []string{"端点路径覆盖", "火山方舟", "对话与文本生成"} {
			if !contains(msg, want) {
				t.Errorf("block message must explain %q: %s", want, msg)
			}
		}
	}
	// 非方舟 + 覆盖路径：warning 放行，但说明请求体适配仍是方舟格式。
	shape, msg := InspectChannelShape(ImageGeneration, "https://api.deepseek.com", "/v1/images/generations")
	if shape != ShapeWarning || msg == "" {
		t.Errorf("explicit override should be a warning, got shape=%v msg=%q", shape, msg)
	}
	if !contains(msg, "adapt.go") {
		t.Errorf("warning must point at the body adapter: %s", msg)
	}
	// 方舟版本根 + 覆盖路径：无警告。
	if shape, _ := InspectChannelShape(VideoGeneration, DefaultBaseURL, "/custom/tasks"); shape != ShapeOK {
		t.Error("override on an ark channel must not warn")
	}
}

// 功能性质是展示标签，能力类型才是端点分流闸；两者错配时只提醒不阻断。
func TestInspectKindCapability(t *testing.T) {
	// 标签改成图片 / 视频生成，但能力类型还是 chat：必须点明「端点不会变、要改哪一列」。
	for _, tc := range []struct {
		kind string
		cap  Code
		want string
	}{
		{"image", Chat, "能力类型"},
		{"image", VideoGeneration, "能力类型"},
		{"video", Chat, "能力类型"},
		{"video", ImageGeneration, "能力类型"},
	} {
		msg := InspectKindCapability(tc.kind, tc.cap)
		if !contains(msg, tc.want) || !contains(msg, "功能性质") {
			t.Errorf("kind=%s cap=%s must warn: %q", tc.kind, tc.cap, msg)
		}
	}
	// 配套一致时静默。
	for _, tc := range []struct {
		kind string
		cap  Code
	}{
		{"image", ImageGeneration}, {"video", VideoGeneration},
		{"text", Chat}, {"vision", Chat}, {"other", Chat},
	} {
		if msg := InspectKindCapability(tc.kind, tc.cap); msg != "" {
			t.Errorf("kind=%s cap=%s should not warn: %q", tc.kind, tc.cap, msg)
		}
	}
	// 能力切了、标签没跟上：提醒同步展示标签，不能提到「调用地址会变」。
	for _, cap := range []Code{ImageGeneration, VideoGeneration} {
		msg := InspectKindCapability("text", cap)
		if !contains(msg, "功能性质") || contains(msg, "请把「能力类型」改成") {
			t.Errorf("cap=%s with stale kind should only ask for a label sync: %q", cap, msg)
		}
	}
	// 未知 / 空功能性质按默认文本处理，非 chat 能力同样提醒标签同步。
	if msg := InspectKindCapability("", ImageGeneration); !contains(msg, "功能性质") {
		t.Errorf("empty kind with image capability should warn: %q", msg)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
