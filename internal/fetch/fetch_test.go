package fetch

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var png = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}

func TestImageOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain") // header bohong; isi yang dipakai
		_, _ = w.Write(png)
	}))
	defer srv.Close()
	f := &Fetcher{AllowPrivate: true}
	mime, data, err := f.Image(context.Background(), srv.URL)
	if err != nil || mime != "image/png" || !bytes.Equal(data, png) {
		t.Fatalf("mime=%q err=%v", mime, err)
	}
}

func TestImageRejects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html":
			_, _ = w.Write([]byte("<html>x</html>"))
		case "/big":
			_, _ = w.Write(append(append([]byte{}, png...), make([]byte, 5000)...))
		case "/404":
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := &Fetcher{AllowPrivate: true, MaxBytes: 1000}
	for path, want := range map[string]string{"/html": "bukan gambar", "/big": "lebih dari", "/404": "404"} {
		if _, _, err := f.Image(context.Background(), srv.URL+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err=%v, want %q", path, err, want)
		}
	}
}

func TestImageBlocksInternalAndHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(png) }))
	defer srv.Close()
	f := &Fetcher{} // mode produksi
	if _, _, err := f.Image(context.Background(), srv.URL); err == nil || !strings.Contains(err.Error(), "skema") {
		t.Errorf("http harus ditolak: %v", err)
	}
	if _, _, err := f.Image(context.Background(), "https://127.0.0.1:1/x.png"); err == nil {
		t.Error("loopback harus ditolak")
	}
	if _, _, err := f.Image(context.Background(), "https://169.254.169.254/latest"); err == nil {
		t.Error("link-local harus ditolak")
	}
	if _, _, err := f.Image(context.Background(), "ftp://x/y"); err == nil {
		t.Error("ftp harus ditolak")
	}
}
