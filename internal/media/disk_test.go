package media

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiskSaveDedupeAndOpen(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	sha1, n, rel1, err := d.Save(strings.NewReader("halo"), 100)
	if err != nil || n != 4 {
		t.Fatal(err, n)
	}
	sha2, _, rel2, err := d.Save(strings.NewReader("halo"), 100)
	if err != nil || sha1 != sha2 || rel1 != rel2 {
		t.Fatalf("dedupe gagal: %v %v %v", err, rel1, rel2)
	}
	if rel1 != filepath.Join(sha1[:2], sha1[2:4], sha1) {
		t.Errorf("layout path: %s", rel1)
	}
	f, err := d.Open(rel1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "halo" {
		t.Errorf("isi: %q", b)
	}
	// tmp tidak boleh tersisa
	ents, _ := os.ReadDir(filepath.Join(d.Dir, "tmp"))
	if len(ents) != 0 {
		t.Errorf("sisa tmp: %v", ents)
	}
}

func TestDiskTooLarge(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	_, _, _, err := d.Save(bytes.NewReader(make([]byte, 11)), 10)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if _, _, _, err := d.Save(bytes.NewReader(make([]byte, 10)), 10); err != nil {
		t.Errorf("tepat batas harus lolos: %v", err)
	}
}

func TestDiskOpenRejectsTraversal(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	for _, p := range []string{"", "../x", "/etc/passwd", "a/../../x"} {
		if _, err := d.Open(p); err == nil {
			t.Errorf("%q harus ditolak", p)
		}
	}
	if _, err := (Disk{}).Open("a"); err == nil {
		t.Error("Dir kosong harus galat")
	}
}
