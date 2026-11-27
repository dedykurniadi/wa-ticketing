package wabackup

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Msg adalah satu pesan hasil bacaan msgstore.db dalam bentuk yang dipakai aplikasi.
type Msg struct {
	ChatJID    string
	ChatType   string // group | personal
	ChatName   string
	WAID       string // key_id WhatsApp = id pesan yang sama dengan webhook Evolution
	FromMe     bool
	SenderJID  string
	SenderName string
	Type       string // text, image, video, audio, document, sticker, location, contact
	Body       string
	WAStatus   int // 0=unknown, 1=sent, 2=delivered, 3=read, 4=played
	SentAt        time.Time
	MentionedJIDs []string
	MediaPath     string // path relatif dari folder WhatsApp/Media di msgstore (jika ada)
	MediaMime     string
	MediaName     string
}

// AliasEntry menyimpan pemetaan JID @lid -> nomor telepon dan nama tampilnya dari msgstore.db.
type AliasEntry struct {
	LID         string
	Phone       string
	DisplayName string
}

// Row: baris mentah dari query (dipisah agar pemetaan bisa diuji tanpa driver SQLite).
type Row struct {
	ChatJID, ChatSubject, KeyID, SenderJID, SenderName, Body string
	MediaPath, MediaMime, MediaName                          string
	FromMe                                                   bool
	HasReceipt, HasRead, HasPlayed                           bool
	TimestampMS                                              int64
	MessageType                                              int64
	Status                                                   int64
}

// Stats menghitung pesan yang terbaca, dipetakan dari LID, dan dilewati menurut alasan.
type Stats struct {
	Read      int
	MappedLID int
	Skipped   map[string]int
}

var typeNames = map[int64]string{
	0: "text", 1: "image", 2: "audio", 3: "video", 4: "contact", 5: "location", 9: "document",
	13: "video", 16: "location", 20: "sticker",
}

// Convert memetakan baris ke Msg; skip != "" berarti baris dilewati (alasannya).
func Convert(r Row) (m Msg, skip string) {
	jid := strings.TrimSpace(r.ChatJID)
	switch {
	case strings.HasSuffix(jid, "@g.us"):
		m.ChatType = "group"
	case strings.HasSuffix(jid, "@s.whatsapp.net"):
		m.ChatType = "personal"
	case strings.HasSuffix(jid, "@lid"):
		return m, "chat berbasis LID (nomor tidak diketahui)"
	default:
		return m, "bukan chat grup/personal (status, broadcast, newsletter)"
	}
	t, ok := typeNames[r.MessageType]
	if !ok {
		return m, "tipe pesan sistem/lainnya"
	}
	if r.KeyID == "" {
		return m, "tanpa id pesan"
	}
	if r.TimestampMS <= 0 {
		return m, "tanpa waktu"
	}
	m = Msg{
		ChatJID:   jid,
		ChatType:  m.ChatType,
		WAID:      r.KeyID,
		FromMe:    r.FromMe,
		Type:      t,
		Body:      r.Body,
		WAStatus:  mapAndroidWAStatus(r.FromMe, r.Status, r.HasReceipt, r.HasRead, r.HasPlayed),
		SentAt:    time.UnixMilli(r.TimestampMS).UTC(),
		MediaPath: strings.TrimSpace(r.MediaPath),
		MediaMime: strings.TrimSpace(r.MediaMime),
		MediaName: strings.TrimSpace(r.MediaName),
	}
	if m.ChatType == "group" {
		m.ChatName = strings.TrimSpace(r.ChatSubject)
	} else {
		m.ChatName = strings.TrimSpace(r.SenderName)
	}
	if !r.FromMe {
		m.SenderJID = strings.TrimSpace(r.SenderJID)
		m.SenderName = strings.TrimSpace(r.SenderName)
		if m.SenderJID == "" && m.ChatType == "personal" {
			m.SenderJID = jid
		}
	}
	return m, ""
}

// Options membatasi bacaan: since inklusif, until eksklusif (zero = tanpa batas); Chats kosong = semua.
type Options struct {
	Since, Until time.Time
	Chats        map[string]bool
}

func mapAndroidWAStatus(fromMe bool, status int64, hasReceipt, hasRead, hasPlayed bool) int {
	if !fromMe {
		return 0
	}
	var lv int
	switch status {
	case 4:
		lv = 1
	case 5, 11, 12:
		lv = 2
	case 13:
		lv = 3
	case 8, 10:
		lv = 4
	}
	if hasReceipt && lv < 2 {
		lv = 2
	}
	if hasRead && lv < 3 {
		lv = 3
	}
	if hasPlayed && lv < 4 {
		lv = 4
	}
	return lv
}

