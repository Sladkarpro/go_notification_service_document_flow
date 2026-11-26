package telegram

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

var taskDeadlineZone = time.FixedZone("МСК", 3*60*60)

var createPriorities = map[string]string{"low": "Низкий", "medium": "Средний", "high": "Высокий"}

type createDraft struct {
	userID, id, boardID, columnID, assigneeID, menuID int64
	title, field, location, assigneeLabel             string
	description, priority                             *string
	due                                               *time.Time
	used, expired                                     bool
}

func lockCreateDraft(ctx context.Context, tx pgx.Tx, chatID, messageID int64, reply bool) (d createDraft, err error) {
	err = tx.QueryRow(ctx, `
		SELECT p.user_id, p.prompt_id, p.board_id, p.column_id, p.assignee_id, coalesce(p.menu_id, 0),
		       p.title, coalesce(p.field_name, ''), p.location, p.assignee_label, p.description, p.priority, p.due_at,
		       p.used, p.expires_at <= now()
		FROM telegram_create_prompt p JOIN telegram_binding b USING (user_id)
		WHERE b.chat_id = $1 AND (p.prompt_id = $2 OR ($3 AND p.field_prompt_id = $2))
		FOR UPDATE OF p FOR KEY SHARE OF b`, chatID, messageID, reply).
		Scan(&d.userID, &d.id, &d.boardID, &d.columnID, &d.assigneeID, &d.menuID,
			&d.title, &d.field, &d.location, &d.assigneeLabel, &d.description, &d.priority, &d.due, &d.used, &d.expired)
	return d, err
}

func (d *createDraft) saveFields(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `
		UPDATE telegram_create_prompt
		SET title=$3, description=$4, priority=$5, due_at=$6, expires_at=now()+INTERVAL '10 minutes'
		WHERE user_id=$1 AND prompt_id=$2`, d.userID, d.id, d.title, d.description, d.priority, d.due)
	return err
}

func (b *Bot) handleCreateReply(ctx context.Context, chatID, messageID int64, input string) (bool, error) {
	matched := false
	var previousMenu int64
	err := pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		draft, err := lockCreateDraft(ctx, tx, chatID, messageID, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		matched = true
		if draft.used {
			return nil
		}
		if draft.expired {
			return b.sendMessage(ctx, chatID, "Черновик истёк. Начните заново командой /new.")
		}
		input = strings.TrimSpace(input)
		var validation string
		switch {
		case messageID == draft.id:
			if input == "" || utf8.RuneCountInString(input) > 500 || strings.ContainsRune(input, 0) {
				validation = "Введите название от 1 до 500 символов."
			} else {
				draft.title = input
			}
		case draft.field == "description":
			if input == "" || utf8.RuneCountInString(input) > 4000 || strings.ContainsRune(input, 0) {
				validation = "Введите описание от 1 до 4000 символов или отправьте «—», чтобы очистить поле."
			} else if input == "—" {
				draft.description = nil
			} else {
				draft.description = &input
			}
		case draft.field == "due":
			var ok bool
			draft.due, ok = parseTaskDeadline(input)
			if !ok {
				validation = "Введите дату как 25.11.2026 или 25.11.2026 17:30 (МСК). Чтобы убрать срок, отправьте «—»."
			}
		}
		if validation != "" {
			return b.sendMessage(ctx, chatID, validation)
		}
		if err := draft.saveFields(ctx, tx); err != nil {
			return err
		}
		// Send a refreshed draft below the reply, where the next action is visible.
		previousMenu = draft.menuID
		return b.sendDraftMenu(ctx, tx, chatID, &draft)
	})
	if err == nil && previousMenu > 0 {
		_ = b.call(ctx, "editMessageReplyMarkup", map[string]any{
			"chat_id": chatID, "message_id": previousMenu,
			"reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}},
		}, nil)
	}
	return matched, err
}

func parseTaskDeadline(input string) (*time.Time, bool) {
	if input == "—" {
		return nil, true
	}
	layout := "02.01.2006 15:04"
	if len(input) == len("25.11.2026") {
		input += " 23:59"
	}
	deadline, err := time.ParseInLocation(layout, input, taskDeadlineZone)
	if err != nil || deadline.Year() < 1 {
		return nil, false
	}
	deadline = deadline.UTC()
	return &deadline, true
}

func (d createDraft) menu(priorities bool) (string, [][]map[string]string) {
	message := "<b>" + html.EscapeString(d.title) + "</b>"
	if d.location != "" {
		message += "\n" + html.EscapeString(d.location)
	}
	if d.assigneeLabel != "" {
		message += "\n" + html.EscapeString(d.assigneeLabel)
	}
	if d.description != nil {
		message += "\nОписание: " + html.EscapeString(compact(*d.description, 110))
	}
	if d.due != nil {
		message += "\nСрок: " + d.due.In(taskDeadlineZone).Format("02.01.2006 15:04") + " МСК"
	}
	if d.priority != nil {
		message += "\nПриоритет: " + createPriorities[*d.priority]
	}
	button := func(title, action string) map[string]string {
		return map[string]string{"text": title, "callback_data": fmt.Sprintf("d:%s:%d", action, d.id)}
	}
	if priorities {
		return message + "\n\nВыберите приоритет", [][]map[string]string{
			{button("Низкий", "low"), button("Средний", "medium"), button("Высокий", "high")},
			{button("Без приоритета", "none"), button("Назад", "back")},
		}
	}
	create := button("Создать задачу", "save")
	create["style"] = "primary"
	return message, [][]map[string]string{
		{button("Описание", "description"), button("Срок", "due"), button("Приоритет", "priority")},
		{create},
	}
}

