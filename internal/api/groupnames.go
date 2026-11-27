package api

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

// NameStore adalah bagian store yang dipakai GroupNamer.
type NameStore interface {
	SetChatName(ctx context.Context, chatID int64, name string) error
	UnnamedGroups(ctx context.Context) ([]model.Chat, error)
}

// GroupNamer mengambil nama grup dari gateway di latar belakang.
type GroupNamer struct {
	Gateway gateway.Gateway
	Store   NameStore
	Context context.Context // konteks siklus hidup server; opsional (default context.Background)
	OnNamed func()          // dipanggil setelah nama tersimpan (mis. untuk menyegarkan UI); boleh nil
	Log     *slog.Logger

	mu   sync.Mutex
	next map[string]time.Time // JID -> percobaan berikutnya paling cepat
}

const nameRetryAfter = 5 * time.Minute

// Request tidak memblokir. Percobaan ulang untuk JID yang sama dibatasi.
func (g *GroupNamer) Request(chatID int64, jid string) {
	now := time.Now()
	g.mu.Lock()
	if g.next == nil {
		g.next = map[string]time.Time{}
	}
	if len(g.next) > 1000 {
		for k, exp := range g.next {
			if !now.Before(exp) {
				delete(g.next, k)
			}
		}
	}
	if t, ok := g.next[jid]; ok && now.Before(t) {
		g.mu.Unlock()
		return
	}
	g.next[jid] = now.Add(nameRetryAfter)
	g.mu.Unlock()

	go func() {
		base := g.Context
		if base == nil {
			base = context.Background()
		}
		if base.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(base, 15*time.Second)
		defer cancel()
		g.fetch(ctx, chatID, jid)
	}()
}

func (g *GroupNamer) fetch(ctx context.Context, chatID int64, jid string) {
	log := g.Log
	if log == nil {
		log = slog.Default()
	}
	name, err := g.Gateway.GroupName(ctx, jid)
	if err != nil {
		log.Warn("gagal mengambil nama grup", "jid", jid, "err", err)
		return
	}
	if name == "" {
		return
	}
	if err := g.Store.SetChatName(ctx, chatID, name); err != nil {
		log.Error("gagal menyimpan nama grup", "jid", jid, "err", err)
		return
	}
	g.mu.Lock()
	delete(g.next, jid)
	g.mu.Unlock()
	if g.OnNamed != nil {
		g.OnNamed()
	}
}

// Backfill mengisi nama untuk grup yang sudah ada tetapi belum bernama.
func (g *GroupNamer) Backfill(ctx context.Context) {
	groups, err := g.Store.UnnamedGroups(ctx)
	if err != nil {
		slog.Warn("backfill nama grup gagal", "err", err)
		return
	}
	for _, c := range groups {
		g.Request(c.ID, c.JID)
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}
