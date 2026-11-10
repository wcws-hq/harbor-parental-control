package platform

import (
	"fmt"
	"net/netip"
	"testing"
)

const ioregRoot = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<array>
<dict>
	<key>IOConsoleLocked</key>
	<%s/>
	<key>IOConsoleUsers</key>
	<array>
		<dict>
			<key>kCGSSessionOnConsoleKey</key>
			<false/>
			<key>kCGSSessionUserIDKey</key>
			<integer>502</integer>
			<key>kCGSSessionUserNameKey</key>
			<string>parent</string>
		</dict>
		<dict>
			<key>CGSSessionScreenIsLocked</key>
			<%s/>
			<key>kCGSSessionOnConsoleKey</key>
			<true/>
			<key>kCGSSessionUserIDKey</key>
			<integer>501</integer>
			<key>kCGSSessionUserNameKey</key>
			<string>ayaan</string>
			<key>kCGSessionLongUserNameKey</key>
			<string>Ayaan &amp; Co</string>
		</dict>
	</array>
	<key>IOKitDiagnostics</key>
	<dict><key>Classes</key><dict><key>X</key><integer>1</integer></dict></dict>
</dict>
</array>
</plist>`

func ioregFixture(rootLocked, userLocked string) []byte {
	return fmt.Appendf(nil, ioregRoot, rootLocked, userLocked)
}

func TestParseConsoleUsers(t *testing.T) {
	for _, c := range []struct {
		name               string
		rootLocked, locked string
		want               bool
	}{
		{"unlocked", "false", "false", false},
		{"session flag", "false", "true", true},
		{"console flag", "true", "false", true},
	} {
		users, err := parseConsoleUsers(ioregFixture(c.rootLocked, c.locked))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(users) != 2 {
			t.Fatalf("%s: %d users", c.name, len(users))
		}
		if p := users[0]; p.name != "parent" || p.uid != 502 || p.onConsole || p.locked {
			t.Errorf("%s: parent = %+v (the console-wide flag belongs to the console user only)", c.name, p)
		}
		if k := users[1]; k.name != "ayaan" || k.uid != 501 || !k.onConsole || k.locked != c.want {
			t.Errorf("%s: ayaan = %+v, want locked=%v", c.name, k, c.want)
		}
	}
}

func TestParseConsoleUsersRejectsOtherOutput(t *testing.T) {
	for _, in := range []string{
		"",
		"not xml at all",
		`<plist version="1.0"><dict><key>Other</key><true/></dict></plist>`,
		`<plist version="1.0"><dict><key>IOConsoleUsers</key><dict/></dict></plist>`,
		`<plist version="1.0"><dict><key>IOConsoleUsers</key><array><dict><key>a</key>`,
	} {
		if users, err := parseConsoleUsers([]byte(in)); err == nil {
			t.Errorf("%q parsed as %+v", in, users)
		}
	}
}

func TestParseHIDIdle(t *testing.T) {
	out := `+-o Root
  | |   "HIDIdleTime" = 445294541
  | |   "Other" = 7
  | |   "HIDIdleTime" = 7200000000000
`
	if got, ok := parseHIDIdle(out); !ok || got != 0 {
		t.Errorf("shortest entry: got %d, %v", got, ok)
	}
	if got, ok := parseHIDIdle(`"HIDIdleTime" = 125000000000`); !ok || got != 125 {
		t.Errorf("got %d, %v", got, ok)
	}
	if _, ok := parseHIDIdle(`"HIDIdleTime" = notanumber`); ok {
		t.Error("garbage accepted")
	}
	if _, ok := parseHIDIdle(""); ok {
		t.Error("empty output accepted")
	}
}

func TestParseLsofOwner(t *testing.T) {
	out := "p100\nf4\nn127.0.0.1:47831->127.0.0.1:51000\np200\nf5\nn127.0.0.1:51000->127.0.0.1:47831\nf6\nn127.0.0.1:51001->127.0.0.1:47831\n"
	remote := netip.MustParseAddrPort("127.0.0.1:51000")
	local := netip.MustParseAddrPort("127.0.0.1:47831")
	if pid, ok := parseLsofOwner(out, remote, local); !ok || pid != 200 {
		t.Errorf("client end: pid %d, %v (the service's own end of the connection must not match)", pid, ok)
	}
	if _, ok := parseLsofOwner(out, netip.MustParseAddrPort("127.0.0.1:51002"), local); ok {
		t.Error("a connection nobody holds matched")
	}
	if _, ok := parseLsofOwner("n127.0.0.1:51000->127.0.0.1:47831\n", remote, local); ok {
		t.Error("a name line before any process line matched")
	}
}
