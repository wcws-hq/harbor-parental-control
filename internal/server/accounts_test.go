package server

import (
	"context"
	"database/sql"
	"io/fs"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"harbor/internal/proto"
)

// ---------------------------------------------------------------- helpers

func (e *env) device(id string) DeviceLive {
	e.t.Helper()
	var devs []DeviceLive
	e.mustCall("GET", "/api/devices", nil, &devs)
	for _, d := range devs {
		if d.ID == id {
			return d
		}
	}
	e.t.Fatalf("device %s not listed", id)
	return DeviceLive{}
}

func (e *env) findAccount(devID, user string) (Account, bool) {
	e.t.Helper()
	for _, a := range e.device(devID).Accounts {
		if a.User == user {
			return a, true
		}
	}
	return Account{}, false
}

// waitAccount waits until the account exists and cond holds, then returns it.
func (e *env) waitAccount(devID, user, what string, cond func(Account) bool) Account {
	e.t.Helper()
	var got Account
	eventually(e.t, what, func() bool {
		a, ok := e.findAccount(devID, user)
		got = a
		return ok && cond(a)
	})
	return got
}

func mapped(id string) func(Account) bool {
	return func(a Account) bool { return a.ProfileID != nil && *a.ProfileID == id && !a.Parent }
}

func isParent(a Account) bool { return a.Parent && a.ProfileID == nil }

func unmapped(a Account) bool { return !a.Parent && a.ProfileID == nil }

func (e *env) setDefaultProfile(id *string) int {
	e.t.Helper()
	var v SettingsView
	e.mustCall("GET", "/api/settings", nil, &v)
	v.DefaultProfileID = id
	return e.call("PUT", "/api/settings", v, nil)
}

func sess(user, state string, admin bool) proto.Session {
	return proto.Session{User: user, State: state, Admin: admin}
}

// sendSessions reports the sessions and waits until the server has stored them.
func sendSessions(e *env, a *agentWS, devID string, ss ...proto.Session) {
	e.t.Helper()
	a.send(proto.MsgState, proto.DeviceState{Sessions: ss})
	for _, s := range ss {
		e.waitAccount(devID, s.User, "account "+s.User, func(acc Account) bool { return acc.Admin == s.Admin })
	}
}

