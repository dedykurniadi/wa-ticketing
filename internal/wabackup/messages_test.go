package wabackup

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestConvert(t *testing.T) {
	cases := []struct {
		name string
		in   Row
		skip bool
		chk  func(Msg) bool
	}{
		{"personal masuk", Row{ChatJID: "6281@s.whatsapp.net", KeyID: "A1", TimestampMS: 1767225600000, MessageType: 0, Body: "hi"},
			false, func(m Msg) bool {
				return m.ChatType == "personal" && m.SenderJID == "6281@s.whatsapp.net" && !m.FromMe && m.Type == "text" && m.SentAt.Unix() == 1767225600
			}},
		{"personal keluar", Row{ChatJID: "6281@s.whatsapp.net", KeyID: "A2", FromMe: true, TimestampMS: 1, MessageType: 0},
			false, func(m Msg) bool { return m.FromMe && m.SenderJID == "" }},
		{"grup", Row{ChatJID: "12@g.us", ChatSubject: " NOC ", KeyID: "B1", SenderJID: "6282@s.whatsapp.net", TimestampMS: 5, MessageType: 1, Body: "foto"},
			false, func(m Msg) bool {
				return m.ChatType == "group" && m.ChatName == "NOC" && m.SenderJID == "6282@s.whatsapp.net" && m.Type == "image"
			}},
		{"gif jadi video", Row{ChatJID: "12@g.us", KeyID: "B2", TimestampMS: 5, MessageType: 13}, false, func(m Msg) bool { return m.Type == "video" }},
		{"status", Row{ChatJID: "status@broadcast", KeyID: "C", TimestampMS: 5}, true, nil},
		{"lid", Row{ChatJID: "9@lid", KeyID: "C", TimestampMS: 5}, true, nil},
		{"sistem", Row{ChatJID: "12@g.us", KeyID: "C", TimestampMS: 5, MessageType: 7}, true, nil},
		{"dihapus", Row{ChatJID: "12@g.us", KeyID: "C", TimestampMS: 5, MessageType: 15}, true, nil},
		{"tanpa id", Row{ChatJID: "12@g.us", TimestampMS: 5}, true, nil},
		{"tanpa waktu", Row{ChatJID: "12@g.us", KeyID: "C"}, true, nil},
	}
	for _, c := range cases {
		m, skip := Convert(c.in)
		if (skip != "") != c.skip {
			t.Errorf("%s: skip=%q", c.name, skip)
			continue
		}
		if !c.skip && !c.chk(m) {
			t.Errorf("%s: hasil salah %+v", c.name, m)
		}
	}
}

