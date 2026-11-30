package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Evolution adalah implementasi Gateway untuk Evolution API v2.
type Evolution struct {
	baseURL  string
	apiKey   string
	instance string
	client   *http.Client
	slow     *http.Client // untuk respons besar (daftar grup/kontak)
	selfIDs  map[string]bool // identitas akun sendiri (nomor/LID) dari SELF_JIDS
}

var _ Gateway = (*Evolution)(nil)

func NewEvolution(baseURL, apiKey, instance string) *Evolution {
	return &Evolution{
		baseURL:  strings.TrimRight(baseURL, "/"),
		apiKey:   apiKey,
		instance: instance,
		client:   &http.Client{Timeout: 15 * time.Second},
		slow:     &http.Client{Timeout: 120 * time.Second},
	}
}

// SetSelfJIDs mengisi identitas akun sendiri (mis. LID) yang tidak ada di webhook.
// Nomor telepon pemilik instance dibaca otomatis dari field "sender" webhook.
func (e *Evolution) SetSelfJIDs(jids []string) {
	e.selfIDs = map[string]bool{}
	for _, j := range jids {
		if k := selfKey(j); k != "" {
			e.selfIDs[k] = true
		}
	}
}

// selfKey menormalkan JID: buang sufiks device (":12") dan spasi.
func selfKey(jid string) string {
	jid = strings.TrimSpace(jid)
	user, server, ok := strings.Cut(jid, "@")
	if !ok || user == "" {
		return ""
	}
	user, _, _ = strings.Cut(user, ":")
	return user + "@" + server
}

// ---- Parsing webhook ----

type envelope struct {
	Event    string          `json:"event"`
	Instance string          `json:"instance"`
	Sender   string          `json:"sender"` // nomor pemilik instance
	Data     json.RawMessage `json:"data"`
}

type upsertData struct {
	Key struct {
		RemoteJID      string `json:"remoteJid"`
		RemoteJIDAlt   string `json:"remoteJidAlt"`
		SenderPN       string `json:"senderPn"`
		FromMe         bool   `json:"fromMe"`
		ID             string `json:"id"`
		Participant    string `json:"participant"`
		ParticipantAlt string `json:"participantAlt"`
		ParticipantPN  string `json:"participantPn"`
	} `json:"key"`
	PushName         string                     `json:"pushName"`
	Message          map[string]json.RawMessage `json:"message"`
	MessageType      string                     `json:"messageType"`
	MessageTimestamp flexInt                    `json:"messageTimestamp"`
	ContextInfo      rawContextInfo             `json:"contextInfo"`
	Status           json.RawMessage            `json:"status"`
	MessageUpdate    []struct {
		Status json.RawMessage `json:"status"`
	} `json:"MessageUpdate"`
}

type rawContextInfo struct {
	StanzaID      string                     `json:"stanzaId"`
	Participant   string                     `json:"participant"`
	MentionedJID  []string                   `json:"mentionedJid"`
	QuotedMessage map[string]json.RawMessage `json:"quotedMessage"`
}

// flexInt menerima angka, string angka, atau objek Long {"low","high"}.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*f = flexInt(n)
		return nil
	}
	if fl, err := strconv.ParseFloat(s, 64); err == nil {
		*f = flexInt(fl)
		return nil
	}
	var l struct {
		Low  int64 `json:"low"`
		High int64 `json:"high"`
	}
	if err := json.Unmarshal(b, &l); err == nil {
		*f = flexInt(l.High<<32 | int64(uint32(l.Low)))
		return nil
	}
	return fmt.Errorf("messageTimestamp tidak valid: %s", b)
}

func normalizeEvent(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "_", "."))
}

func (e *Evolution) ParseWebhook(body []byte) (*Event, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("webhook bukan JSON valid: %w", err)
	}
	ev := &Event{Name: normalizeEvent(env.Event), Instance: env.Instance}

	// messages.upsert: pesan masuk dan pesan yang dikirim dari HP.
	// send.message: pesan yang dikirim lewat API.
	// messages.update: perubahan status kirim/terima/dibaca (centang 1/2/biru).
	switch ev.Name {
	case "messages.upsert", "send.message":
		items, err := splitData(env.Data)
		if err != nil {
			return nil, err
		}
		for _, raw := range items {
			msg, ok, err := parseUpsert(raw, e.isSelf(env.Sender))
			if err != nil {
				return nil, err
			}
			if ok {
				ev.Messages = append(ev.Messages, msg)
			}
		}
	case "messages.update":
		items, err := splitData(env.Data)
		if err != nil {
			return nil, err
		}
		for _, raw := range items {
			if u, ok := parseStatusUpdate(raw); ok {
				ev.Updates = append(ev.Updates, u)
				if !u.FromMe && u.Status >= 3 && u.ChatJID != "" {
					ev.ReadChats = append(ev.ReadChats, u.ChatJID)
				}
			} else if del, ok := parseDeleteFromUpdate(raw); ok {
				ev.Deletes = append(ev.Deletes, del)
			}
		}
	case "messages.delete":
		items, err := splitData(env.Data)
		if err != nil {
			return nil, err
		}
		for _, raw := range items {
			if del, ok := parseDeleteEvent(raw); ok {
				ev.Deletes = append(ev.Deletes, del)
			}
		}
	case "chats.update":
		items, err := splitData(env.Data)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]struct{}, len(items))
		for _, raw := range items {
			if jid, ok := parseChatReadUpdate(raw); ok {
				if _, dup := seen[jid]; !dup {
					seen[jid] = struct{}{}
					ev.ReadChats = append(ev.ReadChats, jid)
				}
			}
		}
	}
	return ev, nil
}

