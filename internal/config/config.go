// Package config reads and writes the local QueryLynx configuration: the named
// database connections a host agent may query. A tool call carries only a
// connection name. The connection string comes from this file without its
// password; the password comes from the store password_from names (the OS
// keychain or the QueryLynx password file), or the whole string from an
// environment variable the file names. Nothing here is model-visible.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"querylynx/internal/privatefile"
	"querylynx/internal/secret"
)

// EnvPath overrides the default config file location.
const EnvPath = "QUERYLYNX_CONFIG"

// Config is the parsed configuration file.
type Config struct {
	// Path is the file the configuration was read from; not part of the file.
	Path        string                `json:"-"`
	Connections map[string]Connection `json:"connections"`
}

// Values of password_from: the store that holds a connection's password under
// the connection's name. `querylynx connect` puts the password there.
const (
	// PasswordFromKeychain reads the password from the OS keychain.
	PasswordFromKeychain = "keychain"
	// PasswordFromFile reads it from the QueryLynx password file (SecretsPath),
	// readable only by the user, for systems without a keychain QueryLynx can use.
	PasswordFromFile = "file"
)

// Connection is one named database. Exactly one of DSN and DSNEnv is set.
type Connection struct {
	// Dialect selects the connector; empty means postgres.
	Dialect string `json:"dialect,omitempty"`
	// DSNEnv names the environment variable holding the full connection string.
	// Use it whenever the connection string contains a password.
	DSNEnv string `json:"dsn_env,omitempty"`
	// DSN is a connection string without a password, for databases that
	// authenticate another way (for Postgres: ~/.pgpass, PGPASSWORD, peer auth).
	DSN string `json:"dsn,omitempty"`
	// PasswordFrom names where the password for DSN comes from: "keychain" or
	// "file", or empty when the database authenticates another way.
	PasswordFrom string `json:"password_from,omitempty"`
	// Description tells the host agent what the database holds.
	Description string `json:"description,omitempty"`
}

var (
	nameRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	envNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	kvPasswordRe = regexp.MustCompile(`(?i)(^|\s)password\s*=`)
)

// DefaultPath returns $QUERYLYNX_CONFIG, else config.json in the QueryLynx
// folder (see userDir).
func DefaultPath() (string, error) {
	if p := os.Getenv(EnvPath); p != "" {
		return p, nil
	}
	dir, err := userDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// SecretsPath returns the password file: secrets.json in the QueryLynx folder.
// Like the keychain, there is one per user, whichever config file names the
// connection. QUERYLYNX_CONFIG does not move it, so a config file kept in a
// project folder never draws passwords into that folder.
func SecretsPath() (string, error) {
	dir, err := userDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "secrets.json"), nil
}

// userDir returns $XDG_CONFIG_HOME/querylynx, else ~/.config/querylynx, on
// every platform, so one path works in the README, in host configuration, and
// in scripts.
func userDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "querylynx"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: locate home directory: %w", err)
	}
	return filepath.Join(home, ".config", "querylynx"), nil
}

// Load reads and validates the configuration file at path; an empty path means
// DefaultPath. Unknown fields are errors, so a typo cannot silently drop a setting.
func Load(path string) (Config, error) {
	if path == "" {
		var err error
		if path, err = DefaultPath(); err != nil {
			return Config{}, err
		}
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("config: %s does not exist; create it with at least one connection (see README)", path)
	}
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("config: parse %s: %w", path, err)
	}
	c.Path = path
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("config: %s: %w", path, err)
	}
	return c, nil
}

// Validate checks names and that no connection string stored in the file
// carries a password.
func (c Config) Validate() error {
	if len(c.Connections) == 0 {
		return errors.New("no connections configured")
	}
	for _, name := range c.Names() {
		if err := c.Connections[name].validate(name); err != nil {
			return err
		}
	}
	return nil
}

func (conn Connection) validate(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("connection %q: use lowercase letters, digits, '-' and '_'", name)
	}
	switch {
	case conn.DSN == "" && conn.DSNEnv == "":
		return fmt.Errorf("connection %q: set dsn_env (or dsn, when it has no password)", name)
	case conn.DSN != "" && conn.DSNEnv != "":
		return fmt.Errorf("connection %q: set only one of dsn and dsn_env", name)
	case conn.DSNEnv != "" && !envNameRe.MatchString(conn.DSNEnv):
		return fmt.Errorf("connection %q: dsn_env %q is not an environment variable name", name, conn.DSNEnv)
	case conn.DSN != "" && hasPassword(conn.DSN):
		return fmt.Errorf("connection %q: dsn contains a password; run `querylynx connect %s` to keep it out of the config file", name, name)
	case conn.PasswordFrom != "" && conn.PasswordFrom != PasswordFromKeychain && conn.PasswordFrom != PasswordFromFile:
		return fmt.Errorf("connection %q: password_from %q: want %q or %q", name, conn.PasswordFrom, PasswordFromKeychain, PasswordFromFile)
	case conn.PasswordFrom != "" && conn.DSN == "":
		return fmt.Errorf("connection %q: password_from applies to dsn; dsn_env already holds the whole connection string", name)
	}
	return nil
}

// hasPassword reports whether a URI or key=value connection string embeds a password.
func hasPassword(dsn string) bool {
	if u, err := url.Parse(dsn); err == nil && u.Scheme != "" {
		if u.User != nil {
			if _, ok := u.User.Password(); ok {
				return true
			}
		}
		return u.Query().Has("password")
	}
	return kvPasswordRe.MatchString(dsn)
}

