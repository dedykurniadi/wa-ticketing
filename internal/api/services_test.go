package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"wa-ticketing/internal/model"
)

func TestServiceCRUDValidation(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/services", `{"customer":"  PT Maju ","code":" DIA-1 ","bandwidth":"100M"}`, ck); c != 201 ||
		e.store.svcIn == nil || e.store.svcIn.Customer != "PT Maju" || e.store.svcIn.Code != "DIA-1" || e.store.svcSavedID != 0 {
		t.Fatalf("buat: %d %+v", c, e.store.svcIn)
	}
	if c := jsonReq(e, "PUT", "/api/services/7", `{"customer":"PT Maju","code":"DIA-1"}`, ck); c != 200 || e.store.svcSavedID != 7 {
		t.Errorf("ubah: %d id=%d", c, e.store.svcSavedID)
	}
	if c := jsonReq(e, "POST", "/api/services", `{"customer":"","code":"X"}`, ck); c != 400 {
		t.Errorf("tanpa pelanggan: %d", c)
	}
	if c := jsonReq(e, "POST", "/api/services", `{"customer":"A","code":"`+strings.Repeat("x", 201)+`"}`, ck); c != 400 {
		t.Errorf("kode kepanjangan: %d", c)
	}
	if c := jsonReq(e, "PUT", "/api/services/abc", `{}`, ck); c != 400 {
		t.Errorf("id jelek: %d", c)
	}
	e.store.ticketErr = model.ErrDuplicateCode
	if c := jsonReq(e, "POST", "/api/services", `{"customer":"A","code":"X"}`, ck); c != 409 {
		t.Errorf("kode ganda: %d, want 409", c)
	}
	e.store.ticketErr = nil
	if c := jsonReq(e, "GET", "/api/services?q=dia", "", ck); c != 200 {
		t.Errorf("daftar: %d", c)
	}
	if c := jsonReq(e, "GET", "/api/customers?q=maj", "", ck); c != 200 {
		t.Errorf("pelanggan: %d", c)
	}
}

func TestChatAndTicketServiceLinks(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/chats/1/services", `{"service_id":3}`, ck); c != 200 || e.store.linkedSvc[0] != 1 || e.store.linkedSvc[1] != 3 {
		t.Fatalf("tautkan chat: %d %v", c, e.store.linkedSvc)
	}
	if c := jsonReq(e, "POST", "/api/chats/1/services", `{}`, ck); c != 400 {
		t.Errorf("tanpa service_id: %d", c)
	}
	if c := jsonReq(e, "DELETE", "/api/chats/1/services/3", "", ck); c != 200 || e.store.unlinked != [2]int64{1, 3} {
		t.Errorf("lepas chat: %d %v", c, e.store.unlinked)
	}
	if c := jsonReq(e, "POST", "/api/tickets/1/services", `{"service_id":3}`, ck); c != 200 || e.store.tSvcAdd[0] != 1 || e.store.tSvcAdd[1] != 3 {
		t.Errorf("tambah ke tiket: %d %v", c, e.store.tSvcAdd)
	}
	if c := jsonReq(e, "DELETE", "/api/tickets/1/services/3", "", ck); c != 200 || e.store.tSvcDel[1] != 3 {
		t.Errorf("lepas dari tiket: %d %v", c, e.store.tSvcDel)
	}
	e.store.ticketErr = model.ErrBadService
	if c := jsonReq(e, "POST", "/api/chats/1/services", `{"service_id":99}`, ck); c != 400 {
		t.Errorf("layanan tak valid: %d", c)
	}
}

func TestTicketCreateWithServices(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	if c := jsonReq(e, "POST", "/api/tickets", `{"chat_id":1,"title":"x","message_ids":[1],"service_ids":[4,5]}`, ck); c != 201 ||
		len(e.store.newTicket.ServiceIDs) != 2 {
		t.Fatalf("buat tiket dgn layanan: %d %+v", c, e.store.newTicket)
	}
}

func TestServiceImport(t *testing.T) {
	e, ck, _ := mediaEnv(t)
	post := func(hdr bool, query, csv string) (int, string) {
		body, ct := multipartBody(t, "layanan.csv", []byte(csv), "")
		r := httptest.NewRequest("POST", "/api/services/import"+query, body)
		r.Header.Set("Content-Type", ct)
		if hdr {
			r.Header.Set("X-Requested-With", "fetch")
		}
		r.AddCookie(ck)
		rr := httptest.NewRecorder()
		e.srv.ServeHTTP(rr, r)
		return rr.Code, rr.Body.String()
	}
	csv := "customer,code\nPT A,S1\n,S2\nPT B,S3\n"
	if c, _ := post(false, "", csv); c != 403 {
		t.Errorf("tanpa header: %d", c)
	}
	c, b := post(true, "?dry_run=1", csv)
	if c != 200 || !e.store.importDry || len(e.store.imported) != 2 {
		t.Fatalf("dry run: %d %s %+v", c, b, e.store.imported)
	}
	if !strings.Contains(b, `"line":3`) {
		t.Errorf("galat baris 3 harus dilaporkan: %s", b)
	}
	if c, _ := post(true, "", csv); c != 200 || e.store.importDry {
		t.Errorf("impor sungguhan: %d dry=%v", c, e.store.importDry)
	}
	if c, _ := post(true, "", "foo,bar\n1,2\n"); c != 400 {
		t.Errorf("header salah: %d", c)
	}
}

func TestNOCCannotTouchServices(t *testing.T) {
	e := newEnv(t)
	ck := loggedIn(t, e)
	e.store.agent.Role = model.RoleNOC
	for _, tc := range []struct{ m, p, b string }{
		{"GET", "/api/services", ""}, {"GET", "/api/customers", ""},
		{"POST", "/api/services", `{"customer":"A","code":"X"}`},
		{"POST", "/api/chats/1/services", `{"service_id":1}`},
		{"POST", "/api/tickets/1/services", `{"service_id":1}`},
	} {
		if c := jsonReq(e, tc.m, tc.p, tc.b, ck); c != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", tc.m, tc.p, c)
		}
	}
}
