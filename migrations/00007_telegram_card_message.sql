-- +goose Up
CREATE TABLE telegram_card_message (
    user_id BIGINT NOT NULL REFERENCES telegram_binding(user_id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL,
    card_id BIGINT NOT NULL,
    sent_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (user_id, message_id)
);
CREATE INDEX telegram_card_message_recent ON telegram_card_message (user_id, sent_at);

ALTER TABLE telegram_comment_prompt
    ALTER COLUMN notification_id DROP NOT NULL,
    ADD COLUMN manual_user_id BIGINT,
    ADD COLUMN manual_message_id BIGINT,
    ADD CONSTRAINT telegram_comment_prompt_manual_fk FOREIGN KEY (manual_user_id, manual_message_id)
        REFERENCES telegram_card_message(user_id, message_id) MATCH FULL ON DELETE CASCADE,
    ADD CONSTRAINT telegram_comment_prompt_origin CHECK (num_nonnulls(notification_id, manual_user_id) = 1);
CREATE INDEX telegram_comment_prompt_manual ON telegram_comment_prompt (manual_user_id, manual_message_id);

-- +goose Down
DELETE FROM telegram_comment_prompt WHERE notification_id IS NULL;
ALTER TABLE telegram_comment_prompt
    DROP COLUMN manual_user_id,
    DROP COLUMN manual_message_id,
    ALTER COLUMN notification_id SET NOT NULL;
DROP TABLE telegram_card_message;
