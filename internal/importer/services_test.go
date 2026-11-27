package importer

import (
	"strings"
	"testing"
)

func TestParseCommaWithAliasesAndBOM(t *testing.T) {
	csv := "\xef\xbb\xbfPelanggan,ID Layanan,Jenis,Bandwidth,Lokasi,IP,Perangkat,Catatan,PIC,Telp PIC\n" +
		"PT Maju,DIA-001,Dedicated,100 Mbps,Jakarta,10.0.0.2,Cisco 2960,\"catatan, koma\",Budi,0812\n" +
		"PT Maju,DIA-002,Broadband,50 Mbps,Bekasi,,,,,\n"
	rows, lines, errs, err := ParseServices(strings.NewReader(csv))
	if err != nil || len(errs) != 0 || len(rows) != 2 {
		t.Fatalf("rows=%d errs=%v err=%v", len(rows), errs, err)
	}
	r := rows[0]
	if r.Customer != "PT Maju" || r.Code != "DIA-001" || r.Kind != "Dedicated" || r.Bandwidth != "100 Mbps" ||
		r.Location != "Jakarta" || r.IPAddress != "10.0.0.2" || r.Device != "Cisco 2960" || r.Notes != "catatan, koma" ||
		r.PICName != "Budi" || r.PICPhone != "0812" {
		t.Errorf("baris 1 salah: %+v", r)
	}
	if lines[0] != 2 || lines[1] != 3 {
		t.Errorf("nomor baris: %v", lines)
	}
}

func TestParseSemicolonAndTab(t *testing.T) {
	for name, sep := range map[string]string{"titik koma": ";", "tab": "\t"} {
		csv := "customer" + sep + "code" + sep + "lokasi\nCV A" + sep + "X1" + sep + "Depok\n"
		rows, _, errs, err := ParseServices(strings.NewReader(csv))
		if err != nil || len(errs) != 0 || len(rows) != 1 || rows[0].Location != "Depok" {
			t.Errorf("%s: rows=%v errs=%v err=%v", name, rows, errs, err)
		}
	}
}

func TestParseRowErrorsAndDuplicates(t *testing.T) {
	csv := "customer,code,aktif\n" +
		"PT A,S1,ya\n" +
		",S2,\n" + // tanpa pelanggan
		"PT A,,\n" + // tanpa ID
		"PT B,s1,\n" + // ganda (beda huruf besar/kecil)
		"PT C,S3,mungkin\n" + // nilai aktif aneh
		"\n" + // baris kosong dilewati
		"PT D,S4,tidak\n"
	rows, _, errs, err := ParseServices(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Code != "S1" || rows[1].Code != "S4" {
		t.Fatalf("baris valid: %+v", rows)
	}
	if rows[0].Active == nil || !*rows[0].Active || rows[1].Active == nil || *rows[1].Active {
		t.Errorf("kolom aktif: %v %v", rows[0].Active, rows[1].Active)
	}
	if len(errs) != 4 {
		t.Fatalf("errs = %+v", errs)
	}
	if errs[0].Line != 3 || errs[1].Line != 4 || errs[2].Line != 5 || errs[3].Line != 6 {
		t.Errorf("nomor baris galat: %+v", errs)
	}
	if !strings.Contains(errs[2].Msg, "ganda") {
		t.Errorf("pesan duplikat: %s", errs[2].Msg)
	}
}

func TestParseHeaderErrors(t *testing.T) {
	for name, csv := range map[string]string{
		"kosong":         "",
		"tanpa customer": "code,lokasi\nS1,x\n",
		"tanpa code":     "customer,lokasi\nA,x\n",
		"bukan utf8":     "customer,code\n\xff\xfe,S1\n",
	} {
		if _, _, _, err := ParseServices(strings.NewReader(csv)); err == nil {
			t.Errorf("%s: harus galat", name)
		}
	}
}

func TestParseLimits(t *testing.T) {
	var b strings.Builder
	b.WriteString("customer,code\n")
	for i := 0; i < MaxRows+1; i++ {
		b.WriteString("PT,S" + strings.Repeat("x", 0) + itoa(i) + "\n")
	}
	if _, _, _, err := ParseServices(strings.NewReader(b.String())); err == nil {
		t.Error("lebih dari MaxRows harus ditolak")
	}
	long := "customer,code,lokasi\nPT,S1," + strings.Repeat("x", MaxFieldLen+1) + "\n"
	_, _, errs, _ := ParseServices(strings.NewReader(long))
	if len(errs) != 1 {
		t.Errorf("field terlalu panjang: %v", errs)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for ; i > 0; i /= 10 {
		d = append([]byte{byte('0' + i%10)}, d...)
	}
	return string(d)
}
