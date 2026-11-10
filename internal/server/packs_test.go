package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"harbor/internal/lists"
	"harbor/internal/proto"
	"harbor/internal/report"
)

func (e *env) packRows(words bool) []keywordPackRow {
	e.t.Helper()
	path := "/api/keyword-packs"
	if words {
		path += "?words=1"
	}
	var rows []keywordPackRow
	e.mustCall("GET", path, nil, &rows)
	return rows
}

func (e *env) packRow(id string) keywordPackRow {
	e.t.Helper()
	for _, r := range e.packRows(true) {
		if r.ID == id {
			return r
		}
	}
	e.t.Fatalf("pack %q not listed", id)
	return keywordPackRow{}
}

// sortedWords is the sorted union of the given words and the built-in words of the packs.
func sortedWords(custom []string, packs ...string) []string {
	all := slices.Clone(custom)
	for _, id := range packs {
		all = append(all, lists.PackWords(id)...)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

func setPacks(e *env, id string, modes map[string]string) ProfileView {
	e.t.Helper()
	var p ProfileView
	e.mustCall("GET", "/api/profiles/"+id, nil, &p)
	for k, v := range modes {
		p.KeywordPacks[k] = v
	}
	e.mustCall("PUT", "/api/profiles/"+id, p, &p)
	return p
}

func TestNewProfileGetsPackDefaults(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	if len(kid.KeywordPacks) != len(lists.Packs) {
		t.Fatalf("a child must list every pack: %v", kid.KeywordPacks)
	}
	for _, pk := range lists.Packs {
		if kid.KeywordPacks[pk.ID] != pk.Default {
			t.Errorf("%s = %q, want default %q", pk.ID, kid.KeywordPacks[pk.ID], pk.Default)
		}
	}
	if kid.KeywordPacks["sexual"] != "block" || kid.KeywordPacks["self-harm"] != "alert" || kid.KeywordPacks["bypass"] != "block" || kid.KeywordPacks["gambling"] != "block" {
		t.Fatalf("unexpected defaults: %v", kid.KeywordPacks)
	}
	var list []ProfileView
	e.mustCall("GET", "/api/profiles", nil, &list)
	if len(list) != 1 || len(list[0].KeywordPacks) != len(lists.Packs) {
		t.Fatalf("list must carry the packs: %+v", list)
	}
}

func TestProfileUpdateKeepsOmittedPacks(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	rev := e.policyRev()

	p := setPacks(e, kid.ID, map[string]string{"sexual": "alert", "gambling": "off"})
	if p.KeywordPacks["sexual"] != "alert" || p.KeywordPacks["gambling"] != "off" || p.KeywordPacks["bypass"] != "block" {
		t.Fatalf("choices not saved: %v", p.KeywordPacks)
	}
	if e.policyRev() <= rev {
		t.Fatal("changing a pack must bump the policy revision")
	}

	// A body without keywordPacks, or with only some packs, leaves the rest alone.
	body := map[string]any{
		"name": "Mia", "color": kid.Color, "mode": "open", "categories": []string{}, "askCategories": []string{},
		"blocked": []string{}, "allowed": []string{}, "ask": []string{}, "blockKeywords": []string{}, "alertKeywords": []string{},
		"safeSearch": true, "schedule": nil,
	}
	var out ProfileView
	e.mustCall("PUT", "/api/profiles/"+kid.ID, body, &out)
	if out.KeywordPacks["sexual"] != "alert" || out.KeywordPacks["gambling"] != "off" {
		t.Fatalf("an omitted map must keep the choices: %v", out.KeywordPacks)
	}
	body["keywordPacks"] = map[string]string{"violence": "block"}
	e.mustCall("PUT", "/api/profiles/"+kid.ID, body, &out)
	if out.KeywordPacks["violence"] != "block" || out.KeywordPacks["sexual"] != "alert" || out.KeywordPacks["gambling"] != "off" {
		t.Fatalf("a partial map must only change what it names: %v", out.KeywordPacks)
	}

	for name, packs := range map[string]map[string]string{
		"unknown pack": {"nope": "block"},
		"bad mode":     {"sexual": "maybe"},
		"empty mode":   {"sexual": ""},
		"self-harm":    {"self-harm": "block"},
	} {
		body["keywordPacks"] = packs
		if st := e.call("PUT", "/api/profiles/"+kid.ID, body, nil); st != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, st)
		}
	}
	if st := e.call("PUT", "/api/profiles/"+kid.ID, map[string]any{"name": "Mia", "color": "nope"}, nil); st != http.StatusBadRequest {
		t.Errorf("an invalid body must be refused, got %d", st)
	}
}

