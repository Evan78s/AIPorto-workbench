package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aiporto/internal/auth"
	"aiporto/internal/capability"
	"aiporto/internal/routing"
)

func TestModelFromPriority(t *testing.T) {
	body := []byte(`{"model":"from-body"}`)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?model=from-query", nil)
	if got := modelFrom(r, body); got != "from-query" {
		t.Errorf("query model should win over body, got %q", got)
	}
	r.Header.Set(capabilityModelHeader, "from-header")
	if got := modelFrom(r, body); got != "from-header" {
		t.Errorf("header model should win, got %q", got)
	}
	r = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if got := modelFrom(r, body); got != "from-body" {
		t.Errorf("body model should be used when no override, got %q", got)
	}
	if got := modelFrom(r, nil); got != "" {
		t.Errorf("empty model must stay empty, got %q", got)
	}
}

// 视频任务轮询 / 取消仍可走原来的对话 URL：由控制头或 query 表达动作，
// 且这些动作绝不被判成 OpCreate（不会重复按次扣点）。
func TestTaskOperationOnOriginalURL(t *testing.T) {
	cases := []struct {
		name, target, header, action string
		wantOp                       capability.Operation
		wantID                       string
	}{
		{"plain create", "/v1/chat/completions", "", "", capability.OpCreate, ""},
		{"query task id", "/v1/chat/completions?task_id=cgt-1", "", "", capability.OpGet, "cgt-1"},
		{"header task id", "/v1/chat/completions", "cgt-2", "", capability.OpGet, "cgt-2"},
		{"cancel", "/v1/chat/completions?task_id=cgt-3", "", "delete", capability.OpDelete, "cgt-3"},
		{"list", "/v1/chat/completions?action=list", "", "", capability.OpList, ""},
		{"status", "/v1/chat/completions", "cgt-4", "status", capability.OpGet, "cgt-4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.target, nil)
			if tc.header != "" {
				r.Header.Set(capabilityTaskIDHeader, tc.header)
			}
			if tc.action != "" {
				r.Header.Set(capabilityTaskActionHeader, tc.action)
				if tc.target != "/v1/chat/completions?action=list" {
					// query 形式也走一遍，确保头与 query 等价。
					sep := "?"
					if strings.Contains(tc.target, "?") {
						sep = "&"
					}
					r2 := httptest.NewRequest(http.MethodPost, tc.target+sep+"action="+tc.action, nil)
					if tc.header != "" {
						r2.Header.Set(capabilityTaskIDHeader, tc.header)
					}
					op2, id2 := taskOperation(r2)
					if op2 != tc.wantOp || id2 != tc.wantID {
						t.Errorf("query action: got (%s,%q), want (%s,%q)", op2, id2, tc.wantOp, tc.wantID)
					}
				}
			}
			op, id := taskOperation(r)
			if op != tc.wantOp || id != tc.wantID {
				t.Errorf("got (%s,%q), want (%s,%q)", op, id, tc.wantOp, tc.wantID)
			}
			if op != capability.OpCreate && capability.Billable(capability.VideoGeneration, op) {
				t.Error("polling / cancel must never be billable")
			}
		})
	}
}

// 新控制头只在网关内消费，绝不透传给上游厂商。
func TestCapabilityControlHeadersAreNotForwarded(t *testing.T) {
	src := http.Header{}
	for k, v := range map[string]string{
		capabilityModelHeader:      "seedance",
		capabilityTaskIDHeader:     "cgt-1",
		capabilityTaskActionHeader: "delete",
		"X-Api-Key":                "sk-wb-client",
		"X-Trace":                  "keep-me",
	} {
		src.Set(k, v)
	}
	dst := http.Header{}
	copyRequestHeaders(dst, src)
	for _, k := range []string{capabilityModelHeader, capabilityTaskIDHeader, capabilityTaskActionHeader, "X-Api-Key"} {
		if dst.Get(k) != "" {
			t.Errorf("%s must never reach the upstream", k)
		}
	}
	if dst.Get("X-Trace") != "keep-me" {
		t.Error("ordinary client headers must still be forwarded")
	}
}

// chat 能力的模型必须原样回到对话链路：分派器不接管，不给热路径加查询。
func TestDispatchLeavesChatModelsAlone(t *testing.T) {
	h := &Handler{router: routing.New(nil, nil, time.Minute, 1, 1, false)}
	body := []byte(`{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	rec := httptest.NewRecorder()
	if h.dispatchCapability(rec, r, auth.Identity{TenantID: "t"}, body, capability.StyleOpenAI) {
		t.Fatal("chat model must not be dispatched to the capability chain")
	}
	if rec.Code != http.StatusOK {
		t.Errorf("dispatcher must not write a response for chat models, got %d", rec.Code)
	}
}
