-- +goose Up
CREATE TABLE ticket_categories (
    id     SERIAL PRIMARY KEY,
    name   TEXT    NOT NULL UNIQUE,
    active BOOLEAN NOT NULL DEFAULT true
);
INSERT INTO ticket_categories (name) VALUES ('Gangguan'), ('Billing'), ('Permintaan'), ('Lainnya');

-- Penomoran per tahun: T-2026-0001. Dinaikkan dalam transaksi pembuatan tiket.
CREATE TABLE ticket_counters (
    year INTEGER PRIMARY KEY,
    last INTEGER NOT NULL
);

CREATE TABLE tickets (
    id          BIGSERIAL PRIMARY KEY,
    number      TEXT        NOT NULL UNIQUE,
    chat_id     BIGINT      NOT NULL REFERENCES chats (id),
    title       TEXT        NOT NULL,
    description TEXT        NOT NULL DEFAULT '',
    status      TEXT        NOT NULL DEFAULT 'open'
                CHECK (status IN ('open', 'in_progress', 'resolved', 'closed')),
    priority    TEXT        NOT NULL DEFAULT 'normal'
                CHECK (priority IN ('low', 'normal', 'high', 'urgent')),
    category_id INTEGER     REFERENCES ticket_categories (id),
    created_by  BIGINT      NOT NULL REFERENCES agents (id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at   TIMESTAMPTZ
);
CREATE INDEX tickets_chat_idx   ON tickets (chat_id, created_at DESC);
CREATE INDEX tickets_status_idx ON tickets (status, updated_at DESC);

-- Pesan WhatsApp aktual yang menjadi dasar tiket. wa_message_id disalin agar tetap
-- terlacak walau baris pesan kelak dipindah/diimpor ulang. Satu pesan boleh banyak tiket.
CREATE TABLE ticket_messages (
    ticket_id     BIGINT      NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    message_id    BIGINT      NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    wa_message_id TEXT        NOT NULL,
    added_by      BIGINT      NOT NULL REFERENCES agents (id),
    added_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ticket_id, message_id)
);
CREATE INDEX ticket_messages_msg_idx ON ticket_messages (message_id);

-- +goose Down
DROP TABLE ticket_messages;
DROP TABLE tickets;
DROP TABLE ticket_counters;
DROP TABLE ticket_categories;
