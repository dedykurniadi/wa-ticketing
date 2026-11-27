package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"wa-ticketing/internal/model"
	"wa-ticketing/internal/realtime"
)

func (s *Server) contactErr(w http.ResponseWriter, err error, what string) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		writeErr(w, http.StatusNotFound, "kontak tidak ditemukan")
	case errors.Is(err, model.ErrBadContact):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, model.ErrForbiddenNote):
		writeErr(w, http.StatusForbidden, "akses ditolak")
	default:
		s.log().Error(what, "err", err)
		writeErr(w, http.StatusInternalServerError, "kesalahan server")
	}
}

func (s *Server) handleContactDetail(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	jid := strings.TrimSpace(r.PathValue("jid"))
	d, err := s.Store.GetContactDetail(r.Context(), jid, a.ID)
	if err != nil {
		s.contactErr(w, err, "detail kontak gagal")
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleContactUpdate(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	jid := strings.TrimSpace(r.PathValue("jid"))
	var in model.ContactPatch
	if !readJSON(w, r, &in) {
		return
	}
	if utf8.RuneCountInString(in.Name) > 120 || utf8.RuneCountInString(in.Email) > 160 ||
		utf8.RuneCountInString(in.City) > 100 || utf8.RuneCountInString(in.Bio) > 1000 {
		writeErr(w, http.StatusBadRequest, "panjang teks melebihi batas")
		return
	}
	d, err := s.Store.UpdateContact(r.Context(), jid, in)
	if err != nil {
		s.contactErr(w, err, "perbarui kontak gagal")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "chats"})
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleContactDelete(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	jid := strings.TrimSpace(r.PathValue("jid"))
	if err := s.Store.DeleteContact(r.Context(), jid); err != nil {
		s.contactErr(w, err, "hapus kontak gagal")
		return
	}
	s.Hub.Publish(realtime.Event{Type: "chats"})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleContactNoteCreate(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	jid := strings.TrimSpace(r.PathValue("jid"))
	var in struct {
		Body string `json:"body"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.Body)) > 2000 {
		writeErr(w, http.StatusBadRequest, "catatan maksimal 2000 karakter")
		return
	}
	n, err := s.Store.AddContactNote(r.Context(), jid, a.ID, in.Body)
	if err != nil {
		s.contactErr(w, err, "tambah catatan kontak gagal")
		return
	}
	writeJSON(w, http.StatusCreated, n)
}

func (s *Server) handleContactNoteDelete(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	jid := strings.TrimSpace(r.PathValue("jid"))
	nid, err := strconv.ParseInt(r.PathValue("noteId"), 10, 64)
	if err != nil || nid < 1 {
		writeErr(w, http.StatusBadRequest, "id catatan tidak valid")
		return
	}
	if err := s.Store.DeleteContactNote(r.Context(), jid, nid, a.ID, a.Role == model.RoleAdmin); err != nil {
		s.contactErr(w, err, "hapus catatan kontak gagal")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleContactOpenChat(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	jid := strings.TrimSpace(r.PathValue("jid"))
	c, err := s.Store.EnsureContactChat(r.Context(), jid)
	if err != nil {
		s.contactErr(w, err, "buka chat kontak gagal")
		return
	}
	writeJSON(w, http.StatusOK, c)
}
