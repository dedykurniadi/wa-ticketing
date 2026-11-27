package model

import "testing"

func TestTransitions(t *testing.T) {
	ok := [][2]string{
		{"open", "in_progress"}, {"open", "closed"}, {"in_progress", "escalated"}, {"in_progress", "resolved"},
		{"escalated", "in_progress"}, {"escalated", "resolved"}, {"resolved", "closed"}, {"resolved", "in_progress"},
		{"closed", "in_progress"},
	}
	for _, c := range ok {
		if !CanTransition(c[0], c[1]) {
			t.Errorf("%s -> %s harus boleh", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"open", "escalated"}, {"open", "resolved"}, {"in_progress", "open"}, {"escalated", "closed"},
		{"closed", "resolved"}, {"resolved", "escalated"}, {"open", "open"}, {"x", "open"}, {"open", "x"},
	}
	for _, c := range bad {
		if CanTransition(c[0], c[1]) {
			t.Errorf("%s -> %s harus ditolak", c[0], c[1])
		}
	}
	// NextStatuses mengembalikan salinan
	n := NextStatuses("open")
	n[0] = "rusak"
	if NextStatuses("open")[0] != "in_progress" {
		t.Error("NextStatuses harus salinan")
	}
	if len(NextStatuses("nope")) != 0 {
		t.Error("status tak dikenal tidak punya tujuan")
	}
}
