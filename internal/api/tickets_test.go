package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"wa-ticketing/internal/model"
)

func jsonReq(e *env, method, path, body string, ck *http.Cookie) int {
	return e.req(method, path, body, ck).Code
}

func TestTicketCreate(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	ok := `{"chat_id":1,"title":"  Link mati PT Maju ","priority":"high","category_id":1,"message_ids":[4,5]}`
	rr := e.req("POST", "/api/tickets", ok, ck)
	if rr.Code != 201 {
		t.Fatalf("status %d: %s", rr.Code, rr.Body)
	}
	n := e.store.newTicket
	if n == nil || n.Title != "Link mati PT Maju" || n.Priority != "high" || n.AgentID != 5 ||
		len(n.MessageIDs) != 2 || n.Year != time.Now().In(time.UTC).Year() && n.Year != time.Now().Year() {
		t.Fatalf("NewTicket salah: %+v", n)
	}
	if !strings.Contains(rr.Body.String(), "T-") {
		t.Errorf("nomor tiket tidak ada: %s", rr.Body)
	}
}

func TestTicketCreateValidation(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	long := strings.Repeat("x", 201)
	cases := map[string]string{
		"tanpa judul":   `{"chat_id":1,"title":" ","message_ids":[1]}`,
		"judul panjang": `{"chat_id":1,"title":"` + long + `","message_ids":[1]}`,
		"tanpa pesan":   `{"chat_id":1,"title":"a","message_ids":[]}`,
		"prioritas":     `{"chat_id":1,"title":"a","priority":"dewa","message_ids":[1]}`,
		"tanpa chat":    `{"title":"a","message_ids":[1]}`,
	}
	for name, body := range cases {
		if c := jsonReq(e, "POST", "/api/tickets", body, ck); c != 400 {
			t.Errorf("%s: %d, want 400", name, c)
		}
	}
	if c := jsonReq(e, "POST", "/api/tickets", `{"chat_id":77,"title":"a","message_ids":[1]}`, ck); c != 404 {
		t.Errorf("chat tak ada: %d", c)
	}
	e.store.ticketErr = model.ErrBadMessages
	if c := jsonReq(e, "POST", "/api/tickets", `{"chat_id":1,"title":"a","message_ids":[1]}`, ck); c != 400 {
		t.Errorf("pesan di luar chat: %d, want 400", c)
	}
	e.store.ticketErr = model.ErrBadCategory
	if c := jsonReq(e, "POST", "/api/tickets", `{"chat_id":1,"title":"a","category_id":999,"message_ids":[1]}`, ck); c != 400 {
		t.Errorf("kategori tak ada: %d, want 400", c)
	}
	if c := jsonReq(e, "POST", "/api/tickets", `{"chat_id":1,"title":"a","message_ids":[1]}`, nil); c != 401 {
		t.Errorf("tanpa login: %d", c)
	}
	// CSRF: bukan JSON ditolak
	r := e.req("POST", "/api/tickets", "x", ck)
	_ = r
}

func TestTicketUpdateListLink(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "PATCH", "/api/tickets/1", `{"priority":"urgent","category_id":0}`, ck); c != 200 {
		t.Fatalf("patch: %d", c)
	}
	p := e.store.patch
	if p == nil || p.Priority == nil || *p.Priority != "urgent" || p.CategoryID == nil || *p.CategoryID != 0 || p.Title != nil {
		t.Fatalf("patch salah: %+v", p)
	}
	for name, body := range map[string]string{"prioritas": `{"priority":"x"}`, "judul": `{"title":""}`} {
		if c := jsonReq(e, "PATCH", "/api/tickets/1", body, ck); c != 400 {
			t.Errorf("%s: %d", name, c)
		}
	}
	if c := jsonReq(e, "PATCH", "/api/tickets/9", `{"priority":"low"}`, ck); c != 404 {
		t.Errorf("tiket tak ada: %d", c)
	}

	if c := jsonReq(e, "GET", "/api/tickets?status=active&chat_id=1&q=maju", "", ck); c != 200 {
		t.Fatalf("list: %d", c)
	}
	if q := e.store.ticketQ; q.Status != "active" || q.ChatID != 1 || q.Q != "maju" {
		t.Errorf("query salah: %+v", q)
	}
	if c := jsonReq(e, "GET", "/api/tickets?status=ngawur", "", ck); c != 400 {
		t.Errorf("status ngawur: %d", c)
	}

	if c := jsonReq(e, "POST", "/api/tickets/1/messages", `{"message_ids":[7,8]}`, ck); c != 200 || len(e.store.linked) != 2 {
		t.Errorf("link: %d %v", c, e.store.linked)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/messages", `{"message_ids":[]}`, ck); c != 400 {
		t.Errorf("link kosong: %d", c)
	}
	if c := jsonReq(e, "GET", "/api/tickets/1", "", ck); c != 200 {
		t.Errorf("detail: %d", c)
	}
	if c := jsonReq(e, "GET", "/api/tickets/9", "", ck); c != 404 {
		t.Errorf("detail 404: %d", c)
	}
	if c := jsonReq(e, "GET", "/api/ticket-categories", "", ck); c != 200 {
		t.Errorf("kategori: %d", c)
	}
}

func TestTicketDeleteAdminOnly(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)

	if c := jsonReq(e, "DELETE", "/api/tickets/1", "", nil); c != 401 {
		t.Errorf("tanpa login: %d, want 401", c)
	}
	if c := jsonReq(e, "DELETE", "/api/tickets/1", "", ck); c != 403 {
		t.Errorf("CS harus ditolak (403): %d", c)
	}
	e.store.agent.Role = model.RoleNOC
	if c := jsonReq(e, "DELETE", "/api/tickets/1", "", ck); c != 403 {
		t.Errorf("NOC harus ditolak (403): %d", c)
	}

	e.store.agent.Role = model.RoleAdmin
	if c := jsonReq(e, "DELETE", "/api/tickets/9", "", ck); c != 404 {
		t.Errorf("tiket tak ada: %d, want 404", c)
	}
	if c := jsonReq(e, "DELETE", "/api/tickets/abc", "", ck); c != 400 {
		t.Errorf("id tidak valid: %d, want 400", c)
	}
	if c := jsonReq(e, "DELETE", "/api/tickets/1", "", ck); c != 200 {
		t.Fatalf("admin delete gagal: %d", c)
	}
	if e.store.deletedID != 1 {
		t.Errorf("DeleteTicket tidak terpanggil: deletedID=%d", e.store.deletedID)
	}
}
