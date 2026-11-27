-- +goose Up
CREATE TABLE jid_aliases (
    lid_jid    TEXT        PRIMARY KEY,
    phone_jid  TEXT        NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jid_aliases_phone_idx ON jid_aliases (phone_jid);

ALTER TABLE messages
    ADD COLUMN mentioned_jids TEXT[] NOT NULL DEFAULT '{}';

-- Backfill pemetaan @lid -> @s.whatsapp.net dari payload raw pesan yang sudah tersimpan.
INSERT INTO jid_aliases (lid_jid, phone_jid)
SELECT DISTINCT lid, pn FROM (
    SELECT NULLIF(raw->'key'->>'remoteJid', '') AS lid,
           NULLIF(raw->'key'->>'remoteJidAlt', '') AS pn
    FROM messages
    UNION ALL
    SELECT NULLIF(raw->'key'->>'participant', '') AS lid,
           NULLIF(raw->'key'->>'participantAlt', '') AS pn
    FROM messages
) x
WHERE lid LIKE '%@lid' AND pn LIKE '%@s.whatsapp.net'
ON CONFLICT (lid_jid) DO UPDATE SET phone_jid = EXCLUDED.phone_jid, updated_at = now();

-- Backfill mentioned_jids dari payload raw Evolution (baik top-level contextInfo maupun di dalam message).
UPDATE messages m
SET mentioned_jids = sub.jids
FROM (
    SELECT id, ARRAY(
        SELECT DISTINCT x
        FROM jsonb_array_elements_text(
            COALESCE(
                NULLIF(NULLIF(raw->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'extendedTextMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'imageMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'videoMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'documentMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'ephemeralMessage'->'message'->'extendedTextMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'ephemeralMessage'->'message'->'imageMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                NULLIF(NULLIF(raw->'message'->'ephemeralMessage'->'message'->'videoMessage'->'contextInfo'->'mentionedJid', 'null'::jsonb), '[]'::jsonb),
                '[]'::jsonb
            )
        ) AS t(x)
        WHERE x <> ''
    ) AS jids
    FROM messages
    WHERE raw::text LIKE '%mentionedJid%'
) sub
WHERE m.id = sub.id AND cardinality(sub.jids) > 0;

-- +goose Down
ALTER TABLE messages DROP COLUMN mentioned_jids;
DROP TABLE jid_aliases;
