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
	"strings"
	"time"
)

// call memanggil Evolution dan mendekode JSON. Dipakai untuk respons besar.
func (e *Evolution) call(ctx context.Context, method, path string, body any, out any) error {
	if e.baseURL == "" || e.instance == "" {
		return errors.New("evolution belum dikonfigurasi (EVOLUTION_BASE_URL / EVOLUTION_INSTANCE)")
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.baseURL+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("apikey", e.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.slow.Do(req)
	if err != nil {
		return fmt.Errorf("panggil evolution %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("evolution membalas %d untuk %s: %s", resp.StatusCode, path, strings.TrimSpace(string(b)))
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<20)).Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("respons %s tidak terbaca: %w", path, err)
	}
	return nil
}

// listOf menerima array JSON, atau objek yang membungkus array di salah satu key.
func listOf(raw json.RawMessage, keys ...string) ([]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	if raw[0] == '[' {
		var arr []json.RawMessage
		return arr, json.Unmarshal(raw, &arr)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("bentuk respons tidak dikenal: %w", err)
	}
	for _, k := range keys {
		if v, ok := obj[k]; ok {
			return listOf(v)
		}
	}
	return nil, fmt.Errorf("bentuk respons tidak dikenal (kunci yang dicari: %v)", keys)
}

// ---- grup ----

type rawParticipant struct {
	ID          string          `json:"id"`
	JID         string          `json:"jid"`
	PhoneNumber string          `json:"phoneNumber"`
	Admin       json.RawMessage `json:"admin"`
}

type rawGroup struct {
	ID           string           `json:"id"`
	Subject      string           `json:"subject"`
	Owner        string           `json:"owner"`
	OwnerPN      string           `json:"ownerPn"`
	Desc         string           `json:"desc"`
	PictureURL   string           `json:"pictureUrl"`
	Size         int              `json:"size"`
	Creation     flexInt          `json:"creation"`
	Announce     bool             `json:"announce"`
	Restrict     bool             `json:"restrict"`
	Participants []rawParticipant `json:"participants"`
}

func parseRole(raw json.RawMessage) string {
	switch s := strings.Trim(strings.TrimSpace(string(raw)), `"`); s {
	case "admin", "superadmin":
		return s
	case "true":
		return "admin"
	}
	return "member"
}

// participantJID memilih JID nomor telepon jika ada (supaya konsisten dengan
// pengirim pesan), selain itu ID apa adanya.
func participantJID(p rawParticipant) string {
	for _, c := range []string{p.PhoneNumber, p.JID, p.ID} {
		if strings.HasSuffix(c, "@s.whatsapp.net") {
			return c
		}
	}
	for _, c := range []string{p.ID, p.JID, p.PhoneNumber} {
		if c != "" {
			return c
		}
	}
	return ""
}

func participantAlias(p rawParticipant) (JIDAlias, bool) {
	var lid, phone string
	for _, c := range []string{p.ID, p.JID, p.PhoneNumber} {
		if lid == "" && strings.HasSuffix(c, "@lid") {
			lid = c
		}
		if phone == "" && strings.HasSuffix(c, "@s.whatsapp.net") {
			phone = c
		}
	}
	if lid != "" && phone != "" {
		return JIDAlias{LID: lid, Phone: phone}, true
	}
	return JIDAlias{}, false
}

func toGroup(g rawGroup) Group {
	grp := Group{
		JID: g.ID, Name: strings.TrimSpace(g.Subject), Owner: g.Owner, Description: g.Desc,
		PictureURL: g.PictureURL, Size: g.Size, Announce: g.Announce, Restrict: g.Restrict,
	}
	if strings.HasSuffix(g.Owner, "@lid") && strings.HasSuffix(g.OwnerPN, "@s.whatsapp.net") {
		grp.Aliases = append(grp.Aliases, JIDAlias{LID: g.Owner, Phone: g.OwnerPN})
	}
	if g.OwnerPN != "" {
		grp.Owner = g.OwnerPN
	}
	if g.Creation > 0 {
		grp.CreatedAt = time.Unix(int64(g.Creation), 0).UTC()
	}
	seen := map[string]bool{}
	for _, p := range g.Participants {
		if al, ok := participantAlias(p); ok {
			grp.Aliases = append(grp.Aliases, al)
		}
		jid := participantJID(p)
		if jid == "" || seen[jid] {
			continue
		}
		seen[jid] = true
		grp.Participants = append(grp.Participants, Participant{JID: jid, Role: parseRole(p.Admin)})
	}
	return grp
}

func parseGroups(raw json.RawMessage) ([]Group, error) {
	items, err := listOf(raw, "groups", "data")
	if err != nil {
		return nil, err
	}
	out := make([]Group, 0, len(items))
	for _, it := range items {
		var g rawGroup
		if err := json.Unmarshal(it, &g); err != nil {
			return nil, fmt.Errorf("data grup tidak valid: %w", err)
		}
		if !strings.HasSuffix(g.ID, "@g.us") {
			continue
		}
		out = append(out, toGroup(g))
	}
	return out, nil
}

func parseGroupInfo(raw json.RawMessage) (*Group, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '[' {
		gs, err := parseGroups(raw)
		if err != nil {
			return nil, err
		}
		if len(gs) == 0 {
			return nil, errors.New("grup tidak ditemukan")
		}
		return &gs[0], nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("data info grup tidak valid: %w", err)
	}
	for _, k := range []string{"group", "data"} {
		if v, ok := obj[k]; ok && len(bytes.TrimSpace(v)) > 0 {
			raw = v
			break
		}
	}
	var g rawGroup
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("data info grup tidak valid: %w", err)
	}
	if !strings.HasSuffix(g.ID, "@g.us") {
		return nil, fmt.Errorf("id grup tidak valid: %q", g.ID)
	}
	grp := toGroup(g)
	return &grp, nil
}

