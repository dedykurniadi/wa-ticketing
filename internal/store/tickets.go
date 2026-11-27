package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"wa-ticketing/internal/model"
)

const ticketSelect = `
	SELECT t.id, t.number, t.chat_id, COALESCE(NULLIF(c.name, ''), NULLIF(ct.name, ''), NULLIF(ct.push_name, ''), ''),
	       c.jid, c.type, t.title, t.description, t.status, t.priority, t.category_id, COALESCE(tc.name, ''),
	       t.created_by, COALESCE(a.name, ''), t.created_at, t.updated_at, t.closed_at,
	       (SELECT count(*) FROM ticket_messages tm WHERE tm.ticket_id = t.id),
	       t.assignee_id, COALESCE(asg.name, ''), t.escalated_at,
	       COALESCE((SELECT m.id FROM ticket_messages tm JOIN messages m ON m.id = tm.message_id
	                 WHERE tm.ticket_id = t.id ORDER BY m.sent_at ASC, m.id ASC LIMIT 1), 0),
	       t.end_message_id
	FROM tickets t
	JOIN chats c ON c.id = t.chat_id
	LEFT JOIN contacts ct ON ct.jid = c.jid
	LEFT JOIN ticket_categories tc ON tc.id = t.category_id
	LEFT JOIN agents a ON a.id = t.created_by
	LEFT JOIN agents asg ON asg.id = t.assignee_id`

func scanTicket(row pgx.Row) (model.Ticket, error) {
	var t model.Ticket
	err := row.Scan(&t.ID, &t.Number, &t.ChatID, &t.ChatName, &t.ChatJID, &t.ChatType, &t.Title, &t.Description,
		&t.Status, &t.Priority, &t.CategoryID, &t.Category, &t.CreatedBy, &t.CreatedName,
		&t.CreatedAt, &t.UpdatedAt, &t.ClosedAt, &t.MessageCount, &t.AssigneeID, &t.AssigneeName, &t.EscalatedAt,
		&t.StartMessageID, &t.EndMessageID)
	t.Collaborators = []model.AgentRef{}
	t.NextStatuses = model.NextStatuses(t.Status)
	return t, err
}

