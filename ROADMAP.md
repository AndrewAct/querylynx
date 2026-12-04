# QueryLynx Roadmap

Updated: 2026-10-29. This file owns milestone status and next steps.

## Direction

Give AI agents a reusable database capability through MCP: understand the schema,
write a query, and get structured results through a controlled executor.
The ambition is any database; support is earned one connector at a time.

First useful job: ask questions about a synthetic vehicle fleet—charging cost,
trip distance, energy use—from the agent you already use.

## Current position

Phase 0 is incomplete. Postgres discovery/execution, four MCP tools over HTTP,
and an optional LLM-backed CLI pipeline exist. The first live database + LLM run
is still pending; cross-client compatibility and correctness are unverified.
There are no checked-in tests or CI yet.
Design review on 2026-10-29 confirmed the existing layering is worth retaining.
`go build ./...` and `go vet ./...` passed; this establishes neither live database
behavior nor answer correctness.

## Phase 0 — Finish the Postgres slice (now)

- [ ] Make the disposable demo reproducible; establish reference SQL results and
      deterministic executor checks without an LLM key, then run the existing CLI.
- [ ] Check the five README questions against reference SQL results.
- [ ] Add focused regressions for wrong results (JOIN multiplication, NULLs,
      time boundaries) and execution controls (writes, row cap, timeout).
- [ ] Enforce a hard returned-row cap and report truncation. Cover nested LIMIT,
      LIMIT in literals, and explicitly oversized LIMIT; current regex injection
      and unbounded row accumulation do not enforce a cap.
- [ ] Bound schema discovery: current exact per-table COUNT and per-column DISTINCT
      sampling bypass the execution timeout. Make costly statistics/samples optional
      and apply an explicit discovery timeout.
- [ ] Fix failures those checks expose; record commands/results and add build,
      vet, and deterministic checks to CI.

**Done when:** another developer can reproduce the run; reference results match;
execution-control checks pass. SQL execution success alone is not correctness.

**Next action:** prepare a disposable Postgres DB and reference results for the five
questions; verify executor controls without waiting for an LLM key, then compare
the existing two-process demo's answers before adding another feature.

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

**Done when:** both clients answer the same five questions using one executor and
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
