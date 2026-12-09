package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	path := write(t, `{"connections": {
		"fleet": {"dsn_env": "FLEET_DSN", "description": "Synthetic EV fleet"},
		"local": {"dialect": "postgres", "dsn": "postgres://reader@localhost/app"}
	}}`)
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Names(), ","); got != "fleet,local" {
		t.Fatalf("names %s", got)
	}
	if c.Path != path || c.Connections["fleet"].DialectName() != "postgres" {
		t.Fatalf("path %q dialect %q", c.Path, c.Connections["fleet"].DialectName())
	}
}

func TestLoadRejects(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"no connections", `{"connections": {}}`, "no connections"},
		{"unknown field", `{"connections": {"a": {"dsn_env": "X", "pasword_env": "Y"}}}`, "unknown field"},
		{"bad name", `{"connections": {"Fleet DB": {"dsn_env": "X"}}}`, "lowercase"},
		{"no source", `{"connections": {"a": {}}}`, "set dsn_env"},
		{"both sources", `{"connections": {"a": {"dsn": "postgres://h/db", "dsn_env": "X"}}}`, "only one"},
		{"bad env name", `{"connections": {"a": {"dsn_env": "postgres://u:p@h/db"}}}`, "not an environment variable"},
		{"URI password", `{"connections": {"a": {"dsn": "postgres://u:secret@h/db"}}}`, "contains a password"},
		{"URI password parameter", `{"connections": {"a": {"dsn": "postgres://u@h/db?password=secret"}}}`, "contains a password"},
		{"keyword password", `{"connections": {"a": {"dsn": "host=h user=u password=secret"}}}`, "contains a password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(write(t, tt.body))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want one containing %q", err, tt.want)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("error leaks the password: %v", err)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "absent.json"))
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("error %v", err)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv(EnvPath, "")
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if p, _ := DefaultPath(); p != "/xdg/querylynx/config.json" {
		t.Fatalf("XDG path %s", p)
	}
	t.Setenv(EnvPath, "/explicit.json")
	if p, _ := DefaultPath(); p != "/explicit.json" {
		t.Fatalf("explicit path %s", p)
	}
}

func TestResolveDSN(t *testing.T) {
	env := map[string]string{"FLEET_DSN": "postgres://u:p@h/db"}
	getenv := func(k string) string { return env[k] }

	if dsn, err := (Connection{DSNEnv: "FLEET_DSN"}).ResolveDSN(getenv); err != nil || dsn != env["FLEET_DSN"] {
		t.Fatalf("dsn %q err %v", dsn, err)
	}
	if dsn, err := (Connection{DSN: "postgres://h/db"}).ResolveDSN(getenv); err != nil || dsn != "postgres://h/db" {
		t.Fatalf("dsn %q err %v", dsn, err)
	}
	_, err := (Connection{DSNEnv: "MISSING_DSN"}).ResolveDSN(getenv)
	if err == nil || !strings.Contains(err.Error(), "MISSING_DSN") {
		t.Fatalf("error %v", err)
	}
}
