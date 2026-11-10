package platform

import (
	"reflect"
	"testing"
)

func TestParseNetworkServices(t *testing.T) {
	out := "An asterisk (*) denotes that a network service is disabled.\nWi-Fi\nThunderbolt Bridge\n*USB 10/100 LAN\n\n"
	want := []string{"Wi-Fi", "Thunderbolt Bridge"}
	if got := parseNetworkServices(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if got := parseNetworkServices(""); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestParseProxyInfo(t *testing.T) {
	got := parseProxyInfo("Enabled: Yes\nServer: 127.0.0.1\nPort: 47830\nAuthenticated Proxy Enabled: 0\n")
	if !got.enabled || got.server != "127.0.0.1" || got.port != 47830 {
		t.Fatalf("got %+v", got)
	}
	off := parseProxyInfo("Enabled: No\nServer: \nPort: 0\nAuthenticated Proxy Enabled: 0\n")
	if off.enabled || off.port != 0 {
		t.Fatalf("got %+v", off)
	}
}

func TestParsePfToken(t *testing.T) {
	if got := parsePfToken("No ALTQ support in kernel\npf enabled\nToken : 18446744073709551615\n"); got != "18446744073709551615" {
		t.Fatalf("got %q", got)
	}
	if got := parsePfToken("pf already enabled"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestParseSecurityHashes(t *testing.T) {
	out := `keychain: "/Library/Keychains/System.keychain"
version: 512
SHA-1 hash: 0123456789abcdef0123456789abcdef01234567
    "alis"<blob>="x"
SHA-1 hash: FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF
`
	got := parseSecurityHashes(out)
	if len(got) != 2 || !got["0123456789ABCDEF0123456789ABCDEF01234567"] || !got["FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF"] {
		t.Fatalf("got %v", got)
	}
}

func TestParseLoginWindowUIDs(t *testing.T) {
	out := `    0 /sbin/launchd
  501 /System/Library/CoreServices/loginwindow.app/Contents/MacOS/loginwindow
  502 /System/Library/CoreServices/loginwindow.app/Contents/MacOS/loginwindow
  501 /System/Library/CoreServices/loginwindow.app/Contents/MacOS/loginwindow
   88 /System/Library/CoreServices/loginwindow.app/Contents/MacOS/loginwindow
  503 /Applications/Some Other App.app/Contents/MacOS/Other
`
	if got, want := parseLoginWindowUIDs(out), []int{501, 502}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseDsclList(t *testing.T) {
	out := "alice                   501\n_spotlight              89\nbob smith               502\nroot                    0\n\n"
	want := map[string]string{"alice": "501", "_spotlight": "89", "bob smith": "502", "root": "0"}
	if got := parseDsclList(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := parseDsclList(""); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestParseGroupMembers(t *testing.T) {
	got := parseGroupMembers("GroupMembership: root Alice dad\n")
	if !reflect.DeepEqual(got, map[string]bool{"root": true, "alice": true, "dad": true}) {
		t.Fatalf("got %v", got)
	}
	wrapped := parseGroupMembers("GroupMembership:\n root alice\n")
	if !wrapped["alice"] || len(wrapped) != 2 {
		t.Fatalf("got %v", wrapped)
	}
	if got := parseGroupMembers("<dscl_cmd> DS Error: -14136 (eDSRecordNotFound)\n"); len(got) != 0 {
		t.Fatalf("an error text must give no members: %v", got)
	}
}

func TestMacLocalAccounts(t *testing.T) {
	uids := map[string]string{
		"Alice": "501", "bob": "502", "root": "0", "nobody": "-2", "_www": "70", "Guest": "201",
		"sharer": "503", "svc": "abc", "_hidden": "600",
	}
	shells := map[string]string{"Alice": "/bin/zsh", "bob": "/bin/zsh", "sharer": "/usr/bin/false"}
	admins := map[string]bool{"root": true, "alice": true}
	want := []localAccount{{Name: "alice", Admin: true}, {Name: "bob"}}
	if got := macLocalAccounts(uids, shells, admins); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}
