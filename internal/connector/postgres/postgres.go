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
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"querylynx/internal/connector"
	"querylynx/internal/safety"
	"querylynx/internal/schema"
)

const (
	sampleCardinalityMax = 50 // columns with <= this many distinct values get sample values
	sampleLimit          = 5  // how many sample values to keep per low-cardinality column

	// discoveryScanRows bounds every discovery scan: a table count reads at most
	// this many rows (larger tables report the catalog estimate), and sample
	// values come from at most this many rows of a column.
	discoveryScanRows = 10000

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
	pool, err := pgxpool.New(ctx, cfg.DSN)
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

// Introspect returns a dialect-neutral schema: tables, columns, types, catalog
// comments, foreign keys, row counts, and sample values for low-cardinality columns.
//
// Discovery runs in one read-only transaction bounded by the policy's discovery
// timeout, and every count or sample reads at most scanRows rows, so its cost
// does not grow with table size.
func (c *Connector) Introspect(ctx context.Context) (schema.Schema, error) {
	ctx, cancel := context.WithTimeout(ctx, c.policy.DiscoveryTimeout)
	defer cancel()
	start := time.Now()
	out, err := c.introspect(ctx)
	if err != nil {
		return schema.Schema{}, c.classify(ctx, err, time.Since(start), c.policy.DiscoveryTimeout)
	}
	return out, nil
}

func (c *Connector) introspect(ctx context.Context) (schema.Schema, error) {
	var out schema.Schema
	tx, err := c.beginReadOnly(ctx, c.policy.DiscoveryTimeout)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(context.Background())

	if err := tx.QueryRow(ctx, `select current_database()`).Scan(&out.DatabaseName); err != nil {
		return out, fmt.Errorf("postgres: current_database: %w", err)
	}

	tableIdx, err := introspectColumns(ctx, tx, &out)
	if err != nil {
		return out, err
	}
	if err := introspectForeignKeys(ctx, tx, &out, tableIdx); err != nil {
		return out, err
	}

	// Per-table row count + per-column sample values.
	for i := range out.Tables {
		t := &out.Tables[i]
		if err := c.countRows(ctx, tx, t); err != nil {
			return out, err
		}
		for j := range t.Columns {
			samples, err := sampleValues(ctx, tx, t.Name, t.Columns[j].Name, c.scanRows)
			if err != nil {
				return out, err
			}
			t.Columns[j].SampleValues = samples
		}
	}
	return out, nil
}

// countRows counts up to scanRows rows exactly. A larger table reports the
// planner's estimate (pg_class.reltuples), or the scanned lower bound when the
// table has never been analyzed.
func (c *Connector) countRows(ctx context.Context, tx pgx.Tx, t *schema.Table) error {
	table := "public." + pgx.Identifier{t.Name}.Sanitize()
	q := fmt.Sprintf(`select count(*) from (select 1 from %s limit %d) s`, table, c.scanRows+1)
	if err := tx.QueryRow(ctx, q).Scan(&t.RowCount); err != nil {
		return fmt.Errorf("postgres: count %s: %w", t.Name, err)
	}
	if t.RowCount <= int64(c.scanRows) {
		return nil
	}
	var estimate int64
	if err := tx.QueryRow(ctx, `select reltuples::bigint from pg_class where oid = $1::regclass`, table).Scan(&estimate); err != nil {
		return fmt.Errorf("postgres: estimate %s: %w", t.Name, err)
	}
	t.RowCount, t.RowCountEstimated = max(estimate, t.RowCount), true
	return nil
}

func introspectColumns(ctx context.Context, tx pgx.Tx, out *schema.Schema) (map[string]int, error) {
	// Catalog comments (COMMENT ON TABLE/COLUMN) come from pg_description. In
	// Postgres, information_schema.columns.ordinal_position is pg_attribute.attnum,
	// which is the column number col_description expects.
	const q = `
		select t.table_name, c.column_name, c.data_type, (c.is_nullable = 'YES'),
		       coalesce(obj_description(pc.oid, 'pg_class'), ''),
		       coalesce(col_description(pc.oid, c.ordinal_position::int), '')
		from information_schema.tables t
		join information_schema.columns c
		  on c.table_schema = t.table_schema and c.table_name = t.table_name
		join pg_catalog.pg_namespace pn on pn.nspname = t.table_schema
		join pg_catalog.pg_class pc on pc.relnamespace = pn.oid and pc.relname = t.table_name
		where t.table_schema = 'public' and t.table_type = 'BASE TABLE'
		order by t.table_name, c.ordinal_position`
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("postgres: query columns: %w", err)
	}
	defer rows.Close()

	idx := map[string]int{}
	for rows.Next() {
		var tname, cname, dtype, tdesc, cdesc string
		var nullable bool
		if err := rows.Scan(&tname, &cname, &dtype, &nullable, &tdesc, &cdesc); err != nil {
			return nil, fmt.Errorf("postgres: scan column: %w", err)
		}
		ti, ok := idx[tname]
		if !ok {
			ti = len(out.Tables)
			idx[tname] = ti
			out.Tables = append(out.Tables, schema.Table{Name: tname, Description: tdesc})
		}
		out.Tables[ti].Columns = append(out.Tables[ti].Columns, schema.Column{
			Name: cname, DataType: dtype, Nullable: nullable, Description: cdesc,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: iterate columns: %w", err)
	}
	return idx, nil
}

func introspectForeignKeys(ctx context.Context, tx pgx.Tx, out *schema.Schema, idx map[string]int) error {
	const q = `
		select kcu.table_name, kcu.column_name, ccu.table_name, ccu.column_name
		from information_schema.table_constraints tc
		join information_schema.key_column_usage kcu
		  on kcu.constraint_name = tc.constraint_name and kcu.table_schema = tc.table_schema
		join information_schema.constraint_column_usage ccu
		  on ccu.constraint_name = tc.constraint_name and ccu.table_schema = tc.table_schema
		where tc.constraint_type = 'FOREIGN KEY' and tc.table_schema = 'public'`
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("postgres: query foreign keys: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var tname, col, refTab, refCol string
		if err := rows.Scan(&tname, &col, &refTab, &refCol); err != nil {
			return fmt.Errorf("postgres: scan fk: %w", err)
		}
		if ti, ok := idx[tname]; ok {
			out.Tables[ti].ForeignKeys = append(out.Tables[ti].ForeignKeys, schema.ForeignKey{
				Column: col, RefTable: refTab, RefColumn: refCol,
			})
		}
	}
	return rows.Err()
}

// sampleValues returns up to sampleLimit distinct values for a column, but only
// if the column is low-cardinality (<= sampleCardinalityMax distinct among the
// first scanRows non-null values). High-card columns (ids, timestamps, free
// text) return nil: sample values are only enum-like hints for routing and
// WHERE-clause generation, so judging cardinality from a bounded scan is enough.
func sampleValues(ctx context.Context, tx pgx.Tx, table, column string, scanRows int) ([]string, error) {
	col := pgx.Identifier{column}.Sanitize()
	q := fmt.Sprintf(
		`select distinct v::text from (select %s as v from public.%s where %s is not null limit %d) s limit %d`,
		col, pgx.Identifier{table}.Sanitize(), col, scanRows, sampleCardinalityMax+1,
	)
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("postgres: sample %s.%s: %w", table, column, err)
	}
	defer rows.Close()

	var vals []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("postgres: scan sample %s.%s: %w", table, column, err)
		}
		vals = append(vals, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(vals) > sampleCardinalityMax {
		return nil, nil // high-cardinality: not a useful hint
	}
	if len(vals) > sampleLimit {
		vals = vals[:sampleLimit]
	}
	return vals, nil
}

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

	rows, err := tx.Query(ctx, capRows(query, c.policy.RowCap+1))
	if err != nil {
		return res, fmt.Errorf("postgres: execute: %w", err)
	}
	defer rows.Close()

	for _, fd := range rows.FieldDescriptions() {
		res.Columns = append(res.Columns, fd.Name)
	}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return res, fmt.Errorf("postgres: read row: %w", err)
		}
		for i := range vals {
			vals[i] = normalize(vals[i])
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
// stops after timeout, or soon after this client disconnects.
func (c *Connector) beginReadOnly(ctx context.Context, timeout time.Duration) (pgx.Tx, error) {
	tx, err := c.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("postgres: begin read-only tx: %w", err)
	}
	q := `select set_config('statement_timeout', $1, true)`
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

// normalize converts pgx/pgtype values into JSON-friendly Go types so results
// serialize cleanly over MCP and print cleanly in the CLI.
func normalize(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		return string(x)
	case time.Time:
		return x.Format(time.RFC3339)
	case pgtype.Numeric:
		if f, err := x.Float64Value(); err == nil && f.Valid {
			return f.Float64
		}
		if dv, err := x.Value(); err == nil {
			return dv
		}
		return nil
	default:
		return v
	}
}
