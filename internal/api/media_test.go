package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wa-ticketing/internal/media"
	"wa-ticketing/internal/model"
)

// png 1x1 valid
var tinyPNG = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1f, 0x15, 0xc4, 0x89}

func loggedIn(t *testing.T, e *env) *http.Cookie {
	t.Helper()
	rr := e.req("POST", "/api/login", `{"username":"budi","password":"pw-benar"}`, nil)
	for _, c := range rr.Result().Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	t.Fatal("tidak ada cookie login")
	return nil
}

func mediaEnv(t *testing.T) (*env, *http.Cookie, string) {
	e := newEnv(t)
	dir := t.TempDir()
	mux := http.NewServeMux()
	loc := e.store
	srv := &Server{Store: loc, Gateway: e.gw, Disk: media.Disk{Dir: dir}, SendEnabled: true}
	srv.Routes(mux)
	e.srv = mux
	return e, loggedIn(t, e), dir
}

func multipartBody(t *testing.T, name string, data []byte, caption string) (*bytes.Buffer, string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}
	fw, _ := w.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = w.Close()
	return &b, w.FormDataContentType()
}

func TestSendMediaOK(t *testing.T) {
	e, ck, dir := mediaEnv(t)
	body, ct := multipartBody(t, "foto.png", tinyPNG, "lihat ini")
	r := httptest.NewRequest("POST", "/api/chats/1/send-media", body)
	r.Header.Set("Content-Type", ct)
	r.Header.Set("X-Requested-With", "fetch")
	r.AddCookie(ck)
	rr := httptest.NewRecorder()
	e.srv.ServeHTTP(rr, r)
	if rr.Code != 200 {
		t.Fatalf("status %d: %s", rr.Code, rr.Body)
	}
	if e.gw.media == nil || e.gw.media.Kind != "image" || e.gw.media.Mime != "image/png" ||
		e.gw.media.Caption != "lihat ini" || e.gw.media.FileName != "foto.png" {
		t.Fatalf("upload ke gateway salah: %+v", e.gw.media)
	}
	if len(e.store.attached) != 1 || e.store.attached[0].Path == "" {
		t.Fatalf("lampiran tidak tercatat: %+v", e.store.attached)
	}
	if _, err := os.Stat(filepath.Join(dir, e.store.attached[0].Path)); err != nil {
		t.Fatalf("berkas tidak ada di disk: %v", err)
	}
	if e.store.saved[0].Type != "image" || e.store.saved[0].Body != "lihat ini" {
		t.Fatalf("pesan keluar salah: %+v", e.store.saved[0])
	}

	// Upload gambar besar (> 48 KB & > 480px) harus langsung membuat file thumbnail di disk
	big := image.NewNRGBA(image.Rect(0, 0, 1000, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1000; x++ {
			big.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x*73 ^ y*137) + x),
				G: uint8((y*97 ^ x*53) + y),
				B: uint8(((x + y) * 193) ^ (x * y)),
				A: 255,
			})
		}
	}
	var bigBuf bytes.Buffer
	if err := png.Encode(&bigBuf, big); err != nil {
		t.Fatal(err)
	}
	body, ct = multipartBody(t, "big.png", bigBuf.Bytes(), "")
	r = httptest.NewRequest("POST", "/api/chats/1/send-media", body)
	r.Header.Set("Content-Type", ct)
	r.Header.Set("X-Requested-With", "fetch")
	r.AddCookie(ck)
	rr = httptest.NewRecorder()
	e.srv.ServeHTTP(rr, r)
	if rr.Code != 200 {
		t.Fatalf("send-media big status %d: %s", rr.Code, rr.Body)
	}
	thumbPath := filepath.Join(dir, "thumb", e.store.attached[1].Path+".jpg")
	if _, err := os.Stat(thumbPath); err != nil {
		t.Fatalf("thumbnail upload harus langsung terbuat di %s: %v", thumbPath, err)
	}
}

