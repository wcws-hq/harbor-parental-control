package server

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"harbor/internal/lists"
)

// fakeLists serves a distinct small list per preset address and records the
// calls and the highest number of downloads running at once.
type fakeLists struct {
	mu       sync.Mutex
	calls    map[string]int
	fail     map[string]error
	salt     string
	inFlight int
	maxSeen  int
}

func newFakeLists() *fakeLists {
	return &fakeLists{calls: map[string]int{}, fail: map[string]error{}}
}

func (f *fakeLists) fetch(_ context.Context, url string) ([]string, error) {
	f.mu.Lock()
	f.calls[url]++
	f.inFlight++
	f.maxSeen = max(f.maxSeen, f.inFlight)
	err, salt := f.fail[url], f.salt
	f.mu.Unlock()
	time.Sleep(time.Millisecond)
	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	name := strings.NewReplacer("https://", "", "/", "-", ".", "-").Replace(url)
	return []string{"a-" + name + salt + ".example", "b-" + name + salt + ".example"}, nil
}

func (f *fakeLists) called(url string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[url]
}

func presetURL(category string) string {
	for _, p := range lists.Presets {
		if p.Category == category {
			return p.URL
		}
	}
	panic("no preset for " + category)
}

func presetCategories() []string {
	var out []string
	for name := range presetsByCategory() {
		out = append(out, name)
	}
	return out
}

func categoryRows(e *env) map[string]categoryRow {
	e.t.Helper()
	var rows []categoryRow
	e.mustCall("GET", "/api/categories", nil, &rows)
	out := map[string]categoryRow{}
	for _, r := range rows {
		out[r.Name] = r
	}
	return out
}

func newPresetEnv(t *testing.T) (*env, *fakeLists) {
	t.Helper()
	f := newFakeLists()
	e := newEnv(t, func(o *envOpts) { o.fetch = f.fetch })
	e.setup()
	return e, f
}

func TestPresetFirstStartImportsEveryCategoryOneListAtATime(t *testing.T) {
	e, f := newPresetEnv(t)
	before := categoryRows(e)
	rev0, _ := e.srv.store.Rev(t.Context())

	wait, failed := e.srv.presetPass(t.Context())
	if failed || wait != presetInterval {
		t.Fatalf("pass: failed=%v wait=%v", failed, wait)
	}
	if f.maxSeen != 1 {
		t.Fatalf("downloads must run one at a time, saw %d at once", f.maxSeen)
	}
	for _, p := range lists.Presets {
		if f.called(p.URL) != 1 {
			t.Errorf("%s fetched %d times", p.URL, f.called(p.URL))
		}
	}
	after := categoryRows(e)
	for _, name := range presetCategories() {
		r := after[name]
		want := 2 * len(presetsByCategory()[name])
		if r.Source != "imported" || r.Importing || r.LastError != "" || r.Count != before[name].Count+want {
			t.Errorf("%s: %+v (builtin had %d, want +%d)", name, r, before[name].Count, want)
		}
	}
	if after["proxy-vpn"].Source != "builtin" {
		t.Errorf("proxy-vpn has no preset and must stay builtin: %+v", after["proxy-vpn"])
	}
	rev1, _ := e.srv.store.Rev(t.Context())
	if rev1 <= rev0 {
		t.Fatalf("importing new content must bump the revision: %d -> %d", rev0, rev1)
	}
}

func TestPresetUnchangedContentDoesNotBumpRevision(t *testing.T) {
	e, f := newPresetEnv(t)
	e.srv.presetPass(t.Context())
	rev1, _ := e.srv.store.Rev(t.Context())

	// Not due yet: nothing is downloaded.
	e.srv.presetPass(t.Context())
	if n := f.called(presetURL("adult")); n != 1 {
		t.Fatalf("a fresh list must not be downloaded again, fetched %d times", n)
	}

	e.clock.Advance(presetInterval + time.Hour)
	e.srv.presetPass(t.Context())
	if n := f.called(presetURL("adult")); n != 2 {
		t.Fatalf("a due list must be downloaded again, fetched %d times", n)
	}
	if rev2, _ := e.srv.store.Rev(t.Context()); rev2 != rev1 {
		t.Fatalf("identical content moved the revision: %d -> %d", rev1, rev2)
	}

	f.mu.Lock()
	f.salt = "-v2"
	f.mu.Unlock()
	e.clock.Advance(presetInterval + time.Hour)
	e.srv.presetPass(t.Context())
	if rev3, _ := e.srv.store.Rev(t.Context()); rev3 <= rev1 {
		t.Fatalf("changed content must bump the revision: %d -> %d", rev1, rev3)
	}
}

