package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveBackupMedia(t *testing.T) {
	root := t.TempDir()
	wb := filepath.Join(root, "WhatsApp Business")
	mediaRoot := filepath.Join(wb, "Media")
	img := filepath.Join(mediaRoot, "WhatsApp Business Images", "IMG-1.jpg")
	if err := os.MkdirAll(filepath.Dir(img), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img, []byte("jpg"), 0o640); err != nil {
		t.Fatal(err)
	}

	rel := "Media/WhatsApp Business Images/IMG-1.jpg"
	for _, base := range []string{root, wb, mediaRoot} {
		if got := resolveBackupMedia(base, rel); got != img {
			t.Errorf("resolve(%q, %q) = %q, want %q", base, rel, got, img)
		}
	}
	for _, bad := range []string{"", "../etc/passwd", "/etc/passwd", "Media/../../secret"} {
		if got := resolveBackupMedia(wb, bad); got != "" {
			t.Errorf("path tidak aman %q harus kosong, dapat %q", bad, got)
		}
	}
}

func TestDetectBackupMediaMime(t *testing.T) {
	dir := t.TempDir()
	pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}
	p1 := filepath.Join(dir, "foto.bin")
	if err := os.WriteFile(p1, pngBytes, 0o640); err != nil {
		t.Fatal(err)
	}
	f1, err := os.Open(p1)
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()
	if got := detectBackupMediaMime(f1, "application/octet-stream", p1); got != "image/png" {
		t.Errorf("deteksi png: %q", got)
	}

	// ZIP signature + hint xlsx harus menjaga MIME xlsx dari hint
	p2 := filepath.Join(dir, "rekap.xlsx")
	if err := os.WriteFile(p2, []byte{'P', 'K', 3, 4, 0, 0}, 0o640); err != nil {
		t.Fatal(err)
	}
	f2, err := os.Open(p2)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	wantXlsx := "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	if got := detectBackupMediaMime(f2, wantXlsx, p2); got != wantXlsx {
		t.Errorf("deteksi xlsx: %q, want %q", got, wantXlsx)
	}
}
