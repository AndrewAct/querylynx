# QueryLynx/灵询

[![CI](https://github.com/AndrewAct/querylynx/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/AndrewAct/querylynx/actions/workflows/ci.yml)

Ask your database from the AI agent you already use, and get answers you can trust. QueryLynx gives agents catalog-sourced schema meaning and SQL execution whose limits the database enforces, over MCP, starting with PostgreSQL. It complements general database MCP servers; see [how it compares to MCP Toolbox for Databases](docs/comparison-mcp-toolbox.md).

[Quickstart](#quickstart) · [Use it from your agent](#use-it-from-your-agent) · [Architecture](#architecture) · [Development](#development) · [Roadmap](ROADMAP.md)

**Current milestone:** verify Postgres query results and execution controls. One `querylynx` binary adds databases with `querylynx connect`, keeping each password out of every config file; serves MCP over stdio (`querylynx mcp`) or HTTP (`querylynx serve`) for the connections it added; checks them with `querylynx doctor`; and keeps the optional `ask` CLI. Verification in Claude Code and Codex is tracked in [Phase 1](ROADMAP.md#phase-1--local-binary-in-two-agents).

## Quickstart

Run seven reference queries against a synthetic EV fleet over HTTP MCP, then add a repair-shop database for a question that needs both. You'll need Go 1.25+, `psql`, and an empty Postgres database. Use [Neon](https://neon.com/docs/connect/connect-from-any-app) for a hosted demo. An empty local Postgres database works with the same fixture. This check needs no LLM key.

If your shell says `command not found: psql`, the PostgreSQL installer from postgresql.org puts it in `/Library/PostgreSQL/17/bin` on macOS, outside `PATH`. Add that folder to `PATH`, or run `brew install libpq` and follow its instructions.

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

### What QueryLynx connects with

QueryLynx needs a **Postgres connection string** (also called a DSN or database URI), with a user and password:

```text
postgresql://USER:PASSWORD@HOST:5432/DATABASE?sslmode=require
```

It does not accept API keys, project URLs, or access tokens, such as Supabase's `SUPABASE_URL`, publishable key, or secret key. Those are for a provider's web API, not for the database.

| Provider | Where to find it |
| --- | --- |
| Neon | **Connect** in the project dashboard; choose the role and database |
| Supabase | **Connect** at the top of the project, then **Session pooler** (port 5432) or **Transaction pooler** (port 6543). For your own role, write the user as `ROLE.PROJECT_REF` |

- URL-encode special characters in the password; `@` becomes `%40`.
- Use a role that can only read the tables you want to ask about. The owner's connection string works, and queries still run read-only, but your agent can then query everything the owner can read, including Supabase's `auth` tables, which `introspect` does not list.
- `introspect` sends your agent up to five sample values per column, only for columns whose values repeat, such as a status or a currency. It skips columns where every value is different, such as emails and password hashes.

### 3. Connect the demo database

Tools take a connection name, never a connection string. Build the binary:

```bash
make binary
```

Then add the demo database under the name `fleet`. When asked, paste the reader connection string, `QUERYLYNX_TEST_DSN` from `.env`; the prompt does not show it. On macOS, this block copies it without displaying it and then starts `connect`. The copy runs last, right before `connect` asks, because copying the commands from this page replaces the clipboard. `connect` starts only if the copy succeeded, so a missing value cannot leave an older connection string on the clipboard to be pasted:

```bash
(
  . ./.env
  : "${QUERYLYNX_TEST_DSN:?set QUERYLYNX_TEST_DSN in .env first}"
  printf %s "$QUERYLYNX_TEST_DSN" | pbcopy
) && bin/querylynx connect fleet
```

Afterwards clear the clipboard with `pbcopy < /dev/null`. For the description, type `Synthetic EV fleet: vehicles, charging sessions, trips`; agents read it in the tool descriptions.

`connect` checks the connection before it saves anything: it connects, reports the server and role, warns when the role could change data, and counts how many tables and columns the catalog describes. The fixture's reader role reports `the role cannot change data`. Then it writes the connection without its password to `~/.config/querylynx/config.json`, keeps the password apart ([where passwords go](#where-passwords-go)), and offers to register QueryLynx with Claude Code and Codex ([use it from your agent](#use-it-from-your-agent)). Run the same checks again at any time with `bin/querylynx doctor`.

### 4. Add a second database: the repair shop

The repair shop is a separate database with its own read-only role, `querylynx_shop_ro`. Its tickets name vehicles by VIN, so a question such as "what will the open repairs on the vehicle in maintenance cost?" needs both databases: the fleet says which vehicle is in maintenance, and the shop holds that vehicle's tickets. Each database answers only through its own connection.

Create the database on the same Neon branch with the owner URI:

```bash
(
  . ./.env
  psql "$QUERYLYNX_SEED_DSN" -X -v ON_ERROR_STOP=1 -c 'CREATE DATABASE querylynx_shop'
)
```

Set `QUERYLYNX_SHOP_SEED_DSN` in `.env` to the owner URI with `querylynx_shop` in place of the database name in its path. An empty value would make `psql` try a local server (`connection to server on socket ... failed`), so the next block stops first. Then load the [fixture](internal/executor/testdata/shop.sql) and give the reader a temporary password:

```bash
(
  . ./.env
  : "${QUERYLYNX_SHOP_SEED_DSN:?set QUERYLYNX_SHOP_SEED_DSN in .env first}"
  psql "$QUERYLYNX_SHOP_SEED_DSN" -X -v ON_ERROR_STOP=1 -f internal/executor/testdata/shop.sql &&
  temporary_password=$(openssl rand -hex 32) &&
  printf "ALTER ROLE querylynx_shop_ro PASSWORD '%s';\n" "$temporary_password" |
    psql "$QUERYLYNX_SHOP_SEED_DSN" -X -v ON_ERROR_STOP=1
)
```

As for the fleet reader, reset the password of `querylynx_shop_ro` in the Neon Console under **Roles**. Set `QUERYLYNX_SHOP_TEST_DSN` in `.env` to the connection string for `querylynx_shop_ro` and the database `querylynx_shop`; in the Console's **Connect** dialog, choose that role and database. Its comments define the two traps: a ticket is open while `closed_at` is NULL, and `estimate_cents` is in cents.

To reload the shop after the fixture changes:

```bash
(
  . ./.env
  { echo 'begin;'
    echo 'drop table public.repair_tickets;'
    cat internal/executor/testdata/shop.sql
  } | psql "$QUERYLYNX_SHOP_SEED_DSN" -X -v ON_ERROR_STOP=1
)
```

Run the tests with both databases. Besides the fleet checks, they check the shop's reference answers and answer one question from both databases in a single `querylynx mcp` session, recorded under one trace ID:

```bash
(
  . ./.env
  QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" QUERYLYNX_SHOP_TEST_DSN="$QUERYLYNX_SHOP_TEST_DSN" make test-postgres
)
```

| Ask across both databases | Expected answer |
| --- | --- |
| What will the open repairs on the vehicle in maintenance cost? | `FLEET-03`: $1,975.00 over two open tickets, battery $1,850.00 and software $125.00 |

A closed tires ticket for `FLEET-03`, an open ticket for `FLEET-01` (in service), and one for the walk-in `WALKIN-17` are out of scope. Counting the closed ticket gives $2,615.00; reading cents as dollars gives $197,500.

Add the shop under the name `shop`, the same way as the fleet. On macOS:

```bash
(
  . ./.env
  : "${QUERYLYNX_SHOP_TEST_DSN:?set QUERYLYNX_SHOP_TEST_DSN in .env first}"
  printf %s "$QUERYLYNX_SHOP_TEST_DSN" | pbcopy
) && bin/querylynx connect shop
```

For the description, type `Repair shop: repair tickets by VIN, for fleet vehicles and walk-ins`. The checks should end with `discovered 1 table and 6 columns ...; the catalog describes 1 of the tables and 5 of the columns`. A host that is already registered says so; the shop appears in its next session. Clear the clipboard with `pbcopy < /dev/null`.

### 5. Ask in plain English with the optional CLI

The built-in pipeline uses an Anthropic or OpenAI model to generate SQL. Set `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` to prefill the prompt, or enter the key when asked.

```bash
bin/querylynx ask
```

Ask one of the questions above. Use `/tables` to see the discovered schema, `/trace` to see the pipeline stages, and `/exit` to close the session. The CLI includes schema sample values in model prompts, so use the synthetic data for this demo.

The [original larger fleet dataset](deploy/supabase/setup.sql) is still available for the original Supabase demo. It includes battery telemetry and recreates its tables when run.

## Use it from your agent

A host agent launches `querylynx mcp` and writes the SQL with its own model, so this path needs no QueryLynx LLM key. After saving a connection, `connect` offers to register the binary with each host it finds: Claude Code at user scope, so every folder sees it, and Codex. Accept, then start a new agent session, because hosts load MCP servers only when a session starts. Check with `claude mcp list` and `codex mcp list`.

The registration runs `bin/querylynx mcp` and holds no environment values. The password stays where `connect` put it, so neither `~/.claude.json` nor `~/.codex/config.toml` contains it. When a host already has a `querylynx` registration, `connect` shows it and replaces it, and says when it stores environment values that may hold a password. When its input is not a terminal, `connect` prints the registration commands instead of running them.

Add each database with `bin/querylynx connect NAME`; it appears in a host's next session. `bin/querylynx disconnect NAME` removes a connection and its password. To check a host step by step on two questions that need the catalog, follow the [host walkthrough](docs/host-walkthrough.md).

### Where passwords go

| Where `connect` runs | Where the password goes | Who can read it |
| --- | --- | --- |
| macOS | The login keychain, under the connection name | The `querylynx` binary that stored it, without a prompt. Any other program, including a rebuilt `querylynx`, gets a system prompt first. Choose **Always Allow** only right after you rebuilt it yourself, then run `bin/querylynx doctor` once so the prompt does not interrupt an agent session; choose **Deny** whenever an agent session is running. |
| Linux and other systems without a supported keychain, or with `--password-store file` | `~/.config/querylynx/secrets.json` (in `$XDG_CONFIG_HOME/querylynx` when that is set), owner-only | Your user account, including any program it runs. On Linux and macOS, QueryLynx refuses the file if other users can open it. |

There is one password store per user, whichever config file names the connection, so a config file kept in a project never draws passwords into that project.

Each password is stored with the connection string it was saved for, and QueryLynx sends it to no other server. If the connection string in the config file changes, whoever changed it, QueryLynx refuses to connect until you run `connect` again. A program that can edit your config file, or start `querylynx` with another one, therefore cannot have QueryLynx log in to a server of its choosing.

QueryLynx cannot stop a program that runs as you from reading what you can read: the password file, or a `.env` holding a connection string. Run agents in a folder without such files, and connect with a read-only role, which limits what a leaked password can do.

### Config file

`connect` writes the config file. To write it yourself, for example in CI:

```json
{
  "connections": {
    "fleet": {
      "dsn": "postgresql://querylynx_test_ro@ep-example.us-east-2.aws.neon.tech/querylynx_demo?sslmode=require",
      "password_from": "keychain",
      "description": "Synthetic EV fleet: vehicles, charging sessions, trips"
    },
    "analytics": {
      "dsn_env": "ANALYTICS_RO_DSN",
      "description": "Read replica of the product analytics database"
    }
  }
}
```

- `dsn` is a connection string without a password; QueryLynx refuses one that contains a password.
- `password_from` names the store that holds the password under the connection name: `keychain` or `file`. Without it, Postgres authenticates through `~/.pgpass`, `PGPASSWORD`, or the server's own rules.
- `dsn_env` names an environment variable that holds the whole connection string, for CI and scripts. Whatever launches `querylynx` needs that variable, so a host registration that sets it stores the password in the host's settings. The tests use [config.example.json](config.example.json), which reads `QUERYLYNX_TEST_DSN`.
- `description` appears in the tool descriptions, so the agent knows which connection to use. To change it without pasting the connection string again, run `querylynx connect --description "..." NAME`; agents see it in their next session.

Use a read-only role; `connect` and `doctor` tell you whether yours is.

## Architecture

```text
Host agent (stdio) or HTTP client or ask CLI → MCP tools → Executor → Postgres connector
                                                               ↑
                              named connections from the config file,
                              passwords from the keychain, the password file, or the environment
```

| Module | Responsibility |
| --- | --- |
| [Command](cmd/querylynx) | One binary: `connect` and `disconnect` (add or remove a database and register hosts), `mcp` (stdio, launched by a host agent; stdout carries protocol messages only), `serve` (Streamable HTTP, loopback by default), `doctor`, and `ask`. |
| [Config](internal/config/config.go) and [password stores](internal/secret) | Named connections. A connection string comes from `dsn` plus the password from the store `password_from` names (the macOS keychain or an owner-only file), or whole from the variable named by `dsn_env`. |
| [MCP tools](internal/executor/mcpserver.go) | `introspect` (schema with catalog descriptions) and `validate_and_execute`, each taking a connection name. The tool descriptions list the configured connections. Inputs and outputs are defined in [protocol](internal/executor/protocol/protocol.go). |
| [Executor](internal/executor/service.go) and [Postgres connector](internal/connector/postgres/postgres.go) | Manage connections, validate SQL, and return structured rows from a read-only transaction. The database enforces the statement timeout (default 30s; override with `QUERYLYNX_STATEMENT_TIMEOUT`) and stops queries whose client disappears. Results are capped at 1,000 rows with a `Truncated` flag, whatever LIMIT the SQL contains. Failures come back as classified errors with retry advice. |
| [Optional agent](internal/agent/pipeline.go) | Route a question to relevant tables, generate and repair SQL, and record a trace. `ask` reaches the executor through an in-process MCP connection, so its queries cross the same tool boundary. Tests can replace the model and executor through their Go interfaces. |

`querylynx serve` has no authentication; keep it on loopback.

## Development

### The store and advertising fixture

A third fixture database covers what the fleet and shop do not: UUID keys, several currencies, partial refunds, a view, and a second schema. [store.sql](internal/executor/testdata/store.sql) puts an online store in `public`, and [ads.sql](internal/executor/testdata/ads.sql) adds its advertising data in `ads`. To load it, create a database `querylynx_store` as in [step 4](#4-add-a-second-database-the-repair-shop), set `QUERYLYNX_STORE_SEED_DSN` in `.env`, and run:

```bash
(
  . ./.env
  : "${QUERYLYNX_STORE_SEED_DSN:?set QUERYLYNX_STORE_SEED_DSN in .env first}"
  psql "$QUERYLYNX_STORE_SEED_DSN" -X -v ON_ERROR_STOP=1 -f internal/executor/testdata/store.sql -f internal/executor/testdata/ads.sql
)
```

Then set a password for `querylynx_store_ro` and put its connection string in `QUERYLYNX_STORE_TEST_DSN`.

| Ask about the store | Expected answer | Common mistake |
| --- | --- | --- |
| What are net sales per currency? | EUR 45, JPY 13,500, USD 130 | USD 235: counts pending and cancelled orders |
| What are gross sales and refunds per currency? | EUR 130.50 and 85.50, JPY 13,500 and 0, USD 165 and 35 | USD 285 gross: an order with two refunds is counted twice |
| What is each campaign's click-through rate? | Brand search 2.5%, Winter video 0.2%, Retargeting 2%, Spring launch none | Brand search 3.33%: averages the daily rates |
| How much did we spend on ads per channel? | Display $5.25, search $60.00, video $40.50 | Reads millionths of a dollar as dollars |
| What net dollar sales does each campaign get by last click? | Brand search $85, Retargeting $45 | $260 in total: counts both attribution models |

### Commands

```bash
make check         # build, vet, and unit tests without a database or LLM key
make test-postgres # stdio and HTTP MCP, execution-control, cancellation, and doctor checks against QUERYLYNX_TEST_DSN; with QUERYLYNX_SHOP_TEST_DSN, also the shop and two-database checks; with QUERYLYNX_STORE_TEST_DSN, also the store and advertising checks
scripts/test-local-postgres.sh # the same checks on a throwaway local server with every fixture; needs PG_BIN
make binary        # build bin/querylynx
CGO_ENABLED=0 make check  # build as on Linux, without the macOS keychain: connect uses the password file
```

[GitHub Actions](.github/workflows/ci.yml) runs both on pull requests and pushes to `main`. The Postgres check runs on PostgreSQL 15 to 18, each in a fresh service container with the quickstart fixtures and the store above. [Test runs](docs/test-runs.md) records which databases passed and how to repeat each run. See [AGENTS.md](AGENTS.md) for shared project decisions and [ROADMAP.md](ROADMAP.md) for milestone acceptance criteria.

## License

[Apache License 2.0](LICENSE)
