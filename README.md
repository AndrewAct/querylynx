# QueryLynx

[![CI](https://github.com/AndrewAct/querylynx/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AndrewAct/querylynx/actions/workflows/ci.yml)

Ask your database from the AI agent you already use, and get answers you can trust. QueryLynx gives agents catalog-sourced schema meaning and SQL execution whose limits the database enforces, over MCP, starting with PostgreSQL. It complements general database MCP servers; see [how it compares to MCP Toolbox for Databases](docs/comparison-mcp-toolbox.md).

[Quickstart](#quickstart) · [Architecture](#architecture) · [Development](#development) · [Roadmap](ROADMAP.md)

**Current milestone:** verify Postgres query results and execution controls. The HTTP MCP executor and optional CLI are implemented. A local binary for Claude Code and Codex is tracked in [Phase 1](ROADMAP.md#phase-1--local-binary-in-two-agents).

## Quickstart

Run seven reference queries against a synthetic EV fleet over HTTP MCP. You'll need Go 1.25+, `psql`, and an empty Postgres database. Use [Neon](https://neon.com/docs/connect/connect-from-any-app) for a hosted demo. An empty local Postgres database works with the same fixture. This check needs no LLM key.

### 1. Load the sample fleet

If your `.env` already has a working `QUERYLYNX_TEST_DSN` for a seeded database, go to [Verify the results](#2-verify-the-results).

Create a dedicated Neon project for the demo and copy the **direct** connection string for its database owner from **Connect**. From the repository root, initialize the local configuration file:

```bash
(umask 077; test -e .env || cp .env.example .env)
```

Set `QUERYLYNX_SEED_DSN` in `.env` to the owner URI in single quotes, keeping the TLS settings Neon provides. Git ignores `.env`. Then run:

```bash
(
  . ./.env
  psql "$QUERYLYNX_SEED_DSN" -X -v ON_ERROR_STOP=1 -f internal/executor/testdata/fleet.sql
)
```

The [fixture](internal/executor/testdata/fleet.sql) creates three tables and the read-only role `querylynx_test_ro`. Load it into an empty demo database where that role has yet to be created. Its table and column comments define units and status codes; schema discovery returns them as descriptions.

For Neon, initialize the role with a temporary password through `psql`:

```bash
(
  . ./.env
  temporary_password=$(openssl rand -hex 32) &&
  printf "ALTER ROLE querylynx_test_ro PASSWORD '%s';\n" "$temporary_password" |
    psql "$QUERYLYNX_SEED_DSN" -X -v ON_ERROR_STOP=1
)
```

Reset the temporary password in the Neon Console under **Roles** and use the resulting password in step 2. For local Postgres, set the role password interactively with `psql "$QUERYLYNX_SEED_DSN" -X -c '\password querylynx_test_ro'`. [Neon password setup](https://neon.com/docs/manage/roles#set-a-first-password-on-a-role-created-with-sql)

### 2. Verify the results

Set `QUERYLYNX_TEST_DSN` in `.env` to the connection string for `querylynx_test_ro` on the same endpoint and database. Use the reader password you just set, URL-encoded where needed.

```bash
(
  . ./.env
  QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" make test-postgres
)
```

The test starts the executor on loopback, discovers the schema, and checks exact results over MCP. A successful run ends with `PASS`.

| Ask about the fleet | Expected answer |
| --- | --- |
| How many vehicles per model? | Model 3: 2, Model S: 1, Model Y: 1 |
| Which vehicle added the most energy across charging sessions? | `FLEET-01`, 65 kWh |
| What was the charging cost per location type? | Home: $7.75, public: $5.10, supercharger: $24.00 |
| What was the average trip distance per model? | Model 3: 45 km, Model Y: 30 km |
| Which vehicle took the most trips? | `FLEET-01`, 3 trips |
| Which vehicle is in maintenance? | `FLEET-03` (status code 2, defined by a column comment) |
| How much battery energy did each vehicle use on trips? | `FLEET-01`: 13.5 kWh, `FLEET-02`: 14.4 kWh, `FLEET-03`: 9 kWh (stored in Wh) |

### 3. Ask in plain English with the optional CLI

The CLI uses an Anthropic or OpenAI model to generate SQL. Set the corresponding `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` to prefill the wizard, or enter the key when prompted.

```bash
# Terminal 1
EXECUTOR_ADDR=127.0.0.1:8081 make run-executor

# Terminal 2
EXECUTOR_URL=http://127.0.0.1:8081 make run-agent
```

Choose Postgres and paste the read-only URI from step 2. Ask one of the questions above. Use `/tables` to see the discovered schema, `/trace` to see the pipeline stages, and `/exit` to close the session. The CLI includes schema sample values in model prompts, so use the synthetic data for this demo.

The [original larger fleet dataset](deploy/supabase/setup.sql) is still available for the original Supabase demo. It includes battery telemetry and recreates its tables when run.

## Architecture

```text
CLI or MCP host → HTTP MCP tools → Executor → Postgres connector
```

| Module | Responsibility |
| --- | --- |
| [MCP tools](internal/executor/mcpserver.go) | Open or close a connection, discover its schema with catalog descriptions, and execute a query. The tool inputs and outputs are defined in [protocol](internal/executor/protocol/protocol.go). |
| [Executor](internal/executor/service.go) and [Postgres connector](internal/connector/postgres/postgres.go) | Manage connections, validate SQL, and return structured rows from a read-only transaction. The database enforces the statement timeout (default 30s; override with `QUERYLYNX_STATEMENT_TIMEOUT`) and stops queries whose client disappears. Results are capped at 1,000 rows with a `Truncated` flag, whatever LIMIT the SQL contains. Failures come back as classified errors with retry advice. |
| [Optional agent](internal/agent/pipeline.go) | Route a question to relevant tables, generate and repair SQL, and record a trace. Tests can replace the model and executor through their Go interfaces. |

Keep the current HTTP server on loopback for the demo. Named connections, remote access controls, and cheaper schema discovery are tracked in the [roadmap](ROADMAP.md).

## Development

```bash
make check         # build, vet, and unit tests without a database or LLM key
make test-postgres # HTTP MCP, execution-control, and cancellation checks against QUERYLYNX_TEST_DSN
```

[GitHub Actions](.github/workflows/ci.yml) runs both on pull requests and pushes to `main`. The Postgres check uses a fresh PostgreSQL 17 service container with the same fixture as the quickstart. See [AGENTS.md](AGENTS.md) for shared project decisions and [ROADMAP.md](ROADMAP.md) for milestone acceptance criteria.