func (s *Store) TicketCategories(ctx context.Context) ([]model.TicketCategory, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, name FROM ticket_categories WHERE active ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.TicketCategory{}
	for rows.Next() {
		var c model.TicketCategory
		if err := rows.Scan(&c.ID, &c.Name); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CreateTicket membuat tiket + menautkan pesan dalam satu transaksi.
// Setiap pesan harus milik chat yang sama.
func (s *Store) CreateTicket(ctx context.Context, n model.NewTicket) (*model.Ticket, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("mulai transaksi: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var last int
	if err := tx.QueryRow(ctx, `
		INSERT INTO ticket_counters (year, last) VALUES ($1, 1)
		ON CONFLICT (year) DO UPDATE SET last = ticket_counters.last + 1
		RETURNING last`, n.Year).Scan(&last); err != nil {
		return nil, fmt.Errorf("nomor tiket: %w", err)
	}
	number := fmt.Sprintf("T-%d-%04d", n.Year, last)

	if n.CategoryID != nil {
		if err := activeCategory(ctx, tx, *n.CategoryID); err != nil {
			return nil, err
		}
	}

	var id int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO tickets (number, chat_id, title, description, priority, category_id, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		number, n.ChatID, n.Title, n.Description, n.Priority, n.CategoryID, n.AgentID).Scan(&id); err != nil {
		return nil, fmt.Errorf("buat tiket: %w", err)
	}
	if _, err := linkMessages(ctx, tx, id, n.ChatID, n.MessageIDs, n.AgentID); err != nil {
		return nil, err
	}
	svcIDs, err := pickServices(ctx, tx, n.ChatID, n.ServiceIDs)
	if err != nil {
		return nil, err
	}
	if _, err := addTicketServices(ctx, tx, id, n.AgentID, svcIDs); err != nil {
		return nil, err
	}
	if err := recordEvent(ctx, tx, id, n.AgentID, "created", map[string]any{"messages": len(uniqueIDs(n.MessageIDs))}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return s.GetTicket(ctx, id)
}

// linkMessages menautkan pesan ke tiket; pesan di luar chat tiket ditolak.
func linkMessages(ctx context.Context, tx pgx.Tx, ticketID, chatID int64, ids []int64, agentID int64) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var ok int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM messages WHERE chat_id = $1 AND id = ANY($2)`, chatID, ids).Scan(&ok); err != nil {
		return 0, fmt.Errorf("cek pesan: %w", err)
	}
	if ok != len(uniqueIDs(ids)) {
		return 0, model.ErrBadMessages
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO ticket_messages (ticket_id, message_id, wa_message_id, added_by)
		SELECT $1, m.id, m.wa_message_id, $4 FROM messages m WHERE m.chat_id = $2 AND m.id = ANY($3)
		ON CONFLICT DO NOTHING`, ticketID, chatID, ids, agentID)
	if err != nil {
		return 0, fmt.Errorf("tautkan pesan: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func uniqueIDs(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func (s *Store) LinkTicketMessages(ctx context.Context, ticketID int64, ids []int64, agentID int64) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var chatID int64
	if err := tx.QueryRow(ctx, `SELECT chat_id FROM tickets WHERE id = $1 FOR UPDATE`, ticketID).Scan(&chatID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return model.ErrNotFound
		}
		return err
	}
	added, err := linkMessages(ctx, tx, ticketID, chatID, ids, agentID)
	if err != nil {
		return err
	}
	if added > 0 {
		if err := recordEvent(ctx, tx, ticketID, agentID, "messages_linked", map[string]any{"messages": added}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tickets SET updated_at = now() WHERE id = $1`, ticketID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) GetTicket(ctx context.Context, id int64) (*model.Ticket, error) {
	t, err := scanTicket(s.Pool.QueryRow(ctx, ticketSelect+` WHERE t.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("ambil tiket: %w", err)
	}
	one := []model.Ticket{t}
	if err := s.enrichTickets(ctx, one, 0); err != nil {
		return nil, err
	}
	return &one[0], nil
}

func (s *Store) TicketDetail(ctx context.Context, id, viewerID int64) (*model.TicketDetail, error) {
	t, err := s.GetTicket(ctx, id)
	if err != nil {
		return nil, err
	}
	if viewerID > 0 {
		one := []model.Ticket{*t}
		if err := s.enrichTickets(ctx, one, viewerID); err != nil {
			return nil, err
		}
		t = &one[0]
	}
	rows, err := s.Pool.Query(ctx, messageSelect+`
		JOIN ticket_messages tmx ON tmx.message_id = m.id AND tmx.ticket_id = $1
		ORDER BY m.sent_at, m.id`, id)
	if err != nil {
		return nil, fmt.Errorf("pesan tiket: %w", err)
	}
	defer rows.Close()
	d := &model.TicketDetail{Ticket: *t, Messages: []model.Message{}}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		d.Messages = append(d.Messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := s.attachTickets(ctx, d.Messages); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *Store) ListTickets(ctx context.Context, q model.TicketQuery) ([]model.Ticket, error) {
	args := []any{}
	where := []string{"true"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	switch q.Status {
	case "":
	case "active":
		where = append(where, "t.status IN ('open', 'in_progress', 'escalated')")
	default:
		add("t.status = ?", q.Status)
	}
	if q.Priority != "" {
		add("t.priority = ?", q.Priority)
	}
	if q.ChatID > 0 {
		add("t.chat_id = ?", q.ChatID)
	}
	if q.MineAgentID > 0 {
		add("(t.assignee_id = ? OR EXISTS (SELECT 1 FROM ticket_collaborators tc WHERE tc.ticket_id = t.id AND tc.agent_id = ?))", q.MineAgentID)
	}
	if q.OnlyEscalated {
		where = append(where, "t.escalated_at IS NOT NULL")
	}
	if q.ServiceID > 0 {
		add("EXISTS (SELECT 1 FROM ticket_services xs WHERE xs.ticket_id = t.id AND xs.service_id = ?)", q.ServiceID)
	}
	if qs := strings.TrimSpace(q.Q); qs != "" {
		add(`(t.number ILIKE '%' || ? || '%' OR t.title ILIKE '%' || ? || '%' OR c.name ILIKE '%' || ? || '%'
			OR EXISTS (SELECT 1 FROM ticket_services xs JOIN services xv ON xv.id = xs.service_id
			           JOIN customers xc ON xc.id = xv.customer_id
			           WHERE xs.ticket_id = t.id AND (xv.code ILIKE '%' || ? || '%' OR xc.name ILIKE '%' || ? || '%')))`,
			likeEscaper.Replace(qs))
	}
	limit := q.Limit
	if limit < 1 || limit > 500 {
		limit = 100
	}
	args = append(args, limit)
	sql := ticketSelect + " WHERE " + strings.Join(where, " AND ") +
		fmt.Sprintf(" ORDER BY t.updated_at DESC, t.id DESC LIMIT $%d", len(args))
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("daftar tiket: %w", err)
	}
	defer rows.Close()
	out := []model.Ticket{}
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := s.enrichTickets(ctx, out, q.ViewerID); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateTicket mengubah judul/prioritas/kategori (status lewat ChangeTicketStatus) dan
// mencatat perubahan di riwayat.
func (s *Store) UpdateTicket(ctx context.Context, id, agentID int64, p model.TicketPatch) (*model.Ticket, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var title, prio string
	var cat *int
	if err := tx.QueryRow(ctx, `SELECT title, priority, category_id FROM tickets WHERE id = $1 FOR UPDATE`, id).
		Scan(&title, &prio, &cat); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, err
	}
	changes := map[string]any{}
	newTitle, newPrio, newCat := title, prio, cat
	if p.Title != nil && *p.Title != title {
		newTitle = *p.Title
		changes["title"] = map[string]any{"from": title, "to": newTitle}
	}
	if p.Priority != nil && *p.Priority != prio {
		newPrio = *p.Priority
		changes["priority"] = map[string]any{"from": prio, "to": newPrio}
	}
	if p.CategoryID != nil {
		var want *int
		if *p.CategoryID > 0 {
			if err := activeCategory(ctx, tx, *p.CategoryID); err != nil {
				return nil, err
			}
			want = p.CategoryID
		}
		if (want == nil) != (cat == nil) || (want != nil && *want != *cat) {
			newCat = want
			changes["category"] = map[string]any{"from": cat, "to": want}
		}
	}
	if len(changes) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE tickets SET title = $2, priority = $3, category_id = $4, updated_at = now() WHERE id = $1`,
			id, newTitle, newPrio, newCat); err != nil {
			return nil, fmt.Errorf("ubah tiket: %w", err)
		}
		if err := recordEvent(ctx, tx, id, agentID, "updated", changes); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetTicket(ctx, id)
}

func activeCategory(ctx context.Context, tx pgx.Tx, categoryID int) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM ticket_categories WHERE id = $1 AND active`, categoryID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return model.ErrBadCategory
	}
	return nil
}

// attachTickets mengisi Message.Tickets untuk sekumpulan pesan (satu query).
func (s *Store) attachTickets(ctx context.Context, msgs []model.Message) error {
	return s.attachTicketsFiltered(ctx, msgs, false)
}

func (s *Store) attachTicketsFiltered(ctx context.Context, msgs []model.Message, onlyEscalated bool) error {
	if len(msgs) == 0 {
		return nil
	}
	ids := make([]int64, len(msgs))
	idx := make(map[int64][]int, len(msgs))
	for i := range msgs {
		ids[i] = msgs[i].ID
		idx[msgs[i].ID] = append(idx[msgs[i].ID], i)
		msgs[i].Tickets = []model.TicketRef{}
	}
	esc := ""
	if onlyEscalated {
		esc = " AND t.escalated_at IS NOT NULL"
	}
	q := `
		SELECT tm.message_id, t.id, t.number, t.status
		FROM ticket_messages tm JOIN tickets t ON t.id = tm.ticket_id
		WHERE tm.message_id = ANY($1)` + esc + ` ORDER BY t.id`
	rows, err := s.Pool.Query(ctx, q, ids)
	if err != nil {
		return fmt.Errorf("tiket pada pesan: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var mid int64
		var r model.TicketRef
		if err := rows.Scan(&mid, &r.ID, &r.Number, &r.Status); err != nil {
			return err
		}
		for _, i := range idx[mid] {
			msgs[i].Tickets = append(msgs[i].Tickets, r)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	eq := `
		SELECT t.end_message_id, t.id, t.number, t.status
		FROM tickets t
		WHERE t.end_message_id = ANY($1)` + esc + ` ORDER BY t.id`
	erows, err := s.Pool.Query(ctx, eq, ids)
	if err != nil {
		return fmt.Errorf("batas akhir tiket pada pesan: %w", err)
	}
	defer erows.Close()
	for erows.Next() {
		var mid int64
		var r model.TicketRef
		if err := erows.Scan(&mid, &r.ID, &r.Number, &r.Status); err != nil {
			return err
		}
		for _, i := range idx[mid] {
			msgs[i].EndTickets = append(msgs[i].EndTickets, r)
		}
	}
	if err := erows.Err(); err != nil {
		return err
	}
	if err := s.attachMentions(ctx, msgs); err != nil {
		return err
	}
	if err := s.attachReplies(ctx, msgs); err != nil {
		return err
	}
	return s.attachReactions(ctx, msgs)
}

// DeleteTicket menghapus tiket beserta relasi cascade-nya (pesan tertaut, riwayat, kolaborator,
// thread, layanan) dan mengembalikan chat serta pesan yang terdampak untuk sinkronisasi UI.
func (s *Store) DeleteTicket(ctx context.Context, id int64) (model.DeletedTicket, error) {
	var out model.DeletedTicket
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var endMsgID *int64
	if err := tx.QueryRow(ctx,
		`SELECT chat_id, escalated_at IS NOT NULL, end_message_id FROM tickets WHERE id = $1 FOR UPDATE`, id).
		Scan(&out.ChatID, &out.Escalated, &endMsgID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, model.ErrNotFound
		}
		return out, err
	}

	rows, err := tx.Query(ctx, `SELECT message_id FROM ticket_messages WHERE ticket_id = $1`, id)
	if err != nil {
		return out, err
	}
	seen := make(map[int64]bool)
	for rows.Next() {
		var mid int64
		if err := rows.Scan(&mid); err != nil {
			rows.Close()
			return out, err
		}
		seen[mid] = true
		out.MessageIDs = append(out.MessageIDs, mid)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()
	if endMsgID != nil && !seen[*endMsgID] {
		out.MessageIDs = append(out.MessageIDs, *endMsgID)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM tickets WHERE id = $1`, id); err != nil {
		return out, fmt.Errorf("hapus tiket: %w", err)
	}
	return out, tx.Commit(ctx)
}