func TestPresetLeavesManualImportsAndResetsAlone(t *testing.T) {
	e, f := newPresetEnv(t)
	mine := "https://lists.example/mine.txt"
	f.mu.Lock()
	f.calls = map[string]int{}
	f.mu.Unlock()
	e.mustCall("POST", "/api/categories/gambling/import", map[string]string{"url": mine}, nil)
	e.mustCall("POST", "/api/categories/drugs/reset", nil, nil)

	e.srv.presetPass(t.Context())
	if n := f.called(presetURL("gambling")); n != 0 {
		t.Fatalf("a manual import must not be replaced, gambling preset fetched %d times", n)
	}
	if n := f.called(presetURL("drugs")); n != 0 {
		t.Fatalf("a reset category must stay reset, drugs preset fetched %d times", n)
	}
	rows := categoryRows(e)
	if rows["drugs"].Source != "builtin" {
		t.Fatalf("drugs: %+v", rows["drugs"])
	}
	src, ok, err := e.srv.store.ImportedSource(t.Context(), "gambling")
	if err != nil || !ok || src != mine {
		t.Fatalf("gambling source %q ok=%v err=%v", src, ok, err)
	}
	if n := f.called(presetURL("adult")); n != 1 {
		t.Fatalf("other categories still import, adult fetched %d times", n)
	}

	// The same holds after a restart-like second pass much later.
	e.clock.Advance(presetInterval + time.Hour)
	e.srv.presetPass(t.Context())
	if n := f.called(presetURL("gambling")) + f.called(presetURL("drugs")); n != 0 {
		t.Fatalf("manual and reset categories fetched %d times later", n)
	}
}

func TestPresetFailureIsReportedAndRetried(t *testing.T) {
	e, f := newPresetEnv(t)
	url := presetURL("adult")
	f.mu.Lock()
	f.fail[url] = errors.New("the server answered with status 503")
	f.mu.Unlock()

	wait, failed := e.srv.presetPass(t.Context())
	if !failed {
		t.Fatal("a failed download must fail the pass")
	}
	if wait < presetRetryMin {
		t.Fatalf("wait %v", wait)
	}
	rows := categoryRows(e)
	if !strings.Contains(rows["adult"].LastError, "503") || rows["adult"].Source != "builtin" || rows["adult"].Importing {
		t.Fatalf("adult after failure: %+v", rows["adult"])
	}
	if rows["gambling"].Source != "imported" {
		t.Fatalf("one failing category must not stop the others: %+v", rows["gambling"])
	}

	f.mu.Lock()
	delete(f.fail, url)
	f.mu.Unlock()
	if _, failed := e.srv.presetPass(t.Context()); failed {
		t.Fatal("the retry should succeed")
	}
	if n := f.called(presetURL("gambling")); n != 1 {
		t.Fatalf("healthy categories are not downloaded again on a retry, fetched %d times", n)
	}
	rows = categoryRows(e)
	if rows["adult"].Source != "imported" || rows["adult"].LastError != "" {
		t.Fatalf("adult after retry: %+v", rows["adult"])
	}
}

func TestPresetFailureKeepsPreviousImport(t *testing.T) {
	e, f := newPresetEnv(t)
	e.srv.presetPass(t.Context())
	count := categoryRows(e)["malware"].Count

	// One of the malware lists breaks a week later: the old union stays.
	f.mu.Lock()
	f.fail[presetURL("malware")] = errors.New("could not reach that address")
	f.mu.Unlock()
	e.clock.Advance(presetInterval + time.Hour)
	if _, failed := e.srv.presetPass(t.Context()); !failed {
		t.Fatal("expected a failed pass")
	}
	row := categoryRows(e)["malware"]
	if row.Count != count || row.Source != "imported" || row.LastError == "" {
		t.Fatalf("malware %+v, want count %d kept and an error", row, count)
	}
}

func TestNewProfileDefaultsToTheStarterCategories(t *testing.T) {
	e := newEnv(t)
	e.setup()
	p := e.createProfile("Mia")
	if got := strings.Join(p.Categories, ","); got != "adult,gambling,drugs,malware,proxy-vpn" {
		t.Fatalf("categories %q", got)
	}
	if !p.SafeSearch || len(p.AskCategories) != 0 {
		t.Fatalf("safeSearch/ask: %+v", p)
	}
}
