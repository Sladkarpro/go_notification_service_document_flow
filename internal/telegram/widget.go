package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

type widgetQuery struct {
	ID        string `json:"id"`
	Data      string `json:"data"`
	MessageID int64  `json:"message_id"`
	From      struct {
		ID int64 `json:"id"`
	} `json:"from"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
}

type widgetState struct {
	Read   bool       `json:"read"`
	Error  string     `json:"error,omitempty"`
	Task   *taskState `json:"task,omitempty"`
	Notice string     `json:"notice,omitempty"`
}

func (b *Bot) handleWidgetQuery(ctx context.Context, query *widgetQuery) {
	ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	state := widgetState{Error: "Уведомление недоступно"}
	if query.Chat.Type == "private" && query.Chat.ID > 0 && query.From.ID == query.Chat.ID &&
		query.MessageID > 0 {
		switch query.Data {
		case "task", "complete", "comment":
			if b.kanban != nil {
				state = b.taskAction(ctx, query.Chat.ID, query.MessageID, query.Data)
			}
		case "status", "read":
			readCtx, done := context.WithTimeout(ctx, 3*time.Second)
			read, err := b.widgetReadStatus(readCtx, query.Chat.ID, query.MessageID, query.Data == "read")
			done()
			if err == nil {
				state = widgetState{Read: read}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				slog.Warn("Telegram widget read state failed", "error", err)
				state.Error = "Не удалось обновить уведомление"
			}
		}
	}
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	if err := b.call(ctx, "answerWidgetQuery", map[string]any{"widget_query_id": query.ID, "data": string(data)}, nil); err != nil {
		slog.Warn("Telegram widget answer failed", "error", err)
		return
	}
	if query.Data == "read" && state.Read {
		if err := b.call(ctx, "editMessageWidgetData", map[string]any{
			"chat_id": query.Chat.ID, "message_id": query.MessageID, "chat_data": string(data),
		}, nil); err != nil {
			slog.Debug("Telegram widget state edit failed", "error", err)
		}
	}
}

func (b *Bot) widgetReadStatus(ctx context.Context, chatID, messageID int64, mark bool) (bool, error) {
	var userID int64
	var read, changed bool
	err := b.db.QueryRow(ctx, `
		WITH target AS MATERIALIZED (
			SELECT n.id, n.user_id, n.read_at
			FROM telegram_binding b JOIN telegram_delivery d USING (user_id)
			JOIN notification n ON n.id = d.notification_id AND n.user_id = b.user_id
			WHERE b.chat_id = $1 AND d.message_id = $2
			FOR KEY SHARE OF b
		), changed AS (
			UPDATE notification n SET read_at = now() FROM target t
			WHERE $3 AND n.id = t.id AND n.read_at IS NULL RETURNING n.id
		)
		SELECT user_id, read_at IS NOT NULL OR $3, EXISTS (SELECT 1 FROM changed) FROM target`,
		chatID, messageID, mark).Scan(&userID, &read, &changed)
	if err == nil && changed && b.ping != nil {
		b.ping(userID)
	}
	return read, err
}
