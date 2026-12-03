package api

import (
	"context"
	"time"
)

const (
	// readSyncMinGap: jarak minimum antar putaran sinkron status baca (loop maupun pemicu dari UI).
	readSyncMinGap = 5 * time.Second
	// readSyncTimeout: batas waktu satu putaran (findChats + pembaruan DB).
	readSyncTimeout = 20 * time.Second
)

// SyncReadStatus menyelaraskan status baca dari HP WA (sumber kebenaran) ke WATI.
//
// Evolution tidak memancarkan webhook saat grup dibaca di HP, tetapi status pesan terakhir di
// findChats berubah menjadi READ. Untuk tiap chat yang pesan terakhirnya MASUK (bukan dari kita) dan
// berstatus READ/PLAYED, batas baca WATI dimajukan lewat UpdateMessageStatus (hanya maju, tidak
// pernah mundur). Pesan yang masih DELIVERY_ACK tidak disentuh, jadi chat yang memang belum dibaca
// tidak ikut terhapus. UnreadCount dari Evolution sengaja TIDAK dipakai (selalu 0).
//
// Aman dipanggil bersamaan: bila putaran lain sedang berjalan, panggilan ini kembali tanpa kerja.
func (s *Syncer) SyncReadStatus(ctx context.Context) {
	if s.Gateway == nil || s.Store == nil {
		return
	}
	s.readMu.Lock()
	if s.readRunning {
		s.readMu.Unlock()
		return
	}
	s.readRunning = true
	s.readMu.Unlock()
	defer func() {
		s.readMu.Lock()
		s.readRunning = false
		s.readLast = time.Now()
		s.readMu.Unlock()
	}()

	cctx, cancel := context.WithTimeout(ctx, readSyncTimeout)
	defer cancel()
	chats, err := s.Gateway.FetchChats(cctx)
	if err != nil {
		s.log().Debug("sinkron status baca: ambil chat gagal", "err", err)
		return
	}
	for _, ch := range chats {
		if cctx.Err() != nil {
			return
		}
		if ch.JID == "" || ch.LastMessageID == "" || ch.LastFromMe || ch.LastStatus < 3 {
			continue
		}
		if s.readAlreadyHandled(ch.JID, ch.LastMessageID) {
			continue
		}
		chatID, _, changed, err := s.Store.UpdateMessageStatus(cctx, ch.JID, ch.LastMessageID, ch.LastStatus)
		if err != nil {
			// Tidak dicatat sebagai sudah diproses supaya dicoba lagi di putaran berikutnya.
			s.log().Warn("sinkron status baca: perbarui status gagal", "chat", ch.JID, "err", err)
			continue
		}
		s.readMarkHandled(ch.JID, ch.LastMessageID)
		if changed && s.OnChatRead != nil {
			s.OnChatRead(chatID)
		}
	}
}

func (s *Syncer) readAlreadyHandled(jid, waMessageID string) bool {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	return s.readSeen[jid] == waMessageID
}

func (s *Syncer) readMarkHandled(jid, waMessageID string) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if s.readSeen == nil {
		s.readSeen = make(map[string]string)
	}
	s.readSeen[jid] = waMessageID
}

func (s *Syncer) resetReadSeen() {
	s.readMu.Lock()
	s.readSeen = nil
	s.readMu.Unlock()
}

// TriggerReadSync menjalankan satu putaran SyncReadStatus di latar belakang, dibatasi jarak minimum
// readSyncMinGap dan satu putaran sekaligus. Dipanggil saat agen memuat daftar chat.
func (s *Syncer) TriggerReadSync() {
	ctx := s.baseContext()
	if ctx.Err() != nil {
		return
	}
	s.readMu.Lock()
	busy := s.readRunning || time.Since(s.readLast) < readSyncMinGap
	s.readMu.Unlock()
	if busy {
		return
	}
	go s.SyncReadStatus(ctx)
}

// ReadStatusLoop menyinkronkan status baca secara berkala: tiap fast saat ada agen yang aktif
// (Active() true atau nil), tiap slow saat tidak ada. Berhenti saat ctx selesai.
func (s *Syncer) ReadStatusLoop(ctx context.Context, fast, slow time.Duration) {
	if fast < readSyncMinGap {
		fast = readSyncMinGap
	}
	if slow < fast {
		slow = fast
	}
	// Putaran pertama segera setelah start agar keadaan setelah restart langsung selaras.
	select {
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
		return
	}
	for {
		s.SyncReadStatus(ctx)
		wait := fast
		if s.Active != nil && !s.Active() {
			wait = slow
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}