func parseWAStatus(raw json.RawMessage) int {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		switch strings.ToUpper(strings.TrimSpace(s)) {
		case "SERVER_ACK", "SENT":
			return 1
		case "DELIVERY_ACK", "DELIVERED":
			return 2
		case "READ":
			return 3
		case "PLAYED":
			return 4
		}
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return baileysStatusToLevel(n)
		}
		return 0
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return baileysStatusToLevel(n)
	}
	return 0
}

func baileysStatusToLevel(n int) int {
	switch n {
	case 2:
		return 1 // SERVER_ACK
	case 3:
		return 2 // DELIVERY_ACK
	case 4:
		return 3 // READ
	case 5:
		return 4 // PLAYED
	default:
		return 0
	}
}

type updatePayload struct {
	KeyID        string          `json:"keyId"`
	RemoteJID    string          `json:"remoteJid"`
	RemoteJIDAlt string          `json:"remoteJidAlt"`
	FromMe       bool            `json:"fromMe"`
	Status       json.RawMessage `json:"status"`
	Key          struct {
		ID           string `json:"id"`
		RemoteJID    string `json:"remoteJid"`
		RemoteJIDAlt string `json:"remoteJidAlt"`
		FromMe       bool   `json:"fromMe"`
	} `json:"key"`
	Update struct {
		Status json.RawMessage `json:"status"`
	} `json:"update"`
}

func parseStatusUpdate(raw json.RawMessage) (MessageStatusUpdate, bool) {
	var d updatePayload
	if err := json.Unmarshal(raw, &d); err != nil {
		return MessageStatusUpdate{}, false
	}
	id := d.Key.ID
	if id == "" {
		id = d.KeyID
	}
	jid := preferPhoneJID(d.Key.RemoteJID, d.Key.RemoteJIDAlt)
	if jid == "" {
		jid = preferPhoneJID(d.RemoteJID, d.RemoteJIDAlt)
	}
	jid = CleanJID(jid)
	fromMe := d.Key.FromMe || d.FromMe
	st := parseWAStatus(d.Status)
	if up := parseWAStatus(d.Update.Status); up > st {
		st = up
	}
	if id == "" || jid == "" || st == 0 {
		return MessageStatusUpdate{}, false
	}
	if _, ok := classifyJID(jid); !ok {
		return MessageStatusUpdate{}, false
	}
	return MessageStatusUpdate{
		ChatJID:     jid,
		WAMessageID: id,
		FromMe:      fromMe,
		Status:      st,
	}, true
}

type deletePayload struct {
	ID               string                     `json:"id"`
	RemoteJID        string                     `json:"remoteJid"`
	RemoteJIDAlt     string                     `json:"remoteJidAlt"`
	SenderPN         string                     `json:"senderPn"`
	MessageTimestamp flexInt                    `json:"messageTimestamp"`
	Key              struct {
		ID           string `json:"id"`
		RemoteJID    string `json:"remoteJid"`
		RemoteJIDAlt string `json:"remoteJidAlt"`
		SenderPN     string `json:"senderPn"`
	} `json:"key"`
	Message map[string]json.RawMessage `json:"message"`
}

func parseDeleteEvent(raw json.RawMessage) (MessageDelete, bool) {
	var d deletePayload
	if err := json.Unmarshal(raw, &d); err != nil {
		return MessageDelete{}, false
	}
	var protoKeyID, protoRemoteJID string
	if len(d.Message) > 0 {
		if rawProto, ok := unwrap(d.Message)["protocolMessage"]; ok {
			var pm rawProtocolMessage
			if json.Unmarshal(rawProto, &pm) == nil {
				protoKeyID = pm.Key.ID
				protoRemoteJID = pm.Key.RemoteJID
			}
		}
	}
	targetID := protoKeyID
	if targetID == "" {
		targetID = d.Key.ID
	}
	if targetID == "" {
		targetID = d.ID
	}
	if targetID == "" {
		return MessageDelete{}, false
	}
	jid := preferPhoneJID(d.Key.RemoteJID, d.Key.RemoteJIDAlt)
	if jid == "" || strings.HasSuffix(jid, "@lid") {
		if phone := preferPhoneJID(jid, d.Key.SenderPN); phone != "" {
			jid = phone
		}
	}
	if jid == "" {
		jid = preferPhoneJID(d.RemoteJID, d.RemoteJIDAlt)
	}
	if jid == "" || strings.HasSuffix(jid, "@lid") {
		if phone := preferPhoneJID(jid, d.SenderPN); phone != "" {
			jid = phone
		}
	}
	if jid == "" {
		jid = protoRemoteJID
	}
	jid = CleanJID(jid)
	if jid != "" {
		if _, ok := classifyJID(jid); !ok {
			return MessageDelete{}, false
		}
	}
	return MessageDelete{
		ChatJID:    jid,
		TargetWAID: targetID,
		DeletedAt:  toTime(int64(d.MessageTimestamp)),
	}, true
}

