// Package fetch mengunduh gambar dari URL luar dengan aman (batas ukuran, hanya
// gambar, menolak alamat internal untuk mencegah SSRF).
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Fetcher struct {
	MaxBytes     int64 // default 2 MB
	AllowPrivate bool  // hanya untuk tes: izinkan http dan alamat lokal

	once   sync.Once
	client *http.Client
}

func blockInternal(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return errors.New("alamat tujuan tidak diizinkan")
	}
	return nil
}

func (f *Fetcher) http() *http.Client {
	f.once.Do(func() {
		d := &net.Dialer{Timeout: 10 * time.Second}
		if !f.AllowPrivate {
			d.Control = blockInternal
		}
		f.client = &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				Proxy:               nil, // tidak lewat proxy: pemeriksaan alamat harus pada tujuan sebenarnya
				DialContext:         d.DialContext,
				TLSHandshakeTimeout: 10 * time.Second,
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("terlalu banyak redirect")
				}
				return f.checkScheme(req.URL)
			},
		}
	})
	return f.client
}

func (f *Fetcher) checkScheme(u *url.URL) error {
	if u.Scheme == "https" || (f.AllowPrivate && u.Scheme == "http") {
		return nil
	}
	return fmt.Errorf("skema %q tidak diizinkan", u.Scheme)
}

// Image mengunduh gambar dan mengembalikan mime hasil deteksi isi (bukan header server).
func (f *Fetcher) Image(ctx context.Context, rawURL string) (string, []byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", nil, errors.New("URL tidak valid")
	}
	if err := f.checkScheme(u); err != nil {
		return "", nil, err
	}
	max := f.MaxBytes
	if max <= 0 {
		max = 2 << 20
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := f.http().Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("server membalas %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return "", nil, err
	}
	if int64(len(data)) > max {
		return "", nil, fmt.Errorf("gambar lebih dari %d byte", max)
	}
	mime := http.DetectContentType(data)
	if !strings.HasPrefix(mime, "image/") {
		return "", nil, fmt.Errorf("bukan gambar (%s)", mime)
	}
	return mime, data, nil
}
