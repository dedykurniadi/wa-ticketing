package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"wa-ticketing/internal/model"
)

func TestStatusEndpoint(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"in_progress"}`, ck); c != 200 || e.store.statusTo != "in_progress" {
		t.Fatalf("status: %d %q", c, e.store.statusTo)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"escalated","note":"  restart ONT, ping ok, redaman normal "}`, ck); c != 200 ||
		e.store.statusNote != "restart ONT, ping ok, redaman normal" {
		t.Fatalf("eskalasi: %d note=%q", c, e.store.statusNote)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"ngawur"}`, ck); c != 400 {
		t.Errorf("status ngawur: %d", c)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"closed","end_message_id":42}`, ck); c != 200 ||
		e.store.endMsgID == nil || *e.store.endMsgID != 42 {
		t.Fatalf("close dengan end_message_id: %d %v", c, e.store.endMsgID)
	}
	e.store.ticketErr = model.ErrEndMsgRequired
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"resolved"}`, ck); c != 400 {
		t.Errorf("wajib end_message_id: %d, want 400", c)
	}
	e.store.ticketErr = model.ErrBadEndMessage
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"resolved","end_message_id":5}`, ck); c != 400 {
		t.Errorf("end_message_id tidak valid: %d, want 400", c)
	}
	e.store.ticketErr = nil
	if c := jsonReq(e, "POST", "/api/tickets/1/end-message", `{"end_message_id":77}`, ck); c != 200 ||
		e.store.endMsgID == nil || *e.store.endMsgID != 77 {
		t.Errorf("set end-message: %d %v", c, e.store.endMsgID)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/end-message", `{"end_message_id":null}`, ck); c != 200 ||
		e.store.endMsgID != nil {
		t.Errorf("clear end-message: %d %v", c, e.store.endMsgID)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"resolved","note":"`+strings.Repeat("x", 2001)+`"}`, ck); c != 400 {
		t.Errorf("catatan panjang: %d", c)
	}
	if c := jsonReq(e, "POST", "/api/tickets/9/status", `{"status":"open"}`, ck); c != 404 {
		t.Errorf("tiket tak ada: %d", c)
	}
	e.store.ticketErr = model.ErrBadTransition
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"closed"}`, ck); c != 409 {
		t.Errorf("transisi tak sah: %d, want 409", c)
	}
	e.store.ticketErr = model.ErrNoteRequired
	if c := jsonReq(e, "POST", "/api/tickets/1/status", `{"status":"escalated"}`, ck); c != 400 {
		t.Errorf("tanpa catatan: %d, want 400", c)
	}
}

func TestAssignAndCollaborators(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/tickets/1/assign", `{"assignee_id":5}`, ck); c != 200 || e.store.assignee == nil || *e.store.assignee != 5 {
		t.Fatalf("assign: %d %v", c, e.store.assignee)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/assign", `{"assignee_id":null}`, ck); c != 200 || e.store.assignee != nil {
		t.Errorf("kosongkan: %d %v", c, e.store.assignee)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/collaborators", `{"agent_id":7}`, ck); c != 200 || e.store.collab != 7 {
		t.Errorf("tambah: %d %d", c, e.store.collab)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/collaborators", `{}`, ck); c != 400 {
		t.Errorf("tanpa agent_id: %d", c)
	}
	if c := jsonReq(e, "DELETE", "/api/tickets/1/collaborators/7", "", ck); c != 200 || e.store.collabRemoved != 7 {
		t.Errorf("hapus: %d %d", c, e.store.collabRemoved)
	}
	e.store.ticketErr = model.ErrBadAgent
	if c := jsonReq(e, "POST", "/api/tickets/1/assign", `{"assignee_id":99}`, ck); c != 400 {
		t.Errorf("agen tak valid: %d", c)
	}
	if c := jsonReq(e, "GET", "/api/agents", "", ck); c != 200 {
		t.Errorf("agents: %d", c)
	}
}

