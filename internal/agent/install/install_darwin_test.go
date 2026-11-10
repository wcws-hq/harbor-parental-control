//go:build darwin

package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareLogFileIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil { // as launchd would have left it
		t.Fatal(err)
	}
	if err := prepareLogFile(path, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, err %v", st.Mode().Perm(), err)
	}
	if data, _ := os.ReadFile(path); string(data) != "old\n" {
		t.Fatalf("existing log content was lost: %q", data)
	}

	fresh := filepath.Join(t.TempDir(), "agent.log")
	if err := prepareLogFile(fresh, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(fresh); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("new file mode %v, err %v", st.Mode().Perm(), err)
	}
}

func TestNextStepsAdviseOnSafeMode(t *testing.T) {
	var out bytes.Buffer
	printNextSteps(&out, "/x")
	for _, want := range []string{"Safe Mode", "FileVault", "firmware password", "Screen Recording"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("next steps lack %q", want)
		}
	}
}
