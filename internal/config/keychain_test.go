package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplitPasswordMovesThePasswordOut(t *testing.T) {
	tests := []struct {
		name, dsn, rest, password string
	}{
		{"user info", "postgresql://reader:Se%2Fcret@ep-x.neon.tech/fleet?sslmode=require",
			"postgresql://reader@ep-x.neon.tech/fleet?sslmode=require", "Se/cret"},
		{"query parameter", "postgres://reader@db.local:5433/app?password=pw&sslmode=disable",
			"postgres://reader@db.local:5433/app?sslmode=disable", "pw"},
		{"no password", "postgres://reader@db.local/app", "postgres://reader@db.local/app", ""},
	}
	for _, tt := range tests {
		rest, password, err := SplitPassword(tt.dsn)
		if err != nil || rest != tt.rest || password != tt.password {
			t.Errorf("%s: got (%q, %q, %v), want (%q, %q)", tt.name, rest, password, err, tt.rest, tt.password)
		}
		if hasPassword(rest) {
			t.Errorf("%s: %q still holds a password", tt.name, rest)
		}
	}
	for _, bad := range []string{"host=db user=reader", "mysql://u:p@h/db", "postgres:///nohost"} {
		if _, _, err := SplitPassword(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestWithPasswordRoundTrips(t *testing.T) {
	const password = `p@ss w/'quote'\`
	dsn, err := WithPassword("postgresql://reader@ep-x.neon.tech/fleet?sslmode=require", password)
	if err != nil {
		t.Fatal(err)
	}
	if rest, got, _ := SplitPassword(dsn); got != password || rest != "postgresql://reader@ep-x.neon.tech/fleet?sslmode=require" {
		t.Fatalf("URL round trip: %q, %q", rest, got)
	}
	kv, err := WithPassword("host=db user=reader dbname=app", password)
	if err != nil {
		t.Fatal(err)
	}
	if want := `host=db user=reader dbname=app password='p@ss w/\'quote\'\\'`; kv != want {
		t.Fatalf("key=value:\n got  %s\n want %s", kv, want)
	}
}

// TestBoundPasswordOnlyForItsConnectionString: a stored password comes back
// only for the connection string it was saved with, and a refusal never
// quotes the stored value, which can be a bare password.
func TestBoundPasswordOnlyForItsConnectionString(t *testing.T) {
	const saved = "postgresql://reader@ep-x.neon.tech/fleet?sslmode=require"
	const password = `Hunter2 "quoted" \ päss`
	stored, err := BindPassword(saved, password)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := BoundPassword(stored, saved); err != nil || got != password {
		t.Fatalf("same connection string: got (%q, %v), want %q", got, err, password)
	}

	others := []string{
		"postgresql://reader@evil.example/fleet?sslmode=require", // another server
		"postgresql://reader@ep-x.neon.tech/fleet",               // TLS requirement dropped
		"postgresql://reader@ep-x.neon.tech:5433/fleet?sslmode=require",
	}
	for _, other := range others {
		if _, err := BoundPassword(stored, other); !errors.Is(err, ErrPasswordForOtherDSN) {
			t.Errorf("%s: got %v, want ErrPasswordForOtherDSN", other, err)
		}
	}

	unbound := []string{
		"Hunter2-bare-password", // saved before passwords were bound
		`{"password": "Hunter2-no-dsn"}`,
		`{"dsn": "` + saved + `", "password": "Hunter2-extra", "Hunter2-key": 1}`,
		stored + stored,
	}
	for _, value := range unbound {
		_, err := BoundPassword(value, saved)
		if !errors.Is(err, ErrPasswordNotBound) {
			t.Errorf("%q: got %v, want ErrPasswordNotBound", value, err)
		}
		if err != nil && strings.Contains(err.Error(), "Hunter2") {
			t.Errorf("the refusal quotes the stored value: %v", err)
		}
	}

	if _, err := BindPassword(saved, "bad \xff byte"); err == nil {
		t.Error("a password that is not valid UTF-8: want an error, not a changed password")
	}
}

func TestPasswordFromValidation(t *testing.T) {
	tests := []struct {
		conn Connection
		want string // empty: valid
	}{
		{Connection{DSN: "postgres://reader@h/db", PasswordFrom: "keychain"}, ""},
		{Connection{DSN: "postgres://reader@h/db", PasswordFrom: "file"}, ""},
		{Connection{DSN: "postgres://reader@h/db", PasswordFrom: "vault"}, `want "keychain" or "file"`},
		{Connection{DSNEnv: "DB_DSN", PasswordFrom: "keychain"}, "dsn_env already holds the whole connection string"},
		{Connection{DSN: "postgres://reader:pw@h/db"}, "run `querylynx connect app`"},
	}
	for _, tt := range tests {
		err := tt.conn.validate("app")
		if (err == nil) != (tt.want == "") || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%+v: got %v, want %q", tt.conn, err, tt.want)
		}
	}
}

// TestSaveWritesAPrivateFileThatLoads: the saved file is owner-only, loads back
// unchanged, and holds no password.
func TestSaveWritesAPrivateFileThatLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	c, err := LoadForEdit(path)
	if err != nil || len(c.Connections) != 0 {
		t.Fatalf("missing file should load empty: %+v, %v", c, err)
	}
	c.Connections["analytics"] = Connection{DSN: "postgresql://reader@ep-x.neon.tech/app", PasswordFrom: PasswordFromKeychain, Description: "Product analytics"}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v; want 0600", info.Mode().Perm(), err)
	}
	loaded, err := Load(path)
	if err != nil || loaded.Connections["analytics"] != c.Connections["analytics"] {
		t.Fatalf("loaded %+v, %v", loaded.Connections, err)
	}
	if bad := (Config{Path: path, Connections: map[string]Connection{"x": {DSN: "postgres://u:pw@h/db"}}}).Save(); bad == nil {
		t.Fatal("Save must refuse a connection string with a password")
	}
}

// TestSecretsPathStaysInTheUserFolder: a config file named by QUERYLYNX_CONFIG,
// perhaps inside a project, never draws the password file in after it.
func TestSecretsPathStaysInTheUserFolder(t *testing.T) {
	userFolder := t.TempDir()
	projectConfig := filepath.Join(t.TempDir(), "project", "config.json")
	t.Setenv("XDG_CONFIG_HOME", userFolder)
	t.Setenv(EnvPath, projectConfig)

	configPath, err := DefaultPath()
	if err != nil || configPath != projectConfig {
		t.Fatalf("DefaultPath = %q, %v; want %q", configPath, err, projectConfig)
	}
	secretsPath, err := SecretsPath()
	if want := filepath.Join(userFolder, "querylynx", "secrets.json"); err != nil || secretsPath != want {
		t.Fatalf("SecretsPath = %q, %v; want %q", secretsPath, err, want)
	}
	if _, err := PasswordStore("vault"); err == nil {
		t.Fatal(`PasswordStore("vault"): want an error`)
	}
}
