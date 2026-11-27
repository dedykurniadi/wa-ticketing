package realtime

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	wsGUID         = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxControlSize = 125
	maxReadPayload = 64 << 10
	writeTimeout   = 10 * time.Second
)

const (
	opCont  = 0x0
	opText  = 0x1
	opBin   = 0x2
	opClose = 0x8
	opPing  = 0x9
	opPong  = 0xA
)

var (
	ErrBadHandshake = errors.New("handshake websocket tidak valid")
	ErrBadOrigin    = errors.New("origin websocket tidak diizinkan")
)

// WSConn adalah koneksi WebSocket RFC 6455 sisi server tanpa dependensi eksternal.
type WSConn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	cmu  sync.Mutex
	done bool
}

// Upgrade memvalidasi permintaan WebSocket (termasuk pemeriksaan Origin untuk mencegah
// Cross-Site WebSocket Hijacking) dan melakukan upgrade HTTP ke koneksi WebSocket.
func Upgrade(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	if r.Method != http.MethodGet {
		return nil, ErrBadHandshake
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") ||
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") ||
		strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		return nil, ErrBadHandshake
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 16 {
		return nil, ErrBadHandshake
	}
	if !sameOrigin(r) {
		return nil, ErrBadOrigin
	}

	rc := http.NewResponseController(w)
	conn, brw, err := rc.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack koneksi: %w", err)
	}

	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"

	_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := io.WriteString(conn, resp); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetWriteDeadline(time.Time{})

	return &WSConn{conn: conn, br: brw.Reader}, nil
}

func headerHasToken(h http.Header, key, want string) bool {
	for _, val := range h.Values(key) {
		for _, part := range strings.Split(val, ",") {
			if strings.EqualFold(strings.TrimSpace(part), want) {
				return true
			}
		}
	}
	return false
}

func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true // klien non-browser
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		if xfHost := r.Header.Get("X-Forwarded-Host"); xfHost != "" {
			first := strings.TrimSpace(strings.Split(xfHost, ",")[0])
			if strings.EqualFold(u.Host, first) {
				return true
			}
		}
	}
	return false
}

// WriteText mengirim satu frame teks ke klien.
func (c *WSConn) WriteText(data []byte) error {
	return c.writeFrame(opText, data)
}

// WritePing mengirim control frame Ping.
func (c *WSConn) WritePing() error {
	return c.writeFrame(opPing, nil)
}

// Close mengirim frame Close (opsional dengan kode) dan menutup koneksi TCP.
func (c *WSConn) Close() error {
	c.cmu.Lock()
	if c.done {
		c.cmu.Unlock()
		return nil
	}
	c.done = true
	c.cmu.Unlock()

	var payload [2]byte
	binary.BigEndian.PutUint16(payload[:], 1000)
	_ = c.writeFrame(opClose, payload[:])
	return c.conn.Close()
}

func (c *WSConn) writeFrame(opcode byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	var hdr [10]byte
	hdr[0] = 0x80 | (opcode & 0x0F)
	n := len(payload)
	hlen := 2
	switch {
	case n < 126:
		hdr[1] = byte(n)
	case n <= 0xFFFF:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hlen = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hlen = 10
	}

	_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := c.conn.Write(hdr[:hlen]); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// ReadLoop membaca frame masuk hingga koneksi ditutup atau timeout.
// Control frame Ping dijawab otomatis dengan Pong; frame Close mengakhiri loop.
func (c *WSConn) ReadLoop(readTimeout time.Duration) error {
	for {
		if readTimeout > 0 {
			_ = c.conn.SetReadDeadline(time.Now().Add(readTimeout))
		}
		opcode, payload, err := c.readFrame()
		if err != nil {
			return err
		}
		switch opcode {
		case opClose:
			_ = c.writeFrame(opClose, closeReplyPayload(payload))
			return io.EOF
		case opPing:
			if err := c.writeFrame(opPong, payload); err != nil {
				return err
			}
		case opPong, opText, opBin, opCont:
		default:
			_ = c.writeCloseCode(1002)
			return errors.New("opcode websocket tidak didukung")
		}
	}
}

func closeReplyPayload(p []byte) []byte {
	if len(p) >= 2 {
		return p[:2]
	}
	return nil
}

func (c *WSConn) writeCloseCode(code uint16) error {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], code)
	return c.writeFrame(opClose, b[:])
}

func (c *WSConn) readFrame() (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return 0, nil, err
	}
	fin := hdr[0]&0x80 != 0
	rsv := hdr[0] & 0x70
	opcode := hdr[0] & 0x0F
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7F)

	if rsv != 0 || !masked {
		_ = c.writeCloseCode(1002)
		return 0, nil, errors.New("frame websocket tidak valid")
	}
	isCtrl := opcode&0x08 != 0
	if isCtrl && (!fin || length > maxControlSize) {
		_ = c.writeCloseCode(1002)
		return 0, nil, errors.New("control frame tidak valid")
	}

	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > maxReadPayload {
		_ = c.writeCloseCode(1009)
		return 0, nil, errors.New("pesan websocket terlalu besar")
	}

	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return 0, nil, err
	}
	payload := make([]byte, int(length))
	if length > 0 {
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return 0, nil, err
		}
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}
