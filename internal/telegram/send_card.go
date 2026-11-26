package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"notification_service_document_flow/internal/apperr"
	"notification_service_document_flow/internal/helper"
	"notification_service_document_flow/internal/middleware"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (b *Bot) SendCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user, ok := middleware.GetUser(r.Context())
	if !ok || user.ID <= 0 {
		helper.WriteError(w, apperr.ErrUnauthorized)
		return
	}
	cardID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || cardID <= 0 {
		helper.WriteError(w, apperr.ErrValidation)
		return
	}
	if b.kanban == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}

	// Once Telegram receives the widget, store its message ID even if the portal tab closes.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
	defer cancel()
	err = pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		var chatID int64
		err := tx.QueryRow(ctx, `SELECT chat_id FROM telegram_binding WHERE user_id = $1 FOR NO KEY UPDATE NOWAIT`, user.ID).Scan(&chatID)
		if errors.Is(err, pgx.ErrNoRows) {
			return kanbanStatus(http.StatusConflict)
		}
		var pgError *pgconn.PgError
		if errors.As(err, &pgError) && pgError.Code == "55P03" {
			return kanbanStatus(http.StatusTooManyRequests)
		}
		if err != nil {
			return err
		}
		var sentRecently bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM telegram_card_message WHERE user_id = $1 AND sent_at > now() - INTERVAL '5 seconds')`, user.ID).Scan(&sentRecently)
		if err != nil {
			return err
		}
		if sentRecently {
			return kanbanStatus(http.StatusTooManyRequests)
		}
		card, err := b.kanban.request(ctx, user.ID, cardID, "", nil)
		if err != nil {
			return err
		}
		if card.ProjectID <= 0 || card.BoardID <= 0 {
			return errors.New("Kanban did not return the card location")
		}
		path := fmt.Sprintf("/projects/%d/board-%d/task-%d", card.ProjectID, card.BoardID, cardID)
		sendCtx, done := context.WithTimeout(ctx, 6*time.Second)
		messageID, err := b.sendWidget(sendCtx, chatID, "KANBAN_TASK_MANUAL", card.Title, path, true, card.Title, card.BoardTitle, false)
		done()
		var apiErr *apiError
		if errors.As(err, &apiErr) && (apiErr.code == http.StatusForbidden || apiErr.chatNotFound) {
			return kanbanStatus(http.StatusGone)
		}
		if err != nil {
			return err
		}
		if messageID <= 0 {
			return errors.New("Telegram did not return the card message ID")
		}
		_, err = tx.Exec(ctx, `INSERT INTO telegram_card_message (user_id, message_id, card_id) VALUES ($1, $2, $3)`,
			user.ID, messageID, cardID)
		return err
	})
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var status kanbanStatus
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusConflict, http.StatusTooManyRequests, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			w.WriteHeader(int(status))
			return
		}
	}
	slog.Warn("Telegram card send failed", "error", err)
	w.WriteHeader(http.StatusBadGateway)
}
