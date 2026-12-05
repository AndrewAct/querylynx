package main

import (
	"bufio"
	"context"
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

// TestConnectSavesNothingWhenTheCheckFails: an unreachable database leaves no
// config file and no stored password.
func TestConnectSavesNothingWhenTheCheckFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store := secret.Memory{}
	p, out := scriptedPrompter("postgresql://reader:Secret1@127.0.0.1:1/app?connect_timeout=2", "Test app")

	err := connect(context.Background(), p, path, "app", store)
	if err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("got %v, want a failed check", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("config file written despite the failed check")
	}
	if len(store) != 0 {
		t.Errorf("password stored despite the failed check: %v", store)
	}
	if strings.Contains(out.String(), "Secret1") {
		t.Errorf("output shows the password:\n%s", out)
	}
}

func TestConnectRejectsANonURL(t *testing.T) {
	p, _ := scriptedPrompter("host=db user=reader password=x")
	err := connect(context.Background(), p, filepath.Join(t.TempDir(), "config.json"), "app", secret.Memory{})
	if err == nil || !strings.Contains(err.Error(), "want a connection URL") {
		t.Fatalf("got %v", err)
	}
}

func TestDisconnectRemovesTheConnectionAndPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Config{Path: path, Connections: map[string]config.Connection{
		"app":   {DSN: "postgresql://reader@db/app", PasswordFrom: config.PasswordFromKeychain},
		"other": {DSN: "postgresql://reader@db/other", PasswordFrom: config.PasswordFromKeychain},
	}}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	store := secret.Memory{"app": "pw-app", "other": "pw-other"}

	if err := disconnect(&strings.Builder{}, path, "app", store); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(path)
	if err != nil || len(loaded.Connections) != 1 || store["other"] != "pw-other" || len(store) != 1 {
		t.Fatalf("after disconnect: config %v (%v), store %v", loaded.Connections, err, store)
	}
	if err := disconnect(&strings.Builder{}, path, "app", store); err == nil {
		t.Fatal("disconnecting twice should report the missing connection")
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
}
