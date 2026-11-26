-- +goose Up
CREATE TABLE telegram_link_code (
    chat_id BIGINT PRIMARY KEY CHECK (chat_id > 0),
    code_hash BYTEA NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE telegram_binding (
    user_id BIGINT PRIMARY KEY CHECK (user_id > 0),
    chat_id BIGINT NOT NULL UNIQUE CHECK (chat_id > 0)
);

CREATE TABLE telegram_delivery (
    notification_id BIGINT PRIMARY KEY REFERENCES notification(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES telegram_binding(user_id) ON DELETE CASCADE,
    ready_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL DEFAULT now() + INTERVAL '24 hours',
    attempts INTEGER NOT NULL DEFAULT 0,
    message_id BIGINT,
    UNIQUE (user_id, message_id)
);
CREATE INDEX telegram_delivery_ready_idx ON telegram_delivery (ready_at, notification_id) WHERE message_id IS NULL;

-- The existing event deduplication also deduplicates inserts into this queue.
-- +goose StatementBegin
CREATE FUNCTION queue_telegram_delivery() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO telegram_delivery (notification_id, user_id)
    SELECT NEW.id, user_id FROM telegram_binding WHERE user_id = NEW.user_id FOR KEY SHARE;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER notification_telegram_delivery
AFTER INSERT ON notification FOR EACH ROW
WHEN (NEW.type IN ('KANBAN_TASK_ASSIGNED', 'KANBAN_SUBTASK_ASSIGNED', 'DOCUMENT_INCOMING'))
EXECUTE FUNCTION queue_telegram_delivery();

-- +goose Down
DROP TRIGGER notification_telegram_delivery ON notification;
DROP FUNCTION queue_telegram_delivery();
DROP TABLE telegram_delivery;
DROP TABLE telegram_binding;
DROP TABLE telegram_link_code;