func (e *env) policyRev() int64 {
	e.t.Helper()
	rev, err := e.srv.store.Rev(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return rev
}

// expectPolicyAfter waits for a policy notice newer than rev.
func expectPolicyAfter(t *testing.T, a *agentWS, rev int64) {
	t.Helper()
	for {
		var n proto.PolicyNotice
		a.expect(proto.MsgPolicy, &n)
		if n.Rev > rev {
			return
		}
	}
}

// ---------------------------------------------------------------- the rule

func TestApplyRule(t *testing.T) {
	yes, no := sql.NullBool{Bool: true, Valid: true}, sql.NullBool{Bool: false, Valid: true}
	cases := []struct {
		name string
		in   accountRow
		def  string
		want accountRow
	}{
		{"administrator becomes a parent", accountRow{admin: yes}, "kid", accountRow{admin: yes, parent: true}},
		{"administrator loses the child the rule gave it", accountRow{admin: yes, profile: "kid"}, "kid", accountRow{admin: yes, parent: true}},
		{"standard gets the default child", accountRow{admin: no}, "kid", accountRow{admin: no, profile: "kid"}},
		{"standard stays unassigned without a default", accountRow{admin: no}, "", accountRow{admin: no}},
		{"standard keeps its child when the default is another", accountRow{admin: no, profile: "sam"}, "kid", accountRow{admin: no, profile: "sam"}},
		{"standard that was a parent follows the default", accountRow{admin: no, parent: true}, "kid", accountRow{admin: no, profile: "kid"}},
		{"unknown administrator status waits", accountRow{}, "kid", accountRow{}},
		{"manual standard is left alone", accountRow{admin: no, manual: true}, "kid", accountRow{admin: no, manual: true}},
		{"manual administrator is left alone", accountRow{admin: yes, manual: true, profile: "kid"}, "kid", accountRow{admin: yes, manual: true, profile: "kid"}},
	}
	for _, c := range cases {
		if got := applyRule(c.in, c.def); got != c.want {
			t.Errorf("%s: got %+v want %+v", c.name, got, c.want)
		}
	}
}

func TestAdministratorsAreParentsAndStandardAccountsFollowTheOnlyChild(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	var welcome proto.Welcome
	a.expect(proto.MsgWelcome, &welcome)

	a.send(proto.MsgState, proto.DeviceState{
		ActiveUser: "mia",
		Sessions: []proto.Session{
			sess("dad", "disconnected", true),
			sess("mia", "active", false),
			{User: "guest", State: "disconnected", Since: 0},
		},
	})
	// Enforcement starts right away: the device is told to fetch a new policy.
	expectPolicyAfter(t, a, welcome.PolicyRev)

	dad := e.waitAccount(devID, "dad", "dad", func(Account) bool { return true })
	if !isParent(dad) || !dad.Admin || !dad.Auto {
		t.Fatalf("an administrator is an automatic parent: %+v", dad)
	}
	for _, u := range []string{"mia", "guest"} {
		acc := e.waitAccount(devID, u, u, func(Account) bool { return true })
		if !mapped(kid.ID)(acc) || acc.Admin || !acc.Auto {
			t.Fatalf("%s: a standard account follows the only child: %+v", u, acc)
		}
	}
	pol := e.policyFor(tok)
	if len(pol.Accounts) != 2 || pol.Accounts["mia"] != kid.ID || pol.Accounts["guest"] != kid.ID || pol.Profiles[kid.ID] == nil {
		t.Fatalf("policy must monitor the standard accounts only: %+v", pol.Accounts)
	}
	if ov := e.overview(); len(ov.Unassigned) != 0 {
		t.Fatalf("nothing needs a choice: %+v", ov.Unassigned)
	}

	// The same state again changes nothing: no new revision. The events batch
	// is handled after the state, so its ack shows the state was processed.
	rev := e.policyRev()
	a.send(proto.MsgState, proto.DeviceState{Sessions: []proto.Session{sess("dad", "disconnected", true), sess("mia", "active", false)}})
	a.send(proto.MsgEvents, proto.EventsBatch{Seq: 1})
	a.expect(proto.MsgAck, nil)
	if e.policyRev() != rev {
		t.Fatal("a repeated report must not bump the policy revision")
	}
}

func TestSeveralChildrenWaitForTheDefault(t *testing.T) {
	e := newEnv(t)
	e.setup()
	mia := e.createProfile("Mia")
	sam := e.createProfile("Sam")
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	var welcome proto.Welcome
	a.expect(proto.MsgWelcome, &welcome)

	sendSessions(e, a, devID, sess("kid1", "active", false), sess("dad", "disconnected", true))
	if acc, _ := e.findAccount(devID, "kid1"); !unmapped(acc) || !acc.Auto {
		t.Fatalf("with two children and no default the account waits for a choice: %+v", acc)
	}
	if ov := e.overview(); len(ov.Unassigned) != 1 || ov.Unassigned[0].User != "kid1" {
		t.Fatalf("unassigned = %+v", ov.Unassigned)
	}

	// Choosing the default maps the waiting account and tells the device.
	rev := e.policyRev()
	if st := e.setDefaultProfile(&sam.ID); st != http.StatusOK {
		t.Fatalf("set default: %d", st)
	}
	expectPolicyAfter(t, a, rev)
	e.waitAccount(devID, "kid1", "kid1 mapped", mapped(sam.ID))
	if pol := e.policyFor(tok); pol.Accounts["kid1"] != sam.ID || pol.Accounts["dad"] != "" {
		t.Fatalf("policy accounts %+v", pol.Accounts)
	}

	// A new standard account follows the default, not the first child.
	sendSessions(e, a, devID, sess("kid2", "disconnected", false))
	e.waitAccount(devID, "kid2", "kid2 mapped", mapped(sam.ID))

	// Changing the default affects only accounts that are not mapped yet.
	if st := e.setDefaultProfile(&mia.ID); st != http.StatusOK {
		t.Fatalf("change default: %d", st)
	}
	sendSessions(e, a, devID, sess("kid3", "disconnected", false))
	e.waitAccount(devID, "kid3", "kid3 mapped", mapped(mia.ID))
	if acc, _ := e.findAccount(devID, "kid1"); !mapped(sam.ID)(acc) {
		t.Fatalf("changing the default must not move kid1: %+v", acc)
	}

	// Back to automatic with two children: nothing is assigned any more.
	if st := e.setDefaultProfile(nil); st != http.StatusOK {
		t.Fatalf("clear default: %d", st)
	}
	sendSessions(e, a, devID, sess("kid4", "disconnected", false))
	if acc, _ := e.findAccount(devID, "kid4"); !unmapped(acc) {
		t.Fatalf("kid4 must wait: %+v", acc)
	}
}

func TestDefaultChildMustExistAndIsClearedWithTheChild(t *testing.T) {
	e := newEnv(t)
	e.setup()
	mia := e.createProfile("Mia")
	sam := e.createProfile("Sam")
	bogus := "nope"
	if st := e.setDefaultProfile(&bogus); st != http.StatusBadRequest {
		t.Fatalf("unknown child: want 400, got %d", st)
	}
	empty := ""
	if st := e.setDefaultProfile(&empty); st != http.StatusOK {
		t.Fatalf("empty means automatic: %d", st)
	}
	var v SettingsView
	e.mustCall("GET", "/api/settings", nil, &v)
	if v.DefaultProfileID != nil {
		t.Fatalf("default must be null, got %q", *v.DefaultProfileID)
	}

	if st := e.setDefaultProfile(&sam.ID); st != http.StatusOK {
		t.Fatal(st)
	}
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	sendSessions(e, a, devID, sess("kid1", "active", false))
	e.waitAccount(devID, "kid1", "mapped to sam", mapped(sam.ID))

	// Deleting the default child clears the setting; the account falls back to
	// the only child left.
	e.mustCall("DELETE", "/api/profiles/"+sam.ID, nil, nil)
	e.mustCall("GET", "/api/settings", nil, &v)
	if v.DefaultProfileID != nil {
		t.Fatalf("deleting the default child must clear the setting, got %q", *v.DefaultProfileID)
	}
	e.waitAccount(devID, "kid1", "moved to mia", mapped(mia.ID))
	if pol := e.policyFor(tok); pol.Accounts["kid1"] != mia.ID {
		t.Fatalf("policy accounts %+v", pol.Accounts)
	}
}

func TestFirstChildAssignsAccountsThatWereNeverDecided(t *testing.T) {
	e := newEnv(t)
	e.setup()
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	var welcome proto.Welcome
	a.expect(proto.MsgWelcome, &welcome)

	sendSessions(e, a, devID, sess("auto", "disconnected", false), sess("chosen", "disconnected", false), sess("dad", "disconnected", true))
	// The parent decided "chosen" is not monitored before any child exists.
	e.mustCall("PUT", "/api/devices/"+devID+"/accounts/chosen", map[string]any{"profileId": nil, "parent": false}, nil)
	if ov := e.overview(); len(ov.Unassigned) != 2 {
		t.Fatalf("both standard accounts wait: %+v", ov.Unassigned)
	}

	rev := e.policyRev()
	kid := e.createProfile("Mia")
	expectPolicyAfter(t, a, rev)
	e.waitAccount(devID, "auto", "auto mapped", mapped(kid.ID))
	if acc, _ := e.findAccount(devID, "chosen"); !unmapped(acc) || acc.Auto {
		t.Fatalf("a decision of the parent is never overwritten: %+v", acc)
	}
	if acc, _ := e.findAccount(devID, "dad"); !isParent(acc) {
		t.Fatalf("dad: %+v", acc)
	}
	// Adding a second child does not take the account away from the first.
	e.createProfile("Sam")
	if acc, _ := e.findAccount(devID, "auto"); !mapped(kid.ID)(acc) {
		t.Fatalf("auto: %+v", acc)
	}
}

func TestParentDecisionsAreNeverOverwritten(t *testing.T) {
	e := newEnv(t)
	e.setup()
	mia := e.createProfile("Mia")
	sam := e.createProfile("Sam")
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)

	sendSessions(e, a, devID, sess("kid", "active", false), sess("teen", "disconnected", false), sess("mum", "disconnected", true))
	// The parent maps one account, marks a standard account as a parent, and
	// maps an administrator account to a child.
	e.mapAccount(devID, "kid", sam.ID)
	e.mustCall("PUT", "/api/devices/"+devID+"/accounts/teen", map[string]any{"profileId": nil, "parent": true}, nil)
	e.mapAccount(devID, "mum", mia.ID)
	for u, want := range map[string]func(Account) bool{"kid": mapped(sam.ID), "teen": isParent, "mum": mapped(mia.ID)} {
		acc := e.waitAccount(devID, u, u, func(Account) bool { return true })
		if !want(acc) || acc.Auto {
			t.Fatalf("%s: %+v", u, acc)
		}
	}

	// A default, then the agent reporting everything again, with flipped flags.
	if st := e.setDefaultProfile(&mia.ID); st != http.StatusOK {
		t.Fatal(st)
	}
	sendSessions(e, a, devID, sess("kid", "active", true), sess("teen", "disconnected", false), sess("mum", "disconnected", false))
	for u, want := range map[string]func(Account) bool{"kid": mapped(sam.ID), "teen": isParent, "mum": mapped(mia.ID)} {
		acc, _ := e.findAccount(devID, u)
		if !want(acc) || acc.Auto {
			t.Fatalf("%s must keep the parent's decision: %+v", u, acc)
		}
	}
	// Only the displayed badge follows the agent.
	if acc, _ := e.findAccount(devID, "kid"); !acc.Admin {
		t.Fatalf("admin flag must follow the agent: %+v", acc)
	}
	if pol := e.policyFor(tok); pol.Accounts["kid"] != sam.ID || pol.Accounts["mum"] != mia.ID || pol.Accounts["teen"] != "" {
		t.Fatalf("policy accounts %+v", pol.Accounts)
	}
}

