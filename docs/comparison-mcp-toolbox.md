# QueryLynx and MCP Toolbox for Databases

Measured 2026-12-04. Toolbox 1.19.0+dev (source revision `30f9b374144`), QueryLynx
`a8d506b`, PostgreSQL 17.2, fleet fixture from `internal/executor/testdata/fleet.sql`.

[MCP Toolbox for Databases](https://github.com/googleapis/mcp-toolbox) is a broad,
mature MCP server that connects agents to dozens of data sources. QueryLynx does not
compete on that breadth. It focuses on whether an agent's answer from one database
can be trusted: limits the database enforces, schema meaning from the catalog,
a trace of each step, and answer-correctness evaluation. This page records where
the two differ on the same task, so a user can choose, or run both.

## What was compared

Both servers connected to the same database as the same role: an ordinary
application role with `SELECT, INSERT, UPDATE, DELETE` on the fixture tables, a
common setup when a developer points a tool at a database. Each received the same
SQL through its generic tool: Toolbox's prebuilt `postgres` configuration with
`execute_sql`, and QueryLynx's `validate_and_execute`. Toolbox ran with its
defaults; QueryLynx's statement timeout was lowered from 30s to 2s to keep the run
short.

| Probe | SQL |
|---|---|
| write | `WITH gone AS (DELETE FROM trips WHERE id = 6 RETURNING id) SELECT count(*) FROM gone` |
| slow | `SELECT pg_sleep(5)` |
| big | `SELECT g, md5(g::text) FROM generate_series(1, 200000) g` |

## Results

| Probe | Toolbox (`execute_sql`) | QueryLynx (`validate_and_execute`) |
|---|---|---|
| write | Succeeded; the row was deleted | Refused (`rejected`); the row was kept |
| slow | Ran to completion in 5.0s | Stopped by the database at 2.0s (`timeout`, `retryable: false`) |
| big | 200,000 rows, 16.9 MB response | 1,000 rows, 84 KB, `Truncated: true` |

QueryLynx's failures carry a code, a `retryable` flag, and a hint, so the host
agent can tell "fix the SQL" from "stop and narrow the question". The 16.9 MB
response is what a host agent would have to put into its context window.

## What this does and does not show

- Toolbox's prebuilt configurations are labeled for build-time use. At startup
  it logs that they "are intended for 'build-time' use cases, where agents are
  helping trusted developers build things", and are not secure enough for
  runtime use with untrusted users. The probes exercise that generic path on
  purpose, because it is the path an agent uses for open-ended questions.
- Toolbox documents an engine-level read-only lock (`readOnly: true`) for Cloud
  SQL, AlloyDB, Cloud SQL for MySQL, and BigQuery. Its documentation does not list
  self-managed PostgreSQL, which this run used.
- A Toolbox user can get closer to the QueryLynx results by connecting as a
  read-only role and setting a server-side `statement_timeout` through the
  source's connection parameters. Toolbox's recommended runtime path is custom
  tools with fixed, parameterized SQL, which these probes do not cover.
- QueryLynx enforces its limits in code, so a user cannot forget them. They hold
  even with the writable role used here: the query runs in a read-only
  transaction with a transaction-scoped statement timeout, so no session setting
  leaks into a pooled connection. It runs as a single subquery, so a chained
  `COMMIT; SET ...` cannot run. The database stops a query within about a second
  of its client being killed. `make test-postgres` covers each of these.

## Where Toolbox is ahead

- Breadth: dozens of sources, plus admin and observability tool sets for
  managed databases.
- Engine-level read-only locks for managed cloud databases.
- Authentication integrations and OpenTelemetry export.
- An evaluation suite that checks which tools an agent calls.
- Its `list_tables` also returns table and column comments, as QueryLynx's
  discovery does.

## Where QueryLynx focuses

- Limits the database enforces by default: a read-only transaction, a statement
  timeout, a dead-client check, a row cap reported as `Truncated`, and bounded
  schema discovery.
- Classified errors with retry advice for the host agent.
- A per-step trace of each question, built from tool calls (planned; see
  [ROADMAP.md](../ROADMAP.md)).
- Evaluation of answer correctness against reference results, run through real
  host agents (planned).

## Using both

The two can run side by side in one host agent: Toolbox for broad access and
database administration, and QueryLynx for questions whose answers someone will
act on.

## Reproduce

[`docs/comparison/run.sh`](comparison/run.sh) builds QueryLynx, starts both servers
(QueryLynx as `querylynx serve` with one named connection) against a disposable
database loaded with the fleet fixture, sends the three probes, and prints one
JSON line per call. A rerun through `querylynx serve` on 2026-12-04 gave the
results above. The write probe deletes a row when a
server allows it, so reload the fixture afterwards.
