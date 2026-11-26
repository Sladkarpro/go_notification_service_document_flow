package telegram

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"

	"github.com/jackc/pgx/v5"
)

func createLocation(entry createDestination) string {
	return html.EscapeString(compact(entry.Group, 80) + " · " + compact(entry.Title, 80))
}

func (b *Bot) createAssignees(ctx context.Context, userID, boardID, assigneeID, offset int64) (createPage, error) {
	var page createPage
	path := fmt.Sprintf("/_internal/telegram/assignees?board=%d&user=%d&offset=%d", boardID, assigneeID, offset)
	err := b.kanban.call(ctx, userID, http.MethodGet, path, nil, &page)
	return page, err
}

func (b *Bot) showCreateAssignees(ctx context.Context, chatID, messageID, boardID, columnID, offset int64) error {
	var userID int64
	err := b.db.QueryRow(ctx, `SELECT user_id FROM telegram_binding WHERE chat_id = $1`, chatID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return b.sendMessage(ctx, chatID, "Сначала подключите Пульс командой /start.")
	}
	if err != nil {
		return err
	}
	location, err := b.createDestinations(ctx, userID, boardID, columnID, 0)
	if err != nil {
		return err
	}
	if len(location.Items) != 1 || location.Items[0].ID != columnID {
		return b.sendMessage(ctx, chatID, "Эта колонка недоступна. Выберите другую через /new.")
	}
	page, err := b.createAssignees(ctx, userID, boardID, 0, offset)
	if err != nil {
		return err
	}
	pick := func(id int64) string { return fmt.Sprintf("p:a:%d:%d:%d", boardID, columnID, id) }
	move := func(next int64) string { return fmt.Sprintf("p:l:%d:%d:%d", boardID, columnID, next) }
	rows := [][]map[string]string{{
		{"text": "Назначить себе", "callback_data": pick(userID), "style": "primary"},
		{"text": "Без исполнителя", "callback_data": pick(0)},
	}}
	for _, person := range page.Items {
		rows = append(rows, []map[string]string{{"text": compact(person.Title, 58), "callback_data": pick(person.ID)}})
	}
	var navigation []map[string]string
	if offset > 0 {
		navigation = append(navigation, map[string]string{"text": "Назад", "callback_data": move(max(0, offset-createPageSize))})
	}
	if page.More {
		navigation = append(navigation, map[string]string{"text": "Ещё", "callback_data": move(offset + createPageSize)})
	}
	if len(navigation) > 0 {
		rows = append(rows, navigation)
	}
	rows = append(rows, []map[string]string{{"text": "К списку колонок", "callback_data": fmt.Sprintf("pulse:cols:%d:0", boardID)}})
	return b.renderCreateMenu(ctx, chatID, messageID, "<b>Выберите исполнителя</b>\n"+createLocation(location.Items[0]), rows)
}
