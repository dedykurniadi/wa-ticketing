package config

import "testing"

func TestLoadAppMode(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("WEBHOOK_SECRET", "abcdefghijklmnopqrstuvwxyz0123456789")
	for _, tc := range []struct {
		env, want string
		err       bool
	}{
		{"", "business", false},
		{"business", "business", false},
		{" Personal ", "personal", false},
		{"enterprise", "", true},
	} {
		t.Setenv("APP_MODE", tc.env)
		c, err := Load()
		if tc.err {
			if err == nil {
				t.Errorf("APP_MODE=%q harus error", tc.env)
			}
			continue
		}
		if err != nil || c.Mode != tc.want {
			t.Errorf("APP_MODE=%q: mode=%v err=%v, want %q", tc.env, c, err, tc.want)
		}
	}
}
