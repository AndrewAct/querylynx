# Database test runs

What was tested, against which database, and how to repeat it. The README and
ROADMAP take their compatibility claims from this file. Add a new entry for every
run that changes a claim; keep failures and what explained them. Never record a
host name, connection string, or password.

## Current status

| Database | Latest result | Code tested |
| --- | --- | --- |
| PostgreSQL 17.2, local | Pass, nothing skipped (2026-12-23) | `815e224` plus uncommitted changes |
| Neon, PostgreSQL 17.12 | Pass for fleet and shop; 8 tests skipped (2026-12-23) | `815e224` plus uncommitted changes |
| Supabase, PostgreSQL 17.12, session pooler | Pass; 1 test skipped (2026-12-23) | `815e224` plus uncommitted changes |
| Supabase, PostgreSQL 17.12, transaction pooler | Pass; 7 tests skipped (2026-12-23) | `815e224` plus uncommitted changes |
| Supabase, direct connection | Not run | |
| PostgreSQL 15 to 18, GitHub CI | Runs on every pull request; see its checks | The pull request |
| TimescaleDB | Not run | |
| CockroachDB | Not run | |

GitHub CI first passed on this code on 2026-12-23, at `4265991` on PostgreSQL 17: 22 tests,
nothing skipped. After that commit it runs once per version, 15 to 18.

## What the tests check

- **Correct results:** fixed SQL returns exactly the reference answers, over the
  same MCP tools an agent uses.
- **Values unchanged:** UUIDs, large numbers, dates, `NaN`, and arrays arrive as
  Postgres holds them.
- **Discovery:** only what the role can read, with comments, views, schemas, and
  foreign keys.
- **Execution controls:** read-only transaction, statement timeout, row cap, and
  cancellation when a client disappears.

They use fixed SQL and no model. They do not show that an agent writes correct SQL;
the headless Claude Code and Codex evaluation will.

## How to repeat

### Local PostgreSQL

Needs the PostgreSQL server programs, not a running server. The script starts a
throwaway server on port 55433, loads every fixture, runs the tests, and deletes the
server. It reads no `.env` and touches no existing database.

```bash
cd /path/to/querylynx
PG_BIN=/Library/PostgreSQL/17/bin scripts/test-local-postgres.sh
```

To test another version, point `PG_BIN` at that version's programs.

### Neon

Needs the fleet and shop loaded as in the [README](../README.md) quickstart. This uses
only the two read-only accounts:

```bash
cd /path/to/querylynx
(
  . ./.env
  export QUERYLYNX_TEST_DSN QUERYLYNX_SHOP_TEST_DSN
  make test-postgres
)
```

### Supabase

Use an empty project. Put its Session pooler URI, with the password of the `postgres`
role, in `.env` as `QUERYLYNX_SUPABASE_SEED_DSN`. Load the fixtures once; this creates
two databases, the store in the default database, and three read-only roles, whose
connection strings it adds to `.env`:

```bash
cd /path/to/querylynx
PG_BIN=/Library/PostgreSQL/17/bin scripts/setup-supabase.sh
```

Run the tests through the session pooler. The writer account lets some tests create a
scratch database, which they drop again:

```bash
cd /path/to/querylynx
(
  . ./.env
  export QUERYLYNX_TEST_DSN="$QUERYLYNX_SUPABASE_TEST_DSN"
  export QUERYLYNX_SHOP_TEST_DSN="$QUERYLYNX_SUPABASE_SHOP_TEST_DSN"
  export QUERYLYNX_STORE_TEST_DSN="$QUERYLYNX_SUPABASE_STORE_TEST_DSN"
  export QUERYLYNX_TEST_WRITER_DSN="${QUERYLYNX_SUPABASE_SEED_DSN%/postgres*}/querylynx_test?sslmode=require"
  make test-postgres
)
```

Then through the transaction pooler, which is the same host on port 6543:

```bash
cd /path/to/querylynx
(
  . ./.env
  export QUERYLYNX_TEST_DSN="$(echo "$QUERYLYNX_SUPABASE_TEST_DSN" | sed 's/:5432/:6543/')"
  export QUERYLYNX_SHOP_TEST_DSN="$(echo "$QUERYLYNX_SUPABASE_SHOP_TEST_DSN" | sed 's/:5432/:6543/')"
  export QUERYLYNX_STORE_TEST_DSN="$(echo "$QUERYLYNX_SUPABASE_STORE_TEST_DSN" | sed 's/:5432/:6543/')"
  make test-postgres
)
```