type updateDeletePayload struct {
	Key struct {
		ID           string `json:"id"`
		RemoteJID    string `json:"remoteJid"`
		RemoteJIDAlt string `json:"remoteJidAlt"`
		SenderPN     string `json:"senderPn"`
	} `json:"key"`
	Update struct {
		MessageStubType flexInt                    `json:"messageStubType"`
		Status          string                     `json:"status"`
		Message         map[string]json.RawMessage `json:"message"`
		Key             struct {
			ID        string `json:"id"`
			RemoteJID string `json:"remoteJid"`
			SenderPN  string `json:"senderPn"`
		} `json:"key"`
	} `json:"update"`
}

func parseDeleteFromUpdate(raw json.RawMessage) (MessageDelete, bool) {
	var d updateDeletePayload
	if err := json.Unmarshal(raw, &d); err != nil {
		return MessageDelete{}, false
	}
	// WAMessageStubType.REVOKE = 1
	isRevoke := int64(d.Update.MessageStubType) == 1 || strings.EqualFold(d.Update.Status, "DELETED")
	if !isRevoke {
		var rawCheck struct {
			Update map[string]json.RawMessage `json:"update"`
		}
		if json.Unmarshal(raw, &rawCheck) == nil && rawCheck.Update != nil {
			if mRaw, ok := rawCheck.Update["message"]; ok && string(mRaw) == "null" {
				if _, hasStatus := rawCheck.Update["status"]; !hasStatus {
					isRevoke = true
				}
			}
		}
	}
	if !isRevoke {
		return MessageDelete{}, false
	}
	targetID := d.Key.ID
	if targetID == "" {
		targetID = d.Update.Key.ID
	}
	if targetID == "" {
		return MessageDelete{}, false
	}
	jid := preferPhoneJID(d.Key.RemoteJID, d.Key.SenderPN)
	if jid == "" {
		jid = preferPhoneJID(d.Key.RemoteJID, d.Key.RemoteJIDAlt)
	}
	if jid == "" {
		jid = preferPhoneJID(d.Update.Key.RemoteJID, d.Update.Key.SenderPN)
	}
	jid = CleanJID(jid)
	return MessageDelete{
		ChatJID:    jid,
		TargetWAID: targetID,
		DeletedAt:  time.Now().UTC(),
	}, true
}

type chatUpdatePayload struct {
	ID           string `json:"id"`
	RemoteJID    string `json:"remoteJid"`
	RemoteJIDAlt string `json:"remoteJidAlt"`
	UnreadCount  *int   `json:"unreadCount"`
	UnreadMsgs   *int   `json:"unreadMessages"`
	Key          struct {
		ID        string `json:"id"`
		RemoteJID string `json:"remoteJid"`
	} `json:"key"`
	Update struct {
		UnreadCount *int `json:"unreadCount"`
		UnreadMsgs  *int `json:"unreadMessages"`
	} `json:"update"`
}

// parseChatReadUpdate mengekstrak JID chat jika unreadCount bernilai <= 0 (terbaca).
func parseChatReadUpdate(raw json.RawMessage) (string, bool) {
	var d chatUpdatePayload
	if err := json.Unmarshal(raw, &d); err != nil {
		return "", false
	}
	unread := d.UnreadCount
	if unread == nil {
		unread = d.Update.UnreadCount
	}
	if unread == nil {
		unread = d.UnreadMsgs
	}
	if unread == nil {
		unread = d.Update.UnreadMsgs
	}
	if unread == nil || *unread > 0 {
		return "", false
	}
	jid := d.RemoteJID
	if jid == "" {
		jid = d.ID
	}
	if jid == "" {
		jid = d.Key.RemoteJID
	}
	jid = CleanJID(jid)
	jid = preferPhoneJID(jid, d.RemoteJIDAlt)
	if _, ok := classifyJID(jid); !ok {
		return "", false
	}
	return jid, true
}

// splitData menerima data berupa objek tunggal atau array objek.
func splitData(raw json.RawMessage) ([]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if raw[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, fmt.Errorf("data webhook tidak valid: %w", err)
		}
		return arr, nil
	}
	return []json.RawMessage{raw}, nil
}

func classifyJID(jid string) (ChatType, bool) {
	switch {
	case strings.HasSuffix(jid, "@g.us"):
		return ChatGroup, true
	case strings.HasSuffix(jid, "@s.whatsapp.net"), strings.HasSuffix(jid, "@lid"):
		return ChatPersonal, true
	}
	// status@broadcast, @broadcast, @newsletter, dll tidak diproses.
	return "", false
}

