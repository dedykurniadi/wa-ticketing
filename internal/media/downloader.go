package media

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

const DefaultMaxBytes = 25 << 20

// JobStore adalah bagian store yang dipakai Downloader.
type JobStore interface {
	ClaimMedia(ctx context.Context, limit int) ([]model.MediaJob, error)
	MarkMediaOK(ctx context.Context, id int64, mime, fileName string, size int64, sha, path string) error
	MarkMediaFailed(ctx context.Context, id int64, errMsg string, final bool) error
}

// Downloader mengunduh lampiran pesan masuk dari gateway di latar belakang.
// Antrean ada di DB (status pending), jadi aman terhadap restart.
type Downloader struct {
	Gateway     gateway.Gateway
	Store       JobStore
	Disk        Disk
	OnDone      func(chatID, messageID int64) // boleh nil
	Log         *slog.Logger
	MaxBytes    int64 // default 25 MB
	MaxAttempts int   // default 4

	once sync.Once
	wake chan struct{}
}

func (d *Downloader) init() { d.once.Do(func() { d.wake = make(chan struct{}, 1) }) }

func (d *Downloader) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}

// Notify membangunkan worker (tidak memblokir).
func (d *Downloader) Notify() {
	d.init()
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run berjalan sampai ctx selesai.
func (d *Downloader) Run(ctx context.Context) {
	d.init()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		for d.runBatch(ctx) > 0 {
			if ctx.Err() != nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		case <-tick.C:
		}
	}
}

func (d *Downloader) runBatch(ctx context.Context) int {
	jobs, err := d.Store.ClaimMedia(ctx, 10)
	if err != nil {
		if ctx.Err() == nil {
			d.log().Error("ambil antrean media gagal", "err", err)
		}
		return 0
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			return len(jobs)
		}
		d.process(ctx, j)
	}
	return len(jobs)
}

func (d *Downloader) process(ctx context.Context, j model.MediaJob) {
	max := d.MaxBytes
	if max <= 0 {
		max = DefaultMaxBytes
	}
	attempts := d.MaxAttempts
	if attempts <= 0 {
		attempts = 4
	}
	fail := func(err error, final bool) {
		final = final || j.Attempts+1 >= attempts
		d.log().Warn("unduh media gagal", "media", j.ID, "pesan", j.WAMessageID, "percobaan", j.Attempts+1, "final", final, "err", err)
		if e := d.Store.MarkMediaFailed(ctx, j.ID, err.Error(), final); e != nil {
			d.log().Error("catat kegagalan media gagal", "err", e)
		}
	}

	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	f, err := d.Gateway.DownloadMedia(cctx, gateway.MessageKey{ChatJID: j.ChatJID, WAMessageID: j.WAMessageID, FromMe: j.FromMe})
	if err != nil {
		fail(err, false)
		return
	}
	if int64(len(f.Data)) > max {
		fail(ErrTooLarge, true)
		return
	}
	mime := f.Mime
	if mime == "" || mime == "application/octet-stream" {
		mime = http.DetectContentType(f.Data)
	}
	sha, size, rel, err := d.Disk.Save(bytes.NewReader(f.Data), max)
	if err != nil {
		fail(err, errors.Is(err, ErrTooLarge))
		return
	}
	if j.Kind == "image" || strings.HasPrefix(strings.ToLower(mime), "image/") {
		if _, _, terr := d.Disk.EnsureThumb(rel, mime, DefaultThumbDim); terr != nil {
			d.log().Debug("buat thumbnail media masuk gagal", "media", j.ID, "err", terr)
		}
	}
	if err := d.Store.MarkMediaOK(ctx, j.ID, mime, f.FileName, size, sha, rel); err != nil {
		d.log().Error("simpan metadata media gagal", "media", j.ID, "err", err)
		return
	}
	if d.OnDone != nil {
		d.OnDone(j.ChatID, j.MessageID)
	}
}
