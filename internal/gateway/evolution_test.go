package gateway

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func parseOne(t *testing.T, payload string) *Event {
	t.Helper()
	ev, err := NewEvolution("", "", "").ParseWebhook([]byte(payload))
	if err != nil {
		t.Fatalf("ParseWebhook error: %v", err)
	}
	return ev
}

func TestPersonalIncomingText(t *testing.T) {
	ev := parseOne(t, `{
		"event": "messages.upsert", "instance": "WA",
		"data": {
			"key": {"remoteJid": "6281234567890@s.whatsapp.net", "fromMe": false, "id": "A1"},
			"pushName": "Budi",
			"message": {"conversation": "internet mati"},
			"messageType": "conversation",
			"messageTimestamp": 1700000000
		}}`)
	if ev.Instance != "WA" || len(ev.Messages) != 1 {
		t.Fatalf("event tidak sesuai: %+v", ev)
	}
	m := ev.Messages[0]
	if m.ChatType != ChatPersonal || m.ChatJID != "6281234567890@s.whatsapp.net" {
		t.Errorf("chat salah: %+v", m)
	}
	if m.ChatName != "Budi" || m.SenderName != "Budi" || m.SenderJID != m.ChatJID {
		t.Errorf("pengirim salah: %+v", m)
	}
	if m.Type != "text" || m.Body != "internet mati" || m.FromMe || m.WAMessageID != "A1" {
		t.Errorf("isi salah: %+v", m)
	}
	if !m.SentAt.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("waktu salah: %v", m.SentAt)
	}
	if len(m.Raw) == 0 {
		t.Error("raw kosong")
	}
}

func TestPersonalOutgoingHasNoSender(t *testing.T) {
	ev := parseOne(t, `{"event":"send.message","instance":"WA","data":{
		"key":{"remoteJid":"6281234567890@s.whatsapp.net","fromMe":true,"id":"B1"},
		"pushName":"Admin Kita","message":{"conversation":"sudah dicek"},"messageTimestamp":1700000100}}`)
	if len(ev.Messages) != 1 {
		t.Fatalf("harus 1 pesan: %+v", ev)
	}
	m := ev.Messages[0]
	if !m.FromMe || m.SenderJID != "" || m.SenderName != "" || m.ChatName != "" {
		t.Errorf("pesan keluar tidak boleh membawa nama pengirim/chat: %+v", m)
	}
}

func TestGroupMessage(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","instance":"WA","data":{
		"key":{"remoteJid":"120363000000000000@g.us","fromMe":false,"id":"G1","participant":"6281111111111@s.whatsapp.net"},
		"pushName":"Siti","message":{"extendedTextMessage":{"text":"tolong dicek"}},
		"messageType":"extendedTextMessage","messageTimestamp":1700000200}}`)
	if len(ev.Messages) != 1 {
		t.Fatalf("harus 1 pesan: %+v", ev)
	}
	m := ev.Messages[0]
	if m.ChatType != ChatGroup || m.ChatName != "" {
		t.Errorf("grup salah (nama grup tidak boleh diisi dari pushName): %+v", m)
	}
	if m.SenderJID != "6281111111111@s.whatsapp.net" || m.SenderName != "Siti" || m.Body != "tolong dicek" {
		t.Errorf("pengirim/isi salah: %+v", m)
	}
}

func TestImageCaptionInsideEphemeral(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","instance":"WA","data":{
		"key":{"remoteJid":"6281@s.whatsapp.net","fromMe":false,"id":"I1"},
		"message":{"ephemeralMessage":{"message":{"imageMessage":{"caption":"foto kabel putus","mimetype":"image/jpeg"}}}},
		"messageTimestamp":1700000300}}`)
	if len(ev.Messages) != 1 || ev.Messages[0].Type != "image" || ev.Messages[0].Body != "foto kabel putus" {
		t.Fatalf("caption gambar tidak terbaca: %+v", ev.Messages)
	}
}

func TestSkippedMessages(t *testing.T) {
	cases := map[string]string{
		"reaksi":         `{"event":"messages.upsert","data":{"key":{"remoteJid":"6281@s.whatsapp.net","id":"R1"},"message":{"reactionMessage":{"text":"👍"}},"messageTimestamp":1}}`,
		"protocol":       `{"event":"messages.upsert","data":{"key":{"remoteJid":"6281@s.whatsapp.net","id":"P1"},"message":{"protocolMessage":{"type":0}},"messageTimestamp":1}}`,
		"album":          `{"event":"messages.upsert","data":{"key":{"remoteJid":"6281@s.whatsapp.net","id":"A1"},"messageType":"albumMessage","message":{"albumMessage":{"expectedImageCount":3,"expectedVideoCount":0},"messageContextInfo":{}},"messageTimestamp":1}}`,
		"album ephemeral": `{"event":"messages.upsert","data":{"key":{"remoteJid":"6281@s.whatsapp.net","id":"A2"},"messageType":"albumMessage","message":{"ephemeralMessage":{"message":{"albumMessage":{"expectedImageCount":2}}}},"messageTimestamp":1}}`,
		"status":         `{"event":"messages.upsert","data":{"key":{"remoteJid":"status@broadcast","id":"S1"},"message":{"conversation":"x"},"messageTimestamp":1}}`,
		"tanpa isi":      `{"event":"messages.upsert","data":{"key":{"remoteJid":"6281@s.whatsapp.net","id":"E1"},"messageTimestamp":1}}`,
		"hanya context":  `{"event":"messages.upsert","data":{"key":{"remoteJid":"6281@s.whatsapp.net","id":"C1"},"message":{"messageContextInfo":{}},"messageTimestamp":1}}`,
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			if ev := parseOne(t, payload); len(ev.Messages) != 0 {
				t.Errorf("seharusnya dilewati, dapat: %+v", ev.Messages)
			}
		})
	}
}

