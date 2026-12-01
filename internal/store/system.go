package store

import (
	"context"
	"fmt"

	"wa-ticketing/internal/model"
)

// SystemStats mengambil statistik ringkas database, antrian media, aktivitas harian pada tanggal date (YYYY-MM-DD),
// dan hitungan pesan harian untuk kalender admin.
func (s *Store) SystemStats(ctx context.Context, date, tz string) (*model.SystemDBStats, *model.SystemMediaDBStats, *model.SystemDailyStats, []model.CountRow, error) {
	var db model.SystemDBStats
	err := s.Pool.QueryRow(ctx, `
		SELECT pg_database_size(current_database()),
		       (SELECT count(*) FROM chats),
		       (SELECT count(*) FROM messages),
		       (SELECT count(*) FROM contacts),
		       (SELECT count(*) FROM tickets)`).
		Scan(&db.SizeBytes, &db.Chats, &db.Messages, &db.Contacts, &db.Tickets)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("statistik database: %w", err)
	}

	var md model.SystemMediaDBStats
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status = 'ok'),
		       count(*) FILTER (WHERE status = 'pending'),
		       count(*) FILTER (WHERE status = 'failed')
		FROM media`).
		Scan(&md.OK, &md.Pending, &md.Failed)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("statistik media: %w", err)
	}

	daily := model.SystemDailyStats{Date: date}
	err = s.Pool.QueryRow(ctx, `
		WITH bounds AS (
			SELECT ($1::date)::timestamp AT TIME ZONE $2 AS t_from,
			       (($1::date + 1)::timestamp) AT TIME ZONE $2 AS t_to
		)
		SELECT count(m.id),
		       count(m.id) FILTER (WHERE NOT m.from_me),
		       count(m.id) FILTER (WHERE m.from_me AND m.agent_id IS NOT NULL),
		       count(m.id) FILTER (WHERE m.from_me AND m.agent_id IS NULL),
		       count(m.id) FILTER (WHERE m.msg_type <> 'text'),
		       count(m.id) FILTER (WHERE m.edited_at IS NOT NULL),
		       count(m.id) FILTER (WHERE m.deleted_at IS NOT NULL),
		       count(DISTINCT m.chat_id),
		       count(DISTINCT m.chat_id) FILTER (WHERE c.type = 'group'),
		       (SELECT count(*) FROM tickets t, bounds b WHERE t.created_at >= b.t_from AND t.created_at < b.t_to),
		       (SELECT count(*) FROM tickets t, bounds b WHERE t.closed_at >= b.t_from AND t.closed_at < b.t_to)
		FROM bounds b
		LEFT JOIN messages m ON m.sent_at >= b.t_from AND m.sent_at < b.t_to
		LEFT JOIN chats c ON c.id = m.chat_id`, date, tz).
		Scan(
			&daily.Total, &daily.Incoming, &daily.OutgoingWATI, &daily.OutgoingApp,
			&daily.Media, &daily.Edited, &daily.Deleted,
			&daily.ActiveChats, &daily.ActiveGroups,
			&daily.TicketsOpened, &daily.TicketsClosed,
		)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("statistik harian: %w", err)
	}

	days, err := s.countRows(ctx, `
		SELECT to_char(sent_at AT TIME ZONE $1, 'YYYY-MM-DD') AS day, count(*)::int
		FROM messages
		WHERE sent_at >= now() - interval '365 days'
		GROUP BY 1
		ORDER BY 1`, tz)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("kalender sistem: %w", err)
	}

	return &db, &md, &daily, days, nil
}