func TestAdministratorStatusFlipsFollowTheRule(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	var welcome proto.Welcome
	a.expect(proto.MsgWelcome, &welcome)

	sendSessions(e, a, devID, sess("alex", "active", false))
	e.waitAccount(devID, "alex", "monitored", mapped(kid.ID))

	// The account becomes an administrator: it stops being monitored at once.
	rev := e.policyRev()
	sendSessions(e, a, devID, sess("alex", "active", true))
	expectPolicyAfter(t, a, rev)
	acc := e.waitAccount(devID, "alex", "parent", isParent)
	if !acc.Auto || !acc.Admin {
		t.Fatalf("alex: %+v", acc)
	}
	if pol := e.policyFor(tok); len(pol.Accounts) != 0 {
		t.Fatalf("an administrator must not be in the policy: %+v", pol.Accounts)
	}

	// And back: monitored again as the default child.
	rev = e.policyRev()
	sendSessions(e, a, devID, sess("alex", "active", false))
	expectPolicyAfter(t, a, rev)
	e.waitAccount(devID, "alex", "monitored again", mapped(kid.ID))
}

func TestAccountsFromEventsWaitForTheAgentToSayIfTheyAreAdministrators(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)

	a.send(proto.MsgEvents, proto.EventsBatch{Seq: 1, Events: []proto.Event{
		evt("x1", proto.KindWeb, "stranger", 1, proto.WebData{Host: "example.com"}),
	}})
	a.expect(proto.MsgAck, nil)
	acc := e.waitAccount(devID, "stranger", "created", func(Account) bool { return true })
	if !unmapped(acc) || !acc.Auto {
		t.Fatalf("an account of unknown kind is not guessed: %+v", acc)
	}
	// Creating a child does not guess either.
	e.createProfile("Sam")
	if acc, _ := e.findAccount(devID, "stranger"); !unmapped(acc) {
		t.Fatalf("stranger: %+v", acc)
	}
	// Neither does choosing a default.
	if st := e.setDefaultProfile(&kid.ID); st != http.StatusOK {
		t.Fatal(st)
	}
	if acc, _ := e.findAccount(devID, "stranger"); !unmapped(acc) {
		t.Fatalf("stranger: %+v", acc)
	}
	sendSessions(e, a, devID, sess("stranger", "disconnected", false))
	e.waitAccount(devID, "stranger", "mapped once known", mapped(kid.ID))
}

