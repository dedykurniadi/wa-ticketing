-- +goose Up
ALTER TABLE messages ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE messages DROP COLUMN IF EXISTS deleted_at;
