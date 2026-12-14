package routing

import (
	"context"
	"strings"
	"testing"
	"time"

	"aiporto/internal/capability"
)

// 别名 → 能力索引必须覆盖全部启用路由（不限 chat），且与 AvailableModels 同过滤口径，
// 只读、不碰 token 价格表。分派器靠它判断「该模型切到哪个上游 URL」。
func TestCapabilityIndexSQLShape(t *testing.T) {
	sql := capabilityIndexSQL
	for _, want := range []string{
		"SELECT DISTINCT ON (rr.model_alias)",
		"COALESCE(rr.capability, 'chat')",
		"(rr.tenant_id IS NULL OR rr.tenant_id = $1)",
		"p.status = 'active'",
		"k.status = 'active'",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("capabilityIndexSQL missing %q", want)
		}
	}
	if strings.Contains(sql, "capability <> 'chat'") || strings.Contains(sql, "capability = 'chat'") {
		t.Error("the index must cover chat routes too, so unknown/chat models fall back cleanly")
	}
	if strings.Contains(sql, "model_pricing") || strings.Contains(sql, "usage_logs") ||
		strings.Contains(strings.ToLower(sql), "insert into") {
		t.Error("capability index must be read-only and independent of token billing")
	}
}

// CapabilityOf 走 routesFor 的 TTL 缓存：命中时 O(1) 判断，未知 / 降级一律 chat，
// 绝不因为附带能力信息改变存量对话链路。
func TestCapabilityOfUsesCacheAndFallsBackToChat(t *testing.T) {
	r := &Router{ttl: time.Minute, cache: map[string]cacheEntry{
		"tenant-1": {
			at: time.Now(),
			capabilities: map[string]capability.Code{
				"seedream": capability.ImageGeneration,
				"seedance": capability.VideoGeneration,
				"gpt":      capability.Chat,
			},
		},
	}}
	ctx := context.Background()
	cases := map[string]capability.Code{
		"seedream": capability.ImageGeneration,
		"seedance": capability.VideoGeneration,
		"gpt":      capability.Chat,
		"unknown":  capability.Chat,
		"":         capability.Chat,
	}
	for alias, want := range cases {
		if got := r.CapabilityOf(ctx, "tenant-1", alias); got != want {
			t.Errorf("CapabilityOf(%q) = %s, want %s", alias, got, want)
		}
	}
	// 无缓存、无连接池时不能 panic，必须收敛成 chat。
	empty := &Router{ttl: time.Minute, cache: map[string]cacheEntry{}}
	if got := empty.CapabilityOf(ctx, "tenant-2", "seedream"); got != capability.Chat {
		t.Errorf("degraded router must fall back to chat, got %s", got)
	}
}
