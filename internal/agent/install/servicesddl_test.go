package install

import "testing"

func TestDefaultServiceSDDLIsSafe(t *testing.T) {
	// What Windows gives a new service: SYSTEM and Administrators control it,
	// interactive and service users may only query it.
	const def = "D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)(A;;CCLCSWLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)"
	if bad := unsafeServiceACEs(def); len(bad) != 0 {
		t.Fatalf("default descriptor flagged: %v", bad)
	}
}

func TestWidenedServiceSDDLIsFlagged(t *testing.T) {
	cases := map[string]string{
		"users may stop":         "D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCLCSWRPWPLOCRRC;;;BU)",
		"users may reconfigure":  "D:(A;;CCDCLCSWLOCRRC;;;AU)",
		"everyone full":          "D:(A;;GA;;;WD)",
		"hex mask with stop":     "D:(A;;0x20;;;IU)",
		"hex mask write dac":     "D:(A;;0x40000;;;BU)",
		"unparseable hex denied": "D:(A;;0xZZ;;;BU)",
	}
	for name, sddl := range cases {
		if bad := unsafeServiceACEs(sddl); len(bad) != 1 {
			t.Errorf("%s: got %v from %q", name, bad, sddl)
		}
	}
}

func TestDenyAndReadOnlyEntriesAreIgnored(t *testing.T) {
	for _, sddl := range []string{
		"D:(D;;WP;;;BU)",
		"D:(A;;0x4;;;BU)",
		"D:(A;;LCLO;;;BU)",
		"D:(A;;GR;;;BU)",
	} {
		if bad := unsafeServiceACEs(sddl); len(bad) != 0 {
			t.Errorf("%q wrongly flagged: %v", sddl, bad)
		}
	}
}
