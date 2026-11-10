package platform

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

var aceRe = regexp.MustCompile(`\(([^)]*)\)`)

// trustees returns the trustee of each entry of an SDDL string and checks that
// every entry is an allow entry with the given flags.
func trustees(t *testing.T, sddl string) (header string, rights map[string]string) {
	t.Helper()
	rights = map[string]string{}
	i := strings.Index(sddl, "(")
	if i < 0 {
		t.Fatalf("%q has no entries", sddl)
	}
	for _, m := range aceRe.FindAllStringSubmatch(sddl, -1) {
		f := strings.Split(m[1], ";")
		if len(f) != 6 || f[0] != "A" {
			t.Fatalf("entry %q is not a plain allow entry", m[1])
		}
		rights[f[5]] = f[2]
	}
	return sddl[:i], rights
}

func TestDataDirSDDLIsAdminOnly(t *testing.T) {
	header, rights := trustees(t, dataDirSDDL)
	if header != "D:PAI" {
		t.Fatalf("header %q: the list must be protected from inherited entries", header)
	}
	if !reflect.DeepEqual(rights, map[string]string{"SY": "FA", "BA": "FA"}) {
		t.Fatalf("data folder grants %v, want full control for SYSTEM and Administrators only", rights)
	}
	if !strings.Contains(dataDirSDDL, "OICI") {
		t.Fatal("entries must be inherited by files and folders")
	}
}

func TestDataFileSDDLIsAdminOnly(t *testing.T) {
	header, rights := trustees(t, dataFileSDDL)
	if header != "D:PAI" || !reflect.DeepEqual(rights, map[string]string{"SY": "FA", "BA": "FA"}) {
		t.Fatalf("file list %q grants %v", header, rights)
	}
}

func TestInstallDirSDDLGivesUsersReadOnly(t *testing.T) {
	header, rights := trustees(t, installDirSDDL)
	if header != "D:PAI" {
		t.Fatalf("header %q", header)
	}
	want := map[string]string{"SY": "FA", "BA": "FA", "BU": "0x1200a9"}
	if !reflect.DeepEqual(rights, want) {
		t.Fatalf("install folder grants %v, want %v", rights, want)
	}
	// 0x1200a9 is read and execute: no write, append, delete or permission bits.
	const mask = 0x1200a9
	if mask&(0x2|0x4|0x10|0x40|0x100|0x10000|0x40000|0x80000) != 0 {
		t.Fatal("the users' mask contains a write bit")
	}
}

func TestTrustedSID(t *testing.T) {
	for _, sid := range []string{"S-1-5-18", "S-1-5-32-544", "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"} {
		if !trustedSID(sid) {
			t.Errorf("%s must be trusted", sid)
		}
	}
	for _, sid := range []string{"S-1-5-32-545", "S-1-1-0", "S-1-5-11", "S-1-5-21-1-2-3-1001", "S-1-3-0", ""} {
		if trustedSID(sid) {
			t.Errorf("%s must not be trusted", sid)
		}
	}
}

func TestUntrustedGrants(t *testing.T) {
	clean := []accessEntry{{true, "S-1-5-18"}, {true, "S-1-5-32-544"}}
	if got := untrustedGrants(clean); got != nil {
		t.Fatalf("clean list reported %v", got)
	}
	planted := []accessEntry{{true, "S-1-5-18"}, {true, "S-1-5-21-1-2-3-1001"}, {true, "S-1-5-21-1-2-3-1001"}, {true, "S-1-1-0"}}
	if got := untrustedGrants(planted); !reflect.DeepEqual(got, []string{"S-1-5-21-1-2-3-1001", "S-1-1-0"}) {
		t.Fatalf("planted list reported %v", got)
	}
	// A deny entry for an outsider grants them nothing.
	if got := untrustedGrants([]accessEntry{{true, "S-1-5-18"}, {false, "S-1-1-0"}}); got != nil {
		t.Fatalf("a deny entry was reported: %v", got)
	}
	if got := untrustedGrants([]accessEntry{{true, "entry type 9"}}); len(got) != 1 {
		t.Fatalf("an entry of an unknown kind must count as a grant: %v", got)
	}
}

func TestQuarantineName(t *testing.T) {
	now := time.Date(2026, 11, 9, 14, 30, 5, 0, time.UTC)
	a, err := quarantineName(`C:\ProgramData\Harbor`, now)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := quarantineName(`C:\ProgramData\Harbor`, now)
	if !strings.HasPrefix(a, `C:\ProgramData\Harbor.quarantine-20261109-143005-`) || len(a) != len(`C:\ProgramData\Harbor.quarantine-20261109-143005-`)+12 {
		t.Fatalf("name %q", a)
	}
	if a == b {
		t.Fatal("the name must not be guessable from the time alone")
	}
}
