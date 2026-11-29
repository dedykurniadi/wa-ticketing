// Package realtime: pub/sub sederhana dalam satu proses untuk dorong event ke UI (WebSocket).
package realtime

import "sync"

type Event struct {
	Type      string `json:"type"` // "message" | "chats" | "media" | "updated" | "tickets" | "thread"
	ChatID    int64  `json:"chat_id,omitempty"`
	MessageID int64  `json:"message_id,omitempty"`
	TicketID  int64  `json:"ticket_id,omitempty"`
	NOC       bool   `json:"-"` // true jika relevan untuk observer NOC (tiket pernah dieskalasi)
}

type Hub struct {
	mu   sync.Mutex
	subs map[chan Event]struct{}
	done chan struct{}
	once sync.Once
}

func NewHub() *Hub { return &Hub{subs: map[chan Event]struct{}{}, done: make(chan struct{})} }

// Done ditutup saat server berhenti sehingga semua goroutine WebSocket segera keluar bersih.
func (h *Hub) Done() <-chan struct{} { return h.done }

// Close menutup channel Done untuk memutus semua koneksi WebSocket aktif dengan frame Close.
func (h *Hub) Close() {
	if h.done != nil {
		h.once.Do(func() { close(h.done) })
	}
}

// Subscribe mengembalikan channel event dan fungsi untuk berhenti berlangganan.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, ch)
			h.mu.Unlock()
		})
	}
}

// Subscribers mengembalikan jumlah pelanggan aktif (koneksi WebSocket terbuka).
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Publish tidak pernah memblokir: pelanggan yang lambat kehilangan event
// (UI akan memuat ulang saat tersambung kembali).
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
		}
	}
}
