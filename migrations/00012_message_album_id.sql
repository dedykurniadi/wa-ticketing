-- +goose Up
ALTER TABLE messages ADD COLUMN album_id TEXT;

-- Backfill ID album induk pada gambar/video lama dari payload JSONB Evolution/Baileys.
UPDATE messages
SET album_id = COALESCE(
    NULLIF(raw #>> '{message,messageContextInfo,messageAssociation,parentMessageKey,id}', ''),
    NULLIF(raw #>> '{message,ephemeralMessage,message,messageContextInfo,messageAssociation,parentMessageKey,id}', '')
)
WHERE msg_type IN ('image', 'video')
  AND album_id IS NULL
  AND COALESCE(
      NULLIF(raw #>> '{message,messageContextInfo,messageAssociation,parentMessageKey,id}', ''),
      NULLIF(raw #>> '{message,ephemeralMessage,message,messageContextInfo,messageAssociation,parentMessageKey,id}', '')
  ) IS NOT NULL;

-- +goose Down
ALTER TABLE messages DROP COLUMN album_id;
