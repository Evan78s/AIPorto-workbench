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

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
