package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"querylynx/internal/connector"
)

var _ connector.Diagnoser = (*Connector)(nil)

// diagnoseListMax bounds how many object names a finding spells out.
const diagnoseListMax = 5

// Diagnose reports the server, the role, and whether the role could change data
// if its credentials were used outside QueryLynx. QueryLynx's read-only
// transaction refuses writes either way; a role that cannot write is a second,
// independent guarantee, so doctor recommends one.
func (c *Connector) Diagnose(ctx context.Context) (connector.Diagnosis, error) {
	var d connector.Diagnosis
	tx, err := c.beginReadOnly(ctx, c.policy.DiscoveryTimeout)
	if err != nil {
		return d, err
	}
	defer tx.Rollback(context.Background())

	var version string
	var superuser bool
	err = tx.QueryRow(ctx, `
		select current_setting('server_version'), current_user, current_database(), r.rolsuper
		from pg_roles r where r.rolname = current_user`).Scan(&version, &d.User, &d.Database, &superuser)
	if err != nil {
		return d, fmt.Errorf("postgres: read role: %w", err)
	}
	d.Server = "PostgreSQL " + version

	if superuser {
		d.CanWrite = true
		d.Findings = append(d.Findings, fmt.Sprintf("Role %s is a superuser, so no privilege check limits it.", d.User))
	}

	writable, err := names(ctx, tx, `
		select quote_ident(n.nspname) || '.' || quote_ident(c.relname)
		from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where c.relkind in ('r', 'p', 'v', 'f')
		  and n.nspname not in ('pg_catalog', 'information_schema')
		  and n.nspname not like 'pg\_%'
		  and (has_table_privilege(c.oid, 'INSERT') or has_table_privilege(c.oid, 'UPDATE')
		       or has_table_privilege(c.oid, 'DELETE') or has_table_privilege(c.oid, 'TRUNCATE'))
		order by 1`)
	if err != nil {
		return d, err
	}
	if len(writable) > 0 {
		d.CanWrite = true
		d.Findings = append(d.Findings, fmt.Sprintf("Role %s can insert, update, delete, or truncate %s.", d.User, list(writable, "table")))
	}

	creatable, err := names(ctx, tx, `
		select quote_ident(nspname) from pg_namespace
		where nspname not in ('pg_catalog', 'information_schema') and nspname not like 'pg\_%'
		  and has_schema_privilege(oid, 'CREATE')
		order by 1`)
	if err != nil {
		return d, err
	}
	if len(creatable) > 0 {
		d.CanWrite = true
		d.Findings = append(d.Findings, fmt.Sprintf("Role %s can create objects in %s.", d.User, list(creatable, "schema")))
	}

	if c.serverVersion < minClientCheckVersion {
		d.Findings = append(d.Findings, "PostgreSQL before 14 has no client_connection_check_interval: a query whose client is killed runs until the statement timeout.")
	}
	return d, nil
}

func names(ctx context.Context, tx pgx.Tx, query string) ([]string, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("postgres: diagnose: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: diagnose: %w", err)
	}
	return out, nil
}

// list renders "2 tables (a, b)" or "7 tables (a, b, c, d, e, ...)".
func list(items []string, noun string) string {
	if len(items) != 1 {
		noun += "s"
	}
	shown := items
	more := ""
	if len(shown) > diagnoseListMax {
		shown, more = shown[:diagnoseListMax], ", ..."
	}
	return fmt.Sprintf("%d %s (%s%s)", len(items), noun, strings.Join(shown, ", "), more)
}
