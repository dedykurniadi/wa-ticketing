package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"wa-ticketing/internal/model"
)

func normUser(u string) string { return strings.ToLower(strings.TrimSpace(u)) }

func (s *Store) CreateAgent(ctx context.Context, username, name, role, passwordHash string) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO agents (username, name, role, password_hash)
		VALUES ($1, $2, $3, $4) RETURNING id`,
		normUser(username), strings.TrimSpace(name), role, passwordHash,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("buat agent: %w", err)
	}
	return id, nil
}

// SetAgentPassword mengganti password dan mengeluarkan semua sesi agent itu.
func (s *Store) SetAgentPassword(ctx context.Context, username, passwordHash string) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id int64
	err = tx.QueryRow(ctx,
		`UPDATE agents SET password_hash = $2 WHERE lower(username) = $1 RETURNING id`,
		normUser(username), passwordHash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE agent_id = $1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AgentForLogin mengembalikan agent aktif beserta hash password-nya.
func (s *Store) AgentForLogin(ctx context.Context, username string) (*model.Agent, string, error) {
	var a model.Agent
	var hash string
	err := s.Pool.QueryRow(ctx, `
		SELECT id, username, name, role, password_hash
		FROM agents WHERE lower(username) = $1 AND active`,
		normUser(username)).Scan(&a.ID, &a.Username, &a.Name, &a.Role, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", model.ErrNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("cari agent: %w", err)
	}
	return &a, hash, nil
}

func (s *Store) CreateSession(ctx context.Context, agentID int64, tokenHash string, expires time.Time) error {
	_, err := s.Pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, agent_id, expires_at) VALUES ($1, $2, $3)`,
		tokenHash, agentID, expires)
	return err
}

func (s *Store) AgentBySession(ctx context.Context, tokenHash string) (*model.Agent, error) {
	var a model.Agent
	err := s.Pool.QueryRow(ctx, `
		SELECT a.id, a.username, a.name, a.role
		FROM sessions s JOIN agents a ON a.id = s.agent_id
		WHERE s.token_hash = $1 AND s.expires_at > now() AND a.active`,
		tokenHash).Scan(&a.ID, &a.Username, &a.Name, &a.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("cari sesi: %w", err)
	}
	return &a, nil
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}

func (s *Store) PurgeSessions(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
	return err
}
