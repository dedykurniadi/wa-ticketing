package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/media"
	"wa-ticketing/internal/model"
	"wa-ticketing/internal/realtime"
)

func (s *Server) messageID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeErr(w, http.StatusBadRequest, "id pesan tidak valid")
		return 0, false
	}
	return id, true
}

func parseMentionedJIDs(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, j := range raw {
		j = strings.TrimSpace(j)
		if j == "" || !strings.Contains(j, "@") || seen[j] {
			continue
		}
		seen[j] = true
		out = append(out, j)
		if len(out) >= 50 {
			break
		}
	}
	return out
}

func (s *Server) resolveReplyTo(ctx context.Context, chat *model.Chat, replyToID int64) (*gateway.MessageKey, string, *gateway.ReplyRef, error) {
	if replyToID <= 0 {
		return nil, "", nil, nil
	}
	orig, err := s.Store.GetMessage(ctx, replyToID)
	if err != nil {
		return nil, "", nil, err
	}
	if orig.ChatID != chat.ID || orig.WAMessageID == "" {
		return nil, "", nil, fmt.Errorf("pesan yang dibalas tidak ditemukan di chat ini")
	}
	key := &gateway.MessageKey{
		ChatJID:     chat.JID,
		FromMe:      orig.FromMe,
		WAMessageID: orig.WAMessageID,
	}
	ref := &gateway.ReplyRef{
		WAID:      orig.WAMessageID,
		SenderJID: orig.SenderJID,
		Type:      orig.Type,
		Body:      orig.Body,
	}
	return key, orig.Body, ref, nil
}

