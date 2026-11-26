-- +goose Up
DROP TRIGGER notification_telegram_delivery ON notification;
CREATE TRIGGER notification_telegram_delivery
AFTER INSERT ON notification FOR EACH ROW
WHEN (NEW.type IN ('KANBAN_TASK_ASSIGNED', 'KANBAN_TASK_SELF_ASSIGNED', 'KANBAN_SUBTASK_ASSIGNED', 'DOCUMENT_INCOMING'))
EXECUTE FUNCTION queue_telegram_delivery();

CREATE TABLE telegram_create_prompt (
    user_id BIGINT NOT NULL REFERENCES telegram_binding(user_id) ON DELETE CASCADE,
    prompt_id BIGINT NOT NULL,
    board_id BIGINT NOT NULL,
    column_id BIGINT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL DEFAULT now() + INTERVAL '10 minutes',
    used BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (user_id, prompt_id)
);
CREATE INDEX telegram_create_prompt_expiration ON telegram_create_prompt (expires_at);

-- +goose Down
DROP TABLE telegram_create_prompt;
DROP TRIGGER notification_telegram_delivery ON notification;
CREATE TRIGGER notification_telegram_delivery
AFTER INSERT ON notification FOR EACH ROW
WHEN (NEW.type IN ('KANBAN_TASK_ASSIGNED', 'KANBAN_SUBTASK_ASSIGNED', 'DOCUMENT_INCOMING'))
EXECUTE FUNCTION queue_telegram_delivery();
