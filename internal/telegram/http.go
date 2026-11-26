package telegram

import (
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"notification_service_document_flow/internal/apperr"
	"notification_service_document_flow/internal/helper"
	"notification_service_document_flow/internal/middleware"
)

func (b *Bot) Settings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := middleware.GetUser(r.Context())
	if !ok || user.ID <= 0 {
		helper.WriteError(w, apperr.ErrUnauthorized)
		return
	}
	ctx := r.Context()
	var linked bool
	var err error
	switch r.Method {
	case http.MethodGet:
		err = b.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM telegram_binding WHERE user_id = $1)`, user.ID).Scan(&linked)
	case http.MethodPost:
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&body); err != nil {
			helper.WriteError(w, apperr.ErrValidation)
			return
		}
		code := strings.ToLower(strings.TrimSpace(body.Code))
		if len(code) != 20 {
			helper.WriteError(w, apperr.ErrValidation)
			return
		}
		if _, err := hex.DecodeString(code); err != nil {
			helper.WriteError(w, apperr.ErrValidation)
			return
		}
		linked, err = b.link(ctx, user.ID, code)
		if err == nil && !linked {
			helper.WriteError(w, apperr.ErrConflict)
			return
		}
	case http.MethodDelete:
		_, err = b.db.Exec(ctx, `DELETE FROM telegram_binding WHERE user_id = $1`, user.ID)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		slog.Error("Telegram settings failed", "error", err)
		helper.WriteError(w, err)
		return
	}
	helper.WriteJSON(w, http.StatusOK, struct {
		Linked bool   `json:"linked"`
		BotURL string `json:"botUrl"`
	}{Linked: linked, BotURL: b.botURL})
}
