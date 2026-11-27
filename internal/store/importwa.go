package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/wabackup"
)

// ImportAliases menyimpan peta @lid -> @s.whatsapp.net (jid_aliases) dan nama tampil cadangan
// dari msgstore.db ke contacts (tanpa menimpa nama buku kontak maupun push_name yang sudah ada).
func (s *Store) ImportAliases(ctx context.Context, entries []wabackup.AliasEntry) (aliasesN, contactsN int, err error) {
	if len(entries) == 0 {
		return 0, 0, nil
	}
	var aliases []gateway.JIDAlias
	seenContact := make(map[string]bool)
	var cjids, cphones, cnames []string
	for _, e := range entries {
		if e.LID != "" && e.Phone != "" {
			aliases = append(aliases, gateway.JIDAlias{LID: e.LID, Phone: e.Phone})
		}
		if e.DisplayName == "" {
			continue
		}
		target := e.Phone
		if target == "" {
			target = e.LID
		}
		if target == "" || seenContact[target] {
			continue
		}
		seenContact[target] = true
		cjids = append(cjids, target)
		cphones = append(cphones, gateway.PhoneFromJID(target))
		cnames = append(cnames, e.DisplayName)
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := upsertAliases(ctx, tx, aliases); err != nil {
		return 0, 0, err
	}
	if len(cjids) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO contacts (jid, phone, push_name)
			SELECT t.jid, NULLIF(t.phone, ''), NULLIF(t.push, '')
			FROM unnest($1::text[], $2::text[], $3::text[]) AS t(jid, phone, push)
			ON CONFLICT (jid) DO UPDATE SET
				phone      = COALESCE(contacts.phone, EXCLUDED.phone),
				push_name  = COALESCE(contacts.push_name, EXCLUDED.push_name),
				updated_at = now()`, cjids, cphones, cnames); err != nil {
			return 0, 0, fmt.Errorf("simpan nama lid backup: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return len(aliases), len(cjids), nil
}

// ImportMessages menyimpan pesan hasil backup. Pesan yang sudah ada (chat + wa_message_id sama,
// mis. dari webhook) dibiarkan apa adanya. Mengembalikan jumlah baru dan jumlah yang sudah ada.
// Tidak membuat antrean unduhan media: backup hanya berisi teks, berkas media tidak ikut.
func (s *Store) ImportMessages(ctx context.Context, msgs []wabackup.Msg) (inserted, existing int, err error) {
	if len(msgs) == 0 {
		return 0, 0, nil
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type chatInfo struct {
		typ, name string
		last      time.Time
	}
	chats := map[string]*chatInfo{}
	for _, m := range msgs {
		c := chats[m.ChatJID]
		if c == nil {
			c = &chatInfo{typ: m.ChatType}
			chats[m.ChatJID] = c
		}
		if m.ChatName != "" {
			c.name = m.ChatName
		}
		if m.SentAt.After(c.last) {
			c.last = m.SentAt
		}
	}
	ids := map[string]int64{}
	for jid, c := range chats {
		var id int64
		if err := tx.QueryRow(ctx, `
			INSERT INTO chats (jid, type, name, last_message_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (jid) DO UPDATE SET
				name = COALESCE(chats.name, EXCLUDED.name),
				last_message_at = GREATEST(chats.last_message_at, EXCLUDED.last_message_at),
				updated_at = now()
			RETURNING id`, jid, c.typ, nullable(c.name), c.last).Scan(&id); err != nil {
			return 0, 0, fmt.Errorf("upsert chat %s: %w", jid, err)
		}
		ids[jid] = id
	}

	n := len(msgs)
	chatIDs, waIDs, fromMe := make([]int64, n), make([]string, n), make([]bool, n)
	senders, senderNames := make([]*string, n), make([]*string, n)
	types, bodies, sent := make([]string, n), make([]string, n), make([]time.Time, n)
	mentionsJoined := make([]string, n)
	statuses := make([]int16, n)
	for i, m := range msgs {
		chatIDs[i], waIDs[i], fromMe[i] = ids[m.ChatJID], m.WAID, m.FromMe
		senders[i], senderNames[i] = nullable(m.SenderJID), nullable(m.SenderName)
		types[i], bodies[i], sent[i] = m.Type, m.Body, m.SentAt
		if len(m.MentionedJIDs) > 0 {
			mentionsJoined[i] = strings.Join(m.MentionedJIDs, "\x1f")
		}
		statuses[i] = int16(m.WAStatus)
	}
	err = tx.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO messages (chat_id, wa_message_id, from_me, sender_jid, sender_name, msg_type, body, mentioned_jids, wa_status, sent_at, raw)
			SELECT * FROM (
				SELECT c, w, f, s, sn, t, b,
				       CASE WHEN mj IS NULL OR mj = '' THEN '{}'::text[] ELSE string_to_array(mj, E'\x1f') END,
				       st, a, '{"source":"wa-backup"}'::jsonb
				FROM unnest($1::bigint[], $2::text[], $3::bool[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::smallint[], $10::timestamptz[])
				     AS u(c, w, f, s, sn, t, b, mj, st, a)) x
			ON CONFLICT (chat_id, wa_message_id) DO UPDATE SET
				mentioned_jids = CASE
					WHEN cardinality(messages.mentioned_jids) = 0 AND cardinality(EXCLUDED.mentioned_jids) > 0
					THEN EXCLUDED.mentioned_jids
					ELSE messages.mentioned_jids
				END,
				wa_status = GREATEST(messages.wa_status, EXCLUDED.wa_status)
			WHERE messages.wa_status < EXCLUDED.wa_status
			   OR (cardinality(messages.mentioned_jids) = 0 AND cardinality(EXCLUDED.mentioned_jids) > 0)
			RETURNING (xmax = 0) AS is_new
		)
		SELECT count(*) FILTER (WHERE is_new)::int FROM ins`,
		chatIDs, waIDs, fromMe, senders, senderNames, types, bodies, mentionsJoined, statuses, sent).Scan(&inserted)
	if err != nil {
		return 0, 0, fmt.Errorf("simpan pesan: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, 0, err
	}
	return inserted, n - inserted, nil
}

// ImportedMedia adalah metadata berkas media lokal hasil backup WhatsApp yang siap ditautkan ke pesan.
type ImportedMedia struct {
	ChatJID  string
	WAID     string
	Kind     string
	Mime     string
	FileName string
	Size     int64
	SHA      string
	Path     string
}

// FilterPendingMedia mengembalikan kunci ("chatJID\x00waID") pesan yang ada di DB
// tetapi belum memiliki lampiran media berstatus 'ok'.
func (s *Store) FilterPendingMedia(ctx context.Context, msgs []wabackup.Msg) (map[string]bool, error) {
	out := make(map[string]bool)
	if len(msgs) == 0 {
		return out, nil
	}
	cjids := make([]string, len(msgs))
	waids := make([]string, len(msgs))
	for i, m := range msgs {
		cjids[i], waids[i] = m.ChatJID, m.WAID
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT c.jid, m.wa_message_id
		FROM unnest($1::text[], $2::text[]) AS u(cjid, waid)
		JOIN chats c ON c.jid = u.cjid
		JOIN messages m ON m.chat_id = c.id AND m.wa_message_id = u.waid
		LEFT JOIN media md ON md.message_id = m.id
		WHERE md.id IS NULL OR md.status != 'ok'`, cjids, waids)
	if err != nil {
		return nil, fmt.Errorf("cek status media impor: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cjid, waid string
		if err := rows.Scan(&cjid, &waid); err != nil {
			return nil, err
		}
		out[cjid+"\x00"+waid] = true
	}
	return out, rows.Err()
}

// ImportMedia menautkan berkas media hasil backup ke pesan yang sudah tersimpan (idempoten:
// baris media yang sudah berstatus 'ok' tidak ditimpa).
func (s *Store) ImportMedia(ctx context.Context, items []ImportedMedia) (attached int, err error) {
	if len(items) == 0 {
		return 0, nil
	}
	n := len(items)
	cjids, waids, kinds := make([]string, n), make([]string, n), make([]string, n)
	mimes, fnames, shas, paths := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	sizes := make([]int64, n)
	for i, it := range items {
		cjids[i], waids[i], kinds[i] = it.ChatJID, it.WAID, it.Kind
		mimes[i], fnames[i], sizes[i], shas[i], paths[i] = it.Mime, it.FileName, it.Size, it.SHA, it.Path
	}
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO media (message_id, kind, status, mime, file_name, size_bytes, sha256, storage_path)
		SELECT m.id, u.kind, 'ok', NULLIF(u.mime, ''), NULLIF(u.fname, ''), u.sz, u.sha, u.spath
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::bigint[], $7::text[], $8::text[])
		     AS u(cjid, waid, kind, mime, fname, sz, sha, spath)
		JOIN chats c ON c.jid = u.cjid
		JOIN messages m ON m.chat_id = c.id AND m.wa_message_id = u.waid
		ON CONFLICT (message_id) DO UPDATE SET
			status = 'ok',
			kind = EXCLUDED.kind,
			mime = COALESCE(EXCLUDED.mime, media.mime),
			file_name = COALESCE(EXCLUDED.file_name, media.file_name),
			size_bytes = EXCLUDED.size_bytes,
			sha256 = EXCLUDED.sha256,
			storage_path = EXCLUDED.storage_path,
			last_error = NULL,
			updated_at = now()
		WHERE media.status != 'ok'`,
		cjids, waids, kinds, mimes, fnames, sizes, shas, paths)
	if err != nil {
		return 0, fmt.Errorf("simpan media impor: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
