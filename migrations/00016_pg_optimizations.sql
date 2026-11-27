-- +goose Up
-- Indeks B-tree & partial untuk query frekuensi tinggi (paginasi pesan, unread, tiket, grup).
CREATE INDEX IF NOT EXISTS messages_chat_sent_id_idx ON messages (chat_id, sent_at, id);
CREATE INDEX IF NOT EXISTS messages_chat_unread_idx  ON messages (chat_id, id) WHERE NOT from_me;
CREATE INDEX IF NOT EXISTS messages_reply_wa_idx     ON messages (chat_id, reply_to_wa_id) WHERE reply_to_wa_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS chats_type_last_msg_idx   ON chats (type, last_message_at DESC NULLS LAST, id DESC);
CREATE INDEX IF NOT EXISTS chats_group_sync_idx      ON chats (synced_at ASC NULLS FIRST, last_message_at DESC NULLS LAST) WHERE type = 'group';

CREATE INDEX IF NOT EXISTS tickets_updated_idx       ON tickets (updated_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS tickets_priority_idx      ON tickets (priority, updated_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS tickets_assignee_idx      ON tickets (assignee_id, updated_at DESC, id DESC) WHERE assignee_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS tickets_end_message_idx   ON tickets (end_message_id) WHERE end_message_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ticket_collab_agent_idx   ON ticket_collaborators (agent_id, ticket_id);

CREATE INDEX IF NOT EXISTS contacts_sort_idx         ON contacts (lower(COALESCE(NULLIF(name, ''), NULLIF(push_name, ''), jid)), jid);

-- Indeks trigram (pg_trgm) untuk mempercepat pencarian teks ILIKE '%...%' tanpa full scan.
-- Jika role DB tidak memiliki hak CREATE EXTENSION, blok ini dilewati secara aman.
-- +goose StatementBegin
DO $$
BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm;
EXCEPTION WHEN insufficient_privilege THEN
    NULL;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
        CREATE INDEX IF NOT EXISTS messages_body_trgm_idx      ON messages USING gin (body gin_trgm_ops);
        CREATE INDEX IF NOT EXISTS media_filename_trgm_idx     ON media    USING gin (file_name gin_trgm_ops) WHERE file_name IS NOT NULL;
        CREATE INDEX IF NOT EXISTS chats_name_trgm_idx         ON chats    USING gin (name gin_trgm_ops) WHERE name IS NOT NULL;
        CREATE INDEX IF NOT EXISTS contacts_name_trgm_idx      ON contacts USING gin (name gin_trgm_ops) WHERE name IS NOT NULL;
        CREATE INDEX IF NOT EXISTS contacts_push_trgm_idx      ON contacts USING gin (push_name gin_trgm_ops) WHERE push_name IS NOT NULL;
        CREATE INDEX IF NOT EXISTS tickets_title_trgm_idx      ON tickets  USING gin (title gin_trgm_ops);
    END IF;
END $$;
-- +goose StatementEnd

ANALYZE;

-- +goose Down
DROP INDEX IF EXISTS tickets_title_trgm_idx;
DROP INDEX IF EXISTS contacts_push_trgm_idx;
DROP INDEX IF EXISTS contacts_name_trgm_idx;
DROP INDEX IF EXISTS chats_name_trgm_idx;
DROP INDEX IF EXISTS media_filename_trgm_idx;
DROP INDEX IF EXISTS messages_body_trgm_idx;
DROP INDEX IF EXISTS contacts_sort_idx;
DROP INDEX IF EXISTS ticket_collab_agent_idx;
DROP INDEX IF EXISTS tickets_end_message_idx;
DROP INDEX IF EXISTS tickets_assignee_idx;
DROP INDEX IF EXISTS tickets_priority_idx;
DROP INDEX IF EXISTS tickets_updated_idx;
DROP INDEX IF EXISTS chats_group_sync_idx;
DROP INDEX IF EXISTS chats_type_last_msg_idx;
DROP INDEX IF EXISTS messages_reply_wa_idx;
DROP INDEX IF EXISTS messages_chat_unread_idx;
DROP INDEX IF EXISTS messages_chat_sent_id_idx;
