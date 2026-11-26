package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (b *Bot) taskAction(ctx context.Context, chatID, messageID int64, action string) widgetState {
	unavailable := widgetState{Error: "Карточка недоступна"}
	failed := widgetState{Error: "Не удалось обновить карточку. Попробуйте ещё раз."}
	tx, err := b.db.Begin(ctx)
	if err != nil {
		return failed
	}
	defer tx.Rollback(ctx)

	var userID, notificationID, cardID int64
	var typ, link string
	var subtask bool
	err = tx.QueryRow(ctx, `
		SELECT b.user_id, target.notification_id, target.card_id, target.type, target.link, target.subtask
		FROM telegram_binding b JOIN LATERAL (
			SELECT n.id AS notification_id, 0::bigint AS card_id, n.type, coalesce(n.link, '') AS link,
				coalesce(n.extra->>'isSubtask' = 'true', false) AS subtask
			FROM telegram_delivery d JOIN notification n ON n.id = d.notification_id AND n.user_id = d.user_id
			WHERE d.user_id = b.user_id AND d.message_id = $2
			UNION ALL
			SELECT 0::bigint, m.card_id, '', '', false
			FROM telegram_card_message m WHERE m.user_id = b.user_id AND m.message_id = $2
		) target ON true
		WHERE b.chat_id = $1 FOR KEY SHARE OF b`, chatID, messageID).Scan(&userID, &notificationID, &cardID, &typ, &link, &subtask)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return unavailable
		}
		slog.Warn("Telegram task lookup failed", "error", err)
		return failed
	}
	if notificationID != 0 {
		cardID = rootTaskID(typ, link, subtask)
	}
	if cardID == 0 {
		return unavailable
	}
	apiAction := ""
	if action == "complete" {
		apiAction = "complete"
	}
	card, err := b.kanban.request(ctx, userID, cardID, apiAction, nil)
	if err != nil {
		if errors.Is(err, kanbanStatus(http.StatusForbidden)) || errors.Is(err, kanbanStatus(http.StatusNotFound)) {
			return unavailable
		}
		if errors.Is(err, kanbanStatus(http.StatusConflict)) {
			return widgetState{Error: "Задача в архиве"}
		}
		slog.Warn("Telegram task action failed", "action", action, "error", err)
		return failed
	}
	state := widgetState{Task: &card.taskState, Read: true}
	if action == "comment" && !card.Archived {
		if err := b.sendCommentPrompt(ctx, tx, chatID, userID, notificationID, messageID); err != nil {
			slog.Warn("Telegram comment prompt failed", "error", err)
			state.Error = "Не удалось открыть поле ответа. Попробуйте ещё раз."
		} else {
			state.Notice = "Ответьте на сообщение бота в чате."
		}
	}
	updated, err := tx.Exec(ctx, "UPDATE notification SET read_at = now() WHERE id = $1 AND read_at IS NULL", notificationID)
	if err != nil || tx.Commit(ctx) != nil {
		return failed
	}
	if updated.RowsAffected() > 0 && b.ping != nil {
		b.ping(userID)
	}
	return state
}

func (b *Bot) sendCommentPrompt(ctx context.Context, tx pgx.Tx, chatID, userID, notificationID, widgetID int64) error {
	var sent struct {
		ID int64 `json:"message_id"`
	}
	err := b.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": "Ответьте на это сообщение, чтобы добавить комментарий к задаче в Пульсе.",
		"protect_content":  true,
		"reply_markup":     map[string]any{"force_reply": true, "input_field_placeholder": "Комментарий к задаче"},
		"reply_parameters": map[string]any{"message_id": widgetID},
	}, &sent)
	if err != nil {
		return err
	}
	if sent.ID <= 0 {
		return errors.New("Telegram did not return the prompt message ID")
	}
	if _, err := tx.Exec(ctx, "DELETE FROM telegram_comment_prompt WHERE expires_at <= now()"); err != nil {
		return err
	}
	if notificationID != 0 {
		_, err = tx.Exec(ctx, `INSERT INTO telegram_comment_prompt (chat_id, prompt_id, notification_id) VALUES ($1, $2, $3)`,
			chatID, sent.ID, notificationID)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO telegram_comment_prompt (chat_id, prompt_id, manual_user_id, manual_message_id) VALUES ($1, $2, $3, $4)`,
			chatID, sent.ID, userID, widgetID)
	}
	return err
}

func (b *Bot) handleCommentReply(ctx context.Context, chatID, promptID, replyID int64, body string) error {
	var feedback string
	err := pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		var userID, cardID int64
		var used, expired, subtask bool
		var typ, link string
		err := tx.QueryRow(ctx, `
			SELECT b.user_id, coalesce(m.card_id, 0), p.reply_id IS NOT NULL, p.expires_at <= now(),
				coalesce(n.type, ''), coalesce(n.link, ''),
				coalesce(n.extra->>'isSubtask' = 'true', false)
			FROM telegram_comment_prompt p
			LEFT JOIN telegram_delivery d ON d.notification_id = p.notification_id
			LEFT JOIN telegram_card_message m ON m.user_id = p.manual_user_id AND m.message_id = p.manual_message_id
			JOIN telegram_binding b ON b.user_id = coalesce(d.user_id, m.user_id) AND b.chat_id = p.chat_id
			LEFT JOIN notification n ON n.id = d.notification_id AND n.user_id = b.user_id
			WHERE p.chat_id = $1 AND p.prompt_id = $2
			FOR UPDATE OF p FOR KEY SHARE OF b`, chatID, promptID).Scan(&userID, &cardID, &used, &expired, &typ, &link, &subtask)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if used {
			return nil
		}
		if expired {
			feedback = "Время для ответа истекло. Нажмите «Комментировать» на карточке ещё раз."
			return nil
		}
		if strings.TrimSpace(body) == "" {
			feedback = "Отправьте комментарий текстом в ответ на сообщение бота."
			return nil
		}
		if cardID == 0 {
			cardID = rootTaskID(typ, link, subtask)
		}
		if cardID == 0 {
			return nil
		}
		_, err = b.kanban.request(ctx, userID, cardID, "comments", map[string]string{
			"body": body, "key": fmt.Sprintf("%d:%d", chatID, promptID),
		})
		if err != nil {
			var status kanbanStatus
			if errors.As(err, &status) {
				switch int(status) {
				case http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
					feedback = "Задача больше недоступна для комментариев."
					return nil
				case http.StatusBadRequest, http.StatusUnprocessableEntity:
					feedback = "Пульс не принял комментарий. Проверьте длину текста и лимит комментариев в задаче."
					return nil
				}
			}
			slog.Warn("Telegram comment could not be confirmed", "error", err)
			feedback = "Не удалось подтвердить сохранение. Отправьте ответ на то же сообщение ещё раз."
			return nil
		}
		_, err = tx.Exec(ctx, "UPDATE telegram_comment_prompt SET reply_id = $3 WHERE chat_id = $1 AND prompt_id = $2", chatID, promptID, replyID)
		feedback = "Комментарий добавлен в Пульсе."
		return err
	})
	if err == nil && feedback != "" {
		if err := b.sendMessage(ctx, chatID, feedback); err != nil {
			slog.Warn("Telegram comment acknowledgement failed", "error", err)
		}
	}
	return err
}