// NOC: observer. Hanya tiket yang pernah dieskalasi; tidak boleh mengubah apa pun atau membaca inbox.
func TestNOCIsObserver(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	e.store.agent.Role = model.RoleNOC

	forbidden := []struct{ m, p, b string }{
		{"GET", "/api/chats", ""}, {"GET", "/api/chats/1/messages", ""}, {"GET", "/api/contacts", ""},
		{"POST", "/api/chats/1/send", `{"text":"x"}`}, {"POST", "/api/sync", `{}`}, {"GET", "/api/agents", ""},
		{"POST", "/api/tickets", `{"chat_id":1,"title":"a","message_ids":[1]}`},
		{"PATCH", "/api/tickets/1", `{"priority":"low"}`}, {"POST", "/api/tickets/1/status", `{"status":"closed"}`},
		{"POST", "/api/tickets/1/assign", `{"assignee_id":5}`}, {"POST", "/api/tickets/1/collaborators", `{"agent_id":5}`},
		{"POST", "/api/tickets/1/messages", `{"message_ids":[1]}`},
		{"POST", "/api/tickets/1/end-message", `{"end_message_id":1}`},
		{"GET", "/api/messages/search?q=halo", ""},
		{"POST", "/api/chats/1/read", `{}`},
		{"GET", "/api/settings", ""},
		{"PUT", "/api/settings", `{"unread_mode":"shared","read_receipt_mode":"on_reply"}`},
	}
	for _, f := range forbidden {
		if c := jsonReq(e, f.m, f.p, f.b, ck); c != 403 {
			t.Errorf("NOC %s %s: %d, want 403", f.m, f.p, c)
		}
	}

	// belum dieskalasi / pesan di luar jendela: tidak terlihat
	e.store.messages = map[int64]*model.Message{1: {ID: 1, ChatID: 1, Body: "halo"}}
	for _, p := range []string{"/api/tickets/1", "/api/tickets/1/events", "/api/tickets/1/thread", "/api/tickets/1/chat", "/api/messages/1"} {
		if c := jsonReq(e, "GET", p, "", ck); c != 404 {
			t.Errorf("NOC %s sebelum eskalasi: %d, want 404", p, c)
		}
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/thread", `{"body":"halo"}`, ck); c != 404 {
		t.Errorf("NOC kirim chat privat sebelum eskalasi: %d", c)
	}

	// sudah dieskalasi: boleh baca detail, chat tiket dalam jendela, dan chat privat
	now := time.Now()
	e.store.escalatedAt = &now
	e.store.nocMsgVisible = map[int64]bool{1: true}
	for _, p := range []string{"/api/tickets/1", "/api/tickets/1/events", "/api/tickets/1/thread", "/api/tickets/1/chat", "/api/messages/1", "/api/tickets", "/api/ticket-categories"} {
		if c := jsonReq(e, "GET", p, "", ck); c != 200 {
			t.Errorf("NOC %s: %d, want 200", p, c)
		}
	}
	if !e.store.ticketChatBadges {
		t.Errorf("TicketChatMessages untuk NOC harus filter lencana hanya eskalasi")
	}
	if c := jsonReq(e, "GET", "/api/tickets/1/chat?q=+redaman+", "", ck); c != 200 || e.store.ticketChatQuery.Query != "redaman" {
		t.Errorf("NOC cari pesan dalam tiket: %d q=%q", c, e.store.ticketChatQuery.Query)
	}
	if q := e.store.ticketQ; !q.OnlyEscalated || q.ViewerID != 5 {
		t.Errorf("daftar tiket NOC harus OnlyEscalated: %+v", q)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/thread", `{"body":" pelanggan di OLT mana? "}`, ck); c != 201 || e.store.threadBody != "pelanggan di OLT mana?" {
		t.Errorf("NOC chat privat: %d %q", c, e.store.threadBody)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/thread/read", `{}`, ck); c != 200 || e.store.readBy != 5 {
		t.Errorf("tandai dibaca: %d %d", c, e.store.readBy)
	}
}

func TestThreadValidation(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/tickets/1/thread", `{"body":"  "}`, ck); c != 400 {
		t.Errorf("kosong: %d", c)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/thread", `{"body":"`+strings.Repeat("x", 4001)+`"}`, ck); c != 400 {
		t.Errorf("panjang: %d", c)
	}
	e.store.ticketErr = model.ErrNotEscalated
	if c := jsonReq(e, "POST", "/api/tickets/1/thread", `{"body":"hai"}`, ck); c != 409 {
		t.Errorf("belum eskalasi: %d, want 409", c)
	}
	if c := jsonReq(e, "GET", "/api/tickets/1/thread?after=7", "", ck); c != 200 || e.store.threadAfter != 7 {
		t.Errorf("after: %d %d", c, e.store.threadAfter)
	}
	if c := jsonReq(e, "GET", "/api/tickets/1/events", "", ck); c != 200 {
		t.Errorf("events: %d", c)
	}
	var _ = http.StatusOK
}
