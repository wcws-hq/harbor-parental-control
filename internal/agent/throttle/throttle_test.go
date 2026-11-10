package throttle

import (
	"fmt"
	"testing"
	"time"
)

func TestAllowOncePerInterval(t *testing.T) {
	g := New()
	now := time.Unix(1000, 0)
	if !g.Allow("a", time.Minute, now) {
		t.Fatal("first call must pass")
	}
	if g.Allow("a", time.Minute, now.Add(59*time.Second)) {
		t.Fatal("second call inside the interval must be held")
	}
	if !g.Allow("b", time.Minute, now) {
		t.Fatal("other keys are independent")
	}
	if !g.Allow("a", time.Minute, now.Add(61*time.Second)) {
		t.Fatal("must pass again after the interval")
	}
}

func TestBoundedMemory(t *testing.T) {
	g := New()
	now := time.Unix(0, 0)
	for i := 0; i < 3*prune; i++ {
		g.Allow(fmt.Sprint(i), time.Hour, now)
	}
	if len(g.m) > prune {
		t.Fatalf("gate grew to %d entries", len(g.m))
	}
}
