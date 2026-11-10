package server

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"harbor/internal/proto"
)

const (
	defaultEventLimit = 60
	maxEventLimit     = 200
	maxQueryLen       = 200
)

var knownKinds = []string{
	proto.KindSession, proto.KindWeb, proto.KindSearch, proto.KindBlock, proto.KindApp,
	proto.KindUsage, proto.KindAlert, proto.KindTamper, proto.KindRequest,
}

// defaultKinds is what the feed shows when the caller does not pick kinds:
// everything except usage ticks.
func defaultKinds() []string {
	return slices.DeleteFunc(slices.Clone(knownKinds), func(k string) bool {
		return k == proto.KindUsage
	})
}

func queryInt(r *http.Request, name string, def, min, max int64) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < min || n > max {
		return 0, errf(http.StatusBadRequest, "%s must be a number between %d and %d.", name, min, max)
	}
	return n, nil
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, _ User) error {
	q := r.URL.Query()
	f := EventFilter{Profile: q.Get("profile"), Device: q.Get("device"), Q: strings.TrimSpace(q.Get("q"))}
	if len(f.Q) > maxQueryLen {
		return errf(http.StatusBadRequest, "The search text is too long.")
	}
	f.Kinds = defaultKinds()
	if k := q.Get("kinds"); k != "" {
		f.Kinds = f.Kinds[:0]
		for _, kind := range strings.Split(k, ",") {
			kind = strings.TrimSpace(kind)
			if !slices.Contains(knownKinds, kind) {
				return errf(http.StatusBadRequest, "Unknown event kind %q.", truncate(kind, 40))
			}
			if !slices.Contains(f.Kinds, kind) {
				f.Kinds = append(f.Kinds, kind)
			}
		}
	}
	var err error
	if f.From, err = queryInt(r, "from", 0, 0, 1<<62); err != nil {
		return err
	}
	if f.To, err = queryInt(r, "to", 0, 0, 1<<62); err != nil {
		return err
	}
	if f.Before, err = queryInt(r, "before", 0, 0, 1<<62); err != nil {
		return err
	}
	limit, err := queryInt(r, "limit", defaultEventLimit, 1, maxEventLimit)
	if err != nil {
		return err
	}
	f.Limit = int(limit) + 1

	events, err := s.store.QueryEvents(r.Context(), f)
	if err != nil {
		return err
	}
	var next *int64
	if len(events) > int(limit) {
		events = events[:limit]
		n := events[len(events)-1].Seq
		next = &n
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "next": next})
	return nil
}
