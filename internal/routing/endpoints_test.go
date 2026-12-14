package routing

import (
	"strings"
	"testing"
)

// 能力闸：chat 计费热路径、拨测目标、拨测评分、auto 候选池都只认 capability='chat'。
// 这条断言锁死「生图 / 生视频路由不进 chat 链路、不被拨测误判、不参与 auto」。
func TestCapabilityGateIsChatOnly(t *testing.T) {
	for label, sql := range map[string]string{
		"routesSQL":          routesSQL,
		"probeTargetsSQL":    probeTargetsSQL,
		"autoProbeScoresSQL": autoProbeScoresSQL,
	} {
		if !strings.Contains(sql, "capability = 'chat'") {
			t.Errorf("%s must filter capability = 'chat'", label)
		}
	}
	// 只加 WHERE 条件，不改列数与 Scan 顺序。
	if strings.Count(routesSQL, "SELECT r.model_alias, r.priority,") != 1 {
		t.Error("routesSQL SELECT list must stay untouched")
	}
	if !strings.Contains(routesSQL, "LEFT JOIN model_pricing mp ON mp.model = r.model") {
		t.Error("chat billing must still join model_pricing by real model name")
	}
}

// 能力端点解析必须与对话计费解耦：按 capability 过滤、不 JOIN model_pricing、
// 且只带出能力端点需要的列（含 endpoint_path / credits_per_call）。
func TestCapabilityRoutesSQLShape(t *testing.T) {
	if !strings.Contains(capabilityRoutesSQL, "rr.capability = $2::text") {
		t.Error("capabilityRoutesSQL must filter by capability")
	}
	if !strings.Contains(capabilityRoutesSQL, "COALESCE(rr.endpoint_path, '')") ||
		!strings.Contains(capabilityRoutesSQL, "rr.credits_per_call") {
		t.Error("capabilityRoutesSQL must carry endpoint_path and credits_per_call")
	}
	if strings.Contains(capabilityRoutesSQL, "model_pricing") {
		t.Error("capability endpoints must never join the token pricing table")
	}
	if strings.Contains(capabilityRoutesSQL, "usage_logs") || strings.Contains(strings.ToLower(capabilityRoutesSQL), "insert into") {
		t.Error("capability routes query must be read-only")
	}
	if !strings.Contains(capabilityRoutesSQL, "(rr.tenant_id IS NULL OR rr.tenant_id = $1)") {
		t.Error("tenant scoping must match the chat routing rules")
	}
}

func TestCapabilityModelsSQLExcludesChat(t *testing.T) {
	if !strings.Contains(capabilityModelsSQL, "rr.capability <> 'chat'") {
		t.Error("capability model listing must only cover non-chat capabilities")
	}
	if !strings.Contains(capabilityModelsSQL, "COALESCE(rr.model_kind, 'text')") {
		t.Error("capability models must still carry their user-facing kind")
	}
	if strings.Contains(capabilityModelsSQL, "model_pricing") {
		t.Error("capability model listing must not touch token pricing")
	}
}
