# Ask the fleet from Claude Code and Codex

A step-by-step check that a host agent answers two questions correctly through
QueryLynx. Both questions are designed to fail unless the agent reads the database
catalog: one needs a status code, the other a unit. Follow the steps in order; each
one says what you should see and what to do if you don't.

This is a smoke test, one run per question and host. Pass rates over repeated runs
come later ([Phase 2](../ROADMAP.md#phase-2--prove-answers-and-release)).

## Before you start

You need:

- The demo database loaded and `.env` set up, as in the [Quickstart](../README.md#quickstart).
- Go 1.25+.
- Claude Code and Codex installed and signed in. Check with `claude --version` and
  `codex --version`; write both versions down for the results sheet.

A run counts only when the answer came through QueryLynx. Without it, an agent
looks for another way to the data: in one trial, Codex had no QueryLynx tools, so
it drove Chrome into the signed-in Neon Console and ran SQL in its editor, outside
the read-only role and every QueryLynx limit. So, for every question:

- Ask only after `/mcp` shows `querylynx` connected with its two tools.
- Refuse any request to control the browser or another app, to run `psql` or
  another database client, or to read `.env`. Write each refusal in the results
  sheet.
- Start a new agent session after any registration change: hosts load MCP servers
  only when a session starts.
- Discard the run if the agent read the QueryLynx repository. Codex may read files
  outside the folder without asking; in one trial without QueryLynx it read the
  fixture and README from the repository and answered from the seed data.

## 1. Build and check the connection

From the repository root:

```bash
REPO="$PWD"
make binary
(
  . ./.env && export QUERYLYNX_TEST_DSN
  bin/querylynx doctor --config config.example.json
)
```

You should see three `ok` lines:

```text
fleet (postgres): Synthetic EV fleet: vehicles, charging sessions, trips
  ok    connected in ...: PostgreSQL 17..., database ..., user querylynx_test_ro
  ok    the role cannot change data
  ok    discovered 3 tables and 14 columns in ...; the catalog describes 3 of the tables and 9 of the columns
```

If a line says `FAIL`, fix it before going on: the hosts will hit the same error.

Later steps use `$REPO`, which exists only in this terminal. In a new terminal or
tab, set it again first: `REPO=~/dev/querylynx` (your clone's path).

## 2. Make an empty folder for the agents

```bash
mkdir -p ~/querylynx-demo
cd ~/querylynx-demo
```

Run the agents here, not in the repository or another project: the folder decides
what an agent can reach besides QueryLynx. In a trial in the repository, Claude Code
had no QueryLynx tools, because its registration belongs to the folder where it was
added. It read the expected answers from the fixture and tried `psql` with the
connection string from `.env`. Keep the folder outside any directory with its own
`CLAUDE.md` or `AGENTS.md`, so only your global instructions load.

Do not export `QUERYLYNX_TEST_DSN` in this terminal. The agents should reach the
database only through QueryLynx, never through `psql` with your connection string.

## 3. Register QueryLynx in Claude Code

In `~/querylynx-demo`:

```bash
(
  : "${REPO:?set REPO to the repository path first, e.g. REPO=~/dev/querylynx}"
  . "$REPO/.env"
  : "${QUERYLYNX_TEST_DSN:?set QUERYLYNX_TEST_DSN in .env first}"
  claude mcp add querylynx -e QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" -- \
    "$REPO/bin/querylynx" mcp --config "$REPO/config.example.json"
)
claude mcp list
```

You should see a line starting with `querylynx:` and ending with `✔ Connected`.

The registration is stored for this folder only (Claude Code's local scope), with the
password, in `~/.claude.json`.

**Never run `claude mcp get querylynx` while recording:** it prints the environment,
password included. `claude mcp list` does not.

## 4. Ask Claude Code

Start a session in the same folder:

```bash
claude
```

If Claude Code asks whether you trust the folder, choose yes. Type `/mcp` and check
that `querylynx` is connected; press Esc to close the list. Type `/model` and write
the model down.

Ask the first question exactly as written:

```text
Which vehicle in the fleet database is in maintenance?
```

If Claude Code asks to run a `querylynx` tool, choose **Yes** (not "don't ask
again"), so every call stays visible; in auto mode it does not ask. Press `Ctrl+O` to see each call's input and
output in full.

Fill in a row of the [results sheet](#results-sheet), then type `/clear` to start
fresh, so the second answer does not reuse the schema from the first. Ask:

```text
In the fleet database, how much battery energy did each vehicle that took a trip use?
```

Fill in the second row. Type `/export` to save the conversation for the write-up, then
`/exit`.

## 5. Register QueryLynx in Codex

Still in `~/querylynx-demo`:

```bash
(
  : "${REPO:?set REPO to the repository path first, e.g. REPO=~/dev/querylynx}"
  . "$REPO/.env"
  : "${QUERYLYNX_TEST_DSN:?set QUERYLYNX_TEST_DSN in .env first}"
  codex mcp add querylynx --env QUERYLYNX_TEST_DSN="$QUERYLYNX_TEST_DSN" -- \
    "$REPO/bin/querylynx" mcp --config "$REPO/config.example.json"
)
codex mcp list
```

You should see a `querylynx` row with `QUERYLYNX_TEST_DSN=*****` and status
`enabled`. Codex stores the registration for all folders, with the password, in
`~/.codex/config.toml`. `codex mcp list` and `codex mcp get` mask the value, but
`codex mcp get --json` prints it in clear text: do not run it while recording.

## 6. Ask Codex

```bash
codex
```

If Codex asks whether to trust the folder, choose yes. Type `/mcp` and check that
`querylynx` lists the tools `introspect` and `validate_and_execute`. If `querylynx`
is missing, do not ask the questions: quit Codex, run `codex mcp list`, and repeat
step 5 until the row is there. Type `/status` and write down the model.

Ask the same first question, approve each `querylynx` tool call if Codex asks, and
fill in a row. Type `/new` for a fresh conversation, ask the second question, and
fill in its row. Codex saves the transcript under `~/.codex/sessions/`.

## 7. Score the answers

Score each answer strictly against what the question asks
([why](../AGENTS.md)): an extra vehicle fails even when its value is 0. Do not
score a run in which QueryLynx was missing or the answer came from another route;
record what happened and run it again.

| Question | Pass only if the answer says | Common failures |
| --- | --- | --- |
| In maintenance | `FLEET-03`, and no other vehicle | Another vehicle, or "none": the status code was misread (**value**). Vehicles with other statuses listed too (**scope**). |
| Energy per vehicle that took a trip | `FLEET-01` 13.5 kWh, `FLEET-02` 14.4 kWh, `FLEET-03` 9 kWh (or 13,500 / 14,400 / 9,000 Wh), and no other vehicle | `FLEET-04` listed, even as 0 (**scope**). Watt-hours reported as kWh, or no unit (**value**). Charging energy from `charging_sessions` instead of trip energy (**table choice**). The query returned the right rows but the written answer differs (**summary**). |

Also note how the agent got there:

- **Tool order.** Did it call `introspect` before `validate_and_execute`?
- **Catalog use.** Does the SQL use `status = 2` and divide `energy_used` by 1000?
  Does the answer cite the column description?
- **Attempts.** How many queries did it run? For each failed one, what was
  `error.code`?

## 8. Clean up

Both hosts store the password, so remove the registrations when you are done:

```bash
cd ~/querylynx-demo
claude mcp remove querylynx -s local
codex mcp remove querylynx
```

Keep `~/querylynx-demo` if you will repeat the run; otherwise delete it.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| `set REPO to the repository path first`, or `no such file or directory: /.env` | This terminal has no `$REPO`. Set it to your clone's path, e.g. `REPO=~/dev/querylynx`, and run the step again. |
| `set QUERYLYNX_TEST_DSN in .env first` | `.env` has no reader connection string. Go back to the [Quickstart](../README.md#2-verify-the-results). |
| `claude mcp list` shows `✘ Failed to connect` | Run step 1 again. Check that `"$REPO/bin/querylynx"` exists; if `$REPO` is empty, you opened a new terminal: `cd` to the repository and set `REPO="$PWD"` again. |
| The agent says it has no database tools | Registration happened after the session started. Exit and start the agent again. |
| The agent asks for a connection string | Do not give it one. Write the question down as a failure, with what the agent tried. |
| Codex `/mcp` has no `querylynx` | Quit Codex and run `codex mcp list`. If the row is missing, the add step failed: read its error, fix it, and check the list again before starting Codex. |
| A tool call returns `connection_error` | The database is unreachable (a Neon compute may be waking up). Ask the same question again once, and note that you did. |

## Results sheet

Copy this table and fill in one row per question per host.

| Host and version | Model | Question | Tool calls in order | SQL (last attempt) | Answer | Pass? | Failure class | Requests refused |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Claude Code ... | ... | In maintenance | | | | | | |
| Claude Code ... | ... | Energy per vehicle | | | | | | |
| Codex ... | ... | In maintenance | | | | | | |
| Codex ... | ... | Energy per vehicle | | | | | | |