func (e *Evolution) FetchGroups(ctx context.Context) ([]Group, error) {
	var raw json.RawMessage
	path := "/group/fetchAllGroups/" + url.PathEscape(e.instance) + "?getParticipants=true"
	if err := e.call(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return parseGroups(raw)
}

func (e *Evolution) FetchGroupInfo(ctx context.Context, groupJID string) (*Group, error) {
	var raw json.RawMessage
	path := "/group/findGroupInfos/" + url.PathEscape(e.instance) + "?groupJid=" + url.QueryEscape(groupJID)
	if err := e.call(ctx, http.MethodGet, path, nil, &raw); err != nil {
		return nil, err
	}
	return parseGroupInfo(raw)
}

// ---- kontak ----

type rawContact struct {
	ID           string `json:"id"`
	RemoteJID    string `json:"remoteJid"`
	RemoteJIDAlt string `json:"remoteJidAlt"`
	PushName     string `json:"pushName"`
	Name         string `json:"name"`
	IsSaved      bool   `json:"isSaved"`
	ProfilePic   string `json:"profilePicUrl"`
}

func parseContacts(raw json.RawMessage) ([]Contact, error) {
	items, err := listOf(raw, "contacts", "data")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]Contact, 0, len(items))
	for _, it := range items {
		var c rawContact
		if err := json.Unmarshal(it, &c); err != nil {
			return nil, fmt.Errorf("data kontak tidak valid: %w", err)
		}
		jid := preferPhoneJID(c.RemoteJID, c.RemoteJIDAlt)
		if jid == "" && strings.Contains(c.ID, "@") {
			jid = c.ID
		}
		if t, ok := classifyJID(jid); !ok || t != ChatPersonal || seen[jid] {
			continue
		}
		seen[jid] = true
		var lid string
		if strings.HasSuffix(jid, "@s.whatsapp.net") {
			for _, cand := range []string{c.RemoteJID, c.RemoteJIDAlt, c.ID} {
				if strings.HasSuffix(cand, "@lid") {
					lid = cand
					break
				}
			}
		}
		name := strings.TrimSpace(c.Name)
		push := strings.TrimSpace(c.PushName)
		// Di Evolution API v2, kontak tersimpan dari buku kontak HP memiliki isSaved=true
		// dengan nama kontak berada pada field pushName (tanpa field name terpisah).
		// Jangan timpa push_name yang asli dari pesan masuk dengan nama kontak tersimpan.
		if name == "" && c.IsSaved {
			name = push
			push = ""
		}
		out = append(out, Contact{
			JID: jid, LID: lid, Phone: PhoneFromJID(jid), Name: name,
			PushName: push, PictureURL: c.ProfilePic,
		})
	}
	return out, nil
}

