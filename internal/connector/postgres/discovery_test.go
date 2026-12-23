package postgres

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"querylynx/internal/connector"
	"querylynx/internal/prompt"
)

// TestPostgresDiscoveryReadsBoundedRows lowers the per-scan row bound below the
// fixture's table sizes, so tables larger than the bound must report an
// estimated count instead of counting every row.
func TestPostgresDiscoveryReadsBoundedRows(t *testing.T) {
	dsn := testDSN(t)
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	c.scanRows = 4 // vehicles has 4 rows, charging_sessions 5, trips 6

	sc, err := c.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range sc.Tables {
		switch table.Name {
		case "vehicles":
			if got := table.RowCountText(); got != "4" {
				t.Errorf("vehicles: count %s, want an exact 4", got)
			}
			for _, col := range table.Columns {
				if col.Name == "model" {
					got := col.SampleValues
					if want := []string{"model_3", "model_s", "model_y"}; !slices.Equal(got, want) {
						t.Errorf("vehicles.model samples %v, want %v", got, want)
					}
				}
			}
		case "charging_sessions", "trips":
			if !table.RowCountEstimated || *table.RowCount <= int64(c.scanRows) {
				t.Errorf("%s: count %s, want an estimate above %d", table.Name, table.RowCountText(), c.scanRows)
			}
		}
	}
}

// discoverySetup covers what a single public schema of plain tables does not.
// %[1]s is the read-only role. It cannot read ads.budgets, ads.campaigns.notes,
// or the private schema. Everyone can read the views pg_stat_statements installs
// in public, but they are not the user's data and must stay out of the result.
const discoverySetup = `
	create extension pg_stat_statements;

	create table public.regions (country text, code text, primary key (country, code));
	insert into public.regions values ('US', 'CA'), ('US', 'NY');

	create schema ads;
	create table ads.budgets (id bigint primary key);
	create table ads.campaigns (
		id bigint primary key,
		country text not null,
		region text not null,
		budget_id bigint references ads.budgets,
		notes text,
		foreign key (country, region) references public.regions (country, code)
	);
	comment on table ads.campaigns is 'One row per campaign.';

	create table ads.events (campaign_id bigint not null references ads.campaigns, day date not null)
		partition by range (day);
	create table ads.events_2026_01 partition of ads.events for values from ('2026-01-01') to ('2026-02-01');
	create table ads.events_2026_02 partition of ads.events for values from ('2026-02-01') to ('2026-03-01');

	create view ads.daily as select day, count(*) as events from ads.events group by day;
	comment on view ads.daily is 'Events per day.';
	comment on column ads.daily.events is 'Number of events.';
	create materialized view ads.totals as select count(*) as events from ads.events with no data;

	create table ads."Odd Name" ("Mixed Case" text);
	insert into ads."Odd Name" values ('x'), ('x'), ('y');

	create schema private;
	create table private.salaries (amount numeric);

	grant usage on schema ads to %[1]s;
	grant select on public.regions, ads.events, ads.daily, ads.totals, ads."Odd Name" to %[1]s;
	grant select (id, country, region, budget_id) on ads.campaigns to %[1]s;
	grant select on private.salaries to %[1]s;`

func TestPostgresDiscoveryListsWhatTheRoleCanRead(t *testing.T) {
	readerDSN, writer := scratchDatabase(t)
	ctx := context.Background()
	if _, err := writer.Exec(ctx, fmt.Sprintf(discoverySetup, readerRole(t))); err != nil {
		t.Fatal(err)
	}

	const want = `Table regions (2 rows):
  - country text [e.g. US]
  - code text
Table ads.Odd Name (3 rows):
  - Mixed Case text NULL [e.g. x, y]
Table ads.campaigns (0 rows): One row per campaign.
  - id bigint
  - country text -> regions.country
  - region text -> regions.code
  - budget_id bigint NULL
View ads.daily: Events per day.
  - day date NULL
  - events bigint NULL -- Number of events.
Table ads.events (0 rows):
  - campaign_id bigint -> ads.campaigns.id
  - day date
Materialized view ads.totals:
  - events bigint NULL
`
	if got := discover(t, readerDSN, discoveryScanRows); got != want {
		t.Errorf("discovered:\n%s\nwant:\n%s", got, want)
	}
}

// TestPostgresDiscoverySamplesOnlyRepeatedValues: a small table must not send
// its users' emails and password hashes to the model as sample values.
func TestPostgresDiscoverySamplesOnlyRepeatedValues(t *testing.T) {
	readerDSN, writer := scratchDatabase(t)
	_, err := writer.Exec(context.Background(), fmt.Sprintf(`
		create table public.users (email text, password_hash text, plan text, note text);
		insert into public.users values
			('a@example.com', 'hash-a', 'free', null),
			('b@example.com', 'hash-b', 'free', 'only one'),
			('c@example.com', 'hash-c', 'pro', null);
		grant select on public.users to %s;`, readerRole(t)))
	if err != nil {
		t.Fatal(err)
	}

	const want = `Table users (3 rows):
  - email text NULL
  - password_hash text NULL
  - plan text NULL [e.g. free, pro]
  - note text NULL
`
	if got := discover(t, readerDSN, discoveryScanRows); got != want {
		t.Errorf("discovered:\n%s\nwant:\n%s", got, want)
	}
}

