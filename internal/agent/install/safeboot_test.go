package install

import (
	"reflect"
	"testing"
)

func TestSafeBootKeys(t *testing.T) {
	want := []string{
		`SYSTEM\CurrentControlSet\Control\SafeBoot\Minimal\HarborAgent`,
		`SYSTEM\CurrentControlSet\Control\SafeBoot\Network\HarborAgent`,
	}
	if got := safeBootKeys("HarborAgent"); !reflect.DeepEqual(got, want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	if safeBootValue != "Service" {
		t.Fatalf("the default value Windows expects is %q", "Service")
	}
}
