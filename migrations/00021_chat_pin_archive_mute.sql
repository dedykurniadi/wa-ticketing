-- +goose Up
ALTER TABLE chats
    ADD COLUMN IF NOT EXISTS pinned_at   TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS is_archived BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS is_muted    BOOLEAN NOT NULL DEFAULT false;

CREATE INDEX IF NOT EXISTS chats_pin_archive_sort_idx
    ON chats (is_archived, pinned_at DESC NULLS LAST, last_message_at DESC NULLS LAST, id DESC);

-- +goose Down
DROP INDEX IF EXISTS chats_pin_archive_sort_idx;
ALTER TABLE chats
    DROP COLUMN IF EXISTS is_muted,
    DROP COLUMN IF EXISTS is_archived,
    DROP COLUMN IF EXISTS pinned_at;
