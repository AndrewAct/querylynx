# QueryLynx project memory

## Read on entry

Read `ROADMAP.md` before planning or implementing work; it owns current status and
acceptance criteria. Read `README.md` for the existing runnable workflow.

## Durable decisions

- Product: reusable database understanding and query execution over MCP, usable
  from different AI agents. Long-term ambition: any DB through implemented connectors.
- Near-term default: the host agent generates SQL; QueryLynx supplies schema context,
  validation, controlled execution, and structured results. This path needs no
  QueryLynx LLM key. A natural-language `ask` tool is optional, not a prerequisite.
- Preserve the existing LLM pipeline for optional built-in orchestration and a
  future standalone CLI. Share database logic across entry points.
- Keep backend differences in connectors and client differences in integration
  configuration. Prefer standard MCP tools over required client-specific features.
- Executor enforces execution policy regardless of which model generates a query.
  Use a Git-ignored `.env` for demo credentials and pass the read-only DSN to
  runtime and tests. Use the owner DSN for setup. Aim for named connections.
- Execution controls cover both query execution and schema discovery. Enforce
  result limits in code and report truncation; bound discovery statistics and sampling.
- Prove result correctness and execution controls with focused tests alongside
  features. Distinguish implemented code, live validation, and client verification.
- Use the same fixed fleet fixture in the Neon demo and disposable Postgres CI.
  Compare generated SQL results with reference answers. Honor ordering and ties
  where the question requires them, and keep generated SQL in the trace for diagnosis.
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
Replace stale statements rather than appending session transcripts. Use independent
code and public/synthetic data for public artifacts; keep workplace details out.
