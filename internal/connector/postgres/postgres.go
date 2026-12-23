// Package postgres implements the Connector interface for PostgreSQL-compatible
// backends (vanilla Postgres, Supabase, Neon). It is used exclusively by the MCP
// Executor — never by the agent directly.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"querylynx/internal/connector"
	"querylynx/internal/safety"
)

const (
	// clientCheckInterval is how often a running query checks that its client is
	// still connected (client_connection_check_interval, PostgreSQL 14+). Without
	// it, a client killed mid-query leaves the query running until the statement
	// timeout, because a killed process cannot send a cancel request.
	clientCheckInterval   = time.Second
	minClientCheckVersion = 140000
)

// Connector is a read-only Postgres backend.
type Connector struct {
	pool          *pgxpool.Pool
	guard         *safety.Guard
	policy        connector.ExecutionPolicy
	serverVersion int // server_version_num, e.g. 170002
	scanRows      int // discoveryScanRows; lowered in tests
}

var _ connector.Connector = (*Connector)(nil)

// New opens a connection pool and verifies connectivity. It fails fast with a
// clear error so connection registration can surface "can't connect" to the user.
// cfg.DSN should name a read-only role; cfg.Policy zero fields take defaults.
func New(ctx context.Context, cfg connector.Config) (*Connector, error) {
	if cfg.DSN == "" {
		return nil, fmt.Errorf("postgres: DSN is required")
	}
	policy := cfg.Policy.WithDefaults()
	if err := policy.Validate(); err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	poolConfig, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse connection string: %w", err)
	}
	// Leave no named prepared statement on the server. A transaction pooler
	// (Supabase port 6543) hands the server connection to another client after
	// each transaction, and that client's statement of the same name then fails.
	// Unlike the simple protocol, this mode still refuses two statements in one query.
	poolConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("postgres: open pool: %w", err)
	}
	var version string
	if err := pool.QueryRow(ctx, `show server_version_num`).Scan(&version); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	num, err := strconv.Atoi(version)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: parse server_version_num %q: %w", version, err)
	}
	return &Connector{
		pool:          pool,
		guard:         safety.New(),
		policy:        policy,
		serverVersion: num,
		scanRows:      discoveryScanRows,
	}, nil
}

// Policy returns the execution limits this connector enforces.
func (c *Connector) Policy() connector.ExecutionPolicy { return c.policy }

func (c *Connector) Dialect() string   { return "postgres" }
func (c *Connector) QueryLang() string { return "SQL" }

// Validate runs the structural allowlist (safety.Guard) and strips a trailing
// semicolon. It does not look for or inject LIMIT: Execute enforces the row cap
// by wrapping the query, whatever LIMIT its text contains.
//
// TODO(phase2): replace string-based checks with AST validation.
func (c *Connector) Validate(_ context.Context, query string) (string, error) {
	if err := c.guard.Check(query); err != nil {
		return "", &connector.QueryError{Code: connector.CodeRejected, Err: err}
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), ";")), nil
}

// Execute runs a pre-validated read-only query. The controls live in the
// database session, so they hold even if the upstream model is jailbroken, the
// DSN can write, or this process dies mid-query:
//
//  1. BEGIN ... READ ONLY: any INSERT/UPDATE/DELETE/DDL errors at the DB level.
//  2. statement_timeout from the ExecutionPolicy: the database stops the query.
//  3. client_connection_check_interval (PostgreSQL 14+): the database stops the
//     query soon after this client disappears.
//  4. The row cap: the query runs as a subquery under LIMIT RowCap+1, so the
//     database produces no more rows than that whatever LIMIT the SQL has; the
//     extra row only detects truncation. As a subquery it must also be a single
//     statement with no data-modifying WITH clause, or Postgres refuses it.
//
// A canceled ctx also stops the query: pgx sends a cancel request when it
// abandons the connection. We always ROLLBACK: a SELECT has nothing to commit.
func (c *Connector) Execute(ctx context.Context, query string) (connector.Result, error) {
	start := time.Now()
	res, err := c.execute(ctx, query)
	if err != nil {
		return connector.Result{}, c.classify(ctx, err, time.Since(start), c.policy.StatementTimeout)
	}
	return res, nil
}

