package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComplete(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"  ringkasan  "}}]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/v1/", APIKey: "k123", Model: "m"}
	out, err := c.Complete(context.Background(), "sys", "usr")
	if err != nil || out != "ringkasan" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if gotAuth != "Bearer k123" || gotPath != "/v1/chat/completions" || gotBody["model"] != "m" {
		t.Errorf("request salah: %s %s %v", gotAuth, gotPath, gotBody)
	}
	msgs := gotBody["messages"].([]any)
	if len(msgs) != 2 || msgs[1].(map[string]any)["content"] != "usr" {
		t.Errorf("messages: %v", msgs)
	}
}

func TestCompleteErrors(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"401": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"bad key"}`))
		},
		"kosong":     func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"choices":[]}`)) },
		"bukan json": func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`<html>`)) },
		"error body": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"error":{"message":"kuota habis"}}`))
		},
	} {
		srv := httptest.NewServer(h)
		c := &Client{BaseURL: srv.URL, APIKey: "secret-key", Model: "m"}
		if _, err := c.Complete(context.Background(), "s", "u"); err == nil {
			t.Errorf("%s: harus galat", name)
		} else if strings.Contains(err.Error(), "secret-key") {
			t.Errorf("%s: kunci bocor di galat", name)
		}
		srv.Close()
	}
	if _, err := (&Client{}).Complete(context.Background(), "s", "u"); err == nil {
		t.Error("tanpa konfigurasi harus galat")
	}
	// kunci tidak boleh bocor dari galat jaringan
	c := &Client{BaseURL: "http://127.0.0.1:1/secret-key", APIKey: "secret-key", Model: "m"}
	if _, err := c.Complete(context.Background(), "s", "u"); err == nil || strings.Contains(err.Error(), "secret-key") {
		t.Errorf("galat jaringan: %v", err)
	}
}
