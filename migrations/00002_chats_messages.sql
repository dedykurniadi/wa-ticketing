-- +goose Up
CREATE TABLE chats (
    id              BIGSERIAL PRIMARY KEY,
    jid             TEXT        NOT NULL UNIQUE,
    type            TEXT        NOT NULL CHECK (type IN ('group', 'personal')),
    name            TEXT,
    last_message_at TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX chats_last_message_at_idx ON chats (last_message_at DESC NULLS LAST);

CREATE TABLE messages (
    id            BIGSERIAL PRIMARY KEY,
    chat_id       BIGINT      NOT NULL REFERENCES chats (id),
    wa_message_id TEXT        NOT NULL,
    from_me       BOOLEAN     NOT NULL,
    sender_jid    TEXT,
    sender_name   TEXT,
    msg_type      TEXT        NOT NULL,
    body          TEXT        NOT NULL DEFAULT '',
    sent_at       TIMESTAMPTZ NOT NULL,
    raw           JSONB       NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT messages_chat_wa_id_key UNIQUE (chat_id, wa_message_id)
);

-- Dipakai untuk scroll history dan filter tanggal per chat.
CREATE INDEX messages_chat_sent_idx ON messages (chat_id, sent_at);

-- +goose Down
DROP TABLE messages;
DROP TABLE chats;
