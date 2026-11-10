package platform

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

type fakeNRPT struct {
	rules  map[string]nrptRule
	parent map[string]bool // parent keys that exist
	sets   int
	failOn string // key whose Set fails
}

func newFakeNRPT() *fakeNRPT {
	return &fakeNRPT{rules: map[string]nrptRule{}, parent: map[string]bool{}}
}

func (f *fakeNRPT) Get(key string) (nrptRule, bool, error) {
	r, ok := f.rules[key]
	return r, ok, nil
}

func (f *fakeNRPT) Set(key string, r nrptRule) error {
	if key == f.failOn {
		return errors.New("access denied")
	}
	f.sets++
	f.rules[key] = r
	f.parent[key[:strings.LastIndex(key, `\`)]] = true
	return nil
}

func (f *fakeNRPT) DeleteKey(key string) (bool, error) {
	_, ok := f.rules[key]
	delete(f.rules, key)
	return ok, nil
}

func (f *fakeNRPT) DeleteKeyIfEmpty(key string) error {
	for k := range f.rules {
		if strings.HasPrefix(k, key+`\`) {
			return nil
		}
	}
	delete(f.parent, key)
	return nil
}

func TestHarborNRPTRule(t *testing.T) {
	r := harborNRPTRule()
	want := nrptRule{Names: []string{"."}, Servers: "127.0.0.1;::1", ConfigOptions: 8, Version: 1}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("rule = %+v", r)
	}
	keys := nrptRuleKeys()
	if len(keys) != 2 ||
		keys[0] != `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig\`+nrptRuleID ||
		keys[1] != `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig\`+nrptRuleID {
		t.Fatalf("keys = %v", keys)
	}
	if !strings.HasPrefix(nrptRuleID, "{") || !strings.HasSuffix(nrptRuleID, "}") || len(nrptRuleID) != 38 {
		t.Fatalf("rule id %q is not a GUID", nrptRuleID)
	}
}

func TestApplyNRPTIsIdempotent(t *testing.T) {
	s := newFakeNRPT()
	changed, err := applyNRPT(s)
	if err != nil || !changed || s.sets != 2 {
		t.Fatalf("first apply: changed=%v err=%v sets=%d", changed, err, s.sets)
	}
	if !nrptApplied(s) {
		t.Fatal("rule not reported as applied")
	}
	changed, err = applyNRPT(s)
	if err != nil || changed || s.sets != 2 {
		t.Fatalf("second apply wrote again: changed=%v err=%v sets=%d", changed, err, s.sets)
	}
}

func TestApplyNRPTRepairsWhatChanged(t *testing.T) {
	keys := nrptRuleKeys()
	cases := map[string]func(s *fakeNRPT){
		"local rule purged by the DNS client": func(s *fakeNRPT) { delete(s.rules, keys[1]) },
		"policy rule deleted":                 func(s *fakeNRPT) { delete(s.rules, keys[0]) },
		"servers changed": func(s *fakeNRPT) {
			r := s.rules[keys[0]]
			r.Servers = "8.8.8.8"
			s.rules[keys[0]] = r
		},
		"names changed": func(s *fakeNRPT) {
			r := s.rules[keys[1]]
			r.Names = []string{".example.com"}
			s.rules[keys[1]] = r
		},
		"damaged value reads as zero": func(s *fakeNRPT) { s.rules[keys[0]] = nrptRule{Servers: "127.0.0.1;::1"} },
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			s := newFakeNRPT()
			if _, err := applyNRPT(s); err != nil {
				t.Fatal(err)
			}
			damage(s)
			if nrptApplied(s) {
				t.Fatal("damaged rule counted as applied")
			}
			changed, err := applyNRPT(s)
			if err != nil || !changed || !nrptApplied(s) {
				t.Fatalf("not repaired: changed=%v err=%v", changed, err)
			}
		})
	}
}

func TestApplyNRPTReportsFailureAndKeepsGoingState(t *testing.T) {
	s := newFakeNRPT()
	s.failOn = nrptRuleKeys()[1]
	changed, err := applyNRPT(s)
	if err == nil || !changed {
		t.Fatalf("changed=%v err=%v: the policy rule was written, so the caller must still refresh", changed, err)
	}
	if nrptApplied(s) {
		t.Fatal("a half applied rule must not count as applied")
	}
}

func TestRemoveNRPTLeavesOtherRules(t *testing.T) {
	s := newFakeNRPT()
	other := nrptRule{Names: []string{".corp.example"}, Servers: "10.0.0.1", ConfigOptions: 8, Version: 1}
	otherKey := nrptPolicyBase + `\{11111111-2222-3333-4444-555555555555}`
	if err := s.Set(otherKey, other); err != nil {
		t.Fatal(err)
	}
	if _, err := applyNRPT(s); err != nil {
		t.Fatal(err)
	}

	removed, err := removeNRPT(s)
	if err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	for _, key := range nrptRuleKeys() {
		if _, ok := s.rules[key]; ok {
			t.Fatalf("%s still present", key)
		}
	}
	if got := s.rules[otherKey]; !reflect.DeepEqual(got, other) {
		t.Fatalf("someone else's rule was touched: %+v", got)
	}
	if !s.parent[nrptPolicyBase] {
		t.Fatal("the policy key still holds another rule and must stay")
	}
}

func TestRemoveNRPTDropsEmptyPolicyKey(t *testing.T) {
	s := newFakeNRPT()
	if _, err := applyNRPT(s); err != nil {
		t.Fatal(err)
	}
	removed, err := removeNRPT(s)
	if err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	// An empty policy key would make Windows ignore every local rule.
	if s.parent[nrptPolicyBase] {
		t.Fatal("the empty policy key was left behind")
	}
	if len(s.rules) != 0 {
		t.Fatalf("rules left: %v", s.rules)
	}

	removed, err = removeNRPT(s)
	if err != nil || removed {
		t.Fatalf("second removal: removed=%v err=%v", removed, err)
	}
}