func TestSendMediaGuards(t *testing.T) {
	e, ck, _ := mediaEnv(t)
	send := func(hdr bool, name string, data []byte) int {
		body, ct := multipartBody(t, name, data, "")
		r := httptest.NewRequest("POST", "/api/chats/1/send-media", body)
		r.Header.Set("Content-Type", ct)
		if hdr {
			r.Header.Set("X-Requested-With", "fetch")
		}
		r.AddCookie(ck)
		rr := httptest.NewRecorder()
		e.srv.ServeHTTP(rr, r)
		return rr.Code
	}
	if c := send(false, "a.png", tinyPNG); c != 403 {
		t.Errorf("tanpa header: %d, want 403", c)
	}
	if c := send(true, "a.png", nil); c != 400 {
		t.Errorf("berkas kosong: %d, want 400", c)
	}
	// klaim ekstensi .png tetapi isinya HTML -> dikirim sebagai dokumen, bukan gambar
	if c := send(true, "x.png", []byte("<html>hai</html>")); c != 200 {
		t.Errorf("html: %d", c)
	}
	if e.gw.media.Kind != "document" {
		t.Errorf("kind = %s, want document", e.gw.media.Kind)
	}
	// tanpa login
	r := httptest.NewRequest("POST", "/api/chats/1/send-media", strings.NewReader(""))
	r.Header.Set("X-Requested-With", "fetch")
	rr := httptest.NewRecorder()
	e.srv.ServeHTTP(rr, r)
	if rr.Code != 401 {
		t.Errorf("tanpa login: %d", rr.Code)
	}
}

func TestServeMedia(t *testing.T) {
	e, ck, dir := mediaEnv(t)
	_ = os.MkdirAll(filepath.Join(dir, "ab"), 0o750)
	_ = os.WriteFile(filepath.Join(dir, "ab", "f1"), tinyPNG, 0o640)
	_ = os.WriteFile(filepath.Join(dir, "ab", "f2"), []byte("<script>alert(1)</script>"), 0o640)
	_ = os.WriteFile(filepath.Join(dir, "ab", "f3"), []byte("%PDF-1.4\n"), 0o640)
	e.store.medias = map[int64]*model.MediaInfo{
		1: {MediaRef: model.MediaRef{ID: 1, Status: "ok", Mime: "image/png", FileName: "a.png"}, Path: "ab/f1"},
		2: {MediaRef: model.MediaRef{ID: 2, Status: "ok", Mime: "text/html", FileName: "x.html"}, Path: "ab/f2"},
		3: {MediaRef: model.MediaRef{ID: 3, Status: "pending"}},
		4: {MediaRef: model.MediaRef{ID: 4, Status: "ok", Mime: "image/png"}, Path: "../../etc/passwd"},
		6: {MediaRef: model.MediaRef{ID: 6, Status: "ok", Mime: "application/pdf", FileName: "doc.pdf"}, Path: "ab/f3"},
	}
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(ck)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		rr := httptest.NewRecorder()
		e.srv.ServeHTTP(rr, r)
		return rr
	}
	rr := get("/api/media/1")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/png" ||
		!strings.HasPrefix(rr.Header().Get("Content-Disposition"), "inline") ||
		rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("media 1: %d %v", rr.Code, rr.Header())
	}
	rr = get("/api/media/1?thumb=1")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/png" {
		t.Errorf("media 1 thumb kecil: %d %v", rr.Code, rr.Header())
	}

	// Gambar besar (> 48 KB & > 480px): ?thumb=1 harus menghasilkan thumbnail JPEG lebih ringan
	big := image.NewNRGBA(image.Rect(0, 0, 1000, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1000; x++ {
			big.SetNRGBA(x, y, color.NRGBA{
				R: uint8((x*73 ^ y*137) + x),
				G: uint8((y*97 ^ x*53) + y),
				B: uint8(((x + y) * 193) ^ (x * y)),
				A: 255,
			})
		}
	}
	var bigBuf bytes.Buffer
	if err := png.Encode(&bigBuf, big); err != nil {
		t.Fatal(err)
	}
	if _, _, rel, err := (media.Disk{Dir: dir}).Save(bytes.NewReader(bigBuf.Bytes()), media.DefaultMaxBytes); err != nil {
		t.Fatal(err)
	} else {
		e.store.medias[5] = &model.MediaInfo{
			MediaRef: model.MediaRef{ID: 5, Status: "ok", Mime: "image/png", FileName: "big.png"},
			Path:     rel,
		}
	}
	rr = get("/api/media/5?thumb=1")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/jpeg" || rr.Body.Len() >= bigBuf.Len() {
		t.Errorf("thumb gambar besar gagal: code=%d ct=%q len=%d orig=%d",
			rr.Code, rr.Header().Get("Content-Type"), rr.Body.Len(), bigBuf.Len())
	}
	rr = get("/api/media/1", "Range", "bytes=0-3")
	if rr.Code != 206 || rr.Body.Len() != 4 {
		t.Errorf("range: %d len %d", rr.Code, rr.Body.Len())
	}
	rr = get("/api/media/2")
	if rr.Header().Get("Content-Type") != "application/octet-stream" ||
		!strings.HasPrefix(rr.Header().Get("Content-Disposition"), "attachment") ||
		!strings.Contains(rr.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("html harus dipaksa unduh + sandbox: %v", rr.Header())
	}
	rr = get("/api/media/6")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "application/pdf" ||
		!strings.HasPrefix(rr.Header().Get("Content-Disposition"), "inline") ||
		strings.Contains(rr.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("pdf harus inline tanpa sandbox agar iframe viewer bekerja: %v", rr.Header())
	}
	if rr = get("/api/media/3"); rr.Code != 404 {
		t.Errorf("pending: %d", rr.Code)
	}
	if rr = get("/api/media/4"); rr.Code != 404 {
		t.Errorf("path traversal: %d", rr.Code)
	}
	if rr = get("/api/media/99"); rr.Code != 404 {
		t.Errorf("tidak ada: %d", rr.Code)
	}
}

