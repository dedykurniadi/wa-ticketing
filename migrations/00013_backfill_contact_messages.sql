-- +goose Up
-- Backfill nama dan nomor telepon pesan kontak lama dari payload JSONB (contactMessage & contactsArrayMessage).
WITH parsed AS (
    SELECT m.id,
        COALESCE(
            -- contactMessage tunggal
            (
                SELECT NULLIF(array_to_string(ARRAY[
                    COALESCE(
                        NULLIF(btrim(cm->>'displayName'), ''),
                        NULLIF(btrim(substring(vc FROM E'(?:^|\n)FN(?:;[^:\n]*)?:([^\n]+)')), '')
                    ),
                    (
                        SELECT string_agg(btrim(t[1]), ', ')
                        FROM regexp_matches(vc, E'(?:^|\n)(?:item\\d+\\.)?[Tt][Ee][Ll](?:;[^:\n]*)?:([^\n]+)', 'g') AS t
                        WHERE btrim(t[1]) <> ''
                    )
                ], ' · '), '')
                FROM (
                    SELECT cm, replace(replace(COALESCE(cm->>'vcard', ''), E'\r\n', E'\n'), E'\r', E'\n') AS vc
                    FROM (
                        SELECT COALESCE(
                            m.raw->'message'->'contactMessage',
                            m.raw->'message'->'ephemeralMessage'->'message'->'contactMessage'
                        ) AS cm
                    ) src
                    WHERE cm IS NOT NULL
                ) c
            ),
            -- contactsArrayMessage
            (
                SELECT COALESCE(
                    NULLIF((
                        SELECT string_agg(line, E'\n')
                        FROM (
                            SELECT NULLIF(array_to_string(ARRAY[
                                COALESCE(
                                    NULLIF(btrim(elem->>'displayName'), ''),
                                    NULLIF(btrim(substring(vc FROM E'(?:^|\n)FN(?:;[^:\n]*)?:([^\n]+)')), '')
                                ),
                                (
                                    SELECT string_agg(btrim(t[1]), ', ')
                                    FROM regexp_matches(vc, E'(?:^|\n)(?:item\\d+\\.)?[Tt][Ee][Ll](?:;[^:\n]*)?:([^\n]+)', 'g') AS t
                                    WHERE btrim(t[1]) <> ''
                                )
                            ], ' · '), '') AS line
                            FROM jsonb_array_elements(COALESCE(ca->'contacts', '[]'::jsonb)) AS elem,
                            LATERAL (SELECT replace(replace(COALESCE(elem->>'vcard', ''), E'\r\n', E'\n'), E'\r', E'\n') AS vc) v
                        ) sub
                        WHERE line IS NOT NULL
                    ), ''),
                    NULLIF(btrim(ca->>'displayName'), '')
                )
                FROM (
                    SELECT COALESCE(
                        m.raw->'message'->'contactsArrayMessage',
                        m.raw->'message'->'ephemeralMessage'->'message'->'contactsArrayMessage'
                    ) AS ca
                ) src
                WHERE ca IS NOT NULL
            )
        ) AS formatted
    FROM messages m
    WHERE m.msg_type = 'contact'
)
UPDATE messages m
SET body = parsed.formatted
FROM parsed
WHERE m.id = parsed.id
  AND parsed.formatted IS NOT NULL
  AND parsed.formatted <> ''
  AND (btrim(m.body) = '' OR position(' · ' in m.body) = 0);

-- +goose Down