// preferPhoneJID memakai JID nomor telepon jika JID utama berformat @lid
// dan JID alternatifnya tersedia, supaya satu kontak tidak terpecah jadi dua chat.
func preferPhoneJID(jid, alt string) string {
	if strings.HasSuffix(jid, "@lid") && strings.HasSuffix(alt, "@s.whatsapp.net") {
		return alt
	}
	return jid
}

func toTime(ts int64) time.Time {
	if ts <= 0 {
		return time.Now().UTC()
	}
	if ts > 100_000_000_000 { // milidetik
		return time.UnixMilli(ts).UTC()
	}
	return time.Unix(ts, 0).UTC()
}

// isSelf membangun pencocok identitas akun sendiri: SELF_JIDS + nomor pemilik instance.
func (e *Evolution) isSelf(ownerPN string) func(string) bool {
	owner := selfKey(ownerPN)
	return func(jid string) bool {
		k := selfKey(jid)
		return k != "" && (k == owner || e.selfIDs[k])
	}
}

func parseUpsert(raw json.RawMessage, isSelf func(string) bool) (Message, bool, error) {
	var d upsertData
	if err := json.Unmarshal(raw, &d); err != nil {
		return Message{}, false, fmt.Errorf("data pesan tidak valid: %w", err)
	}
	if d.Key.ID == "" || d.Key.RemoteJID == "" {
		return Message{}, false, nil
	}

	altJID := d.Key.RemoteJIDAlt
	if altJID == "" && strings.HasSuffix(d.Key.RemoteJID, "@lid") && strings.HasSuffix(d.Key.SenderPN, "@s.whatsapp.net") {
		altJID = d.Key.SenderPN
	}
	chatJID := preferPhoneJID(d.Key.RemoteJID, altJID)
	chatType, ok := classifyJID(chatJID)
	if !ok {
		return Message{}, false, nil
	}

	typ, body, skip := extractContent(d.Message, d.MessageType)
	if edit, skipEdit := extractEdit(d); skipEdit {
		return Message{}, false, nil
	} else if edit != nil {
		return Message{
			ChatJID:     chatJID,
			ChatType:    chatType,
			WAMessageID: d.Key.ID,
			FromMe:      d.Key.FromMe,
			Edit:        edit,
			Aliases: extractAliases(
				[2]string{d.Key.RemoteJID, d.Key.RemoteJIDAlt},
				[2]string{d.Key.RemoteJID, d.Key.SenderPN},
				[2]string{d.Key.Participant, d.Key.ParticipantAlt},
				[2]string{d.Key.Participant, d.Key.ParticipantPN},
			),
			SentAt: toTime(int64(d.MessageTimestamp)),
			Raw:    append(json.RawMessage(nil), raw...),
		}, true, nil
	}
	if targetID, isRevoke := extractRevoke(d); isRevoke {
		if targetID == "" {
			return Message{}, false, nil
		}
		return Message{
			ChatJID:          chatJID,
			ChatType:         chatType,
			WAMessageID:      d.Key.ID,
			FromMe:           d.Key.FromMe,
			DeleteTargetWAID: targetID,
			Aliases:          extractAliases([2]string{d.Key.RemoteJID, d.Key.RemoteJIDAlt}, [2]string{d.Key.Participant, d.Key.ParticipantAlt}),
			SentAt:           toTime(int64(d.MessageTimestamp)),
			Raw:              append(json.RawMessage(nil), raw...),
		}, true, nil
	}
	if rx, skipRx := extractReaction(d); skipRx {
		return Message{}, false, nil
	} else if rx != nil {
		return Message{
			ChatJID:     chatJID,
			ChatType:    chatType,
			WAMessageID: d.Key.ID,
			FromMe:      d.Key.FromMe,
			Reaction:    rx,
			Aliases:     extractAliases([2]string{d.Key.RemoteJID, d.Key.RemoteJIDAlt}, [2]string{d.Key.Participant, d.Key.ParticipantAlt}),
			SentAt:      toTime(int64(d.MessageTimestamp)),
			Raw:         append(json.RawMessage(nil), raw...),
		}, true, nil
	}
	if skip {
		return Message{}, false, nil
	}

	st := parseWAStatus(d.Status)
	for _, u := range d.MessageUpdate {
		if lv := parseWAStatus(u.Status); lv > st {
			st = lv
		}
	}
	if st == 0 && d.Key.FromMe {
		st = 1
	}

	m := Message{
		ChatJID:       chatJID,
		ChatType:      chatType,
		WAMessageID:   d.Key.ID,
		FromMe:        d.Key.FromMe,
		Type:          typ,
		Body:          body,
		AlbumID:       extractAlbumID(d.Message, typ),
		MentionedJIDs: extractMentionedJIDs(d),
		Aliases: extractAliases(
			[2]string{d.Key.RemoteJID, d.Key.RemoteJIDAlt},
			[2]string{d.Key.RemoteJID, d.Key.SenderPN},
			[2]string{d.Key.Participant, d.Key.ParticipantAlt},
			[2]string{d.Key.Participant, d.Key.ParticipantPN},
		),
		Reply:    extractReply(d),
		WAStatus: st,
		SentAt:   toTime(int64(d.MessageTimestamp)),
		Raw:      append(json.RawMessage(nil), raw...),
	}

	// Evolution kadang menandai pesan grup yang dikirim dari HP sendiri dengan fromMe=false
	// (grup beralamat @lid). Jika pengirimnya identitas akun sendiri, perlakukan sebagai pesan keluar.
	if !m.FromMe && chatType == ChatGroup && isSelf != nil &&
		(isSelf(d.Key.Participant) || isSelf(d.Key.ParticipantAlt) || isSelf(d.Key.ParticipantPN)) {
		m.FromMe = true
		if m.WAStatus == 0 {
			m.WAStatus = 1
		}
	}

	if !m.FromMe {
		m.SenderName = d.PushName
		if chatType == ChatGroup {
			partAlt := d.Key.ParticipantAlt
			if partAlt == "" && strings.HasSuffix(d.Key.Participant, "@lid") && strings.HasSuffix(d.Key.ParticipantPN, "@s.whatsapp.net") {
				partAlt = d.Key.ParticipantPN
			}
			m.SenderJID = preferPhoneJID(d.Key.Participant, partAlt)
		} else {
			m.SenderJID = chatJID
			m.ChatName = d.PushName // nama kontak dari pengirim
		}
	}
	return m, true, nil
}

