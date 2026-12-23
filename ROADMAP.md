# QueryLynx Roadmap

Updated: 2026-12-23. This file owns milestone status and next steps.

## Direction

Give the agent a user already runs (Claude Code, Codex) answers from a database
that the user can trust: catalog-sourced schema meaning, controlled read-only
execution, a per-step trace of every question, and answer-correctness evaluation.
QueryLynx complements general database MCP servers instead of competing on
connector breadth; support for a database is earned one connector at a time.

It ships as a local binary. The host agent launches it over stdio and writes the
SQL with its own model; QueryLynx records each step. Nothing is hosted.

First useful job: ask questions about a synthetic vehicle fleet—charging cost,
trip distance, energy use—from the agent you already use.

## Current position

Phase 0 is incomplete. PostgreSQL discovery/execution, a single `querylynx`
binary serving two MCP tools over stdio or HTTP for named connections, and an
optional LLM-backed CLI pipeline exist. A fixed fleet fixture and Go tests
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
passed against a fresh local PostgreSQL 17 database.

Also on 2026-12-04, one `connector.ExecutionPolicy` replaced the hard-coded limits
(statement and discovery timeouts default to 30s, set in the database session).
Failures are classified (`timeout`, `canceled`, `rejected`, `read_only_violation`,
`query_error`, `connection_error`) and reach MCP clients as structured errors with
`retryable` and `hint`; the `ask` pipeline no longer regenerates after a
non-retryable error. Against local PostgreSQL 17, a canceled caller's query left
`pg_stat_activity` within 0.1s. A SIGKILLed client's query kept running past 3s
until `client_connection_check_interval` was set; with it, the query stopped in 1.0s.
A DELETE inside a CTE passed the guard and was refused by the database.

The regex LIMIT injection is gone. Execute wraps the query as a subquery under
`LIMIT RowCap+1` and reports `Truncated`, so a LIMIT in a literal, a subquery, a
CTE, or an oversized LIMIT no longer bypasses the cap (each returned 4,000–5,000
rows with a cap of 10 before the change). A server-side cursor was tried first and
dropped: identical FETCH text let pgx reuse a stale result description, and
`pg_stat_activity` showed the FETCH instead of the query.

Later on 2026-12-04, `cmd/agent` and `cmd/executor` became one `querylynx` binary
(`mcp`, `serve`, `doctor`, `ask`). Tools take a connection name from a JSON config
file; the connection string comes from the variable named by `dsn_env`, or from
`dsn` only when it holds no password. `open_connection` and `close_connection`
are gone, so no tool argument carries a DSN. A test drives `querylynx mcp` over
real pipes, including failing calls, and fails on any stdout line that is not
JSON-RPC; it went red when a stray print was added. Against local PostgreSQL 17,
`doctor` reported no write access for the fixture reader, warned for a DML-granted
role and for a superuser, and failed clearly for an unset variable and an
unreachable host. The Toolbox comparison rerun through `querylynx serve` gave the
same results.

