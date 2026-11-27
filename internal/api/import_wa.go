package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"wa-ticketing/internal/model"
	"wa-ticketing/internal/wabackup"
)

type importWARequest struct {
	ZipPath string `json:"zip_path"`
	KeyHex  string `json:"key_hex"`
	Since   string `json:"since,omitempty"`
	Until   string `json:"until,omitempty"`
}

func (s *Server) handleAdminImportWA(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if s.ImportMgr == nil {
		s.ImportMgr = wabackup.NewManager()
	}

	var req importWARequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "format permintaan json tidak valid")
		return
	}

	req.ZipPath = strings.TrimSpace(req.ZipPath)
	req.KeyHex = strings.TrimSpace(req.KeyHex)
	if req.ZipPath == "" {
		writeErr(w, http.StatusBadRequest, "path berkas zip di server wajib diisi")
		return
	}
	if req.KeyHex == "" {
		writeErr(w, http.StatusBadRequest, "kunci 64-hex WhatsApp wajib diisi")
		return
	}

	cfg := wabackup.RunnerConfig{
		ZipPath: req.ZipPath,
		KeyHex:  req.KeyHex,
		Since:   req.Since,
		Until:   req.Until,
		Loc:     s.Loc,
		Store:   s.Store,
		Disk:    s.Disk,
	}

	state, err := s.ImportMgr.Start(cfg)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}

	writeJSON(w, http.StatusAccepted, state)
}

func (s *Server) handleAdminImportWAStatus(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if s.ImportMgr == nil {
		s.ImportMgr = wabackup.NewManager()
	}

	st := s.ImportMgr.Status()
	if st == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "idle",
		})
		return
	}

	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleAdminImportWACancel(w http.ResponseWriter, r *http.Request, a *model.Agent) {
	if s.ImportMgr == nil {
		s.ImportMgr = wabackup.NewManager()
	}

	cancelled := s.ImportMgr.Cancel()
	writeJSON(w, http.StatusOK, map[string]any{
		"cancelled": cancelled,
	})
}
