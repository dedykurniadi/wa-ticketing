package api

import (
	"errors"
	"strings"
	"testing"
	"time"

	"wa-ticketing/internal/model"
)

func TestAnalyze(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/chats/1/analyze", `{}`, ck); c != 503 {
		t.Fatalf("tanpa AI: %d, want 503", c)
	}
	if c := jsonReq(e, "GET", "/api/features", "", ck); c != 200 {
		t.Fatalf("features: %d", c)
	}
	e.store.msgs = []model.Message{{ID: 1, Type: "text", Body: "internet mati", SentAt: time.Now(), SenderName: "Siti"}}
	f := &fakeAI{on: true}
	e.sv.AI = f
	if c := jsonReq(e, "POST", "/api/chats/1/analyze?from=2026-11-01&to=2026-11-25", `{"focus":"apa penyebabnya?"}`, ck); c != 200 {
		t.Fatalf("analisa: %d", c)
	}
	if !strings.Contains(f.user, "TRANSKRIP") || !strings.Contains(f.user, "apa penyebabnya?") || !strings.Contains(f.sys, "DATA") {
		t.Errorf("prompt: %q", f.user)
	}
	// jeda antar analisa per agen
	if c := jsonReq(e, "POST", "/api/chats/1/analyze", `{}`, ck); c != 429 {
		t.Errorf("cooldown: %d, want 429", c)
	}
	e.sv.aiLast = nil
	if c := jsonReq(e, "POST", "/api/chats/1/analyze", `{"focus":"`+strings.Repeat("x", 501)+`"}`, ck); c != 400 {
		t.Errorf("fokus panjang: %d", c)
	}
	e.sv.aiLast = nil
	f.err = errors.New("kuota habis")
	if c := jsonReq(e, "POST", "/api/chats/1/analyze", `{}`, ck); c != 502 {
		t.Errorf("AI galat: %d, want 502", c)
	}
	e.sv.aiLast = map[int64]time.Time{}
	e.store.agent.Role = model.RoleNOC
	if c := jsonReq(e, "POST", "/api/chats/1/analyze", `{}`, ck); c != 403 {
		t.Errorf("NOC: %d, want 403", c)
	}
}
