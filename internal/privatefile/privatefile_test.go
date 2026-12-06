package privatefile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestWriteReplacesTheFileOwnerOnly: Write creates missing folders and the file
// owner-only, replaces earlier contents, tightens a file that was open to
// others, and leaves no temporary file behind.
func TestWriteReplacesTheFileOwnerOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "querylynx")
	path := filepath.Join(dir, "config.json")

	if err := Write(path, []byte("first\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("second\n")); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "second\n" {
		t.Fatalf("contents %q, %v; want the second write", raw, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("folder holds %v (%v); want only config.json", entries, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	for p, want := range map[string]os.FileMode{path: 0o600, dir: 0o700} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s: mode %04o, want %04o", p, got, want)
		}
	}
}
