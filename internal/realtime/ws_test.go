package realtime

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func dialTestWS(t *testing.T, srv *httptest.Server, headers map[string]string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	req := "GET /ws HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n" +
		"Sec-WebSocket-Version: 13\r\n"
	for k, v := range headers {
		req += k + ": " + v + "\r\n"
	}
	req += "\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	return conn, br, resp
}

func writeClientFrame(t *testing.T, conn net.Conn, opcode byte, payload []byte) {
	t.Helper()
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	var hdr []byte
	hdr = append(hdr, 0x80|opcode)
	n := len(payload)
	if n < 126 {
		hdr = append(hdr, 0x80|byte(n))
	} else {
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := conn.Write(append(hdr, masked...)); err != nil {
		t.Fatal(err)
	}
}

func readServerFrame(t *testing.T, br *bufio.Reader) (byte, []byte) {
	t.Helper()
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		t.Fatal(err)
	}
	if hdr[1]&0x80 != 0 {
		t.Fatal("frame dari server tidak boleh di-mask")
	}
	length := int(hdr[1] & 0x7F)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			t.Fatal(err)
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(br, payload); err != nil {
		t.Fatal(err)
	}
	return hdr[0] & 0x0F, payload
}

func TestWSHandshakeAndFrames(t *testing.T) {
	msgCh := make(chan string, 1)
	errCh := make(chan error, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := Upgrade(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer ws.Close()
		if err := ws.WriteText([]byte(`{"type":"chats"}`)); err != nil {
			errCh <- err
			return
		}
		if err := ws.WritePing(); err != nil {
			errCh <- err
			return
		}
		msgCh <- "ready"
		errCh <- ws.ReadLoop(2 * time.Second)
	}))
	defer srv.Close()

	conn, br, resp := dialTestWS(t, srv, nil)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d, want 101", resp.StatusCode)
	}
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("Sec-WebSocket-Accept salah: %q", got)
	}

	<-msgCh
	op, payload := readServerFrame(t, br)
	if op != opText || string(payload) != `{"type":"chats"}` {
		t.Fatalf("frame teks salah: op=%d payload=%q", op, payload)
	}
	op, _ = readServerFrame(t, br)
	if op != opPing {
		t.Fatalf("frame ping diharapkan, dapat op=%d", op)
	}

	// Klien kirim ping -> server membalas pong
	writeClientFrame(t, conn, opPing, []byte("hi"))
	op, payload = readServerFrame(t, br)
	if op != opPong || string(payload) != "hi" {
		t.Fatalf("pong salah: op=%d payload=%q", op, payload)
	}

	// Klien kirim close -> server balas close & keluar bersih
	writeClientFrame(t, conn, opClose, []byte{0x03, 0xe8})
	op, _ = readServerFrame(t, br)
	if op != opClose {
		t.Fatalf("close balasan diharapkan, dapat op=%d", op)
	}
	if err := <-errCh; !errors.Is(err, io.EOF) {
		t.Errorf("ReadLoop err = %v, want EOF", err)
	}
}

func TestWSRejectsCrossOriginAndBadHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := Upgrade(w, r)
		if err != nil {
			if errors.Is(err, ErrBadOrigin) {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = ws.Close()
	}))
	defer srv.Close()

	// Cross-origin harus ditolak 403
	_, _, resp := dialTestWS(t, srv, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin status %d, want 403", resp.StatusCode)
	}

	// Same-origin harus berhasil 101
	addr := strings.TrimPrefix(srv.URL, "http://")
	_, _, resp = dialTestWS(t, srv, map[string]string{"Origin": "http://" + addr})
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Errorf("same-origin status %d, want 101", resp.StatusCode)
	}

	// Permintaan HTTP biasa tanpa header upgrade harus ditolak 400
	r, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Errorf("non-ws status %d, want 400", r.StatusCode)
	}
}
