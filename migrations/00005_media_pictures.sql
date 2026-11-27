-- +goose Up
-- Foto profil kontak/grup disimpan di DB (kecil); file lampiran di disk, DB hanya metadata.
CREATE TABLE pictures (
    jid        TEXT PRIMARY KEY,
    mime       TEXT        NOT NULL,
    data       BYTEA       NOT NULL,
    sha256     TEXT        NOT NULL,
    source_url TEXT,
    fetched_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE media (
    id           BIGSERIAL PRIMARY KEY,
    message_id   BIGINT      NOT NULL UNIQUE REFERENCES messages (id) ON DELETE CASCADE,
    kind         TEXT        NOT NULL,
    status       TEXT        NOT NULL CHECK (status IN ('pending', 'ok', 'failed')),
    mime         TEXT,
    file_name    TEXT,
    size_bytes   BIGINT,
    sha256       TEXT,
    storage_path TEXT,        -- relatif terhadap MEDIA_DIR
    attempts     INTEGER     NOT NULL DEFAULT 0,
    last_error   TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX media_pending_idx ON media (id) WHERE status = 'pending';

-- pesan bermedia yang sudah ada: antrekan unduhan
INSERT INTO media (message_id, kind, status)
SELECT id, msg_type, 'pending' FROM messages
WHERE msg_type IN ('image', 'video', 'audio', 'document', 'sticker')
ON CONFLICT (message_id) DO NOTHING;

-- +goose Down
DROP TABLE media;
DROP TABLE pictures;
