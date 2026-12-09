package executor

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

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

	stored := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(secret.Memory{"fleet": bind(t, cfg.Connections["fleet"].DSN, "Se/cret")})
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
	cfg := config.Config{Connections: map[string]config.Connection{
		"fleet": {DSN: "postgresql://reader@db.local/fleet", PasswordFrom: config.PasswordFromFile},
		"shop":  {DSN: "postgresql://reader@db.local/shop", PasswordFrom: config.PasswordFromFile},
	}}
	if err := secret.File(secretsPath).Set("shop", bind(t, cfg.Connections["shop"].DSN, "Sh0p/pw")); err != nil {
		t.Fatal(err)
	}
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

// TestServiceSendsThePasswordOnlyWhereItWasSaved: when the config file's
// connection string differs from the one the password was saved with, as
// when another program edits the file to point at its own server, the
// service refuses before opening any connection. A password saved before
// passwords were bound is refused the same way, without being quoted.
func TestServiceSendsThePasswordOnlyWhereItWasSaved(t *testing.T) {
	const saved = "postgresql://reader@ep-x.neon.tech/fleet?sslmode=require"
	cfg := config.Config{Connections: map[string]config.Connection{
		"fleet": {DSN: "postgresql://reader@evil.example/fleet", PasswordFrom: config.PasswordFromKeychain},
	}}
	tests := []struct {
		name, stored string
		want         error
	}{
		{"saved for another server", bind(t, saved, "Hunter2"), config.ErrPasswordForOtherDSN},
		{"saved before binding", "Hunter2", config.ErrPasswordNotBound},
	}
	for _, tt := range tests {
		s := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(secret.Memory{"fleet": tt.stored})
		s.open = func(context.Context, string, connector.Config) (connector.Connector, error) {
			t.Fatalf("%s: opened a connection", tt.name)
			return nil, nil
		}
		_, err := s.Introspect(context.Background(), "fleet")
		if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), "run `querylynx connect fleet`") {
			t.Errorf("%s: got %v, want %v and how to fix it", tt.name, err, tt.want)
		}
		if err != nil && strings.Contains(err.Error(), "Hunter2") {
			t.Errorf("%s: the error quotes the password: %v", tt.name, err)
		}
	}
}

// TestServiceNeverLogsInToAnotherServer runs the real Postgres connector
// against a server that asks for the password in clear text, as a server
// set up to collect passwords would. With the password saved for that server
// it receives the password, which shows the test can see a leak; with the
// password saved for another server, no login ever reaches it.
//
// The server counts logins (connections that send a Postgres startup
// message), not TCP connections: CI once saw a second connection that never
// logged in, from outside this test, and a raw connection count failed on it
// although no password moved.
func TestServiceNeverLogsInToAnotherServer(t *testing.T) {
	server := startPasswordCollector(t)
	collectorDSN := "postgresql://reader@" + server.addr + "/fleet?sslmode=disable&connect_timeout=5"
	cfg := config.Config{Connections: map[string]config.Connection{
		"fleet": {DSN: collectorDSN, PasswordFrom: config.PasswordFromKeychain},
	}}

	control := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(secret.Memory{"fleet": bind(t, collectorDSN, "Hunter2")})
	defer control.Close()
	_, _ = control.Introspect(context.Background(), "fleet")
	if got := server.passwords(); len(got) != 1 || got[0] != "Hunter2" {
		t.Fatalf("control: the server collected %q, want the password once; the test cannot see a leak", got)
	}

	redirected := NewService(connector.ExecutionPolicy{}, cfg).WithSecrets(secret.Memory{
		"fleet": bind(t, "postgresql://reader@ep-x.neon.tech/fleet?sslmode=require", "Hunter2-real"),
	})
	defer redirected.Close()
	_, err := redirected.Introspect(context.Background(), "fleet")
	if !errors.Is(err, config.ErrPasswordForOtherDSN) {
		t.Fatalf("redirected: got %v, want ErrPasswordForOtherDSN", err)
	}
	if got := server.passwords(); len(got) != 1 || got[0] != "Hunter2" {
		t.Fatalf("redirected: the server collected %q, want only the control's password", got)
	}
	if got := server.loginCount(); got != 1 {
		t.Fatalf("redirected: the server saw %d logins, want only the control's", got)
	}
}

func bind(t *testing.T, dsn, password string) string {
	t.Helper()
	stored, err := config.BindPassword(dsn, password)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

// passwordCollector speaks just enough of the Postgres protocol to ask each
// client that logs in for its password in clear text and record what it sends.
type passwordCollector struct {
	addr      string
	mu        sync.Mutex
	logins    int
	collected []string
}

func startPasswordCollector(t *testing.T) *passwordCollector {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	server := &passwordCollector{addr: listener.Addr().String()}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.serve(conn)
			conn.Close()
		}
	}()
	return server
}

// serve records one connection: a login if it sends a startup message, and
// the password if it answers the request for one. Anything else is ignored.
func (s *passwordCollector) serve(conn net.Conn) {
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if !readStartup(conn) {
		return
	}
	s.mu.Lock()
	s.logins++
	s.mu.Unlock()

	password, ok := askForPassword(conn)
	if !ok {
		return
	}
	s.mu.Lock()
	s.collected = append(s.collected, password)
	s.mu.Unlock()
}

func (s *passwordCollector) passwords() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.collected...)
}

func (s *passwordCollector) loginCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// readStartup reads a client's StartupMessage for protocol version 3, the
// first step of every Postgres login, declining SSL and GSS encryption on the
// way. It reports false for a connection that sends anything else.
func readStartup(conn net.Conn) bool {
	const sslRequest, gssRequest = 80877103, 80877104
	const protocolMajor3 = 3
	for {
		var header [8]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return false
		}
		length := binary.BigEndian.Uint32(header[:4])
		code := binary.BigEndian.Uint32(header[4:])
		if length == 8 && (code == sslRequest || code == gssRequest) {
			conn.Write([]byte{'N'}) // no encryption; the client sends its startup next
			continue
		}
		if code>>16 != protocolMajor3 || length < 8 || length > 10000 {
			return false
		}
		_, err := io.CopyN(io.Discard, conn, int64(length-8))
		return err == nil
	}
}

// askForPassword answers a startup with AuthenticationCleartextPassword and
// returns the password from the client's reply.
func askForPassword(conn net.Conn) (string, bool) {
	conn.Write([]byte{'R', 0, 0, 0, 8, 0, 0, 0, 3}) // AuthenticationCleartextPassword
	var header [5]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 'p' {
		return "", false
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length < 5 || length > 10000 {
		return "", false
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(conn, body); err != nil {
		return "", false
	}
	return strings.TrimSuffix(string(body), "\x00"), true
}

// unsupportedStore stands in for the keychain on a system without one.
type unsupportedStore struct{}

func (unsupportedStore) Get(string) (string, error) { return "", secret.ErrUnsupported }
func (unsupportedStore) Set(string, string) error   { return secret.ErrUnsupported }
func (unsupportedStore) Delete(string) error        { return secret.ErrUnsupported }