func TestAlbumMessageWithCaptionAndChildren(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":[
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"ALB1"},"messageType":"albumMessage","message":{"albumMessage":{"expectedImageCount":2,"caption":"lampiran foto"}},"messageTimestamp":1700000000},
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"IMG1"},"messageType":"imageMessage","message":{"imageMessage":{"caption":"foto 1","mimetype":"image/jpeg"},"messageContextInfo":{"messageAssociation":{"associationType":1,"parentMessageKey":{"id":"ALB1"}}}},"messageTimestamp":1700000001},
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"VID1"},"messageType":"videoMessage","message":{"ephemeralMessage":{"message":{"videoMessage":{"mimetype":"video/mp4"},"messageContextInfo":{"messageAssociation":{"associationType":"MEDIA_ALBUM","parentMessageKey":{"id":"ALB1"}}}}}},"messageTimestamp":1700000002}
	]}`)
	if len(ev.Messages) != 3 {
		t.Fatalf("seharusnya 3 pesan, dapat %d: %+v", len(ev.Messages), ev.Messages)
	}
	if ev.Messages[0].Type != "text" || ev.Messages[0].Body != "lampiran foto" || ev.Messages[0].AlbumID != "" {
		t.Errorf("album dengan caption salah: %+v", ev.Messages[0])
	}
	if ev.Messages[1].Type != "image" || ev.Messages[1].Body != "foto 1" || ev.Messages[1].AlbumID != "ALB1" {
		t.Errorf("anak album gambar salah: %+v", ev.Messages[1])
	}
	if ev.Messages[2].Type != "video" || ev.Messages[2].AlbumID != "ALB1" {
		t.Errorf("anak album video salah: %+v", ev.Messages[2])
	}
}

func TestContactMessages(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":[
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"C1"},"message":{"contactMessage":{"displayName":"Pak Budi","vcard":"BEGIN:VCARD\nVERSION:3.0\nFN:Budi S\nTEL;type=CELL;waid=628123456789:+62 812-3456-789\nEND:VCARD"}},"messageTimestamp":1700000001},
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"C2"},"message":{"contactMessage":{"vcard":"BEGIN:VCARD\r\nFN:Teknisi NOC\r\nitem1.TEL;waid=628111:+62 811-111\r\nTEL;type=WORK:+62 822-222\r\nEND:VCARD"}},"messageTimestamp":1700000002},
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"C3"},"message":{"contactsArrayMessage":{"displayName":"2 kontak","contacts":[{"displayName":"Andi","vcard":"BEGIN:VCARD\nTEL:+62 813-000\nEND:VCARD"},{"vcard":"BEGIN:VCARD\nFN:Sari\nTEL;waid=62815000:\nEND:VCARD"}]}},"messageTimestamp":1700000003},
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"C4"},"message":{"contactsArrayMessage":{"displayName":"Tim Lapangan","contacts":[]}},"messageTimestamp":1700000004}
	]}`)
	if len(ev.Messages) != 4 {
		t.Fatalf("seharusnya 4 pesan, dapat %d: %+v", len(ev.Messages), ev.Messages)
	}
	if ev.Messages[0].Type != "contact" || ev.Messages[0].Body != "Pak Budi · +62 812-3456-789" {
		t.Errorf("contact 0 salah: %+v", ev.Messages[0])
	}
	if ev.Messages[1].Type != "contact" || ev.Messages[1].Body != "Teknisi NOC · +62 811-111, +62 822-222" {
		t.Errorf("contact 1 salah: %+v", ev.Messages[1])
	}
	if ev.Messages[2].Type != "contact" || ev.Messages[2].Body != "Andi · +62 813-000\nSari · 62815000" {
		t.Errorf("contact 2 (array) salah: %+v", ev.Messages[2])
	}
	if ev.Messages[3].Type != "contact" || ev.Messages[3].Body != "Tim Lapangan" {
		t.Errorf("contact 3 fallback displayName salah: %+v", ev.Messages[3])
	}
}

func TestEventNameNormalizationAndIgnoredEvents(t *testing.T) {
	ev := parseOne(t, `{"event":"MESSAGES_UPSERT","instance":"WA","data":{
		"key":{"remoteJid":"6281@s.whatsapp.net","id":"U1"},"message":{"conversation":"hai"},"messageTimestamp":1700000000}}`)
	if len(ev.Messages) != 1 {
		t.Errorf("MESSAGES_UPSERT harus diterima: %+v", ev)
	}
	ev = parseOne(t, `{"event":"connection.update","instance":"WA","data":{"state":"open"}}`)
	if len(ev.Messages) != 0 {
		t.Errorf("event lain harus diabaikan: %+v", ev)
	}
}

func TestTimestampFormats(t *testing.T) {
	for name, ts := range map[string]string{
		"string": `"1700000000"`,
		"long":   `{"low":1700000000,"high":0,"unsigned":true}`,
		"milli":  `1700000000000`,
	} {
		t.Run(name, func(t *testing.T) {
			ev := parseOne(t, `{"event":"messages.upsert","data":{
				"key":{"remoteJid":"6281@s.whatsapp.net","id":"T1"},"message":{"conversation":"x"},"messageTimestamp":`+ts+`}}`)
			if len(ev.Messages) != 1 || !ev.Messages[0].SentAt.Equal(time.Unix(1700000000, 0)) {
				t.Errorf("waktu salah: %+v", ev.Messages)
			}
		})
	}
}

func TestDataAsArray(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":[
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"X1"},"message":{"conversation":"a"},"messageTimestamp":1700000000},
		{"key":{"remoteJid":"6281@s.whatsapp.net","id":"X2"},"message":{"conversation":"b"},"messageTimestamp":1700000001}]}`)
	if len(ev.Messages) != 2 {
		t.Fatalf("harus 2 pesan: %+v", ev.Messages)
	}
}

func TestLIDUsesPhoneJIDWhenAvailable(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":{
		"key":{"remoteJid":"123456@lid","remoteJidAlt":"6281234567890@s.whatsapp.net","id":"L1"},
		"message":{"conversation":"halo"},"messageTimestamp":1700000000}}`)
	if len(ev.Messages) != 1 || ev.Messages[0].ChatJID != "6281234567890@s.whatsapp.net" {
		t.Fatalf("chat harus memakai JID nomor telepon: %+v", ev.Messages)
	}
}

