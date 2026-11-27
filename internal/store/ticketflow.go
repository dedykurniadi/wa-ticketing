package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"wa-ticketing/internal/model"
)

func recordEvent(ctx context.Context, tx pgx.Tx, ticketID, agentID int64, kind string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ticket_events (ticket_id, agent_id, kind, data) VALUES ($1, $2, $3, $4::jsonb)`,
		ticketID, agentID, kind, string(b))
	if err != nil {
		return fmt.Errorf("catat riwayat: %w", err)
	}
	return nil
}

// enrichTickets mengisi kolaborator dan jumlah chat privat belum dibaca (untuk viewerID > 0).
func (s *Store) enrichTickets(ctx context.Context, ts []model.Ticket, viewerID int64) error {
	if len(ts) == 0 {
		return nil
	}
	ids := make([]int64, len(ts))
	idx := make(map[int64]int, len(ts))
	for i := range ts {
		ids[i] = ts[i].ID
		idx[ts[i].ID] = i
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT tc.ticket_id, a.id, a.name, a.role FROM ticket_collaborators tc
		JOIN agents a ON a.id = tc.agent_id WHERE tc.ticket_id = ANY($1) ORDER BY tc.added_at`, ids)
	if err != nil {
		return fmt.Errorf("kolaborator: %w", err)
	}
	for rows.Next() {
		var tid int64
		var r model.AgentRef
		if err := rows.Scan(&tid, &r.ID, &r.Name, &r.Role); err != nil {
			rows.Close()
			return err
		}
		ts[idx[tid]].Collaborators = append(ts[idx[tid]].Collaborators, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if err := s.attachTicketServices(ctx, ts); err != nil {
		return err
	}

	if viewerID < 1 {
		return nil
	}
	urows, err := s.Pool.Query(ctx, `
		SELECT th.ticket_id, count(*) FROM ticket_thread th
		LEFT JOIN ticket_thread_reads r ON r.ticket_id = th.ticket_id AND r.agent_id = $2
		WHERE th.ticket_id = ANY($1) AND th.agent_id <> $2 AND th.id > COALESCE(r.last_id, 0)
		GROUP BY th.ticket_id`, ids, viewerID)
	if err != nil {
		return fmt.Errorf("belum dibaca: %w", err)
	}
	defer urows.Close()
	for urows.Next() {
		var tid int64
		var n int
		if err := urows.Scan(&tid, &n); err != nil {
			return err
		}
		ts[idx[tid]].Unread = n
	}
	return urows.Err()
}

func validEndMessage(ctx context.Context, tx pgx.Tx, ticketID, chatID, endMessageID int64) error {
	var ok bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM messages me
			WHERE me.id = $2 AND me.chat_id = $1
			  AND (me.sent_at, me.id) >= (
				  SELECT ms.sent_at, ms.id
				  FROM ticket_messages tm JOIN messages ms ON ms.id = tm.message_id
				  WHERE tm.ticket_id = $3
				  ORDER BY ms.sent_at ASC, ms.id ASC
				  LIMIT 1
			  )
		)`, chatID, endMessageID, ticketID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return model.ErrBadEndMessage
	}
	return nil
}

// ChangeTicketStatus menerapkan perubahan status sesuai alur. Eskalasi mewajibkan catatan
// pengecekan dasar; catatan itu juga menjadi pesan pertama di chat privat tiket.
// Menyelesaikan/menutup tiket yang pernah dieskalasi mewajibkan endMessageID jika belum ditandai.
func (s *Store) ChangeTicketStatus(ctx context.Context, id, agentID int64, to, note string, endMessageID *int64) (*model.Ticket, error) {
	note = strings.TrimSpace(note)
	if to == "escalated" && utf8.RuneCountInString(note) < 5 {
		return nil, model.ErrNoteRequired
	}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var from string
	var chatID int64
	var assignee, curEnd *int64
	var escalatedAt *time.Time
	if err := tx.QueryRow(ctx,
		`SELECT status, chat_id, assignee_id, escalated_at, end_message_id FROM tickets WHERE id = $1 FOR UPDATE`, id).
		Scan(&from, &chatID, &assignee, &escalatedAt, &curEnd); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	if !model.CanTransition(from, to) {
		return nil, model.ErrBadTransition
	}

	nextEnd := curEnd
	if to == "resolved" || to == "closed" {
		if endMessageID != nil {
			if err := validEndMessage(ctx, tx, id, chatID, *endMessageID); err != nil {
				return nil, err
			}
			nextEnd = endMessageID
		} else if escalatedAt != nil && curEnd == nil {
			return nil, model.ErrEndMsgRequired
		}
	} else if to == "in_progress" && (from == "resolved" || from == "closed") {
		nextEnd = nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE tickets SET status = $2, updated_at = now(),
			closed_at      = CASE WHEN $2 IN ('resolved', 'closed') THEN COALESCE(closed_at, now()) ELSE NULL END,
			escalated_at   = CASE WHEN $2 = 'escalated' THEN now() ELSE escalated_at END,
			assignee_id    = CASE WHEN $2 = 'in_progress' AND assignee_id IS NULL THEN $3 ELSE assignee_id END,
			end_message_id = $4
		WHERE id = $1`, id, to, agentID, nextEnd); err != nil {
		return nil, fmt.Errorf("ubah status: %w", err)
	}
	kind := "status"
	if to == "escalated" {
		kind = "escalated"
	}
	evData := map[string]any{"from": from, "to": to, "note": note}
	if endMessageID != nil {
		evData["end_message_id"] = *endMessageID
	}
	if err := recordEvent(ctx, tx, id, agentID, kind, evData); err != nil {
		return nil, err
	}
	if to == "in_progress" && assignee == nil {
		if err := recordEvent(ctx, tx, id, agentID, "assigned", map[string]any{"from": nil, "to": agentID}); err != nil {
			return nil, err
		}
	}
	if to == "escalated" {
		if _, err := tx.Exec(ctx, `INSERT INTO ticket_thread (ticket_id, agent_id, body) VALUES ($1, $2, $3)`,
			id, agentID, "Eskalasi ke NOC. Pengecekan dasar helpdesk:\n"+note); err != nil {
			return nil, fmt.Errorf("pesan eskalasi: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTicket(ctx, id)
}

// SetTicketEndMessage mengatur atau mengosongkan (nil) batas pesan akhir chat tiket.
func (s *Store) SetTicketEndMessage(ctx context.Context, id, agentID int64, endMessageID *int64) (*model.Ticket, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var chatID int64
	var curEnd *int64
	if err := tx.QueryRow(ctx, `SELECT chat_id, end_message_id FROM tickets WHERE id = $1 FOR UPDATE`, id).
		Scan(&chatID, &curEnd); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	if endMessageID != nil {
		if err := validEndMessage(ctx, tx, id, chatID, *endMessageID); err != nil {
			return nil, err
		}
	}
	same := (curEnd == nil && endMessageID == nil) || (curEnd != nil && endMessageID != nil && *curEnd == *endMessageID)
	if !same {
		if _, err := tx.Exec(ctx, `UPDATE tickets SET end_message_id = $2, updated_at = now() WHERE id = $1`, id, endMessageID); err != nil {
			return nil, err
		}
		if err := recordEvent(ctx, tx, id, agentID, "end_message", map[string]any{"from": curEnd, "to": endMessageID}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) activeHelpdesk(ctx context.Context, tx pgx.Tx, agentID int64) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM agents WHERE id = $1 AND active AND role IN ('cs', 'admin')`, agentID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return model.ErrBadAgent
	}
	return nil
}

// SetAssignee mengganti penanggung jawab utama; assigneeID nil = kosongkan.
func (s *Store) SetAssignee(ctx context.Context, id, actorID int64, assigneeID *int64) (*model.Ticket, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var old *int64
	if err := tx.QueryRow(ctx, `SELECT assignee_id FROM tickets WHERE id = $1 FOR UPDATE`, id).Scan(&old); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	if assigneeID != nil {
		if err := s.activeHelpdesk(ctx, tx, *assigneeID); err != nil {
			return nil, err
		}
	}
	same := (old == nil && assigneeID == nil) || (old != nil && assigneeID != nil && *old == *assigneeID)
	if !same {
		if _, err := tx.Exec(ctx, `UPDATE tickets SET assignee_id = $2, updated_at = now() WHERE id = $1`, id, assigneeID); err != nil {
			return nil, err
		}
		// penanggung jawab utama tidak perlu juga menjadi kolaborator
		if assigneeID != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM ticket_collaborators WHERE ticket_id = $1 AND agent_id = $2`, id, *assigneeID); err != nil {
				return nil, err
			}
		}
		if err := recordEvent(ctx, tx, id, actorID, "assigned", map[string]any{"from": old, "to": assigneeID}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) AddCollaborator(ctx context.Context, id, actorID, agentID int64) (*model.Ticket, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var assignee *int64
	if err := tx.QueryRow(ctx, `SELECT assignee_id FROM tickets WHERE id = $1 FOR UPDATE`, id).Scan(&assignee); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	if err := s.activeHelpdesk(ctx, tx, agentID); err != nil {
		return nil, err
	}
	if assignee != nil && *assignee == agentID {
		return nil, model.ErrBadAgent // sudah penanggung jawab utama
	}
	tag, err := tx.Exec(ctx, `INSERT INTO ticket_collaborators (ticket_id, agent_id, added_by) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		id, agentID, actorID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() > 0 {
		if err := recordEvent(ctx, tx, id, actorID, "collaborator_added", map[string]any{"agent": agentID}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE tickets SET updated_at = now() WHERE id = $1`, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) RemoveCollaborator(ctx context.Context, id, actorID, agentID int64) (*model.Ticket, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM tickets WHERE id = $1 FOR UPDATE`, id).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM ticket_collaborators WHERE ticket_id = $1 AND agent_id = $2`, id, agentID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() > 0 {
		if err := recordEvent(ctx, tx, id, actorID, "collaborator_removed", map[string]any{"agent": agentID}); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE tickets SET updated_at = now() WHERE id = $1`, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTicket(ctx, id)
}

func (s *Store) ListHelpdeskAgents(ctx context.Context) ([]model.AgentRef, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, name, role FROM agents WHERE active AND role IN ('cs', 'admin') ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AgentRef{}
	for rows.Next() {
		var a model.AgentRef
		if err := rows.Scan(&a.ID, &a.Name, &a.Role); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) TicketEvents(ctx context.Context, id int64) ([]model.TicketEvent, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT e.id, e.ticket_id, e.agent_id, COALESCE(a.name, ''), e.kind, e.data::text, e.created_at
		FROM ticket_events e LEFT JOIN agents a ON a.id = e.agent_id
		WHERE e.ticket_id = $1 ORDER BY e.id`, id)
	if err != nil {
		return nil, fmt.Errorf("riwayat tiket: %w", err)
	}
	defer rows.Close()
	out := []model.TicketEvent{}
	for rows.Next() {
		var e model.TicketEvent
		var data string
		if err := rows.Scan(&e.ID, &e.TicketID, &e.AgentID, &e.AgentName, &e.Kind, &data, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Data = json.RawMessage(data)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, s.resolveEventNames(ctx, out)
}

// resolveEventNames menambahkan nama agen pada data kejadian assigned/collaborator_* agar
// UI (termasuk NOC yang tidak boleh membaca daftar agen) bisa menampilkan nama, bukan ID.
func (s *Store) resolveEventNames(ctx context.Context, evs []model.TicketEvent) error {
	want := map[int64]bool{}
	parsed := make([]map[string]any, len(evs))
	num := func(v any) (int64, bool) {
		f, ok := v.(float64)
		return int64(f), ok && f > 0
	}
	for i, e := range evs {
		if e.Kind != "assigned" && e.Kind != "collaborator_added" && e.Kind != "collaborator_removed" {
			continue
		}
		var m map[string]any
		if json.Unmarshal(e.Data, &m) != nil {
			continue
		}
		parsed[i] = m
		for _, k := range []string{"from", "to", "agent"} {
			if id, ok := num(m[k]); ok {
				want[id] = true
			}
		}
	}
	if len(want) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	rows, err := s.Pool.Query(ctx, `SELECT id, name FROM agents WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	names := map[int64]string{}
	for rows.Next() {
		var id int64
		var n string
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		names[id] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, m := range parsed {
		if m == nil {
			continue
		}
		for _, k := range []string{"from", "to", "agent"} {
			if id, ok := num(m[k]); ok {
				m[k+"_name"] = names[id]
			}
		}
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		evs[i].Data = b
	}
	return nil
}

// AddThreadMessage menulis ke chat privat. Hanya tiket yang sudah pernah dieskalasi.
func (s *Store) AddThreadMessage(ctx context.Context, ticketID, agentID int64, body string) (*model.ThreadMessage, error) {
	var m model.ThreadMessage
	err := s.Pool.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO ticket_thread (ticket_id, agent_id, body)
			SELECT t.id, $2, $3 FROM tickets t WHERE t.id = $1 AND t.escalated_at IS NOT NULL
			RETURNING id, ticket_id, agent_id, body, created_at
		), rd AS (
			INSERT INTO ticket_thread_reads (ticket_id, agent_id, last_id)
			SELECT ticket_id, agent_id, id FROM ins
			ON CONFLICT (ticket_id, agent_id) DO UPDATE SET last_id = GREATEST(ticket_thread_reads.last_id, EXCLUDED.last_id)
		)
		SELECT ins.id, ins.ticket_id, ins.agent_id, a.name, a.role, ins.body, ins.created_at
		FROM ins JOIN agents a ON a.id = ins.agent_id`, ticketID, agentID, body).
		Scan(&m.ID, &m.TicketID, &m.AgentID, &m.AgentName, &m.AgentRole, &m.Body, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		var one int
		if e := s.Pool.QueryRow(ctx, `SELECT 1 FROM tickets WHERE id = $1`, ticketID).Scan(&one); errors.Is(e, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, model.ErrNotEscalated
	}
	if err != nil {
		return nil, fmt.Errorf("kirim chat privat: %w", err)
	}
	return &m, nil
}

func (s *Store) ThreadMessages(ctx context.Context, ticketID, afterID int64, limit int) ([]model.ThreadMessage, error) {
	if limit < 1 || limit > 500 {
		limit = 200
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT th.id, th.ticket_id, th.agent_id, a.name, a.role, th.body, th.created_at
		FROM ticket_thread th JOIN agents a ON a.id = th.agent_id
		WHERE th.ticket_id = $1 AND th.id > $2 ORDER BY th.id LIMIT $3`, ticketID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("chat privat: %w", err)
	}
	defer rows.Close()
	out := []model.ThreadMessage{}
	for rows.Next() {
		var m model.ThreadMessage
		if err := rows.Scan(&m.ID, &m.TicketID, &m.AgentID, &m.AgentName, &m.AgentRole, &m.Body, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) MarkThreadRead(ctx context.Context, ticketID, agentID int64) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO ticket_thread_reads (ticket_id, agent_id, last_id)
		SELECT $1, $2, COALESCE(max(id), 0) FROM ticket_thread WHERE ticket_id = $1
		ON CONFLICT (ticket_id, agent_id) DO UPDATE SET last_id = GREATEST(ticket_thread_reads.last_id, EXCLUDED.last_id)`,
		ticketID, agentID)
	return err
}

// TicketChatMessages mengembalikan pesan WhatsApp pada jendela percakapan tiket
// (mulai pesan pertama yang ditautkan hingga end_message_id jika sudah ditandai).
func (s *Store) TicketChatMessages(ctx context.Context, ticketID int64, q model.MessageQuery, onlyEscalatedBadges bool) (*model.TicketChatPage, error) {
	var chatID, startID int64
	var startAt time.Time
	var endID *int64
	var endAt *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT t.chat_id,
		       COALESCE((SELECT ms.id FROM ticket_messages tm JOIN messages ms ON ms.id = tm.message_id
		                 WHERE tm.ticket_id = t.id ORDER BY ms.sent_at ASC, ms.id ASC LIMIT 1), 0),
		       COALESCE((SELECT ms.sent_at FROM ticket_messages tm JOIN messages ms ON ms.id = tm.message_id
		                 WHERE tm.ticket_id = t.id ORDER BY ms.sent_at ASC, ms.id ASC LIMIT 1), t.created_at),
		       t.end_message_id,
		       (SELECT me.sent_at FROM messages me WHERE me.id = t.end_message_id)
		FROM tickets t WHERE t.id = $1`, ticketID).
		Scan(&chatID, &startID, &startAt, &endID, &endAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("jendela chat tiket: %w", err)
	}

	page := &model.TicketChatPage{
		Messages:       []model.Message{},
		StartMessageID: startID,
		EndMessageID:   endID,
		Ended:          endID != nil,
	}
	if startID == 0 {
		return page, nil
	}

	args := []any{chatID, startAt, startID}
	where := []string{"m.chat_id = $1", "(m.sent_at, m.id) >= ($2, $3)"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	if endID != nil && endAt != nil {
		args = append(args, *endAt, *endID)
		where = append(where, fmt.Sprintf("(m.sent_at, m.id) <= ($%d, $%d)", len(args)-1, len(args)))
	}
	if q.From != nil {
		add("m.sent_at >= ?", *q.From)
	}
	if q.To != nil {
		add("m.sent_at < ?", *q.To)
	}
	if q.BeforeID > 0 {
		add("(m.sent_at, m.id) < (SELECT sent_at, id FROM messages WHERE id = ?)", q.BeforeID)
	}
	if q.AfterID > 0 {
		add("(m.sent_at, m.id) > (SELECT sent_at, id FROM messages WHERE id = ?)", q.AfterID)
	}
	if pat := likePattern(q.Query); pat != "" {
		add("(m.body ILIKE ? OR COALESCE(md.file_name, '') ILIKE ?)", pat)
	}

	limit := q.Limit
	if limit < 1 || limit > 500 {
		limit = 100
	}

	if q.AroundID > 0 {
		var targetAt time.Time
		err := s.Pool.QueryRow(ctx, `SELECT sent_at FROM messages WHERE id = $1 AND chat_id = $2`, q.AroundID, chatID).Scan(&targetAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return page, nil
		}
		if err != nil {
			return nil, fmt.Errorf("ambil target chat tiket: %w", err)
		}
		halfOlder := limit / 2
		halfNewer := limit - halfOlder
		atPos := len(args) + 1
		idPos := len(args) + 2
		cArgs := append(append([]any{}, args...), targetAt, q.AroundID)

		olderWhere := append(append([]string{}, where...), fmt.Sprintf("(m.sent_at, m.id) <= ($%d, $%d)", atPos, idPos))
		older, hasMore, err := s.queryMessageSlice(ctx, olderWhere, cArgs, "m.sent_at DESC, m.id DESC", halfOlder)
		if err != nil {
			return nil, err
		}
		reverseMessages(older)

		newerWhere := append(append([]string{}, where...), fmt.Sprintf("(m.sent_at, m.id) > ($%d, $%d)", atPos, idPos))
		newer, hasNewer, err := s.queryMessageSlice(ctx, newerWhere, cArgs, "m.sent_at ASC, m.id ASC", halfNewer)
		if err != nil {
			return nil, err
		}
		out := append(older, newer...)
		if err := s.attachTicketsFiltered(ctx, out, onlyEscalatedBadges); err != nil {
			return nil, err
		}
		page.HasMore = hasMore
		page.HasNewer = hasNewer
		page.Messages = out
		return page, nil
	}

	asc := q.Ascending || q.AfterID > 0
	order := "m.sent_at DESC, m.id DESC"
	if asc {
		order = "m.sent_at ASC, m.id ASC"
	}
	out, hasMore, err := s.queryMessageSlice(ctx, where, args, order, limit)
	if err != nil {
		return nil, err
	}
	if err := s.attachTicketsFiltered(ctx, out, onlyEscalatedBadges); err != nil {
		return nil, err
	}
	if !asc {
		reverseMessages(out)
	}
	page.HasMore = hasMore
	page.Messages = out
	return page, nil
}

// MessageVisibleToNOC memeriksa apakah suatu pesan masuk ke jendela percakapan tiket tereskalasi
// ([pesan awal .. end_message_id], atau tanpa batas akhir jika end_message_id masih NULL).
func (s *Store) MessageVisibleToNOC(ctx context.Context, chatID, messageID int64) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM messages m
			JOIN tickets t ON t.chat_id = m.chat_id
			WHERE m.id = $2 AND m.chat_id = $1
			  AND t.escalated_at IS NOT NULL
			  AND (m.sent_at, m.id) >= (
				  SELECT ms.sent_at, ms.id
				  FROM ticket_messages tm JOIN messages ms ON ms.id = tm.message_id
				  WHERE tm.ticket_id = t.id
				  ORDER BY ms.sent_at ASC, ms.id ASC
				  LIMIT 1
			  )
			  AND (
				  t.end_message_id IS NULL
				  OR (m.sent_at, m.id) <= (SELECT me.sent_at, me.id FROM messages me WHERE me.id = t.end_message_id)
			  )
		)`, chatID, messageID).Scan(&ok)
	return ok, err
}
