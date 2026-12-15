package capability

import (
	"strings"
	"testing"
)

func TestCatalogIsConsistent(t *testing.T) {
	all := All()
	if len(all) != 3 {
		t.Fatalf("capability catalog must carry exactly 3 entries, got %d", len(all))
	}
	if all[0].Code != string(Chat) {
		t.Fatal("chat must be first: it is the default for all existing routes")
	}
	for _, info := range all {
		if !IsValid(info.Code) || info.Label == "" || info.Endpoint == "" || info.PathTemplate == "" ||
			info.ClientNote == "" || info.ProviderHint == "" {
			t.Errorf("incomplete capability info: %+v", info)
		}
		if info.Billing != "tokens" && info.Billing != "per_call" {
			t.Errorf("unknown billing mode: %+v", info)
		}
		if Lookup(info.Code).Code != info.Code {
			t.Errorf("Lookup(%q) drifted", info.Code)
		}
	}
	if Normalize("") != Chat || Normalize("nonsense") != Chat || Normalize(" chat ") != Chat {
		t.Fatal("Normalize must fall back to chat for empty / unknown / padded input")
	}
	if !IsValid(" video_generation ") || Normalize(" video_generation ") != VideoGeneration {
		t.Error("IsValid / Normalize must trim padded codes, same as the write-side validator")
	}
	// 调用方不能通过 All() 改全局顺序。
	all[0].Code = "broken"
	if All()[0].Code != string(Chat) {
		t.Fatal("All() must return a copy")
	}
}

func TestDefaultBaseURLIsAgentPlan(t *testing.T) {
	if DefaultBaseURL != "https://ark.cn-beijing.volces.com/api/plan/v3" {
		t.Fatal("default must be the Agent Plan dedicated base URL")
	}
	if PaygBaseURL != "https://ark.cn-beijing.volces.com/api/v3" {
		t.Fatal("pay-as-you-go base URL drifted")
	}
	hints := BaseURLHints()
	if len(hints) != 2 || hints[0]["url"] != DefaultBaseURL || hints[1]["url"] != PaygBaseURL {
		t.Fatalf("base URL hints must put Agent Plan first: %+v", hints)
	}
	// 两种通道共用同一套能力路径模板，切换只换 base_url 与 Key。
	for _, code := range []Code{ImageGeneration, VideoGeneration} {
		if PathTemplate(code, OpCreate) == "" {
			t.Fatalf("missing create path template for %s", code)
		}
		if strings.Contains(PathTemplate(code, OpCreate), "/api/") {
			t.Fatal("path templates must never carry a version root")
		}
	}
}

func TestPathTemplatesMatchArkDocs(t *testing.T) {
	cases := []struct {
		code Code
		op   Operation
		want string
	}{
		{Chat, OpCreate, "/chat/completions"},
		{ImageGeneration, OpCreate, "/images/generations"},
		{VideoGeneration, OpCreate, "/contents/generations/tasks"},
		{VideoGeneration, OpList, "/contents/generations/tasks"},
		{VideoGeneration, OpGet, "/contents/generations/tasks/{id}"},
		{VideoGeneration, OpDelete, "/contents/generations/tasks/{id}"},
		{ImageGeneration, OpGet, ""},
		{Chat, OpDelete, ""},
	}
	for _, tc := range cases {
		if got := PathTemplate(tc.code, tc.op); got != tc.want {
			t.Errorf("PathTemplate(%s,%s) = %q, want %q", tc.code, tc.op, got, tc.want)
		}
	}
	if ExternalPath(VideoGeneration, OpCreate) != "/v1/contents/generations/tasks" {
		t.Fatal("external video task path drifted")
	}
	if ExternalPath(ImageGeneration, OpCreate) != "/v1/images/generations" {
		t.Fatal("external image path drifted")
	}
}

func TestOnlyCreateIsBillable(t *testing.T) {
	for _, op := range []Operation{OpCreate, OpGet, OpDelete, OpList} {
		if Billable(Chat, op) {
			t.Errorf("chat must keep token billing, never per-call: %s", op)
		}
	}
	for _, code := range []Code{ImageGeneration, VideoGeneration} {
		if !Billable(code, OpCreate) {
			t.Errorf("%s create must be billable", code)
		}
		for _, op := range []Operation{OpGet, OpDelete, OpList} {
			if Billable(code, op) {
				t.Errorf("%s %s must never be billed again", code, op)
			}
		}
	}
}

func TestUpstreamURLUsesBaseURLAsPrefix(t *testing.T) {
	base := DefaultBaseURL
	got := UpstreamURL(base, string(ImageGeneration), OpCreate, "", "")
	want := "https://ark.cn-beijing.volces.com/api/plan/v3/images/generations"
	if got != want {
		t.Fatalf("image URL = %q, want %q", got, want)
	}
	// 换成按量端点只改 base_url，路径模板不动。
	got = UpstreamURL(PaygBaseURL, string(ImageGeneration), OpCreate, "", "")
	if got != "https://ark.cn-beijing.volces.com/api/v3/images/generations" {
		t.Fatalf("payg image URL = %q", got)
	}
	got = UpstreamURL(base+"/", string(VideoGeneration), OpCreate, "", "")
	if got != "https://ark.cn-beijing.volces.com/api/plan/v3/contents/generations/tasks" {
		t.Fatalf("video create URL = %q", got)
	}
	got = UpstreamURL(base, string(VideoGeneration), OpGet, "", "cgt-123")
	if got != "https://ark.cn-beijing.volces.com/api/plan/v3/contents/generations/tasks/cgt-123" {
		t.Fatalf("video query URL = %q", got)
	}
	// 运营覆盖路径时，查询 / 取消自动在覆盖路径后追加任务 ID。
	got = UpstreamURL(base, string(VideoGeneration), OpDelete, "/custom/tasks", "cgt-9")
	if got != "https://ark.cn-beijing.volces.com/api/plan/v3/custom/tasks/cgt-9" {
		t.Fatalf("overridden delete URL = %q", got)
	}
}

func TestValidateEndpointPathRejectsFullURL(t *testing.T) {
	for _, bad := range []string{
		"https://ark.cn-beijing.volces.com/api/plan/v3/images/generations",
		"api/plan/v3/images/generations",
		"/images/generations?size=2K",
		"/images/generations#x",
		strings.Repeat("/a", 110),
	} {
		if _, msg := ValidateEndpointPath(ImageGeneration, bad); msg == "" {
			t.Errorf("should reject %q", bad)
		}
	}
	if p, msg := ValidateEndpointPath(ImageGeneration, "  /images/generations  "); msg != "" || p != "/images/generations" {
		t.Errorf("valid relative path rejected: p=%q msg=%q", p, msg)
	}
	if p, msg := ValidateEndpointPath(ImageGeneration, "  "); msg != "" || p != "" {
		t.Errorf("empty override must mean built-in template: p=%q msg=%q", p, msg)
	}
}

func TestValidateCreditsPerCall(t *testing.T) {
	if msg := ValidateCreditsPerCall(Chat, -1); msg != "" {
		t.Error("chat ignores per-call credits entirely")
	}
	if msg := ValidateCreditsPerCall(ImageGeneration, 0); msg != "" {
		t.Error("0 means not configured yet and must be allowed to save")
	}
	if msg := ValidateCreditsPerCall(ImageGeneration, -1); msg == "" {
		t.Error("negative credits must be rejected")
	}
	if msg := ValidateCreditsPerCall(ImageGeneration, MaxCreditsPerCall+1); msg == "" {
		t.Error("credits above the cap must be rejected")
	}
}
