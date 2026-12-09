package secret

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestFileStoreKeepsPasswordsByConnection: passwords round-trip by connection
// name, the file and its folder are owner-only, and deleting the last
// password removes the file.
func TestFileStoreKeepsPasswordsByConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "querylynx", "secrets.json")
	store := File(path)

	if _, err := store.Get("fleet"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before any password: got %v, want ErrNotFound", err)
	}
	const tricky = `p@ss "w/" \ünïcode' <&>`
	if err := store.Set("fleet", tricky); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("shop", "shop-pw"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get("fleet"); err != nil || got != tricky {
		t.Fatalf("fleet: got %q, %v; want %q", got, err, tricky)
	}
	if runtime.GOOS != "windows" {
		assertMode(t, path, 0o600)
		assertMode(t, filepath.Dir(path), 0o700)
	}

	if err := store.Delete("fleet"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("fleet"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: got %v, want ErrNotFound", err)
	}
	if err := store.Delete("fleet"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: got %v, want ErrNotFound", err)
	}
	if got, err := store.Get("shop"); err != nil || got != "shop-pw" {
		t.Fatalf("shop after deleting fleet: got %q, %v", got, err)
	}
	if err := store.Delete("shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file should be gone once it holds no password: %v", err)
	}
}

// TestFileStoreRefusesAFileOthersCanOpen: like ssh with a private key, every
// operation fails on a file other users can read, says how to fix it, and
// does not show the password.
func TestFileStoreRefusesAFileOthersCanOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	path := filepath.Join(t.TempDir(), "secrets.json")
	store := File(path)
	if err := store.Set("fleet", "Leaky-Secret-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	_, getErr := store.Get("fleet")
	operations := map[string]error{
		"get":    getErr,
		"set":    store.Set("shop", "other"),
		"delete": store.Delete("fleet"),
	}
	for name, err := range operations {
		if err == nil || !strings.Contains(err.Error(), "chmod 600 "+path) {
			t.Errorf("%s: got %v, want a refusal that names chmod 600", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "Leaky-Secret-1") {
			t.Errorf("%s: the error shows the password: %v", name, err)
		}
	}
	assertMode(t, path, 0o644) // refused, not silently rewritten
}

// TestFileStoreErrorsNeverQuoteTheFile: a damaged file is reported without
// quoting it. The JSON decoder quotes an unknown field's name, and a hand
// edit can put a password where a name belongs, as here.
func TestFileStoreErrorsNeverQuoteTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.json")
	damaged := `{"passwords": {"fleet": "x"}, "Hunter2-Secret": ""}`
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := File(path).Get("fleet")
	if err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Fatalf("got %v, want a damaged-file error", err)
	}
	if strings.Contains(err.Error(), "Hunter2") {
		t.Fatalf("the error quotes the file: %v", err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s: mode %04o, want %04o", path, got, want)
	}
}
