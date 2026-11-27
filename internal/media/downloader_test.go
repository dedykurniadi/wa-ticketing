package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

type dlGW struct {
	gateway.Gateway
	files map[string]*gateway.MediaFile
	err   error
}

func (g *dlGW) DownloadMedia(_ context.Context, k gateway.MessageKey) (*gateway.MediaFile, error) {
	if g.err != nil {
		return nil, g.err
	}
	return g.files[k.WAMessageID], nil
}

type dlStore struct {
	mu     sync.Mutex
	jobs   []model.MediaJob
	ok     map[int64]string
	failed map[int64]bool // id -> final
}

func (s *dlStore) ClaimMedia(context.Context, int) ([]model.MediaJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs
	s.jobs = nil
	return j, nil
}
func (s *dlStore) MarkMediaOK(_ context.Context, id int64, mime, _ string, _ int64, _, path string) error {
	s.ok[id] = mime + "|" + path
	return nil
}
func (s *dlStore) MarkMediaFailed(_ context.Context, id int64, _ string, final bool) error {
	s.failed[id] = final
	return nil
}

func TestDownloaderProcess(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}
	st := &dlStore{ok: map[int64]string{}, failed: map[int64]bool{},
		jobs: []model.MediaJob{
			{ID: 1, MessageID: 10, ChatID: 5, WAMessageID: "A"},
			{ID: 2, MessageID: 11, ChatID: 5, WAMessageID: "B"},
			{ID: 3, MessageID: 12, ChatID: 5, WAMessageID: "BESAR"},
		}}
	gw := &dlGW{files: map[string]*gateway.MediaFile{
		"A":     {Mime: "application/octet-stream", Data: png}, // mime dideteksi dari isi
		"BESAR": {Mime: "image/png", Data: make([]byte, 50)},
	}} // "B" -> nil file? (di bawah diganti galat)
	gw.files["B"] = &gateway.MediaFile{Mime: "image/png", Data: png}
	var done []int64
	d := &Downloader{Gateway: gw, Store: st, Disk: Disk{Dir: t.TempDir()}, MaxBytes: 40,
		OnDone: func(_, mid int64) { done = append(done, mid) }}
	if n := d.runBatch(context.Background()); n != 3 {
		t.Fatalf("batch = %d", n)
	}
	if st.ok[1] == "" || st.ok[1][:9] != "image/png" {
		t.Errorf("mime tidak dideteksi: %q", st.ok[1])
	}
	if st.ok[2] == "" {
		t.Error("job 2 harus ok")
	}
	if final, bad := st.failed[3]; !bad || !final {
		t.Error("terlalu besar harus gagal final")
	}
	if len(done) != 2 {
		t.Errorf("OnDone = %v", done)
	}
}

func TestDownloaderRetryThenFinal(t *testing.T) {
	st := &dlStore{ok: map[int64]string{}, failed: map[int64]bool{}}
	gw := &dlGW{err: errors.New("evolution 500")}
	d := &Downloader{Gateway: gw, Store: st, Disk: Disk{Dir: t.TempDir()}, MaxAttempts: 3}

	d.process(context.Background(), model.MediaJob{ID: 1, Attempts: 0})
	if final, ok := st.failed[1]; !ok || final {
		t.Errorf("percobaan 1: final=%v ok=%v, harus bisa diulang", final, ok)
	}
	d.process(context.Background(), model.MediaJob{ID: 1, Attempts: 2})
	if !st.failed[1] {
		t.Error("percobaan ke-3 harus final")
	}
}

func TestDownloaderPregeneratesThumbnail(t *testing.T) {
	big := makeBigPNG(t, 1000, 800, 255)
	st := &dlStore{ok: map[int64]string{}, failed: map[int64]bool{},
		jobs: []model.MediaJob{{ID: 1, MessageID: 10, ChatID: 5, WAMessageID: "IMG", Kind: "image"}}}
	gw := &dlGW{files: map[string]*gateway.MediaFile{
		"IMG": {Mime: "image/png; charset=binary", Data: big},
	}}
	dir := t.TempDir()
	d := &Downloader{Gateway: gw, Store: st, Disk: Disk{Dir: dir}}
	if n := d.runBatch(context.Background()); n != 1 {
		t.Fatalf("batch = %d", n)
	}
	parts := strings.SplitN(st.ok[1], "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		t.Fatalf("MarkMediaOK tidak tercatat: %q", st.ok[1])
	}
	thumbPath := filepath.Join(dir, "thumb", parts[1]+".jpg")
	if _, err := os.Stat(thumbPath); err != nil {
		t.Fatalf("thumbnail harus langsung terbuat di %s: %v", thumbPath, err)
	}
}
