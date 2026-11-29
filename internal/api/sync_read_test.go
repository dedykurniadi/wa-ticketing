package api

import (
	"context"
	"errors"
	"testing"

	"wa-ticketing/internal/gateway"
)

func readSyncer(gw *syncGW, st *syncStoreFake, read *[]int64) *Syncer {
	return &Syncer{
		Gateway: gw,
		Store:   st,
		OnChatRead: func(id int64) {
			*read = append(*read, id)
		},
	}
}

// Grup: pesan terakhir masuk berstatus READ (dibaca di HP) -> batas baca WATI dimajukan.
func TestSyncReadStatusMarksGroupRead(t *testing.T) {
	gw := &syncGW{chats: []gateway.ChatSummaryInfo{
		{JID: "120363430680068980@g.us", LastMessageID: "3B6DC6E2C38D352B7E0B", LastStatus: 3},
	}}
	st := &syncStoreFake{}
	var read []int64
	s := readSyncer(gw, st, &read)

	s.SyncReadStatus(context.Background())

	if len(st.statusCalls) != 1 || st.statusCalls[0] != "120363430680068980@g.us|3B6DC6E2C38D352B7E0B" {
		t.Fatalf("statusCalls = %v", st.statusCalls)
	}
	if len(read) != 1 || read[0] != 42 {
		t.Errorf("OnChatRead = %v, ingin [42]", read)
	}
}

// Pesan yang belum dibaca (DELIVERY_ACK), pesan dari kita, atau tanpa id tidak boleh menghapus unread.
func TestSyncReadStatusIgnoresUnreadAndOutgoing(t *testing.T) {
	gw := &syncGW{chats: []gateway.ChatSummaryInfo{
		{JID: "120363430680068980@g.us", LastMessageID: "A1", LastStatus: 2},               // DELIVERY_ACK: belum dibaca
		{JID: "6281@s.whatsapp.net", LastMessageID: "A2", LastStatus: 3, LastFromMe: true}, // pesan kita
		{JID: "6282@s.whatsapp.net", LastMessageID: "", LastStatus: 3},                     // tanpa id
		{JID: "6283@s.whatsapp.net", LastMessageID: "A4", LastStatus: 0, UnreadCount: 0},   // status tak diketahui
		{JID: "", LastMessageID: "A5", LastStatus: 3},                                      // tanpa jid
	}}
	st := &syncStoreFake{}
	var read []int64
	s := readSyncer(gw, st, &read)

	s.SyncReadStatus(context.Background())

	if len(st.statusCalls) != 0 {
		t.Errorf("tidak boleh ada pembaruan, dapat %v", st.statusCalls)
	}
	if len(read) != 0 || len(st.readJIDs) != 0 {
		t.Errorf("tidak boleh ada chat ditandai baca: read=%v jids=%v", read, st.readJIDs)
	}
}

// UnreadCount dari Evolution selalu 0 dan tidak boleh dipakai untuk menandai chat terbaca.
func TestSyncReadStatusDoesNotTrustUnreadCount(t *testing.T) {
	gw := &syncGW{chats: []gateway.ChatSummaryInfo{
		{JID: "120363430680068980@g.us", UnreadCount: 0, LastMessageID: "B1", LastStatus: 2},
	}}
	st := &syncStoreFake{}
	var read []int64
	readSyncer(gw, st, &read).SyncReadStatus(context.Background())

	if len(st.readJIDs) != 0 || len(read) != 0 {
		t.Errorf("unreadCount=0 tidak boleh menghapus unread: jids=%v read=%v", st.readJIDs, read)
	}
}

// Pesan terakhir yang sama tidak diproses ulang di putaran berikutnya.
func TestSyncReadStatusSkipsAlreadyHandled(t *testing.T) {
	gw := &syncGW{chats: []gateway.ChatSummaryInfo{
		{JID: "120363430680068980@g.us", LastMessageID: "C1", LastStatus: 3},
	}}
	st := &syncStoreFake{}
	var read []int64
	s := readSyncer(gw, st, &read)

	s.SyncReadStatus(context.Background())
	s.SyncReadStatus(context.Background())
	if len(st.statusCalls) != 1 {
		t.Fatalf("statusCalls = %v, ingin 1 panggilan", st.statusCalls)
	}

	// Pesan baru di chat yang sama, lalu dibaca lagi -> diproses.
	gw.chats[0].LastMessageID = "C2"
	s.SyncReadStatus(context.Background())
	if len(st.statusCalls) != 2 || st.statusCalls[1] != "120363430680068980@g.us|C2" {
		t.Errorf("statusCalls = %v", st.statusCalls)
	}
}

// Tidak ada perubahan di DB (sudah terbaca) -> tidak ada broadcast.
func TestSyncReadStatusNoBroadcastWhenUnchanged(t *testing.T) {
	gw := &syncGW{chats: []gateway.ChatSummaryInfo{
		{JID: "6281@s.whatsapp.net", LastMessageID: "D1", LastStatus: 3},
	}}
	st := &syncStoreFake{statusUnchanged: true}
	var read []int64
	readSyncer(gw, st, &read).SyncReadStatus(context.Background())

	if len(st.statusCalls) != 1 {
		t.Fatalf("statusCalls = %v", st.statusCalls)
	}
	if len(read) != 0 {
		t.Errorf("OnChatRead = %v, ingin kosong", read)
	}
}

// Galat store: tidak dicatat sebagai selesai, dicoba lagi di putaran berikutnya.
func TestSyncReadStatusRetriesAfterStoreError(t *testing.T) {
	gw := &syncGW{chats: []gateway.ChatSummaryInfo{
		{JID: "120363430680068980@g.us", LastMessageID: "E1", LastStatus: 3},
	}}
	st := &syncStoreFake{statusErr: errors.New("db down")}
	var read []int64
	s := readSyncer(gw, st, &read)

	s.SyncReadStatus(context.Background())
	st.statusErr = nil
	s.SyncReadStatus(context.Background())

	if len(st.statusCalls) != 2 {
		t.Fatalf("statusCalls = %v, ingin 2 percobaan", st.statusCalls)
	}
	if len(read) != 1 {
		t.Errorf("OnChatRead = %v, ingin 1 kali", read)
	}
}

// Gateway gagal: tidak panik, tidak ada pembaruan.
func TestSyncReadStatusGatewayError(t *testing.T) {
	gw := &syncGW{chatErr: errors.New("evolution mati")}
	st := &syncStoreFake{}
	var read []int64
	readSyncer(gw, st, &read).SyncReadStatus(context.Background())
	if len(st.statusCalls) != 0 || len(read) != 0 {
		t.Errorf("statusCalls=%v read=%v", st.statusCalls, read)
	}
}
