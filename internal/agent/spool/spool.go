// Package spool is the agent's durable outbox. Events are appended to jsonl
// segment files, sent in batches and removed only after the server has
// acknowledged them, so nothing is lost across offline periods or restarts.
package spool

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"harbor/internal/proto"
)

const (
	segmentMax   = 1 << 20 // roll to a new segment after 1 MiB
	syncInterval = 2 * time.Second
	ackFile      = "ack"
	segPrefix    = "seg-"
	segSuffix    = ".jsonl"
)

// MaxBatch is the largest number of events sent in one batch.
const MaxBatch = 200

type line struct {
	N int64       `json:"n"`
	E proto.Event `json:"e"`
}

type segment struct {
	path  string
	first int64
	last  int64 // 0 while empty
	size  int64
}

// Spool is safe for concurrent use.
type Spool struct {
	dir      string
	maxBytes int64
	now      func() time.Time

	mu       sync.Mutex
	segs     []*segment // ascending; the last one is the active segment
	active   *os.File
	nextSeq  int64
	acked    int64
	total    int64
	lastSync time.Time
	wake     chan struct{}
}

// Open loads existing segments from dir. maxBytes bounds the total size on
// disk; beyond it the oldest data is dropped.
func Open(dir string, maxBytes int64) (*Spool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Spool{dir: dir, maxBytes: maxBytes, now: time.Now, wake: make(chan struct{}, 1)}
	if b, err := os.ReadFile(filepath.Join(dir, ackFile)); err == nil {
		s.acked, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, segPrefix) || !strings.HasSuffix(name, segSuffix) {
			continue
		}
		first, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, segPrefix), segSuffix), 10, 64)
		if err != nil {
			continue
		}
		seg := &segment{path: filepath.Join(dir, name), first: first}
		if err := scan(seg); err != nil {
			slog.Warn("spool: unreadable segment, removing", "file", name, "err", err)
			os.Remove(seg.path)
			continue
		}
		s.segs = append(s.segs, seg)
	}
	sort.Slice(s.segs, func(i, j int) bool { return s.segs[i].first < s.segs[j].first })
	s.nextSeq = s.acked + 1
	for _, seg := range s.segs {
		s.total += seg.size
		if seg.last >= s.nextSeq {
			s.nextSeq = seg.last + 1
		}
		if seg.first > s.nextSeq {
			s.nextSeq = seg.first
		}
	}
	s.dropAcked()
	return s, nil
}

// scan fills last and size, truncating a torn final line left by a crash.
func scan(seg *segment) error {
	f, err := os.OpenFile(seg.path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	var good int64
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 && b[len(b)-1] == '\n' {
			var l line
			if json.Unmarshal(b, &l) == nil && l.N > 0 {
				seg.last = l.N
				good += int64(len(b))
				if err != nil {
					break
				}
				continue
			}
		}
		if err != nil || len(b) > 0 {
			// torn or corrupt tail
			if terr := f.Truncate(good); terr != nil {
				return terr
			}
		}
		break
	}
	seg.size = good
	return nil
}

// Notify returns a channel that receives a value after events were appended.
func (s *Spool) Notify() <-chan struct{} { return s.wake }

// Acked is the highest acknowledged sequence number.
func (s *Spool) Acked() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acked
}

// Pending reports whether unacknowledged events exist.
func (s *Spool) Pending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextSeq-1 > s.acked
}

// Emit builds an event stamped with a fresh id and the current time and
// appends it. Failures are logged; callers on hot paths cannot act on them.
func (s *Spool) Emit(kind, user string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		slog.Error("spool: marshal event", "kind", kind, "err", err)
		return
	}
	ev := proto.Event{ID: uuid.NewString(), TS: s.now().UnixMilli(), Kind: kind, User: user, Data: raw}
	if err := s.Append(ev); err != nil {
		slog.Error("spool: append event", "kind", kind, "err", err)
	}
}

// Append writes one event and returns once it is handed to the operating
// system. It is flushed to stable storage within a couple of seconds.
func (s *Spool) Append(ev proto.Event) error {
	s.mu.Lock()
	err := s.appendLocked(ev)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Spool) appendLocked(ev proto.Event) error {
	b, err := json.Marshal(line{N: s.nextSeq, E: ev})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := s.prepare(int64(len(b))); err != nil {
		return err
	}
	if _, err := s.active.Write(b); err != nil {
		return err
	}
	seg := s.cur()
	seg.size += int64(len(b))
	seg.last = s.nextSeq
	s.total += int64(len(b))
	s.nextSeq++
	if now := s.now(); now.Sub(s.lastSync) >= syncInterval {
		s.active.Sync()
		s.lastSync = now
	}
	if s.total > s.maxBytes {
		s.shrink()
	}
	return nil
}