func TestUnknownTypeIsKept(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":{
		"key":{"remoteJid":"6281@s.whatsapp.net","id":"K1"},"messageType":"buttonsResponseMessage",
		"message":{"buttonsResponseMessage":{"selectedButtonId":"1"}},"messageTimestamp":1700000000}}`)
	if len(ev.Messages) != 1 || ev.Messages[0].Type != "buttonsResponseMessage" {
		t.Fatalf("tipe tak dikenal harus tetap disimpan: %+v", ev.Messages)
	}
}

func TestInvalidJSON(t *testing.T) {
	if _, err := NewEvolution("", "", "").ParseWebhook([]byte(`{bukan json`)); err == nil {
		t.Error("harus error untuk JSON rusak")
	}
}

func TestSendText(t *testing.T) {
	var gotPath, gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("apikey")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"key":{"id":"XYZ"}}`))
	}))
	defer srv.Close()

	id, err := NewEvolution(srv.URL+"/", "kunci", "WA").SendText(context.Background(), "6281@s.whatsapp.net", "halo")
	if err != nil {
		t.Fatalf("SendText error: %v", err)
	}
	if id != "XYZ" || gotPath != "/message/sendText/WA" || gotKey != "kunci" {
		t.Errorf("request salah: id=%q path=%q key=%q", id, gotPath, gotKey)
	}
	if gotBody["number"] != "6281@s.whatsapp.net" || gotBody["text"] != "halo" {
		t.Errorf("body salah: %v", gotBody)
	}
}

func TestSendTextErrors(t *testing.T) {
	if _, err := NewEvolution("", "", "").SendText(context.Background(), "x", "y"); err == nil {
		t.Error("harus error jika belum dikonfigurasi")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "instance mati", http.StatusBadRequest)
	}))
	defer srv.Close()
	if _, err := NewEvolution(srv.URL, "k", "WA").SendText(context.Background(), "x", "y"); err == nil {
		t.Error("harus error untuk status non-2xx")
	}
}

func TestGroupName(t *testing.T) {
	var gotPath, gotQuery, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotKey = r.URL.Path, r.URL.Query().Get("groupJid"), r.Header.Get("apikey")
		_, _ = w.Write([]byte(`{"id":"120363@g.us","subject":" Grup NOC Pelanggan "}`))
	}))
	defer srv.Close()

	name, err := NewEvolution(srv.URL, "kunci", "WA").GroupName(context.Background(), "120363@g.us")
	if err != nil {
		t.Fatal(err)
	}
	if name != "Grup NOC Pelanggan" || gotPath != "/group/findGroupInfos/WA" || gotQuery != "120363@g.us" || gotKey != "kunci" {
		t.Errorf("hasil salah: name=%q path=%q q=%q key=%q", name, gotPath, gotQuery, gotKey)
	}
}

