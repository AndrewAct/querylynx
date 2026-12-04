# QueryLynx Roadmap

Updated: 2026-12-04. This file owns milestone status and next steps.

## Direction

Give AI agents a reusable database capability through MCP: understand the schema,
write a query, and get structured results through a controlled executor.
The ambition is any database; support is earned one connector at a time.

First useful job: ask questions about a synthetic vehicle fleet—charging cost,
trip distance, energy use—from the agent you already use.

## Current position

Phase 0 is incomplete. PostgreSQL discovery/execution, four MCP tools over HTTP,
and an optional LLM-backed CLI pipeline exist. A fixed fleet fixture and Go tests
cover seven reference queries, SQL repair, and basic query validation. Two of the
questions depend on table and column comments, which discovery now returns. The CI
workflow uses a fresh Postgres service for the HTTP MCP test. The hosted fixture
is loaded in `querylynx_demo`, a PostgreSQL 17 database in the separate QueryLynx
Free organization on Neon. The CLI answer comparison and client verification
are pending.

On 2026-12-04, `make check` passed and `make test-postgres` passed against local
PostgreSQL 17.2. Andrew ran the same HTTP MCP test against Neon using the read-only
DSN in `.env`. All eight subtests passed, including the five reference queries
and the read-only transaction and statement timeout settings check. To reproduce,
run `(. ./.env && QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" make test-postgres)`.
These runs used fixed SQL. The pipeline unit test uses scripted model responses.

Later on 2026-12-04, the fixture gained catalog comments, `vehicles.status`, and
`trips.energy_used`, plus two questions that need those comments. All ten subtests
passed against a fresh local PostgreSQL 17 database. The Neon demo still has the
earlier fixture, so its `make test-postgres` run fails until the demo is reloaded.

## Phase 0 — Finish the Postgres slice (now)

- [x] Add a fixed, disposable fleet fixture with reference SQL and expected
      results for the reference questions. Exercise it via HTTP MCP without an LLM key.
- [x] Add result checks for JOIN multiplication, NULLs, and time boundaries,
      and checks for SQL validation, error recovery, and transaction settings.
- [x] Run the original five reference queries against the Neon demo over HTTP MCP.
- [x] Return table and column catalog comments from schema discovery. Add two
      questions that need them: a status code and a unit (Wh) the names cannot convey.
- [ ] Reload the Neon demo with the current fixture and rerun the HTTP MCP test.
- [ ] Ask the seven questions through the existing CLI with a real LLM. Compare
      returned values with the reference answers and record the model, generated
      SQL, attempts, and results. Allow equivalent SQL that returns the expected data.
- [ ] Verify write rejection and timeout enforcement end to end.
- [ ] Enforce a hard returned-row cap and report truncation. Cover nested LIMIT,
      LIMIT in literals, and explicitly oversized LIMIT; current regex injection
      and unbounded row accumulation do not enforce a cap.
- [ ] Bound schema discovery: current exact per-table COUNT and per-column DISTINCT
      sampling bypass the execution timeout. Make costly statistics/samples optional
      and apply an explicit discovery timeout.
- [x] Define CI steps for build, vet, unit tests, and Postgres integration checks.
- [ ] Verify the workflow on GitHub and fix any failures exposed by it.

**Done when:** another developer can reproduce the run; reference results match;
execution-control checks pass. SQL execution success alone is not correctness.

**Next action:** confirm the first GitHub Actions run on the baseline PR. Reload
the Neon demo with the current fixture, then run the CLI answer comparison and
continue the remaining execution-control checks before cross-client verification.

## Phase 1 — Use it from two agents

- [ ] Configure named connections outside model-visible tool arguments; expose
      only the schema context and query tools needed for the selected connection.
      Default to loopback before external client testing; keep the initial setup
      to a configured local connection rather than a multi-tenant connection service.
- [ ] Let the host agent generate SQL; keep validation and execution in QueryLynx.
      Keep HTTP for the first integration; add STDIO if client testing calls for it.
- [ ] Document and verify the same workflow in Claude Code and Codex: discovery,
      generation, results, and recovery from a query error. Define a local access
      boundary before connecting clients; remote access needs authentication.

**Done when:** both clients answer the same seven questions using one executor and
connector implementation, with matched reference results and no QueryLynx LLM key.
Compatibility claims name the clients/configurations actually tested.

## Phase 2 — Prove a second database

Choose one backend from an actual user's query need. Add its connector and reuse
the Phase 1 workflow and result checks, adapting for dialect differences.

**Done when:** the second backend works through the same MCP tools in both clients;
backend-specific behavior stays in the connector.

## Scope discipline

The existing built-in agent is optional and can power a future standalone CLI.
Evaluation supports this product; it is not a separate Reliability Kit roadmap.
Web UI, charts, voice, SaaS, extra providers, and additional backends stay deferred
until a concrete user problem justifies them. Keep one active milestone.
Retain the existing optional pipeline, but defer embedding routing and a real intent
classifier until measurements justify them. Full-schema generation is sufficient
as a fallback for the four-table demo. Remove unsupported cost/accuracy promises
and stale phase plans from code comments when touching those modules.

## Decision record

- 2026-10-29: Prioritize MCP + executor across host agents. Retain the universal
  database ambition; prove Postgres, then two clients, then one more database.
- 2026-12-04: Use Neon for the hosted Postgres fleet demo. Use a fresh PostgreSQL
  service for each CI run, with the same fixture and reference results.
- 2026-12-04: Take table and column meaning from the database catalog, read live at
  discovery and served over MCP, instead of a hand-written description file that
  drifts from the DDL. Add a curated overlay only for a demonstrated gap, with
  checks that flag notes whose columns were dropped, renamed, or retyped.
