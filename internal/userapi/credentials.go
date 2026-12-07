package userapi

import (
	"errors"
	"net/http"
	"strings"

	"aiporto/internal/util"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// takeCredentials 用户领取一次性明文凭据：解密后立刻清空字段。重复领取返回 409。
// 保留按订单号领取的接口以兼容存量订单；新的「API Key」全局页统一走下方
// claimKey / claimableCredentials，不需要用户知道是哪一笔订单。
func (a *API) takeCredentials(w http.ResponseWriter, r *http.Request) {
	no := chi.URLParam(r, "id")
	ctx := r.Context()

	// 事务内锁定，防止并发重复领取。
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var blob []byte
	var status string
	err = tx.QueryRow(ctx, `
		SELECT pending_credentials, status FROM orders
		WHERE order_no=$1 AND user_id=$2 FOR UPDATE`, no, userIDFrom(r)).Scan(&blob, &status)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "order not found"})
		return
	}
	if status != "paid" {
		writeJSON(w, 409, map[string]string{"error": "order is not paid"})
		return
	}
	if len(blob) == 0 {
		writeJSON(w, 409, map[string]string{"error": "credentials already taken or not generated"})
		return
	}
	plain, err := util.DecryptKey(a.masterKey, blob)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "decrypt credentials failed"})
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE orders SET pending_credentials=NULL, credentials_taken_at=now() WHERE order_no=$1`, no); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	parts := map[string]string{}
	for _, line := range strings.Split(string(plain), "\n") {
		kv := strings.SplitN(line, "=", 2)
		if len(kv) == 2 {
			parts[kv[0]] = kv[1]
		}
	}
	// 客户使用 www 用户中心登录态查看用量与账单；历史加密凭据里可能还带有
	// CONSOLE_TOKEN 行（运营侧遗留控制台已下线），这里只返回 API Key。
	writeJSON(w, 200, map[string]any{
		"api_key_plaintext": parts["API_KEY"],
		"note":              "API Key 明文只显示这一次，请立即保存到安全的地方",
	})
}

// claimableCredentials 给「API Key」全局页判断是否有待领取的一次性明文。
func (a *API) claimableCredentials(w http.ResponseWriter, r *http.Request) {
	var count int
	err := a.pg.QueryRow(r.Context(), `
		SELECT COUNT(*)::int FROM orders
		WHERE user_id=$1 AND status='paid' AND pending_credentials IS NOT NULL
		  AND length(pending_credentials) > 0`, userIDFrom(r)).Scan(&count)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"claimable": count > 0, "count": count})
}

// claimKey 让用户在「API Key」页领取一次性明文，无需知道订单号。
// 单 Key 口径下正常只有一笔待领取；历史存量的多余凭据由存量合并脚本清空。
func (a *API) claimKey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tx, err := a.pg.Begin(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback(ctx)
	var no string
	var blob []byte
	err = tx.QueryRow(ctx, `
		SELECT order_no, pending_credentials FROM orders
		WHERE user_id=$1 AND status='paid' AND pending_credentials IS NOT NULL
		  AND length(pending_credentials) > 0
		ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, userIDFrom(r)).Scan(&no, &blob)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, 409, map[string]string{"error": "暂无可领取的 API Key 明文；如需新 Key 请在本页轮换"})
			return
		}
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	plain, err := util.DecryptKey(a.masterKey, blob)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "decrypt credentials failed"})
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE orders SET pending_credentials=NULL, credentials_taken_at=now() WHERE order_no=$1`, no); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	parts := map[string]string{}
	for _, line := range strings.Split(string(plain), "\n") {
		kv := strings.SplitN(line, "=", 2)
		if len(kv) == 2 {
			parts[kv[0]] = kv[1]
		}
	}
	writeJSON(w, 200, map[string]any{
		"api_key_plaintext": parts["API_KEY"],
		"order_no":          no,
		"note":              "API Key 明文只显示这一次，请立即保存到安全的地方",
	})
}
