package api

import (
	"net/http"
	"strings"
	"testing"
)

func envWithMode(t *testing.T, mode string) *env {
	t.Helper()
	e := newEnv(t)
	mux := http.NewServeMux()
	(&Server{Store: e.store, Gateway: e.gw, Loc: e.sv.Loc, SendEnabled: true, Mode: mode}).Routes(mux)
	e.srv = mux
	return e
}

func TestPersonalModeDisablesTicketingRoutes(t *testing.T) {
	e := envWithMode(t, "personal")
	c := e.login(t)
	for _, tc := range [][2]string{
		{"GET", "/api/tickets"},
		{"GET", "/api/tickets/1"},
		{"POST", "/api/tickets"},
		{"GET", "/api/ticket-categories"},
		{"GET", "/api/services"},
		{"POST", "/api/services/import"},
		{"GET", "/api/reports/summary"},
		{"GET", "/api/customers"},
		{"GET", "/api/chats/1/services"},
	} {
		if w := e.req(tc[0], tc[1], "", c); w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s di mode personal: %d, want 404", tc[0], tc[1], w.Code)
		}
	}
	// inti inbox tetap hidup
	if w := e.req("GET", "/api/chats", "", c); w.Code != 200 {
		t.Errorf("GET /api/chats di mode personal: %d, want 200", w.Code)
	}
	w := e.req("GET", "/api/features", "", c)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"mode":"personal"`) || !strings.Contains(w.Body.String(), `"tickets":false`) {
		t.Errorf("features personal: %d %s", w.Code, w.Body)
	}
}

func TestBusinessModeKeepsTicketingRoutes(t *testing.T) {
	for _, mode := range []string{"", "business"} {
		e := envWithMode(t, mode)
		c := e.login(t)
		if w := e.req("GET", "/api/tickets", "", c); w.Code == http.StatusNotFound {
			t.Errorf("mode %q: /api/tickets tidak boleh 404", mode)
		}
		w := e.req("GET", "/api/features", "", c)
		if !strings.Contains(w.Body.String(), `"mode":"business"`) || !strings.Contains(w.Body.String(), `"tickets":true`) {
			t.Errorf("mode %q: features %s", mode, w.Body)
		}
	}
}

func TestIsTicketingPattern(t *testing.T) {
	yes := []string{"GET /api/tickets", "POST /api/tickets/{id}/status", "GET /api/ticket-categories", "PUT /api/services/{id}", "GET /api/reports/tickets.csv", "DELETE /api/chats/{id}/services/{service}"}
	no := []string{"GET /api/chats", "POST /api/chats/{id}/read", "GET /api/messages/{id}", "GET /api/ws", "GET /api/agents"}
	for _, p := range yes {
		if !isTicketingPattern(p) {
			t.Errorf("%q harus dianggap rute tiket", p)
		}
	}
	for _, p := range no {
		if isTicketingPattern(p) {
			t.Errorf("%q tidak boleh dianggap rute tiket", p)
		}
	}
}
