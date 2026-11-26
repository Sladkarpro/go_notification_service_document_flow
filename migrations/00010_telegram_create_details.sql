-- +goose Up
ALTER TABLE telegram_create_prompt
    ADD COLUMN title TEXT NOT NULL DEFAULT '',
    ADD COLUMN location TEXT NOT NULL DEFAULT '',
    ADD COLUMN assignee_label TEXT NOT NULL DEFAULT '',
    ADD COLUMN description TEXT,
    ADD COLUMN due_at TIMESTAMPTZ,
    ADD COLUMN priority TEXT CHECK (priority IN ('low', 'medium', 'high')),
    ADD COLUMN menu_id BIGINT,
    ADD COLUMN field_prompt_id BIGINT,
    ADD COLUMN field_name TEXT CHECK (field_name IN ('description', 'due'));
CREATE UNIQUE INDEX telegram_create_field_prompt ON telegram_create_prompt (user_id, field_prompt_id)
    WHERE field_prompt_id IS NOT NULL;

-- +goose Down
DROP INDEX telegram_create_field_prompt;
ALTER TABLE telegram_create_prompt
    DROP COLUMN title, DROP COLUMN location, DROP COLUMN assignee_label,
    DROP COLUMN description, DROP COLUMN due_at, DROP COLUMN priority,
    DROP COLUMN menu_id, DROP COLUMN field_prompt_id, DROP COLUMN field_name;