func (c *Connector) execute(ctx context.Context, query string) (connector.Result, error) {
	var res connector.Result

	tx, err := c.beginReadOnly(ctx, c.policy.StatementTimeout)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(context.Background())

	rows, err := tx.Query(ctx, capRows(query, c.policy.RowCap+1), textResults)
	if err != nil {
		return res, fmt.Errorf("postgres: execute: %w", err)
	}
	defer rows.Close()

	for _, fd := range rows.FieldDescriptions() {
		res.Columns = append(res.Columns, fd.Name)
	}
	for rows.Next() {
		vals, err := jsonRow(rows)
		if err != nil {
			return res, fmt.Errorf("postgres: read row: %w", err)
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("postgres: iterate rows: %w", err)
	}
	if len(res.Rows) > c.policy.RowCap {
		res.Rows, res.Truncated = res.Rows[:c.policy.RowCap], true
	}
	return res, nil
}

// capRows wraps a single SELECT so the database returns at most limit rows. The
// newlines keep a trailing "--" comment from swallowing the closing parenthesis.
// Postgres keeps the subquery's ORDER BY for this plain outer scan.
func capRows(query string, limit int) string {
	return fmt.Sprintf("select * from (\n%s\n) as querylynx_result limit %d", query, limit)
}

// beginReadOnly opens a read-only transaction whose statements the database
// stops after timeout, or soon after this client disconnects. Dates print as ISO.
func (c *Connector) beginReadOnly(ctx context.Context, timeout time.Duration) (pgx.Tx, error) {
	tx, err := c.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("postgres: begin read-only tx: %w", err)
	}
	// DateStyle ISO keeps dates unambiguous (2026-02-01) whatever the role or
	// database default; it leaves the day/month order for parsing input alone.
	q := `select set_config('statement_timeout', $1, true), set_config('DateStyle', 'ISO', true)`
	args := []any{strconv.FormatInt(timeout.Milliseconds(), 10)}
	if c.serverVersion >= minClientCheckVersion {
		q += `, set_config('client_connection_check_interval', $2, true)`
		args = append(args, strconv.FormatInt(clientCheckInterval.Milliseconds(), 10))
	}
	if _, err := tx.Exec(ctx, q, args...); err != nil {
		_ = tx.Rollback(context.Background())
		return nil, fmt.Errorf("postgres: apply execution policy: %w", err)
	}
	return tx, nil
}

// classify turns a driver error into a *connector.QueryError. The caller's ctx
// is checked first: once it is done, any error is a consequence of canceling.
func (c *Connector) classify(ctx context.Context, err error, elapsed, timeout time.Duration) error {
	qe := &connector.QueryError{Code: connector.CodeConnection, Elapsed: elapsed, Err: err}
	var pgErr *pgconn.PgError
	switch {
	case ctx.Err() != nil:
		qe.Code = connector.CodeCanceled
	case errors.As(err, &pgErr):
		switch {
		case pgErr.Code == "57014" && strings.Contains(pgErr.Message, "statement timeout"):
			qe.Code, qe.Timeout = connector.CodeTimeout, timeout
		case pgErr.Code == "57014": // canceled by someone else, e.g. pg_cancel_backend
			qe.Code = connector.CodeCanceled
		case pgErr.Code == "25006":
			qe.Code = connector.CodeReadOnly
		case pgErr.Code == "0A000": // feature not supported, e.g. a data-modifying WITH
			qe.Code = connector.CodeRejected
		case strings.HasPrefix(pgErr.Code, "08"), strings.HasPrefix(pgErr.Code, "57P"):
			qe.Code = connector.CodeConnection
		default:
			qe.Code = connector.CodeQuery
		}
	}
	return qe
}

func (c *Connector) Close() error {
	c.pool.Close()
	return nil
}
