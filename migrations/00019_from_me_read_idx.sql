-- +goose Up
CREATE INDEX IF NOT EXISTS messages_chat_from_me_idx ON messages (chat_id, id DESC) WHERE from_me;

-- +goose Down
DROP INDEX IF EXISTS messages_chat_from_me_idx;
