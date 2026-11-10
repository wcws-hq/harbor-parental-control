package platform

import (
	"sync"
	"testing"
	"time"
)

func TestMessageSlotsCapConcurrency(t *testing.T) {
	slots := newMessageSlots()
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(maxOpenMessages)
	for range maxOpenMessages {
		if err := slots.start(func() {
			started.Done()
			<-release
		}); err != nil {
			t.Fatal(err)
		}
	}
	started.Wait()
	if err := slots.start(func() {}); err != errTooManyMessages {
		t.Fatalf("got %v, want errTooManyMessages", err)
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := slots.start(func() {}); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("slots were never released")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
