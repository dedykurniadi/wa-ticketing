package auth

import (
	"strings"
	"testing"
)

func TestPasswordRoundTrip(t *testing.T) {
	h, err := HashPassword("rahasia-123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "pbkdf2-sha256$") {
		t.Errorf("format hash tak terduga: %s", h)
	}
	if !VerifyPassword(h, "rahasia-123") {
		t.Error("password benar harus lolos")
	}
	if VerifyPassword(h, "salah") || VerifyPassword(h, "") {
		t.Error("password salah tidak boleh lolos")
	}
	h2, _ := HashPassword("rahasia-123")
	if h == h2 {
		t.Error("salt harus acak: hash dua kali tidak boleh sama")
	}
}

func TestVerifyRejectsMalformed(t *testing.T) {
	for _, bad := range []string{"", "abc", "pbkdf2-sha256$x$y$z", "pbkdf2-sha256$0$AAAA$AAAA", "md5$1$AAAA$AAAA", "pbkdf2-sha256$999999999$AAAA$AAAA"} {
		if VerifyPassword(bad, "x") {
			t.Errorf("hash rusak harus ditolak: %q", bad)
		}
	}
}

func TestSessionToken(t *testing.T) {
	tok, hash, err := NewSessionToken()
	if err != nil || len(tok) < 40 {
		t.Fatalf("token: %q %v", tok, err)
	}
	if HashToken(tok) != hash || hash == tok {
		t.Error("hash token tidak konsisten")
	}
	tok2, _, _ := NewSessionToken()
	if tok == tok2 {
		t.Error("token harus unik")
	}
}

func TestGeneratePassword(t *testing.T) {
	p, err := GeneratePassword(16)
	if err != nil || len(p) != 16 {
		t.Fatalf("%q %v", p, err)
	}
	if _, err := GeneratePassword(4); err == nil {
		t.Error("terlalu pendek harus error")
	}
}
