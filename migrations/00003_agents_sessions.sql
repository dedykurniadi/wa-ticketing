-- +goose Up
CREATE TABLE agents (
    id            BIGSERIAL PRIMARY KEY,
    username      TEXT        NOT NULL,
    name          TEXT        NOT NULL,
    role          TEXT        NOT NULL CHECK (role IN ('cs', 'noc', 'admin')),
    password_hash TEXT        NOT NULL,
    active        BOOLEAN     NOT NULL DEFAULT true,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- username selalu disimpan huruf kecil oleh aplikasi
CREATE UNIQUE INDEX agents_username_idx ON agents (lower(username));

CREATE TABLE sessions (
    token_hash TEXT        PRIMARY KEY,
    agent_id   BIGINT      NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX sessions_expires_idx ON sessions (expires_at);

-- agent yang mengirim pesan keluar lewat aplikasi (NULL untuk pesan masuk / dari HP)
ALTER TABLE messages ADD COLUMN agent_id BIGINT REFERENCES agents (id);

-- +goose Down
ALTER TABLE messages DROP COLUMN agent_id;
DROP TABLE sessions;
DROP TABLE agents;
