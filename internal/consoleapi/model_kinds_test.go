package consoleapi

import (
	"reflect"
	"testing"
)

// 功能性质代码必须走白名单：留空按默认 text，非法代码报错而不是静默落库。
// 这是用户端「可用模型」标签的数据入口，脏代码会被 Normalize 悄悄显示成文本对话，
// 运营却以为自己配的是图片生成，因此写入侧必须拦住。
func TestNormalizeRouteKind(t *testing.T) {
	cases := []struct {
		in       string
		wantCode string
		wantErr  bool
	}{
		{"", "text", false},
		{"  ", "text", false},
		{"text", "text", false},
		{" image ", "image", false},
		{"video", "video", false},
		{"IMAGE", "", true},
		{"text-generation", "", true},
	}
	for _, c := range cases {
		code, errMsg := normalizeRouteKind(c.in)
		if (errMsg != "") != c.wantErr {
			t.Errorf("normalizeRouteKind(%q) errMsg=%q, wantErr=%v", c.in, errMsg, c.wantErr)
		}
		if code != c.wantCode {
			t.Errorf("normalizeRouteKind(%q) code=%q, want %q", c.in, code, c.wantCode)
		}
	}
}

// 输入模态集合同样必须走白名单：非法代码会让 auto 的覆盖匹配读到脏能力集合。
func TestNormalizeRouteModalities(t *testing.T) {
	cases := []struct {
		in      []string
		want    []string
		wantErr bool
	}{
		{nil, []string{"text"}, false},
		{[]string{}, []string{"text"}, false},
		{[]string{"text", "image"}, []string{"text", "image"}, false},
		{[]string{"video", "text", "image", "video"}, []string{"text", "image", "video"}, false},
		{[]string{"bogus"}, nil, true},
		{[]string{"text", "IMAGE"}, nil, true},
	}
	for _, c := range cases {
		got, errMsg := normalizeRouteModalities(c.in)
		if (errMsg != "") != c.wantErr {
			t.Errorf("normalizeRouteModalities(%v) errMsg=%q, wantErr=%v", c.in, errMsg, c.wantErr)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("normalizeRouteModalities(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}
