package store

import (
	"context"
	"fmt"
	"time"

	"wa-ticketing/internal/model"
)

// Definisi (semua untuk tiket yang DIBUAT dalam [from,to)):
//
//	respons pertama = kejadian status/eskalasi pertama (tiket mulai ditangani) dikurangi waktu dibuat;
//	penyelesaian    = perubahan status pertama ke resolved/closed dikurangi waktu dibuat.
const periodTickets = `tickets t WHERE t.created_at >= $1 AND t.created_at < $2`

func (s *Store) countRows(ctx context.Context, sql string, args ...any) ([]model.CountRow, error) {
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.CountRow{}
	for rows.Next() {
		var r model.CountRow
		if err := rows.Scan(&r.Key, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) durationStats(ctx context.Context, kinds string, from, to time.Time) (model.DurationStats, error) {
	var d model.DurationStats
	err := s.Pool.QueryRow(ctx, fmt.Sprintf(`
		WITH x AS (
			SELECT EXTRACT(EPOCH FROM (min(e.created_at) - t.created_at)) AS sec
			FROM tickets t JOIN ticket_events e ON e.ticket_id = t.id AND %s
			WHERE t.created_at >= $1 AND t.created_at < $2 GROUP BY t.id, t.created_at)
		SELECT count(*), COALESCE(avg(sec),0), COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY sec),0),
		       COALESCE(percentile_cont(0.9) WITHIN GROUP (ORDER BY sec),0) FROM x`, kinds), from, to).
		Scan(&d.N, &d.AvgSec, &d.P50Sec, &d.P90Sec)
	return d, err
}

const (
	evFirstResp  = `(e.kind = 'escalated' OR (e.kind = 'status' AND e.data->>'to' = 'in_progress'))`
	evResolution = `(e.kind = 'status' AND e.data->>'to' IN ('resolved','closed'))`
)

// Report menyusun ringkasan tiket untuk periode [from,to) (batas absolut); tz dipakai mengelompokkan per hari.
func (s *Store) Report(ctx context.Context, from, to time.Time, tz string) (*model.Report, error) {
	r := &model.Report{}
	var err error
	if err = s.Pool.QueryRow(ctx, `SELECT count(*),
			count(*) FILTER (WHERE status IN ('open','in_progress','escalated')),
			count(*) FILTER (WHERE escalated_at IS NOT NULL)
		FROM `+periodTickets, from, to).Scan(&r.Created, &r.StillActive, &r.Escalated); err != nil {
		return nil, fmt.Errorf("ringkasan: %w", err)
	}
	q := func(dst *[]model.CountRow, sql string, args ...any) {
		if err != nil {
			return
		}
		*dst, err = s.countRows(ctx, sql, args...)
	}
	q(&r.ByStatus, `SELECT t.status, count(*) FROM `+periodTickets+` GROUP BY 1 ORDER BY 2 DESC, 1`, from, to)
	q(&r.ByPriority, `SELECT t.priority, count(*) FROM `+periodTickets+` GROUP BY 1 ORDER BY 2 DESC, 1`, from, to)
	q(&r.ByCategory, `SELECT COALESCE(c.name,'(tanpa kategori)'), count(*) FROM tickets t
		LEFT JOIN ticket_categories c ON c.id = t.category_id
		WHERE t.created_at >= $1 AND t.created_at < $2 GROUP BY 1 ORDER BY 2 DESC, 1`, from, to)
	q(&r.ByCustomer, `SELECT COALESCE(cu.name,'(tanpa layanan)'), count(DISTINCT t.id) FROM tickets t
		LEFT JOIN ticket_services ts ON ts.ticket_id = t.id
		LEFT JOIN services sv ON sv.id = ts.service_id LEFT JOIN customers cu ON cu.id = sv.customer_id
		WHERE t.created_at >= $1 AND t.created_at < $2 GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 50`, from, to)
	q(&r.ByService, `SELECT sv.code || ' · ' || cu.name, count(*) FROM tickets t
		JOIN ticket_services ts ON ts.ticket_id = t.id JOIN services sv ON sv.id = ts.service_id
		JOIN customers cu ON cu.id = sv.customer_id
		WHERE t.created_at >= $1 AND t.created_at < $2 GROUP BY 1 ORDER BY 2 DESC, 1 LIMIT 50`, from, to)
	q(&r.PerDay, `SELECT to_char(t.created_at AT TIME ZONE $3, 'YYYY-MM-DD'), count(*) FROM tickets t
		WHERE t.created_at >= $1 AND t.created_at < $2 GROUP BY 1 ORDER BY 1`, from, to, tz)
	if err != nil {
		return nil, fmt.Errorf("laporan: %w", err)
	}
	if r.FirstResp, err = s.durationStats(ctx, evFirstResp, from, to); err != nil {
		return nil, fmt.Errorf("respons pertama: %w", err)
	}
	if r.Resolution, err = s.durationStats(ctx, evResolution, from, to); err != nil {
		return nil, fmt.Errorf("penyelesaian: %w", err)
	}

	// beban per agen/NOC (aktivitas dalam periode)
	rows, err := s.Pool.Query(ctx, `
		SELECT a.id, a.name, a.role,
		  (SELECT count(*) FROM tickets t WHERE t.created_by = a.id AND t.created_at >= $1 AND t.created_at < $2),
		  (SELECT count(*) FROM tickets t WHERE t.assignee_id = a.id AND t.created_at >= $1 AND t.created_at < $2),
		  (SELECT count(*) FROM ticket_events e WHERE e.agent_id = a.id AND e.created_at >= $1 AND e.created_at < $2
		     AND e.kind = 'status' AND e.data->>'to' IN ('resolved','closed')),
		  (SELECT count(*) FROM ticket_events e WHERE e.agent_id = a.id AND e.created_at >= $1 AND e.created_at < $2
		     AND e.kind = 'escalated'),
		  (SELECT count(*) FROM ticket_thread m WHERE m.agent_id = a.id AND m.created_at >= $1 AND m.created_at < $2)
		FROM agents a ORDER BY a.role, lower(a.name)`, from, to)
	if err != nil {
		return nil, fmt.Errorf("beban agen: %w", err)
	}
	defer rows.Close()
	r.Agents = []model.AgentLoad{}
	for rows.Next() {
		var a model.AgentLoad
		if err := rows.Scan(&a.AgentID, &a.Name, &a.Role, &a.Created, &a.Assigned, &a.Resolved, &a.Escalated, &a.Thread); err != nil {
			return nil, err
		}
		if a.Created+a.Assigned+a.Resolved+a.Escalated+a.Thread > 0 {
			r.Agents = append(r.Agents, a)
		}
	}
	return r, rows.Err()
}

// ExportTickets untuk CSV: satu baris per tiket yang dibuat dalam periode.
func (s *Store) ExportTickets(ctx context.Context, from, to time.Time, tz string) ([]model.TicketExportRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT t.number, t.title, t.status, t.priority, COALESCE(c.name,''),
		  COALESCE((SELECT string_agg(DISTINCT cu.name, '; ') FROM ticket_services ts JOIN services sv ON sv.id = ts.service_id
		            JOIN customers cu ON cu.id = sv.customer_id WHERE ts.ticket_id = t.id), ''),
		  COALESCE((SELECT string_agg(sv.code, '; ' ORDER BY sv.code) FROM ticket_services ts JOIN services sv ON sv.id = ts.service_id
		            WHERE ts.ticket_id = t.id), ''),
		  COALESCE(asg.name,''), COALESCE(cb.name,''), COALESCE(ch.name, ch.jid),
		  to_char(t.created_at AT TIME ZONE $3, 'YYYY-MM-DD HH24:MI:SS'),
		  (SELECT EXTRACT(EPOCH FROM (min(e.created_at) - t.created_at)) FROM ticket_events e WHERE e.ticket_id = t.id AND `+evFirstResp+`),
		  (SELECT EXTRACT(EPOCH FROM (min(e.created_at) - t.created_at)) FROM ticket_events e WHERE e.ticket_id = t.id AND `+evResolution+`),
		  t.escalated_at IS NOT NULL
		FROM tickets t
		LEFT JOIN ticket_categories c ON c.id = t.category_id
		LEFT JOIN agents asg ON asg.id = t.assignee_id LEFT JOIN agents cb ON cb.id = t.created_by
		JOIN chats ch ON ch.id = t.chat_id
		WHERE t.created_at >= $1 AND t.created_at < $2 ORDER BY t.created_at, t.id LIMIT 20000`, from, to, tz)
	if err != nil {
		return nil, fmt.Errorf("ekspor: %w", err)
	}
	defer rows.Close()
	out := []model.TicketExportRow{}
	for rows.Next() {
		var x model.TicketExportRow
		if err := rows.Scan(&x.Number, &x.Title, &x.Status, &x.Priority, &x.Category, &x.Customers, &x.Services,
			&x.Assignee, &x.CreatedBy, &x.Chat, &x.CreatedAt, &x.FirstResponseSec, &x.ResolutionSec, &x.Escalated); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
