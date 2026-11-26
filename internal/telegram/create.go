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

	"github.com/jackc/pgx/v5"
)

const createPageSize = 8

type createCallback struct {
	ID   string `json:"id"`
	Data string `json:"data"`
	From struct {
		ID int64 `json:"id"`
	} `json:"from"`
	Message struct {
		ID   int64 `json:"message_id"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
	} `json:"message"`
}

type createDestination struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Group string `json:"group"`
}

type createPage struct {
	Items []createDestination `json:"items"`
	More  bool                `json:"more"`
}

func (b *Bot) createDestinations(ctx context.Context, userID, boardID, columnID, offset int64) (createPage, error) {
	var page createPage
	path := fmt.Sprintf("/_internal/telegram/destinations?board=%d&column=%d&offset=%d", boardID, columnID, offset)
	err := b.kanban.call(ctx, userID, http.MethodGet, path, nil, &page)
	return page, err
}

func (b *Bot) openCreateMenu(ctx context.Context, chatID int64) {
	if err := b.showCreateMenu(ctx, chatID, 0, 0, 0); err != nil {
		b.reportCreateFailure(ctx, chatID, err)
	}
}

func (b *Bot) showCreateMenu(ctx context.Context, chatID, messageID, boardID, offset int64) error {
	var userID int64
	err := b.db.QueryRow(ctx, `SELECT user_id FROM telegram_binding WHERE chat_id = $1`, chatID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return b.sendMessage(ctx, chatID, "Сначала подключите Пульс командой /start.")
	}
	if err != nil {
		return err
	}
	page, err := b.createDestinations(ctx, userID, boardID, 0, offset)
	if err != nil {
		return err
	}
	message := "<b>Выберите доску</b>"
	if boardID > 0 {
		message = "<b>Выберите колонку</b>"
		if len(page.Items) > 0 {
			message += "\n" + html.EscapeString(compact(page.Items[0].Group, 90))
		}
	}
	if len(page.Items) == 0 {
		message = "Нет доступных досок для создания задач."
		if boardID > 0 {
			message = "Доска или её колонки недоступны."
		}
	}
	rows := make([][]map[string]string, 0, len(page.Items)+2)
	for _, entry := range page.Items {
		label := compact(entry.Title, 38)
		action := fmt.Sprintf("pulse:cols:%d:0", entry.ID)
		if boardID > 0 {
			action = fmt.Sprintf("pulse:pick:%d:%d", boardID, entry.ID)
		} else {
			label = compact(entry.Group, 24) + " · " + label
		}
		rows = append(rows, []map[string]string{{"text": label, "callback_data": action}})
	}
	pageAction := func(next int64) string {
		return fmt.Sprintf("pulse:cols:%d:%d", boardID, next)
	}
	var navigation []map[string]string
	if offset > 0 {
		navigation = append(navigation, map[string]string{"text": "Назад", "callback_data": pageAction(max(0, offset-createPageSize))})
	}
	if page.More {
		navigation = append(navigation, map[string]string{"text": "Ещё", "callback_data": pageAction(offset + createPageSize)})
	}
	if len(navigation) > 0 {
		rows = append(rows, navigation)
	}
	if boardID > 0 {
		rows = append(rows, []map[string]string{{"text": "К списку досок", "callback_data": "pulse:cols:0:0"}})
	}
	return b.renderCreateMenu(ctx, chatID, messageID, message, rows)
}

func (b *Bot) renderCreateMenu(ctx context.Context, chatID, messageID int64, message string, rows [][]map[string]string) error {
	params := map[string]any{
		"chat_id": chatID, "text": message, "parse_mode": "HTML",
		"reply_markup": map[string]any{"inline_keyboard": rows},
	}
	if messageID > 0 {
		params["message_id"] = messageID
		err := b.call(ctx, "editMessageText", params, nil)
		var rejected *apiError
		if errors.As(err, &rejected) && rejected.code == http.StatusBadRequest {
			return nil
		}
		return err
	}
	params["protect_content"] = true
	return b.call(ctx, "sendMessage", params, nil)
}

func (b *Bot) handleCreateCallback(ctx context.Context, callback *createCallback) {
	chatID := callback.Message.Chat.ID
	if callback.ID == "" || chatID <= 0 || callback.From.ID != chatID ||
		callback.Message.Chat.Type != "private" || callback.Message.ID <= 0 {
		return
	}
	parts := strings.Split(callback.Data, ":")
	if len(parts) == 3 && parts[0] == "d" {
		b.handleDraftCallback(ctx, callback, parts[1], parts[2])
		return
	}
	oldMenu := len(parts) == 4 && parts[0] == "pulse"
	assigneeMenu := len(parts) == 5 && parts[0] == "p"
	if !oldMenu && !assigneeMenu {
		return
	}
	boardID, boardErr := strconv.ParseInt(parts[2], 10, 64)
	value, valueErr := strconv.ParseInt(parts[3], 10, 64)
	if boardErr != nil || valueErr != nil || boardID < 0 || value < 0 {
		return
	}
	answerCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	_ = b.call(answerCtx, "answerCallbackQuery", map[string]string{"callback_query_id": callback.ID}, nil)
	cancel()
	var err error
	switch {
	case oldMenu && parts[1] == "cols":
		err = b.showCreateMenu(ctx, chatID, callback.Message.ID, boardID, value)
	case oldMenu && parts[1] == "pick":
		if boardID > 0 && value > 0 {
			err = b.showCreateAssignees(ctx, chatID, callback.Message.ID, boardID, value, 0)
		}
	case assigneeMenu && boardID > 0 && value > 0:
		selected, parseErr := strconv.ParseInt(parts[4], 10, 64)
		if parseErr != nil || selected < 0 {
			return
		}
		switch parts[1] {
		case "l":
			err = b.showCreateAssignees(ctx, chatID, callback.Message.ID, boardID, value, selected)
		case "a":
			err = b.promptTaskTitle(ctx, chatID, boardID, value, selected)
		}
	}
	if err != nil {
		b.reportCreateFailure(ctx, chatID, err)
	}
}

func (b *Bot) promptTaskTitle(ctx context.Context, chatID, boardID, columnID, assigneeID int64) error {
	var userID int64
	err := b.db.QueryRow(ctx, `SELECT user_id FROM telegram_binding WHERE chat_id = $1`, chatID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return b.sendMessage(ctx, chatID, "Сначала подключите Пульс командой /start.")
	}
	if err != nil {
		return err
	}
	page, err := b.createDestinations(ctx, userID, boardID, columnID, 0)
	if err != nil {
		return err
	}
	if len(page.Items) != 1 || page.Items[0].ID != columnID {
		return b.sendMessage(ctx, chatID, "Эта колонка недоступна. Выберите другую через /new.")
	}
	entry := page.Items[0]
	assignee := "Без исполнителя"
	if assigneeID == userID {
		assignee = "Исполнитель: вы"
	} else if assigneeID > 0 {
		people, err := b.createAssignees(ctx, userID, boardID, assigneeID, 0)
		if err != nil {
			return err
		}
		if len(people.Items) != 1 || people.Items[0].ID != assigneeID {
			return b.sendMessage(ctx, chatID, "Исполнитель больше недоступен. Выберите другого через /new.")
		}
		assignee = "Исполнитель: " + compact(people.Items[0].Title, 90)
	}
	var sent struct {
		ID int64 `json:"message_id"`
	}
	err = b.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": "<b>Название задачи</b>\n" + createLocation(entry) + "\n" + html.EscapeString(assignee),
		"parse_mode":      "HTML",
		"protect_content": true,
		"reply_markup":    map[string]any{"force_reply": true, "input_field_placeholder": "Название задачи"},
	}, &sent)
	if err != nil {
		return err
	}
	if sent.ID <= 0 {
		return errors.New("Telegram did not return the title prompt message ID")
	}
	location := compact(entry.Group, 80) + " · " + compact(entry.Title, 80)
	_, err = b.db.Exec(ctx, `INSERT INTO telegram_create_prompt (user_id, prompt_id, board_id, column_id, assignee_id, location, assignee_label)
		SELECT user_id, $3, $4, $5, $6, $7, $8 FROM telegram_binding WHERE user_id = $1 AND chat_id = $2`,
		userID, chatID, sent.ID, boardID, columnID, assigneeID, location, assignee)
	return err
}

func (b *Bot) reportCreateFailure(ctx context.Context, chatID int64, err error) {
	slog.Warn("Telegram task creation menu failed", "error", err)
	_ = b.sendMessage(ctx, chatID, "Не удалось продолжить создание задачи. Попробуйте /new ещё раз.")
}
