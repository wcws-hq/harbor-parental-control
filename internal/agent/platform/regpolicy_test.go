package platform

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

type fakeReg struct {
	vals map[[2]string]regEntry
	keys map[string]bool // keys that exist even without values
}

func newFakeReg() *fakeReg {
	return &fakeReg{vals: map[[2]string]regEntry{}, keys: map[string]bool{}}
}

func (f *fakeReg) Get(key, name string) (regEntry, bool, error) {
	e, ok := f.vals[[2]string{key, name}]
	return e, ok, nil
}
func (f *fakeReg) Set(e regEntry) error {
	f.vals[[2]string{e.Key, e.Name}] = e
	f.keys[e.Key] = true
	return nil
}
func (f *fakeReg) Delete(key, name string) error {
	delete(f.vals, [2]string{key, name})
	return nil
}
func (f *fakeReg) DeleteKeyIfEmpty(key string) error {
	for k := range f.vals {
		if k[0] == key {
			return nil
		}
	}
	delete(f.keys, key)
	return nil
}

func TestBrowserRegistryPolicies(t *testing.T) {
	got := map[string]regEntry{}
	for _, e := range browserRegistryPolicies() {
		got[e.Key+"|"+e.Name] = e
	}
	for _, key := range []string{`SOFTWARE\Policies\Google\Chrome`, `SOFTWARE\Policies\Microsoft\Edge`} {
		if e := got[key+"|ProxyMode"]; e.Kind != regString || e.Str != "fixed_servers" {
			t.Errorf("%s ProxyMode = %+v", key, e)
		}
		if e := got[key+"|QuicAllowed"]; e.Kind != regDWord || e.DWord != 0 {
			t.Errorf("%s QuicAllowed = %+v", key, e)
		}
		if e := got[key+"|BuiltInDnsClientEnabled"]; e.Kind != regDWord || e.DWord != 0 {
			t.Errorf("%s BuiltInDnsClientEnabled = %+v", key, e)
		}
		if e := got[key+"|DnsOverHttpsMode"]; e.Kind != regString || e.Str != "off" {
			t.Errorf("%s DnsOverHttpsMode = %+v", key, e)
		}
	}
}

func TestRegPoliciesApplyAndRevert(t *testing.T) {
	chrome := `SOFTWARE\Policies\Google\Chrome`
	reg := newFakeReg()
	// An administrator already pinned a proxy mode and an unrelated policy exists.
	_ = reg.Set(regEntry{Key: chrome, Name: "ProxyMode", Kind: regString, Str: "direct"})
	_ = reg.Set(regEntry{Key: chrome, Name: "HomepageLocation", Kind: regString, Str: "https://example.com"})

	undo, err := applyRegPolicies(reg, browserRegistryPolicies(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if e, _, _ := reg.Get(chrome, "ProxyMode"); e.Str != "fixed_servers" {
		t.Fatalf("ProxyMode not applied: %+v", e)
	}
	again, err := applyRegPolicies(reg, browserRegistryPolicies(), undo)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, undo) {
		t.Fatal("a second apply must not change the undo records")
	}

	if err := revertRegPolicies(reg, again); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := reg.Get(chrome, "ProxyMode"); e.Str != "direct" {
		t.Errorf("ProxyMode must be restored, got %+v", e)
	}
	if _, found, _ := reg.Get(chrome, "QuicAllowed"); found {
		t.Error("QuicAllowed must be removed")
	}
	if _, found, _ := reg.Get(chrome, "HomepageLocation"); !found {
		t.Error("foreign value must stay")
	}
	if !reg.keys[chrome] {
		t.Error("Chrome key still holds foreign values and must stay")
	}
	if reg.keys[`SOFTWARE\Policies\Microsoft\Edge`] {
		t.Error("Edge key was created by Harbor and must be removed once empty")
	}
}

func TestRegUndoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "undo.json")
	if undo, err := loadRegUndo(path); err != nil || undo != nil {
		t.Fatalf("missing file: %v %v", undo, err)
	}
	want := []regUndo{
		{Key: "K", Name: "A", Had: true, Prev: regEntry{Key: "K", Name: "A", Kind: regDWord, DWord: 7}},
		{Key: "K", Name: "B"},
	}
	if err := saveRegUndo(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadRegUndo(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
}

type failingReg struct{ fakeReg }

func (f *failingReg) Delete(string, string) error { return errors.New("boom") }

func TestRevertKeepsGoingAfterError(t *testing.T) {
	reg := &failingReg{*newFakeReg()}
	undo, err := applyRegPolicies(reg, browserRegistryPolicies(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := revertRegPolicies(reg, undo); err == nil {
		t.Fatal("the delete failure must be reported")
	}
}