func TestDeviceStateCarriesAdminAndAutoFlags(t *testing.T) {
	e := newEnv(t)
	e.setup()
	kid := e.createProfile("Mia")
	devID, tok := e.pair("PC")
	a := e.dialAgent(tok)
	a.expect(proto.MsgWelcome, nil)
	sendSessions(e, a, devID, sess("dad", "active", true), sess("mia", "disconnected", false))
	d := e.device(devID)
	if d.State == nil || len(d.State.Sessions) != 2 || !d.State.Sessions[0].Admin || d.State.Sessions[1].Admin {
		t.Fatalf("sessions must carry the admin flag: %+v", d.State)
	}
	e.mapAccount(devID, "mia", kid.ID)
	if acc, _ := e.findAccount(devID, "mia"); acc.Auto {
		t.Fatalf("a mapping made by a parent is not automatic: %+v", acc)
	}
}

// ---------------------------------------------------------------- migration

func TestMigrationKeepsEveryExistingDecision(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	// The database as production has it: migrations 1 to 3 applied.
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		version, _ := strconv.Atoi(strings.SplitN(en.Name(), "_", 2)[0])
		if version > 3 {
			continue
		}
		script, _ := fs.ReadFile(migrationFS, "migrations/"+en.Name())
		if _, err := db.Exec(string(script)); err != nil {
			t.Fatalf("%s: %v", en.Name(), err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations VALUES(?, 0)`, version); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO devices(id, token_hash, name, os, paired_at) VALUES('d1', 'h', 'PC', 'windows', 1)`,
		`INSERT INTO profiles(id, name, color, created_at) VALUES('kid', 'Mia', '#fff', 1)`,
		`INSERT INTO device_accounts(device_id, os_user, profile_id, is_parent, first_seen) VALUES('d1', 'mia', 'kid', 0, 1)`,
		`INSERT INTO device_accounts(device_id, os_user, profile_id, is_parent, first_seen) VALUES('d1', 'dad', NULL, 1, 2)`,
		`INSERT INTO device_accounts(device_id, os_user, profile_id, is_parent, first_seen) VALUES('d1', 'guest', NULL, 0, 3)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	type row struct {
		manual int
		admin  sql.NullInt64
	}
	want := map[string]row{"mia": {manual: 1}, "dad": {manual: 1}, "guest": {manual: 0}}
	for user, w := range want {
		var got row
		if err := db.QueryRow(`SELECT manual, admin FROM device_accounts WHERE os_user = ?`, user).Scan(&got.manual, &got.admin); err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("%s: got %+v want %+v", user, got, w)
		}
	}
}
