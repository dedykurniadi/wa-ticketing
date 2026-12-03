package api

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

type syncGW struct {
	fakeGateway
	groups     []gateway.Group
	groupInfo  map[string]*gateway.Group
	contacts   []gateway.Contact
	messages   []gateway.Message
	chats      []gateway.ChatSummaryInfo
	groupsErr  error
	contactErr error
	msgErr     error
	chatErr    error
	calls      atomic.Int32
	block      chan struct{}
}

func (g *syncGW) FetchGroups(context.Context) ([]gateway.Group, error) {
	g.calls.Add(1)
	if g.block != nil {
		<-g.block
	}
	return g.groups, g.groupsErr
}
func (g *syncGW) FetchGroupInfo(_ context.Context, jid string) (*gateway.Group, error) {
	if g.groupInfo != nil && g.groupInfo[jid] != nil {
		return g.groupInfo[jid], nil
	}
	return nil, errors.New("not found")
}
func (g *syncGW) FetchContacts(context.Context) ([]gateway.Contact, error) {
	return g.contacts, g.contactErr
}
func (g *syncGW) FetchMessages(context.Context, time.Time, int) ([]gateway.Message, error) {
	return g.messages, g.msgErr
}
func (g *syncGW) FetchChats(context.Context) ([]gateway.ChatSummaryInfo, error) {
	return g.chats, g.chatErr
}

type syncStoreFake struct {
	groups, contacts int
	needGroups       []string
	saved            []gateway.Message
	seen             map[string]bool
	jobs             []model.PictureJob
	pics             []string
	readJIDs         []string

	statusCalls     []string // "jid|wa_message_id" tiap UpdateMessageStatus
	statusErr       error
	statusUnchanged bool
}

func (s *syncStoreFake) SaveMessage(_ context.Context, m gateway.Message) (model.SavedMessage, error) {
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	k := m.ChatJID + "|" + m.WAMessageID
	inserted := !s.seen[k]
	s.seen[k] = true
	if inserted {
		s.saved = append(s.saved, m)
	}
	return model.SavedMessage{ID: int64(len(s.saved)), ChatID: 1, Inserted: inserted, ChatJID: m.ChatJID, ChatType: string(m.ChatType)}, nil
}

func (s *syncStoreFake) SyncGroups(_ context.Context, gs []gateway.Group) (int, int, error) {
	s.groups = len(gs)
	m := 0
	for _, g := range gs {
		m += len(g.Participants)
	}
	return len(gs), m, nil
}
func (s *syncStoreFake) SyncGroup(_ context.Context, g gateway.Group) (int, error) {
	s.groups++
	return len(g.Participants), nil
}
func (s *syncStoreFake) GroupJIDsNeedingSync(context.Context, int) ([]string, error) {
	return s.needGroups, nil
}
func (s *syncStoreFake) PicturesToFetch(context.Context, int) ([]model.PictureJob, error) {
	return s.jobs, nil
}
func (s *syncStoreFake) SavePicture(_ context.Context, jid, mime string, data []byte, sha, src string) error {
	s.pics = append(s.pics, jid+"|"+mime+"|"+src)
	return nil
}
func (s *syncStoreFake) UpsertContacts(_ context.Context, cs []gateway.Contact) (int, error) {
	s.contacts = len(cs)
	return len(cs), nil
}
func (s *syncStoreFake) MarkChatReadByJID(_ context.Context, jid string) (int64, bool, error) {
	s.readJIDs = append(s.readJIDs, jid)
	return 42, true, nil
}

func (s *syncStoreFake) SyncChatUnreadFromWA(_ context.Context, jid string, unreadCount int) (int64, bool, error) {
	if unreadCount == 0 {
		s.readJIDs = append(s.readJIDs, jid)
		return 42, true, nil
	}
	return 42, false, nil
}

func (s *syncStoreFake) UpdateMessageStatus(_ context.Context, jid, waID string, status int) (int64, int64, bool, error) {
	s.statusCalls = append(s.statusCalls, jid+"|"+waID)
	if s.statusErr != nil {
		return 0, 0, false, s.statusErr
	}
	if s.statusUnchanged {
		return 42, 7, false, nil
	}
	return 42, 7, true, nil
}

func waitIdle(t *testing.T, s *Syncer) SyncStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := s.Status(); !st.Running {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("sinkron tidak selesai")
	return SyncStatus{}
}