// migrateTo applies the migrations up to and including version and returns the open database.
func migrateTo(t *testing.T, path string, version int) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		v, err := strconv.Atoi(strings.SplitN(en.Name(), "_", 2)[0])
		if err != nil || v > version {
			continue
		}
		script, err := migrationFS.ReadFile("migrations/" + en.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(script)); err != nil {
			t.Fatalf("%s: %v", en.Name(), err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, 1)`, v); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestMigrationBackfillsPackDefaultsAndKeepsChoices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db := migrateTo(t, path, 4)
	for _, id := range []string{"anna", "ben"} {
		if _, err := db.Exec(`INSERT INTO profiles(id, name, color, block_keywords, alert_keywords, created_at) VALUES(?, ?, 'teal', '["custom"]', '["watch"]', 1)`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	st, err := openStore(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// The defaults are written out, not only implied.
	var raw string
	if err := st.db.QueryRow(`SELECT keyword_packs FROM profiles WHERE id = 'anna'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var stored map[string]string
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatalf("stored %q: %v", raw, err)
	}
	if len(stored) != len(lists.Packs) {
		t.Fatalf("backfill wrote %v", stored)
	}
	for id, mode := range lists.DefaultModes() {
		if stored[id] != mode {
			t.Errorf("backfilled %s = %q, want %q", id, stored[id], mode)
		}
	}
	ps, err := st.Profiles(context.Background(), time.Now())
	if err != nil || len(ps) != 2 {
		t.Fatalf("profiles %v %v", ps, err)
	}
	for _, p := range ps {
		if !slices.Equal(p.BlockKeywords, []string{"custom"}) || !slices.Equal(p.AlertKeywords, []string{"watch"}) {
			t.Errorf("custom words must survive: %+v", p.Profile)
		}
	}

	// A parent's choice wins when the backfill statement runs over it again.
	if _, err := st.db.Exec(`UPDATE profiles SET keyword_packs = '{"sexual":"off","hate":"block"}' WHERE id = 'ben'`); err != nil {
		t.Fatal(err)
	}
	script, err := migrationFS.ReadFile("migrations/005_keyword_packs.sql")
	if err != nil {
		t.Fatal(err)
	}
	var update string
	for _, stmt := range strings.Split(string(script), ";") {
		if s := strings.TrimSpace(stmt); strings.HasPrefix(s, "UPDATE profiles") {
			update = s
		}
	}
	if update == "" {
		t.Fatal("the migration has no backfill statement")
	}
	if _, err := st.db.Exec(update); err != nil {
		t.Fatal(err)
	}
	ben, err := st.Profile(context.Background(), "ben", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if ben.KeywordPacks["sexual"] != "off" || ben.KeywordPacks["hate"] != "block" || ben.KeywordPacks["bypass"] != "block" || ben.KeywordPacks["violence"] != "alert" {
		t.Fatalf("the backfill must not overwrite a choice: %v", ben.KeywordPacks)
	}
}

func TestMissingAndUnknownPacksReadAsDefaults(t *testing.T) {
	got := decodePackModes(`{"sexual":"off","gone":"block","hate":"bogus","self-harm":"block"}`)
	want := lists.DefaultModes()
	want["sexual"] = "off"
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for id, mode := range want {
		if got[id] != mode {
			t.Errorf("%s = %q, want %q", id, got[id], mode)
		}
	}
	for _, bad := range []string{"", "not json", "null"} {
		if got := decodePackModes(bad); len(got) != len(lists.Packs) || got["sexual"] != "block" {
			t.Errorf("%q -> %v", bad, got)
		}
	}
}