func (s *Server) handleChatUnread(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	id, ok := s.chatID(w, r)
	if !ok {
		return
	}
	if err := s.Store.MarkChatUnread(r.Context(), id); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "chat tidak ditemukan")
			return
		}
		s.log().Error("tandai belum dibaca gagal", "chat", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "chats", ChatID: id})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMessageReact(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if !s.SendEnabled {
		writeErr(w, http.StatusForbidden, "fitur kirim pesan sedang dinonaktifkan")
		return
	}
	id, ok := s.messageID(w, r)
	if !ok {
		return
	}
	var in struct {
		Emoji string `json:"emoji"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	emoji := strings.TrimSpace(in.Emoji)
	if utf8.RuneCountInString(emoji) > 16 {
		writeErr(w, http.StatusBadRequest, "reaksi tidak valid")
		return
	}
	msg, err := s.Store.GetMessage(r.Context(), id)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "pesan tidak ditemukan")
			return
		}
		s.log().Error("ambil pesan reaksi gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	if msg.WAMessageID == "" || msg.DeletedAt != nil {
		writeErr(w, http.StatusBadRequest, "pesan ini tidak bisa diberi reaksi")
		return
	}
	chat, err := s.Store.GetChat(r.Context(), msg.ChatID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "chat tidak ditemukan")
		return
	}
	key := gateway.MessageKey{ChatJID: chat.JID, FromMe: msg.FromMe, WAMessageID: msg.WAMessageID}
	if err := s.Gateway.SendReaction(r.Context(), key, emoji); err != nil {
		s.log().Error("kirim reaksi gagal", "id", id, "agent", a.Username, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal mengirim reaksi: "+err.Error())
		return
	}
	if err := s.Store.SetMessageReaction(r.Context(), id, "me", emoji); err != nil {
		s.log().Error("simpan reaksi gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "updated", ChatID: msg.ChatID, MessageID: id})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMessageEdit(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if !s.SendEnabled {
		writeErr(w, http.StatusForbidden, "fitur kirim pesan sedang dinonaktifkan")
		return
	}
	id, ok := s.messageID(w, r)
	if !ok {
		return
	}
	var in struct {
		Text      string   `json:"text"`
		Mentioned []string `json:"mentioned"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		writeErr(w, http.StatusBadRequest, "teks kosong")
		return
	}
	if utf8.RuneCountInString(text) > maxSendRunes {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("teks terlalu panjang (maks %d karakter)", maxSendRunes))
		return
	}
	msg, err := s.Store.GetMessage(r.Context(), id)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "pesan tidak ditemukan")
			return
		}
		s.log().Error("ambil pesan edit gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	if !msg.FromMe || msg.Type != "text" || msg.DeletedAt != nil || msg.WAMessageID == "" {
		writeErr(w, http.StatusBadRequest, "hanya pesan teks terkirim yang bisa diedit")
		return
	}
	chat, err := s.Store.GetChat(r.Context(), msg.ChatID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "chat tidak ditemukan")
		return
	}
	key := gateway.MessageKey{ChatJID: chat.JID, FromMe: true, WAMessageID: msg.WAMessageID}
	if err := s.Gateway.EditMessage(r.Context(), key, text); err != nil {
		s.log().Error("edit pesan WA gagal", "id", id, "agent", a.Username, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal mengedit di WhatsApp: "+err.Error())
		return
	}
	mentioned := parseMentionedJIDs(in.Mentioned)
	if err := s.Store.EditOutgoingMessage(r.Context(), id, text, mentioned); err != nil {
		s.log().Error("simpan edit pesan gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "updated", ChatID: msg.ChatID, MessageID: id})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMessageDelete(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if !s.SendEnabled {
		writeErr(w, http.StatusForbidden, "fitur kirim pesan sedang dinonaktifkan")
		return
	}
	id, ok := s.messageID(w, r)
	if !ok {
		return
	}
	msg, err := s.Store.GetMessage(r.Context(), id)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "pesan tidak ditemukan")
			return
		}
		s.log().Error("ambil pesan hapus gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	if !msg.FromMe || msg.WAMessageID == "" {
		writeErr(w, http.StatusBadRequest, "hanya pesan yang dikirim sendiri yang bisa dihapus untuk semua")
		return
	}
	chat, err := s.Store.GetChat(r.Context(), msg.ChatID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "chat tidak ditemukan")
		return
	}
	key := gateway.MessageKey{ChatJID: chat.JID, FromMe: true, WAMessageID: msg.WAMessageID}
	if err := s.Gateway.DeleteMessage(r.Context(), key, ""); err != nil {
		s.log().Error("hapus pesan WA gagal", "id", id, "agent", a.Username, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal menghapus di WhatsApp: "+err.Error())
		return
	}
	if err := s.Store.MarkMessageDeletedByID(r.Context(), id); err != nil {
		s.log().Error("simpan status hapus pesan gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "updated", ChatID: msg.ChatID, MessageID: id})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMessageForward(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if !s.SendEnabled {
		writeErr(w, http.StatusForbidden, "fitur kirim pesan sedang dinonaktifkan")
		return
	}
	id, ok := s.messageID(w, r)
	if !ok {
		return
	}
	var in struct {
		ChatIDs []int64 `json:"chat_ids"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	seen := make(map[int64]bool, len(in.ChatIDs))
	targets := make([]int64, 0, len(in.ChatIDs))
	for _, cid := range in.ChatIDs {
		if cid > 0 && !seen[cid] {
			seen[cid] = true
			targets = append(targets, cid)
		}
	}
	if len(targets) == 0 || len(targets) > 10 {
		writeErr(w, http.StatusBadRequest, "pilih 1 sampai 10 chat tujuan")
		return
	}

	msg, err := s.Store.GetMessage(r.Context(), id)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "pesan tidak ditemukan")
			return
		}
		s.log().Error("ambil pesan teruskan gagal", "id", id, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
		return
	}
	if msg.DeletedAt != nil {
		writeErr(w, http.StatusBadRequest, "pesan terhapus tidak bisa diteruskan")
		return
	}

	var mediaInfo *model.MediaInfo
	var mediaBytes []byte
	if msg.Type != "text" {
		if msg.Media == nil || msg.Media.Status != "ok" || !s.Disk.Enabled() {
			writeErr(w, http.StatusBadRequest, "media pesan ini belum siap untuk diteruskan")
			return
		}
		mediaInfo, err = s.Store.GetMedia(r.Context(), msg.Media.ID)
		if err != nil || mediaInfo.Path == "" {
			writeErr(w, http.StatusBadRequest, "berkas media tidak tersedia")
			return
		}
		f, oerr := s.Disk.Open(mediaInfo.Path)
		if oerr != nil {
			writeErr(w, http.StatusBadRequest, "berkas media tidak ditemukan di disk")
			return
		}
		mediaBytes, err = io.ReadAll(io.LimitReader(f, maxUploadBytes+1))
		_ = f.Close()
		if err != nil || len(mediaBytes) == 0 || int64(len(mediaBytes)) > maxUploadBytes {
			writeErr(w, http.StatusBadRequest, "berkas media tidak valid atau terlalu besar")
			return
		}
	} else if strings.TrimSpace(msg.Body) == "" {
		writeErr(w, http.StatusBadRequest, "pesan kosong tidak bisa diteruskan")
		return
	}

	sent := 0
	var lastErr error
	for _, cid := range targets {
		chat, err := s.Store.GetChat(r.Context(), cid)
		if err != nil {
			lastErr = err
			continue
		}
		chatType := gateway.ChatPersonal
		if chat.Type == string(gateway.ChatGroup) {
			chatType = gateway.ChatGroup
		}
		if msg.Type == "text" {
			waID, err := s.Gateway.SendText(r.Context(), chat.JID, msg.Body)
			if err != nil {
				lastErr = err
				s.log().Warn("teruskan teks gagal", "msg", id, "target", cid, "err", err)
				continue
			}
			sent++
			if waID != "" {
				sv, serr := s.Store.SaveOutgoing(r.Context(), gateway.Message{
					ChatJID: chat.JID, ChatType: chatType, WAMessageID: waID, FromMe: true,
					Type: "text", Body: msg.Body, SentAt: time.Now().UTC(),
					Raw: json.RawMessage(`{"source":"app"}`),
				}, a.ID)
				if serr == nil {
					s.Hub.Publish(realtime.Event{Type: "message", ChatID: sv.ChatID, MessageID: sv.ID})
					s.afterCSReply(r.Context(), cid, a.ID, sv.ID)
				}
			}
		} else {
			waID, err := s.Gateway.SendMedia(r.Context(), chat.JID, gateway.MediaUpload{
				Kind:     mediaInfo.Kind,
				Mime:     mediaInfo.Mime,
				FileName: mediaInfo.FileName,
				Caption:  msg.Body,
				Data:     mediaBytes,
			})
			if err != nil {
				lastErr = err
				s.log().Warn("teruskan media gagal", "msg", id, "target", cid, "err", err)
				continue
			}
			sent++
			if waID != "" {
				sv, serr := s.Store.SaveOutgoing(r.Context(), gateway.Message{
					ChatJID: chat.JID, ChatType: chatType, WAMessageID: waID, FromMe: true,
					Type: mediaInfo.Kind, Body: msg.Body, SentAt: time.Now().UTC(),
					Raw: json.RawMessage(`{"source":"app"}`),
				}, a.ID)
				if serr == nil {
					if sha, size, rel, werr := s.Disk.Save(bytes.NewReader(mediaBytes), maxUploadBytes); werr == nil {
						if mediaInfo.Kind == "image" {
							_, _, _ = s.Disk.EnsureThumb(rel, baseMime(mediaInfo.Mime), media.DefaultThumbDim)
						}
						_, _ = s.Store.AttachMedia(r.Context(), sv.ID, mediaInfo.Kind, mediaInfo.Mime, mediaInfo.FileName, size, sha, rel)
					}
					s.Hub.Publish(realtime.Event{Type: "message", ChatID: sv.ChatID, MessageID: sv.ID})
					s.afterCSReply(r.Context(), cid, a.ID, sv.ID)
				}
			}
		}
	}
	if sent == 0 {
		msgErr := "gagal meneruskan pesan"
		if lastErr != nil {
			msgErr += ": " + lastErr.Error()
		}
		writeErr(w, http.StatusBadGateway, msgErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "sent": sent})
}
