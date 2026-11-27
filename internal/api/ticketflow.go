package api

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"wa-ticketing/internal/model"
	"wa-ticketing/internal/realtime"
)

const maxThreadRunes = 4000

func (s *Server) publishTicketChange(t *model.Ticket) {
	s.Hub.Publish(realtime.Event{
		Type:     "tickets",
		ChatID:   t.ChatID,
		TicketID: t.ID,
		NOC:      t.EscalatedAt != nil || t.Status == "escalated",
	})
}

func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	as, err := s.Store.ListHelpdeskAgents(r.Context())
	if err != nil {
		s.ticketErr(w, err, "daftar agen gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": as})
}

// handleTicketStatus: perubahan status sesuai alur. Eskalasi wajib menyertakan catatan.
// Menyelesaikan/menutup tiket tereskalasi mewajibkan end_message_id jika belum ditandai.
func (s *Server) handleTicketStatus(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	var in struct {
		Status       string `json:"status"`
		Note         string `json:"note"`
		EndMessageID *int64 `json:"end_message_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Note = strings.TrimSpace(in.Note)
	if !validStatus[in.Status] {
		writeErr(w, http.StatusBadRequest, "status tidak valid")
		return
	}
	if utf8.RuneCountInString(in.Note) > 2000 {
		writeErr(w, http.StatusBadRequest, "catatan terlalu panjang (maks 2000 karakter)")
		return
	}
	if in.EndMessageID != nil && *in.EndMessageID < 1 {
		in.EndMessageID = nil
	}
	t, err := s.Store.ChangeTicketStatus(r.Context(), id, a.ID, in.Status, in.Note, in.EndMessageID)
	if err != nil {
		s.ticketErr(w, err, "ubah status gagal")
		return
	}
	s.publishTicketChange(t)
	if in.Status == "escalated" {
		s.Hub.Publish(realtime.Event{Type: "thread", TicketID: t.ID, NOC: true})
	}
	s.Hub.Publish(realtime.Event{Type: "updated", ChatID: t.ChatID, TicketID: t.ID}) // lencana status pada pesan
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTicketEndMessage(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	var in struct {
		EndMessageID *int64 `json:"end_message_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.EndMessageID != nil && *in.EndMessageID < 1 {
		in.EndMessageID = nil
	}
	t, err := s.Store.SetTicketEndMessage(r.Context(), id, a.ID, in.EndMessageID)
	if err != nil {
		s.ticketErr(w, err, "atur batas akhir chat gagal")
		return
	}
	s.publishTicketChange(t)
	s.Hub.Publish(realtime.Event{Type: "updated", ChatID: t.ChatID, TicketID: t.ID})
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTicketChat(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	t, ok := s.visibleTicket(w, r, a)
	if !ok {
		return
	}
	from, to, err := s.dateRange(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	around := int64Param(r, "around_id")
	if around == 0 {
		around = int64Param(r, "around")
	}
	page, err := s.Store.TicketChatMessages(r.Context(), t.ID, model.MessageQuery{
		From:     from,
		To:       to,
		BeforeID: int64Param(r, "before"),
		AfterID:  int64Param(r, "after"),
		AroundID: around,
		Query:    strings.TrimSpace(r.URL.Query().Get("q")),
		Limit:    intParam(r, "limit", 100, 1, 500),
	}, a.Role == model.RoleNOC)
	if err != nil {
		s.ticketErr(w, err, "ambil chat tiket gagal")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleTicketAssign(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	var in struct {
		AssigneeID *int64 `json:"assignee_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.AssigneeID != nil && *in.AssigneeID < 1 {
		in.AssigneeID = nil
	}
	t, err := s.Store.SetAssignee(r.Context(), id, a.ID, in.AssigneeID)
	if err != nil {
		s.ticketErr(w, err, "assign gagal")
		return
	}
	s.publishTicketChange(t)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleCollabAdd(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	var in struct {
		AgentID int64 `json:"agent_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.AgentID < 1 {
		writeErr(w, http.StatusBadRequest, "agent_id wajib")
		return
	}
	t, err := s.Store.AddCollaborator(r.Context(), id, a.ID, in.AgentID)
	if err != nil {
		s.ticketErr(w, err, "tambah kolaborator gagal")
		return
	}
	s.publishTicketChange(t)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleCollabRemove(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	id, ok := ticketID(w, r)
	if !ok {
		return
	}
	agentID, err := strconv.ParseInt(r.PathValue("agent"), 10, 64)
	if err != nil || agentID < 1 {
		writeErr(w, http.StatusBadRequest, "id agen tidak valid")
		return
	}
	t, err := s.Store.RemoveCollaborator(r.Context(), id, a.ID, agentID)
	if err != nil {
		s.ticketErr(w, err, "hapus kolaborator gagal")
		return
	}
	s.publishTicketChange(t)
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTicketEvents(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	t, ok := s.visibleTicket(w, r, a)
	if !ok {
		return
	}
	evs, err := s.Store.TicketEvents(r.Context(), t.ID)
	if err != nil {
		s.ticketErr(w, err, "riwayat tiket gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evs})
}

func (s *Server) handleThread(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	t, ok := s.visibleTicket(w, r, a)
	if !ok {
		return
	}
	ms, err := s.Store.ThreadMessages(r.Context(), t.ID, int64Param(r, "after"), intParam(r, "limit", 200, 1, 500))
	if err != nil {
		s.ticketErr(w, err, "chat privat gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": ms, "enabled": t.EscalatedAt != nil})
}

func (s *Server) handleThreadPost(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	t, ok := s.visibleTicket(w, r, a)
	if !ok {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Body = strings.TrimSpace(in.Body)
	if in.Body == "" {
		writeErr(w, http.StatusBadRequest, "pesan kosong")
		return
	}
	if utf8.RuneCountInString(in.Body) > maxThreadRunes {
		writeErr(w, http.StatusBadRequest, "pesan terlalu panjang (maks 4000 karakter)")
		return
	}
	m, err := s.Store.AddThreadMessage(r.Context(), t.ID, a.ID, in.Body)
	if err != nil {
		s.ticketErr(w, err, "kirim chat privat gagal")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "thread", TicketID: t.ID, NOC: true})
	writeJSON(w, http.StatusCreated, m)
}

func (s *Server) handleThreadRead(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	t, ok := s.visibleTicket(w, r, a)
	if !ok {
		return
	}
	if err := s.Store.MarkThreadRead(r.Context(), t.ID, a.ID); err != nil {
		s.ticketErr(w, err, "tandai dibaca gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
