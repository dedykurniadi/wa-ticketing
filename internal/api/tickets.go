package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wa-ticketing/internal/model"
	"wa-ticketing/internal/realtime"
)

const (
	maxTitleRunes = 200
	maxDescRunes  = 4000
	maxTicketMsgs = 50
)

var (
	validStatus   = map[string]bool{"open": true, "in_progress": true, "escalated": true, "resolved": true, "closed": true}
	validPriority = map[string]bool{"low": true, "normal": true, "high": true, "urgent": true}
)

func ticketID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeErr(w, http.StatusBadRequest, "id tiket tidak valid")
		return 0, false
	}
	return id, true
}

func (s *Server) ticketErr(w http.ResponseWriter, err error, what string) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		writeErr(w, http.StatusNotFound, "tiket tidak ditemukan")
	case errors.Is(err, model.ErrBadMessages), errors.Is(err, model.ErrNoteRequired),
		errors.Is(err, model.ErrBadAgent), errors.Is(err, model.ErrBadCategory),
		errors.Is(err, model.ErrEndMsgRequired), errors.Is(err, model.ErrBadEndMessage):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, model.ErrBadTransition), errors.Is(err, model.ErrNotEscalated):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		s.log().Error(what, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
	}
}

func (s *Server) handleTicketCategories(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	cats, err := s.Store.TicketCategories(r.Context())
	if err != nil {
		s.ticketErr(w, err, "kategori tiket gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"categories": cats})
}

func (s *Server) handleTickets(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	st := r.URL.Query().Get("status")
	if st != "" && st != "active" && !validStatus[st] {
		writeErr(w, http.StatusBadRequest, "status tidak valid")
		return
	}
	prio := r.URL.Query().Get("priority")
	if prio != "" && !validPriority[prio] {
		writeErr(w, http.StatusBadRequest, "prioritas tidak valid")
		return
	}
	var mineID int64
	if r.URL.Query().Get("mine") == "1" {
		mineID = a.ID
	}
	ts, err := s.Store.ListTickets(r.Context(), model.TicketQuery{
		Status:   st,
		Priority: prio,
		ChatID:   int64Param(r, "chat_id"),
		Q:        r.URL.Query().Get("q"),
		Limit:    intParam(r, "limit", 100, 1, 500),

		ServiceID:     int64Param(r, "service_id"),
		MineAgentID:   mineID,
		OnlyEscalated: a.Role == model.RoleNOC,
		ViewerID:      a.ID,
	})
	if err != nil {
		s.ticketErr(w, err, "daftar tiket gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": ts})
}

func (s *Server) handleTicket(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	d, err := s.Store.TicketDetail(r.Context(), id, a.ID)
	if err != nil {
		s.ticketErr(w, err, "ambil tiket gagal")
		return
	}
	if a.Role == model.RoleNOC && d.EscalatedAt == nil {
		writeErr(w, http.StatusNotFound, "tiket tidak ditemukan") // NOC hanya melihat tiket yang dieskalasi
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// visibleTicket memuat tiket dan menerapkan aturan NOC (hanya yang pernah dieskalasi).
func (s *Server) visibleTicket(w http.ResponseWriter, r *http.Request, a *model.Agent) (*model.Ticket, bool) {
	id, ok := ticketID(w, r)
	if !ok {
		return nil, false
	}
	t, err := s.Store.GetTicket(r.Context(), id)
	if err != nil {
		s.ticketErr(w, err, "ambil tiket gagal")
		return nil, false
	}
	if a.Role == model.RoleNOC && t.EscalatedAt == nil {
		writeErr(w, http.StatusNotFound, "tiket tidak ditemukan")
		return nil, false
	}
	return t, true
}

func (s *Server) handleTicketCreate(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	var in struct {
		ChatID      int64   `json:"chat_id"`
		Title       string  `json:"title"`
		Description string  `json:"description"`
		Priority    string  `json:"priority"`
		CategoryID  *int    `json:"category_id"`
		MessageIDs  []int64 `json:"message_ids"`
		ServiceIDs  []int64 `json:"service_ids"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if in.Priority == "" {
		in.Priority = "normal"
	}
	switch {
	case in.ChatID < 1:
		writeErr(w, http.StatusBadRequest, "chat_id wajib")
		return
	case in.Title == "":
		writeErr(w, http.StatusBadRequest, "judul wajib diisi")
		return
	case utf8.RuneCountInString(in.Title) > maxTitleRunes:
		writeErr(w, http.StatusBadRequest, "judul terlalu panjang (maks 200 karakter)")
		return
	case utf8.RuneCountInString(in.Description) > maxDescRunes:
		writeErr(w, http.StatusBadRequest, "deskripsi terlalu panjang (maks 4000 karakter)")
		return
	case !validPriority[in.Priority]:
		writeErr(w, http.StatusBadRequest, "prioritas tidak valid")
		return
	case len(in.MessageIDs) == 0:
		writeErr(w, http.StatusBadRequest, "pilih minimal satu pesan")
		return
	case len(in.MessageIDs) > maxTicketMsgs:
		writeErr(w, http.StatusBadRequest, "terlalu banyak pesan (maks 50)")
		return
	case len(in.ServiceIDs) > 20:
		writeErr(w, http.StatusBadRequest, "terlalu banyak layanan (maks 20)")
		return
	}
	if _, err := s.Store.GetChat(r.Context(), in.ChatID); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "chat tidak ditemukan")
			return
		}
		s.ticketErr(w, err, "ambil chat gagal")
		return
	}
	t, err := s.Store.CreateTicket(r.Context(), model.NewTicket{
		ChatID: in.ChatID, Title: in.Title, Description: in.Description, Priority: in.Priority,
		CategoryID: in.CategoryID, MessageIDs: in.MessageIDs, ServiceIDs: in.ServiceIDs, AgentID: a.ID, Year: time.Now().In(s.Loc).Year(),
	})
	if err != nil {
		s.ticketErr(w, err, "buat tiket gagal")
		return
	}
	s.publishTicket(t.ChatID, t.ID, in.MessageIDs, false)
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleTicketUpdate(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	var in struct {
		Title      *string `json:"title"`
		Priority   *string `json:"priority"`
		CategoryID *int    `json:"category_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" || utf8.RuneCountInString(t) > maxTitleRunes {
			writeErr(w, http.StatusBadRequest, "judul wajib diisi (maks 200 karakter)")
			return
		}
		in.Title = &t
	}
	if in.Priority != nil && !validPriority[*in.Priority] {
		writeErr(w, http.StatusBadRequest, "prioritas tidak valid")
		return
	}
	t, err := s.Store.UpdateTicket(r.Context(), id, a.ID, model.TicketPatch{
		Title: in.Title, Priority: in.Priority, CategoryID: in.CategoryID})
	if err != nil {
		s.ticketErr(w, err, "ubah tiket gagal")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "tickets", ChatID: t.ChatID, TicketID: t.ID, NOC: t.EscalatedAt != nil})
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTicketDelete(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	del, err := s.Store.DeleteTicket(r.Context(), id)
	if err != nil {
		s.ticketErr(w, err, "hapus tiket gagal")
		return
	}
	s.log().Info("tiket dihapus", "ticket_id", id, "chat_id", del.ChatID, "by", a.Username)
	s.publishTicket(del.ChatID, id, del.MessageIDs, del.Escalated)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTicketLink(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	var in struct {
		MessageIDs []int64 `json:"message_ids"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.MessageIDs) == 0 || len(in.MessageIDs) > maxTicketMsgs {
		writeErr(w, http.StatusBadRequest, "pilih 1-50 pesan")
		return
	}
	if err := s.Store.LinkTicketMessages(r.Context(), id, in.MessageIDs, a.ID); err != nil {
		s.ticketErr(w, err, "tautkan pesan gagal")
		return
	}
	t, err := s.Store.GetTicket(r.Context(), id)
	if err != nil {
		s.ticketErr(w, err, "ambil tiket gagal")
		return
	}
	s.publishTicket(t.ChatID, t.ID, in.MessageIDs, t.EscalatedAt != nil)
	writeJSON(w, http.StatusOK, t)
}

// publishTicket memberi tahu UI: daftar tiket berubah dan pesan terkait perlu digambar ulang.
func (s *Server) publishTicket(chatID, ticketID int64, msgIDs []int64, noc bool) {
	s.Hub.Publish(realtime.Event{Type: "tickets", ChatID: chatID, TicketID: ticketID, NOC: noc})
	for _, id := range msgIDs {
		s.Hub.Publish(realtime.Event{Type: "updated", ChatID: chatID, MessageID: id})
	}
}
