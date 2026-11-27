-- +goose Up
ALTER TABLE chats
    ADD COLUMN IF NOT EXISTS marked_unread BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS message_reactions (
    message_id BIGINT      NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    sender_jid TEXT        NOT NULL,
    emoji      TEXT        NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, sender_jid)
);
CREATE INDEX IF NOT EXISTS message_reactions_msg_idx ON message_reactions (message_id);

-- +goose Down
DROP TABLE IF EXISTS message_reactions;
ALTER TABLE chats DROP COLUMN IF EXISTS marked_unread;