// Names returns the connection names in sorted order.
func (c Config) Names() []string {
	names := make([]string, 0, len(c.Connections))
	for name := range c.Connections {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// DialectName returns the connection's dialect, defaulting to postgres.
func (conn Connection) DialectName() string {
	if conn.Dialect == "" {
		return "postgres"
	}
	return conn.Dialect
}

// ResolveDSN returns the connection string, reading DSNEnv through getenv.
// Errors name the variable, never its value.
func (conn Connection) ResolveDSN(getenv func(string) string) (string, error) {
	if conn.DSNEnv == "" {
		return conn.DSN, nil
	}
	dsn := getenv(conn.DSNEnv)
	if dsn == "" {
		return "", fmt.Errorf("environment variable %s is unset or empty; set it where the host agent starts querylynx", conn.DSNEnv)
	}
	return dsn, nil
}

// LoadForEdit reads the configuration at path for `querylynx connect` and
// `disconnect`: a missing file is an empty configuration, not an error.
func LoadForEdit(path string) (Config, error) {
	c, err := Load(path)
	if err == nil {
		return c, nil
	}
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		return Config{Path: path, Connections: map[string]Connection{}}, nil
	}
	return Config{}, err
}

// Save validates c and writes it to c.Path, readable only by the owner,
// replacing the file in one step (see privatefile.Write).
func (c Config) Save() error {
	if err := c.Validate(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Encode without HTML escaping, so connection strings keep their "&" readable.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c); err != nil {
		return fmt.Errorf("config: encode: %w", err)
	}
	if err := privatefile.Write(c.Path, buf.Bytes()); err != nil {
		return fmt.Errorf("config: write %s: %w", c.Path, err)
	}
	return nil
}

// PasswordStore opens the store a password_from value names.
func PasswordStore(from string) (secret.Store, error) {
	switch from {
	case PasswordFromKeychain:
		return secret.Keychain(), nil
	case PasswordFromFile:
		path, err := SecretsPath()
		if err != nil {
			return nil, err
		}
		return secret.File(path), nil
	default:
		return nil, fmt.Errorf("password_from %q: want %q or %q", from, PasswordFromKeychain, PasswordFromFile)
	}
}

// ValidName reports whether name can name a connection.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// SplitPassword removes the password from a postgres:// or postgresql:// URL,
// from its user info or its password= query parameter, and returns both parts.
// The password is empty when the URL has none.
func SplitPassword(dsn string) (withoutPassword, password string, err error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		return "", "", errors.New("want a connection URL such as postgresql://user:password@host/database")
	}
	if u.User != nil {
		if p, ok := u.User.Password(); ok {
			password = p
		}
		u.User = url.User(u.User.Username())
	}
	query := u.Query()
	if p := query.Get("password"); p != "" && password == "" {
		password = p
	}
	query.Del("password")
	u.RawQuery = query.Encode()
	return u.String(), password, nil
}

// WithPassword returns dsn with password added, for a URI or a key=value
// connection string. The result holds a secret: hand it only to a connector.
func WithPassword(dsn, password string) (string, error) {
	if u, err := url.Parse(dsn); err == nil && u.Scheme != "" {
		if u.User == nil {
			return "", errors.New("the connection URL has no user name")
		}
		u.User = url.UserPassword(u.User.Username(), password)
		return u.String(), nil
	}
	quoted := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(password)
	return dsn + " password='" + quoted + "'", nil
}

// A stored password is bound to the connection string it was saved with.
// The keychain lets querylynx read the password without asking, but the
// connection string comes from the config file, which any program running as
// the user can edit or replace with --config. Without the binding, such a
// program could point the connection at its own server and have querylynx log
// in there, handing over the password; with it, querylynx refuses to send the
// password anywhere but where it was saved for.

var (
	// ErrPasswordNotBound marks a stored value that names no connection string,
	// such as a bare password saved by an earlier querylynx.
	ErrPasswordNotBound = errors.New("the stored password is not tied to a connection string")
	// ErrPasswordForOtherDSN marks a password saved for a connection string
	// other than the one in the config file.
	ErrPasswordForOtherDSN = errors.New("the stored password was saved for a different connection string than the config file has")
)

// boundPassword is the stored form of a password: the password and the
// connection string, without the password, that it may be sent with.
type boundPassword struct {
	DSN      string `json:"dsn"`
	Password string `json:"password"`
}

// BindPassword returns the value to store for password, bound to dsn.
func BindPassword(dsn, password string) (string, error) {
	if dsn == "" {
		return "", errors.New("bind a password: no connection string")
	}
	// JSON would replace invalid UTF-8 and store a different password.
	if !utf8.ValidString(dsn) || !utf8.ValidString(password) {
		return "", errors.New("bind a password: the connection string or password is not valid UTF-8")
	}
	stored, err := json.Marshal(boundPassword{DSN: dsn, Password: password})
	if err != nil {
		return "", fmt.Errorf("bind a password: %w", err)
	}
	return string(stored), nil
}

// BoundPassword returns the password in stored if it was bound to dsn.
// Errors never include stored, which can hold the password.
func BoundPassword(stored, dsn string) (string, error) {
	var bound boundPassword
	decoder := json.NewDecoder(strings.NewReader(stored))
	decoder.DisallowUnknownFields()
	// The decoder's own error can quote the stored text, so it is not passed on.
	if err := decoder.Decode(&bound); err != nil || bound.DSN == "" || decoder.More() {
		return "", ErrPasswordNotBound
	}
	if bound.DSN != dsn {
		return "", ErrPasswordForOtherDSN
	}
	return bound.Password, nil
}
