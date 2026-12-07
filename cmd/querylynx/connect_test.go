package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"querylynx/internal/config"
	"querylynx/internal/secret"
)

// scriptedPrompter answers prompts from lines, as a script piping stdin would.
func scriptedPrompter(lines ...string) (*prompter, *strings.Builder) {
	out := &strings.Builder{}
	return &prompter{in: bufio.NewReader(strings.NewReader(strings.Join(lines, "\n") + "\n")), out: out}, out
}

// memoryStores stands in for the keychain and the password file, so a test
// never touches the user's real stores. connect saves new passwords to saveTo.
func memoryStores(saveTo string) (passwordStores, map[string]secret.Memory) {
	stores := map[string]secret.Memory{
		config.PasswordFromKeychain: {},
		config.PasswordFromFile:     {},
	}
	open := func(from string) (secret.Store, error) {
		store, ok := stores[from]
		if !ok {
			return nil, fmt.Errorf("no store %q", from)
		}
		return store, nil
	}
	return passwordStores{saveTo: saveTo, open: open}, stores
}

// TestChoosePasswordStore: the keychain is the default where this build has
// one; the password file is used without asking only where it has none.
func TestChoosePasswordStore(t *testing.T) {
	defaultStore := config.PasswordFromFile
	if secret.KeychainSupported {
		defaultStore = config.PasswordFromKeychain
	}
	if got, err := choosePasswordStore(""); err != nil || got != defaultStore {
		t.Errorf(`"": got %q, %v; want %q`, got, err, defaultStore)
	}
	if got, err := choosePasswordStore("file"); err != nil || got != config.PasswordFromFile {
		t.Errorf(`"file": got %q, %v`, got, err)
	}
	_, err := choosePasswordStore("keychain")
	if secret.KeychainSupported && err != nil {
		t.Errorf(`"keychain": %v`, err)
	}
	if !secret.KeychainSupported && !errors.Is(err, secret.ErrUnsupported) {
		t.Errorf(`"keychain" without a keychain: got %v, want ErrUnsupported`, err)
	}
	if _, err := choosePasswordStore("vault"); err == nil {
		t.Error(`"vault": want an error`)
	}
}

// TestConnectSavesNothingWhenTheCheckFails: an unreachable database leaves no
// config file and no stored password.
func TestConnectSavesNothingWhenTheCheckFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	stores, saved := memoryStores(config.PasswordFromFile)
	p, out := scriptedPrompter("postgresql://reader:Secret1@127.0.0.1:1/app?connect_timeout=2", "Test app")

	err := connect(context.Background(), p, path, "app", stores)
	if err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("got %v, want a failed check", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("config file written despite the failed check")
	}
	for from, store := range saved {
		if len(store) != 0 {
			t.Errorf("password stored in %s despite the failed check: %v", from, store)
		}
	}
	if strings.Contains(out.String(), "Secret1") {
		t.Errorf("output shows the password:\n%s", out)
	}
}

func TestConnectRejectsANonURL(t *testing.T) {
	p, _ := scriptedPrompter("host=db user=reader password=x")
	stores, _ := memoryStores(config.PasswordFromKeychain)
	err := connect(context.Background(), p, filepath.Join(t.TempDir(), "config.json"), "app", stores)
	if err == nil || !strings.Contains(err.Error(), "want a connection URL") {
		t.Fatalf("got %v", err)
	}
}

// TestDisconnectRemovesTheConnectionAndPassword: disconnect deletes the
// password from the store the connection names and leaves every other
// connection and password alone.
func TestDisconnectRemovesTheConnectionAndPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Config{Path: path, Connections: map[string]config.Connection{
		"app":   {DSN: "postgresql://reader@db/app", PasswordFrom: config.PasswordFromKeychain},
		"shop":  {DSN: "postgresql://reader@db/shop", PasswordFrom: config.PasswordFromFile},
		"other": {DSN: "postgresql://reader@db/other", PasswordFrom: config.PasswordFromKeychain},
	}}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	stores, saved := memoryStores(config.PasswordFromKeychain)
	keychain, file := saved[config.PasswordFromKeychain], saved[config.PasswordFromFile]
	keychain["app"], keychain["other"], file["shop"] = "pw-app", "pw-other", "pw-shop"

	out := &strings.Builder{}
	if err := disconnect(out, path, "app", stores.open); err != nil {
		t.Fatal(err)
	}
	if err := disconnect(out, path, "shop", stores.open); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(path)
	if err != nil || len(loaded.Connections) != 1 {
		t.Fatalf("after disconnect: config %v (%v), want only other", loaded.Connections, err)
	}
	if len(keychain) != 1 || keychain["other"] != "pw-other" || len(file) != 0 {
		t.Fatalf("after disconnect: keychain %v, file %v; want only other's password", keychain, file)
	}
	if err := disconnect(out, path, "app", stores.open); err == nil {
		t.Fatal("disconnecting twice should report the missing connection")
	}
	if strings.Contains(out.String(), "pw-") {
		t.Fatalf("output shows a password:\n%s", out)
	}
}

func TestParseClaudeGetKeepsNoEnvironmentValues(t *testing.T) {
	out := `querylynx:
  Scope: Local config (private to you in this project)
  Status: ✔ Connected
  Type: stdio
  Command: /Users/me/querylynx/bin/querylynx
  Args: mcp --config /Users/me/querylynx/config.example.json
  Environment:
    QUERYLYNX_TEST_DSN=postgresql://reader:Secret1@db/app

To remove this server, run: claude mcp remove querylynx -s local`
	reg, err := parseClaudeGet(out)
	if err != nil {
		t.Fatal(err)
	}
	want := registration{scope: "local", command: "/Users/me/querylynx/bin/querylynx", args: "mcp --config /Users/me/querylynx/config.example.json", hasEnv: true}
	if reg != want {
		t.Fatalf("got %+v\nwant %+v", reg, want)
	}

	// Claude Code 2026-12 prints the header with nothing under it when the
	// registration has no environment values.
	empty := `querylynx:
  Scope: User config (available in all your projects)
  Status: ✔ Connected
  Type: stdio
  Command: /Users/me/querylynx/bin/querylynx
  Args: mcp
  Environment:

To remove this server, run: claude mcp remove querylynx -s user`
	reg, err = parseClaudeGet(empty)
	if err != nil {
		t.Fatal(err)
	}
	want = registration{scope: "user", command: "/Users/me/querylynx/bin/querylynx", args: "mcp"}
	if reg != want {
		t.Fatalf("empty Environment section:\ngot  %+v\nwant %+v", reg, want)
	}
}
