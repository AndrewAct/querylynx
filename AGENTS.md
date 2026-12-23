# QueryLynx project memory

## Read on entry

Read `ROADMAP.md` before planning or implementing work; it owns current status and
acceptance criteria. Read `README.md` for the existing runnable workflow.

## Durable decisions

- Product: trustworthy answers from a database over MCP, for the agent the user
  already runs. Complement general database MCP servers rather than compete on
  connector breadth: differentiate on controlled execution, catalog semantics,
  per-step traces, and answer-correctness evaluation. Add connectors one at a time.
- Distribution: a single local binary installed by brew or curl. The host agent
  launches `querylynx mcp` over stdio; HTTP `serve` is optional. There is no hosted
  service, login, or multi-tenancy. In stdio mode stdout carries protocol messages
  only; logs go to stderr or the trace file.
- The host thinks, QueryLynx records: the host agent generates SQL with its own
  model, so this path needs no QueryLynx LLM key. QueryLynx builds the step trace
  server-side from tool calls (question, chosen tables and reason, each SQL attempt,
  timings, rows, truncation, error class) and derives confidence from observed
  signals. The built-in `ask` pipeline is a frozen fallback for the CLI without a
  host; invest in it only for a demonstrated need. MCP sampling is a watch item.
- Traces live on the user's machine: daily JSONL, row count plus a small preview
  (full results opt-in), 30-day retention. Feedback is an event in the same log.
- Release gate: deterministic tests (correctness, execution controls) run in CI
  without an LLM; headless host evaluations (Claude Code, Codex) run locally before
  a release and report pass rates over repeated runs.
- Keep backend differences in connectors and client differences in integration
  configuration. Prefer standard MCP tools over required client-specific features.
- Executor enforces execution policy regardless of which model generates a query.
  Credentials stay out of model-visible tool arguments and out of host agent
  settings: tools take a connection name from local configuration, and
  `querylynx connect` stores the password by connection name in the OS keychain,
  falling back to a QueryLynx-owned owner-only file, never a database-specific
  file such as `.pgpass`. A stored password is bound to the connection string it
  was saved with and is sent to no other server, so a program that edits the
  config file cannot redirect it. Adding a database is paste and save on every
  platform; `dsn_env` stays for CI. Use a Git-ignored `.env` for demo credentials
  and the owner DSN only for setup.
- Execution controls cover both query execution and schema discovery, from one
  execution policy. Enforce result limits in code and report truncation; bound
  discovery statistics and sampling. Set the statement timeout in the database
  session so a killed client cannot leave a query running.
- Prove result correctness and execution controls with focused tests alongside
  features. Distinguish implemented code, live validation, and client verification.
- Use the same fixed fixtures (fleet, and the repair shop in its own database) in
  the Neon demo and disposable Postgres CI. Compare generated SQL results with
  reference answers. Honor ordering and ties where the question requires them,
  and keep generated SQL in the trace for diagnosis.
- Score answers strictly against the question's stated scope: an extra row the
  question excludes fails even when its value is 0. A false pass costs more than a
  false fail; prefer no data to wrong data. A complete empty result is a valid
  answer, reached by keeping the question's filters. When a result is truncated,
  the host should recover the full answer or say the data is incomplete; score
  that disclosure apart from a correct answer. Classify failures (scope, value,
  table choice, summary) from the trace rather than recording only pass or fail.
- Read schema meaning (table and column descriptions) live from the database
  catalog and serve it over MCP; do not hand-maintain a parallel description file.
- Keep the project focused on useful queries. Add a feature when it resolves a
  demonstrated problem in the active milestone; choose its smallest useful form.
- Retain the MCP → executor → connector separation. Expand routing, intent
  classification, and SQL parsing only when measured failures justify the cost;
  the small demo can supply its full schema to SQL generation.
- Blogs and evaluations grow from reproducible project work. Reliability is a
  product quality requirement, not a pivot into a separate evaluation platform.

## Maintain this memory

Record stable decisions here and progress in `ROADMAP.md`; keep setup in `README.md`.
Record every database test run, its result, and how to repeat it in
`docs/test-runs.md`; take compatibility claims in the README from there.
Replace stale statements rather than appending session transcripts. Use independent
code and public/synthetic data for public artifacts; keep workplace details out.
