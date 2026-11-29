package consoleapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// channels.go —— CC Switch 风格的统一通道配置。
//
// 一个「通道」= 一个用户可见的模型别名 + 一个上游地址 + 一把 Key + 一个上游模型名。
// 后台只暴露这一层；底层仍复用 upstream_providers / upstream_keys / routing_rules，
// 所以已有数据无需迁移，高级接口也继续保留供脚本和排障使用。
//
// 关键规则：同一别名（alias）下同时只有一个通道生效，切换时自动关掉其他通道。

var errDuplicateName = errors.New("名称已存在")

type channelView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Alias    string `json:"alias"`
	BaseURL  string `json:"base_url"`
	Protocol string `json:"protocol"`
	Model    string `json:"model"`
	KeyHint  string `json:"key_hint"`
	Enabled  bool   `json:"enabled"`
	Priority int    `json:"priority"`
}

type channelReq struct {
	Name     string `json:"name"`
	Alias    string `json:"alias"`
	BaseURL  string `json:"base_url"`
	Protocol string `json:"protocol"`
	APIKey   string `json:"api_key"`
	Model    string `json:"model"`
	Priority int    `json:"priority"`
	Enabled  bool   `json:"enabled"`
}

func normalizeChannelReq(req *channelReq) string {
	req.Name = strings.TrimSpace(req.Name)
	req.Alias = strings.TrimSpace(req.Alias)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.Protocol = strings.TrimSpace(req.Protocol)
	req.APIKey = strings.TrimSpace(req.APIKey)
	req.Model = strings.TrimSpace(req.Model)
	if req.Name == "" || req.Alias == "" || req.BaseURL == "" {
		return "名称、模型别名和 Base URL 都不能为空"
	}
	if req.Protocol == "" {
		// 火山方舟 /api/v3 不需要再拼 /v1。
		if strings.Contains(req.BaseURL, "/api/v3") {
			req.Protocol = "openai_compatible_no_v1"
		} else {
			req.Protocol = "openai_compatible"
		}
	}
	if req.Protocol != "openai_compatible" && req.Protocol != "openai_compatible_no_v1" {
		return "协议只支持 openai_compatible 或 openai_compatible_no_v1"
	}
	if req.Model == "" {
		req.Model = req.Alias
	}
	if req.Priority == 0 {
		req.Priority = 100
	}
	return ""
}

func (a *API) listChannels(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pg.Query(r.Context(), `
		SELECT rr.id::text, p.code, rr.model_alias, p.base_url, p.protocol,
		       rr.model, COALESCE(k.key_hint,''), rr.enabled, rr.priority
		FROM routing_rules rr
		JOIN upstream_providers p ON p.id = rr.provider_id AND p.status = 'active'
		LEFT JOIN LATERAL (
		    SELECT k.key_hint FROM upstream_keys k
		    WHERE k.provider_id = p.id AND k.status = 'active'
		      AND (k.tenant_id IS NULL OR k.tenant_id = rr.tenant_id)
		    ORDER BY k.priority, k.id LIMIT 1
		) k ON true
		ORDER BY rr.model_alias, rr.priority`)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer rows.Close()
	out := []channelView{}
	for rows.Next() {
		var c channelView
		if err := rows.Scan(&c.ID, &c.Name, &c.Alias, &c.BaseURL, &c.Protocol,
			&c.Model, &c.KeyHint, &c.Enabled, &c.Priority); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		out = append(out, c)
	}
	writeJSON(w, 200, out)
}

