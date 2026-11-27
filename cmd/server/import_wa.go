package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	stdmime "mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // driver SQLite murni Go (tanpa CGO)

	"wa-ticketing/internal/media"
	"wa-ticketing/internal/store"
	"wa-ticketing/internal/wabackup"
)

const maxBackupMediaBytes = 100 << 20

const importUsage = `server import-wa --file msgstore.db.crypt15 (--key-file K | env WA_BACKUP_KEY | --key HEX)
                 [--media-dir DIR] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--chat JID ...] [--dry-run]
  --media-dir  folder backup Media WhatsApp (mis. ".../WhatsApp Business" atau ".../Media")
  --dry-run    dekripsi + baca saja, cetak jumlah per chat, tidak menulis ke database
  --chat       batasi ke chat tertentu (boleh berulang), mis. 120363xxxx@g.us atau 62812xxxx@s.whatsapp.net
  Tanggal memakai zona waktu aplikasi; --until inklusif.`

type listFlag map[string]bool

func (l listFlag) String() string { return "" }
func (l listFlag) Set(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return errors.New("jid kosong")
	}
	l[v] = true
	return nil
}

func importWA(ctx context.Context, st *store.Store, loc *time.Location, disk media.Disk, args []string) error {
	fs := flag.NewFlagSet("import-wa", flag.ContinueOnError)
	file := fs.String("file", "", "berkas msgstore.db.crypt15")
	keyHex := fs.String("key", "", "kunci 64 hex (terlihat di daftar proses; lebih aman --key-file/env)")
	keyFile := fs.String("key-file", "", "berkas berisi kunci 64 hex")
	mediaDir := fs.String("media-dir", "", "folder backup Media WhatsApp")
	since := fs.String("since", "", "YYYY-MM-DD")
	until := fs.String("until", "", "YYYY-MM-DD")
	dry := fs.Bool("dry-run", false, "tanpa menulis ke database")
	chats := listFlag{}
	fs.Var(chats, "chat", "jid chat (berulang)")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, importUsage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		fs.Usage()
		return errors.New("--file wajib")
	}
	if *mediaDir != "" && !*dry && !disk.Enabled() {
		return errors.New("MEDIA_DIR belum diatur")
	}

	raw := *keyHex
	switch {
	case *keyFile != "":
		b, err := os.ReadFile(*keyFile)
		if err != nil {
			return fmt.Errorf("baca key-file: %w", err)
		}
		raw = string(b)
	case raw == "":
		raw = os.Getenv("WA_BACKUP_KEY")
	}
	key, err := wabackup.ParseKey(raw)
	if err != nil {
		return err
	}

	opt := wabackup.Options{Chats: chats}
	parse := func(v string, plusDay bool) (t time.Time, err error) {
		if v == "" {
			return t, nil
		}
		t, err = time.ParseInLocation("2006-01-02", v, loc)
		if err != nil {
			return t, fmt.Errorf("tanggal %q harus YYYY-MM-DD", v)
		}
		if plusDay {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	if opt.Since, err = parse(*since, false); err != nil {
		return err
	}
	if opt.Until, err = parse(*until, true); err != nil {
		return err
	}

	// dekripsi ke berkas sementara (0600), dihapus setelah selesai
	enc, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer enc.Close()
	tmp, err := os.CreateTemp("", "msgstore-*.db")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	fmt.Println("Mendekripsi…")
	if err := wabackup.Decrypt(enc, key, tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	db, err := sql.Open("sqlite", "file:"+tmp.Name()+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()

	type tally struct{ n, ins, dup int }
	perChat := map[string]*tally{}
	var batch []wabackup.Msg
	var totalIns, totalDup int
	var mediaRefs, mediaFound, mediaMissing, mediaAttached, mediaSkipped, thumbMade int
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		defer func() { batch = batch[:0] }()
		if *dry {
			if *mediaDir != "" {
				for _, m := range batch {
					if m.MediaPath == "" {
						continue
					}
					if resolveBackupMedia(*mediaDir, m.MediaPath) != "" {
						mediaFound++
					} else {
						mediaMissing++
					}
				}
			}
			return nil
		}
		ins, dup, err := st.ImportMessages(ctx, batch)
		if err != nil {
			return err
		}
		totalIns, totalDup = totalIns+ins, totalDup+dup
		if *mediaDir != "" {
			att, skp, fnd, miss, thm, err := importMediaBatch(ctx, st, disk, *mediaDir, batch)
			if err != nil {
				return err
			}
			mediaAttached += att
			mediaSkipped += skp
			mediaFound += fnd
			mediaMissing += miss
			thumbMade += thm
			fmt.Printf("  … %d pesan baru, %d sudah ada | media: %d baru, %d dilewati\n", totalIns, totalDup, mediaAttached, mediaSkipped)
		} else {
			fmt.Printf("  … %d baru, %d sudah ada\n", totalIns, totalDup)
		}
		return nil
	}
	aliases, err := wabackup.ReadAliases(ctx, db)
	if err != nil {
		return fmt.Errorf("baca alias lid: %w", err)
	}
	var aliasN, aliasContactsN int
	if !*dry && len(aliases) > 0 {
		aliasN, aliasContactsN, err = st.ImportAliases(ctx, aliases)
		if err != nil {
			return err
		}
		fmt.Printf("Pemetaan LID diimpor: %d alias, %d nama cadangan.\n", aliasN, aliasContactsN)
	} else if *dry && len(aliases) > 0 {
		fmt.Printf("Pemetaan LID terbaca: %d entri.\n", len(aliases))
	}

	fmt.Println("Membaca pesan…")
	stats, err := wabackup.Read(ctx, db, opt, func(m wabackup.Msg) error {
		t := perChat[m.ChatJID]
		if t == nil {
			t = &tally{}
			perChat[m.ChatJID] = t
		}
		t.n++
		if m.MediaPath != "" {
			mediaRefs++
		}
		batch = append(batch, m)
		if len(batch) >= 1000 {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}

	keys := make([]string, 0, len(perChat))
	for k := range perChat {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return perChat[keys[i]].n > perChat[keys[j]].n })
	fmt.Printf("\nPesan dibaca: %d (dari LID terpetakan: %d), valid: %d, dilewati: %d\n",
		stats.Read, stats.MappedLID, sumTally(perChat, func(t *tally) int { return t.n }),
		stats.Read-sumTally(perChat, func(t *tally) int { return t.n }))
	for reason, n := range stats.Skipped {
		fmt.Printf("  dilewati %d: %s\n", n, reason)
	}
	fmt.Println("Per chat:")
	for i, k := range keys {
		if i == 30 {
			fmt.Printf("  … dan %d chat lain\n", len(keys)-30)
			break
		}
		fmt.Printf("  %6d  %s\n", perChat[k].n, k)
	}
	if *mediaDir != "" {
		if *dry {
			fmt.Printf("\nMedia tercatat: %d (ditemukan di disk: %d, tidak ditemukan: %d)\n", mediaRefs, mediaFound, mediaMissing)
		} else {
			fmt.Printf("\nMedia tercatat: %d · ditemukan: %d · diimpor baru: %d · thumbnail: %d · sudah ada: %d · tidak ada di disk: %d\n",
				mediaRefs, mediaFound, mediaAttached, thumbMade, mediaSkipped, mediaMissing)
		}
	}
	if *dry {
		fmt.Println("\n--dry-run: tidak ada yang ditulis ke database.")
		return nil
	}
	fmt.Printf("\nSelesai: %d pesan baru, %d sudah ada (dibiarkan).\n", totalIns, totalDup)
	if *mediaDir == "" && mediaRefs > 0 {
		fmt.Printf("Catatan: ditemukan %d referensi media; tambahkan --media-dir untuk ikut mengimpor berkas media lokal.\n", mediaRefs)
	}
	return nil
}

func importMediaBatch(ctx context.Context, st *store.Store, disk media.Disk, mediaDir string, batch []wabackup.Msg) (attached, skipped, found, missing, thumbs int, err error) {
	var withMedia []wabackup.Msg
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
	var items []store.ImportedMedia
	for _, m := range withMedia {
		if !need[m.ChatJID+"\x00"+m.WAID] {
			continue
		}
		src := resolveBackupMedia(mediaDir, m.MediaPath)
		if src == "" {
			missing++
			continue
		}
		found++
		it, thm, ok := storeOneBackupMedia(disk, m, src)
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

func storeOneBackupMedia(disk media.Disk, m wabackup.Msg, src string) (it store.ImportedMedia, thumbMade, ok bool) {
	f, err := os.Open(src)
	if err != nil {
		return it, false, false
	}
	defer f.Close()

	ctype := detectBackupMediaMime(f, m.MediaMime, src)
	sha, size, rel, err := disk.Save(f, maxBackupMediaBytes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "peringatan: lewati media %s: %v\n", src, err)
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
	return store.ImportedMedia{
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

func resolveBackupMedia(baseDir, relPath string) string {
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

func detectBackupMediaMime(f *os.File, hintMime, path string) string {
	var head [512]byte
	n, _ := f.Read(head[:])
	_, _ = f.Seek(0, 0)

	det := baseMediaMime(http.DetectContentType(head[:n]))
	hint := baseMediaMime(hintMime)
	if det == "application/ogg" && strings.HasPrefix(hint, "audio/") {
		return hint
	}
	if det != "" && det != "application/octet-stream" && det != "application/zip" && det != "text/plain" {
		return det
	}
	if hint != "" && hint != "application/octet-stream" {
		return hint
	}
	if ext := baseMediaMime(stdmime.TypeByExtension(filepath.Ext(path))); ext != "" {
		return ext
	}
	if det != "" {
		return det
	}
	return "application/octet-stream"
}

func baseMediaMime(m string) string {
	if mt, _, err := stdmime.ParseMediaType(m); err == nil {
		return strings.ToLower(mt)
	}
	return strings.ToLower(strings.TrimSpace(m))
}

func sumTally[T any](m map[string]*T, f func(*T) int) int {
	n := 0
	for _, v := range m {
		n += f(v)
	}
	return n
}
