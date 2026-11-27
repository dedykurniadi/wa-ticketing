package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSendMediaImage(t *testing.T) {
	var path string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"key":{"id":"WAID9"}}`))
	}))
	defer srv.Close()
	e := NewEvolution(srv.URL, "k", "TEST")
	id, err := e.SendMedia(context.Background(), "6281@s.whatsapp.net",
		MediaUpload{Kind: "image", Mime: "image/png", FileName: "a.png", Caption: "hi", Data: []byte("PNGDATA")})
	if err != nil || id != "WAID9" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if path != "/message/sendMedia/TEST" || got["mediatype"] != "image" || got["caption"] != "hi" ||
		got["fileName"] != "a.png" || got["number"] != "6281@s.whatsapp.net" ||
		got["media"] != base64.StdEncoding.EncodeToString([]byte("PNGDATA")) {
		t.Fatalf("request salah: %s %v", path, got)
	}
}

func TestSendMediaAudioAndDocument(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var m map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &m)
		bodies = append(bodies, m)
		_, _ = w.Write([]byte(`{"key":{"id":"X"}}`))
	}))
	defer srv.Close()
	e := NewEvolution(srv.URL, "k", "TEST")
	_, _ = e.SendMedia(context.Background(), "1@g.us", MediaUpload{Kind: "audio", Data: []byte("a")})
	_, _ = e.SendMedia(context.Background(), "1@g.us", MediaUpload{Kind: "document", Mime: "application/pdf", FileName: "x.pdf", Data: []byte("d")})
	if paths[0] != "/message/sendWhatsAppAudio/TEST" || bodies[0]["audio"] == nil {
		t.Errorf("audio: %s %v", paths[0], bodies[0])
	}
	if paths[1] != "/message/sendMedia/TEST" || bodies[1]["mediatype"] != "document" {
		t.Errorf("dokumen: %s %v", paths[1], bodies[1])
	}
	if _, err := e.SendMedia(context.Background(), "1@g.us", MediaUpload{Kind: "image"}); err == nil {
		t.Error("berkas kosong harus ditolak")
	}
}

func TestDownloadMedia(t *testing.T) {
	var got map[string]any
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		enc := base64.StdEncoding.EncodeToString([]byte("ISI"))
		_, _ = w.Write([]byte(`{"base64":"data:image/jpeg;base64,` + enc + `","mimetype":"image/jpeg","fileName":"f.jpg"}`))
	}))
	defer srv.Close()
	e := NewEvolution(srv.URL, "k", "TEST")
	f, err := e.DownloadMedia(context.Background(), MessageKey{ChatJID: "1@g.us", WAMessageID: "M1", FromMe: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(f.Data) != "ISI" || f.Mime != "image/jpeg" || f.FileName != "f.jpg" {
		t.Fatalf("hasil salah: %+v", f)
	}
	key := got["message"].(map[string]any)["key"].(map[string]any)
	if path != "/chat/getBase64FromMediaMessage/TEST" || key["id"] != "M1" || key["remoteJid"] != "1@g.us" || key["fromMe"] != true {
		t.Fatalf("request salah: %s %v", path, got)
	}
}

func TestDownloadMediaEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"base64":""}`))
	}))
	defer srv.Close()
	if _, err := NewEvolution(srv.URL, "k", "TEST").DownloadMedia(context.Background(), MessageKey{}); err == nil {
		t.Fatal("harus galat bila base64 kosong")
	}
}
