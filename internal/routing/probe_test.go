package routing

import (
	"strings"
	"testing"

	"aiporto/internal/autostrategy"
)

func TestNormalizeProbeInterval(t *testing.T) {
	cases := map[int]int{
		0:    autostrategy.DefaultProbeIntervalSeconds,
		59:   autostrategy.DefaultProbeIntervalSeconds,
		60:   60,
		300:  300,
		3600: 3600,
		3601: autostrategy.DefaultProbeIntervalSeconds,
	}
	for in, want := range cases {
		if got := NormalizeProbeInterval(in); got != want {
			t.Errorf("NormalizeProbeInterval(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestProbeResponseText(t *testing.T) {
	openAI := []byte(`{"choices":[{"message":{"content":" PONG "}}]}`)
	if got := probeResponseText(openAI, false); got != " PONG " {
		t.Fatalf("openai content = %q", got)
	}
	anthropic := []byte(`{"content":[{"type":"text","text":"PO"},{"type":"text","text":"NG"}]}`)
	if got := probeResponseText(anthropic, true); got != "PO NG" {
		t.Fatalf("anthropic content = %q", got)
	}
	if got := probeResponseText([]byte(`not json`), false); got != "" {
		t.Fatalf("malformed response must be empty, got %q", got)
	}
}

func TestProbeSQLDoesNotTouchBilling(t *testing.T) {
	// 拨测只写 route_probe_results；绝不能碰用量、账本与额度。
	for _, forbidden := range []string{"usage_logs", "billing_ledger", "model_pricing", "UPDATE routing_rules"} {
		if strings.Contains(probeUpsertSQL, forbidden) || strings.Contains(probeTargetsSQL, forbidden) {
			t.Errorf("probe SQL must not touch %s", forbidden)
		}
	}
	if !strings.Contains(probeUpsertSQL, "ON CONFLICT (route_id)") {
		t.Error("probe results must be idempotent per route")
	}
	if !strings.Contains(autoProbeScoresSQL, "route_probe_results") {
		t.Error("scoring must read the probe results table")
	}
}
