-- +goose Up
ALTER TABLE telegram_create_prompt ADD COLUMN assignee_id BIGINT NOT NULL DEFAULT 0 CHECK (assignee_id >= 0);

-- +goose Down
ALTER TABLE telegram_create_prompt DROP COLUMN assignee_id;