func TestPolicyMergesPacksAndCustomWords(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	var p ProfileView
	e.mustCall("GET", "/api/profiles/"+kid.ID, nil, &p)
	for id := range p.KeywordPacks {
		p.KeywordPacks[id] = "off"
	}
	p.KeywordPacks["sexual"] = "block"
	p.KeywordPacks["gambling"] = "block"
	p.KeywordPacks["violence"] = "alert"
	// "nsfw" and "vape" are also pack words: they must appear once.
	p.BlockKeywords = []string{"zzcustom", "nsfw"}
	p.AlertKeywords = []string{"vape", "vpn"}
	e.mustCall("PUT", "/api/profiles/"+kid.ID, p, nil)

	// The REST profile keeps the custom lists separate from the packs.
	var rest ProfileView
	e.mustCall("GET", "/api/profiles/"+kid.ID, nil, &rest)
	if !slices.Equal(rest.BlockKeywords, []string{"zzcustom", "nsfw"}) || !slices.Equal(rest.AlertKeywords, []string{"vape", "vpn"}) {
		t.Fatalf("REST custom words changed: %v %v", rest.BlockKeywords, rest.AlertKeywords)
	}

	dev, tok := e.pair("MIA-PC")
	e.mapAccount(dev, "mia", kid.ID)
	pol := e.policyFor(tok)
	got := pol.Profiles[kid.ID]
	if got == nil {
		t.Fatal("no profile in policy")
	}
	wantBlock := sortedWords([]string{"zzcustom", "nsfw"}, "sexual", "gambling")
	wantAlert := sortedWords([]string{"vape", "vpn"}, "sexual", "gambling", "violence")
	if !slices.Equal(got.BlockKeywords, wantBlock) {
		t.Errorf("block words: %d, want %d", len(got.BlockKeywords), len(wantBlock))
	}
	if !slices.Equal(got.AlertKeywords, wantAlert) {
		t.Errorf("alert words: %d, want %d", len(got.AlertKeywords), len(wantAlert))
	}
	if slices.Contains(got.BlockKeywords, "vpn") || slices.Contains(got.BlockKeywords, "kill myself") || slices.Contains(got.AlertKeywords, "kill myself") {
		t.Error("off packs and alert words must not leak into the block list")
	}
	if got.KeywordPacks != nil {
		t.Errorf("agents must not receive the pack modes: %v", got.KeywordPacks)
	}
	// "violence" is alert only: its words alert but never block.
	if slices.Contains(got.BlockKeywords, "gore videos") || !slices.Contains(got.AlertKeywords, "gore videos") {
		t.Error("alert packs go to the alert list only")
	}
	// A blocked pack alerts too.
	if !slices.Contains(got.AlertKeywords, "porn") || !slices.Contains(got.BlockKeywords, "porn") {
		t.Error("a block pack must block and alert")
	}
	if !slices.IsSorted(got.BlockKeywords) || !slices.IsSorted(got.AlertKeywords) {
		t.Error("merged lists must be sorted")
	}

	// Moving a pack from block to alert changes the lists and the revision.
	rev := e.policyRev()
	setPacks(e, kid.ID, map[string]string{"sexual": "alert"})
	if e.policyRev() <= rev {
		t.Fatal("mode change must bump the revision")
	}
	got = e.policyFor(tok).Profiles[kid.ID]
	if slices.Contains(got.BlockKeywords, "porn") || !slices.Contains(got.AlertKeywords, "porn") {
		t.Error("sexual is now alert only")
	}
}

