-- +goose Up
ALTER TABLE messages
    ADD COLUMN reply_to_wa_id   TEXT,
    ADD COLUMN reply_sender_jid TEXT,
    ADD COLUMN reply_type       TEXT,
    ADD COLUMN reply_body       TEXT;

-- Backfill metadata reply pesan Evolution yang sudah tersimpan di kolom raw JSONB.
WITH extracted AS (
    SELECT m.id, ci,
        COALESCE(
            NULLIF(ci->>'stanzaId', ''),
            ''
        ) AS wa_id,
        NULLIF(ci->>'participant', '') AS sender_jid,
        qm
    FROM messages m
    CROSS JOIN LATERAL (
        SELECT COALESCE(
            NULLIF(NULLIF(m.raw->'contextInfo', 'null'::jsonb), '{}'::jsonb),
            m.raw->'message'->'extendedTextMessage'->'contextInfo',
            m.raw->'message'->'imageMessage'->'contextInfo',
            m.raw->'message'->'videoMessage'->'contextInfo',
            m.raw->'message'->'audioMessage'->'contextInfo',
            m.raw->'message'->'documentMessage'->'contextInfo',
            m.raw->'message'->'stickerMessage'->'contextInfo',
            m.raw->'message'->'ephemeralMessage'->'message'->'extendedTextMessage'->'contextInfo',
            m.raw->'message'->'ephemeralMessage'->'message'->'imageMessage'->'contextInfo',
            m.raw->'message'->'ephemeralMessage'->'message'->'videoMessage'->'contextInfo'
        ) AS ci
    ) c
    CROSS JOIN LATERAL (
        SELECT COALESCE(
            ci->'quotedMessage'->'ephemeralMessage'->'message',
            ci->'quotedMessage'
        ) AS qm
    ) q
    WHERE m.raw::text LIKE '%stanzaId%'
      AND ci IS NOT NULL
      AND NULLIF(ci->>'stanzaId', '') IS NOT NULL
)
UPDATE messages m
SET reply_to_wa_id   = extracted.wa_id,
    reply_sender_jid = extracted.sender_jid,
    reply_type = CASE
        WHEN qm ? 'conversation' OR qm ? 'extendedTextMessage' THEN 'text'
        WHEN qm ? 'imageMessage' THEN 'image'
        WHEN qm ? 'videoMessage' THEN 'video'
        WHEN qm ? 'audioMessage' THEN 'audio'
        WHEN qm ? 'documentMessage' OR qm ? 'documentWithCaptionMessage' THEN 'document'
        WHEN qm ? 'stickerMessage' THEN 'sticker'
        WHEN qm ? 'locationMessage' OR qm ? 'liveLocationMessage' THEN 'location'
        WHEN qm ? 'contactMessage' OR qm ? 'contactsArrayMessage' THEN 'contact'
        WHEN qm ? 'pollCreationMessage' OR qm ? 'pollCreationMessageV2' OR qm ? 'pollCreationMessageV3' THEN 'poll'
        ELSE NULL
    END,
    reply_body = COALESCE(
        NULLIF(qm->>'conversation', ''),
        NULLIF(qm->'extendedTextMessage'->>'text', ''),
        NULLIF(qm->'imageMessage'->>'caption', ''),
        NULLIF(qm->'videoMessage'->>'caption', ''),
        NULLIF(qm->'documentMessage'->>'caption', ''),
        NULLIF(qm->'documentMessage'->>'fileName', ''),
        NULLIF(qm->'documentWithCaptionMessage'->'message'->'documentMessage'->>'caption', ''),
        NULLIF(qm->'documentWithCaptionMessage'->'message'->'documentMessage'->>'fileName', ''),
        NULLIF(qm->'locationMessage'->>'name', ''),
        NULLIF(qm->'contactMessage'->>'displayName', ''),
        NULLIF(qm->'pollCreationMessage'->>'name', ''),
        NULLIF(qm->'pollCreationMessageV3'->>'name', ''),
        ''
    )
FROM extracted
WHERE m.id = extracted.id;

-- +goose Down
ALTER TABLE messages
    DROP COLUMN reply_body,
    DROP COLUMN reply_type,
    DROP COLUMN reply_sender_jid,
    DROP COLUMN reply_to_wa_id;
