package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatesBySize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "agent.log")
	f, err := Open(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := strings.Repeat("a", 40) + "\n"
	for i := 0; i < 7; i++ {
		if _, err := f.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	cur, _ := os.ReadFile(path)
	old, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal("no rotated file")
	}
	if len(cur) > 100 || len(old) > 100 || len(cur) == 0 || len(old) == 0 {
		t.Fatalf("sizes cur=%d old=%d", len(cur), len(old))
	}
	if _, err := os.Stat(path + ".2"); err == nil {
		t.Fatal("more than one old generation kept")
	}
}

func TestAppendsToExistingFileAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.log")
	f, _ := Open(path, 1<<20)
	f.Write([]byte("one\n"))
	f.Close()
	f, _ = Open(path, 1<<20)
	f.Write([]byte("two\n"))
	f.Close()
	b, _ := os.ReadFile(path)
	if string(b) != "one\ntwo\n" {
		t.Fatalf("content = %q", b)
	}
	if _, err := f.Write([]byte("x")); err == nil {
		t.Fatal("write after close succeeded")
	}
}