func TestParseGroupsWithParticipants(t *testing.T) {
	raw := []byte(`[
	 {"id":"120363111@g.us","subject":"  Grup NOC ","owner":"6281@s.whatsapp.net","desc":"Eskalasi gangguan",
	  "size":3,"creation":1700000000,"announce":true,"restrict":false,"pictureUrl":"https://x/p.jpg",
	  "participants":[
	   {"id":"6281@s.whatsapp.net","admin":"superadmin"},
	   {"id":"999@lid","phoneNumber":"6282@s.whatsapp.net","admin":"admin"},
	   {"id":"555@lid","admin":null},
	   {"id":"6281@s.whatsapp.net","admin":"admin"}
	  ]},
	 {"id":"6281@s.whatsapp.net","subject":"bukan grup"},
	 {"id":"120363222@g.us","subject":"Tanpa Anggota","size":42}
	]`)
	gs, err := parseGroups(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 2 {
		t.Fatalf("harus 2 grup (non-grup dilewati): %+v", gs)
	}
	g := gs[0]
	if g.Name != "Grup NOC" || g.Description != "Eskalasi gangguan" || !g.Announce || g.Restrict || g.Size != 3 ||
		!g.CreatedAt.Equal(time.Unix(1700000000, 0)) || g.PictureURL != "https://x/p.jpg" {
		t.Errorf("info grup salah: %+v", g)
	}
	want := []Participant{
		{JID: "6281@s.whatsapp.net", Role: "superadmin"},
		{JID: "6282@s.whatsapp.net", Role: "admin"}, // @lid diganti nomor telepon
		{JID: "555@lid", Role: "member"},            // tanpa nomor: tetap @lid
	}
	if len(g.Participants) != len(want) {
		t.Fatalf("anggota: %+v", g.Participants)
	}
	for i, w := range want {
		if g.Participants[i] != w {
			t.Errorf("anggota[%d]=%+v ingin %+v", i, g.Participants[i], w)
		}
	}
	if gs[1].Size != 42 || len(gs[1].Participants) != 0 || !gs[1].CreatedAt.IsZero() {
		t.Errorf("grup tanpa anggota: %+v", gs[1])
	}
}

func TestParseGroupsWrappedAndInvalid(t *testing.T) {
	gs, err := parseGroups([]byte(`{"groups":[{"id":"1@g.us","subject":"A"}]}`))
	if err != nil || len(gs) != 1 {
		t.Errorf("objek berisi groups: %v %+v", err, gs)
	}
	if _, err := parseGroups([]byte(`{"error":"x"}`)); err == nil {
		t.Error("bentuk tak dikenal harus error")
	}
	if gs, err := parseGroups([]byte(`null`)); err != nil || len(gs) != 0 {
		t.Errorf("null harus kosong: %v %+v", err, gs)
	}
}

func TestParseContacts(t *testing.T) {
	cs, err := parseContacts([]byte(`[
	 {"id":"cm1","remoteJid":"6281:12@s.whatsapp.net","pushName":" Budi ","profilePicUrl":"https://x/b.jpg"},
	 {"id":"cm2","remoteJid":"6281:12@s.whatsapp.net","pushName":"duplikat"},
	 {"id":"cm3","remoteJid":"120363@g.us","pushName":"grup"},
	 {"id":"cm4","remoteJid":"status@broadcast"},
	 {"id":"777@lid","pushName":"Siti","name":"Siti Kantor"},
	 {"id":"cm5","remoteJid":"6281287778878@s.whatsapp.net","pushName":"Chandra NAS","isSaved":true},
	 {"id":"cm6","remoteJid":"999@lid","remoteJidAlt":"628998877@s.whatsapp.net","pushName":"Andi NOC","isSaved":true}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 4 {
		t.Fatalf("grup/broadcast/duplikat harus dibuang, dapat %d: %+v", len(cs), cs)
	}
	if cs[0].JID != "6281:12@s.whatsapp.net" || cs[0].Phone != "6281" || cs[0].Name != "" || cs[0].PushName != "Budi" || cs[0].PictureURL != "https://x/b.jpg" {
		t.Errorf("kontak 0: %+v", cs[0])
	}
	if cs[1].JID != "777@lid" || cs[1].Phone != "" || cs[1].Name != "Siti Kantor" || cs[1].PushName != "Siti" {
		t.Errorf("kontak 1: %+v", cs[1])
	}
	if cs[2].JID != "6281287778878@s.whatsapp.net" || cs[2].Name != "Chandra NAS" || cs[2].PushName != "" {
		t.Errorf("kontak 2 (isSaved): %+v", cs[2])
	}
	if cs[3].JID != "628998877@s.whatsapp.net" || cs[3].LID != "999@lid" || cs[3].Phone != "628998877" || cs[3].Name != "Andi NOC" {
		t.Errorf("kontak 3 (lid alt + isSaved): %+v", cs[3])
	}
}

func TestFetchGroupInfo(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("groupJid")
		_, _ = w.Write([]byte(`{
			"id":"120363999@g.us",
			"subject":"Grup Produksi",
			"owner":"100@lid",
			"ownerPn":"628111@s.whatsapp.net",
			"size":2,
			"participants":[
				{"id":"264471301853207@lid","phoneNumber":"6282113653386@s.whatsapp.net","admin":"admin"},
				{"id":"555@lid","admin":null}
			]
		}`))
	}))
	defer srv.Close()

	grp, err := NewEvolution(srv.URL, "kunci", "WA").FetchGroupInfo(context.Background(), "120363999@g.us")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/group/findGroupInfos/WA" || gotQuery != "120363999@g.us" {
		t.Fatalf("request salah: path=%q q=%q", gotPath, gotQuery)
	}
	if grp.Name != "Grup Produksi" || grp.Owner != "628111@s.whatsapp.net" || len(grp.Participants) != 2 {
		t.Fatalf("grup salah: %+v", grp)
	}
	if grp.Participants[0].JID != "6282113653386@s.whatsapp.net" || grp.Participants[1].JID != "555@lid" {
		t.Errorf("participants salah: %+v", grp.Participants)
	}
	if len(grp.Aliases) != 2 {
		t.Fatalf("aliases harus 2 (owner + participant), dapat %+v", grp.Aliases)
	}
}

func TestMentionsAndLIDAliases(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":[
		{"key":{"remoteJid":"120363@g.us","id":"M1","participant":"2058@lid","participantAlt":"62899@s.whatsapp.net"},
		 "message":{"conversation":"halo @264471301853207"},
		 "contextInfo":{"mentionedJid":["264471301853207@lid"]},
		 "messageTimestamp":1700000001},
		{"key":{"remoteJid":"120363@g.us","id":"M2"},
		 "message":{"extendedTextMessage":{"text":"cek @62811","contextInfo":{"mentionedJid":["62811@s.whatsapp.net"]}}},
		 "messageTimestamp":1700000002}
	]}`)
	if len(ev.Messages) != 2 {
		t.Fatalf("harus 2 pesan: %+v", ev.Messages)
	}
	if len(ev.Messages[0].MentionedJIDs) != 1 || ev.Messages[0].MentionedJIDs[0] != "264471301853207@lid" {
		t.Errorf("mentionedJid top-level salah: %+v", ev.Messages[0].MentionedJIDs)
	}
	if len(ev.Messages[0].Aliases) != 1 || ev.Messages[0].Aliases[0] != (JIDAlias{LID: "2058@lid", Phone: "62899@s.whatsapp.net"}) {
		t.Errorf("alias peserta salah: %+v", ev.Messages[0].Aliases)
	}
	if len(ev.Messages[1].MentionedJIDs) != 1 || ev.Messages[1].MentionedJIDs[0] != "62811@s.whatsapp.net" {
		t.Errorf("mentionedJid extendedTextMessage salah: %+v", ev.Messages[1].MentionedJIDs)
	}

	gs, err := parseGroups([]byte(`[{"id":"120363@g.us","subject":"Grup","participants":[{"id":"264471301853207@lid","phoneNumber":"6282113653386@s.whatsapp.net"}]}]`))
	if err != nil || len(gs) != 1 || len(gs[0].Aliases) != 1 || gs[0].Aliases[0].LID != "264471301853207@lid" {
		t.Errorf("alias grup salah: err=%v gs=%+v", err, gs)
	}
}

func TestReplyExtraction(t *testing.T) {
	ev := parseOne(t, `{"event":"messages.upsert","data":[
		{"key":{"remoteJid":"120363@g.us","id":"R1"},
		 "message":{"conversation":"siap"},
		 "contextInfo":{"stanzaId":"ORIG1","participant":"5904@lid","quotedMessage":{"conversation":"Sudah di Sett"}},
		 "messageTimestamp":1700000001},
		{"key":{"remoteJid":"120363@g.us","id":"R2"},
		 "message":{"ephemeralMessage":{"message":{"extendedTextMessage":{"text":"cek ini","contextInfo":{"stanzaId":"ORIG2","participant":"6281@s.whatsapp.net","quotedMessage":{"imageMessage":{"caption":"foto modem"}}}}}}},
		 "messageTimestamp":1700000002}
	]}`)
	if len(ev.Messages) != 2 {
		t.Fatalf("harus 2 pesan: %+v", ev.Messages)
	}
	r0 := ev.Messages[0].Reply
	if r0 == nil || r0.WAID != "ORIG1" || r0.SenderJID != "5904@lid" || r0.Type != "text" || r0.Body != "Sudah di Sett" {
		t.Errorf("reply top-level salah: %+v", r0)
	}
	r1 := ev.Messages[1].Reply
	if r1 == nil || r1.WAID != "ORIG2" || r1.SenderJID != "6281@s.whatsapp.net" || r1.Type != "image" || r1.Body != "foto modem" {
		t.Errorf("reply ephemeral salah: %+v", r1)
	}
}

func TestFetchGroupsAndContactsRequests(t *testing.T) {
	var gotG, gotC, qG, bodyC, keyC string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/group/fetchAllGroups/"):
			gotG, qG = r.URL.Path, r.URL.Query().Get("getParticipants")
			_, _ = w.Write([]byte(`[{"id":"1@g.us","subject":"A"}]`))
		case strings.HasPrefix(r.URL.Path, "/chat/findContacts/"):
			b, _ := io.ReadAll(r.Body)
			gotC, bodyC, keyC = r.Method+" "+r.URL.Path, string(b), r.Header.Get("apikey")
			_, _ = w.Write([]byte(`[{"remoteJid":"6281@s.whatsapp.net","pushName":"Budi"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ev := NewEvolution(srv.URL, "kunci", "TEST")
	gs, err := ev.FetchGroups(context.Background())
	if err != nil || len(gs) != 1 || gotG != "/group/fetchAllGroups/TEST" || qG != "true" {
		t.Errorf("FetchGroups: %v %+v path=%q q=%q", err, gs, gotG, qG)
	}
	cs, err := ev.FetchContacts(context.Background())
	if err != nil || len(cs) != 1 || gotC != "POST /chat/findContacts/TEST" || keyC != "kunci" || !strings.Contains(bodyC, `"where"`) {
		t.Errorf("FetchContacts: %v %+v req=%q body=%q key=%q", err, cs, gotC, bodyC, keyC)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
	}))
	defer bad.Close()
	if _, err := NewEvolution(bad.URL, "x", "TEST").FetchGroups(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("401 harus jadi error yang menyebut 401: %v", err)
	}
	if _, err := NewEvolution("", "", "").FetchContacts(context.Background()); err == nil {
		t.Error("belum dikonfigurasi harus error")
	}
}

func TestFetchMessagesPaginationAndSince(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-48 * time.Hour)
	var pagesHit []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/findMessages/WA" {
			t.Fatalf("path salah: %s", r.URL.Path)
		}
		var req struct {
			Page int `json:"page"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		pagesHit = append(pagesHit, req.Page)
		switch req.Page {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": map[string]any{
					"total": 3, "pages": 2, "currentPage": 1,
					"records": []any{
						map[string]any{
							"key":              map[string]any{"id": "M2", "fromMe": false, "remoteJid": "257@lid", "remoteJidAlt": "62812@s.whatsapp.net"},
							"pushName":         "Dedy",
							"messageType":      "conversation",
							"message":          map[string]any{"conversation": "tes baru"},
							"messageTimestamp": now.Unix(),
						},
					},
				},
			})
		case 2:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"messages": map[string]any{
					"total": 3, "pages": 2, "currentPage": 2,
					"records": []any{
						map[string]any{
							"key":              map[string]any{"id": "M1", "fromMe": false, "remoteJid": "62812@s.whatsapp.net"},
							"pushName":         "Dedy",
							"messageType":      "conversation",
							"message":          map[string]any{"conversation": "terlalu lama"},
							"messageTimestamp": old.Unix(),
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	msgs, err := NewEvolution(srv.URL, "k", "WA").FetchMessages(context.Background(), now.Add(-time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].WAMessageID != "M2" || msgs[0].ChatJID != "62812@s.whatsapp.net" || msgs[0].Body != "tes baru" {
		t.Fatalf("hasil FetchMessages salah: %+v", msgs)
	}
	if len(pagesHit) != 2 {
		t.Errorf("pagesHit = %v, want [1 2]", pagesHit)
	}
}

func TestParseMessagesUpdateAndFindMessagesStatus(t *testing.T) {
	ev := parseOne(t, `{
		"event": "MESSAGES_UPDATE",
		"instance": "WA",
		"data": [
			{"keyId": "M1", "remoteJid": "111@lid", "remoteJidAlt": "62812@s.whatsapp.net", "fromMe": true, "status": "READ"},
			{"key": {"id": "M2", "remoteJid": "62813@s.whatsapp.net", "fromMe": true}, "update": {"status": 3}}
		]
	}`)
	if ev.Name != "messages.update" || len(ev.Updates) != 2 {
		t.Fatalf("updates salah: %+v", ev)
	}
	if ev.Updates[0].ChatJID != "62812@s.whatsapp.net" || ev.Updates[0].WAMessageID != "M1" || ev.Updates[0].Status != 3 {
		t.Errorf("update 0 salah: %+v", ev.Updates[0])
	}
	if ev.Updates[1].WAMessageID != "M2" || ev.Updates[1].Status != 2 {
		t.Errorf("update 1 salah (Baileys 3=DELIVERY_ACK -> 2): %+v", ev.Updates[1])
	}
}

func TestParseChatsUpdateRead(t *testing.T) {
	ev := parseOne(t, `{
		"event": "CHATS_UPDATE",
		"instance": "WA",
		"data": [
			{"remoteJid": "111@lid", "remoteJidAlt": "62812@s.whatsapp.net", "unreadCount": 0},
			{"id": "120363@g.us", "update": {"unreadCount": 0}},
			{"id": "62813@s.whatsapp.net", "unreadCount": 2},
			{"id": "62814@s.whatsapp.net"},
			{"id": "62812@s.whatsapp.net", "unreadCount": 0}
		]
	}`)
	if ev.Name != "chats.update" || len(ev.ReadChats) != 2 {
		t.Fatalf("readChats = %+v, ingin 2 item unik", ev.ReadChats)
	}
	if ev.ReadChats[0] != "62812@s.whatsapp.net" || ev.ReadChats[1] != "120363@g.us" {
		t.Errorf("ReadChats = %v", ev.ReadChats)
	}
}

func TestMarkReadRequest(t *testing.T) {
	var path string
	var got struct {
		ReadMessages []struct {
			RemoteJID string `json:"remoteJid"`
			FromMe    bool   `json:"fromMe"`
			ID        string `json:"id"`
		} `json:"readMessages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	err := NewEvolution(srv.URL, "k", "WA").MarkRead(context.Background(), []MessageKey{
		{ChatJID: "6281@s.whatsapp.net", WAMessageID: "ID1", FromMe: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/chat/markMessageAsRead/WA" || len(got.ReadMessages) != 1 || got.ReadMessages[0].ID != "ID1" {
		t.Errorf("markRead salah: path=%s body=%+v", path, got)
	}
}

func TestPhoneFromJID(t *testing.T) {
	for jid, want := range map[string]string{
		"6281@s.whatsapp.net":    "6281",
		"6281:12@s.whatsapp.net": "6281",
		"777@lid":                "",
		"120363@g.us":            "",
	} {
		if got := PhoneFromJID(jid); got != want {
			t.Errorf("PhoneFromJID(%q)=%q ingin %q", jid, got, want)
		}
	}
}

func pbFieldBytes(num uint64, val []byte) []byte {
	var b bytes.Buffer
	var tmp [10]byte
	n := binary.PutUvarint(tmp[:], (num<<3)|2)
	b.Write(tmp[:n])
	n = binary.PutUvarint(tmp[:], uint64(len(val)))
	b.Write(tmp[:n])
	b.Write(val)
	return b.Bytes()
}

func TestSecretEncryptedAndProtocolEdits(t *testing.T) {
	// 1. Uji secretEncryptedMessage terenkripsi (format asli WhatsApp / Evolution)
	targetID := "ORIG_EDIT_1"
	lid := "84529284956387@lid"
	secret := bytes.Repeat([]byte{0x42}, 32)
	iv := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

	ctxInfo := pbFieldBytes(15, []byte("205656304914525@lid"))
	extMsg := append(pbFieldBytes(1, []byte("Halo @205656304914525 sudah diedit")), pbFieldBytes(17, ctxInfo)...)
	editedMsg := pbFieldBytes(6, extMsg)
	protoMsg := pbFieldBytes(14, editedMsg)
	plaintext := pbFieldBytes(12, protoMsg)

	var sign []byte
	sign = append(sign, targetID...)
	sign = append(sign, lid...)
	sign = append(sign, lid...)
	sign = append(sign, "Message Edit"...)
	sign = append(sign, 1)
	prk := hmacSHA256(make([]byte, 32), secret)
	decKey := hmacSHA256(prk, sign)
	blk, err := aes.NewCipher(decKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		t.Fatal(err)
	}
	cipherPayload := gcm.Seal(nil, iv, plaintext, nil)

	ev := parseOne(t, `{"event":"messages.upsert","data":[
		{"key":{"remoteJid":"120363@g.us","id":"EDIT_WA_1","participant":"84529284956387@lid","participantAlt":"62812@s.whatsapp.net"},
		 "messageType":"secretEncryptedMessage",
		 "message":{"secretEncryptedMessage":{
			"encIv":"`+base64.StdEncoding.EncodeToString(iv)+`",
			"encPayload":"`+base64.StdEncoding.EncodeToString(cipherPayload)+`",
			"secretEncType":2,
			"targetMessageKey":{"id":"ORIG_EDIT_1","remoteJid":"120363@g.us"}
		 }},
		 "messageTimestamp":1795754773},
		{"key":{"remoteJid":"120363@g.us","id":"EDIT_WA_2"},
		 "message":{"protocolMessage":{"type":14,"key":{"id":"ORIG_EDIT_2"},"editedMessage":{"extendedTextMessage":{"text":"revisi plain @2644","contextInfo":{"mentionedJid":["2644@lid"]}}}}},
		 "messageTimestamp":1795754780},
		{"key":{"remoteJid":"120363@g.us","id":"SKIP_SEC"},
		 "messageType":"secretEncryptedMessage",
		 "message":{"secretEncryptedMessage":{"secretEncType":1,"targetMessageKey":{"id":"EVT1"}}},
		 "messageTimestamp":1795754790}
	]}`)

	if len(ev.Messages) != 2 {
		t.Fatalf("dapat %d pesan (non-edit secretEncrypted harus di-skip), want 2", len(ev.Messages))
	}
	m0 := ev.Messages[0]
	if m0.Edit == nil || m0.Edit.TargetWAID != "ORIG_EDIT_1" || m0.Edit.HasBody {
		t.Fatalf("edit terenkripsi salah: %+v", m0.Edit)
	}

	// Uji ExtractTargetSecret dengan format byte-map JSON ala Postgres/Evolution
	secMap := make(map[string]byte, len(secret))
	for i, v := range secret {
		secMap[strconv.Itoa(i)] = v
	}
	targetRaw, _ := json.Marshal(map[string]any{
		"key": map[string]any{"participant": lid, "remoteJid": "120363@g.us"},
		"message": map[string]any{
			"messageContextInfo": map[string]any{"messageSecret": secMap},
		},
	})
	gotSec, targetJIDs := ExtractTargetSecret(targetRaw)
	body, mentions, err := DecryptSecretEdit(gotSec, targetJIDs, m0.Edit)
	if err != nil {
		t.Fatalf("DecryptSecretEdit gagal: %v", err)
	}
	if body != "Halo @205656304914525 sudah diedit" || len(mentions) != 1 || mentions[0] != "205656304914525@lid" {
		t.Errorf("hasil dekripsi salah: body=%q mentions=%v", body, mentions)
	}

	m1 := ev.Messages[1]
	if m1.Edit == nil || !m1.Edit.HasBody || m1.Edit.TargetWAID != "ORIG_EDIT_2" || m1.Edit.Body != "revisi plain @2644" ||
		len(m1.Edit.MentionedJIDs) != 1 || m1.Edit.MentionedJIDs[0] != "2644@lid" {
		t.Errorf("edit protocolMessage salah: %+v", m1.Edit)
	}
}

func TestParseDeletedMessages(t *testing.T) {
	evDel := parseOne(t, `{
		"event": "MESSAGES_DELETE",
		"instance": "WA",
		"data": [
			{"key": {"remoteJid": "111@lid", "remoteJidAlt": "62812@s.whatsapp.net", "id": "DEL_1"}},
			{"id": "DEL_2", "remoteJid": "120363@g.us"},
			{"message": {"protocolMessage": {"key": {"id": "DEL_3", "remoteJid": "62814@s.whatsapp.net"}, "type": "REVOKE"}}}
		]
	}`)
	if evDel.Name != "messages.delete" || len(evDel.Deletes) != 3 {
		t.Fatalf("deletes = %+v, ingin 3", evDel.Deletes)
	}
	if evDel.Deletes[0].ChatJID != "62812@s.whatsapp.net" || evDel.Deletes[0].TargetWAID != "DEL_1" {
		t.Errorf("delete 0 salah: %+v", evDel.Deletes[0])
	}
	if evDel.Deletes[1].ChatJID != "120363@g.us" || evDel.Deletes[1].TargetWAID != "DEL_2" {
		t.Errorf("delete 1 salah: %+v", evDel.Deletes[1])
	}
	if evDel.Deletes[2].ChatJID != "62814@s.whatsapp.net" || evDel.Deletes[2].TargetWAID != "DEL_3" {
		t.Errorf("delete 2 salah: %+v", evDel.Deletes[2])
	}

	evRevoke := parseOne(t, `{
		"event": "MESSAGES_UPSERT",
		"instance": "WA",
		"data": {
			"key": {"remoteJid": "62815@s.whatsapp.net", "id": "PROTO_1", "fromMe": false},
			"message": {"protocolMessage": {"type": 0, "key": {"id": "ORIG_DEL_1", "remoteJid": "62815@s.whatsapp.net"}}},
			"messageTimestamp": 1795754800
		}
	}`)
	if len(evRevoke.Messages) != 1 || evRevoke.Messages[0].DeleteTargetWAID != "ORIG_DEL_1" {
		t.Fatalf("upsert revoke salah: %+v", evRevoke.Messages)
	}
}

func TestReactionAndSendActions(t *testing.T) {
	ev := parseOne(t, `{
		"event": "MESSAGES_UPSERT",
		"instance": "WA",
		"data": [
			{
				"key": {"remoteJid": "120363@g.us", "id": "RX_EVT_1", "fromMe": false, "participant": "6282@s.whatsapp.net"},
				"message": {"reactionMessage": {"key": {"remoteJid": "120363@g.us", "id": "TARGET_1", "fromMe": true}, "text": "👍"}},
				"messageTimestamp": 1795754900
			},
			{
				"key": {"remoteJid": "120363@g.us", "id": "RX_EVT_2", "fromMe": true},
				"message": {"reactionMessage": {"key": {"remoteJid": "120363@g.us", "id": "TARGET_1", "fromMe": false}, "text": ""}},
				"messageTimestamp": 1795754905
			}
		]
	}`)
	if len(ev.Messages) != 2 {
		t.Fatalf("harus 2 pesan reaksi, dapat %d", len(ev.Messages))
	}
	rx0 := ev.Messages[0].Reaction
	if rx0 == nil || rx0.TargetWAID != "TARGET_1" || rx0.Emoji != "👍" || rx0.SenderJID != "6282@s.whatsapp.net" || rx0.FromMe {
		t.Fatalf("reaksi 0 salah: %+v", rx0)
	}
	rx1 := ev.Messages[1].Reaction
	if rx1 == nil || rx1.TargetWAID != "TARGET_1" || rx1.Emoji != "" || rx1.SenderJID != "me" || !rx1.FromMe {
		t.Fatalf("reaksi 1 (hapus) salah: %+v", rx1)
	}

	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/message/sendText/WA":
			if body["quoted"] == nil || body["mentioned"] == nil {
				t.Errorf("sendText harus kirim quoted & mentioned: %+v", body)
			}
			_, _ = w.Write([]byte(`{"key":{"id":"SENT_99"}}`))
		case "/message/sendReaction/WA":
			if body["reaction"] != "👍" {
				t.Errorf("reaction salah: %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		case "/chat/updateMessage/WA":
			if body["text"] != "teks revisi" {
				t.Errorf("text edit salah: %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		case "/chat/deleteMessageForEveryone/WA":
			if body["id"] != "MSG_1" {
				t.Errorf("delete id salah: %+v", body)
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("endpoint tak terduga: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	gw := NewEvolution(srv.URL, "kunci", "WA")
	ctx := context.Background()
	key := MessageKey{ChatJID: "120363@g.us", WAMessageID: "MSG_1", FromMe: true}
	id, err := gw.SendText(ctx, "120363@g.us", "halo @6282", SendOptions{
		Quoted:     &key,
		QuotedText: "pesan lama",
		Mentioned:  []string{"6282@s.whatsapp.net"},
	})
	if err != nil || id != "SENT_99" {
		t.Fatalf("SendText dengan opts gagal: id=%q err=%v", id, err)
	}
	if err := gw.SendReaction(ctx, key, "👍"); err != nil {
		t.Fatalf("SendReaction gagal: %v", err)
	}
	if err := gw.EditMessage(ctx, key, "teks revisi"); err != nil {
		t.Fatalf("EditMessage gagal: %v", err)
	}
	if err := gw.DeleteMessage(ctx, key, ""); err != nil {
		t.Fatalf("DeleteMessage gagal: %v", err)
	}
	if len(calls) != 4 {
		t.Fatalf("jumlah panggilan gateway salah: %v", calls)
	}
}

func TestInteractiveMessages(t *testing.T) {
	gw := NewEvolution("http://localhost", "KEY", "WA")
	raw := []byte(`{
		"event": "messages.upsert",
		"data": {
			"key": {"id": "INT_1", "remoteJid": "628123@s.whatsapp.net", "fromMe": false},
			"messageType": "interactiveMessage",
			"message": {
				"interactiveMessage": {
					"header": {"title": "Promo Spesial"},
					"body": {"text": "Dapatkan diskon 50%"},
					"footer": {"text": "S&K berlaku"},
					"nativeFlowMessage": {
						"buttons": [
							{"name": "cta_url", "buttonParamsJson": "{\"display_text\":\"Buka Link\"}"}
						]
					}
				}
			},
			"messageTimestamp": 1700000000
		}
	}`)
	ev, err := gw.ParseWebhook(raw)
	if err != nil {
		t.Fatalf("ParseWebhook gagal: %v", err)
	}
	if len(ev.Messages) != 1 {
		t.Fatalf("harus 1 pesan, dapat %d", len(ev.Messages))
	}
	m := ev.Messages[0]
	if m.Type != "interactive" {
		t.Errorf("type harus interactive, dapat %q", m.Type)
	}
	if !strings.Contains(m.Body, "Promo Spesial") || !strings.Contains(m.Body, "Dapatkan diskon 50%") || !strings.Contains(m.Body, "Buka Link") {
		t.Errorf("body tidak memuat konten interaktif: %q", m.Body)
	}
}

func TestFetchChats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method %s, ingin POST", r.Method)
		}
		if r.URL.Path != "/chat/findChats/inst1" {
			t.Errorf("path %s, ingin /chat/findChats/inst1", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": null,
				"unreadCount": 0,
				"lastMessage": {
					"key": {
						"remoteJid": "257646514942081:1@lid",
						"senderPn": "6281268101787:2@s.whatsapp.net"
					},
					"status": "READ"
				}
			},
			{
				"id": null,
				"unreadCount": 3,
				"lastMessage": {
					"key": {
						"remoteJid": "120363230011206663@g.us",
						"senderPn": "6289999999@s.whatsapp.net"
					}
				}
			}
		]`))
	}))
	defer srv.Close()

	ev := NewEvolution(srv.URL, "kunci", "inst1")
	chats, err := ev.FetchChats(context.Background())
	if err != nil {
		t.Fatalf("FetchChats gagal: %v", err)
	}
	if len(chats) != 2 {
		t.Fatalf("panjang chats = %d, ingin 2", len(chats))
	}
	if chats[0].JID != "6281268101787@s.whatsapp.net" || chats[0].UnreadCount != 0 {
		t.Errorf("chats[0] = %+v, ingin 6281268101787@s.whatsapp.net unread 0", chats[0])
	}
	if chats[1].JID != "120363230011206663@g.us" || chats[1].UnreadCount != 3 {
		t.Errorf("chats[1] = %+v, ingin 120363230011206663@g.us unread 3", chats[1])
	}
}

func TestMessagesUpdateReadSetsReadChats(t *testing.T) {
	gw := NewEvolution("http://localhost:8080", "k", "inst1")
	raw := []byte(`{
		"event": "messages.update",
		"instance": "inst1",
		"data": {
			"keyId": "AC3A6DC0998117D0E00B4A310CFE42EB",
			"remoteJid": "257646514942081@lid",
			"fromMe": false,
			"status": "READ"
		}
	}`)
	ev, err := gw.ParseWebhook(raw)
	if err != nil {
		t.Fatalf("ParseWebhook gagal: %v", err)
	}
	if len(ev.Updates) != 1 {
		t.Fatalf("Updates = %d, ingin 1", len(ev.Updates))
	}
	if len(ev.ReadChats) != 1 || ev.ReadChats[0] != "257646514942081@lid" {
		t.Errorf("ReadChats = %v, ingin [257646514942081@lid]", ev.ReadChats)
	}
}

// Payload nyata findChats Evolution v2.3.0: "id" null, JID di lastMessage.key, unreadCount selalu 0,
// dan status pesan terakhir menjadi READ setelah chat dibuka di HP.
func TestFetchChatsLastMessageStatus(t *testing.T) {
	body := `[
	  {"id":null,"unreadCount":0,"lastMessage":{"key":{"id":"3B6DC6E2C38D352B7E0B","fromMe":false,"remoteJid":"120363430680068980@g.us","participant":"257646514942081@lid"},"status":"READ"}},
	  {"id":null,"unreadCount":0,"lastMessage":{"key":{"id":"3B94235672AC4FD1BA19","fromMe":false,"senderPn":"6281268101787@s.whatsapp.net","remoteJid":"257646514942081@lid"},"status":"DELIVERY_ACK"}},
	  {"id":null,"unreadCount":0,"lastMessage":{"key":{"id":"3EB065DC9A8CC52E937913","fromMe":true,"remoteJid":"267718683037776@lid"},"status":"SERVER_ACK"}}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/findChats/inst" || r.Method != http.MethodPost {
			t.Errorf("request tak terduga: %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	e := NewEvolution(srv.URL, "key", "inst")
	chats, err := e.FetchChats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 {
		t.Fatalf("len = %d, ingin 3: %+v", len(chats), chats)
	}
	g := chats[0]
	if g.JID != "120363430680068980@g.us" || g.LastMessageID != "3B6DC6E2C38D352B7E0B" || g.LastFromMe || g.LastStatus != 3 {
		t.Errorf("grup = %+v", g)
	}
	p := chats[1]
	if p.JID != "6281268101787@s.whatsapp.net" || p.LastMessageID != "3B94235672AC4FD1BA19" || p.LastStatus != 2 {
		t.Errorf("personal = %+v", p)
	}
	o := chats[2]
	if !o.LastFromMe || o.LastStatus != 1 {
		t.Errorf("keluar = %+v", o)
	}
	for _, c := range chats {
		if c.UnreadCount != 0 {
			t.Errorf("UnreadCount = %d, ingin 0", c.UnreadCount)
		}
	}
}

// Payload nyata: grup @lid, pesan dikirim dari HP akun PERSONAL tapi Evolution memberi fromMe=false.
const selfGroupPayload = `{
	"event": "messages.upsert", "instance": "%s", "sender": "%s",
	"data": {
		"key": {"remoteJid": "120363430680068980@g.us", "fromMe": false, "id": "3BE67EAD056B143A2FEE", "participant": "257646514942081@lid"},
		"pushName": "Dedy K.", "status": "DELIVERY_ACK",
		"message": {"conversation": "test wati2"}, "messageType": "conversation", "messageTimestamp": 1796029379
	}}`

func TestGroupSelfMessageFromMeFalseBecomesOutgoing(t *testing.T) {
	ev := NewEvolution("", "", "")
	ev.SetSelfJIDs([]string{"257646514942081:5@lid"})
	got, err := ev.ParseWebhook([]byte(fmt.Sprintf(selfGroupPayload, "PERSONAL", "6281268101787@s.whatsapp.net")))
	if err != nil || len(got.Messages) != 1 {
		t.Fatalf("err=%v ev=%+v", err, got)
	}
	m := got.Messages[0]
	if !m.FromMe || m.SenderJID != "" || m.SenderName != "" {
		t.Errorf("harus pesan keluar tanpa pengirim: %+v", m)
	}
}

func TestGroupOtherAccountMessageStaysIncoming(t *testing.T) {
	// instance bisnis: peserta (LID akun personal) bukan akun sendiri -> tetap masuk
	ev := NewEvolution("", "", "")
	ev.SetSelfJIDs([]string{"148168167670005@lid"})
	got, err := ev.ParseWebhook([]byte(fmt.Sprintf(selfGroupPayload, "bussiness", "62817722779@s.whatsapp.net")))
	if err != nil || len(got.Messages) != 1 {
		t.Fatalf("err=%v ev=%+v", err, got)
	}
	m := got.Messages[0]
	if m.FromMe || m.SenderJID != "257646514942081@lid" || m.SenderName != "Dedy K." {
		t.Errorf("harus tetap pesan masuk: %+v", m)
	}
}

func TestGroupSelfMatchesOwnerPNFromEnvelope(t *testing.T) {
	payload := strings.Replace(fmt.Sprintf(selfGroupPayload, "PERSONAL", "6281268101787@s.whatsapp.net"),
		`"participant": "257646514942081@lid"`,
		`"participant": "257646514942081@lid", "participantPn": "6281268101787@s.whatsapp.net"`, 1)
	got, err := NewEvolution("", "", "").ParseWebhook([]byte(payload))
	if err != nil || len(got.Messages) != 1 || !got.Messages[0].FromMe {
		t.Fatalf("nomor pemilik dari envelope harus dikenali: err=%v %+v", err, got)
	}
}
