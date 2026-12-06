package executor

import (
	"context"
	"strings"
	"testing"

	"querylynx/internal/config"
	"querylynx/internal/connector"
	"querylynx/internal/secret"
)

func newTestService(env map[string]string) *Service {
	s := NewService(connector.ExecutionPolicy{}, config.Config{Connections: map[string]config.Connection{
		"fleet":   {DSNEnv: "FLEET_DSN", Description: "EV fleet"},
		"billing": {DSN: "postgres://reader@127.0.0.1:1/billing"},
	}})
	s.getenv = func(k string) string { return env[k] }
	return s
}

func TestServiceConnectionErrors(t *testing.T) {
	s := newTestService(map[string]string{})
	ctx := context.Background()

	_, err := s.Introspect(ctx, "nope")
	if err == nil || !strings.Contains(err.Error(), `unknown connection "nope"; configured: billing, fleet`) {
		t.Fatalf("unknown name: %v", err)
	}
	_, err = s.ValidateAndExecute(ctx, "fleet", "SELECT 1")
	if err == nil || !strings.Contains(err.Error(), "FLEET_DSN is unset") {
		t.Fatalf("missing secret: %v", err)
	}
}

// TestServiceSecretStaysOutOfErrors: a failed open must not echo the
// connection string, which can hold a password, back to the model.
func TestServiceSecretStaysOutOfErrors(t *testing.T) {
	const secret = "s3cret-pw"
	s := newTestService(map[string]string{"FLEET_DSN": "postgres://reader:" + secret + "@127.0.0.1:1/fleet?connect_timeout=2"})
	_, err := s.Introspect(context.Background(), "fleet")
	qe, ok := connector.AsQueryError(err)
	if !ok || qe.Code != connector.CodeConnection {
		t.Fatalf("want a connection_error, got %T: %v", err, err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks the password: %v", err)
	}
}

func TestServiceConnections(t *testing.T) {
	got := newTestService(nil).Connections()
	if len(got) != 2 || got[0].Name != "billing" || got[1].Name != "fleet" || got[1].Description != "EV fleet" || got[1].Dialect != "postgres" {
		t.Fatalf("connections %+v", got)
	}
	desc := describeConnections(got)
	if desc != `Connections: "billing" (postgres); "fleet" (postgres: EV fleet).` {
		t.Fatalf("description %s", desc)
	}
}

// TestServiceAddsTheKeychainPassword: a password_from "keychain" connection
// opens with the stored password, and a missing password says how to store one.
func TestServiceAddsTheKeychainPassword(t *testing.T) {
	cfg := config.Config{Connections: map[string]config.Connection{
		"fleet": {DSN: "postgresql://reader@ep-x.neon.tech/fleet?sslmode=require", PasswordFrom: config.PasswordFromKeychain},
	}}
	var opened string
	open := func(_ context.Context, _ string, c connector.Config) (connector.Connector, error) {
		opened = c.DSN
		return fakeConnector{}, nil
	}

	empty := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(secret.Memory{})
	empty.open = open
	if _, err := empty.Introspect(context.Background(), "fleet"); err == nil || !strings.Contains(err.Error(), "run `querylynx connect fleet`") {
		t.Fatalf("missing password: %v", err)
	}

	noKeychain := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(unsupportedStore{})
	noKeychain.open = open
	if _, err := noKeychain.Introspect(context.Background(), "fleet"); err == nil || !strings.Contains(err.Error(), "run `querylynx connect fleet`") {
		t.Fatalf("no keychain on this system: %v", err)
	}

	stored := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(secret.Memory{"fleet": "Se/cret"})
	stored.open = open
	if _, err := stored.Introspect(context.Background(), "fleet"); err != nil {
		t.Fatal(err)
	}
	if want := "postgresql://reader:Se%2Fcret@ep-x.neon.tech/fleet?sslmode=require"; opened != want {
		t.Fatalf("opened %q, want %q", opened, want)
	}
}

// TestServiceReadsThePasswordFile: with the default stores, a password_from
// "file" connection opens with the password from the user's password file,
// and a password file without it says how to store one.
func TestServiceReadsThePasswordFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	secretsPath, err := config.SecretsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := secret.File(secretsPath).Set("shop", "Sh0p/pw"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Connections: map[string]config.Connection{
		"fleet": {DSN: "postgresql://reader@db.local/fleet", PasswordFrom: config.PasswordFromFile},
		"shop":  {DSN: "postgresql://reader@db.local/shop", PasswordFrom: config.PasswordFromFile},
	}}
	var opened string
	s := NewService(connector.ExecutionPolicy{}, cfg)
	s.open = func(_ context.Context, _ string, c connector.Config) (connector.Connector, error) {
		opened = c.DSN
		return fakeConnector{}, nil
	}

	if _, err := s.Introspect(context.Background(), "shop"); err != nil {
		t.Fatal(err)
	}
	if want := "postgresql://reader:Sh0p%2Fpw@db.local/shop"; opened != want {
		t.Fatalf("opened %q, want %q", opened, want)
	}
	_, err = s.Introspect(context.Background(), "fleet")
	if err == nil || !strings.Contains(err.Error(), secretsPath) || !strings.Contains(err.Error(), "run `querylynx connect fleet`") {
		t.Fatalf("missing password: got %v, want one naming %s and how to store it", err, secretsPath)
	}
}

// unsupportedStore stands in for the keychain on a system without one.
type unsupportedStore struct{}

func (unsupportedStore) Get(string) (string, error) { return "", secret.ErrUnsupported }
func (unsupportedStore) Set(string, string) error   { return secret.ErrUnsupported }
func (unsupportedStore) Delete(string) error        { return secret.ErrUnsupported }
