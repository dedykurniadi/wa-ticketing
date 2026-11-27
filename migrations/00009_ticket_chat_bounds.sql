-- +goose Up
-- Batas akhir percakapan chat untuk observer NOC. Mulai dari pesan pertama tiket,
-- sampai end_message_id (NULL = masih berlanjut / live view).
ALTER TABLE tickets
    ADD COLUMN end_message_id BIGINT REFERENCES messages (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE tickets DROP COLUMN end_message_id;
