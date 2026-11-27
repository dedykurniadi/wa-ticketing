-- +goose Up
-- Alur: open -> in_progress -> escalated (NOC observer) -> resolved -> closed.
ALTER TABLE tickets DROP CONSTRAINT tickets_status_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_status_check
    CHECK (status IN ('open', 'in_progress', 'escalated', 'resolved', 'closed'));
ALTER TABLE tickets
    ADD COLUMN assignee_id  BIGINT REFERENCES agents (id),
    ADD COLUMN escalated_at TIMESTAMPTZ;   -- terakhir dieskalasi; NOC hanya melihat tiket yang pernah dieskalasi

-- Kolaborator selain penanggung jawab utama (assignee_id).
CREATE TABLE ticket_collaborators (
    ticket_id BIGINT      NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    agent_id  BIGINT      NOT NULL REFERENCES agents (id),
    added_by  BIGINT      NOT NULL REFERENCES agents (id),
    added_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ticket_id, agent_id)
);

-- Riwayat kejadian per tiket (hanya ditambah, tidak diubah).
CREATE TABLE ticket_events (
    id         BIGSERIAL PRIMARY KEY,
    ticket_id  BIGINT      NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    agent_id   BIGINT      REFERENCES agents (id),
    kind       TEXT        NOT NULL,
    data       JSONB       NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ticket_events_ticket_idx ON ticket_events (ticket_id, id);

-- Chat privat internal (helpdesk <-> NOC) milik tiket. Tidak pernah dikirim ke WhatsApp.
CREATE TABLE ticket_thread (
    id         BIGSERIAL PRIMARY KEY,
    ticket_id  BIGINT      NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    agent_id   BIGINT      NOT NULL REFERENCES agents (id),
    body       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ticket_thread_ticket_idx ON ticket_thread (ticket_id, id);

CREATE TABLE ticket_thread_reads (
    ticket_id BIGINT NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    agent_id  BIGINT NOT NULL REFERENCES agents (id),
    last_id   BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (ticket_id, agent_id)
);

-- tiket yang sudah ada mendapat kejadian "created"
INSERT INTO ticket_events (ticket_id, agent_id, kind, data, created_at)
SELECT id, created_by, 'created', '{}', created_at FROM tickets;

-- +goose Down
DROP TABLE ticket_thread_reads;
DROP TABLE ticket_thread;
DROP TABLE ticket_events;
DROP TABLE ticket_collaborators;
ALTER TABLE tickets DROP COLUMN escalated_at, DROP COLUMN assignee_id;
UPDATE tickets SET status = 'in_progress' WHERE status = 'escalated';
ALTER TABLE tickets DROP CONSTRAINT tickets_status_check;
ALTER TABLE tickets ADD CONSTRAINT tickets_status_check
    CHECK (status IN ('open', 'in_progress', 'resolved', 'closed'));
