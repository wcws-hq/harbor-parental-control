package spool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harbor/internal/proto"
)

func open(t *testing.T, dir string, max int64) *Spool {
	t.Helper()
	s, err := Open(dir, max)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func emitN(s *Spool, n int, kind string) {
	for i := 0; i < n; i++ {
		s.Emit(kind, "kid", proto.UsageData{Seconds: i})
	}
}

func TestBatchesAndAck(t *testing.T) {
	s := open(t, t.TempDir(), 50<<20)
	defer s.Close()
	emitN(s, 450, proto.KindUsage)

	b1, err := s.Next(0, MaxBatch)
	if err != nil || len(b1.Events) != 200 || b1.Seq != 200 {
		t.Fatalf("batch1: err=%v n=%d seq=%d", err, len(b1.Events), b1.Seq)
	}
	b2, _ := s.Next(b1.Seq, MaxBatch)
	if len(b2.Events) != 200 || b2.Seq != 400 {
		t.Fatalf("batch2: n=%d seq=%d", len(b2.Events), b2.Seq)
	}
	// unacked events are offered again from the start
	again, _ := s.Next(0, MaxBatch)
	if again.Seq != 200 || again.Events[0].ID != b1.Events[0].ID {
		t.Fatal("resend must return the same events")
	}
	if err := s.Ack(200); err != nil {
		t.Fatal(err)
	}
	b3, _ := s.Next(0, MaxBatch)
	if len(b3.Events) != 200 || b3.Events[0].ID != b2.Events[0].ID {
		t.Fatal("acked events came back")
	}
	if err := s.Ack(450); err != nil {
		t.Fatal(err)
	}
	if s.Pending() {
		t.Fatal("still pending after full ack")
	}
	if b, _ := s.Next(0, MaxBatch); len(b.Events) != 0 {
		t.Fatal("events after full ack")
	}
	var ids = map[string]bool{}
	for _, e := range append(b1.Events, b2.Events...) {
		if ids[e.ID] || e.ID == "" || e.TS == 0 || e.User != "kid" {
			t.Fatalf("bad event %+v", e)
		}
		ids[e.ID] = true
	}
}

func TestSurvivesRestartAndKeepsSequence(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 50<<20)
	emitN(s, 10, proto.KindWeb)
	if err := s.Ack(4); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s = open(t, dir, 50<<20)
	defer s.Close()
	if s.Acked() != 4 {
		t.Fatalf("acked = %d", s.Acked())
	}
	b, _ := s.Next(0, MaxBatch)
	if len(b.Events) != 6 || b.Seq != 10 {
		t.Fatalf("after restart: n=%d seq=%d", len(b.Events), b.Seq)
	}
	emitN(s, 2, proto.KindWeb)
	b, _ = s.Next(0, MaxBatch)
	if len(b.Events) != 8 || b.Seq != 12 {
		t.Fatalf("sequence must continue: n=%d seq=%d", len(b.Events), b.Seq)
	}
}

func TestTornTailIsTruncated(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 50<<20)
	emitN(s, 3, proto.KindWeb)
	s.Close()
	segs, _ := filepath.Glob(filepath.Join(dir, "seg-*"))
	if len(segs) != 1 {
		t.Fatalf("segments: %v", segs)
	}
	f, _ := os.OpenFile(segs[0], os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"n":4,"e":{"id":"x","ts":1,"ki`)
	f.Close()

	s = open(t, dir, 50<<20)
	defer s.Close()
	b, _ := s.Next(0, MaxBatch)
	if len(b.Events) != 3 {
		t.Fatalf("events = %d", len(b.Events))
	}
	emitN(s, 1, proto.KindWeb)
	b, _ = s.Next(0, MaxBatch)
	if len(b.Events) != 4 || b.Seq != 4 {
		t.Fatalf("append after torn tail: n=%d seq=%d", len(b.Events), b.Seq)
	}
}

func TestSegmentsRollAndAreDeleted(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, 50<<20)
	defer s.Close()
	big := strings.Repeat("x", 100<<10)
	for i := 0; i < 25; i++ {
		s.Emit(proto.KindWeb, "kid", proto.WebData{Title: big})
	}
	segs, _ := filepath.Glob(filepath.Join(dir, "seg-*"))
	if len(segs) < 2 {
		t.Fatalf("expected several segments, got %d", len(segs))
	}
	if err := s.Ack(25); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "seg-*"))
	if len(left) > 1 {
		t.Fatalf("acked segments not deleted: %v", left)
	}
	// reading across segments yields everything in order
	s2 := open(t, t.TempDir(), 50<<20)
	defer s2.Close()
	for i := 0; i < 25; i++ {
		s2.Emit(proto.KindWeb, "kid", proto.WebData{Title: big + string(rune('a'+i))})
	}
	b, _ := s2.Next(0, MaxBatch)
	if len(b.Events) != 25 {
		t.Fatalf("cross-segment read: %d", len(b.Events))
	}
	for i, e := range b.Events {
		var d proto.WebData
		json.Unmarshal(e.Data, &d)
		if !strings.HasSuffix(d.Title, string(rune('a'+i))) {
			t.Fatalf("order broken at %d", i)
		}
	}
}

func TestSizeBoundDropsOldest(t *testing.T) {
	s := open(t, t.TempDir(), 2<<20)
	defer s.Close()
	big := strings.Repeat("w", 100<<10)
	for i := 0; i < 60; i++ {
		s.Emit(proto.KindWeb, "kid", proto.WebData{Host: "h", Title: big})
	}
	if s.total > 2<<20+segmentMax {
		t.Fatalf("spool did not shrink: %d bytes", s.total)
	}
	b, _ := s.Next(0, 1000)
	if len(b.Events) == 0 || len(b.Events) >= 60 {
		t.Fatalf("kept %d events", len(b.Events))
	}
	if b.Seq != 60 {
		t.Fatalf("newest event must be kept, last seq %d", b.Seq)
	}
}

func TestNotifyOnAppend(t *testing.T) {
	s := open(t, t.TempDir(), 1<<20)
	defer s.Close()
	emitN(s, 1, proto.KindWeb)
	select {
	case <-s.Notify():
	default:
		t.Fatal("no wake after append")
	}
}