var wrapperKeys = []string{
	"ephemeralMessage",
	"viewOnceMessage",
	"viewOnceMessageV2",
	"viewOnceMessageV2Extension",
	"documentWithCaptionMessage",
}

// Pesan yang tidak disimpan di Fase 1 (reaksi, edit, hapus, update polling, dll).
var skipKeys = []string{
	"reactionMessage",
	"protocolMessage",
	"editedMessage",
	"secretEncryptedMessage",
	"pollUpdateMessage",
	"senderKeyDistributionMessage",
}

type contentSpec struct {
	key    string
	typ    string
	fields []string
}

var contentSpecs = []contentSpec{
	{"extendedTextMessage", "text", []string{"text"}},
	{"imageMessage", "image", []string{"caption"}},
	{"videoMessage", "video", []string{"caption"}},
	{"audioMessage", "audio", nil},
	{"documentMessage", "document", []string{"caption", "fileName"}},
	{"stickerMessage", "sticker", nil},
	{"locationMessage", "location", []string{"name", "address"}},
	{"liveLocationMessage", "location", []string{"caption"}},
	{"pollCreationMessage", "poll", []string{"name"}},
	{"pollCreationMessageV2", "poll", []string{"name"}},
	{"pollCreationMessageV3", "poll", []string{"name"}},
}

func unwrap(msg map[string]json.RawMessage) map[string]json.RawMessage {
	for depth := 0; depth < 5; depth++ {
		next := false
		for _, k := range wrapperKeys {
			raw, ok := msg[k]
			if !ok {
				continue
			}
			var w struct {
				Message map[string]json.RawMessage `json:"message"`
			}
			if json.Unmarshal(raw, &w) == nil && len(w.Message) > 0 {
				msg = w.Message
				next = true
				break
			}
		}
		if !next {
			break
		}
	}
	return msg
}