func TestSyncFallbackFetchGroupInfo(t *testing.T) {
	gw := &syncGW{
		groups: []gateway.Group{{JID: "120363A@g.us", Participants: []gateway.Participant{{JID: "6281@s.whatsapp.net", Role: "member"}}}},
		groupInfo: map[string]*gateway.Group{
			"120363RESTORED@g.us": {
				JID:          "120363RESTORED@g.us",
				Participants: []gateway.Participant{{JID: "6282@s.whatsapp.net", Role: "admin"}, {JID: "6283@s.whatsapp.net", Role: "member"}},
			},
		},
	}
	st := &syncStoreFake{needGroups: []string{"120363A@g.us", "120363RESTORED@g.us"}}
	syncer := &Syncer{Gateway: gw, Store: st}
	if !syncer.Start() {
		t.Fatal("Start() harus berhasil")
	}
	got := waitIdle(t, syncer)
	if got.Groups != 2 || got.Members != 3 {
		t.Fatalf("harus sinkron batch + per-grup fallback: %+v", got)
	}
}

func TestSyncerRunsAndReportsCounts(t *testing.T) {
	gw := &syncGW{
		groups: []gateway.Group{
			{JID: "1@g.us", Participants: []gateway.Participant{{JID: "a"}, {JID: "b"}}},
			{JID: "2@g.us", Participants: []gateway.Participant{{JID: "c"}}},
		},
		contacts: []gateway.Contact{{JID: "x"}, {JID: "y"}, {JID: "z"}},
		messages: []gateway.Message{
			{ChatJID: "6281@s.whatsapp.net", ChatType: gateway.ChatPersonal, WAMessageID: "M2", Body: "baru"},
			{ChatJID: "6281@s.whatsapp.net", ChatType: gateway.ChatPersonal, WAMessageID: "M1", Body: "lama"},
		},
	}
	st := &syncStoreFake{}
	done := make(chan struct{}, 1)
	var notified []string
	s := &Syncer{
		Gateway:   gw,
		Store:     st,
		OnDone:    func() { done <- struct{}{} },
		OnMessage: func(sv model.SavedMessage) { notified = append(notified, sv.ChatJID) },
	}

	if !s.Start() {
		t.Fatal("Start pertama harus true")
	}
	got := waitIdle(t, s)
	if got.Messages != 2 || got.Groups != 2 || got.Members != 3 || got.Contacts != 3 || got.LastError != "" || got.LastAt == nil {
		t.Errorf("status: %+v", got)
	}
	if len(st.saved) != 2 || st.saved[0].WAMessageID != "M1" || st.saved[1].WAMessageID != "M2" {
		t.Errorf("urutan simpan harus lama->baru: %+v", st.saved)
	}
	if len(notified) != 2 {
		t.Errorf("OnMessage dipanggil %d kali, want 2", len(notified))
	}
	select {
	case <-done:
	default:
		t.Error("OnDone harus dipanggil")
	}
}

func TestSyncerPartialFailureKeepsOtherPart(t *testing.T) {
	gw := &syncGW{groupsErr: errors.New("evolution 401"), contacts: []gateway.Contact{{JID: "x"}}}
	st := &syncStoreFake{}
	s := &Syncer{Gateway: gw, Store: st}
	s.Start()
	got := waitIdle(t, s)
	if got.LastError == "" || got.Contacts != 1 || got.Groups != 0 {
		t.Errorf("grup gagal tapi kontak harus tetap tersimpan: %+v", got)
	}
}

func TestSyncerCoalescesRequestsWhileRunning(t *testing.T) {
	gw := &syncGW{block: make(chan struct{})}
	s := &Syncer{Gateway: gw, Store: &syncStoreFake{}}

	if !s.Start() {
		t.Fatal("Start pertama")
	}
	// selagi berjalan: dua permintaan lagi harus digabung jadi satu putaran ulang
	if s.Start() || s.Start() {
		t.Error("Start saat berjalan harus false")
	}
	close(gw.block)
	waitIdle(t, s)
	if n := gw.calls.Load(); n != 2 {
		t.Errorf("harus 1 putaran + 1 putaran ulang = 2 panggilan, dapat %d", n)
	}
}