A run passes when the command exits with 0. Then look for `--- SKIP` in the output: a
skipped test proves nothing, so record it.

## Runs

### 2026-12-23: batched discovery, and fewer sample values

Code: `815e224` plus uncommitted changes. This is the latest run.

| Database | Tests passed | Subtests passed | Failed | Skipped |
| --- | --- | --- | --- | --- |
| PostgreSQL 17.2, local | 22 | 62 | 0 | 0 |
| Neon, PostgreSQL 17.12 | 14 | 54 | 0 | 8 |
| Supabase, session pooler | 21 | 62 | 0 | 1 |
| Supabase, transaction pooler | 15 | 62 | 0 | 7 |

Skipped for want of a writer account: seven tests on Neon and on the transaction pooler.
Neon also skipped `TestPostgresStore`. `TestPostgresDiscoverySkipsSupabaseSchemas`
imitates Supabase, so it skips on Supabase itself; there, the owner's discovery was
checked by hand and listed only the store's 8 tables and views.

**Discovery time** on Supabase from the same Mac, owner account, nothing else running.
To compare equal work, both builds listed Supabase's internal tables too (48 tables,
421 columns):

| Discovery | Time |
| --- | --- |
| One query per column, each waiting for the last | Failed at the 30 s limit |
| All queries in one batch | 0.63 s and 0.60 s |

With the internal tables left out, the store's 8 tables and views take about 0.35 s. To
repeat this, connect Supabase with `bin/querylynx connect` and run
`bin/querylynx doctor`, which prints the time.

### 2026-12-23: Supabase, and no prepared statements

Code: `815e224` plus uncommitted changes. All four suites ran at the same time, in
about 25 s.

| Database | Tests passed | Subtests passed | Failed | Skipped |
| --- | --- | --- | --- | --- |
| PostgreSQL 17.2, local | 20 | 62 | 0 | 0 |
| Neon, PostgreSQL 17.12 | 14 | 54 | 0 | 6 |
| Supabase, session pooler | 20 | 62 | 0 | 0 |
| Supabase, transaction pooler | 15 | 62 | 0 | 5 |

Skipped for want of a writer account: five tests on Neon and on the transaction pooler.
Neon also skipped `TestPostgresStore`, because the store is not loaded there.

**First Supabase run, before the fix:**

- Transaction pooler: 11 tests failed with `prepared statement already exists`. The
  driver left named statements on connections that the pooler gives to other clients.
  QueryLynx now leaves none. With the old setting put back, the new
  `TestPostgresLeavesNoPreparedStatements` fails, so it does catch this.
- Session pooler: 4 tests failed because of the tests themselves. They took the role
  from the user name, to which Supabase adds the project, and they passed settings as
  connection options, which the pooler ignores.

**Discovery on Supabase.** The read-only store role saw exactly its 8 tables and views.
The owner saw 48, most of them Supabase's own, and discovery took 23.7 s of the 30 s
limit while the suites were also running. The run above fixes both.

### 2026-12-23: views, schemas, foreign keys, and the store fixture

Code: branch `feature/real-world-types` at `815e224`, plus the uncommitted store and
advertising fixtures. Machine: macOS 27.2.1 on arm64, Go 1.25.0.

| Database | Tests passed | Subtests passed | Failed | Skipped |
| --- | --- | --- | --- | --- |
| PostgreSQL 17.2, local | 19 | 62 | 0 | 0 |
| Neon, PostgreSQL 17.12 | 14 | 54 | 0 | 5 |

Skipped on Neon: `TestPostgresStore`, because the store is not loaded there, and
`TestPostgresDiagnoseWriterRole` and the three newest discovery tests, because no
writer account was given.

**A failure on the first Neon run.** `TestPostgresExecutionControls/statement_timeout`
failed once: 3.6 s in total against a limit of 3 s. The database had stopped the query
correctly, after 554 ms. The other 3 s went to opening the first connection, probably
because Neon was waking up. The test then passed 5 of 5 times on this branch and 5 of 5
on `main`, so the code had not regressed. The test now connects before it starts
measuring, and the full run above passed.

**Found by this work:** a read-only role saw none of the fleet's 2 foreign keys, while
the owner saw both. `information_schema` hides constraints from a role that has only
SELECT; discovery now reads `pg_catalog`.

**Reference answers.** The store's questions, correct answers, and common mistakes are
in the [README](../README.md#the-store-and-advertising-fixture). The wrong totals listed
there were computed with SQL on the fixture, not estimated.

Earlier runs are described in [ROADMAP.md](../ROADMAP.md) under "Current position".
