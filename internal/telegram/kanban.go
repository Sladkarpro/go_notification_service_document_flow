package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type kanbanClient struct {
	origin string
	secret string
	http   *http.Client
}

type taskState struct {
	Title       string `json:"title"`
	Column      string `json:"column"`
	Done        bool   `json:"done"`
	Archived    bool   `json:"archived"`
	CanComplete bool   `json:"canComplete"`
}

type kanbanCard struct {
	taskState
	ProjectID  int64  `json:"projectId"`
	BoardID    int64  `json:"boardId"`
	BoardTitle string `json:"boardTitle"`
}

func newKanbanClient(origin, secret string) (*kanbanClient, error) {
	if origin == "" && secret == "" {
		return nil, nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || len(secret) < 32 {
		return nil, errors.New("Telegram Kanban requires an internal origin and a shared secret of at least 32 bytes")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &kanbanClient{
		origin: strings.TrimSuffix(u.String(), "/"), secret: secret,
		http: &http.Client{
			Timeout: 4 * time.Second, Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type kanbanStatus int

func (s kanbanStatus) Error() string { return fmt.Sprintf("Kanban Telegram endpoint returned %d", s) }

func (c *kanbanClient) request(ctx context.Context, userID, cardID int64, action string, body any) (*kanbanCard, error) {
	method, path := http.MethodGet, fmt.Sprintf("/_internal/telegram/cards/%d", cardID)
	if action != "" {
		method, path = http.MethodPost, path+"/"+action
	}
	if action == "comments" {
		return nil, c.call(ctx, userID, method, path, body, nil)
	}
	var state kanbanCard
	if err := c.call(ctx, userID, method, path, body, &state); err != nil {
		return nil, err
	}
	// Telegram limits widget-query results to 1024 bytes, including JSON escaping.
	state.Title = compact(state.Title, 92)
	state.Column = compact(state.Column, 32)
	return &state, nil
}

func (c *kanbanClient) call(ctx context.Context, userID int64, method, path string, body, result any) error {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("X-Pulse-Telegram-Secret", c.secret)
	req.Header.Set("X-Pulse-User", strconv.FormatInt(userID, 10))
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return errors.New("Kanban Telegram request failed")
	}
	defer res.Body.Close()
	if result == nil {
		if res.StatusCode == http.StatusNoContent {
			return nil
		}
		return kanbanStatus(res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return kanbanStatus(res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(result); err != nil {
		return errors.New("invalid Kanban Telegram response")
	}
	return nil
}

var taskLink = regexp.MustCompile(`^/projects/[1-9][0-9]*/board-[1-9][0-9]*/task-([1-9][0-9]*)$`)

func rootTaskID(typ, link string, subtask bool) int64 {
	if subtask || (typ != "KANBAN_TASK_ASSIGNED" && typ != "KANBAN_TASK_SELF_ASSIGNED" && typ != "KANBAN_TASK_MANUAL") {
		return 0
	}
	match := taskLink.FindStringSubmatch(link)
	if len(match) == 0 {
		return 0
	}
	id, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func compact(s string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(strings.ReplaceAll(s, "\x00", "")), " "))
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return string(runes)
}
