package connector

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"querylynx/internal/schema"
)

// Result holds the output of a successful query execution.
type Result struct {
	Columns []string
	Rows    [][]any
	// Truncated is true when the query produced more rows than the policy's
	// RowCap; Rows then holds the first RowCap rows.
	Truncated bool
}

// Config carries the neutral parameters needed to open a backend connection.
// The dialect-specific constructor (e.g. postgres.New) translates this into its
// own config. Lives here (not in a subpackage) so it has no dialect imports and
// the registry package can depend on both this and the dialect impls without a cycle.
type Config struct {
	DSN    string
	Policy ExecutionPolicy
}

// Defaults for ExecutionPolicy. The statement timeout is generous because a
// query that needs 12s is a real answer, not abuse; the host sees progress and
// can cancel, and the database stops the work either way.
const (
	DefaultStatementTimeout = 30 * time.Second
	DefaultDiscoveryTimeout = 30 * time.Second
	DefaultRowCap           = 1000
)

// ExecutionPolicy is the single source of execution limits for a connection.
// Connectors enforce it in the database session, so it holds no matter which
// model wrote the query or whether the caller is still alive.
type ExecutionPolicy struct {
	StatementTimeout time.Duration // per query
	DiscoveryTimeout time.Duration // per schema discovery, all statements together
	RowCap           int           // rows a query may return
}

// WithDefaults fills zero fields with the package defaults.
func (p ExecutionPolicy) WithDefaults() ExecutionPolicy {
	if p.StatementTimeout <= 0 {
		p.StatementTimeout = DefaultStatementTimeout
	}
	if p.DiscoveryTimeout <= 0 {
		p.DiscoveryTimeout = DefaultDiscoveryTimeout
	}
	if p.RowCap <= 0 {
		p.RowCap = DefaultRowCap
	}
	return p
}

// maxSessionTimeout is the largest timeout PostgreSQL accepts: its timeout
// settings are int milliseconds.
const maxSessionTimeout = math.MaxInt32 * time.Millisecond

// Validate reports a timeout the database cannot apply exactly. Session
// timeouts are whole milliseconds and 0 means "no timeout", so a positive
// value under 1ms would silently disable the limit and 1.5ms would become 1ms.
// Call it after WithDefaults.
func (p ExecutionPolicy) Validate() error {
	for _, t := range []struct {
		name  string
		value time.Duration
	}{
		{"statement timeout", p.StatementTimeout},
		{"discovery timeout", p.DiscoveryTimeout},
	} {
		switch {
		case t.value < time.Millisecond:
			return fmt.Errorf("%s %v: want at least 1ms", t.name, t.value)
		case t.value%time.Millisecond != 0:
			return fmt.Errorf("%s %v: want a whole number of milliseconds", t.name, t.value)
		case t.value > maxSessionTimeout:
			return fmt.Errorf("%s %v: want at most %v", t.name, t.value, maxSessionTimeout)
		}
	}
	return nil
}

// ErrorCode classifies a failed query for the caller deciding what to do next.
type ErrorCode string

const (
	// CodeTimeout: the database stopped the query at the statement timeout.
	CodeTimeout ErrorCode = "timeout"
	// CodeCanceled: the caller canceled or its deadline passed first.
	CodeCanceled ErrorCode = "canceled"
	// CodeRejected: validation refused the query before it reached the database.
	CodeRejected ErrorCode = "rejected"
	// CodeReadOnly: the database refused a write inside the read-only transaction.
	CodeReadOnly ErrorCode = "read_only_violation"
	// CodeQuery: the database reported an error in the query itself.
	CodeQuery ErrorCode = "query_error"
	// CodeConnection: the connection or server failed; the query may not have run.
	CodeConnection ErrorCode = "connection_error"
)

// QueryError is a classified query failure. Retryable says whether a corrected
// query is likely to succeed; false means stop and report, or change approach.
type QueryError struct {
	Code    ErrorCode
	Elapsed time.Duration // time spent before the failure; zero if not measured
	Timeout time.Duration // the limit that applied, for CodeTimeout
	Err     error
}

func (e *QueryError) Error() string {
	switch e.Code {
	case CodeTimeout:
		return fmt.Sprintf("query stopped by the database at the %v statement timeout: %v", e.Timeout, e.Err)
	default:
		return fmt.Sprintf("%s: %v", e.Code, e.Err)
	}
}

func (e *QueryError) Unwrap() error { return e.Err }

// Retryable reports whether rewriting the query is likely to help.
func (e *QueryError) Retryable() bool {
	return e.Code == CodeQuery || e.Code == CodeRejected
}

// Hint tells the caller what to do next, in words a host agent can act on.
func (e *QueryError) Hint() string {
	switch e.Code {
	case CodeTimeout:
		return fmt.Sprintf("The query ran past the %v limit and the database stopped it. "+
			"Running it again will time out again: narrow it with filters, aggregate before "+
			"joining, or ask the user to raise the statement timeout.", e.Timeout)
	case CodeCanceled:
		return "The request was canceled before the query finished; the database stopped it."
	case CodeRejected:
		return "Only a single read-only SELECT (or WITH ... SELECT) statement is allowed."
	case CodeReadOnly:
		return "This connection is read-only; rewrite the request as a SELECT."
	case CodeQuery:
		return "Fix the query using the database error above and the schema, then run it again."
	case CodeConnection:
		return "The database connection failed; check that the database is reachable before retrying."
	}
	return ""
}

// AsQueryError returns err as a *QueryError when it is one.
func AsQueryError(err error) (*QueryError, bool) {
	var qe *QueryError
	ok := errors.As(err, &qe)
	return qe, ok
}

// Diagnosis describes a connection's server and role for `querylynx doctor`.
type Diagnosis struct {
	Server   string // product and version, e.g. "PostgreSQL 17.2"
	User     string
	Database string
	// CanWrite is true when the role could change data outside QueryLynx's
	// read-only transaction: write privileges, object creation, or superuser.
	CanWrite bool
	// Findings explain CanWrite and any other limit the backend cannot enforce,
	// one sentence each.
	Findings []string
}

// Diagnoser is implemented by connectors that can report on their role.
type Diagnoser interface {
	Diagnose(ctx context.Context) (Diagnosis, error)
}

// Connector is the interface every database backend must implement.
// Adding a backend: see .claude/skills/add-connector/SKILL.md.
type Connector interface {
	// Dialect returns the backend name, e.g. "postgres", "mysql", "mongodb".
	Dialect() string

	// QueryLang returns the query language, e.g. "SQL", "MQL".
	QueryLang() string

	// Introspect returns a dialect-neutral description of the database schema.
	Introspect(ctx context.Context) (schema.Schema, error)

	// Validate runs the backend-specific safety check on the generated query.
	// It returns the query to execute or a *QueryError with CodeRejected.
	Validate(ctx context.Context, query string) (string, error)

	// Execute runs a validated, read-only query under the connection's
	// ExecutionPolicy and returns structured results. Failures are *QueryError.
	Execute(ctx context.Context, query string) (Result, error)

	// Close releases the underlying connection.
	Close() error
}
