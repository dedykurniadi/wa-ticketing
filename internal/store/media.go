package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"wa-ticketing/internal/model"
)

// ClaimMedia mengambil antrean unduhan yang siap dicoba. Percobaan ulang ditunda
// bertahap (30s x percobaan^2). attempts dinaikkan saat diambil, sehingga pekerjaan
// yang membuat proses mati tidak diulang tanpa batas.
func (s *Store) ClaimMedia(ctx context.Context, limit int) ([]model.MediaJob, error) {
	rows, err := s.Pool.Query(ctx, `
		WITH picked AS (
			SELECT id FROM media
			WHERE status = 'pending'
			  AND updated_at <= now() - interval '30 seconds' * attempts * attempts
			ORDER BY id
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		), upd AS (
			UPDATE media m SET attempts = m.attempts + 1, updated_at = now()
			FROM picked WHERE m.id = picked.id
			RETURNING m.id, m.message_id, m.kind, m.attempts - 1 AS prev_attempts
		)
		SELECT u.id, u.message_id, msg.chat_id, c.jid, msg.wa_message_id, msg.from_me, u.kind, u.prev_attempts
		FROM upd u
		JOIN messages msg ON msg.id = u.message_id
		JOIN chats c ON c.id = msg.chat_id
		ORDER BY u.id`, limit)
	if err != nil {
		return nil, fmt.Errorf("ambil antrean media: %w", err)
	}
	defer rows.Close()
	var out []model.MediaJob
	for rows.Next() {
		var j model.MediaJob
		if err := rows.Scan(&j.ID, &j.MessageID, &j.ChatID, &j.ChatJID, &j.WAMessageID, &j.FromMe, &j.Kind, &j.Attempts); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) MarkMediaOK(ctx context.Context, id int64, mime, fileName string, size int64, sha, path string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE media SET status = 'ok', mime = $2, file_name = COALESCE(NULLIF($3, ''), file_name),
		       size_bytes = $4, sha256 = $5, storage_path = $6, last_error = NULL, updated_at = now()
		WHERE id = $1`, id, mime, fileName, size, sha, path)
	return err
}

// MarkMediaFailed mencatat galat; final=true menghentikan percobaan ulang.
func (s *Store) MarkMediaFailed(ctx context.Context, id int64, errMsg string, final bool) error {
	if len(errMsg) > 500 {
		errMsg = errMsg[:500]
	}
	status := "pending"
	if final {
		status = "failed"
	}
	_, err := s.Pool.Exec(ctx,
		`UPDATE media SET status = $2, last_error = $3, updated_at = now() WHERE id = $1`, id, status, errMsg)
	return err
}

// AttachMedia mengaitkan berkas yang sudah di disk dengan pesan (lampiran keluar).
func (s *Store) AttachMedia(ctx context.Context, messageID int64, kind, mime, fileName string, size int64, sha, path string) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO media (message_id, kind, status, mime, file_name, size_bytes, sha256, storage_path)
		VALUES ($1, $2, 'ok', $3, NULLIF($4, ''), $5, $6, $7)
		ON CONFLICT (message_id) DO UPDATE SET
			status = 'ok', kind = EXCLUDED.kind, mime = EXCLUDED.mime,
			file_name = COALESCE(EXCLUDED.file_name, media.file_name),
			size_bytes = EXCLUDED.size_bytes, sha256 = EXCLUDED.sha256,
			storage_path = EXCLUDED.storage_path, last_error = NULL, updated_at = now()
		RETURNING id`, messageID, kind, mime, fileName, size, sha, path).Scan(&id)
	return id, err
}

func (s *Store) GetMedia(ctx context.Context, id int64) (*model.MediaInfo, error) {
	var mi model.MediaInfo
	var mime, fname, path *string
	var size *int64
	err := s.Pool.QueryRow(ctx, `
		SELECT id, kind, status, mime, file_name, size_bytes, storage_path FROM media WHERE id = $1`, id,
	).Scan(&mi.ID, &mi.Kind, &mi.Status, &mime, &fname, &size, &path)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("ambil media: %w", err)
	}
	if mime != nil {
		mi.Mime = *mime
	}
	if fname != nil {
		mi.FileName = *fname
	}
	if size != nil {
		mi.Size = *size
	}
	if path != nil {
		mi.Path = *path
	}
	return &mi, nil
}

// MediaInEscalatedTicket: apakah lampiran ini milik pesan yang boleh dilihat observer NOC
// (pesan tertaut langsung pada tiket tereskalasi, atau berada di jendela percakapan [awal..akhir] tiket tereskalasi).
func (s *Store) MediaInEscalatedTicket(ctx context.Context, mediaID int64) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM media md
			JOIN messages m ON m.id = md.message_id
			JOIN tickets t ON t.escalated_at IS NOT NULL
			WHERE md.id = $1
			  AND (
				  EXISTS (SELECT 1 FROM ticket_messages tm WHERE tm.ticket_id = t.id AND tm.message_id = m.id)
				  OR (
					  t.chat_id = m.chat_id
					  AND (m.sent_at, m.id) >= (
						  SELECT ms.sent_at, ms.id
						  FROM ticket_messages tms
						  JOIN messages ms ON ms.id = tms.message_id
						  WHERE tms.ticket_id = t.id
						  ORDER BY ms.sent_at ASC, ms.id ASC
						  LIMIT 1
					  )
					  AND (
						  t.end_message_id IS NULL
						  OR (m.sent_at, m.id) <= (SELECT me.sent_at, me.id FROM messages me WHERE me.id = t.end_message_id)
					  )
				  )
			  ))`, mediaID).Scan(&ok)
	return ok, err
}