func (a *API) createChannel(w http.ResponseWriter, r *http.Request) {
	var req channelReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if msg := normalizeChannelReq(&req); msg != "" {
		writeJSON(w, 400, map[string]string{"error": msg})
		return
	}
	if req.APIKey == "" {
		writeJSON(w, 400, map[string]string{"error": "请填写 API Key"})
		return
	}
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)

	providerID, err := insertChannelProvider(ctx, tx, req)
	if err != nil {
		if errors.Is(err, errDuplicateName) {
			writeJSON(w, 409, map[string]string{"error": "名称已存在"})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := insertChannelKey(ctx, tx, a.masterKey, providerID, nil, req.APIKey, "通道密钥"); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	routeID := util.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO routing_rules(id, model_alias, provider_id, model, priority, enabled)
		VALUES($1,$2,$3,$4,$5,$6)`,
		routeID, req.Alias, providerID, req.Model, req.Priority, req.Enabled); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if req.Enabled {
		if _, err := tx.Exec(ctx, `
			UPDATE routing_rules SET enabled=false WHERE model_alias=$1 AND id<>$2`, req.Alias, routeID); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]string{"id": routeID, "status": "created"})
}

func (a *API) updateChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req channelReq
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid json"})
		return
	}
	if msg := normalizeChannelReq(&req); msg != "" {
		writeJSON(w, 400, map[string]string{"error": msg})
		return
	}
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var providerID string
	if err := tx.QueryRow(ctx, `SELECT provider_id::text FROM routing_rules WHERE id=$1`, id).Scan(&providerID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	var existingCode string
	if err := tx.QueryRow(ctx, `SELECT code FROM upstream_providers WHERE id=$1`, providerID).Scan(&existingCode); err != nil {
		writeJSON(w, 404, map[string]string{"error": "provider not found"})
		return
	}
	if existingCode != req.Name {
		var dup string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM upstream_providers WHERE code=$1 AND id<>$2`, req.Name, providerID).Scan(&dup); err == nil {
			writeJSON(w, 409, map[string]string{"error": "名称已存在"})
			return
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE upstream_providers SET code=$1, base_url=$2, protocol=$3, status='active' WHERE id=$4`,
		req.Name, req.BaseURL, req.Protocol, providerID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE routing_rules SET model_alias=$1, model=$2, priority=$3, enabled=$4 WHERE id=$5`,
		req.Alias, req.Model, req.Priority, req.Enabled, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if req.APIKey != "" {
		if _, err := tx.Exec(ctx, `UPDATE upstream_keys SET status='archived' WHERE provider_id=$1`, providerID); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if _, err := insertChannelKey(ctx, tx, a.masterKey, providerID, nil, req.APIKey, "通道密钥"); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if req.Enabled {
		if _, err := tx.Exec(ctx, `
			UPDATE routing_rules SET enabled=false WHERE model_alias=$1 AND id<>$2`, req.Alias, id); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "updated"})
}

func (a *API) activateChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var alias string
	if err := tx.QueryRow(ctx, `SELECT model_alias FROM routing_rules WHERE id=$1`, id).Scan(&alias); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE routing_rules SET enabled=false WHERE model_alias=$1`, alias); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE routing_rules SET enabled=true WHERE id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "activated"})
}

func (a *API) deleteChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var providerID string
	if err := tx.QueryRow(ctx, `SELECT provider_id::text FROM routing_rules WHERE id=$1`, id).Scan(&providerID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE routing_rules SET enabled=false WHERE id=$1`, id); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_keys SET status='archived' WHERE provider_id=$1`, providerID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE upstream_providers SET status='archived' WHERE id=$1`, providerID); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "deleted"})
}

func (a *API) channelModels(w http.ResponseWriter, r *http.Request) {
	var providerID string
	if err := a.pg.QueryRow(r.Context(), `
		SELECT provider_id::text FROM routing_rules WHERE id=$1`, chi.URLParam(r, "id")).
		Scan(&providerID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "channel not found"})
		return
	}
	a.modelsForProvider(w, r.Context(), providerID)
}

func insertChannelProvider(ctx context.Context, tx pgx.Tx, req channelReq) (string, error) {
	id := util.NewID()
	_, err := tx.Exec(ctx, `
		INSERT INTO upstream_providers(id, code, base_url, protocol, status)
		VALUES($1,$2,$3,$4,'active')`, id, req.Name, req.BaseURL, req.Protocol)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			return "", errDuplicateName
		}
		return "", err
	}
	return id, nil
}

func insertChannelKey(ctx context.Context, tx pgx.Tx, masterKey []byte, providerID string, tenantID any, plain, name string) (string, error) {
	enc, err := util.EncryptKey(masterKey, []byte(plain))
	if err != nil {
		return "", err
	}
	id := util.NewID()
	_, err = tx.Exec(ctx, `
		INSERT INTO upstream_keys(id, provider_id, tenant_id, name, encrypted_key, key_hint, priority, weight, status)
		VALUES($1,$2,$3,$4,$5,$6,100,1,'active')`,
		id, providerID, tenantID, name, enc, util.KeyHint(plain))
	if err != nil {
		return "", err
	}
	return id, nil
}