func (e *Evolution) FetchContacts(ctx context.Context) ([]Contact, error) {
	var raw json.RawMessage
	path := "/chat/findContacts/" + url.PathEscape(e.instance)
	if err := e.call(ctx, http.MethodPost, path, map[string]any{"where": map[string]any{}}, &raw); err != nil {
		return nil, err
	}
	return parseContacts(raw)
}

// ---- pesan (catch-up riwayat) ----

const findMessagesPageSize = 50

type findMessagesEnvelope struct {
	Messages struct {
		Total       int               `json:"total"`
		Pages       int               `json:"pages"`
		CurrentPage int               `json:"currentPage"`
		Records     []json.RawMessage `json:"records"`
	} `json:"messages"`
}

func parseMessagesPage(raw json.RawMessage) (records []json.RawMessage, pages int, err error) {
	var env findMessagesEnvelope
	if err := json.Unmarshal(raw, &env); err == nil &&
		(len(env.Messages.Records) > 0 || env.Messages.Pages > 0 || env.Messages.Total > 0) {
		return env.Messages.Records, env.Messages.Pages, nil
	}
	items, err := listOf(raw, "records", "data", "messages")
	if err != nil {
		return nil, 0, err
	}
	return items, 1, nil
}

// FetchMessages menarik riwayat pesan terbaru dari Evolution (/chat/findMessages)
// mundur hingga batas since (zero = tanpa batas waktu) atau maks maxPages halaman.
func (e *Evolution) FetchMessages(ctx context.Context, since time.Time, maxPages int) ([]Message, error) {
	if maxPages <= 0 {
		maxPages = 20
	}
	path := "/chat/findMessages/" + url.PathEscape(e.instance)
	var out []Message
	seen := make(map[string]bool)
	for page := 1; page <= maxPages; page++ {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		var raw json.RawMessage
		body := map[string]any{"page": page, "offset": findMessagesPageSize}
		if err := e.call(ctx, http.MethodPost, path, body, &raw); err != nil {
			return out, err
		}
		records, totalPages, err := parseMessagesPage(raw)
		if err != nil {
			return out, err
		}
		if len(records) == 0 {
			break
		}
		allOlder := !since.IsZero()
		for _, rec := range records {
			m, ok, err := parseUpsert(rec, e.isSelf(""))
			if err != nil || !ok {
				continue
			}
			if !since.IsZero() && !m.SentAt.Before(since) {
				allOlder = false
			}
			if !since.IsZero() && m.SentAt.Before(since) {
				continue
			}
			k := m.ChatJID + "\x00" + m.WAMessageID
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, m)
		}
		if allOlder || (totalPages > 0 && page >= totalPages) {
			break
		}
	}
	return out, nil
}

// MarkRead mengirim status "sudah dibaca" (centang biru) untuk sekumpulan pesan ke Evolution.
func (e *Evolution) MarkRead(ctx context.Context, keys []MessageKey) error {
	if len(keys) == 0 {
		return nil
	}
	if e.baseURL == "" || e.instance == "" {
		return errors.New("evolution belum dikonfigurasi (EVOLUTION_BASE_URL / EVOLUTION_INSTANCE)")
	}
	type readItem struct {
		RemoteJID string `json:"remoteJid"`
		FromMe    bool   `json:"fromMe"`
		ID        string `json:"id"`
	}
	items := make([]readItem, 0, len(keys))
	for _, k := range keys {
		if k.ChatJID == "" || k.WAMessageID == "" {
			continue
		}
		items = append(items, readItem{RemoteJID: k.ChatJID, FromMe: k.FromMe, ID: k.WAMessageID})
	}
	if len(items) == 0 {
		return nil
	}
	path := "/chat/markMessageAsRead/" + url.PathEscape(e.instance)
	return e.call(ctx, http.MethodPost, path, map[string]any{"readMessages": items}, nil)
}

// SendReaction mengirim reaksi emoji pada pesan tertentu ke Evolution API.
// Untuk menghapus reaksi sebelumnya, kirim emoji kosong "".
func (e *Evolution) SendReaction(ctx context.Context, key MessageKey, emoji string) error {
	if key.ChatJID == "" || key.WAMessageID == "" {
		return errors.New("chat jid dan message id wajib diisi")
	}
	path := "/message/sendReaction/" + url.PathEscape(e.instance)
	body := map[string]any{
		"key": map[string]any{
			"remoteJid": key.ChatJID,
			"fromMe":    key.FromMe,
			"id":        key.WAMessageID,
		},
		"reaction": emoji,
	}
	return e.call(ctx, http.MethodPost, path, body, nil)
}