func TestKeywordPackAPI(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	dev, tok := e.pair("MIA-PC")
	e.mapAccount(dev, "mia", kid.ID)

	rows := e.packRows(false)
	if len(rows) != len(lists.Packs) {
		t.Fatalf("%d packs listed", len(rows))
	}
	for i, pk := range lists.Packs {
		r := rows[i]
		if r.ID != pk.ID || r.Label != pk.Label || r.Description != pk.Description || r.DefaultMode != pk.Default || r.AlertOnly != (pk.ID == "self-harm") ||
			r.Count != len(lists.PackWords(pk.ID)) || len(r.Added) != 0 || len(r.Removed) != 0 || r.Words != nil {
			t.Errorf("row %d = %+v", i, r)
		}
	}
	var raw []map[string]json.RawMessage
	e.mustCall("GET", "/api/keyword-packs", nil, &raw)
	for _, k := range []string{"id", "label", "description", "defaultMode", "count", "added", "removed"} {
		if _, ok := raw[0][k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}
	if _, ok := raw[0]["words"]; ok {
		t.Error("words must only come with ?words=1")
	}
	if r := e.packRow("hate"); len(r.Words) != r.Count || !slices.IsSorted(r.Words) {
		t.Fatalf("words: %d of %d", len(r.Words), r.Count)
	}

	// Edit: remove one built-in word and add one of our own.
	base := lists.PackWords("sexual")
	rev := e.policyRev()
	var row keywordPackRow
	e.mustCall("PUT", "/api/keyword-packs/sexual", map[string]any{"added": []string{"  Foo Bar ", "foo bar", "zzz extra"}, "removed": []string{"PORN"}}, &row)
	if !slices.Equal(row.Added, []string{"foo bar", "zzz extra"}) {
		t.Fatalf("added = %q", row.Added)
	}
	if !slices.Equal(row.Removed, []string{"porn"}) || row.Count != len(base)-1+2 || len(row.Words) != row.Count {
		t.Fatalf("row after edit: %+v", row)
	}
	if slices.Contains(row.Words, "porn") || !slices.Contains(row.Words, "zzz extra") {
		t.Fatal("effective words wrong")
	}
	if e.policyRev() <= rev {
		t.Fatal("an edit must bump the revision")
	}
	got := e.policyFor(tok).Profiles[kid.ID]
	if slices.Contains(got.BlockKeywords, "porn") || !slices.Contains(got.BlockKeywords, "zzz extra") || !slices.Contains(got.AlertKeywords, "zzz extra") {
		t.Error("the edit must reach the agent's lists")
	}
	if other := e.packRow("drugs"); len(other.Added)+len(other.Removed) != 0 {
		t.Error("an edit must stay in its own pack")
	}

	// The same edit again changes nothing, so it does not bump.
	rev = e.policyRev()
	e.mustCall("PUT", "/api/keyword-packs/sexual", map[string]any{"added": row.Added, "removed": row.Removed}, &row)
	if e.policyRev() != rev {
		t.Fatal("an unchanged edit must not bump the revision")
	}

	// Words the pack already has are not stored as additions.
	e.mustCall("PUT", "/api/keyword-packs/sexual", map[string]any{"added": []string{"porno", "zzz extra"}, "removed": []string{"porn"}}, &row)
	if !slices.Equal(row.Added, []string{"zzz extra"}) {
		t.Fatalf("added = %q", row.Added)
	}

	// Validation.
	long := strings.Repeat("x", 81)
	many := make([]string, maxKeywordCount+1)
	for i := range many {
		many[i] = fmt.Sprintf("word%03d", i)
	}
	for name, tc := range map[string]struct {
		path string
		body map[string]any
		want int
	}{
		"unknown pack":        {"/api/keyword-packs/nope", map[string]any{"added": []string{"x1"}}, http.StatusNotFound},
		"remove not built-in": {"/api/keyword-packs/sexual", map[string]any{"removed": []string{"not a real word"}}, http.StatusBadRequest},
		"add and remove":      {"/api/keyword-packs/sexual", map[string]any{"added": []string{"porn"}, "removed": []string{"porn"}}, http.StatusBadRequest},
		"too short":           {"/api/keyword-packs/sexual", map[string]any{"added": []string{"x"}}, http.StatusBadRequest},
		"too long":            {"/api/keyword-packs/sexual", map[string]any{"added": []string{long}}, http.StatusBadRequest},
		"too many":            {"/api/keyword-packs/sexual", map[string]any{"added": many}, http.StatusBadRequest},
		"reset unknown":       {"/api/keyword-packs/nope/reset", nil, http.StatusNotFound},
	} {
		method := "PUT"
		if strings.HasSuffix(tc.path, "/reset") {
			method = "POST"
		}
		if st := e.call(method, tc.path, tc.body, nil); st != tc.want {
			t.Errorf("%s: status %d, want %d", name, st, tc.want)
		}
	}
	if r := e.packRow("sexual"); !slices.Equal(r.Added, []string{"zzz extra"}) || !slices.Equal(r.Removed, []string{"porn"}) {
		t.Fatalf("a rejected edit must change nothing: %+v", r)
	}

	// Reset brings the built-in words back and drops the additions.
	rev = e.policyRev()
	e.mustCall("POST", "/api/keyword-packs/sexual/reset", nil, &row)
	if row.Count != len(base) || len(row.Added)+len(row.Removed) != 0 || !slices.Contains(row.Words, "porn") || slices.Contains(row.Words, "zzz extra") {
		t.Fatalf("reset row: %+v", row)
	}
	if e.policyRev() <= rev {
		t.Fatal("a reset must bump the revision")
	}
	got = e.policyFor(tok).Profiles[kid.ID]
	if !slices.Contains(got.BlockKeywords, "porn") || slices.Contains(got.BlockKeywords, "zzz extra") {
		t.Error("the reset must reach the agent's lists")
	}
	rev = e.policyRev()
	e.mustCall("POST", "/api/keyword-packs/sexual/reset", nil, &row)
	if e.policyRev() != rev {
		t.Fatal("resetting an unedited pack must not bump the revision")
	}

	// Signed-out callers are refused.
	if st := e.callWith(newClientFor(e), "GET", "/api/keyword-packs", nil, nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", st)
	}
}

func TestPackEditsSurviveNewBuiltInWords(t *testing.T) {
	// A new version of a pack adds "d" and "e". What the parent removed stays
	// removed, and an own word that the pack now ships is no longer an addition.
	oldBase := []string{"a", "b", "c"}
	edit := packEdit{Added: []string{"d", "x"}, Removed: []string{"b"}}
	if got := applyEdit(oldBase, normalizeEdit(oldBase, edit)); !slices.Equal(got, []string{"a", "c", "d", "x"}) {
		t.Fatalf("before the update: %v", got)
	}
	newBase := []string{"a", "b", "c", "d", "e"}
	norm := normalizeEdit(newBase, edit)
	if !slices.Equal(norm.Added, []string{"x"}) || !slices.Equal(norm.Removed, []string{"b"}) {
		t.Fatalf("normalized edit: %+v", norm)
	}
	if got := applyEdit(newBase, norm); !slices.Equal(got, []string{"a", "c", "d", "e", "x"}) {
		t.Fatalf("after the update: %v (new words must apply, removed ones stay removed)", got)
	}
	// A removed word the new version dropped is forgotten.
	if norm := normalizeEdit([]string{"a", "c"}, edit); !slices.Equal(norm.Removed, nil) {
		t.Fatalf("stale removal kept: %+v", norm)
	}
}

func TestBuiltInUpdateIsTrackedInSettings(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var s SettingsView
	e.mustCall("GET", "/api/settings", nil, &s)
	if s.KeywordPacks.Version != lists.PacksVersion || s.KeywordPacks.UpdatedAt != monday10.UnixMilli() {
		t.Fatalf("fresh install: %+v", s.KeywordPacks)
	}

	// Same lists on the next start: nothing moves.
	e.clock.Advance(time.Hour)
	rev := e.policyRev()
	if err := e.srv.initKeywordPacks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.policyRev() != rev {
		t.Fatal("unchanged built-in lists must not bump the revision")
	}
	e.mustCall("GET", "/api/settings", nil, &s)
	if s.KeywordPacks.UpdatedAt != monday10.UnixMilli() {
		t.Fatalf("updatedAt moved without a change: %+v", s.KeywordPacks)
	}

	// An older release is in the database: the new lists are noticed.
	if err := e.srv.store.SetPackRelease(t.Context(), packRelease{Version: lists.PacksVersion - 1, Digest: "older", UpdatedAt: 5}); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.initKeywordPacks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.policyRev() <= rev {
		t.Fatal("new built-in lists must bump the revision")
	}
	e.mustCall("GET", "/api/settings", nil, &s)
	if s.KeywordPacks.Version != lists.PacksVersion || s.KeywordPacks.UpdatedAt != e.clock.Now().UnixMilli() {
		t.Fatalf("after the update: %+v", s.KeywordPacks)
	}
	// The settings PUT does not accept a different version.
	s.KeywordPacks.Version = 99
	e.mustCall("PUT", "/api/settings", s, &s)
	if s.KeywordPacks.Version != lists.PacksVersion {
		t.Fatalf("version is read-only: %+v", s.KeywordPacks)
	}
}

func TestAlertsAndBlocksRecordThePack(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("MIA-PC")
	e.mapAccount(devID, "mia", kid.ID)
	e.subscribePush("https://push.example/phone")
	setPacks(e, kid.ID, map[string]string{"hate": "off"})

	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	ts := monday10.UnixMilli()
	a.send(proto.MsgEvents, proto.EventsBatch{Seq: 1, Events: []proto.Event{
		evt("a1", proto.KindAlert, "mia", ts, proto.AlertData{Reason: "keyword", Term: "kill myself", Source: "search", Detail: "how to kill myself", Pack: "forged"}),
		evt("a2", proto.KindAlert, "mia", ts+1, proto.AlertData{Reason: "keyword", Term: "myowncustomword", Source: "search", Detail: "x"}),
		evt("a3", proto.KindAlert, "mia", ts+2, proto.AlertData{Reason: "keyword", Term: "white pride", Source: "search", Detail: "x"}),
		evt("b1", proto.KindBlock, "mia", ts+3, proto.BlockData{Host: "www.google.com", URL: "https://www.google.com/", Reason: "keyword", Detail: "porn"}),
		evt("b2", proto.KindBlock, "mia", ts+4, proto.BlockData{Host: "www.google.com", URL: "https://www.google.com/", Reason: "keyword", Detail: "myowncustomword"}),
		evt("b3", proto.KindBlock, "mia", ts+5, proto.BlockData{Host: "bad.example", URL: "https://bad.example/", Reason: "category", Detail: "porn"}),
	}})
	a.expect(proto.MsgAck, nil)

	// One push per alert, in any order: the self-harm one names the pack.
	named := false
	for range 3 {
		pl := e.push.next(t).payload
		if pl.Kind != "alert" {
			t.Fatalf("unexpected push %+v", pl)
		}
		if strings.Contains(pl.Body, "Self-harm: \"kill myself\"") {
			named = true
		}
	}
	if !named {
		t.Fatal("the alert push must name the pack")
	}

	byID := map[string]proto.StoredEvent{}
	for _, ev := range e.feed("kinds=alert,block&profile=" + kid.ID).Events {
		var d struct {
			Term, Detail, Pack string
		}
		_ = json.Unmarshal(ev.Data, &d)
		byID[d.Term+"|"+d.Detail+"|"+d.Pack] = ev
	}
	for _, want := range []string{
		"kill myself|how to kill myself|Self-harm", // pack set by the server, not trusted from the agent
		"myowncustomword|x|",                       // the parent's own word has no pack
		"white pride|x|",                           // that pack is off for this child
	} {
		if _, ok := byID[want]; !ok {
			t.Errorf("no alert %q in %v", want, keysOf(byID))
		}
	}
	var blocks []proto.BlockData
	for _, ev := range e.feed("kinds=block&profile=" + kid.ID).Events {
		var d proto.BlockData
		_ = json.Unmarshal(ev.Data, &d)
		blocks = append(blocks, d)
	}
	if len(blocks) != 3 {
		t.Fatalf("blocks = %+v", blocks)
	}
	foundLabel, foundCustom, foundCategory := false, false, false
	for _, b := range blocks {
		switch {
		case b.Reason == "keyword" && b.Detail == "Sexual content":
			foundLabel = true
		case b.Reason == "keyword" && b.Detail == "myowncustomword":
			foundCustom = true
		case b.Reason == "category" && b.Detail == "porn":
			foundCategory = true
		}
		if b.Reason == "keyword" && b.Detail == "porn" {
			t.Error("a pack block must show the pack label, not the word")
		}
	}
	if !foundLabel || !foundCustom || !foundCategory {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestReportFlagsPackWords(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, _ := e.pair("MIA-PC")
	at := monday10.Add(-time.Hour).UnixMilli()
	e.insertEvent(devID, "s1", kid.ID, "mia", proto.KindSearch, at, proto.SearchData{Engine: "Google", Query: "how to kill myself"})
	e.insertEvent(devID, "s2", kid.ID, "mia", proto.KindSearch, at+1, proto.SearchData{Engine: "Google", Query: "cats"})
	e.insertEvent(devID, "s3", kid.ID, "mia", proto.KindSearch, at+2, proto.SearchData{Engine: "Google", Query: "white pride"})
	setPacks(e, kid.ID, map[string]string{"hate": "off"})

	var rep report.Report
	e.mustCall("GET", "/api/report?profile="+kid.ID, nil, &rep)
	flagged := map[string]bool{}
	for _, s := range rep.Children[0].Searches {
		flagged[s.Query] = s.Flagged
	}
	if !flagged["how to kill myself"] || flagged["cats"] || flagged["white pride"] {
		t.Fatalf("flagged = %v (packs that alert flag searches, off packs do not)", flagged)
	}
}