func TestPictureETag(t *testing.T) {
	e, ck, _ := mediaEnv(t)
	e.store.pictures = map[string]*model.Picture{
		"6281@s.whatsapp.net": {Mime: "image/jpeg", SHA: "abc", Data: []byte("jpegdata")},
		"evil@s.whatsapp.net": {Mime: "image/svg+xml", SHA: "def", Data: []byte("<svg/>")},
	}
	get := func(jid, inm string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/pictures/"+jid, nil)
		r.AddCookie(ck)
		if inm != "" {
			r.Header.Set("If-None-Match", inm)
		}
		rr := httptest.NewRecorder()
		e.srv.ServeHTTP(rr, r)
		return rr
	}
	rr := get("6281@s.whatsapp.net", "")
	if rr.Code != 200 || rr.Header().Get("ETag") != `"abc"` || rr.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("foto: %d %v", rr.Code, rr.Header())
	}
	if rr = get("6281@s.whatsapp.net", `"abc"`); rr.Code != 304 {
		t.Errorf("etag: %d", rr.Code)
	}
	if rr = get("evil@s.whatsapp.net", ""); rr.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("svg tidak boleh disajikan sebagai gambar: %v", rr.Header())
	}
	if rr = get("none@s.whatsapp.net", ""); rr.Code != 404 {
		t.Errorf("tidak ada: %d", rr.Code)
	}
}

func TestGetMessage(t *testing.T) {
	e, ck, _ := mediaEnv(t)
	e.store.messages = map[int64]*model.Message{5: {ID: 5, ChatID: 1, Type: "image",
		Media: &model.MediaRef{ID: 9, Kind: "image", Status: "ok"}}}
	r := httptest.NewRequest("GET", "/api/messages/5", nil)
	r.AddCookie(ck)
	rr := httptest.NewRecorder()
	e.srv.ServeHTTP(rr, r)
	var m model.Message
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &m) != nil || m.Media == nil || m.Media.ID != 9 {
		t.Fatalf("pesan: %d %s", rr.Code, rr.Body)
	}
	r = httptest.NewRequest("GET", "/api/messages/6", nil)
	r.AddCookie(ck)
	rr = httptest.NewRecorder()
	e.srv.ServeHTTP(rr, r)
	if rr.Code != 404 {
		t.Errorf("404 diharapkan, dapat %d", rr.Code)
	}
}

func TestNOCMediaOnlyInEscalatedTickets(t *testing.T) {
	e, ck, dir := mediaEnv(t)
	_ = os.MkdirAll(filepath.Join(dir, "ab"), 0o750)
	_ = os.WriteFile(filepath.Join(dir, "ab", "f1"), tinyPNG, 0o640)
	e.store.medias = map[int64]*model.MediaInfo{
		1: {MediaRef: model.MediaRef{ID: 1, Status: "ok", Mime: "image/png"}, Path: "ab/f1"},
		2: {MediaRef: model.MediaRef{ID: 2, Status: "ok", Mime: "image/png"}, Path: "ab/f1"},
	}
	e.store.nocMedia = map[int64]bool{1: true}
	e.store.agent.Role = model.RoleNOC
	get := func(id string) int {
		r := httptest.NewRequest("GET", "/api/media/"+id, nil)
		r.AddCookie(ck)
		rr := httptest.NewRecorder()
		e.srv.ServeHTTP(rr, r)
		return rr.Code
	}
	if c := get("1"); c != 200 {
		t.Errorf("media di tiket eskalasi: %d", c)
	}
	if c := get("2"); c != 404 {
		t.Errorf("media di luar tiket eskalasi harus 404, dapat %d", c)
	}
	e.store.agent.Role = model.RoleCS
	if c := get("2"); c != 200 {
		t.Errorf("helpdesk bebas: %d", c)
	}
}