func firstField(raw json.RawMessage, fields []string) string {
	if len(fields) == 0 {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, f := range fields {
		var s string
		if v, ok := m[f]; ok && json.Unmarshal(v, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

// extractContent mengembalikan jenis dan isi teks pesan. skip=true berarti
// pesan tidak perlu disimpan.
func extractContent(msg map[string]json.RawMessage, fallbackType string) (typ, body string, skip bool) {
	msg = unwrap(msg)
	if len(msg) == 0 {
		return "", "", true
	}
	if raw, ok := msg["conversation"]; ok {
		var s string
		_ = json.Unmarshal(raw, &s)
		return "text", s, false
	}
	for _, s := range contentSpecs {
		if raw, ok := msg[s.key]; ok {
			return s.typ, firstField(raw, s.fields), false
		}
	}
	if raw, ok := msg["contactMessage"]; ok {
		var c contactPayload
		if json.Unmarshal(raw, &c) == nil {
			return "contact", formatContact(c.DisplayName, c.VCard), false
		}
		return "contact", "", false
	}
	if raw, ok := msg["contactsArrayMessage"]; ok {
		var arr struct {
			DisplayName string           `json:"displayName"`
			Contacts    []contactPayload `json:"contacts"`
		}
		if json.Unmarshal(raw, &arr) == nil {
			lines := make([]string, 0, len(arr.Contacts))
			for _, c := range arr.Contacts {
				if line := formatContact(c.DisplayName, c.VCard); line != "" {
					lines = append(lines, line)
				}
			}
			if len(lines) > 0 {
				return "contact", strings.Join(lines, "\n"), false
			}
			return "contact", strings.TrimSpace(arr.DisplayName), false
		}
		return "contact", "", false
	}
	// albumMessage adalah container induk dari WhatsApp; foto/video di dalamnya dikirim terpisah.
	if raw, ok := msg["albumMessage"]; ok {
		if cap := firstField(raw, []string{"caption"}); cap != "" {
			return "text", cap, false
		}
		return "", "", true
	}
	if raw, ok := msg["interactiveMessage"]; ok {
		typ, body := formatInteractiveMessage(raw)
		return typ, body, false
	}
	if raw, ok := msg["buttonsMessage"]; ok {
		typ, body := formatButtonsMessage(raw)
		return typ, body, false
	}
	if raw, ok := msg["listMessage"]; ok {
		typ, body := formatListMessage(raw)
		return typ, body, false
	}
	if raw, ok := msg["templateMessage"]; ok {
		typ, body := formatInteractiveMessage(raw)
		return typ, body, false
	}
	if raw, ok := msg["interactiveResponseMessage"]; ok {
		typ, body := formatInteractiveResponse(raw)
		return typ, body, false
	}
	for _, k := range skipKeys {
		if _, ok := msg[k]; ok {
			return "", "", true
		}
	}
	if _, only := msg["messageContextInfo"]; only && len(msg) == 1 {
		return "", "", true
	}
	if fallbackType == "albumMessage" {
		return "", "", true
	}
	if fallbackType == "" {
		fallbackType = "unknown"
	}
	return fallbackType, "", false
}

// extractAlbumID mengambil ID pesan induk albumMessage dari messageContextInfo.messageAssociation.
func extractAlbumID(rawMsg map[string]json.RawMessage, typ string) string {
	if typ != "image" && typ != "video" {
		return ""
	}
	for _, m := range []map[string]json.RawMessage{rawMsg, unwrap(rawMsg)} {
		rawCtx, ok := m["messageContextInfo"]
		if !ok {
			continue
		}
		var ctx struct {
			MessageAssociation *struct {
				AssociationType  json.RawMessage `json:"associationType"`
				ParentMessageKey struct {
					ID string `json:"id"`
				} `json:"parentMessageKey"`
			} `json:"messageAssociation"`
		}
		if json.Unmarshal(rawCtx, &ctx) != nil || ctx.MessageAssociation == nil {
			continue
		}
		pid := strings.TrimSpace(ctx.MessageAssociation.ParentMessageKey.ID)
		if pid == "" {
			continue
		}
		at := strings.Trim(strings.TrimSpace(string(ctx.MessageAssociation.AssociationType)), `"`)
		if at == "" || at == "0" || at == "1" || strings.EqualFold(at, "MEDIA_ALBUM") {
			return pid
		}
	}
	return ""
}

func extractAliases(pairs ...[2]string) []JIDAlias {
	var out []JIDAlias
	for _, p := range pairs {
		a, b := strings.TrimSpace(p[0]), strings.TrimSpace(p[1])
		if strings.HasSuffix(a, "@lid") && strings.HasSuffix(b, "@s.whatsapp.net") {
			out = append(out, JIDAlias{LID: a, Phone: b})
		} else if strings.HasSuffix(b, "@lid") && strings.HasSuffix(a, "@s.whatsapp.net") {
			out = append(out, JIDAlias{LID: b, Phone: a})
		}
	}
	return out
}

func extractMentionedJIDs(d upsertData) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(list []string) {
		for _, j := range list {
			j = strings.TrimSpace(j)
			if j == "" || seen[j] {
				continue
			}
			seen[j] = true
			out = append(out, j)
		}
	}
	add(d.ContextInfo.MentionedJID)
	for _, msg := range []map[string]json.RawMessage{d.Message, unwrap(d.Message)} {
		for k, raw := range msg {
			if k == "messageContextInfo" || k == "conversation" {
				continue
			}
			var inner struct {
				ContextInfo rawContextInfo `json:"contextInfo"`
			}
			if json.Unmarshal(raw, &inner) == nil {
				add(inner.ContextInfo.MentionedJID)
			}
		}
	}
	return out
}

func extractReply(d upsertData) *ReplyRef {
	try := func(ci rawContextInfo) *ReplyRef {
		stanza := strings.TrimSpace(ci.StanzaID)
		if stanza == "" && len(ci.QuotedMessage) == 0 {
			return nil
		}
		var qTyp, qBody string
		if len(ci.QuotedMessage) > 0 {
			t, b, skip := extractContent(ci.QuotedMessage, "")
			if !skip {
				qTyp, qBody = t, b
			}
		}
		if stanza == "" && qBody == "" && qTyp == "" {
			return nil
		}
		return &ReplyRef{
			WAID:      stanza,
			SenderJID: strings.TrimSpace(ci.Participant),
			Type:      qTyp,
			Body:      qBody,
		}
	}
	if r := try(d.ContextInfo); r != nil {
		return r
	}
	for _, msg := range []map[string]json.RawMessage{d.Message, unwrap(d.Message)} {
		for k, raw := range msg {
			if k == "messageContextInfo" || k == "conversation" {
				continue
			}
			var inner struct {
				ContextInfo rawContextInfo `json:"contextInfo"`
			}
			if json.Unmarshal(raw, &inner) == nil {
				if r := try(inner.ContextInfo); r != nil {
					return r
				}
			}
		}
	}
	return nil
}

type contactPayload struct {
	DisplayName string `json:"displayName"`
	VCard       string `json:"vcard"`
}

// formatContact menggabungkan nama dan nomor telepon dari contactMessage / vCard.
func formatContact(displayName, vcard string) string {
	name := strings.TrimSpace(displayName)
	vc := strings.ReplaceAll(vcard, "\r\n ", "")
	vc = strings.ReplaceAll(vc, "\n ", "")
	vc = strings.ReplaceAll(vc, "\r\n", "\n")
	vc = strings.ReplaceAll(vc, "\r", "\n")

	var fn string
	var phones []string
	seenPhone := make(map[string]struct{})
	addPhone := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		if _, dup := seenPhone[p]; dup {
			return
		}
		seenPhone[p] = struct{}{}
		phones = append(phones, p)
	}

	for _, line := range strings.Split(vc, "\n") {
		keyPart, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		keyUpper := strings.ToUpper(strings.TrimSpace(keyPart))
		baseKey, params, _ := strings.Cut(keyUpper, ";")
		if dot := strings.LastIndexByte(baseKey, '.'); dot >= 0 {
			baseKey = baseKey[dot+1:]
		}
		val = strings.TrimSpace(val)
		switch baseKey {
		case "FN":
			if fn == "" && val != "" {
				fn = val
			}
		case "TEL":
			if val != "" {
				addPhone(val)
			} else if waid := extractWAIDParam(params); waid != "" {
				addPhone(waid)
			}
		}
	}
	if name == "" {
		name = fn
	}
	switch {
	case name != "" && len(phones) > 0:
		return name + " · " + strings.Join(phones, ", ")
	case name != "":
		return name
	case len(phones) > 0:
		return strings.Join(phones, ", ")
	default:
		return ""
	}
}

func extractWAIDParam(paramsUpper string) string {
	for _, seg := range strings.Split(paramsUpper, ";") {
		if k, v, ok := strings.Cut(seg, "="); ok && strings.TrimSpace(k) == "WAID" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func formatInteractiveMessage(raw json.RawMessage) (string, string) {
	var p struct {
		Header *struct {
			Title              string          `json:"title"`
			Subtitle           string          `json:"subtitle"`
			HasMediaAttachment bool            `json:"hasMediaAttachment"`
			ImageMessage       json.RawMessage `json:"imageMessage"`
			VideoMessage       json.RawMessage `json:"videoMessage"`
			DocumentMessage    json.RawMessage `json:"documentMessage"`
		} `json:"header"`
		Body *struct {
			Text string `json:"text"`
		} `json:"body"`
		Footer *struct {
			Text string `json:"text"`
		} `json:"footer"`
		NativeFlowMessage *struct {
			Buttons []struct {
				Name             string `json:"name"`
				ButtonParamsJSON string `json:"buttonParamsJson"`
			} `json:"buttons"`
		} `json:"nativeFlowMessage"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "interactive", ""
	}

	var parts []string
	if p.Header != nil {
		if t := strings.TrimSpace(p.Header.Title); t != "" {
			parts = append(parts, "*"+t+"*")
		}
		if s := strings.TrimSpace(p.Header.Subtitle); s != "" {
			parts = append(parts, s)
		}
	}
	if p.Body != nil {
		if t := strings.TrimSpace(p.Body.Text); t != "" {
			parts = append(parts, t)
		}
	} else if p.Header != nil {
		for _, mraw := range []json.RawMessage{p.Header.ImageMessage, p.Header.VideoMessage, p.Header.DocumentMessage} {
			if len(mraw) > 0 {
				if cap := firstField(mraw, []string{"caption"}); cap != "" {
					parts = append(parts, cap)
					break
				}
			}
		}
	}
	if p.Footer != nil {
		if t := strings.TrimSpace(p.Footer.Text); t != "" {
			parts = append(parts, "_"+t+"_")
		}
	}
	if p.NativeFlowMessage != nil && len(p.NativeFlowMessage.Buttons) > 0 {
		var btnLines []string
		for _, b := range p.NativeFlowMessage.Buttons {
			var param struct {
				DisplayText string `json:"display_text"`
			}
			if b.ButtonParamsJSON != "" {
				_ = json.Unmarshal([]byte(b.ButtonParamsJSON), &param)
			}
			txt := strings.TrimSpace(param.DisplayText)
			if txt == "" {
				txt = strings.TrimSpace(b.Name)
			}
			if txt != "" {
				btnLines = append(btnLines, "[ "+txt+" ]")
			}
		}
		if len(btnLines) > 0 {
			parts = append(parts, strings.Join(btnLines, " · "))
		}
	}

	body := strings.Join(parts, "\n\n")
	return "interactive", body
}

func formatButtonsMessage(raw json.RawMessage) (string, string) {
	var p struct {
		ContentText string `json:"contentText"`
		FooterText  string `json:"footerText"`
		HeaderType  int    `json:"headerType"`
		Buttons     []struct {
			ButtonText *struct {
				DisplayText string `json:"displayText"`
			} `json:"buttonText"`
		} `json:"buttons"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "interactive", ""
	}
	var parts []string
	if t := strings.TrimSpace(p.ContentText); t != "" {
		parts = append(parts, t)
	}
	if t := strings.TrimSpace(p.FooterText); t != "" {
		parts = append(parts, "_"+t+"_")
	}
	var btnLines []string
	for _, b := range p.Buttons {
		if b.ButtonText != nil && strings.TrimSpace(b.ButtonText.DisplayText) != "" {
			btnLines = append(btnLines, "[ "+strings.TrimSpace(b.ButtonText.DisplayText)+" ]")
		}
	}
	if len(btnLines) > 0 {
		parts = append(parts, strings.Join(btnLines, " · "))
	}
	return "interactive", strings.Join(parts, "\n\n")
}

func formatListMessage(raw json.RawMessage) (string, string) {
	var p struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		FooterText  string `json:"footerText"`
		ButtonText  string `json:"buttonText"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "interactive", ""
	}
	var parts []string
	if t := strings.TrimSpace(p.Title); t != "" {
		parts = append(parts, "*"+t+"*")
	}
	if t := strings.TrimSpace(p.Description); t != "" {
		parts = append(parts, t)
	}
	if t := strings.TrimSpace(p.FooterText); t != "" {
		parts = append(parts, "_"+t+"_")
	}
	if t := strings.TrimSpace(p.ButtonText); t != "" {
		parts = append(parts, "[ "+t+" ]")
	}
	return "interactive", strings.Join(parts, "\n\n")
}

func formatInteractiveResponse(raw json.RawMessage) (string, string) {
	var p struct {
		Body *struct {
			Text string `json:"text"`
		} `json:"body"`
		NativeFlowResponseMessage *struct {
			Name       string `json:"name"`
			ParamsJSON string `json:"paramsJson"`
		} `json:"nativeFlowResponseMessage"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return "interactive", ""
	}
	if p.Body != nil && strings.TrimSpace(p.Body.Text) != "" {
		return "interactive", strings.TrimSpace(p.Body.Text)
	}
	if p.NativeFlowResponseMessage != nil {
		var params map[string]any
		if p.NativeFlowResponseMessage.ParamsJSON != "" {
			_ = json.Unmarshal([]byte(p.NativeFlowResponseMessage.ParamsJSON), &params)
		}
		if len(params) > 0 {
			if id, ok := params["id"].(string); ok && id != "" {
				return "interactive", "[ Pilihan: " + id + " ]"
			}
		}
		return "interactive", "[ " + p.NativeFlowResponseMessage.Name + " ]"
	}
	return "interactive", ""
}

// ---- Mengirim pesan ----

func quotedPayload(q MessageKey, preview string) map[string]any {
	out := map[string]any{
		"key": map[string]any{
			"id":        q.WAMessageID,
			"remoteJid": q.ChatJID,
			"fromMe":    q.FromMe,
		},
	}
	if preview != "" {
		out["message"] = map[string]any{"conversation": preview}
	}
	return out
}

func (e *Evolution) SendText(ctx context.Context, chatJID, text string, opts ...SendOptions) (string, error) {
	if e.baseURL == "" || e.instance == "" {
		return "", errors.New("evolution belum dikonfigurasi (EVOLUTION_BASE_URL / EVOLUTION_INSTANCE)")
	}
	body := map[string]any{"number": chatJID, "text": text}
	if len(opts) > 0 {
		o := opts[0]
		if len(o.Mentioned) > 0 {
			body["mentioned"] = o.Mentioned
		}
		if o.Quoted != nil && o.Quoted.WAMessageID != "" {
			body["quoted"] = quotedPayload(*o.Quoted, o.QuotedText)
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	endpoint := e.baseURL + "/message/sendText/" + url.PathEscape(e.instance)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("apikey", e.apiKey)

	resp, err := e.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("kirim ke evolution: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("evolution membalas %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	var out struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("balasan evolution tidak terbaca: %w", err)
	}
	return out.Key.ID, nil
}

// GroupName mengambil nama grup lewat GET /group/findGroupInfos/{instance}?groupJid=...
func (e *Evolution) GroupName(ctx context.Context, groupJID string) (string, error) {
	if e.baseURL == "" || e.instance == "" {
		return "", errors.New("evolution belum dikonfigurasi (EVOLUTION_BASE_URL / EVOLUTION_INSTANCE)")
	}
	endpoint := e.baseURL + "/group/findGroupInfos/" + url.PathEscape(e.instance) +
		"?groupJid=" + url.QueryEscape(groupJID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("apikey", e.apiKey)

	resp, err := e.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("minta info grup ke evolution: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("evolution membalas %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		Subject string `json:"subject"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("info grup tidak terbaca: %w", err)
	}
	return strings.TrimSpace(out.Subject), nil
}
