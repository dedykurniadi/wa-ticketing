package realtime

import (
	"testing"
	"time"
)

func TestPublishReachesAllSubscribers(t *testing.T) {
	h := NewHub()
	a, cancelA := h.Subscribe()
	b, cancelB := h.Subscribe()
	defer cancelA()
	defer cancelB()

	h.Publish(Event{Type: "message", ChatID: 7})
	for _, ch := range []<-chan Event{a, b} {
		select {
		case e := <-ch:
			if e.ChatID != 7 {
				t.Errorf("event salah: %+v", e)
			}
		case <-time.After(time.Second):
			t.Fatal("event tidak sampai")
		}
	}
}

func TestCancelStopsDelivery(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe()
	cancel()
	cancel() // aman dipanggil dua kali
	h.Publish(Event{Type: "chats"})
	select {
	case <-ch:
		t.Error("tidak boleh menerima setelah cancel")
	default:
	}
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	h := NewHub()
	_, cancel := h.Subscribe()
	defer cancel()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			h.Publish(Event{Type: "message"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish memblokir")
	}
}

func TestHubCloseIsIdempotent(t *testing.T) {
	h := NewHub()
	h.Close()
	h.Close()
	select {
	case <-h.Done():
	default:
		t.Fatal("Done harus sudah tertutup setelah Close")
	}
}
