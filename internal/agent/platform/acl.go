package platform

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// SDDL strings for the folders and files Harbor owns on Windows. All are
// protected (no inheritance from the parent) and grant SYSTEM (SY) and
// Administrators (BA) full control. The install directory also lets every user
// (BU) read and run the helper binary. Kept here, without a build tag, so the
// strings are tested on every platform.
const (
	dataDirSDDL    = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	installDirSDDL = "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"
	// dataFileSDDL is for a file inside a folder being locked down.
	dataFileSDDL = "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)"
)

// Well-known SIDs that may own and change Harbor's folders: SYSTEM,
// Administrators and TrustedInstaller.
const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidTrustedInst    = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

func trustedSID(sid string) bool {
	return sid == sidSystem || sid == sidAdministrators || sid == sidTrustedInst
}

// accessEntry is one allow or deny entry of an access control list, reduced to
// what the trust check needs.
type accessEntry struct {
	allow bool
	sid   string
}

// untrustedGrants lists the SIDs, other than SYSTEM and administrators, that an
// access list grants anything to. The data folder holds the device token and
// the root CA key, so any access at all by someone else, not only write access,
// makes it untrustworthy.
func untrustedGrants(entries []accessEntry) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.allow && !trustedSID(e.sid) && !seen[e.sid] {
			seen[e.sid] = true
			out = append(out, e.sid)
		}
	}
	return out
}

// quarantineName is the new name for a data folder that cannot be trusted:
// beside it, timestamped, with a random part so nobody can guess it.
func quarantineName(dir string, now time.Time) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return dir + ".quarantine-" + now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:]), nil
}