// EditMessage mengubah teks pesan yang pernah kita kirim via Evolution API.
func (e *Evolution) EditMessage(ctx context.Context, key MessageKey, newText string) error {
	if key.ChatJID == "" || key.WAMessageID == "" {
		return errors.New("chat jid dan message id wajib diisi")
	}
	if strings.TrimSpace(newText) == "" {
		return errors.New("teks baru wajib diisi")
	}
	path := "/chat/updateMessage/" + url.PathEscape(e.instance)
	body := map[string]any{
		"number": key.ChatJID,
		"key": map[string]any{
			"remoteJid": key.ChatJID,
			"fromMe":    key.FromMe,
			"id":        key.WAMessageID,
		},
		"text": newText,
	}
	return e.call(ctx, http.MethodPost, path, body, nil)
}

// DeleteMessage menghapus pesan untuk semua orang melalui Evolution API.
func (e *Evolution) DeleteMessage(ctx context.Context, key MessageKey, participant string) error {
	if key.ChatJID == "" || key.WAMessageID == "" {
		return errors.New("chat jid dan message id wajib diisi")
	}
	path := "/chat/deleteMessageForEveryone/" + url.PathEscape(e.instance)
	body := map[string]any{
		"id":        key.WAMessageID,
		"remoteJid": key.ChatJID,
		"fromMe":    key.FromMe,
	}
	if participant != "" {
		body["participant"] = participant
	}
	return e.call(ctx, http.MethodDelete, path, body, nil)
}

// FetchChats mengambil daftar chat beserta unreadCount dari Evolution API.
func (e *Evolution) FetchChats(ctx context.Context) ([]ChatSummaryInfo, error) {
	if e.baseURL == "" || e.instance == "" {
		return nil, errors.New("evolution belum dikonfigurasi (EVOLUTION_BASE_URL / EVOLUTION_INSTANCE)")
	}
	var rawList []json.RawMessage
	path := "/chat/findChats/" + url.PathEscape(e.instance)
	if err := e.call(ctx, http.MethodPost, path, map[string]any{}, &rawList); err != nil {
		return nil, err
	}
	out := make([]ChatSummaryInfo, 0, len(rawList))
	seen := make(map[string]bool, len(rawList))
	for _, raw := range rawList {
		var item struct {
			ID             *string `json:"id"`
			RemoteJID      string  `json:"remoteJid"`
			UnreadCount    *int    `json:"unreadCount"`
			UnreadMessages *int    `json:"unreadMessages"`
			LastMessage    struct {
				Key struct {
					ID        string `json:"id"`
					FromMe    bool   `json:"fromMe"`
					RemoteJID string `json:"remoteJid"`
					SenderPN  string `json:"senderPn"`
				} `json:"key"`
				Status json.RawMessage `json:"status"`
			} `json:"lastMessage"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		jid := item.RemoteJID
		if jid == "" && item.ID != nil && (strings.HasSuffix(*item.ID, "@g.us") || strings.HasSuffix(*item.ID, "@s.whatsapp.net") || strings.HasSuffix(*item.ID, "@lid")) {
			jid = *item.ID
		}
		if jid == "" {
			jid = item.LastMessage.Key.RemoteJID
		}
		// HANYA gunakan senderPn jika JID utama adalah LID personal (@lid), JANGAN timpa group (@g.us)
		if strings.HasSuffix(jid, "@lid") {
			if senderPn := item.LastMessage.Key.SenderPN; senderPn != "" && strings.HasSuffix(senderPn, "@s.whatsapp.net") {
				jid = senderPn
			}
		}
		jid = CleanJID(jid)
		if _, ok := classifyJID(jid); !ok || seen[jid] {
			continue
		}
		seen[jid] = true
		unread := 0
		if item.UnreadCount != nil {
			unread = *item.UnreadCount
		} else if item.UnreadMessages != nil {
			unread = *item.UnreadMessages
		}
		out = append(out, ChatSummaryInfo{
			JID:           jid,
			UnreadCount:   unread,
			LastMessageID: item.LastMessage.Key.ID,
			LastFromMe:    item.LastMessage.Key.FromMe,
			LastStatus:    parseWAStatus(item.LastMessage.Status),
		})
	}
	return out, nil
}
