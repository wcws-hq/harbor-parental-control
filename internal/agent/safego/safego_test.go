package safego

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoRecoversPanic(t *testing.T) {
	var g Group
	var ran atomic.Bool
	g.Go("boom", func() { panic("x") })
	g.Go("fine", func() { ran.Store(true) })
	g.Wait()
	if !ran.Load() {
		t.Fatal("a panic in one goroutine stopped another")
	}
}

func TestLoopRestartsAfterPanicAndStopsWithContext(t *testing.T) {
	var g Group
	ctx, cancel := context.WithCancel(context.Background())
	var runs atomic.Int32
	g.Loop(ctx, "flaky", func(ctx context.Context) {
		if runs.Add(1) == 1 {
			panic("first run fails")
		}
		<-ctx.Done()
	})
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runs.Load() < 2 {
		t.Fatal("loop was not restarted after a panic")
	}
	cancel()
	done := make(chan struct{})
	go func() { g.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("loop did not stop")
	}
}

func TestLoopEndsWhenFunctionReturns(t *testing.T) {
	var g Group
	var runs atomic.Int32
	g.Loop(context.Background(), "once", func(context.Context) { runs.Add(1) })
	g.Wait()
	if runs.Load() != 1 {
		t.Fatalf("runs = %d", runs.Load())
	}
}

func TestRunSwallowsPanic(t *testing.T) {
	Run("x", func() { panic("y") })
}
