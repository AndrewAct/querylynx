# QueryLynx

Ask your database from the AI agent you already use.

QueryLynx aims to provide database understanding and controlled query execution
through MCP, across agents and database backends. Start with Postgres and useful
questions about a synthetic vehicle fleet: charging cost, trip distance, energy use.

## Status and direction

**Phase 0 is incomplete:** the implementation exists, but the first live database +
LLM run is pending. External client compatibility has not been verified.

- Implemented: Postgres `public` schema discovery, HTTP MCP executor, and an optional
  CLI with Anthropic/OpenAI generation, retries, and per-stage traces.
- Next: validate Postgres results and execution controls, then use the executor from
  Claude Code and Codex, then add one database driven by real demand.
- See [ROADMAP.md](ROADMAP.md) for acceptance criteria and [AGENTS.md](AGENTS.md)
  for durable design decisions.

## Architecture

Target workflow:

```text
Host agent (Claude Code / Codex / another compatible client)
  -> QueryLynx MCP: schema context + query execution
  -> Executor: validation + execution controls
  -> Database connector (Postgres today)
```

The host can generate SQL using its own model. That path needs no QueryLynx LLM key;
client setup and verification are the next milestone.

The existing runnable demo uses two processes:

```text
cmd/agent: CLI -> LLM table routing -> SQL generation/retries
  -> cmd/executor: MCP -> validation -> read-only transaction -> rows
```

The executor currently exposes `open_connection`, `introspect`,
`validate_and_execute`, and `close_connection`. Named connections configured outside
model-visible arguments are planned. The built-in agent remains optional; future
CLI work will reuse the same database implementation.

## Run the existing demo

Requires Go 1.25.0 or newer, `psql`, a disposable Postgres database (including
Supabase), and an Anthropic or OpenAI API key for the built-in agent.

### 1. Seed the database

Use a disposable database: the script drops/recreates the four demo tables.
Change the demo role password in `deploy/supabase/setup.sql` before seeding.

```bash
make supabase-setup SUPABASE_DB_URL="postgresql://postgres:...@host:5432/postgres"
```

The script creates `vehicles`, `charging_sessions`, `trips`,
`battery_telemetry`, and the `querylynx_ro` role.

### 2. Start executor and agent

```bash
# Terminal 1: local demo executor
EXECUTOR_ADDR=127.0.0.1:8081 make run-executor

# Terminal 2: interactive connection wizard
make run-agent
```

The wizard asks for provider, API key, model, and database connection. Use the
`querylynx_ro` connection, for example:

```text
postgresql://querylynx_ro:<password>@host:5432/postgres?sslmode=require
```

`ANTHROPIC_API_KEY` or `OPENAI_API_KEY` can prefill the key prompt.
`EXECUTOR_URL` defaults to `http://localhost:8081`.
Schema sample values are included in the built-in agent's LLM prompts.
Commands: `/tables`, `/trace`, `/exit`.

### 3. Ask and verify

- How many vehicles per model?
- Which vehicle has the highest total kWh added?
- Total charging cost per location type
- Average trip distance per model
- Which vehicle took the most trips?

Compare answers against reference SQL on the same data; a query running successfully
does not establish that it answered the question correctly.

## Execution controls and known limits

The executor validates generated queries, executes them in read-only transactions,
and sets a 10-second statement timeout. Use read-only database credentials too.
The optional agent limits the pipeline to 30 seconds and up to three attempts.

Current checks use strings/regexes, not a SQL AST. LIMIT injection is not yet a hard
row cap. The server has no application authentication or per-caller connection
isolation; the default listen address is `:8081`. Use the loopback override above
for the local demo. These gaps and regression checks are tracked in the roadmap.

## Development

```bash
make build
make vet
make lint
```

No tests are checked in yet. Focused correctness and execution-control regressions
belong in the current milestone, with reproducible checks in CI.
