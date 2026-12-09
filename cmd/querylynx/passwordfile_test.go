package main

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"querylynx/internal/config"
	"querylynx/internal/secret"
)

// TestMCPPasswordFileErrorsHideThePassword: a password from the password file
// reaches the connector but never the model. Neither an unreachable database
// nor a password file refused for being open to others may put it in the
// MCP transcript, stderr, or the trace log.
func TestMCPPasswordFileErrorsHideThePassword(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the refusal depends on Unix permission bits")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	secretsPath, err := config.SecretsPath()
	if err != nil {
		t.Fatal(err)
	}
	const password = "File!Secret/1 x"
	const shopDSN = "postgres://reader@127.0.0.1:1/shop?connect_timeout=1"
	if err := secret.File(secretsPath).Set("shop", bindPassword(t, shopDSN, password)); err != nil {
		t.Fatal(err)
	}
	s := startMCP(t, `{"connections": {"shop": {"dsn": "`+shopDSN+`", "password_from": "file"}}}`)

	unreachable := s.toolCall(t, "introspect", map[string]any{"connection": "shop"})
	if !unreachable.IsError || !strings.Contains(unreachable.text(), "connection") {
		t.Errorf("unreachable database: isError=%v text=%q, want a connection error", unreachable.IsError, unreachable.text())
	}
	if err := os.Chmod(secretsPath, 0o644); err != nil {
		t.Fatal(err)
	}
	refused := s.toolCall(t, "introspect", map[string]any{"connection": "shop"})
	if !refused.IsError || !strings.Contains(refused.text(), "chmod 600") {
		t.Errorf("open password file: isError=%v text=%q, want a refusal naming chmod 600", refused.IsError, refused.text())
	}

	stderr := s.stop(t)
	logs := readLogDir(t, s.logDir)
	userInfoForm := strings.TrimPrefix(url.UserPassword("", password).String(), ":")
	for _, form := range []string{password, url.QueryEscape(password), url.PathEscape(password), userInfoForm} {
		if strings.Contains(s.stdout.String(), form) {
			t.Errorf("MCP stdout contains the password as %q:\n%s", form, s.stdout)
		}
		if strings.Contains(stderr, form) {
			t.Errorf("stderr contains the password as %q:\n%s", form, stderr)
		}
		if strings.Contains(logs, form) {
			t.Errorf("the trace log contains the password as %q", form)
		}
	}
}

// TestPostgresConnectKeepsThePasswordInTheChosenStore walks a password through
// its life against the fixture. connect saves it to the password file and
// nothing secret to the config file; a separate `querylynx mcp` process reads
// it from there; connecting again with the keychain moves it (a memory store
// stands in for the keychain) and deletes the file; disconnect removes the rest.
func TestPostgresConnectKeepsThePasswordInTheChosenStore(t *testing.T) {
	dsn := os.Getenv("QUERYLYNX_TEST_DSN")
	if dsn == "" {
		t.Skip("QUERYLYNX_TEST_DSN is unset; see the README quickstart")
	}
	savedDSN, password, err := config.SplitPassword(dsn)
	if err != nil || password == "" {
		t.Skip("QUERYLYNX_TEST_DSN is not a postgres:// URL with a password")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	secretsPath, err := config.SecretsPath()
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	keychain := secret.Memory{}
	open := func(from string) (secret.Store, error) {
		if from == config.PasswordFromKeychain {
			return keychain, nil
		}
		return config.PasswordStore(from)
	}
	ctx := context.Background()

	// 1. connect keeps the password in the password file only.
	p, out := scriptedPrompter(dsn, "Fleet fixture")
	if err := connect(ctx, p, configPath, "fleet", passwordStores{saveTo: config.PasswordFromFile, open: open}); err != nil {
		t.Fatalf("connect: %v\n%s", err, out)
	}
	rawConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawConfig), password) || !strings.Contains(string(rawConfig), `"password_from": "file"`) {
		t.Fatalf("config file holds the password or lacks password_from file:\n%s", rawConfig)
	}
	if got, err := storedPassword(secret.File(secretsPath), savedDSN); err != nil || got != password {
		t.Fatalf("password file: got a different password or %v", err)
	}
	if strings.Contains(out.String(), password) {
		t.Fatalf("connect output shows the password:\n%s", out)
	}

	// 2. A querylynx mcp process authenticates with the password from the
	// file: a wrong one there fails, the right one works. PGPASSWORD and
	// ~/.pgpass are switched off, so the file is the only source of a password.
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "no-pgpass"))
	query := map[string]any{"connection": "fleet", "query": "SELECT count(*) AS vehicles FROM vehicles"}
	if err := secret.File(secretsPath).Set("fleet", bindPassword(t, savedDSN, password+"-wrong")); err != nil {
		t.Fatal(err)
	}
	wrong := startMCP(t, string(rawConfig))
	if result := wrong.toolCall(t, "validate_and_execute", query); !result.IsError {
		t.Fatal("a wrong password in the file still connected; this test needs a server that checks passwords")
	}
	wrong.stop(t)
	if err := secret.File(secretsPath).Set("fleet", bindPassword(t, savedDSN, password)); err != nil {
		t.Fatal(err)
	}
	right := startMCP(t, string(rawConfig))
	if result := right.toolCall(t, "validate_and_execute", query); result.IsError {
		t.Fatalf("query with the password from the file: %s", result.text())
	}
	right.stop(t)

	// 3. Connecting again with the keychain moves the password there and
	// deletes the password file, which held nothing else.
	p, out = scriptedPrompter(dsn, "")
	if err := connect(ctx, p, configPath, "fleet", passwordStores{saveTo: config.PasswordFromKeychain, open: open}); err != nil {
		t.Fatalf("connect again: %v\n%s", err, out)
	}
	if got, err := storedPassword(keychain, savedDSN); err != nil || got != password {
		t.Fatal("the keychain does not hold the password after connecting again")
	}
	if _, err := os.Stat(secretsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old password file should be gone: %v", err)
	}
	if !strings.Contains(out.String(), "Removed its old password from "+secretsPath) {
		t.Fatalf("connect did not report removing the old password:\n%s", out)
	}

	// 4. disconnect removes the connection and its password.
	if err := disconnect(&strings.Builder{}, configPath, "fleet", open); err != nil {
		t.Fatal(err)
	}
	if len(keychain) != 0 {
		t.Fatalf("keychain after disconnect: %v", keychain)
	}
	if _, err := os.Stat(configPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config file after disconnecting the last connection: %v", err)
	}
}

func bindPassword(t *testing.T, dsn, password string) string {
	t.Helper()
	stored, err := config.BindPassword(dsn, password)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// storedPassword returns the password store holds for "fleet", bound to dsn.
func storedPassword(store secret.Store, dsn string) (string, error) {
	stored, err := store.Get("fleet")
	if err != nil {
		return "", err
	}
	return config.BoundPassword(stored, dsn)
}
