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

var defaultAnimalAvatars = []string{
	"/avatars/lion.svg", "/avatars/tiger.svg", "/avatars/bear.svg", "/avatars/panda.svg",
	"/avatars/koala.svg", "/avatars/fox.svg", "/avatars/rabbit.svg", "/avatars/cat.svg",
	"/avatars/dog.svg", "/avatars/wolf.svg", "/avatars/monkey.svg", "/avatars/owl.svg",
	"/avatars/penguin.svg", "/avatars/eagle.svg", "/avatars/duck.svg", "/avatars/frog.svg",
	"/avatars/deer.svg", "/avatars/elephant.svg", "/avatars/giraffe.svg", "/avatars/zebra.svg",
	"/avatars/hedgehog.svg", "/avatars/dolphin.svg", "/avatars/whale.svg", "/avatars/turtle.svg",
}

func defaultAvatarForUser(u string) string {
	if len(defaultAnimalAvatars) == 0 {
		return ""
	}
	var hash uint32
	for _, c := range u {
		hash = hash*31 + uint32(c)
	}
	return defaultAnimalAvatars[int(hash)%len(defaultAnimalAvatars)]
}

func (s *Store) CreateAgent(ctx context.Context, username, name, role, passwordHash string) (int64, error) {
	u := normUser(username)
	avatar := defaultAvatarForUser(u)
	var id int64
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO agents (username, name, role, password_hash, avatar_url)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		u, strings.TrimSpace(name), role, passwordHash, avatar,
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
		SELECT id, username, name, role, avatar_url, password_hash
		FROM agents WHERE lower(username) = $1 AND active`,
		normUser(username)).Scan(&a.ID, &a.Username, &a.Name, &a.Role, &a.AvatarURL, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", model.ErrNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("cari agent: %w", err)
	}
	if a.AvatarURL == "" {
		a.AvatarURL = defaultAvatarForUser(a.Username)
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
		SELECT a.id, a.username, a.name, a.role, a.avatar_url
		FROM sessions s JOIN agents a ON a.id = s.agent_id
		WHERE s.token_hash = $1 AND s.expires_at > now() AND a.active`,
		tokenHash).Scan(&a.ID, &a.Username, &a.Name, &a.Role, &a.AvatarURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("cari sesi: %w", err)
	}
	if a.AvatarURL == "" {
		a.AvatarURL = defaultAvatarForUser(a.Username)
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

// GetAgentPasswordHash mengembalikan hash password terkini milik agent berdasarkan ID.
func (s *Store) GetAgentPasswordHash(ctx context.Context, agentID int64) (string, error) {
	var hash string
	err := s.Pool.QueryRow(ctx, `SELECT password_hash FROM agents WHERE id = $1 AND active`, agentID).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", model.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("ambil hash password: %w", err)
	}
	return hash, nil
}

// UpdateAgentPassword memperbarui password agent dan menghapus sesi lain kecuali sesi saat ini.
func (s *Store) UpdateAgentPassword(ctx context.Context, agentID int64, newHash string, keepTokenHash string) error {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `UPDATE agents SET password_hash = $2 WHERE id = $1 AND active`, agentID, newHash)
	if err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return model.ErrNotFound
	}

	if keepTokenHash != "" {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE agent_id = $1 AND token_hash != $2`, agentID, keepTokenHash); err != nil {
			return fmt.Errorf("bersihkan sesi lama: %w", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE agent_id = $1`, agentID); err != nil {
			return fmt.Errorf("bersihkan sesi: %w", err)
		}
	}

	return tx.Commit(ctx)
}

// UpdateAgentProfile memperbarui nama dan/atau avatar agen aktif.
func (s *Store) UpdateAgentProfile(ctx context.Context, agentID int64, name, avatarURL string) error {
	name = strings.TrimSpace(name)
	avatarURL = strings.TrimSpace(avatarURL)
	query := `
		UPDATE agents
		SET name = CASE WHEN $2 != '' THEN $2 ELSE name END,
		    avatar_url = CASE WHEN $3 != '' THEN $3 ELSE avatar_url END
		WHERE id = $1 AND active`
	tag, err := s.Pool.Exec(ctx, query, agentID, name, avatarURL)
	if err != nil {
		return fmt.Errorf("update profil agent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return model.ErrNotFound
	}
	return nil
}