func (b *Bot) sendDraftMenu(ctx context.Context, tx pgx.Tx, chatID int64, draft *createDraft) error {
	message, rows := draft.menu(false)
	var sent struct {
		ID int64 `json:"message_id"`
	}
	if err := b.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": message, "parse_mode": "HTML", "protect_content": true,
		"reply_markup": map[string]any{"inline_keyboard": rows},
	}, &sent); err != nil {
		return err
	}
	if sent.ID <= 0 {
		return errors.New("Telegram did not return the task draft message ID")
	}
	_, err := tx.Exec(ctx, "UPDATE telegram_create_prompt SET menu_id=$3 WHERE user_id=$1 AND prompt_id=$2",
		draft.userID, draft.id, sent.ID)
	return err
}

func (b *Bot) handleDraftCallback(ctx context.Context, callback *createCallback, action, id string) {
	draftID, err := strconv.ParseInt(id, 10, 64)
	if err != nil || draftID <= 0 {
		return
	}
	chatID := callback.Message.Chat.ID
	answerCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_ = b.call(answerCtx, "answerCallbackQuery", map[string]string{"callback_query_id": callback.ID}, nil)
	cancel()
	var feedback, link string
	err = pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		draft, err := lockCreateDraft(ctx, tx, chatID, draftID, false)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if draft.used || draft.menuID != callback.Message.ID || draft.title == "" {
			return nil
		}
		if draft.expired {
			feedback = "Черновик истёк. Начните заново командой /new."
			return nil
		}
		switch action {
		case "description", "due":
			return b.promptDraftField(ctx, tx, chatID, draft, action)
		case "priority", "back":
			message, rows := draft.menu(action == "priority")
			return b.renderCreateMenu(ctx, chatID, draft.menuID, message, rows)
		case "low", "medium", "high", "none":
			draft.priority = nil
			if action != "none" {
				draft.priority = &action
			}
			if err := draft.saveFields(ctx, tx); err != nil {
				return err
			}
			message, rows := draft.menu(false)
			return b.renderCreateMenu(ctx, chatID, draft.menuID, message, rows)
		case "save":
			link, feedback = b.createFromDraft(ctx, chatID, draft)
			if link != "" {
				_, err = tx.Exec(ctx, "UPDATE telegram_create_prompt SET used=true WHERE user_id=$1 AND prompt_id=$2", draft.userID, draft.id)
				return err
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("Telegram task draft action failed", "error", err)
		feedback = "Не удалось сохранить изменения. Повторите действие."
	}
	if link != "" && err == nil {
		_ = b.renderCreateMenu(ctx, chatID, callback.Message.ID, "Задача создана.", [][]map[string]string{
			{{"text": "Открыть задачу в Пульсе", "url": link, "style": "primary"}},
		})
	} else if feedback != "" {
		_ = b.sendMessage(ctx, chatID, feedback)
	}
}

func (b *Bot) promptDraftField(ctx context.Context, tx pgx.Tx, chatID int64, draft createDraft, field string) error {
	placeholder, message := "Описание задачи", "Отправьте описание одним сообщением. Чтобы очистить поле, отправьте «—»."
	if field == "due" {
		placeholder = "ДД.ММ.ГГГГ или ДД.ММ.ГГГГ ЧЧ:ММ"
		message = "Введите срок, например <code>25.11.2026 17:30</code> (МСК). Если указать только дату, срок будет в 23:59. Чтобы убрать срок, отправьте «—»."
	}
	var sent struct {
		ID int64 `json:"message_id"`
	}
	err := b.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": message, "parse_mode": "HTML", "protect_content": true,
		"reply_markup": map[string]any{"force_reply": true, "input_field_placeholder": placeholder},
	}, &sent)
	if err != nil {
		return err
	}
	if sent.ID <= 0 {
		return errors.New("Telegram did not return the field prompt message ID")
	}
	_, err = tx.Exec(ctx, `
		UPDATE telegram_create_prompt
		SET field_prompt_id=$3, field_name=$4, expires_at=now()+INTERVAL '10 minutes'
		WHERE user_id=$1 AND prompt_id=$2`, draft.userID, draft.id, sent.ID, field)
	return err
}

func (b *Bot) createFromDraft(ctx context.Context, chatID int64, draft createDraft) (link, feedback string) {
	var created struct {
		ID        int64 `json:"id"`
		ProjectID int64 `json:"projectId"`
		BoardID   int64 `json:"boardId"`
	}
	err := b.kanban.call(ctx, draft.userID, http.MethodPost, "/_internal/telegram/cards", map[string]any{
		"title": draft.title, "boardId": draft.boardID, "columnId": draft.columnID,
		"assigneeId": draft.assigneeID, "key": fmt.Sprintf("%d:%d", chatID, draft.id),
		"description": draft.description, "dueDate": draft.due, "priority": draft.priority,
	}, &created)
	var status kanbanStatus
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusForbidden, http.StatusNotFound:
			return "", "Колонка или исполнитель больше недоступны. Начните заново через /new."
		case http.StatusBadRequest:
			return "", "Пульс не принял параметры задачи. Проверьте данные черновика."
		case http.StatusConflict:
			return "", "На доске достигнут лимит задач. Выберите другую через /new."
		}
	}
	if err != nil || created.ID <= 0 || created.ProjectID <= 0 || created.BoardID != draft.boardID {
		slog.Warn("Telegram task creation was not confirmed", "error", err)
		return "", "Не удалось подтвердить создание. Нажмите «Создать задачу» ещё раз."
	}
	return fmt.Sprintf("%s/projects/%d/board-%d/task-%d", strings.TrimSuffix(b.portal.String(), "/"),
		created.ProjectID, created.BoardID, created.ID), ""
}
