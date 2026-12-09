// Package executor is the MCP Executor's core: it owns live database connections
// and is the component that actually touches user databases. The security boundary
// lives here: read-only credentials plus the connector's read-only transaction.
// Callers name a configured connection; connection strings never cross MCP.
package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"querylynx/internal/config"
	"querylynx/internal/connector"
	"querylynx/internal/connector/registry"
	"querylynx/internal/schema"
	"querylynx/internal/secret"
)

// connectTimeout bounds opening a connection (including the server round trip
// that confirms it), so an unreachable host fails a tool call instead of hanging it.
const connectTimeout = 15 * time.Second

// ConnectionInfo is what a caller may learn about a configured connection: its
// name, dialect, and description, never its connection string.
type ConnectionInfo struct {
	Name        string `json:"name"`
	Dialect     string `json:"dialect"`
	Description string `json:"description,omitempty"`
}

// Service serves the connections named in a Config. Each opens on first use and
// stays open until Close. Every connection enforces the same ExecutionPolicy.
type Service struct {
	policy  connector.ExecutionPolicy
	entries map[string]*entry // fixed at construction; each entry locks itself
	names   []string
	getenv  func(string) string
	// passwordStore opens the store a connection's password_from names.
	passwordStore func(from string) (secret.Store, error)
	// open opens a connector; tests replace it to serve without a database.
	open func(ctx context.Context, dialect string, cfg connector.Config) (connector.Connector, error)
}

type entry struct {
	spec config.Connection
	mu   sync.Mutex // held while opening, so concurrent first calls open once
	conn connector.Connector
}

// NewService serves cfg's connections under policy; zero policy fields take defaults.
// Connection strings and passwords are resolved when a connection opens: from
// the environment, and from the store password_from names (the OS keychain or
// the QueryLynx password file).
func NewService(policy connector.ExecutionPolicy, cfg config.Config) *Service {
	s := &Service{
		policy:        policy.WithDefaults(),
		entries:       make(map[string]*entry, len(cfg.Connections)),
		names:         cfg.Names(),
		getenv:        os.Getenv,
		passwordStore: config.PasswordStore,
		open:          registry.New,
	}
	for name, spec := range cfg.Connections {
		s.entries[name] = &entry{spec: spec}
	}
	return s
}

// WithSecrets makes s read every stored password from store, whichever store
// password_from names, for checking a connection before its password is saved.
func (s *Service) WithSecrets(store secret.Store) *Service {
	s.passwordStore = func(string) (secret.Store, error) { return store, nil }
	return s
}

// Policy returns the execution limits applied to every connection.
func (s *Service) Policy() connector.ExecutionPolicy { return s.policy }

// Connections lists the configured connections in name order.
func (s *Service) Connections() []ConnectionInfo {
	out := make([]ConnectionInfo, 0, len(s.names))
	for _, name := range s.names {
		spec := s.entries[name].spec
		out = append(out, ConnectionInfo{Name: name, Dialect: spec.DialectName(), Description: spec.Description})
	}
	return out
}

// Introspect returns the schema of the named connection.
func (s *Service) Introspect(ctx context.Context, name string) (schema.Schema, error) {
	c, err := s.connect(ctx, name)
	if err != nil {
		return schema.Schema{}, err
	}
	return c.Introspect(ctx)
}

// ValidateAndExecute is the security gate. Validate runs the structural allowlist;
// Execute runs read-only under the policy. Both run here, in code, after a model
// has written the query, so a jailbroken model cannot bypass either step.
func (s *Service) ValidateAndExecute(ctx context.Context, name, query string) (connector.Result, error) {
	c, err := s.connect(ctx, name)
	if err != nil {
		return connector.Result{}, err
	}
	safe, err := c.Validate(ctx, query)
	if err != nil {
		return connector.Result{}, err
	}
	return c.Execute(ctx, safe)
}

// Diagnose reports on the named connection's server and role.
func (s *Service) Diagnose(ctx context.Context, name string) (connector.Diagnosis, error) {
	c, err := s.connect(ctx, name)
	if err != nil {
		return connector.Diagnosis{}, err
	}
	d, ok := c.(connector.Diagnoser)
	if !ok {
		return connector.Diagnosis{}, fmt.Errorf("executor: %s connector cannot report on its role", c.Dialect())
	}
	return d.Diagnose(ctx)
}

// Close closes every open connection.
func (s *Service) Close() error {
	var errs []error
	for _, e := range s.entries {
		e.mu.Lock()
		if e.conn != nil {
			errs = append(errs, e.conn.Close())
			e.conn = nil
		}
		e.mu.Unlock()
	}
	return errors.Join(errs...)
}

// connect returns the named connection, opening it on first use. A failed open
// is not cached, so the next call retries (for example after the user fixes
// the environment and the host restarts the tool call).
func (s *Service) connect(ctx context.Context, name string) (connector.Connector, error) {
	e, ok := s.entries[name]
	if !ok {
		return nil, fmt.Errorf("executor: unknown connection %q; configured: %s", name, strings.Join(s.names, ", "))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.conn != nil {
		return e.conn, nil
	}
	dsn, err := s.resolveDSN(name, e.spec)
	if err != nil {
		return nil, fmt.Errorf("executor: connection %q: %w", name, err)
	}
	octx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	start := time.Now()
	c, err := s.open(octx, e.spec.DialectName(), connector.Config{DSN: dsn, Policy: s.policy})
	if err != nil {
		return nil, &connector.QueryError{
			Code:    connector.CodeConnection,
			Elapsed: time.Since(start),
			Err:     fmt.Errorf("open connection %q: %w", name, err),
		}
	}
	e.conn = c
	return c, nil
}

// resolveDSN returns the full connection string, adding the stored password
// when the connection takes one. Errors never include the password.
func (s *Service) resolveDSN(name string, spec config.Connection) (string, error) {
	dsn, err := spec.ResolveDSN(s.getenv)
	if err != nil || spec.PasswordFrom == "" {
		return dsn, err
	}
	store, err := s.passwordStore(spec.PasswordFrom)
	if err != nil {
		return "", err
	}
	stored, err := store.Get(name)
	var password string
	if err == nil {
		// Send the password only with the connection string it was saved for,
		// whatever the config file now says.
		password, err = config.BoundPassword(stored, dsn)
	}
	if connectingAgainFixes(err) {
		return "", fmt.Errorf("%w; run `querylynx connect %s`", err, name)
	}
	if err != nil {
		return "", fmt.Errorf("read the password: %w", err)
	}
	return config.WithPassword(dsn, password)
}

// connectingAgainFixes reports whether running `querylynx connect` again
// resolves err: a missing password, a keychain connection (configured on a
// Mac, say) on a system without a keychain, or a password saved for another
// connection string or before passwords were bound to one.
func connectingAgainFixes(err error) bool {
	return errors.Is(err, secret.ErrNotFound) ||
		errors.Is(err, secret.ErrUnsupported) ||
		errors.Is(err, config.ErrPasswordNotBound) ||
		errors.Is(err, config.ErrPasswordForOtherDSN)
}
