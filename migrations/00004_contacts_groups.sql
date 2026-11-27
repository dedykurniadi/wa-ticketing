-- +goose Up
CREATE TABLE contacts (
    jid         TEXT PRIMARY KEY,
    phone       TEXT,          -- hanya angka, jika diketahui
    name        TEXT,          -- nama tersimpan di buku kontak (jika ada)
    push_name   TEXT,          -- nama profil WhatsApp
    picture_url TEXT,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE chats
    ADD COLUMN description   TEXT,
    ADD COLUMN owner_jid     TEXT,
    ADD COLUMN wa_created_at TIMESTAMPTZ,
    ADD COLUMN member_count  INTEGER,
    ADD COLUMN picture_url   TEXT,
    ADD COLUMN announce      BOOLEAN,   -- hanya admin yang boleh kirim pesan
    ADD COLUMN restrict_edit BOOLEAN,   -- hanya admin yang boleh ubah info grup
    ADD COLUMN synced_at     TIMESTAMPTZ;

CREATE TABLE group_members (
    chat_id    BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    member_jid TEXT        NOT NULL,
    role       TEXT        NOT NULL CHECK (role IN ('member', 'admin', 'superadmin')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, member_jid)
);

CREATE INDEX group_members_jid_idx ON group_members (member_jid);

-- +goose Down
DROP TABLE group_members;
ALTER TABLE chats
    DROP COLUMN description, DROP COLUMN owner_jid, DROP COLUMN wa_created_at,
    DROP COLUMN member_count, DROP COLUMN picture_url, DROP COLUMN announce,
    DROP COLUMN restrict_edit, DROP COLUMN synced_at;
DROP TABLE contacts;