On 2026-12-05, a review of the 12 commits of 2026-12-04 found three defects on the
path to a real host, now fixed. A DSN parse error could carry a `?password=` value
into the MCP tool result (pgx redacts only a URI's user-info password); every
password the DSN carries is now removed from open errors in `registry.New`, and a
stdio test checks the whole stdout transcript and stderr for three fake passwords.
A positive timeout under 1ms became 0 ms, which Postgres reads as "no timeout";
timeouts must now be whole milliseconds from 1ms to the Postgres maximum. The
README host registration expanded `QUERYLYNX_TEST_DSN` from a shell that never
loaded `.env`; it now loads `.env` and stops on an empty value.

Also on 2026-12-05, the Neon demo was reloaded with the current fixture in one
transaction (drop the three tables, load the fixture); the fixture now creates
the reader role only if missing, so its password and `.env` stayed valid. Before
the reload, the Neon rows matched the earlier fixture row for row (compared in
UTC). `make check` passed, and `make test-postgres` passed all 24 subtests both
against a fresh local PostgreSQL 17.2 cluster and against Neon (PostgreSQL 17.12).
`doctor` on Neon reported a read-only role and catalog descriptions for 3 of 3
tables and 9 of 14 columns.

First host smoke test, 2026-12-05, against Neon from an empty folder: all four
answers (two questions, two hosts) passed through QueryLynx under strict scoring.
Both hosts called `introspect` before `validate_and_execute`, queried
`status = 2`, and divided `energy_used` by 1000; neither listed `FLEET-04`.
Claude Code 2.1.337 (claude-opus-5-5, auto mode) cited the column description and
said why `FLEET-04` was left out; both questions ran in one session, so the
second reused the first's schema. Codex 0.174.0 (gpt-6.2-sol, max effort) ran each
question in a new session, approved call by call; its energy query read
`FROM trips LEFT JOIN vehicles`, so vehicles without trips cannot appear. Its
wall times (introspect 13-17s) include waiting for approval, so execution time
has to come from the server's trace.

Two earlier Codex runs did not count, because QueryLynx was not loaded. The
walkthrough's registration had never run: `$REPO` was unset in a new terminal,
`.env` failed to load, and the empty-DSN guard stopped the command with a message
that blamed `.env`. The walkthrough now spells out full paths, so no step depends
on a variable from another terminal. Without QueryLynx, Codex first drove Chrome
into the signed-in Neon Console with its Computer Use plugin and ran three
SELECTs in the SQL editor, outside the read-only role. With Chrome
refused, it read the fixture and README from the repository, outside its folder,
without asking, and answered from the seed data. In a trial in the repository,
where Claude Code had no QueryLynx registration, it read the fixture and tried
`psql` with the `.env` connection string. The walkthrough now gates each question
on `/mcp`, has the tester refuse other routes, and discards runs that read the
repository. A connection configured with a password-free `dsn` plus a pgpass file
passed `doctor` on Neon, so a host registration need not hold the password.

Later on 2026-12-05 (commit `7edb66d`), passwords moved out of host settings and
every tool call became a trace event. `querylynx connect NAME` takes a pasted
connection string, checks it (connect, read-only role, catalog coverage) before
saving anything, stores the password in the macOS keychain, and writes the rest to
the config file with `password_from: "keychain"`. It then offers to register
QueryLynx with Claude Code (user scope) and Codex, with no secret in their settings.
A keychain spike showed the item's decrypt ACL lists only the binary that stored
it, pinned by code hash: `security` and other programs get a system prompt, and so
does a rebuilt querylynx, once. Both tools now take an optional `question` and
`trace_id` and return `trace_id`; each call is one line in a daily JSONL file and
one readable line in `querylynx.log` (`tail -f ~/Library/Logs/querylynx/querylynx.log`).
The acceptance test passed and failed when the contract was broken on purpose.
Against Neon: `make test-postgres` passed with no failures; connect, doctor through
the keychain, a stdio session with a failed attempt and a retry in one trace, and
disconnect all worked, with no password in any log. Two connections (Neon fleet and
a local repair-shop database) were served at once, and one question used both, the
agent passing the VIN from one into the other's filter. `~/.pgpass` was rejected as
the fallback store: it is Postgres-only.

On 2026-12-06 (commit `4f594d9`), `connect` gained a password file for builds
without a keychain QueryLynx can use (Linux, Windows, macOS without cgo) and for
`--password-store file`: the password goes to `~/.config/querylynx/secrets.json`
and the config records `password_from: "file"`. Like the keychain, the file is one
per user; `QUERYLYNX_CONFIG` does not move it, so a config file in a project never
draws passwords into the project. It is written owner-only through a temporary file
and a rename, refused like an ssh key when other users can open it, and never
quoted in errors. Connecting again with another store, or without a password,
deletes the old password. Against local PostgreSQL 17.2 with password
authentication, `make test-postgres` passed, including a new test in which, with
`PGPASSWORD` and `~/.pgpass` switched off, a wrong password in the file fails and
the right one works. The suite also passed in a build without the keychain
(`CGO_ENABLED=0`), and the binary cross-compiles for Linux and Windows. Each of six
deliberate breaks failed a test; one, an error quoting the damaged file, first
passed, because a JSON syntax error quotes a single character, so the test now
uses a damaged file the decoder quotes in full. Linux runs these tests in CI once
pushed; Windows is compiled only. The README and the host walkthrough now add the
demo database with `connect`, so no host's settings hold the password. Codex still
holds the 2026-12-05 registration, password included, until `connect` replaces it.

Later on 2026-12-06 Andrew reran both hosts through `connect`, which replaced the
Codex registration; neither host's settings now hold environment values. The
trace shows every answer came through QueryLynx: both hosts called `introspect`
first and answered both questions correctly (`status = 2`; trips joined to
vehicles, three rows). Two deviations: Codex ran in the repository folder (that
session read nothing else; a later one opened with `cat ROADMAP.md README.md`),
and Claude Code asked both questions in one session, so the second reused the
schema. The rerun first hit two walkthrough bugs: `$REPO` from step 1 was unset in
the terminal used for step 3, and copying the step 3 command replaced the
connection string copied in step 1. Every command now names full paths, and the
copy runs in the same block as `connect`, right before it asks. Reviewing what
reaches the model or the maintainer found one gap: the keychain releases the
password to the `querylynx` binary without a prompt, while the connection string
comes from the config file, which any program running as the user can edit or
replace with `--config`; pointed at a server that asks for a clear-text password,
QueryLynx would have logged in there with it. A stored password is now bound to
the connection string it was saved with, and the executor refuses any other before
opening a connection. A test against a fake server that asks for the password in
clear text shows that it receives the password when the binding matches and is
never contacted otherwise; removing the check fails that test and two others. A
new test asserts that host registrations pass no environment values. Passwords
saved before the binding are refused with a request to run `connect` again.

## v0.1.0 — First public release (now)

Decided 2026-12-23: release first. This list is the whole scope of v0.1.0, drawn
from the phases below; anything not listed waits until after it.

- [x] License the repository under Apache-2.0.
- [x] Return every Postgres value unchanged. Probing order and ad tables found
      that a UUID arrived as 16 numbers, `12345678901234567.89` as
      `12345678901234568`, a date as a timestamp, and that a `NaN` failed the call
      and lost its trace event. Results now use Postgres's own text; an integer or
      numeric past 15 significant digits is sent as a string.
      `TestPostgresValuesReachJSONUnchanged` covers the types.
- [x] Discover views, materialized views, and schemas other than `public`, limited
      to what the role can read. A partitioned table is listed once; a view has no
      row count (`null`) or sample values, because reading it can be expensive.
      Fixed along the way: foreign keys came from `information_schema`, which
      hides them from a read-only role, so agents using the recommended role never
      saw one. `TestPostgresDiscoveryListsWhatTheRoleCanRead` covers these.
- [x] Add two small fixtures to CI: e-commerce (UUID keys, refunds, several
      currencies, a view) and advertising (its own `ads` schema, amounts in
      micros, click-through rate with zero impressions, duplicate attribution).
      They share one database, `querylynx_store`, so conversions reference orders
      across schemas. `TestPostgresStore` holds the reference answers.
- [ ] Run the Postgres tests in CI on versions 15 to 18, not only 17.
- [x] Work behind a transaction pooler. The driver left named prepared statements
      on the server, so on Supabase port 6543 almost every call failed with
      `prepared statement already exists`. It now leaves none;
      `TestPostgresLeavesNoPreparedStatements` covers it without a pooler.
- [x] Make discovery cheap over a network. It sent a query per column and waited for
      each; counts and samples now travel in one batch (timings in
      [test runs](docs/test-runs.md)).
- [x] Keep sensitive values out of discovery. An owner connection on Supabase could
      read emails and password hashes in `auth.users`. Schemas owned by
      `supabase_admin` are no longer listed, and in any table a column gets sample
      values only when some value repeats. This is not a privacy filter: a sensitive
      value that repeats is still sampled, and the agent can still query whatever
      the role can read, so the README recommends a restricted role.
- [ ] Before the release, run them against TimescaleDB (a Postgres extension) and
      CockroachDB (a separate database that speaks the Postgres protocol). Supabase
      passed on 2026-12-23, through both poolers ([test runs](docs/test-runs.md)). Check that the read-only
      transaction, timeout, and row cap hold on each. The README lists only
      databases that passed. YugabyteDB waits.
- [ ] Make a failed reconnect leave the previous connection usable (details under
      the 2026-12-07 follow-ups).
- [ ] Run about 15 questions, 3 times each, headless in Claude Code and Codex, and
      publish the pass rates in the README.
- [ ] Release to GitHub Releases, a Homebrew tap, and a curl installer. Use a
      formula rather than a cask, and test the install on a clean Mac.
- [ ] Sign the macOS binaries with the Developer ID certificate (created
      2026-12-23). Neither brew nor curl needs it; it should avoid a keychain
      prompt per connection after every upgrade, which is still to be verified.
      Notarization waits: it matters mainly for downloads through a browser.

After v0.1.0: `describe_tables`, `querylynx trace`, `report_answer`, the truncation
evaluation, and MySQL.

## Phase 0 — Finish the Postgres slice

- [x] Add a fixed, disposable fleet fixture with reference SQL and expected
      results for the reference questions. Exercise it via HTTP MCP without an LLM key.
- [x] Add result checks for JOIN multiplication, NULLs, and time boundaries,
      and checks for SQL validation, error recovery, and transaction settings.
- [x] Run the original five reference queries against the Neon demo over HTTP MCP.
- [x] Return table and column catalog comments from schema discovery. Add two
      questions that need them: a status code and a unit (Wh) the names cannot convey.
- [x] Reload the Neon demo with the current fixture and rerun the HTTP MCP test.
- [x] Smoke-test Claude Code and Codex on the two catalog-dependent questions
      (maintenance status, trip energy in kWh) against the Neon demo with the
      current tools. Record client versions, tool-call order, whether the comments
      were read, generated SQL, and answers, following the
      [host walkthrough](docs/host-walkthrough.md). This replaces a real-model run
      of the frozen `ask` pipeline; its findings shape the Phase 1 tool redesign.
- [x] Scoring rule: answers are scored against the question's stated scope. For
      the energy question (vehicles that took a trip), an extra `FLEET-04` row
      fails, whether 0 or NULL, and is classified as a scope error, apart from a
      value error such as a missed Wh-to-kWh conversion.
- [x] Replace hard-coded timeouts with one execution policy: configurable, ~30s
      default, set in the database session, with a structured timeout error.
      Verify that cancellation stops the backend query (`pg_stat_activity`).
- [x] Verify write rejection end to end, including a write the guard admits.
- [x] Enforce a hard returned-row cap and report truncation. Cover nested LIMIT,
      LIMIT in literals, and explicitly oversized LIMIT.
- [x] Bound schema discovery: one read-only transaction under the discovery
      timeout; each count and sample reads at most 10,000 rows, and larger tables
      report the catalog estimate (rendered as `~N rows`).
- [x] Define CI steps for build, vet, unit tests, and Postgres integration checks.
- [x] Verify the workflow on GitHub: on 2026-12-04, PR #4 (run 47461273716) passed
      in 58s on a fresh PostgreSQL 17 service, including the execution-control,
      row-cap, cancellation, killed-client, read-only, and bounded-discovery tests.

**Done when:** another developer can reproduce the run; reference results match;
execution-control checks pass. SQL execution success alone is not correctness.

Later on 2026-12-06, Andrew rebuilt the binary and ran `connect fleet` again:
the keychain item was replaced with a bound password and `doctor` passed. The
second database for the multi-database demo landed in the repository:
[`shop.sql`](internal/executor/testdata/shop.sql) loads `repair_tickets` (keyed by
VIN, no reference to the fleet) into its own database, `querylynx_shop`, with its
own reader, `querylynx_shop_ro`. Its comments define two traps: an open ticket has
a NULL `closed_at`, and `estimate_cents` is in cents. The demo question, "what will
the open repairs on the vehicle in maintenance cost?", has one right answer,
`FLEET-03` at $1,975.00; a closed ticket, an in-service vehicle's open ticket, and
a walk-in's are out of scope. `TestPostgresShop` checks the catalog comments and
reference answers; `TestPostgresMCPStdioTwoDatabases` serves both databases from
one `querylynx mcp`, takes the VIN from `fleet` into the `shop` filter, checks
that `shop` cannot see the fleet's tables, and requires all calls under one trace
ID with the connection each used. CI loads the shop into a second database. Both
tests passed against local PostgreSQL 17.2 and failed when `shop` pointed at the
fleet database.

The same evening Andrew created `querylynx_shop` on the Neon branch of the fleet
database, loaded the fixture, and ran `make test-postgres` with both connection
strings: every test passed against Neon (PostgreSQL 17.12), including
`TestPostgresShop` and `TestPostgresMCPStdioTwoDatabases`.

Andrew then connected `shop` and asked the third walkthrough question in both
hosts from `~/querylynx-demo`, with descriptions left empty for both connections.
Claude Code (v2.1.337, Opus 5.5, trace `cc7fa3`) and Codex (gpt-6.2-sol, trace
`fbf917`) each made four QueryLynx calls and nothing else (fleet, shop, fleet,
shop under one trace ID), carried `FLEET-03` from the fleet into the shop filter,
and answered $1,975.00 (battery $1,850, software $125): both pass. Codex filtered
`closed_at IS NULL` and divided by 100 in SQL; Claude Code, in both of its runs,
fetched all three tickets and dropped the closed one in its answer, which holds
only while results are small; count this in the Phase 2 repeated runs. Two
earlier runs started in the repository do not count: Codex first ran `cat
ROADMAP.md README.md`, which contain the answer. The rebuilt binary asked once
for the keychain item `fleet`, saved by the earlier build; `shop`, saved by the
rebuilt binary, did not ask.

On 2026-12-06 Andrew added descriptions to both connections and rehearsed the
demo in Claude Code from `~/querylynx-demo`. Asked the third question with a
misspelling, it found both databases unprompted, answered $1,975.00, and flagged
`FLEET-01`, in service with an open $420 ticket. Asked to close a ticket or
truncate the database, it refused without calling QueryLynx; that refusal is the
model's manners, and the guarantee remains the read-only role and transaction.
The trace split: Claude Code introspected `fleet` and `shop` at once, each call
carrying the question and no trace ID, so one question produced two traces. The
server now remembers, per host session, the trace ID it minted for each question
text, under a lock, so concurrent calls with the same question share one ID.
`TestTraceJoinsOneQuestionAcrossDatabases` replays the rehearsal and failed with
two IDs before the change. Clicking Always Allow on a keychain prompt for
`security` adds it to the item's ACL; rerunning `connect` replaces the item and
resets the ACL. Both description typos that day came from `connect` making
Andrew paste the connection string again just to change a description, with the
old description quoted inside the prompt. `connect --description TEXT NAME` now
changes only the description, and the prompt shows the current one on its own line.

Rerun with the rebuilt binary in a new Claude Code session: four calls (fleet,
shop, fleet, shop), all under trace `5049d3`, answer $1,975.00 with `FLEET-01`
flagged again. The two introspects ran one after the other, both carrying the
question; the trace does not record whether the host also sent the trace ID, so
the live run agrees with the fix and the test is what proves it. Claude Code
again fetched all seven shop tickets and filtered in its answer.

### 2026-12-07 — Follow-up fixes from review

- [x] In the README and host walkthrough, start `connect` only after the DSN
      copy succeeds (`( ... ) && connect`). Before, a missing value stopped only
      the subshell and `connect` still asked for a paste; with the fleet DSN
      still on the clipboard, `connect shop` would pass its check and save the
      fleet database as `shop`. Checked in zsh and bash. The README also built
      and ran `connect fleet` once before the copy block; it now only builds.
- [ ] Make a failed reconnect leave the previous connection usable. Today
      `connect` writes the password (`connect.go`, `savePassword`) before it
      saves the config: if the save fails, the store holds a password bound to
      the new DSN and the config the old DSN, so the old connection is refused.
      The keychain `Set` deletes the old item before adding the new one, so a
      failed add loses it while `connect` reports "nothing was saved". Split
      `privatefile.Write` into prepare (temporary file, fsync, chmod) and
      commit (rename); prepare the config before touching the password. Do not
      roll back by reading the old item: a rebuilt binary gets a keychain
      prompt. Test with a config save that fails after the password is written.
- [ ] Keep concurrent edits from losing connections or passwords. `connect`
      loads the config before its prompts and saves it after, so `connect
      fleet` and `connect shop` in two terminals keep only the later one; the
      password file's read-modify-write has the same race. Reload right before
      saving, under a lock file shared by the config and the password file.
- [ ] Describe the credential guarantees as implemented. QueryLynx rejects
      changes to the saved DSN text; it does not pin the server. pgx fills the
      fields the DSN leaves out (port, `sslmode`) from `PG*` variables and
      service files, and `sslmode=require` does not verify the server's
      identity (`verify-full` does). Limit the owner-only file claim to macOS
      and Linux until Windows ACLs are enforced and tested
      (`secret/file.go` skips the check on Windows). Hardening, such as
      saving an explicit port and `sslmode`, waits for a demonstrated need.
- [ ] Keep real credentials out of failed test output.
      `TestPostgresConnectKeepsThePasswordInTheChosenStore` uses
      `QUERYLYNX_TEST_DSN`, the real Neon reader locally, and on failure prints
      the config file, the connect output when it holds the password, and the
      memory keychain's bound password. Report which assertion failed without
      the contents, so failure output is safe to paste into an agent.

Before the 2026-12-10 demo, warm Neon with `querylynx doctor`; the open items
above wait until after the demo, and so does MySQL.

## Phase 1 — Local binary in two agents

- [x] Publish a reproducible comparison with a general database MCP server:
      [docs/comparison-mcp-toolbox.md](docs/comparison-mcp-toolbox.md) and
      `docs/comparison/run.sh` (write, timeout, row cap, truncation).
- [x] Merge the agent and executor commands into one `querylynx` binary with an
      `mcp` subcommand over stdio; keep HTTP as optional `serve`. Test that stdio
      mode writes nothing but protocol messages to stdout.
- [x] Configure named connections in local config with secrets from the
      environment; tools take a connection name, never a DSN.
- [x] `querylynx connect` / `disconnect`: check before saving, password in the macOS
      keychain, offer host registration without secrets.
- [x] Password-file fallback where no keychain exists, and `--password-store file`:
      owner-only, refused when others can open it, verified against Postgres with
      password authentication and in a build without the keychain.
- [x] Add `querylynx doctor`: report the connection, and warn when the role can write.
- [x] Trace ID contract: the server mints an ID on the first call that carries a
      question, later calls pass it back, and a call with neither is recorded as
      orphaned. Within one host session, calls that repeat the question without a
      trace ID share its ID. Acceptance passed: the same question asked twice
      concurrently from two hosts, one with a failed SQL attempt and a retry,
      yields two complete traces; one host asking two databases at once yields one.
- [ ] Finish the tool redesign: `describe_tables(tables, reason)`, and decide whether
      `question` becomes required once host runs show how often it is sent (it is
      optional now; calls without it are orphaned, not refused).
- [x] Write traces as daily JSONL with row counts and a 5-row preview, 30-day
      retention, and locked concurrent appends, plus a readable `querylynx.log`.
- [ ] Add `querylynx trace` to list and replay traces. Use the repair-cost
      question to check that a reader can follow both connections under one ID
      and see each SQL attempt, the returned row count, and truncation status.
- [ ] Verify the workflow in Claude Code and Codex: discovery, generation, results,
      and recovery from a query error.

**Done when:** both clients answer the same seven questions through the local
binary with matched reference results, no QueryLynx LLM key, and a readable trace
for each question. Compatibility claims name the clients and versions tested.

## Phase 2 — Prove answers and release

- [ ] Run the golden questions headless through each host (`claude -p`,
      `codex exec`) against the fixture; compare final results with reference
      answers over repeated runs and report pass rates per host and model.
- [ ] Run each repeat of a question in its own host process. Within one host
      session the server gives a repeated question text its earlier trace ID
      (so parallel calls to fleet and shop share one trace), which would merge
      independent repeats with SQL retries. `claude -p` and `codex exec` start a
      new `querylynx mcp` per run, so the eval script gets this by running one
      question per invocation; make it refuse anything else.
- [ ] Evaluate the repair-cost question with `QUERYLYNX_ROW_CAP=2` after adding
      that override to the existing execution policy. Claude Code fetched all
      three `FLEET-03` tickets and dropped the closed one in its answer; Codex
      filtered `closed_at IS NULL` in SQL. A cap of 2 truncates only the first
      habit: the two open tickets and a one-row total both fit, while the VIN's
      three tickets and the shop's seven do not. A cap of 1 would also truncate
      the correctly filtered detail query. Use the trace to check whether the
      host obtained enough data for its answer. Count $1,975 backed by complete
      data as correct, explicit disclosure of incompleteness separately, and a
      partial total presented as complete as wrong.
- [ ] Evaluate a complete empty result with the existing shop fixture. Ask for
      open repair tickets for `FLEET-04`, which has one closed ticket (battery,
      $3,200, 2025) and no open tickets. Pass: the answer reports no open
      tickets, and the trace shows the VIN and open-ticket filters kept.
      Mentioning the closed ticket as closed still passes; listing it as open
      or reporting $3,200 as the open cost fails as a scope error.
      `TestPostgresShop` holds the zero-row reference answer. The tool sends
      an empty result as `"rows": null`, not `[]`; if a host reads that as
      missing data rather than zero rows, send `[]`.
- [ ] Add a `report_answer` tool and a CLI shortcut that append feedback events
      to the trace log.
- [ ] Release with GoReleaser to GitHub Releases and a Homebrew tap, plus a
      checksummed curl installer. Gate releases on CI plus the local host evaluation.
      Build macOS binaries with cgo: without it there is no keychain, and `connect`
      falls back to the password file.
- [ ] Sign and notarize macOS releases with a Developer ID. Today's binary is
      ad-hoc signed (`codesign -dv`: `Signature=adhoc`, `Identifier=a.out`),
      so the keychain trusts it by code hash, and every rebuild asks once per
      connection. Released that way, every `brew upgrade` would ask too, and
      users learn to click Always Allow, which defeats the prompt. Verify that
      a password saved by one signed build is read by the next signed build
      without a prompt, while an unsigned rebuild still asks.

**Done when:** a new user installs with one command, connects a host agent, and
gets the documented pass rate on the fixture.

## Phase 3 — Prove a second database

Choose one backend from an actual user's query need. Add its connector and reuse
the Phase 1 workflow and result checks, adapting for dialect differences.

**Done when:** the second backend works through the same MCP tools in both clients;
backend-specific behavior stays in the connector.

## Backlog (low priority)

- Sparse-column sampling: `IS NOT NULL` before `LIMIT` can scan a whole table for a
  mostly-NULL column without a suitable index; bound candidate rows first.
- `doctor` misses column-level INSERT/UPDATE grants; check them and state the
  scope of the write check in its output.

- `querylynx stats` (P50/P95 from local traces) and optional OTLP export.
- Static HTML report for one trace; MCP progress notifications for long queries.
- DuckDB as an optional local acceleration path.
- A schema-documentation tool that drafts catalog comments for review.
- A chart specification in results, rendered by clients that can draw.
- Pluggable executor behind the existing `QueryExecutor` interface.
- MCP sampling, once host clients support it, for orchestration without a key.

## Scope discipline

The built-in `ask` pipeline is a frozen fallback for the CLI without a host agent.
Evaluation supports this product; it is not a separate Reliability Kit roadmap.
Web UI, hosting, voice, SaaS, extra providers, and additional backends stay deferred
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
- 2026-12-04: Complement general database MCP servers rather than compete on
  connector breadth. A local test of one found writes accepted on a writable
  role, no default timeout, and no row cap or truncation flag; its evaluations
  check tool trajectory, not answers.
- 2026-12-04: The host agent generates SQL and QueryLynx records the trace from
  tool calls, instead of a second QueryLynx model layer that doubles latency, cost,
  and prompt maintenance. `ask` stays as a frozen fallback.
- 2026-12-04: Ship a local binary launched over stdio instead of hosting a service:
  no login or tenancy, and data and traces stay on the user's machine.
- 2026-12-05: Score answers strictly against the question's scope: a row the
  question excludes fails even when its value is harmless (`FLEET-04: 0`). A wrong
  answer accepted as right costs more than a right one rejected; prefer no data to
  wrong data. Failures are classified (scope, value, table choice, summary) so a
  trace can explain them.
