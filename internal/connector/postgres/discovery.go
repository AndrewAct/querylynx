package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"querylynx/internal/schema"
)

const (
	sampleCardinalityMax = 50 // columns with <= this many distinct values get sample values
	sampleLimit          = 5  // how many sample values to keep per low-cardinality column

	// discoveryScanRows bounds every discovery scan: a table count reads at most
	// this many rows (larger tables report the catalog estimate), and sample
	// values come from at most this many rows of a column.
	discoveryScanRows = 10000
)

// relation is what discovery needs, beyond the schema.Table it reports, to run
// further queries about a table.
type relation struct {
	oid         uint32
	ident       string // quoted and schema-qualified, safe to place in SQL
	partitioned bool
}

// Introspect returns a dialect-neutral schema: the tables and views the role can
// read, with columns, types, catalog comments, and foreign keys. Tables also get
// row counts, and sample values for low-cardinality columns.
//
// Discovery runs in one read-only transaction bounded by the policy's discovery
// timeout, and every count or sample reads at most scanRows rows, so its cost
// does not grow with table size. A view is never read: its query can be
// arbitrarily expensive before it returns a first row, and a materialized view
// may not be populated.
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

	// relations[i] belongs to out.Tables[i].
	relations, err := introspectColumns(ctx, tx, &out)
	if err != nil {
		return out, err
	}
	if err := introspectForeignKeys(ctx, tx, &out, relations); err != nil {
		return out, err
	}

	for i, rel := range relations {
		t := &out.Tables[i]
		if t.Kind != schema.KindTable {
			continue
		}
		if err := c.countRows(ctx, tx, t, rel); err != nil {
			return out, err
		}
		for j := range t.Columns {
			samples, err := sampleValues(ctx, tx, rel, t.Columns[j].Name, c.scanRows)
			if err != nil {
				return out, err
			}
			t.Columns[j].SampleValues = samples
		}
	}
	return out, nil
}

// introspectColumns lists tables, views, and materialized views with the columns
// the role can read.
//
//   - It reads pg_catalog because information_schema omits materialized views.
//   - A partitioned table is listed once, without its partitions.
//   - Relations an extension installed (such as pg_stat_statements) are left out:
//     they are not the user's data.
//   - A table in public keeps its bare name, unless search_path would resolve
//     that name to a different table or to none.
func introspectColumns(ctx context.Context, tx pgx.Tx, out *schema.Schema) ([]relation, error) {
	const q = `
		select c.oid,
		       case when n.nspname = 'public' and pg_table_is_visible(c.oid)
		            then c.relname::text
		            else n.nspname || '.' || c.relname
		       end,
		       quote_ident(n.nspname) || '.' || quote_ident(c.relname),
		       c.relkind::text,
		       coalesce(obj_description(c.oid, 'pg_class'), ''),
		       a.attname,
		       format_type(a.atttypid, a.atttypmod),
		       not (a.attnotnull or (ty.typtype = 'd' and ty.typnotnull)),
		       coalesce(col_description(c.oid, a.attnum), '')
		from pg_catalog.pg_class c
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		join pg_catalog.pg_attribute a on a.attrelid = c.oid and a.attnum > 0 and not a.attisdropped
		join pg_catalog.pg_type ty on ty.oid = a.atttypid
		where c.relkind in ('r', 'p', 'v', 'm')
		  and not c.relispartition
		  and n.nspname <> 'information_schema'
		  and n.nspname not like 'pg\_%'
		  and has_schema_privilege(n.oid, 'USAGE')
		  and has_column_privilege(c.oid, a.attnum, 'SELECT')
		  and not exists (
		      select 1 from pg_catalog.pg_depend d
		      where d.classid = 'pg_catalog.pg_class'::regclass
		        and d.objid = c.oid
		        and d.deptype = 'e')
		order by n.nspname <> 'public', n.nspname, c.relname, a.attnum`
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("postgres: query columns: %w", err)
	}
	defer rows.Close()

	var relations []relation
	for rows.Next() {
		var rel relation
		var table schema.Table
		var column schema.Column
		var relkind string
		if err := rows.Scan(&rel.oid, &table.Name, &rel.ident, &relkind, &table.Description,
			&column.Name, &column.DataType, &column.Nullable, &column.Description); err != nil {
			return nil, fmt.Errorf("postgres: scan column: %w", err)
		}
		// Rows arrive grouped by table, so a new oid starts the next table.
		if len(relations) == 0 || relations[len(relations)-1].oid != rel.oid {
			rel.partitioned = relkind == "p"
			table.Kind = tableKind(relkind)
			relations = append(relations, rel)
			out.Tables = append(out.Tables, table)
		}
		last := &out.Tables[len(out.Tables)-1]
		last.Columns = append(last.Columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: iterate columns: %w", err)
	}
	return relations, nil
}