func (s *Spool) cur() *segment { return s.segs[len(s.segs)-1] }

// prepare makes sure an active segment with room for n more bytes is open.
func (s *Spool) prepare(n int64) error {
	if s.active != nil {
		if s.cur().size+n <= segmentMax || s.cur().size == 0 {
			return nil
		}
		s.active.Sync()
		s.active.Close()
		s.active = nil
		return s.startSegment()
	}
	if len(s.segs) > 0 {
		// continue the tail segment left by a previous run when it has room
		seg := s.cur()
		if seg.size+n <= segmentMax {
			f, err := os.OpenFile(seg.path, os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				return err
			}
			s.active = f
			return nil
		}
	}
	return s.startSegment()
}

func (s *Spool) startSegment() error {
	seg := &segment{path: filepath.Join(s.dir, fmt.Sprintf("%s%020d%s", segPrefix, s.nextSeq, segSuffix)), first: s.nextSeq}
	f, err := os.OpenFile(seg.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	s.active = f
	s.segs = append(s.segs, seg)
	return nil
}

// Batch is a run of consecutive events.
type Batch = proto.EventsBatch

// Next returns up to max events with sequence numbers greater than after, with
// Seq set to the last one. An empty batch means nothing is waiting.
func (s *Spool) Next(after int64, max int) (Batch, error) {
	if after < s.Acked() {
		after = s.Acked()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Batch
	for _, seg := range s.segs {
		if seg.last == 0 || seg.last <= after {
			continue
		}
		evs, last, err := readSegment(seg.path, after, max-len(out.Events))
		if err != nil {
			return Batch{}, err
		}
		out.Events = append(out.Events, evs...)
		if len(evs) > 0 {
			out.Seq = last
		}
		if len(out.Events) >= max {
			break
		}
	}
	return out, nil
}

func readSegment(path string, after int64, max int) ([]proto.Event, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	var evs []proto.Event
	var last int64
	for len(evs) < max {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 && b[len(b)-1] == '\n' {
			var l line
			if json.Unmarshal(b, &l) == nil && l.N > after {
				evs = append(evs, l.E)
				last = l.N
			}
		}
		if err != nil {
			break
		}
	}
	return evs, last, nil
}

// Ack records that everything up to and including seq reached the server.
func (s *Spool) Ack(seq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq <= s.acked {
		return nil
	}
	if seq > s.nextSeq-1 {
		seq = s.nextSeq - 1
	}
	s.acked = seq
	if err := writeFileAtomic(filepath.Join(s.dir, ackFile), []byte(strconv.FormatInt(seq, 10))); err != nil {
		return err
	}
	s.dropAcked()
	return nil
}

// dropAcked removes segments that are entirely acknowledged.
func (s *Spool) dropAcked() {
	keep := s.segs[:0]
	for i, seg := range s.segs {
		done := seg.last != 0 && seg.last <= s.acked
		isActive := i == len(s.segs)-1 && s.active != nil
		if done && isActive && seg.size < segmentMax {
			keep = append(keep, seg) // keep appending to it
			continue
		}
		if done {
			if isActive {
				s.active.Close()
				s.active = nil
			}
			os.Remove(seg.path)
			s.total -= seg.size
			continue
		}
		keep = append(keep, seg)
	}
	s.segs = keep
}

// shrink enforces the size bound by deleting the oldest segments whole. The
// active segment is never dropped.
func (s *Spool) shrink() {
	for len(s.segs) > 1 && s.total > s.maxBytes {
		seg := s.segs[0]
		slog.Warn("spool: over size limit, dropping oldest events", "file", filepath.Base(seg.path))
		os.Remove(seg.path)
		if seg.last > s.acked {
			s.acked = seg.last
			writeFileAtomic(filepath.Join(s.dir, ackFile), []byte(strconv.FormatInt(s.acked, 10)))
		}
		s.total -= seg.size
		s.segs = s.segs[1:]
	}
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Close flushes and closes the active segment.
func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return nil
	}
	s.active.Sync()
	err := s.active.Close()
	s.active = nil
	if errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}
