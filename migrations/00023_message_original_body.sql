-- +goose Up
ALTER TABLE messages
    ADD COLUMN IF NOT EXISTS original_body TEXT;

-- +goose Down
ALTER TABLE messages
    DROP COLUMN IF EXISTS original_body;