func TestSyncerTriggerDebounces(t *testing.T) {
	gw := &syncGW{}
	s := &Syncer{Gateway: gw, Store: &syncStoreFake{}, Debounce: 30 * time.Millisecond}
	for i := 0; i < 10; i++ {
		s.Trigger()
	}
	time.Sleep(150 * time.Millisecond)
	waitIdle(t, s)
	if n := gw.calls.Load(); n != 1 {
		t.Errorf("10 trigger beruntun harus jadi 1 sinkron, dapat %d", n)
	}
}

func TestSyncPictures(t *testing.T) {
	st := &syncStoreFake{jobs: []model.PictureJob{
		{JID: "a@s.whatsapp.net", URL: "https://x/a.jpg"},
		{JID: "b@s.whatsapp.net", URL: "https://x/gagal.jpg"},
		{JID: "c@g.us", URL: "https://x/c.png"},
	}}
	s := &Syncer{Gateway: &syncGW{}, Store: st,
		FetchImage: func(_ context.Context, u string) (string, []byte, error) {
			if u == "https://x/gagal.jpg" {
				return "", nil, errors.New("404")
			}
			return "image/jpeg", []byte("data"), nil
		}}
	s.Start()
	got := waitIdle(t, s)
	if got.Pictures != 2 {
		t.Fatalf("Pictures = %d, want 2 (satu gagal)", got.Pictures)
	}
	if len(st.pics) != 2 {
		t.Fatalf("tersimpan %v", st.pics)
	}
}


func TestSyncerTriggerRespectsMinInterval(t *testing.T) {
	gw := &syncGW{}
	s := &Syncer{Gateway: gw, Store: &syncStoreFake{}, Debounce: 10 * time.Millisecond, MinInterval: 300 * time.Millisecond}
	if !s.Start() {
		t.Fatal("Start harus berhasil")
	}
	waitIdle(t, s)
	s.Trigger()
	time.Sleep(120 * time.Millisecond)
	if n := gw.calls.Load(); n != 1 {
		t.Fatalf("Trigger dalam MinInterval harus ditunda, panggilan=%d", n)
	}
	time.Sleep(350 * time.Millisecond)
	waitIdle(t, s)
	if n := gw.calls.Load(); n != 2 {
		t.Fatalf("Trigger tertunda harus jalan setelah MinInterval, panggilan=%d", n)
	}
}

type readAfterCatchUpStore struct {
	syncStoreFake
	hasMsg  bool
	updated int
}

func (r *readAfterCatchUpStore) SaveMessage(_ context.Context, m gateway.Message) (model.SavedMessage, error) {
	r.hasMsg = true
	return model.SavedMessage{ID: 101, ChatID: 7, Inserted: true}, nil
}

func (r *readAfterCatchUpStore) UpdateMessageStatus(_ context.Context, chatJID, waID string, status int) (int64, int64, bool, error) {
	if !r.hasMsg {
		return 0, 0, false, nil
	}
	r.updated++
	return 7, 101, true, nil
}

type readAfterCatchUpGW struct {
	syncGW
}

func (g *readAfterCatchUpGW) FetchChats(context.Context) ([]gateway.ChatSummaryInfo, error) {
	return []gateway.ChatSummaryInfo{{
		JID:           "120363001@g.us",
		LastMessageID: "WAM1",
		LastFromMe:    false,
		LastStatus:    3,
	}}, nil
}

func (g *readAfterCatchUpGW) FetchMessages(context.Context, time.Time, int) ([]gateway.Message, error) {
	return []gateway.Message{{
		ChatJID:     "120363001@g.us",
		ChatType:    gateway.ChatGroup,
		WAMessageID: "WAM1",
		Type:        "text",
		Body:        "pesan saat offline",
	}}, nil
}

func TestSyncReadStatusAfterCatchUp(t *testing.T) {
	gw := &readAfterCatchUpGW{}
	st := &readAfterCatchUpStore{}
	s := &Syncer{Gateway: gw, Store: st}

	// Simulasikan SyncReadStatus jalan lebih dulu sebelum pesan offline masuk DB
	s.SyncReadStatus(context.Background())
	if st.updated != 0 {
		t.Fatalf("sebelum catch-up tidak boleh ada update, got %d", st.updated)
	}

	// Catch-up penuh memasukkan pesan offline, lalu resetReadSeen + SyncReadStatus harus jalan
	s.Start()
	waitIdle(t, s)
	if st.updated != 1 {
		t.Fatalf("setelah catch-up status baca harus tersinkron, got updated=%d", st.updated)
	}
}
