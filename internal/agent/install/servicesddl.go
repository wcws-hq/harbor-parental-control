package install

import (
	"regexp"
	"strconv"
	"strings"
)

// A Windows service is protected by its security descriptor. Harbor relies on
// the default one created with the service, which lets only SYSTEM and
// Administrators stop it or change it. unsafeServiceACEs checks that nothing
// has widened that, so the installer can refuse to continue if it has.

// Rights a non-administrator must not hold on the service, as access mask bits.
const (
	svcChangeConfig = 0x0002
	svcStop         = 0x0020
	accessDelete    = 0x00010000
	accessWriteDAC  = 0x00040000
	accessWriteOwn  = 0x00080000
	genericAll      = 0x10000000
	genericExecute  = 0x20000000
	genericWrite    = 0x40000000
	dangerousMask   = svcChangeConfig | svcStop | accessDelete | accessWriteDAC | accessWriteOwn |
		genericAll | genericExecute | genericWrite
)

// SDDL right abbreviations that carry one of the dangerous bits for services.
var dangerousRights = map[string]bool{
	"DC": true, // change config
	"WP": true, // stop
	"SD": true, // delete
	"WD": true, // write DACL
	"WO": true, // write owner
	"GA": true,
	"GX": true,
	"GW": true,
}

var trustedTrustees = map[string]bool{
	"SY": true, "BA": true, "S-1-5-18": true, "S-1-5-32-544": true,
}

var aceRe = regexp.MustCompile(`\(([^()]*)\)`)

// unsafeServiceACEs returns the allow entries of an SDDL string that give
// someone other than SYSTEM or Administrators a right to stop, reconfigure or
// delete the service.
func unsafeServiceACEs(sddl string) []string {
	var bad []string
	for _, m := range aceRe.FindAllStringSubmatch(sddl, -1) {
		f := strings.Split(m[1], ";")
		if len(f) < 6 || f[0] != "A" && f[0] != "OA" {
			continue
		}
		if trustedTrustees[strings.ToUpper(f[5])] {
			continue
		}
		if grantsDangerousRight(f[2]) {
			bad = append(bad, m[0])
		}
	}
	return bad
}

func grantsDangerousRight(rights string) bool {
	if strings.HasPrefix(rights, "0x") || strings.HasPrefix(rights, "0X") {
		mask, err := strconv.ParseUint(rights[2:], 16, 32)
		return err != nil || mask&dangerousMask != 0
	}
	for i := 0; i+2 <= len(rights); i += 2 {
		if dangerousRights[rights[i:i+2]] {
			return true
		}
	}
	return false
}
