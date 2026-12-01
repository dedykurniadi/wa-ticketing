// Package media: penyimpanan berkas lampiran di disk dan pengunduh lampiran masuk.
package media

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

var ErrTooLarge = errors.New("berkas terlalu besar")

// Disk menyimpan berkas secara content-addressed: <Dir>/ab/cd/<sha256>.
// Berkas identik hanya disimpan sekali.
type Disk struct{ Dir string }

func (d Disk) Enabled() bool { return d.Dir != "" }

// Save menulis isi r ke disk. Mengembalikan sha256, ukuran, dan path relatif terhadap Dir.
func (d Disk) Save(r io.Reader, maxBytes int64) (sha string, size int64, rel string, err error) {
	if !d.Enabled() {
		return "", 0, "", errors.New("MEDIA_DIR belum diatur")
	}
	tmpDir := filepath.Join(d.Dir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o750); err != nil {
		return "", 0, "", fmt.Errorf("buat folder media: %w", err)
	}
	f, err := os.CreateTemp(tmpDir, "up-*")
	if err != nil {
		return "", 0, "", fmt.Errorf("buat berkas sementara: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp) // tidak berefek jika sudah di-rename

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, maxBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, "", fmt.Errorf("tulis berkas: %w", err)
	}
	if n > maxBytes {
		return "", 0, "", ErrTooLarge
	}

	sha = hex.EncodeToString(h.Sum(nil))
	rel = filepath.Join(sha[:2], sha[2:4], sha)
	dst := filepath.Join(d.Dir, rel)
	if _, err := os.Stat(dst); err == nil {
		return sha, n, rel, nil // sudah ada (berkas identik)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return "", 0, "", fmt.Errorf("buat folder tujuan: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", 0, "", fmt.Errorf("pindahkan berkas: %w", err)
	}
	return sha, n, rel, nil
}

// Open membuka berkas dari path relatif; menolak path yang keluar dari Dir.
func (d Disk) Open(rel string) (*os.File, error) {
	if !d.Enabled() {
		return nil, errors.New("MEDIA_DIR belum diatur")
	}
	if rel == "" || !filepath.IsLocal(rel) {
		return nil, errors.New("path media tidak valid")
	}
	return os.Open(filepath.Join(d.Dir, rel))
}

// Stats menghitung jumlah berkas dan total ukuran byte pada Dir (melewati folder tmp).
func (d Disk) Stats() (files int64, sizeBytes int64, err error) {
	if !d.Enabled() {
		return 0, 0, nil
	}
	err = filepath.WalkDir(d.Dir, func(path string, de fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if de.IsDir() {
			if path != d.Dir && de.Name() == "tmp" {
				return filepath.SkipDir
			}
			return nil
		}
		info, ierr := de.Info()
		if ierr != nil {
			return nil
		}
		if info.Mode().IsRegular() {
			files++
			sizeBytes += info.Size()
		}
		return nil
	})
	return files, sizeBytes, err
}
