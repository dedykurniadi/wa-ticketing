// Package importer mengurai berkas impor (CSV layanan pelanggan) tanpa menyentuh database.
package importer

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"wa-ticketing/internal/model"
)

const (
	MaxRows     = 5000
	MaxFieldLen = 200
	MaxNotesLen = 1000
)

// RowError menunjuk baris (nomor baris di berkas, header = 1) yang ditolak.
type RowError struct {
	Line int    `json:"line"`
	Msg  string `json:"msg"`
}

// alias nama kolom (huruf kecil, spasi/strip jadi garis bawah) -> kolom baku
var aliases = map[string]string{
	"customer": "customer", "pelanggan": "customer", "nama_pelanggan": "customer", "customer_name": "customer",
	"code": "code", "service_id": "code", "id_layanan": "code", "id_sirkuit": "code", "circuit_id": "code", "sirkuit": "code", "id": "code",
	"kind": "kind", "jenis": "kind", "type": "kind", "tipe": "kind", "layanan": "kind", "service": "kind",
	"bandwidth": "bandwidth", "bw": "bandwidth", "kapasitas": "bandwidth",
	"location": "location", "lokasi": "location", "alamat": "location", "pop": "location",
	"ip": "ip_address", "ip_address": "ip_address", "alamat_ip": "ip_address",
	"device": "device", "perangkat": "device",
	"notes": "notes", "catatan": "notes", "keterangan": "notes",
	"pic": "pic_name", "pic_name": "pic_name", "nama_pic": "pic_name",
	"pic_phone": "pic_phone", "telp_pic": "pic_phone", "no_pic": "pic_phone", "hp_pic": "pic_phone",
	"active": "active", "aktif": "active", "status": "active",
}

func normHeader(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	h = strings.NewReplacer(" ", "_", "-", "_", ".", "_").Replace(h)
	return aliases[h]
}

// ParseServices membaca CSV (pemisah koma, titik koma, atau tab; BOM UTF-8 diabaikan).
// Baris tidak valid dikembalikan di errs dan dilewati; baris valid tetap diproses.
func ParseServices(r io.Reader) (rows []model.ServiceInput, lines []int, errs []RowError, err error) {
	raw, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return nil, nil, nil, err
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(raw) {
		return nil, nil, nil, errors.New("berkas bukan UTF-8 (simpan CSV sebagai UTF-8)")
	}
	first, _ := bufio.NewReader(bytes.NewReader(raw)).ReadString('\n')
	cr := csv.NewReader(bytes.NewReader(raw))
	cr.Comma = detectDelimiter(first)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	cr.TrimLeadingSpace = true

	header, err := cr.Read()
	if err != nil {
		return nil, nil, nil, errors.New("berkas kosong atau header tidak terbaca")
	}
	col := map[string]int{}
	for i, h := range header {
		if k := normHeader(h); k != "" {
			if _, dup := col[k]; !dup {
				col[k] = i
			}
		}
	}
	if _, ok := col["customer"]; !ok {
		return nil, nil, nil, errors.New("kolom wajib 'customer' (atau 'pelanggan') tidak ada di header")
	}
	if _, ok := col["code"]; !ok {
		return nil, nil, nil, errors.New("kolom wajib 'code' (atau 'id_layanan', 'service_id') tidak ada di header")
	}

	get := func(rec []string, k string) string {
		i, ok := col[k]
		if !ok || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}
	seen := map[string]int{} // code (huruf kecil) -> baris pertama
	for {
		rec, rerr := cr.Read()
		if rerr == io.EOF {
			break
		}
		line, _ := cr.FieldPos(0)
		if rerr != nil {
			errs = append(errs, RowError{Line: line, Msg: "baris tidak terbaca: " + rerr.Error()})
			continue
		}
		if len(rows)+len(errs) >= MaxRows {
			return nil, nil, nil, fmt.Errorf("terlalu banyak baris (maks %d)", MaxRows)
		}
		if isBlank(rec) {
			continue
		}
		in := model.ServiceInput{
			Customer: get(rec, "customer"), Code: get(rec, "code"), Kind: get(rec, "kind"),
			Bandwidth: get(rec, "bandwidth"), Location: get(rec, "location"), IPAddress: get(rec, "ip_address"),
			Device: get(rec, "device"), Notes: get(rec, "notes"), PICName: get(rec, "pic_name"), PICPhone: get(rec, "pic_phone"),
		}
		if v := strings.ToLower(get(rec, "active")); v != "" {
			switch v {
			case "1", "true", "ya", "y", "aktif", "active", "yes":
				t := true
				in.Active = &t
			case "0", "false", "tidak", "n", "nonaktif", "inactive", "no":
				f := false
				in.Active = &f
			default:
				errs = append(errs, RowError{Line: line, Msg: "nilai aktif tidak dikenal: " + v})
				continue
			}
		}
		if msg := ValidateService(in); msg != "" {
			errs = append(errs, RowError{Line: line, Msg: msg})
			continue
		}
		key := strings.ToLower(in.Code)
		if prev, dup := seen[key]; dup {
			errs = append(errs, RowError{Line: line, Msg: fmt.Sprintf("ID layanan %q ganda (sudah ada di baris %d)", in.Code, prev)})
			continue
		}
		seen[key] = line
		rows = append(rows, in)
		lines = append(lines, line)
	}
	return rows, lines, errs, nil
}

// ValidateService dipakai juga oleh API form; mengembalikan pesan galat atau "".
func ValidateService(in model.ServiceInput) string {
	if strings.TrimSpace(in.Customer) == "" {
		return "nama pelanggan wajib diisi"
	}
	if strings.TrimSpace(in.Code) == "" {
		return "ID layanan wajib diisi"
	}
	for name, v := range map[string]string{"pelanggan": in.Customer, "ID layanan": in.Code, "jenis": in.Kind,
		"bandwidth": in.Bandwidth, "lokasi": in.Location, "IP": in.IPAddress, "perangkat": in.Device,
		"nama PIC": in.PICName, "telp PIC": in.PICPhone} {
		if utf8.RuneCountInString(v) > MaxFieldLen {
			return fmt.Sprintf("%s terlalu panjang (maks %d karakter)", name, MaxFieldLen)
		}
	}
	if utf8.RuneCountInString(in.Notes) > MaxNotesLen {
		return fmt.Sprintf("catatan terlalu panjang (maks %d karakter)", MaxNotesLen)
	}
	return ""
}

func detectDelimiter(headerLine string) rune {
	best, bestN := ',', strings.Count(headerLine, ",")
	for _, d := range []rune{';', '\t'} {
		if n := strings.Count(headerLine, string(d)); n > bestN {
			best, bestN = d, n
		}
	}
	return best
}

func isBlank(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}
