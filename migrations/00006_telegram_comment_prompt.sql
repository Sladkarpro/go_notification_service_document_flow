-- +goose Up
CREATE TABLE telegram_comment_prompt (
    chat_id BIGINT NOT NULL,
    prompt_id BIGINT NOT NULL,
    notification_id BIGINT NOT NULL REFERENCES telegram_delivery(notification_id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL DEFAULT now() + INTERVAL '10 minutes',
    reply_id BIGINT,
    PRIMARY KEY (chat_id, prompt_id)
);
CREATE INDEX telegram_comment_prompt_expiration ON telegram_comment_prompt (expires_at);
CREATE INDEX telegram_comment_prompt_delivery ON telegram_comment_prompt (notification_id);

-- +goose Down
DROP TABLE telegram_comment_prompt;
