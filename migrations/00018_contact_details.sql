-- +goose Up
ALTER TABLE contacts
    ADD COLUMN IF NOT EXISTS name_locked BOOLEAN     NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS email       TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS city        TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS bio         TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS customer_id BIGINT      REFERENCES customers (id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS tags        TEXT[]      NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS created_at  TIMESTAMPTZ NOT NULL DEFAULT now();

CREATE INDEX IF NOT EXISTS contacts_customer_idx ON contacts (customer_id) WHERE customer_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS contact_notes (
    id          BIGSERIAL   PRIMARY KEY,
    contact_jid TEXT        NOT NULL REFERENCES contacts (jid) ON DELETE CASCADE,
    agent_id    BIGINT      NOT NULL REFERENCES agents (id),
    body        TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS contact_notes_jid_idx ON contact_notes (contact_jid, id DESC);

-- +goose Down
DROP TABLE IF EXISTS contact_notes;
DROP INDEX IF EXISTS contacts_customer_idx;
ALTER TABLE contacts
    DROP COLUMN IF EXISTS created_at,
    DROP COLUMN IF EXISTS tags,
    DROP COLUMN IF EXISTS customer_id,
    DROP COLUMN IF EXISTS bio,
    DROP COLUMN IF EXISTS city,
    DROP COLUMN IF EXISTS email,
    DROP COLUMN IF EXISTS name_locked;
