// Package api berisi handler HTTP aplikasi.
package api

import (
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

// MessageSaver menyimpan pesan. Inserted=false berarti duplikat.
type MessageSaver interface {
	SaveMessage(ctx context.Context, m gateway.Message) (model.SavedMessage, error)
	UpdateMessageStatus(ctx context.Context, chatJID, waMessageID string, status int) (chatID, messageID int64, changed bool, err error)
	MarkMessageDeleted(ctx context.Context, chatJID, waMessageID string, deletedAt time.Time) (chatID, messageID int64, changed bool, err error)
	MarkChatReadByJID(ctx context.Context, chatJID string) (chatID int64, changed bool, err error)
}

// WebhookHandler menerima webhook dari gateway WhatsApp.
type WebhookHandler struct {
	Secret     string // wajib; dibandingkan dengan header X-Webhook-Secret atau query ?token=
	Instance   string // jika diisi, event dari instance lain diabaikan
	Gateway    gateway.Gateway
	Saver      MessageSaver
	OnSaved    func(model.SavedMessage)      // dipanggil untuk pesan baru (bukan duplikat); boleh nil
	OnUpdated  func(chatID, messageID int64) // dipanggil saat status pesan (centang 1/2/biru) berubah; boleh nil
	OnChatRead func(chatID int64)            // dipanggil saat chat ditandai terbaca dari perangkat (chats.update); boleh nil
	OnSync     func(event string)            // dipanggil untuk event grup/kontak yang berubah; boleh nil
	Log        *slog.Logger

	mu        sync.Mutex
	lastAt    time.Time
	lastEvent string
}

// LastEvent mengembalikan waktu dan nama event webhook valid terakhir yang diterima.
func (h *WebhookHandler) LastEvent() (time.Time, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastAt, h.lastEvent
}

func (h *WebhookHandler) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

func (h *WebhookHandler) authorized(r *http.Request) bool {
	if h.Secret == "" {
		return false
	}
	got := r.Header.Get("X-Webhook-Secret")
	if got == "" {
		got = r.URL.Query().Get("token")
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(h.Secret)) == 1
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	log := h.log()

	if !h.authorized(r) {
		log.Warn("webhook ditolak: secret salah atau kosong", "remote", r.RemoteAddr)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 10<<20))
	if err != nil {
		http.Error(w, "body tidak terbaca", http.StatusBadRequest)
		return
	}

	ev, err := h.Gateway.ParseWebhook(body)
	if err != nil {
		log.Error("webhook tidak bisa diparse", "err", err)
		http.Error(w, "payload tidak valid", http.StatusBadRequest)
		return
	}

	if h.Instance != "" && ev.Instance != "" && !strings.EqualFold(ev.Instance, h.Instance) {
		log.Warn("event dari instance lain diabaikan (cek EVOLUTION_INSTANCE)",
			"dari", ev.Instance, "diharapkan", h.Instance)
		writeResult(w, 0, 0)
		return
	}

	h.mu.Lock()
	h.lastAt = time.Now()
	h.lastEvent = ev.Name
	h.mu.Unlock()

	if h.OnSync != nil && isSyncEvent(ev.Name) {
		h.OnSync(ev.Name)
	}

	// Simpan walau Evolution memutus koneksi lebih dulu.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()

	var saved, dup, updated int
	failed := false
	for _, m := range ev.Messages {
		sv, err := h.Saver.SaveMessage(ctx, m)
		if err != nil {
			failed = true
			log.Error("gagal menyimpan pesan", "wa_message_id", m.WAMessageID, "chat", m.ChatJID, "err", err)
			continue
		}
		if sv.Inserted {
			saved++
			if h.OnSaved != nil {
				h.OnSaved(sv)
			}
		} else if sv.Edited || sv.Deleted || sv.Reaction {
			updated++
			if h.OnUpdated != nil {
				h.OnUpdated(sv.ChatID, sv.ID)
			}
		} else {
			dup++
		}
	}
	for _, u := range ev.Updates {
		chatID, msgID, chg, err := h.Saver.UpdateMessageStatus(ctx, u.ChatJID, u.WAMessageID, u.Status)
		if err != nil {
			failed = true
			log.Error("gagal perbarui status pesan", "wa_message_id", u.WAMessageID, "chat", u.ChatJID, "err", err)
			continue
		}
		if chg {
			updated++
			if h.OnUpdated != nil {
				h.OnUpdated(chatID, msgID)
			}
			if !u.FromMe && u.Status >= 3 && h.OnChatRead != nil {
				h.OnChatRead(chatID)
			}
		}
	}
	for _, d := range ev.Deletes {
		chatID, msgID, chg, err := h.Saver.MarkMessageDeleted(ctx, d.ChatJID, d.TargetWAID, d.DeletedAt)
		if err != nil {
			failed = true
			log.Error("gagal tandai pesan dihapus", "wa_message_id", d.TargetWAID, "chat", d.ChatJID, "err", err)
			continue
		}
		if chg {
			updated++
			if h.OnUpdated != nil {
				h.OnUpdated(chatID, msgID)
			}
			if h.OnChatRead != nil {
				h.OnChatRead(chatID)
			}
		}
	}
	for _, jid := range ev.ReadChats {
		chatID, chg, err := h.Saver.MarkChatReadByJID(ctx, jid)
		if err != nil {
			failed = true
			log.Error("gagal tandai chat dibaca dari webhook", "chat", jid, "err", err)
			continue
		}
		if chg {
			updated++
			if h.OnChatRead != nil {
				h.OnChatRead(chatID)
			}
		}
	}
	if (ev.Name == "chats.update" && len(ev.ReadChats) == 0) || (ev.Name == "messages.update" && len(ev.Updates) == 0) {
		log.Debug("webhook update tanpa perubahan", "event", ev.Name)
	}
	if failed {
		http.Error(w, "gagal menyimpan", http.StatusInternalServerError)
		return
	}

	if saved+dup+updated > 0 {
		log.Info("webhook diproses", "event", ev.Name, "tersimpan", saved, "duplikat", dup, "status_diperbarui", updated)
	}
	writeResult(w, saved, dup)
}

// isSyncEvent: event yang menandakan data grup/kontak berubah.
func isSyncEvent(name string) bool {
	switch name {
	case "groups.upsert", "group.update", "group.participants.update",
		"contacts.upsert", "contacts.update":
		return true
	}
	return false
}

func writeResult(w http.ResponseWriter, saved, dup int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = fmt.Fprintf(w, `{"status":"ok","saved":%d,"duplicates":%d}`, saved, dup)
}
