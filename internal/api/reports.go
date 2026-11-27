package api

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"time"

	"wa-ticketing/internal/model"
)

const maxReportDays = 366

// reportRange: from/to wajib terisi; bila kosong, 30 hari terakhir (zona waktu aplikasi).
func (s *Server) reportRange(r *http.Request) (from, to time.Time, err error) {
	f, t, err := s.dateRange(r)
	if err != nil {
		return from, to, err
	}
	now := time.Now().In(s.Loc)
	if t == nil {
		d := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.Loc).AddDate(0, 0, 1)
		t = &d
	}
	if f == nil {
		d := t.AddDate(0, 0, -30)
		f = &d
	}
	if t.Sub(*f) > maxReportDays*24*time.Hour {
		return from, to, fmt.Errorf("rentang laporan maksimal %d hari", maxReportDays)
	}
	return *f, *t, nil
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	from, to, err := s.reportRange(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rep, err := s.Store.Report(r.Context(), from, to, s.Loc.String())
	if err != nil {
		s.ticketErr(w, err, "laporan gagal")
		return
	}
	rep.From = from.In(s.Loc).Format("2006-01-02")
	rep.To = to.AddDate(0, 0, -1).In(s.Loc).Format("2006-01-02")
	writeJSON(w, http.StatusOK, rep)
}

// csvSafe mencegah injeksi rumus saat CSV dibuka di spreadsheet.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func secs(p *float64) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%.0f", *p)
}

func (s *Server) handleReportCSV(w http.ResponseWriter, r *http.Request, _ *model.Agent) {
	from, to, err := s.reportRange(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := s.Store.ExportTickets(r.Context(), from, to, s.Loc.String())
	if err != nil {
		s.ticketErr(w, err, "ekspor gagal")
		return
	}
	name := fmt.Sprintf("tiket_%s_%s.csv", from.In(s.Loc).Format("20060102"), to.AddDate(0, 0, -1).In(s.Loc).Format("20060102"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte("\xef\xbb\xbf")) // BOM agar Excel membaca UTF-8
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"nomor", "dibuat", "judul", "status", "prioritas", "kategori", "pelanggan", "layanan", "chat",
		"dibuat_oleh", "penanggung_jawab", "dieskalasi", "respons_pertama_detik", "selesai_detik"})
	for _, x := range rows {
		esc := "tidak"
		if x.Escalated {
			esc = "ya"
		}
		_ = cw.Write([]string{x.Number, x.CreatedAt, csvSafe(x.Title), x.Status, x.Priority, csvSafe(x.Category), csvSafe(x.Customers),
			csvSafe(x.Services), csvSafe(x.Chat), csvSafe(x.CreatedBy), csvSafe(x.Assignee), esc, secs(x.FirstResponseSec), secs(x.ResolutionSec)})
	}
	cw.Flush()
}
