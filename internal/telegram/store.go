package telegram

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

func (b *Bot) newCode(ctx context.Context, chatID int64) (string, error) {
	var random [10]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	code := hex.EncodeToString(random[:])
	hash := sha256.Sum256([]byte(code))
	_, err := b.db.Exec(ctx, `
		INSERT INTO telegram_link_code (chat_id, code_hash, expires_at)
		VALUES ($1, $2, now() + INTERVAL '10 minutes')
		ON CONFLICT (chat_id) DO UPDATE SET code_hash = EXCLUDED.code_hash, expires_at = EXCLUDED.expires_at`,
		chatID, hash[:])
	return code, err
}

func (b *Bot) link(ctx context.Context, userID int64, code string) (bool, error) {
	hash := sha256.Sum256([]byte(code))
	var linked bool
	err := b.db.QueryRow(ctx, `
		WITH claim AS (
			DELETE FROM telegram_link_code WHERE code_hash = $1 AND expires_at > now() RETURNING chat_id
		), linked AS (
			INSERT INTO telegram_binding (user_id, chat_id) SELECT $2, chat_id FROM claim
			ON CONFLICT DO NOTHING RETURNING user_id
		)
		SELECT EXISTS (SELECT 1 FROM linked)`, hash[:], userID).Scan(&linked)
	return linked, err
}

func (b *Bot) unlinkChat(ctx context.Context, chatID int64) error {
	return pgx.BeginFunc(ctx, b.db, func(tx pgx.Tx) error {
		// Wait for any concurrent code claim before taking the snapshot that removes the binding.
		if _, err := tx.Exec(ctx, `DELETE FROM telegram_link_code WHERE chat_id = $1`, chatID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM telegram_binding WHERE chat_id = $1`, chatID)
		return err
	})
}

func (b *Bot) deliver(ctx context.Context) (bool, time.Duration, error) {
	tx, err := b.db.Begin(ctx)
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback(ctx)
	var id, chatID int64
	var attempts int
	var typ, title, link, cardTitle, boardTitle string
	var expired, read, isSubtask bool
	err = tx.QueryRow(ctx, `
		SELECT d.notification_id, b.chat_id, d.attempts, n.type, n.title, coalesce(n.link, ''),
			d.expires_at <= now(), n.read_at IS NOT NULL, coalesce(n.extra->>'title', ''),
			coalesce(n.extra->>'boardTitle', ''), coalesce(n.extra->>'isSubtask' = 'true', false)
		FROM telegram_delivery d
		JOIN telegram_binding b USING (user_id)
		JOIN notification n ON n.id = d.notification_id
		WHERE d.message_id IS NULL AND d.ready_at <= now()
		ORDER BY d.ready_at, d.notification_id LIMIT 1
		FOR UPDATE OF d SKIP LOCKED FOR KEY SHARE OF b SKIP LOCKED`).Scan(&id, &chatID, &attempts, &typ, &title, &link, &expired, &read, &cardTitle, &boardTitle, &isSubtask)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	if expired {
		_, err = tx.Exec(ctx, `DELETE FROM telegram_delivery WHERE notification_id = $1`, id)
		if err != nil {
			return false, 0, err
		}
		return true, 0, tx.Commit(ctx)
	}

	sendCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	messageID, err := b.sendWidget(sendCtx, chatID, typ, title, link, read, cardTitle, boardTitle, isSubtask)
	cancel()
	var pause time.Duration
	if err == nil && messageID > 0 {
		_, err = tx.Exec(ctx, `UPDATE telegram_delivery SET message_id = $2 WHERE notification_id = $1`, id, messageID)
	} else if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM telegram_delivery WHERE notification_id = $1`, id)
	} else {
		var apiErr *apiError
		retry := 5 * time.Second * (1 << min(attempts, 8))
		if errors.As(err, &apiErr) && apiErr.retryAfter > 0 {
			pause = time.Duration(apiErr.retryAfter) * time.Second
			retry = max(retry, pause)
		}
		slog.Warn("telegram delivery failed", "notification_id", id, "error", err)
		if apiErr != nil && (apiErr.code == 403 || apiErr.chatNotFound) {
			// A blocked bot must be linked again before it receives any later events.
			_, err = tx.Exec(ctx, `DELETE FROM telegram_binding WHERE chat_id = $1`, chatID)
		} else {
			_, err = tx.Exec(ctx, `UPDATE telegram_delivery SET attempts = attempts + 1,
				ready_at = least(expires_at, now() + make_interval(secs => $2)) WHERE notification_id = $1`, id, retry.Seconds())
		}
	}
	if err != nil {
		return false, 0, err
	}
	return true, pause, tx.Commit(ctx)
}
