-- +goose Up
-- Status pengiriman/baca pesan WhatsApp (0=unknown, 1=sent, 2=delivered, 3=read, 4=played).
ALTER TABLE messages
    ADD COLUMN wa_status SMALLINT NOT NULL DEFAULT 0;

-- Penanda batas pesan terbaca di app (shared & per agen) serta batas read-receipt yang sudah dikirim ke WA.
ALTER TABLE chats
    ADD COLUMN shared_read_id BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN wa_read_id     BIGINT NOT NULL DEFAULT 0;

-- Inisialisasi baseline pesan lama agar histori yang sudah ada tidak dianggap belum dibaca
-- maupun mengirim read receipt massal ke WhatsApp.
UPDATE chats c
SET shared_read_id = COALESCE((SELECT max(m.id) FROM messages m WHERE m.chat_id = c.id), 0),
    wa_read_id     = COALESCE((SELECT max(m.id) FROM messages m WHERE m.chat_id = c.id AND NOT m.from_me), 0);

CREATE TABLE chat_reads (
    chat_id      BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    agent_id     BIGINT      NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    last_read_id BIGINT      NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, agent_id)
);

CREATE TABLE app_settings (
    key        TEXT        PRIMARY KEY,
    value      TEXT        NOT NULL,
    updated_by BIGINT      REFERENCES agents (id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO app_settings (key, value) VALUES
    ('unread_mode', 'shared'),
    ('read_receipt_mode', 'on_reply')
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DROP TABLE app_settings;
DROP TABLE chat_reads;
ALTER TABLE chats DROP COLUMN wa_read_id, DROP COLUMN shared_read_id;
ALTER TABLE messages DROP COLUMN wa_status;
