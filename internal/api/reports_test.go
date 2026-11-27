package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"wa-ticketing/internal/model"
)

func TestReportRangeAndRoles(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "GET", "/api/reports/summary?from=2026-11-01&to=2026-11-30", "", ck); c != 200 {
		t.Fatalf("summary: %d", c)
	}
	if e.store.repTo.Sub(e.store.repFrom).Hours() != 30*24 {
		t.Errorf("to harus eksklusif (30 hari): %v", e.store.repTo.Sub(e.store.repFrom))
	}
	for _, q := range []string{"from=abc", "from=2026-12-01&to=2026-11-01", "from=2020-01-01&to=2026-11-01"} {
		if c := jsonReq(e, "GET", "/api/reports/summary?"+q, "", ck); c != 400 {
			t.Errorf("%s: %d, want 400", q, c)
		}
	}
	if c := jsonReq(e, "GET", "/api/reports/summary", "", ck); c != 200 {
		t.Errorf("default 30 hari: %d", c)
	}
	e.store.agent.Role = model.RoleNOC
	if c := jsonReq(e, "GET", "/api/reports/summary", "", ck); c != http.StatusForbidden {
		t.Errorf("NOC: %d, want 403", c)
	}
}

func TestReportCSV(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	r := httptest.NewRequest("GET", "/api/reports/tickets.csv?from=2026-11-01&to=2026-11-30", nil)
	r.AddCookie(ck)
	rr := httptest.NewRecorder()
	e.srv.ServeHTTP(rr, r)
	b := rr.Body.String()
	if rr.Code != 200 || !strings.HasPrefix(rr.Header().Get("Content-Type"), "text/csv") || !strings.Contains(rr.Header().Get("Content-Disposition"), "tiket_20261101_20261130.csv") {
		t.Fatalf("csv: %d %v", rr.Code, rr.Header())
	}
	if !strings.Contains(b, "T-2026-0001") || !strings.Contains(b, `'=HYPERLINK`) || strings.Contains(b, `,"=HYPERLINK`) {
		t.Errorf("rumus harus dinetralkan: %s", b)
	}
	if !strings.Contains(b, ",90,") {
		t.Errorf("detik respons: %s", b)
	}
}
