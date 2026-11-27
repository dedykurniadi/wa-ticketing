-- +goose Up
CREATE TABLE customers (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL,
    pic_name   TEXT        NOT NULL DEFAULT '',
    pic_phone  TEXT        NOT NULL DEFAULT '',
    notes      TEXT        NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX customers_name_uq ON customers (lower(name));

-- Layanan milik pelanggan. code = ID layanan/sirkuit (unik). Tidak dihapus, hanya dinonaktifkan,
-- karena tiket lama merujuknya.
CREATE TABLE services (
    id          BIGSERIAL PRIMARY KEY,
    customer_id BIGINT      NOT NULL REFERENCES customers (id),
    code        TEXT        NOT NULL,
    kind        TEXT        NOT NULL DEFAULT '',
    bandwidth   TEXT        NOT NULL DEFAULT '',
    location    TEXT        NOT NULL DEFAULT '',
    ip_address  TEXT        NOT NULL DEFAULT '',
    device      TEXT        NOT NULL DEFAULT '',
    notes       TEXT        NOT NULL DEFAULT '',
    active      BOOLEAN     NOT NULL DEFAULT true,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX services_code_uq ON services (lower(code));
CREATE INDEX services_customer_idx ON services (customer_id);

-- Chat (grup/personal) <-> layanan: banyak ke banyak.
CREATE TABLE chat_services (
    chat_id    BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    service_id BIGINT      NOT NULL REFERENCES services (id),
    linked_by  BIGINT      NOT NULL REFERENCES agents (id),
    linked_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, service_id)
);
CREATE INDEX chat_services_service_idx ON chat_services (service_id);

-- Layanan yang bermasalah pada suatu tiket (dibaca NOC).
CREATE TABLE ticket_services (
    ticket_id  BIGINT      NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    service_id BIGINT      NOT NULL REFERENCES services (id),
    added_by   BIGINT      NOT NULL REFERENCES agents (id),
    added_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ticket_id, service_id)
);
CREATE INDEX ticket_services_service_idx ON ticket_services (service_id);

-- +goose Down
DROP TABLE ticket_services;
DROP TABLE chat_services;
DROP TABLE services;
DROP TABLE customers;
