package wabackup

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// testdata/msgstore.db.crypt15 dibuat oleh wa-crypt-tools (waencrypt --type 15), jadi tes ini
// memeriksa kecocokan dengan implementasi referensi, bukan sekadar bolak-balik buatan sendiri.
func TestDecryptMatchesReference(t *testing.T) {
	keyHex, _ := os.ReadFile("testdata/key.hex")
	key, err := ParseKey(string(keyHex))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := os.Open("testdata/msgstore.db.crypt15")
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	var out bytes.Buffer
	if err := Decrypt(enc, key, &out); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile("testdata/msgstore.db")
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("hasil beda dengan sumber (%d vs %d byte)", out.Len(), len(want))
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("SQLite format 3\x00")) {
		t.Error("bukan SQLite")
	}
}

func TestDecryptWrongKeyAndCorrupt(t *testing.T) {
	enc, _ := os.ReadFile("testdata/msgstore.db.crypt15")
	bad := bytes.Repeat([]byte{7}, 32)
	if err := Decrypt(bytes.NewReader(enc), bad, &bytes.Buffer{}); err == nil {
		t.Error("kunci salah harus galat")
	}
	keyHex, _ := os.ReadFile("testdata/key.hex")
	key, _ := ParseKey(string(keyHex))
	cor := append([]byte{}, enc...)
	cor[len(cor)/2] ^= 0xff
	if err := Decrypt(bytes.NewReader(cor), key, &bytes.Buffer{}); err == nil {
		t.Error("berkas rusak harus galat")
	}
	for _, in := range [][]byte{nil, {1}, {5, 0, 1, 2}, bytes.Repeat([]byte{0xff}, 100)} {
		if err := Decrypt(bytes.NewReader(in), key, &bytes.Buffer{}); err == nil {
			t.Errorf("masukan %v harus galat", in)
		}
	}
}

func TestParseKey(t *testing.T) {
	if _, err := ParseKey("abc"); err == nil {
		t.Error("pendek harus galat")
	}
	if _, err := ParseKey(strings.Repeat("zz", 32)); err == nil {
		t.Error("bukan hex harus galat")
	}
	if _, err := ParseKey(strings.Repeat("ab", 16) + "\n" + strings.Repeat("cd", 16)); err != nil {
		t.Errorf("spasi/baris baru diabaikan: %v", err)
	}
}