func TestReadResolvesLIDAndMediaCaption(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stmts := []string{
		`CREATE TABLE jid(_id INTEGER PRIMARY KEY, raw_string TEXT)`,
		`CREATE TABLE jid_map(lid_row_id INTEGER PRIMARY KEY, jid_row_id INTEGER)`,
		`CREATE TABLE lid_display_name(lid_row_id INTEGER PRIMARY KEY, display_name TEXT)`,
		`CREATE TABLE chat(_id INTEGER PRIMARY KEY, jid_row_id INTEGER, subject TEXT)`,
		`CREATE TABLE message(_id INTEGER PRIMARY KEY, chat_row_id INTEGER, from_me INTEGER, key_id TEXT, sender_jid_row_id INTEGER, timestamp INTEGER, message_type INTEGER, status INTEGER, text_data TEXT)`,
		`CREATE TABLE message_media(message_row_id INTEGER PRIMARY KEY, media_caption TEXT, file_path TEXT, mime_type TEXT, media_name TEXT)`,
		`CREATE TABLE receipt_user(message_row_id INTEGER, receipt_timestamp INTEGER, read_timestamp INTEGER, played_timestamp INTEGER)`,

		`INSERT INTO jid VALUES (1, '111@lid'), (2, '628123@s.whatsapp.net'), (3, '120363@g.us'), (4, '999@lid')`,
		`INSERT INTO jid_map VALUES (1, 2)`,
		`INSERT INTO lid_display_name VALUES (1, 'Pak Budi')`,
		`INSERT INTO chat VALUES (10, 1, NULL), (11, 3, 'Grup NOC'), (12, 4, NULL)`,
		`INSERT INTO message VALUES
			(100, 10, 0, 'K1', NULL, 1767225600000, 0, 0, 'halo dari lid'),
			(101, 11, 0, 'K2', 1, 1767225601000, 1, 0, ''),
			(102, 12, 0, 'K3', NULL, 1767225602000, 0, 0, 'tanpa mapping'),
			(103, 10, 1, 'K4', NULL, 1767225603000, 0, 13, 'balasan dibaca'),
			(104, 10, 1, 'K5', NULL, 1767225604000, 0, 5, 'balasan terkirim')`,
		`INSERT INTO message_media VALUES (101, 'foto modem', 'Media/WhatsApp Business Images/IMG-1.jpg', 'image/jpeg', 'IMG-1.jpg')`,
		`INSERT INTO receipt_user VALUES (103, 1767225604, 1767225605, 0)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}

	var got []Msg
	st, err := Read(context.Background(), db, Options{}, func(m Msg) error {
		got = append(got, m)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if st.Read != 5 || st.MappedLID != 3 || st.Skipped["chat berbasis LID (nomor tidak diketahui)"] != 1 {
		t.Fatalf("stats salah: %+v", st)
	}
	if len(got) != 4 {
		t.Fatalf("dapat %d pesan, want 4", len(got))
	}
	if got[0].ChatJID != "628123@s.whatsapp.net" || got[0].ChatName != "Pak Budi" || got[0].SenderJID != "628123@s.whatsapp.net" {
		t.Errorf("pesan 0 salah: %+v", got[0])
	}
	if got[1].ChatJID != "120363@g.us" || got[1].SenderJID != "628123@s.whatsapp.net" || got[1].SenderName != "Pak Budi" ||
		got[1].Body != "foto modem" || got[1].MediaPath != "Media/WhatsApp Business Images/IMG-1.jpg" ||
		got[1].MediaMime != "image/jpeg" || got[1].MediaName != "IMG-1.jpg" {
		t.Errorf("pesan 1 salah: %+v", got[1])
	}
	if got[2].WAID != "K4" || got[2].WAStatus != 3 {
		t.Errorf("pesan keluar dibaca seharusnya wa_status=3, dapat: %+v", got[2])
	}
	if got[3].WAID != "K5" || got[3].WAStatus != 2 {
		t.Errorf("pesan keluar delivered seharusnya wa_status=2, dapat: %+v", got[3])
	}
}

func TestReadAliasesAndMentions(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	stmts := []string{
		`CREATE TABLE jid(_id INTEGER PRIMARY KEY, raw_string TEXT)`,
		`CREATE TABLE jid_map(lid_row_id INTEGER PRIMARY KEY, jid_row_id INTEGER)`,
		`CREATE TABLE lid_display_name(lid_row_id INTEGER PRIMARY KEY, display_name TEXT)`,
		`CREATE TABLE chat(_id INTEGER PRIMARY KEY, jid_row_id INTEGER, subject TEXT)`,
		`CREATE TABLE message(_id INTEGER PRIMARY KEY, chat_row_id INTEGER, from_me INTEGER, key_id TEXT, sender_jid_row_id INTEGER, timestamp INTEGER, message_type INTEGER, status INTEGER, text_data TEXT)`,
		`CREATE TABLE message_mentions(message_row_id INTEGER, jid_row_id INTEGER)`,
		`INSERT INTO jid VALUES (1, '264471301853207@lid'), (2, '6282113653386@s.whatsapp.net'), (3, '120363@g.us'), (4, '555@lid')`,
		`INSERT INTO jid_map VALUES (1, 2)`,
		`INSERT INTO lid_display_name VALUES (1, 'Andi NOC'), (4, 'Tamu')`,
		`INSERT INTO chat VALUES (10, 3, 'Grup NOC')`,
		`INSERT INTO message VALUES (100, 10, 0, 'M1', 1, 1767225600000, 0, 0, 'halo @264471301853207 dan @555')`,
		`INSERT INTO message_mentions VALUES (100, 1), (100, 4)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}

	aliases, err := ReadAliases(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliases) != 2 {
		t.Fatalf("dapat %d alias, want 2: %+v", len(aliases), aliases)
	}
	if aliases[0].LID != "264471301853207@lid" || aliases[0].Phone != "6282113653386@s.whatsapp.net" || aliases[0].DisplayName != "Andi NOC" {
		t.Errorf("alias 0 salah: %+v", aliases[0])
	}
	if aliases[1].LID != "555@lid" || aliases[1].Phone != "" || aliases[1].DisplayName != "Tamu" {
		t.Errorf("alias 1 salah: %+v", aliases[1])
	}

	var got []Msg
	if _, err := Read(context.Background(), db, Options{}, func(m Msg) error {
		got = append(got, m)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].MentionedJIDs) != 2 {
		t.Fatalf("mention tidak terbaca: %+v", got)
	}
}
