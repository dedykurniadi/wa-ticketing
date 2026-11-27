-- +goose Up
-- Hapus pesan container albumMessage kosong yang sudah terlanjur tersimpan
-- (gambar/video album tersimpan sebagai pesan terpisah). Pertahankan bila sudah tertaut tiket.
DELETE FROM messages m
WHERE m.msg_type = 'albumMessage'
  AND btrim(m.body) = ''
  AND NOT EXISTS (SELECT 1 FROM ticket_messages tm WHERE tm.message_id = m.id)
  AND NOT EXISTS (SELECT 1 FROM tickets t WHERE t.end_message_id = m.id);

-- +goose Down
