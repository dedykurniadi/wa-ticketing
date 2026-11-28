package api

import (
	"net/http"
	"strings"

	"wa-ticketing/internal/model"
)

func (s *Server) checkEvolution(w http.ResponseWriter) bool {
	if s.Evolution == nil {
		writeErr(w, http.StatusServiceUnavailable, "Evolution API belum terhubung atau belum dikonfigurasi")
		return false
	}
	return true
}

func (s *Server) handleListWhatsAppInstances(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	instances, err := s.Evolution.FetchInstances(r.Context())
	if err != nil {
		s.log().Error("ambil daftar instance evolution gagal", "err", err)
		writeErr(w, http.StatusBadGateway, "gagal menghubungi Evolution API: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instances":       instances,
		"active_instance": s.Evolution.ActiveInstance(),
	})
}

func (s *Server) handleCreateWhatsAppInstance(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "nama instance wajib diisi (contoh: wa-cs, wa-support)")
		return
	}

	qr, err := s.Evolution.CreateInstance(r.Context(), name)
	if err != nil {
		s.log().Error("buat instance evolution gagal", "name", name, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal membuat instance: "+err.Error())
		return
	}

	// Otomatis pasang webhook WATI ke instance tersebut
	if s.WebhookURL != "" {
		if werr := s.Evolution.ConfigureWebhook(r.Context(), name, s.WebhookURL, s.WebhookSecret); werr != nil {
			s.log().Warn("auto configure webhook gagal saat buat instance", "name", name, "err", werr)
		} else {
			s.log().Info("webhook terpasang otomatis ke instance baru", "name", name, "url", s.WebhookURL)
		}
	}

	// Jadikan instance baru ini sebagai instance aktif jika belum ada instance aktif
	if s.Evolution.ActiveInstance() == "" {
		s.Evolution.SetActiveInstance(name)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"name":            name,
		"qr":              qr,
		"active_instance": s.Evolution.ActiveInstance(),
	})
}

func (s *Server) handleGetWhatsAppInstanceQR(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "nama instance tidak valid")
		return
	}

	state, err := s.Evolution.ConnectionState(r.Context(), name)
	if err != nil {
		s.log().Warn("cek status koneksi instance gagal", "name", name, "err", err)
	}
	if state == "open" {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "open",
			"name":   name,
		})
		return
	}

	qr, err := s.Evolution.ConnectInstance(r.Context(), name)
	if err != nil {
		s.log().Error("ambil qr connect instance gagal", "name", name, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal mengambil QR code: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": state,
		"name":   name,
		"qr":     qr,
	})
}

func (s *Server) handleGetWhatsAppInstanceStatus(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = s.Evolution.ActiveInstance()
	}
	state, err := s.Evolution.ConnectionState(r.Context(), name)
	if err != nil {
		s.log().Error("cek status koneksi instance gagal", "name", name, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal mengecek status: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": state,
		"name":   name,
	})
}

func (s *Server) handleSetActiveWhatsAppInstance(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "nama instance tidak valid")
		return
	}

	s.Evolution.SetActiveInstance(name)

	// Pastikan webhook terkonfigurasi untuk instance aktif ini
	var webhookErr string
	if s.WebhookURL != "" {
		if err := s.Evolution.ConfigureWebhook(r.Context(), name, s.WebhookURL, s.WebhookSecret); err != nil {
			s.log().Warn("gagal konfigurasi webhook", "name", name, "err", err)
			webhookErr = err.Error()
		} else {
			s.log().Info("webhook berhasil dikonfigurasi untuk instance", "name", name, "url", s.WebhookURL)
		}
	}

	// Trigger sinkronisasi jika syncer aktif
	if s.Syncer != nil {
		s.Syncer.Start()
	}

	res := map[string]any{
		"active_instance": name,
		"status":          "ok",
	}
	if webhookErr != "" {
		res["webhook_warning"] = webhookErr
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLogoutWhatsAppInstance(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "nama instance tidak valid")
		return
	}

	if err := s.Evolution.LogoutInstance(r.Context(), name); err != nil {
		s.log().Error("logout instance gagal", "name", name, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal logout instance: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "logged_out",
		"message": "berhasil logout dari WhatsApp",
	})
}

func (s *Server) handleDeleteWhatsAppInstance(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	if !s.checkEvolution(w) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		writeErr(w, http.StatusBadRequest, "nama instance tidak valid")
		return
	}

	if err := s.Evolution.DeleteInstance(r.Context(), name); err != nil {
		s.log().Error("hapus instance gagal", "name", name, "err", err)
		writeErr(w, http.StatusBadGateway, "gagal menghapus instance: "+err.Error())
		return
	}

	if strings.EqualFold(s.Evolution.ActiveInstance(), name) {
		s.Evolution.SetActiveInstance("")
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "deleted",
		"message": "instance berhasil dihapus",
	})
}