func hasTable(ctx context.Context, db *sql.DB, name string) bool {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name = ?`, name).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func hasTableColumn(ctx context.Context, db *sql.DB, table, col string) bool {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt sql.NullString
		var pk int
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == col {
			return true
		}
	}
	return false
}

// ReadAliases membaca pemetaan @lid -> @s.whatsapp.net (jid_map) dan nama tampil (lid_display_name)
// dari msgstore.db bila tabel terkait tersedia.
func ReadAliases(ctx context.Context, db *sql.DB) ([]AliasEntry, error) {
	if !hasTable(ctx, db, "jid") {
		return nil, nil
	}
	hasMap := hasTable(ctx, db, "jid_map")
	hasDisp := hasTable(ctx, db, "lid_display_name")
	if !hasMap && !hasDisp {
		return nil, nil
	}
	phoneExpr := "''"
	dispExpr := "''"
	var joins, conds []string
	if hasMap {
		phoneExpr = "COALESCE(pj.raw_string, '')"
		joins = append(joins,
			"LEFT JOIN jid_map jm ON jm.lid_row_id = lj._id",
			"LEFT JOIN jid pj ON pj._id = jm.jid_row_id")
		conds = append(conds, "pj.raw_string LIKE '%@s.whatsapp.net'")
	}
	if hasDisp {
		dispExpr = "COALESCE(ld.display_name, '')"
		joins = append(joins, "LEFT JOIN lid_display_name ld ON ld.lid_row_id = lj._id")
		conds = append(conds, "COALESCE(ld.display_name, '') <> ''")
	}
	q := fmt.Sprintf(`
		SELECT lj.raw_string, %s, %s
		FROM jid lj
		%s
		WHERE lj.raw_string LIKE '%%@lid' AND (%s)`,
		phoneExpr, dispExpr, strings.Join(joins, "\n\t\t"), strings.Join(conds, " OR "))
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("baca alias lid: %w", err)
	}
	defer rows.Close()
	var out []AliasEntry
	for rows.Next() {
		var e AliasEntry
		if err := rows.Scan(&e.LID, &e.Phone, &e.DisplayName); err != nil {
			return nil, err
		}
		e.LID = strings.TrimSpace(e.LID)
		e.Phone = strings.TrimSpace(e.Phone)
		e.DisplayName = strings.TrimSpace(e.DisplayName)
		if !strings.HasSuffix(e.Phone, "@s.whatsapp.net") {
			e.Phone = ""
		}
		if e.Phone != "" || e.DisplayName != "" {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func buildQuery(ctx context.Context, db *sql.DB) string {
	chatJID := "cj.raw_string"
	senderJID := "COALESCE(sj.raw_string, '')"
	senderName := "''"
	body := "COALESCE(m.text_data, '')"
	mediaCols := "'', '', ''"
	statusCol := "0"
	receiptCols := "0, 0, 0"
	joins := ""

	mentionsExpr := "''"

	if hasTableColumn(ctx, db, "message", "status") {
		statusCol = "COALESCE(m.status, 0)"
	}
	if hasTable(ctx, db, "message_mentions") &&
		hasTableColumn(ctx, db, "message_mentions", "message_row_id") &&
		hasTableColumn(ctx, db, "message_mentions", "jid_row_id") {
		mentionsExpr = "COALESCE(mmn.jids, '')"
		joins += `
			LEFT JOIN (
				SELECT mmn.message_row_id, group_concat(mj.raw_string, char(31)) AS jids
				FROM message_mentions mmn
				JOIN jid mj ON mj._id = mmn.jid_row_id
				GROUP BY mmn.message_row_id
			) mmn ON mmn.message_row_id = m._id`
	}
	if hasTable(ctx, db, "jid_map") {
		chatJID = "COALESCE(pcj.raw_string, cj.raw_string)"
		senderJID = "COALESCE(psj.raw_string, sj.raw_string, '')"
		joins += `
			LEFT JOIN jid_map cjm ON cjm.lid_row_id = cj._id
			LEFT JOIN jid pcj ON pcj._id = cjm.jid_row_id
			LEFT JOIN jid_map sjm ON sjm.lid_row_id = sj._id
			LEFT JOIN jid psj ON psj._id = sjm.jid_row_id`
	}
	if hasTable(ctx, db, "lid_display_name") {
		senderName = "COALESCE(NULLIF(sld.display_name, ''), NULLIF(cld.display_name, ''), '')"
		joins += `
			LEFT JOIN lid_display_name cld ON cld.lid_row_id = cj._id
			LEFT JOIN lid_display_name sld ON sld.lid_row_id = sj._id`
	}
	if hasTable(ctx, db, "message_media") {
		body = "COALESCE(NULLIF(m.text_data, ''), NULLIF(mm.media_caption, ''), '')"
		mediaCols = "COALESCE(mm.file_path, ''), COALESCE(mm.mime_type, ''), COALESCE(mm.media_name, '')"
		joins += `
			LEFT JOIN message_media mm ON mm.message_row_id = m._id`
	}
	if hasTable(ctx, db, "receipt_user") {
		receiptCols = "COALESCE(ru.has_rcpt, 0), COALESCE(ru.has_read, 0), COALESCE(ru.has_play, 0)"
		joins += `
			LEFT JOIN (
				SELECT message_row_id,
				       max(CASE WHEN COALESCE(receipt_timestamp, 0) > 0 THEN 1 ELSE 0 END) AS has_rcpt,
				       max(CASE WHEN COALESCE(read_timestamp, 0) > 0 THEN 1 ELSE 0 END) AS has_read,
				       max(CASE WHEN COALESCE(played_timestamp, 0) > 0 THEN 1 ELSE 0 END) AS has_play
				FROM receipt_user
				GROUP BY message_row_id
			) ru ON ru.message_row_id = m._id`
	}

	return fmt.Sprintf(`
		SELECT %s, COALESCE(c.subject, ''), COALESCE(m.key_id, ''), m.from_me, %s, %s,
		       COALESCE(m.timestamp, 0), COALESCE(m.message_type, -1), %s, %s, %s, %s, cj.raw_string, %s
		FROM message m
		JOIN chat c ON c._id = m.chat_row_id
		JOIN jid cj ON cj._id = c.jid_row_id
		LEFT JOIN jid sj ON sj._id = m.sender_jid_row_id%s
		WHERE m.timestamp >= ? AND m.timestamp < ?
		ORDER BY m.timestamp, m._id`, chatJID, senderJID, senderName, statusCol, receiptCols, body, mediaCols, mentionsExpr, joins)
}

// Read membaca semua pesan yang cocok dan memanggil fn untuk yang valid.
func Read(ctx context.Context, db *sql.DB, opt Options, fn func(Msg) error) (Stats, error) {
	st := Stats{Skipped: map[string]int{}}
	lo, hi := int64(0), int64(1)<<62
	if !opt.Since.IsZero() {
		lo = opt.Since.UnixMilli()
	}
	if !opt.Until.IsZero() {
		hi = opt.Until.UnixMilli()
	}
	rows, err := db.QueryContext(ctx, buildQuery(ctx, db), lo, hi)
	if err != nil {
		return st, fmt.Errorf("baca msgstore (skema WhatsApp terlalu lama/berbeda?): %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r Row
		var fromMe, hasRcpt, hasRead, hasPlay int64
		var rawChatJID, rawMentions string
		if err := rows.Scan(&r.ChatJID, &r.ChatSubject, &r.KeyID, &fromMe, &r.SenderJID, &r.SenderName,
			&r.TimestampMS, &r.MessageType, &r.Status, &hasRcpt, &hasRead, &hasPlay,
			&r.Body, &r.MediaPath, &r.MediaMime, &r.MediaName, &rawChatJID, &rawMentions); err != nil {
			return st, err
		}
		r.FromMe = fromMe != 0
		r.HasReceipt = hasRcpt != 0
		r.HasRead = hasRead != 0
		r.HasPlayed = hasPlay != 0
		if len(opt.Chats) > 0 && !opt.Chats[r.ChatJID] {
			continue
		}
		st.Read++
		m, skip := Convert(r)
		if skip != "" {
			st.Skipped[skip]++
			continue
		}
		if rawMentions != "" {
			for _, mj := range strings.Split(rawMentions, "\x1f") {
				mj = strings.TrimSpace(mj)
				if mj != "" {
					m.MentionedJIDs = append(m.MentionedJIDs, mj)
				}
			}
		}
		if strings.HasSuffix(strings.TrimSpace(rawChatJID), "@lid") {
			st.MappedLID++
		}
		if err := fn(m); err != nil {
			return st, err
		}
	}
	return st, rows.Err()
}
