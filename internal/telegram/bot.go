package telegram

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Bot struct {
	db     *pgxpool.Pool
	client *http.Client
	apiURL string
	botURL string
	portal *url.URL
	ping   func(...int64)
	kanban *kanbanClient
}

var (
	botNamePattern = regexp.MustCompile(`(?i)^[a-z0-9_]{5,32}$`)
	tokenPattern   = regexp.MustCompile(`^[0-9]+:[a-zA-Z0-9_-]+$`)
)

func New(db *pgxpool.Pool, token, username, portalURL, proxyURL, kanbanURL, kanbanSecret string, ping func(...int64)) (*Bot, error) {
	if token == "" && username == "" && portalURL == "" {
		return nil, nil
	}
	portal, err := url.Parse(portalURL)
	if err != nil || (portal.Scheme != "https" && portal.Scheme != "http") || portal.Hostname() == "" || portal.User != nil ||
		portal.RawQuery != "" || portal.Fragment != "" || (portal.Path != "" && portal.Path != "/") ||
		!botNamePattern.MatchString(username) || !tokenPattern.MatchString(token) {
		return nil, errors.New("Telegram requires a valid bot token, username and portal origin")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyURL != "" {
		proxy, err := url.Parse(proxyURL)
		if err != nil || proxy.Hostname() == "" || proxy.RawQuery != "" || proxy.Fragment != "" ||
			(proxy.Path != "" && proxy.Path != "/") {
			return nil, errors.New("invalid Telegram proxy URL")
		}
		switch proxy.Scheme {
		case "http", "https", "socks5", "socks5h":
			transport.Proxy = http.ProxyURL(proxy)
		default:
			return nil, errors.New("unsupported Telegram proxy scheme")
		}
	}
	kanban, err := newKanbanClient(kanbanURL, kanbanSecret)
	if err != nil {
		return nil, err
	}
	return &Bot{
		db: db,
		client: &http.Client{
			Timeout:   35 * time.Second,
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		apiURL: "https://api.telegram.org/bot" + token + "/",
		botURL: "https://t.me/" + username,
		portal: portal,
		ping:   ping,
		kanban: kanban,
	}, nil
}

type apiError struct {
	code         int
	retryAfter   int
	chatNotFound bool
}

func (e *apiError) Error() string { return fmt.Sprintf("Telegram Bot API returned %d", e.code) }

func (b *Bot) call(ctx context.Context, method string, params any, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Telegram API request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		// net/http errors can include the request URL and bot token.
		return fmt.Errorf("Telegram %s request failed", method)
	}
	defer resp.Body.Close()
	var reply struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Code        int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&reply)
	if err != nil && resp.StatusCode == http.StatusOK {
		return errors.New("invalid Telegram API response")
	}
	if !reply.OK || resp.StatusCode != http.StatusOK {
		if reply.Code == 0 {
			reply.Code = resp.StatusCode
		}
		return &apiError{
			code: reply.Code, retryAfter: reply.Parameters.RetryAfter,
			chatNotFound: reply.Code == 400 && strings.EqualFold(reply.Description, "Bad Request: chat not found"),
		}
	}
	if result != nil && json.Unmarshal(reply.Result, result) != nil {
		return errors.New("invalid Telegram API result")
	}
	return nil
}

//go:embed widget.html
var widgetHTML string

//go:embed task.html
var taskHTML string

func (b *Bot) sendWidget(ctx context.Context, chatID int64, typ, title, link string, read bool, cardTitle, boardTitle string, isSubtask bool) (int64, error) {
	caption := "Назначена задача"
	switch typ {
	case "DOCUMENT_INCOMING":
		caption = "Входящее письмо"
	case "KANBAN_SUBTASK_ASSIGNED":
		caption = "Назначена подзадача"
	case "KANBAN_TASK_MANUAL":
		caption = "Задача"
	}
	if isSubtask {
		caption = "Назначена подзадача"
	}
	template := widgetHTML
	if b.kanban != nil && rootTaskID(typ, link, isSubtask) > 0 {
		template = taskHTML
		if cardTitle != "" {
			title = cardTitle
		}
	}
	title = compact(title, 250)
	if title == "" {
		title = caption
	}
	portalLink := b.portal.String()
	if path, err := url.Parse(link); err == nil && strings.HasPrefix(link, "/") &&
		!strings.HasPrefix(link, "//") && path.Host == "" && path.Scheme == "" && len(link) < 1800 {
		// Keep the configured origin even when a producer supplies a malformed path.
		portalLink = strings.TrimSuffix(portalLink, "/") + path.String()
	}
	markup := map[string]any{"inline_keyboard": [][]map[string]string{{{"text": "Открыть в Пульсе", "url": portalLink}}}}
	state, err := json.Marshal(widgetState{Read: read})
	if err != nil {
		return 0, err
	}
	payload := map[string]any{
		"chat_id": chatID, "protect_content": true, "reply_markup": markup, "allow_queries": true,
		"chat_data": string(state), "caption": caption,
		"html": strings.NewReplacer("{{title}}", html.EscapeString(title), "{{kind}}", caption,
			"{{board}}", html.EscapeString(compact(boardTitle, 90))).Replace(template),
	}
	var sent struct {
		MessageID int64 `json:"message_id"`
	}
	err = b.call(ctx, "sendWidget", payload, &sent)
	var rejected *apiError
	if typ != "KANBAN_TASK_MANUAL" && errors.As(err, &rejected) && rejected.code == http.StatusNotFound {
		// An older Bot API server may lack sendWidget altogether.
		return 0, b.call(ctx, "sendMessage", map[string]any{
			"chat_id": chatID, "text": title, "protect_content": true, "reply_markup": markup,
		}, nil)
	}
	return sent.MessageID, err
}