func tableKind(relkind string) string {
	switch relkind {
	case "v":
		return schema.KindView
	case "m":
		return schema.KindMaterializedView
	default:
		return schema.KindTable
	}
}

// introspectForeignKeys reads pg_constraint: information_schema shows a
// constraint only to roles with more than SELECT on the table, so through it a
// read-only role sees no foreign keys. A key to a table the role cannot read is
// left out, because no query could follow it.
func introspectForeignKeys(ctx context.Context, tx pgx.Tx, out *schema.Schema, relations []relation) error {
	// conkey and confkey are parallel arrays of column numbers; unnesting them
	// together pairs the columns of a multi-column key correctly. conparentid
	// skips the copies Postgres keeps for each partition.
	const q = `
		select con.conrelid, col.attname, con.confrelid, ref.attname
		from pg_catalog.pg_constraint con
		cross join lateral unnest(con.conkey, con.confkey) with ordinality as k(col, ref, position)
		join pg_catalog.pg_attribute col on col.attrelid = con.conrelid and col.attnum = k.col
		join pg_catalog.pg_attribute ref on ref.attrelid = con.confrelid and ref.attnum = k.ref
		where con.contype = 'f' and con.conparentid = 0
		order by con.conrelid, con.conname, k.position`
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("postgres: query foreign keys: %w", err)
	}
	defer rows.Close()

	tables := make(map[uint32]*schema.Table, len(relations))
	for i, rel := range relations {
		tables[rel.oid] = &out.Tables[i]
	}
	for rows.Next() {
		var tableOID, refOID uint32
		var fk schema.ForeignKey
		if err := rows.Scan(&tableOID, &fk.Column, &refOID, &fk.RefColumn); err != nil {
			return fmt.Errorf("postgres: scan foreign key: %w", err)
		}
		table, ref := tables[tableOID], tables[refOID]
		if table == nil || ref == nil {
			continue
		}
		fk.RefTable = ref.Name
		table.ForeignKeys = append(table.ForeignKeys, fk)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("postgres: iterate foreign keys: %w", err)
	}
	return nil
}

// countRows counts up to scanRows rows exactly. A larger table reports the
// planner's estimate, or the scanned lower bound when that is higher, as for a
// table that has never been analyzed.
func (c *Connector) countRows(ctx context.Context, tx pgx.Tx, t *schema.Table, rel relation) error {
	var count int64
	q := fmt.Sprintf(`select count(*) from (select 1 from %s limit %d) s`, rel.ident, c.scanRows+1)
	if err := tx.QueryRow(ctx, q).Scan(&count); err != nil {
		return fmt.Errorf("postgres: count %s: %w", t.Name, err)
	}
	if count > int64(c.scanRows) {
		estimate, err := estimateRows(ctx, tx, rel)
		if err != nil {
			return fmt.Errorf("postgres: estimate %s: %w", t.Name, err)
		}
		count, t.RowCountEstimated = max(estimate, count), true
	}
	t.RowCount = &count
	return nil
}

// estimateRows reads the planner's row estimate (pg_class.reltuples). Autovacuum
// analyzes partitions but not their parent, so a partitioned table adds up its
// partitions; -1 marks one never analyzed.
func estimateRows(ctx context.Context, tx pgx.Tx, rel relation) (int64, error) {
	q := `select reltuples::bigint from pg_catalog.pg_class where oid = $1`
	if rel.partitioned {
		q = `select coalesce(sum(greatest(c.reltuples, 0)), 0)::bigint
		     from pg_partition_tree($1::oid::regclass) p
		     join pg_catalog.pg_class c on c.oid = p.relid
		     where p.isleaf`
	}
	var estimate int64
	err := tx.QueryRow(ctx, q, rel.oid).Scan(&estimate)
	return estimate, err
}

// sampleValues returns up to sampleLimit distinct values for a column, but only
// if the column is low-cardinality (<= sampleCardinalityMax distinct among the
// first scanRows non-null values). High-card columns (ids, timestamps, free
// text) return nil: sample values are only enum-like hints for routing and
// WHERE-clause generation, so judging cardinality from a bounded scan is enough.
func sampleValues(ctx context.Context, tx pgx.Tx, rel relation, column string, scanRows int) ([]string, error) {
	col := pgx.Identifier{column}.Sanitize()
	q := fmt.Sprintf(
		`select distinct v::text from (select %s as v from %s where %s is not null limit %d) s limit %d`,
		col, rel.ident, col, scanRows, sampleCardinalityMax+1,
	)
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("postgres: sample %s.%s: %w", rel.ident, column, err)
	}
	defer rows.Close()

	var vals []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("postgres: scan sample %s.%s: %w", rel.ident, column, err)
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
