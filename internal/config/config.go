// Package config reads the local QueryLynx configuration: the named database
// connections a host agent may query. A tool call carries only a connection
// name; the connection string comes from this file or, when it holds a password,
// from an environment variable the file names. Nothing here is model-visible.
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
)

// EnvPath overrides the default config file location.
const EnvPath = "QUERYLYNX_CONFIG"

// Config is the parsed configuration file.
type Config struct {
	// Path is the file the configuration was read from; not part of the file.
	Path        string                `json:"-"`
	Connections map[string]Connection `json:"connections"`
}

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
	// Description tells the host agent what the database holds.
	Description string `json:"description,omitempty"`
}

var (
	nameRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	envNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	kvPasswordRe = regexp.MustCompile(`(?i)(^|\s)password\s*=`)
)

// DefaultPath returns $QUERYLYNX_CONFIG, else $XDG_CONFIG_HOME/querylynx/config.json,
// else ~/.config/querylynx/config.json (on every platform, so one path works in
// the README, in host configuration, and in scripts).
func DefaultPath() (string, error) {
	if p := os.Getenv(EnvPath); p != "" {
		return p, nil
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "querylynx", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: locate home directory: %w", err)
	}
	return filepath.Join(home, ".config", "querylynx", "config.json"), nil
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
		return fmt.Errorf("connection %q: dsn contains a password; move the connection string to an environment variable and name it in dsn_env", name)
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
