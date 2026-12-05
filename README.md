# QueryLynx

[![CI](https://github.com/AndrewAct/querylynx/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AndrewAct/querylynx/actions/workflows/ci.yml)

Ask your database from the AI agent you already use, and get answers you can trust. QueryLynx gives agents catalog-sourced schema meaning and SQL execution whose limits the database enforces, over MCP, starting with PostgreSQL. It complements general database MCP servers; see [how it compares to MCP Toolbox for Databases](docs/comparison-mcp-toolbox.md).

[Quickstart](#quickstart) · [Use it from your agent](#use-it-from-your-agent) · [Architecture](#architecture) · [Development](#development) · [Roadmap](ROADMAP.md)

**Current milestone:** verify Postgres query results and execution controls. One `querylynx` binary serves MCP over stdio (`querylynx mcp`) or HTTP (`querylynx serve`) for connections named in a local config file, checks them with `querylynx doctor`, and keeps the optional `ask` CLI. Verification in Claude Code and Codex is tracked in [Phase 1](ROADMAP.md#phase-1--local-binary-in-two-agents).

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

The [fixture](internal/executor/testdata/fleet.sql) creates three tables and, if it does not exist yet, the read-only role `querylynx_test_ro`. Load it into an empty demo database. Its table and column comments define units and status codes; schema discovery returns them as descriptions.

To reload a demo database after the fixture changes, drop its three tables and load the fixture in one transaction, so a failure leaves the old tables in place. The reader role and its password are kept, so `QUERYLYNX_TEST_DSN` stays valid:

```bash
(
  . ./.env
  { echo 'begin;'
    echo 'drop table public.trips, public.charging_sessions, public.vehicles;'
    cat internal/executor/testdata/fleet.sql
  } | psql "$QUERYLYNX_SEED_DSN" -X -v ON_ERROR_STOP=1
)
```

psql warns that a transaction is already in progress; the fixture's own `commit` ends it.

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

The tests run `querylynx mcp` over stdio and the executor over HTTP, discover the schema, and check exact results over MCP. A successful run ends with `PASS`.

| Ask about the fleet | Expected answer |
| --- | --- |
| How many vehicles per model? | Model 3: 2, Model S: 1, Model Y: 1 |
| Which vehicle added the most energy across charging sessions? | `FLEET-01`, 65 kWh |
| What was the charging cost per location type? | Home: $7.75, public: $5.10, supercharger: $24.00 |
| What was the average trip distance per model? | Model 3: 45 km, Model Y: 30 km |
| Which vehicle took the most trips? | `FLEET-01`, 3 trips |
| Which vehicle is in maintenance? | `FLEET-03` (status code 2, defined by a column comment) |
| How much battery energy did each vehicle that took a trip use? | `FLEET-01`: 13.5 kWh, `FLEET-02`: 14.4 kWh, `FLEET-03`: 9 kWh (stored in Wh) |

### 3. Check the connection

QueryLynx reads named connections from a config file. Tools take a connection name; the connection string stays in your environment, never in a tool call. Build the binary and check the demo connection, which reads `QUERYLYNX_TEST_DSN`:

```bash
make binary
(
  . ./.env && export QUERYLYNX_TEST_DSN
  bin/querylynx doctor --config config.example.json
)
```

`doctor` connects, reports the server and role, warns when the role could change data, and counts how many tables and columns the catalog describes. The fixture's reader role reports `the role cannot change data`.

### 4. Ask in plain English with the optional CLI

The built-in pipeline uses an Anthropic or OpenAI model to generate SQL. Set `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` to prefill the prompt, or enter the key when asked.

```bash
(
  . ./.env && export QUERYLYNX_TEST_DSN
  bin/querylynx ask --config config.example.json
)
```

Ask one of the questions above. Use `/tables` to see the discovered schema, `/trace` to see the pipeline stages, and `/exit` to close the session. The CLI includes schema sample values in model prompts, so use the synthetic data for this demo.

The [original larger fleet dataset](deploy/supabase/setup.sql) is still available for the original Supabase demo. It includes battery telemetry and recreates its tables when run.

## Use it from your agent

A host agent launches `querylynx mcp` and writes the SQL with its own model, so this path needs no QueryLynx LLM key. These commands register the binary built above from the repository root; replace the path with your own. Each host stores the `--env` value, password included, in its local configuration, and `claude mcp get` prints it. The commands load `.env` themselves and stop if `QUERYLYNX_TEST_DSN` is empty, so the host never registers a blank connection string. To check a host step by step on two questions that need the catalog, follow the [host walkthrough](docs/host-walkthrough.md).

```bash
# Claude Code
(
  . ./.env
  : "${QUERYLYNX_TEST_DSN:?set QUERYLYNX_TEST_DSN in .env first}"
  claude mcp add querylynx -e QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" -- \
    "$PWD/bin/querylynx" mcp --config "$PWD/config.example.json"
)

# Codex
(
  . ./.env
  : "${QUERYLYNX_TEST_DSN:?set QUERYLYNX_TEST_DSN in .env first}"
  codex mcp add querylynx --env QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" -- \
    "$PWD/bin/querylynx" mcp --config "$PWD/config.example.json"
)
```

For your own databases, write `~/.config/querylynx/config.json` (the default location):

```json
{
  "connections": {
    "analytics": {
      "dsn_env": "ANALYTICS_RO_DSN",
      "description": "Read replica of the product analytics database"
    },
    "local": { "dsn": "postgres://reader@localhost:5432/app" }
  }
}
```

`dsn_env` names the variable holding a connection string with a password. `dsn` holds one without a password and is refused if it contains one; Postgres then authenticates through `~/.pgpass` or `PGPASSWORD`. The description appears in the tool descriptions, so the agent knows which connection to use. Use a read-only role; `querylynx doctor` tells you whether yours is.

## Architecture

```text
Host agent (stdio) or HTTP client or ask CLI → MCP tools → Executor → Postgres connector
                                                    ↑
                            named connections from the config file; secrets from the environment
```

| Module | Responsibility |
| --- | --- |
| [Command](cmd/querylynx) | One binary: `mcp` (stdio, launched by a host agent; stdout carries protocol messages only), `serve` (Streamable HTTP, loopback by default), `doctor`, and `ask`. |
| [Config](internal/config/config.go) | Named connections. A connection string comes from the variable named by `dsn_env`, or from `dsn` when it has no password. |
| [MCP tools](internal/executor/mcpserver.go) | `introspect` (schema with catalog descriptions) and `validate_and_execute`, each taking a connection name. The tool descriptions list the configured connections. Inputs and outputs are defined in [protocol](internal/executor/protocol/protocol.go). |
| [Executor](internal/executor/service.go) and [Postgres connector](internal/connector/postgres/postgres.go) | Manage connections, validate SQL, and return structured rows from a read-only transaction. The database enforces the statement timeout (default 30s; override with `QUERYLYNX_STATEMENT_TIMEOUT`) and stops queries whose client disappears. Results are capped at 1,000 rows with a `Truncated` flag, whatever LIMIT the SQL contains. Failures come back as classified errors with retry advice. |
| [Optional agent](internal/agent/pipeline.go) | Route a question to relevant tables, generate and repair SQL, and record a trace. `ask` reaches the executor through an in-process MCP connection, so its queries cross the same tool boundary. Tests can replace the model and executor through their Go interfaces. |

`querylynx serve` has no authentication; keep it on loopback.

## Development

```bash
make check         # build, vet, and unit tests without a database or LLM key
make test-postgres # stdio and HTTP MCP, execution-control, cancellation, and doctor checks against QUERYLYNX_TEST_DSN
make binary        # build bin/querylynx
```

[GitHub Actions](.github/workflows/ci.yml) runs both on pull requests and pushes to `main`. The Postgres check uses a fresh PostgreSQL 17 service container with the same fixture as the quickstart. See [AGENTS.md](AGENTS.md) for shared project decisions and [ROADMAP.md](ROADMAP.md) for milestone acceptance criteria.