func (b *Bot) sendMessage(ctx context.Context, chatID int64, message string) error {
	return b.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": message, "parse_mode": "HTML", "protect_content": true,
	}, nil)
}

type update struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Text      string `json:"text"`
		MessageID int64  `json:"message_id"`
		From      struct {
			ID int64 `json:"id"`
		} `json:"from"`
		ReplyTo *struct {
			MessageID int64 `json:"message_id"`
		} `json:"reply_to_message"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
	} `json:"message"`
	WidgetQuery   *widgetQuery    `json:"widget_query"`
	CallbackQuery *createCallback `json:"callback_query"`
}

func (b *Bot) handleUpdate(ctx context.Context, u update) error {
	if u.CallbackQuery != nil && b.kanban != nil {
		b.handleCreateCallback(ctx, u.CallbackQuery)
		return nil
	}
	if u.Message == nil || u.Message.Chat.Type != "private" || u.Message.Chat.ID <= 0 || u.Message.From.ID != u.Message.Chat.ID {
		return nil
	}
	chatID := u.Message.Chat.ID
	command, _, _ := strings.Cut(strings.TrimSpace(u.Message.Text), " ")
	var message string
	switch command {
	case "/start":
		var linked bool
		if err := b.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM telegram_binding WHERE chat_id = $1)`, chatID).Scan(&linked); err != nil {
			return err
		}
		if linked {
			message = "Пульс подключён. Сюда приходят назначенные вам задачи и входящие письма."
			if b.kanban != nil {
				message += "\n/new — создать задачу."
			}
			message += "\n/stop — отключить."
			break
		}
		code, err := b.newCode(ctx, chatID)
		if err != nil {
			return err
		}
		message = "Введите этот код в Пульсе: Настройки → Telegram. Код действует 10 минут.\n\n<code>" + code + "</code>"
	case "/stop":
		if err := b.unlinkChat(ctx, chatID); err != nil {
			return err
		}
		message = "Уведомления Пульса отключены. /start — подключить снова."
	case "/new":
		if b.kanban != nil {
			b.openCreateMenu(ctx, chatID)
		}
		return nil
	default:
		if b.kanban != nil && u.Message.From.ID == chatID && u.Message.MessageID > 0 &&
			u.Message.ReplyTo != nil && u.Message.ReplyTo.MessageID > 0 {
			if matched, err := b.handleCreateReply(ctx, chatID, u.Message.ReplyTo.MessageID, u.Message.Text); matched || err != nil {
				return err
			}
			return b.handleCommentReply(ctx, chatID, u.Message.ReplyTo.MessageID, u.Message.MessageID, u.Message.Text)
		}
		return nil
	}
	err := b.sendMessage(ctx, chatID, message)
	var rejected *apiError
	if errors.As(err, &rejected) && (rejected.code == 403 || rejected.chatNotFound) {
		return nil
	}
	return err
}

func (b *Bot) Poll(ctx context.Context) {
	if b.kanban != nil {
		menuCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		err := b.call(menuCtx, "setMyCommands", map[string]any{"commands": []map[string]string{
			{"command": "new", "description": "Создать задачу"},
			{"command": "start", "description": "Подключить Пульс"},
			{"command": "stop", "description": "Отключить Пульс"},
		}}, nil)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("Telegram command menu setup failed", "error", err)
		}
	}
	var offset int64
	for ctx.Err() == nil {
		var updates []update
		err := b.call(ctx, "getUpdates", map[string]any{
			"offset": offset, "timeout": 25, "limit": 20, "allowed_updates": []string{"message", "widget_query", "callback_query"},
		}, &updates)
		if err == nil {
			var queries sync.WaitGroup
			for _, u := range updates {
				if u.WidgetQuery != nil {
					queries.Go(func() { b.handleWidgetQuery(ctx, u.WidgetQuery) })
				}
			}
			for _, u := range updates {
				updateCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err = b.handleUpdate(updateCtx, u)
				cancel()
				if err != nil {
					break
				}
				offset = u.ID + 1
			}
			queries.Wait()
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("Telegram update failed", "error", err)
			delay := 5 * time.Second
			var rejected *apiError
			if errors.As(err, &rejected) && rejected.retryAfter > 0 {
				delay = max(delay, time.Duration(rejected.retryAfter)*time.Second)
			}
			wait(ctx, delay)
		}
	}
}

func (b *Bot) Deliver(ctx context.Context) {
	var lastCleanup time.Time
	for ctx.Err() == nil {
		if time.Since(lastCleanup) >= time.Minute {
			_, err := b.db.Exec(ctx, `DELETE FROM telegram_link_code WHERE expires_at <= now()`)
			if err != nil && ctx.Err() == nil {
				slog.Warn("Telegram link-code cleanup failed", "error", err)
			}
			if b.kanban != nil {
				if _, err := b.db.Exec(ctx, `DELETE FROM telegram_create_prompt WHERE expires_at <= now() - INTERVAL '1 day'`); err != nil && ctx.Err() == nil {
					slog.Warn("Telegram task prompt cleanup failed", "error", err)
				}
			}
			lastCleanup = time.Now()
		}
		processed, pause, err := b.deliver(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("Telegram delivery queue failed", "error", err)
		}
		if !processed || err != nil {
			pause = 2 * time.Second
		}
		if pause > 0 {
			wait(ctx, pause)
		}
	}
}

func wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
