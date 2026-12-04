# QueryLynx project memory

## Read on entry

Read `ROADMAP.md` before planning or implementing work; it owns current status and
acceptance criteria. Read `README.md` for the existing runnable workflow.

## Durable decisions — 2026-10-29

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
  Keep credentials in configuration; aim for named connections in query tools.
- Execution controls cover both query execution and schema discovery. Enforce
  result limits in code and report truncation; bound discovery statistics and sampling.
- Prove result correctness and execution controls with focused tests alongside
  features. Distinguish implemented code, live validation, and client verification.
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