// TestPostgresDiscoverySkipsSupabaseSchemas imitates Supabase, whose internal
// schemas belong to supabase_admin. A user's own auth schema must still show.
func TestPostgresDiscoverySkipsSupabaseSchemas(t *testing.T) {
	readerDSN, writer := scratchDatabase(t)
	ctx := context.Background()
	var exists bool
	if err := writer.QueryRow(ctx, `select exists (select from pg_roles where rolname = 'supabase_admin')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Skip("supabase_admin exists: this is Supabase, which does not let us act as that role")
	}
	_, err := writer.Exec(ctx, fmt.Sprintf(`
		create role supabase_admin;
		create schema vault authorization supabase_admin;
		create table vault.secrets (secret text);
		create schema auth;
		create table auth.sessions (id bigint);
		grant usage on schema vault, auth to %[1]s;
		grant select on vault.secrets, auth.sessions to %[1]s;`, readerRole(t)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := writer.Exec(ctx, "drop schema vault cascade; drop role supabase_admin"); err != nil {
			t.Errorf("drop the imitation role: %v", err)
		}
	})

	const want = `Table auth.sessions (0 rows):
  - id bigint NULL
`
	if got := discover(t, readerDSN, discoveryScanRows); got != want {
		t.Errorf("discovered:\n%s\nwant:\n%s", got, want)
	}
}

// TestPostgresDiscoveryQualifiesShadowedPublicTables: when search_path finds
// another schema's table first, the bare name would silently query that one.
func TestPostgresDiscoveryQualifiesShadowedPublicTables(t *testing.T) {
	readerDSN, writer := scratchDatabase(t)
	role := readerRole(t)
	_, err := writer.Exec(context.Background(), fmt.Sprintf(`
		create table public.orders (id bigint);
		create schema shop;
		create table shop.orders (id bigint);
		grant usage on schema shop to %[1]s;
		grant select on public.orders, shop.orders to %[1]s;`, role))
	if err != nil {
		t.Fatal(err)
	}
	setDatabaseDefault(t, writer, "search_path = shop, public")

	const want = `Table public.orders (0 rows):
  - id bigint NULL
Table shop.orders (0 rows):
  - id bigint NULL
`
	if got := discover(t, readerDSN, discoveryScanRows); got != want {
		t.Errorf("discovered:\n%s\nwant:\n%s", got, want)
	}
}

// TestPostgresDiscoveryEstimatesPartitionedTables analyzes only the partitions,
// as autovacuum does, so the parent itself has no estimate.
func TestPostgresDiscoveryEstimatesPartitionedTables(t *testing.T) {
	readerDSN, writer := scratchDatabase(t)
	_, err := writer.Exec(context.Background(), fmt.Sprintf(`
		create table public.events (id bigint) partition by range (id);
		create table public.events_low partition of public.events for values from (0) to (100);
		create table public.events_high partition of public.events for values from (100) to (1000);
		insert into public.events select generate_series(0, 299);
		analyze public.events_low, public.events_high;
		grant select on public.events to %s;`, readerRole(t)))
	if err != nil {
		t.Fatal(err)
	}

	const want = `Table events (~300 rows):
  - id bigint NULL
`
	// 60 rows is more than sampleCardinalityMax, so id gets no sample values.
	if got := discover(t, readerDSN, 60); got != want {
		t.Errorf("discovered:\n%s\nwant:\n%s", got, want)
	}
}

// discover introspects dsn and renders the schema as text.
func discover(t *testing.T, dsn string, scanRows int) string {
	t.Helper()
	ctx := context.Background()
	c, err := New(ctx, connector.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.scanRows = scanRows

	sc, err := c.Introspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return prompt.Schema(sc)
}

// scratchDatabase creates an empty database, dropped when the test ends, so new
// tables cannot disturb tests that check the shared fixture. It returns the
// read-only role's connection string and an open writer connection.
func scratchDatabase(t *testing.T) (readerDSN string, writer *pgx.Conn) {
	t.Helper()
	reader := testDSN(t)
	writerDSN := os.Getenv("QUERYLYNX_TEST_WRITER_DSN")
	if writerDSN == "" {
		t.Skip("QUERYLYNX_TEST_WRITER_DSN is unset; it must be able to create a database")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, writerDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })

	name := newProbe("discovery")
	if _, err := admin.Exec(ctx, "create database "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "drop database "+name+" with (force)"); err != nil {
			t.Errorf("drop scratch database: %v", err)
		}
	})

	writer, err = pgx.Connect(ctx, withDatabase(t, writerDSN, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close(ctx) })
	return withDatabase(t, reader, name), writer
}

func withDatabase(t *testing.T, dsn, database string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("the test DSN must be a postgres:// URL")
	}
	u.Path = "/" + database
	return u.String()
}

// readerRole returns the read-only test role, quoted for SQL. It asks the server,
// because a pooler's user name can differ from the role (Supabase adds the project).
func readerRole(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var role string
	if err := conn.QueryRow(ctx, "select current_user").Scan(&role); err != nil {
		t.Fatal(err)
	}
	return pgx.Identifier{role}.Sanitize()
}

// setDatabaseDefault changes a setting for new connections to the scratch
// database. Unlike a connection option, it also applies behind a pooler.
func setDatabaseDefault(t *testing.T, writer *pgx.Conn, setting string) {
	t.Helper()
	database := pgx.Identifier{writer.Config().Database}.Sanitize()
	if _, err := writer.Exec(context.Background(), "alter database "+database+" set "+setting); err != nil {
		t.Fatal(err)
	}
}
