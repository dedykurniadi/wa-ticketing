package wabackup

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	stdmime "mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"wa-ticketing/internal/media"
)

const maxBackupMediaBytes = 100 << 20

// ImportedMedia menyimpan metadata berkas media lampiran backup.
type ImportedMedia struct {
	ChatJID  string
	WAID     string
	Kind     string
	Mime     string
	FileName string
	Size     int64
	SHA      string
	Path     string
}

// ProgressState merepresentasikan status live pengerjaan import.
type ProgressState struct {
	ID            string     `json:"id"`
	Status        string     `json:"status"` // "running", "completed", "failed", "cancelled"
	Stage         string     `json:"stage"`  // "extracting", "decrypting", "reading", "importing", "media", "completed"
	Message       string     `json:"message"`
	Progress      float64    `json:"progress"` // 0.0 - 100.0
	Processed     int        `json:"processed"`
	Total         int        `json:"total"`
	Inserted      int        `json:"inserted"`
	Duplicates    int        `json:"duplicates"`
	MediaAttached int        `json:"media_attached"`
	MediaSkipped  int        `json:"media_skipped"`
	Error         string     `json:"error,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

// ImportStore adalah antarmuka penyimpanan yang dibutuhkan oleh import runner.
type ImportStore interface {
	ImportAliases(ctx context.Context, aliases []AliasEntry) (int, int, error)
	ImportMessages(ctx context.Context, batch []Msg) (int, int, error)
	FilterPendingMedia(ctx context.Context, msgs []Msg) (map[string]bool, error)
	ImportMedia(ctx context.Context, items []ImportedMedia) (int, error)
}

// RunnerConfig memuat parameter input untuk eksekusi import ZIP.
type RunnerConfig struct {
	ZipPath   string
	KeyHex    string
	Since     string // YYYY-MM-DD
	Until     string // YYYY-MM-DD
	Loc       *time.Location
	Store     ImportStore
	Disk      media.Disk
	OnUpdate  func(ProgressState)
}

// ExtractAndImportZip memproses berkas zip backup WhatsApp dan mengimpornya ke database.
func ExtractAndImportZip(ctx context.Context, cfg RunnerConfig, jobID string) (ProgressState, error) {
	state := ProgressState{
		ID:        jobID,
		Status:    "running",
		Stage:     "extracting",
		Message:   "Mengekstrak berkas ZIP backup...",
		Progress:  5.0,
		StartedAt: time.Now().UTC(),
	}
	update := func(s ProgressState) {
		state = s
		if cfg.OnUpdate != nil {
			cfg.OnUpdate(s)
		}
	}
	update(state)

	// Validasi berkas zip
	if cfg.ZipPath == "" {
		err := errors.New("path berkas zip tidak boleh kosong")
		state.Status = "failed"
		state.Error = err.Error()
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}

	st, err := os.Stat(cfg.ZipPath)
	if err != nil || st.IsDir() {
		err := fmt.Errorf("berkas zip %q tidak ditemukan di server", cfg.ZipPath)
		state.Status = "failed"
		state.Error = err.Error()
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}

	key, err := ParseKey(cfg.KeyHex)
	if err != nil {
		state.Status = "failed"
		state.Error = fmt.Sprintf("kunci tidak valid: %v", err)
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}

	// 1. Ekstrak zip ke direktori sementara
	tempDir, err := os.MkdirTemp("", "wa-zip-*")
	if err != nil {
		state.Status = "failed"
		state.Error = fmt.Sprintf("buat folder sementara: %v", err)
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}
	defer os.RemoveAll(tempDir)

	cryptFile, mediaDir, err := extractZipArchive(cfg.ZipPath, tempDir)
	if err != nil {
		state.Status = "failed"
		state.Error = fmt.Sprintf("ekstrak zip: %v", err)
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}
	if cryptFile == "" {
		err := errors.New("tidak ditemukan berkas msgstore.db.crypt14/15 atau msgstore.db di dalam ZIP")
		state.Status = "failed"
		state.Error = err.Error()
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}

	select {
	case <-ctx.Done():
		state.Status = "cancelled"
		state.Message = "Proses dibatalkan pengguna"
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, ctx.Err()
	default:
	}

	// 2. Dekripsi database jika terenkripsi
	state.Stage = "decrypting"
	state.Message = "Mendekripsi database WhatsApp..."
	state.Progress = 15.0
	update(state)

	var sqliteFile string
	if strings.Contains(filepath.Base(cryptFile), ".crypt") {
		enc, err := os.Open(cryptFile)
		if err != nil {
			state.Status = "failed"
			state.Error = fmt.Sprintf("buka crypt file: %v", err)
			now := time.Now().UTC()
			state.FinishedAt = &now
			update(state)
			return state, err
		}
		defer enc.Close()

		tmpDB, err := os.CreateTemp("", "msgstore-*.db")
		if err != nil {
			state.Status = "failed"
			state.Error = fmt.Sprintf("buat tmp db: %v", err)
			now := time.Now().UTC()
			state.FinishedAt = &now
			update(state)
			return state, err
		}
		defer os.Remove(tmpDB.Name())
		_ = tmpDB.Chmod(0o600)

		if err := Decrypt(enc, key, tmpDB); err != nil {
			_ = tmpDB.Close()
			state.Status = "failed"
			state.Error = fmt.Sprintf("dekripsi database gagal (pastikan key 64 hex benar): %v", err)
			now := time.Now().UTC()
			state.FinishedAt = &now
			update(state)
			return state, err
		}
		_ = tmpDB.Close()
		sqliteFile = tmpDB.Name()
	} else {
		// Sudah berupa sqlite biasa (unencrypted msgstore.db)
		sqliteFile = cryptFile
	}

	select {
	case <-ctx.Done():
		state.Status = "cancelled"
		state.Message = "Proses dibatalkan pengguna"
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, ctx.Err()
	default:
	}

	// 3. Buka SQLite database
	db, err := sql.Open("sqlite", "file:"+sqliteFile+"?mode=ro")
	if err != nil {
		state.Status = "failed"
		state.Error = fmt.Sprintf("buka sqlite db: %v", err)
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}
	defer db.Close()

	// Parse filter tanggal
	opt := Options{}
	parseDate := func(v string, plusDay bool) (time.Time, error) {
		if strings.TrimSpace(v) == "" {
			return time.Time{}, nil
		}
		loc := cfg.Loc
		if loc == nil {
			loc = time.UTC
		}
		t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(v), loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("format tanggal %q harus YYYY-MM-DD", v)
		}
		if plusDay {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	if opt.Since, err = parseDate(cfg.Since, false); err != nil {
		state.Status = "failed"
		state.Error = err.Error()
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}
	if opt.Until, err = parseDate(cfg.Until, true); err != nil {
		state.Status = "failed"
		state.Error = err.Error()
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}

	// 4. Impor JID Aliases (LID -> Phone)
	state.Stage = "reading"
	state.Message = "Membaca data kontak dan alias LID..."
	state.Progress = 25.0
	update(state)

	if aliases, err := ReadAliases(ctx, db); err == nil && len(aliases) > 0 {
		_, _, _ = cfg.Store.ImportAliases(ctx, aliases)
	}

	// Hitung total pesan di SQLite untuk persentase progress yang akurat
	var totalMsgs int
	_ = db.QueryRowContext(ctx, "SELECT count(*) FROM message").Scan(&totalMsgs)
	if totalMsgs <= 0 {
		totalMsgs = 1000 // default fallback jika count gagal
	}
	state.Total = totalMsgs

	// 5. Impor pesan per batch
	state.Stage = "importing"
	state.Message = "Mengimpor pesan ke database..."
	state.Progress = 30.0
	update(state)

	var batch []Msg
	var totalIns, totalDup int
	var mediaAttached, mediaSkipped int

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		defer func() { batch = batch[:0] }()

		ins, dup, err := cfg.Store.ImportMessages(ctx, batch)
		if err != nil {
			return err
		}
		totalIns += ins
		totalDup += dup

		if mediaDir != "" && cfg.Disk.Enabled() {
			att, skp, _, _, _, _ := importMediaBatchInternal(ctx, cfg.Store, cfg.Disk, mediaDir, batch)
			mediaAttached += att
			mediaSkipped += skp
		}

		pct := 30.0 + (float64(state.Processed)/float64(state.Total))*65.0
		if pct > 95.0 {
			pct = 95.0
		}
		state.Progress = pct
		state.Inserted = totalIns
		state.Duplicates = totalDup
		state.MediaAttached = mediaAttached
		state.MediaSkipped = mediaSkipped
		state.Message = fmt.Sprintf("Mengimpor pesan: %d diproses (%d baru, %d duplikat)...", state.Processed, totalIns, totalDup)
		update(state)
		return nil
	}

	_, err = Read(ctx, db, opt, func(m Msg) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		state.Processed++
		batch = append(batch, m)
		if len(batch) >= 500 {
			return flush()
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		state.Status = "failed"
		state.Error = fmt.Sprintf("baca pesan: %v", err)
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}
	if err := flush(); err != nil {
		state.Status = "failed"
		state.Error = fmt.Sprintf("simpan batch: %v", err)
		now := time.Now().UTC()
		state.FinishedAt = &now
		update(state)
		return state, err
	}

	// 6. Selesai
	state.Status = "completed"
	state.Stage = "completed"
	state.Progress = 100.0
	state.Message = fmt.Sprintf("Selesai! %d pesan baru tersimpan, %d sudah ada sebelumnya.", totalIns, totalDup)
	if mediaAttached > 0 {
		state.Message += fmt.Sprintf(" %d media berhasil ditautkan.", mediaAttached)
	}
	now := time.Now().UTC()
	state.FinishedAt = &now
	update(state)
	return state, nil
}

func extractZipArchive(zipPath, destDir string) (cryptPath, mediaDir string, err error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", "", fmt.Errorf("buka zip: %w", err)
	}
	defer r.Close()

	for _, f := range r.File {
		clean := filepath.Clean(f.Name)
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		target := filepath.Join(destDir, clean)

		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", "", err
		}

		rc, err := f.Open()
		if err != nil {
			return "", "", err
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			_ = rc.Close()
			return "", "", err
		}
		_, copyErr := io.Copy(out, rc)
		_ = out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return "", "", copyErr
		}
	}

	// Cari berkas crypt/sqlite dan folder media
	_ = filepath.Walk(destDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		base := strings.ToLower(info.Name())
		if !info.IsDir() {
			if (strings.HasPrefix(base, "msgstore") && (strings.Contains(base, ".crypt") || strings.HasSuffix(base, ".db"))) ||
				base == "msgstore.db.crypt15" || base == "msgstore.db.crypt14" {
				if cryptPath == "" {
					cryptPath = path
				}
			}
		} else {
			if base == "media" || base == "whatsapp business" || base == "whatsapp" {
				if mediaDir == "" {
					mediaDir = path
				}
			}
		}
		return nil
	})

	return cryptPath, mediaDir, nil
}

func importMediaBatchInternal(ctx context.Context, st ImportStore, disk media.Disk, mediaDir string, batch []Msg) (attached, skipped, found, missing, thumbs int, err error) {
	var withMedia []Msg
	for _, m := range batch {
		if m.MediaPath != "" {
			withMedia = append(withMedia, m)
		}
	}
	if len(withMedia) == 0 {
		return 0, 0, 0, 0, 0, nil
	}
	need, err := st.FilterPendingMedia(ctx, withMedia)
	if err != nil {
		return 0, 0, 0, 0, 0, err
	}
	skipped = len(withMedia) - len(need)
	var items []ImportedMedia
	for _, m := range withMedia {
		if !need[m.ChatJID+"\x00"+m.WAID] {
			continue
		}
		src := resolveMediaInternal(mediaDir, m.MediaPath)
		if src == "" {
			missing++
			continue
		}
		found++
		it, thm, ok := storeOneMediaInternal(disk, m, src)
		if !ok {
			missing++
			continue
		}
		if thm {
			thumbs++
		}
		items = append(items, it)
	}
	if len(items) > 0 {
		attached, err = st.ImportMedia(ctx, items)
		if err != nil {
			return 0, skipped, found, missing, thumbs, err
		}
	}
	return attached, skipped, found, missing, thumbs, nil
}

func storeOneMediaInternal(disk media.Disk, m Msg, src string) (it ImportedMedia, thumbMade, ok bool) {
	f, err := os.Open(src)
	if err != nil {
		return it, false, false
	}
	defer f.Close()

	ctype := detectMimeInternal(f, m.MediaMime, src)
	sha, size, rel, err := disk.Save(f, maxBackupMediaBytes)
	if err != nil {
		return it, false, false
	}
	if m.Type == "image" || strings.HasPrefix(ctype, "image/") {
		if outRel, _, terr := disk.EnsureThumb(rel, ctype, media.DefaultThumbDim); terr == nil && outRel != rel {
			thumbMade = true
		}
	}
	fname := strings.TrimSpace(m.MediaName)
	if fname == "" {
		fname = filepath.Base(src)
	}
	return ImportedMedia{
		ChatJID:  m.ChatJID,
		WAID:     m.WAID,
		Kind:     m.Type,
		Mime:     ctype,
		FileName: fname,
		Size:     size,
		SHA:      sha,
		Path:     rel,
	}, thumbMade, true
}

func resolveMediaInternal(baseDir, relPath string) string {
	slash := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if slash == "" {
		return ""
	}
	clean := filepath.Clean(filepath.FromSlash(slash))
	if clean == "." || !filepath.IsLocal(clean) {
		return ""
	}
	candidates := []string{filepath.Join(baseDir, clean)}
	if strings.HasPrefix(slash, "Media/") {
		trimmed := filepath.FromSlash(strings.TrimPrefix(slash, "Media/"))
		candidates = append(candidates, filepath.Join(baseDir, trimmed))
	}
	candidates = append(candidates,
		filepath.Join(baseDir, "WhatsApp Business", clean),
		filepath.Join(baseDir, "WhatsApp", clean),
	)
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func detectMimeInternal(f *os.File, hintMime, path string) string {
	var head [512]byte
	n, _ := f.Read(head[:])
	_, _ = f.Seek(0, 0)

	det := baseMimeInternal(http.DetectContentType(head[:n]))
	hint := baseMimeInternal(hintMime)
	if det == "application/ogg" && strings.HasPrefix(hint, "audio/") {
		return hint
	}
	if det != "" && det != "application/octet-stream" && det != "application/zip" && det != "text/plain" {
		return det
	}
	if hint != "" && hint != "application/octet-stream" {
		return hint
	}
	if ext := baseMimeInternal(stdmime.TypeByExtension(filepath.Ext(path))); ext != "" {
		return ext
	}
	if det != "" {
		return det
	}
	return "application/octet-stream"
}

func baseMimeInternal(m string) string {
	if mt, _, err := stdmime.ParseMediaType(m); err == nil {
		return strings.ToLower(mt)
	}
	return strings.ToLower(strings.TrimSpace(m))
}

// Manager mengelola pengerjaan import di background (singleton concurrency).
type Manager struct {
	mu     sync.RWMutex
	active *ProgressState
	cancel context.CancelFunc
}

func NewManager() *Manager {
	return &Manager{}
}

func (m *Manager) Status() *ProgressState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.active == nil {
		return nil
	}
	cp := *m.active
	return &cp
}

func (m *Manager) Start(cfg RunnerConfig) (ProgressState, error) {
	m.mu.Lock()
	if m.active != nil && m.active.Status == "running" {
		cp := *m.active
		m.mu.Unlock()
		return cp, errors.New("sedang ada proses import lain yang berjalan")
	}

	jobID := fmt.Sprintf("job-%d", time.Now().Unix())
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel

	state := ProgressState{
		ID:        jobID,
		Status:    "running",
		Stage:     "starting",
		Message:   "Memulai proses import...",
		StartedAt: time.Now().UTC(),
	}
	m.active = &state
	m.mu.Unlock()

	cfg.OnUpdate = func(s ProgressState) {
		m.mu.Lock()
		m.active = &s
		m.mu.Unlock()
	}

	go func() {
		_, _ = ExtractAndImportZip(ctx, cfg, jobID)
	}()

	return state, nil
}

func (m *Manager) Cancel() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil && m.active != nil && m.active.Status == "running" {
		m.cancel()
		m.active.Status = "cancelled"
		m.active.Message = "Dibatalkan oleh pengguna"
		now := time.Now().UTC()
		m.active.FinishedAt = &now
		return true
	}
	return false
}
