package routing

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"aiporto/internal/autostrategy"
	"aiporto/internal/modality"
)

func TestDetectModalities(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"plain text chat", `{"model":"auto","messages":[{"role":"user","content":"你好"}]}`, []string{"text"}},
		{"openai image_url block", `{"messages":[{"content":[{"type":"text","text":"这是什么"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAA"}}]}]}`, []string{"text", "image"}},
		{"anthropic image block", `{"messages":[{"content":[{"type":"image","source":{"type":"base64","data":"AAA"}},{"type":"text","text":"描述一下"}]}]}`, []string{"text", "image"}},
		{"input_image block", `{"messages":[{"content":[{"type":"input_image","image_url":"https://x/y.png"}]}]}`, []string{"image"}},
		{"block without type", `{"messages":[{"content":[{"image_url":{"url":"https://x/y.png"}}]}]}`, []string{"image"}},
		{"input_audio block", `{"messages":[{"content":[{"type":"text","text":"转写"},{"type":"input_audio","input_audio":{"data":"AAA"}}]}]}`, []string{"text", "audio"}},
		{"video_url block", `{"messages":[{"content":[{"type":"video_url","video_url":{"url":"https://x/y.mp4"}}]}]}`, []string{"video"}},
		{"full multimodal", `{"messages":[{"content":[{"type":"text"},{"type":"image"},{"type":"audio"},{"type":"video"}]}]}`, []string{"text", "image", "audio", "video"}},
		{"unknown block stays text", `{"messages":[{"content":[{"type":"document","text":"x"}]}]}`, []string{"text"}},
		{"malformed body stays text", `not json`, []string{"text"}},
		{"empty messages stays text", `{"messages":[]}`, []string{"text"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectModalities([]byte(tc.body), ""); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DetectModalities() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectModalitiesExplicitOverride(t *testing.T) {
	body := []byte(`{"messages":[{"content":"hi"}]}`)
	cases := []struct {
		explicit string
		want     []string
	}{
		{"text,image", []string{"text", "image"}},
		{"  video , audio ", []string{"audio", "video"}},
		{"vision", []string{"image"}},
		{"not-a-kind", []string{"text"}},
		{"vision,bogus", []string{"image"}},
	}
	for _, tc := range cases {
		if got := DetectModalities(body, tc.explicit); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("explicit %q = %v, want %v", tc.explicit, got, tc.want)
		}
	}
}

func TestSupportedModalities(t *testing.T) {
	for _, m := range []string{"text", "image"} {
		if !SupportedModality(m) {
			t.Fatalf("%q should be supported", m)
		}
	}
	for _, m := range []string{"audio", "video", "", "bogus"} {
		if SupportedModality(m) {
			t.Fatalf("%q must not be supported before endpoint adaptation", m)
		}
	}
	if got := SupportedModalities(); !reflect.DeepEqual(got, []string{"text", "image"}) {
		t.Fatalf("SupportedModalities() = %v", got)
	}
}

// 补端点时只需登记一处能力，放行清单自动跟进；候选层完全不用改。
func TestEnableModalitiesExtensible(t *testing.T) {
	if SupportedModality("video") {
		t.Fatal("video must not be supported before its endpoint exists")
	}
	EnableModalities(modality.Video)
	t.Cleanup(func() {
		autoModalitiesMu.Lock()
		delete(autoSupportedModalities, string(modality.Video))
		autoModalitiesMu.Unlock()
	})
	if !SupportedModality("video") {
		t.Fatal("video should be supported right after EnableModalities")
	}
	found := false
	for _, m := range SupportedModalities() {
		if m == string(modality.Video) {
			found = true
		}
	}
	if !found {
		t.Fatalf("SupportedModalities must include the newly enabled modality: %v", SupportedModalities())
	}
	EnableModalities(modality.Code("bogus"))
	if SupportedModality("bogus") {
		t.Fatal("unknown modality must never be enabled")
	}
}

func TestPickAutoCandidates(t *testing.T) {
	routes := map[string][]route{
		"cheap-text":   {{model: "m-cheap", multiplier: 10, inputMultiplier: 1.8}},
		"expensive":    {{model: "m-expensive", multiplier: 40, inputMultiplier: 24.3}},
		"vision-model": {{model: "m-vision", multiplier: 8, inputMultiplier: 3.6}, {model: "m-vision-alt", multiplier: 30, inputMultiplier: 9}},
		"auto":         {{model: "m-manual", multiplier: 1, inputMultiplier: 0.1}},
		"no-keys":      {},
	}
	mods := map[string][]string{
		"cheap-text": {"text"}, "expensive": {"text"}, "vision-model": {"text", "image"},
	}
	got := pickAutoCandidates(routes, mods, nil, autostrategy.QualityCost)
	if len(got) != 3 {
		t.Fatalf("want 3 candidates, got %+v", got)
	}
	if got[0].Alias != "cheap-text" || got[0].Cost != 1.8 {
		t.Fatalf("cheapest must be first, got %+v", got[0])
	}
	if !reflect.DeepEqual(got[0].Capabilities, []string{"text"}) {
		t.Fatalf("default capabilities must be {text}, got %v", got[0].Capabilities)
	}
	for _, c := range got {
		if c.Alias == "auto" {
			t.Fatal("operator-defined auto route must never be a candidate")
		}
	}
}

// 用户口径：现在没有多模态/视频模型，但后面后台会增加，auto 必须自动把新模型算入队列。
// pickAutoCandidates 完全数据驱动（routesFor 缓存 + input_modalities），
// 没有任何模型名或类型白名单，这个性质必须用测试锁死。
func TestPickAutoCandidatesFutureModalities(t *testing.T) {
	routes := map[string][]route{
		"chat-a":      {{model: "m-chat", inputMultiplier: 2}},
		"vision-a":    {{model: "m-vision", inputMultiplier: 4}},
		"full-cheap":  {{model: "m-full-1", inputMultiplier: 30}},
		"full-pricey": {{model: "m-full-2", inputMultiplier: 60}},
	}
	mods := map[string][]string{
		"chat-a":      {"text"},
		"vision-a":    {"text", "image"},
		"full-cheap":  {"text", "image", "audio", "video"},
		"full-pricey": {"text", "image", "audio", "video"},
	}
	got := pickAutoCandidates(routes, mods, nil, autostrategy.Default)
	if len(got) != 4 {
		t.Fatalf("new models must appear automatically, got %+v", got)
	}
	for _, c := range got {
		if c.Alias == "full-cheap" && !reflect.DeepEqual(c.Capabilities, []string{"text", "image", "audio", "video"}) {
			t.Fatalf("full multimodal capabilities lost: %v", c.Capabilities)
		}
	}
	if len(pickAutoCandidates(nil, nil, nil, autostrategy.Default)) != 0 {
		t.Fatal("empty routes must produce an empty pool")
	}
}

func TestAutoAliasCoverage(t *testing.T) {
	r := New(nil, nil, time.Minute, 25.5, 10, true)
	r.cache["tenant-1"] = cacheEntry{
		at:     time.Now(),
		routes: map[string][]route{},
		auto: []AutoCandidate{
			{Alias: "text-only", Cost: 1.8, Capabilities: []string{"text"}},
			{Alias: "with-image", Cost: 3.6, Capabilities: []string{"text", "image"}},
			{Alias: "full", Cost: 30, Capabilities: []string{"text", "image", "audio", "video"}},
		},
	}
	cases := []struct {
		required []string
		want     string
	}{
		{[]string{"text"}, "text-only"},
		{[]string{"text", "image"}, "with-image"},
		{[]string{"image"}, "with-image"},
	}
	for _, tc := range cases {
		got, err := r.AutoAlias(context.Background(), "tenant-1", tc.required)
		if err != nil || got != tc.want {
			t.Fatalf("AutoAlias(%v) = %q / %v, want %q", tc.required, got, err, tc.want)
		}
	}
	if _, err := r.AutoAlias(context.Background(), "tenant-1", []string{"audio"}); !errors.Is(err, ErrAutoUnsupportedModality) {
		t.Fatalf("audio should be rejected, got %v", err)
	}
	r.cache["tenant-1"] = cacheEntry{
		at: time.Now(), routes: map[string][]route{AutoAliasName: {{model: "manual"}}},
	}
	if _, err := r.AutoAlias(context.Background(), "tenant-1", []string{"text"}); !errors.Is(err, ErrAutoOff) {
		t.Fatalf("explicit auto route should turn off smart routing, got %v", err)
	}
}

// 后台选 A 时快而贵的模型应当胜出，选 B 时便宜而慢的模型应当胜出；
// 效果分相同，只有第二维度（速度 / 省钱）改变排序。评分由定时拨测实测得来。
func TestRankAutoPoolStrategySwitch(t *testing.T) {
	inputs := []PoolInput{
		{Alias: "cheap-slow", Cost: 1.8, Capabilities: []string{"text"}, Probe: ProbeScore{Quality: 95, LatencyMS: 900, Samples: 6}},
		{Alias: "fast-pricey", Cost: 24.3, Capabilities: []string{"text"}, Probe: ProbeScore{Quality: 95, LatencyMS: 120, Samples: 6}},
		{Alias: "no-sample", Cost: 9, Capabilities: []string{"text"}},
	}
	a := RankAutoPool(inputs, autostrategy.QualitySpeed)
	if a[0].Alias != "fast-pricey" {
		t.Fatalf("A(效果+速度) must pick the faster model, got %+v", a)
	}
	b := RankAutoPool(inputs, autostrategy.QualityCost)
	if b[0].Alias != "cheap-slow" {
		t.Fatalf("B(效果+费用) must pick the cheaper model, got %+v", b)
	}
	for _, pool := range [][]AutoCandidate{a, b} {
		for _, c := range pool {
			if c.Alias == "no-sample" && (c.Quality != autostrategy.NeutralScore || c.Speed != autostrategy.NeutralScore) {
				t.Fatalf("unprobed model must get neutral scores, got %+v", c)
			}
		}
	}
	// 打分口径与 internal/autostrategy 完全一致，不能各写一份。
	for _, c := range a {
		if c.Score != autostrategy.Score(autostrategy.QualitySpeed, c.Quality, c.Speed, c.Thrift) {
			t.Errorf("candidate %s score drifted from autostrategy.Score", c.Alias)
		}
	}
}

// 拨测还没跑过（或后台关掉拨测）时，所有候选都是中性分：
// 两种策略都退化为「点数倍率升序」，与旧版 auto 行为一致，不改变上线前表现。
func TestRankAutoPoolNoSamplesKeepsCheapestFirst(t *testing.T) {
	inputs := []PoolInput{
		{Alias: "expensive", Cost: 24.3, Capabilities: []string{"text"}},
		{Alias: "cheap", Cost: 1.8, Capabilities: []string{"text"}},
		{Alias: "middle", Cost: 9, Capabilities: []string{"text", "image"}},
	}
	for _, strategy := range []autostrategy.Code{autostrategy.QualitySpeed, autostrategy.QualityCost} {
		got := RankAutoPool(inputs, strategy)
		if got[0].Alias != "cheap" || got[1].Alias != "middle" || got[2].Alias != "expensive" {
			t.Fatalf("strategy %s without probe samples must stay cheapest-first, got %+v", strategy, got)
		}
	}
	if len(RankAutoPool(nil, autostrategy.Default)) != 0 {
		t.Fatal("empty input must produce an empty pool")
	}
}

// 覆盖匹配仍然优先于打分：总分最高的模型如果不支持所需模态，绝不能被选中。
func TestAutoAliasUsesStrategyRankedPool(t *testing.T) {
	r := New(nil, nil, time.Minute, 25.5, 10, true)
	r.cache["t"] = cacheEntry{at: time.Now(), routes: map[string][]route{}, auto: []AutoCandidate{
		{Alias: "cheap-text", Cost: 1.8, Score: 90, Capabilities: []string{"text"}},
		{Alias: "vision", Cost: 9, Score: 70, Capabilities: []string{"text", "image"}},
	}}
	got, err := r.AutoAlias(context.Background(), "t", []string{"text", "image"})
	if err != nil || got != "vision" {
		t.Fatalf("coverage must win over score: got %q / %v", got, err)
	}
	if _, err := r.AutoAlias(context.Background(), "t", []string{"text", "image", "audio", "video"}); !errors.Is(err, ErrAutoUnsupportedModality) {
		t.Fatalf("unsupported endpoint modality must still be rejected, got %v", err)
	}
}

// 效果长期不达标的通道，即使极快或极便宜，也不能排在健康通道前面；
// 但仍留在池里，覆盖匹配找不到别的模型时还能兜底，绝不被打分剔除。
func TestRankAutoPoolHealthGate(t *testing.T) {
	inputs := []PoolInput{
		{Alias: "flaky-fast", Cost: 1, Capabilities: []string{"text"}, Probe: ProbeScore{Quality: 10, LatencyMS: 50, Samples: 10}},
		{Alias: "healthy", Cost: 20, Capabilities: []string{"text"}, Probe: ProbeScore{Quality: 95, LatencyMS: 500, Samples: 10}},
	}
	for _, strategy := range []autostrategy.Code{autostrategy.QualitySpeed, autostrategy.QualityCost} {
		got := RankAutoPool(inputs, strategy)
		if got[0].Alias != "healthy" || got[1].Alias != "flaky-fast" || got[1].Usable {
			t.Fatalf("strategy %s: unhealthy channel outranked a healthy one: %+v", strategy, got)
		}
	}
	r := New(nil, nil, time.Minute, 25.5, 10, true)
	r.cache["t"] = cacheEntry{at: time.Now(), routes: map[string][]route{},
		auto: RankAutoPool([]PoolInput{{Alias: "flaky", Cost: 1, Capabilities: []string{"text"},
			Probe: ProbeScore{Quality: 10, LatencyMS: 50, Samples: 10}}}, autostrategy.Default)}
	got, err := r.AutoAlias(context.Background(), "t", []string{"text"})
	if err != nil || got != "flaky" {
		t.Fatalf("unhealthy channel must stay a fallback candidate: %q / %v", got, err)
	}
}
