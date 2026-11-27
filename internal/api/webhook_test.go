package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

type fakeSaver struct {
	seen      map[string]bool
	err       error
	n         int
	updChat   string
	updID     string
	updStatus int
	delChat   string
	delID     string
	readJID   string
}

func (f *fakeSaver) MarkMessageDeleted(_ context.Context, chatJID, waID string, _ time.Time) (int64, int64, bool, error) {
	if f.err != nil {
		return 0, 0, false, f.err
	}
	f.delChat, f.delID = chatJID, waID
	return 1, 22, true, nil
}

func (f *fakeSaver) MarkChatReadByJID(_ context.Context, chatJID string) (int64, bool, error) {
	if f.err != nil {
		return 0, false, f.err
	}
	f.readJID = chatJID
	return 1, true, nil
}

func (f *fakeSaver) UpdateMessageStatus(_ context.Context, chatJID, waID string, status int) (int64, int64, bool, error) {
	if f.err != nil {
		return 0, 0, false, f.err
	}
	f.updChat, f.updID, f.updStatus = chatJID, waID, status
	return 1, 10, true, nil
}

func (f *fakeSaver) SaveMessage(_ context.Context, m gateway.Message) (model.SavedMessage, error) {
	if f.err != nil {
		return model.SavedMessage{}, f.err
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	f.n++
	sv := model.SavedMessage{ID: int64(f.n), ChatID: 1, ChatJID: m.ChatJID, ChatType: string(m.ChatType)}
	if f.seen[m.WAMessageID] {
		return sv, nil
	}
	f.seen[m.WAMessageID] = true
	sv.Inserted = true
	return sv, nil
}

const payload = `{"event":"messages.upsert","instance":"WA","data":{
	"key":{"remoteJid":"6281@s.whatsapp.net","fromMe":false,"id":"A1"},
	"pushName":"Budi","message":{"conversation":"halo"},"messageTimestamp":1700000000}}`

func newHandler(s *fakeSaver) *WebhookHandler {
	return &WebhookHandler{
		Secret:   "rahasia",
		Instance: "WA",
		Gateway:  gateway.NewEvolution("", "", ""),
		Saver:    s,
	}
}

func do(h http.Handler, target, secretHeader, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if secretHeader != "" {
		req.Header.Set("X-Webhook-Secret", secretHeader)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRejectsWithoutOrWrongSecret(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	if rec := do(h, "/webhook/evolution", "", payload); rec.Code != http.StatusUnauthorized {
		t.Errorf("tanpa secret: %d", rec.Code)
	}
	if rec := do(h, "/webhook/evolution", "salah", payload); rec.Code != http.StatusUnauthorized {
		t.Errorf("secret salah: %d", rec.Code)
	}
	if s.n != 0 {
		t.Error("tidak boleh menyimpan jika tidak terotorisasi")
	}
}

func TestEmptyConfiguredSecretRejectsEverything(t *testing.T) {
	h := newHandler(&fakeSaver{})
	h.Secret = ""
	if rec := do(h, "/webhook/evolution", "", payload); rec.Code != http.StatusUnauthorized {
		t.Errorf("secret kosong harus menolak: %d", rec.Code)
	}
}

func TestSavesWithHeaderAndQueryToken(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	if rec := do(h, "/webhook/evolution", "rahasia", payload); rec.Code != http.StatusOK {
		t.Fatalf("header: %d %s", rec.Code, rec.Body)
	}
	// Pengiriman ulang pesan yang sama = duplikat, tetap 200.
	rec := do(h, "/webhook/evolution?token=rahasia", "", payload)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicates":1`) {
		t.Errorf("query token/duplikat: %d %s", rec.Code, rec.Body)
	}
}

func TestIgnoresOtherInstance(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	h.Instance = "Lain"
	rec := do(h, "/webhook/evolution", "rahasia", payload)
	if rec.Code != http.StatusOK || s.n != 0 {
		t.Errorf("instance lain harus diabaikan: code=%d saved=%d", rec.Code, s.n)
	}
}

func TestStoreErrorReturns500(t *testing.T) {
	h := newHandler(&fakeSaver{err: errors.New("db mati")})
	if rec := do(h, "/webhook/evolution", "rahasia", payload); rec.Code != http.StatusInternalServerError {
		t.Errorf("harus 500 supaya bisa dicoba ulang: %d", rec.Code)
	}
}

func TestBadPayloadReturns400(t *testing.T) {
	h := newHandler(&fakeSaver{})
	if rec := do(h, "/webhook/evolution", "rahasia", "{rusak"); rec.Code != http.StatusBadRequest {
		t.Errorf("harus 400: %d", rec.Code)
	}
}

func TestNonMessageEventIsAcknowledged(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	rec := do(h, "/webhook/evolution", "rahasia", `{"event":"connection.update","instance":"WA","data":{}}`)
	if rec.Code != http.StatusOK || s.n != 0 {
		t.Errorf("event non-pesan harus di-ack tanpa simpan: %d n=%d", rec.Code, s.n)
	}
}

func TestOnSavedCalledOnlyForNewMessages(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	var got []model.SavedMessage
	h.OnSaved = func(sv model.SavedMessage) { got = append(got, sv) }

	do(h, "/webhook/evolution", "rahasia", payload)
	do(h, "/webhook/evolution", "rahasia", payload) // duplikat
	if len(got) != 1 || got[0].ChatJID != "6281@s.whatsapp.net" {
		t.Errorf("OnSaved harus dipanggil sekali untuk pesan baru: %+v", got)
	}
}

func TestOnSyncCalledForGroupAndContactEvents(t *testing.T) {
	h := newHandler(&fakeSaver{})
	var got []string
	h.OnSync = func(e string) { got = append(got, e) }

	for _, ev := range []string{"GROUP_PARTICIPANTS_UPDATE", "GROUPS_UPSERT", "CONTACTS_UPDATE", "connection.update", "MESSAGES_UPSERT"} {
		do(h, "/webhook/evolution", "rahasia", `{"event":"`+ev+`","instance":"WA","data":{}}`)
	}
	want := []string{"group.participants.update", "groups.upsert", "contacts.update"}
	if len(got) != len(want) {
		t.Fatalf("OnSync: %v, ingin %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("OnSync[%d]=%q ingin %q", i, got[i], want[i])
		}
	}

	// event instance lain tidak memicu sinkron
	got = nil
	do(h, "/webhook/evolution", "rahasia", `{"event":"GROUPS_UPSERT","instance":"LAIN","data":{}}`)
	if len(got) != 0 {
		t.Errorf("instance lain tidak boleh memicu sinkron: %v", got)
	}
}

func TestWebhookMessagesUpdateTriggersOnUpdated(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	var cid, mid int64
	h.OnUpdated = func(c, m int64) { cid, mid = c, m }

	rec := do(h, "/webhook/evolution", "rahasia", `{
		"event": "MESSAGES_UPDATE",
		"instance": "WA",
		"data": {"keyId": "MSG1", "remoteJid": "6281@s.whatsapp.net", "fromMe": true, "status": "READ"}
	}`)
	if rec.Code != http.StatusOK || s.updID != "MSG1" || s.updStatus != 3 || cid != 1 || mid != 10 {
		t.Errorf("messages.update gagal: code=%d id=%q st=%d cid=%d mid=%d", rec.Code, s.updID, s.updStatus, cid, mid)
	}
}

func TestWebhookChatsUpdateTriggersOnChatRead(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	var readChatID int64
	h.OnChatRead = func(c int64) { readChatID = c }

	rec := do(h, "/webhook/evolution", "rahasia", `{
		"event": "CHATS_UPDATE",
		"instance": "WA",
		"data": [
			{"remoteJid": "6281@s.whatsapp.net", "unreadCount": 0},
			{"remoteJid": "6282@s.whatsapp.net", "unreadCount": 3}
		]
	}`)
	if rec.Code != http.StatusOK || s.readJID != "6281@s.whatsapp.net" || readChatID != 1 {
		t.Errorf("chats.update gagal: code=%d jid=%q readChatID=%d", rec.Code, s.readJID, readChatID)
	}
}

func TestWebhookMessagesDeleteTriggersOnUpdated(t *testing.T) {
	s := &fakeSaver{}
	h := newHandler(s)
	var cid, mid int64
	h.OnUpdated = func(c, m int64) { cid, mid = c, m }

	rec := do(h, "/webhook/evolution", "rahasia", `{
		"event": "MESSAGES_DELETE",
		"instance": "WA",
		"data": {"key": {"remoteJid": "6281@s.whatsapp.net", "id": "DEL_MSG_1"}}
	}`)
	if rec.Code != http.StatusOK || s.delID != "DEL_MSG_1" || cid != 1 || mid != 22 {
		t.Errorf("messages.delete gagal: code=%d delID=%q cid=%d mid=%d", rec.Code, s.delID, cid, mid)
	}
}
