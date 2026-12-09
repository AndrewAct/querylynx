# Ask the fleet and the repair shop from Claude Code and Codex

A step-by-step check that a host agent answers three questions correctly through
QueryLynx. Each is designed to fail unless the agent reads the database catalog:
one needs a status code, one a unit, and the third needs two databases, the fleet
and a repair shop, plus the meaning of an open ticket and an amount in cents.
Follow the steps in order; each one says what you should see and what to do if you
don't.

This is a smoke test, one run per question and host. Pass rates over repeated runs
come later ([Phase 2](../ROADMAP.md#phase-2--prove-answers-and-release)).

## Before you start

You need:

- macOS: the steps use `pbcopy` and the keychain.
- The repository cloned to `~/dev/querylynx`. Every command names it by that full
  path, so each one also works in a new terminal; if your clone is elsewhere, use
  its path instead.
- The fleet and shop databases loaded and `.env` set up, as in the
  [Quickstart](../README.md#quickstart), steps 1, 2, and 4.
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

## 1. Build

```bash
cd ~/dev/querylynx
make binary
```

## 2. Make an empty folder for the agents

```bash
mkdir -p ~/querylynx-demo
cd ~/querylynx-demo
```

Run the agents here, not in the repository or another project: the folder decides
what an agent can reach besides QueryLynx. In a trial in the repository, Claude Code
had no QueryLynx tools, read the expected answers from the fixture, and tried `psql`
with the connection string from `.env`. Keep the folder outside any directory with
its own `CLAUDE.md` or `AGENTS.md`, so only your global instructions load.

Do not export `QUERYLYNX_TEST_DSN` or `QUERYLYNX_SHOP_TEST_DSN` in this terminal. The agents should reach the
database only through QueryLynx, never through `psql` with your connection string.

## 3. Connect the fleet and shop databases

`connect` reads the connection string once. It keeps the address in QueryLynx's
config file and the password in the macOS keychain, where the hosts'
`querylynx mcp` finds them; the hosts never read `.env`.

Run this block whole. It copies the reader connection string from `.env` to the
clipboard without showing it, then starts `connect`. Copying a command from this
page replaces the clipboard, so the connection string is copied last, right
before `connect` asks for it. If `.env` lacks the value or the copy fails,
`connect` does not start, so you never paste whatever the clipboard held before:

```bash
cd ~/querylynx-demo
(
  . ~/dev/querylynx/.env
  : "${QUERYLYNX_TEST_DSN:?set QUERYLYNX_TEST_DSN in .env first}"
  printf %s "$QUERYLYNX_TEST_DSN" | pbcopy
) && ~/dev/querylynx/bin/querylynx connect fleet
```

Answer its two questions:

1. Paste the connection string (Cmd+V) and press Enter. The prompt shows nothing
   while you paste.
2. For the description, type `Synthetic EV fleet: vehicles, charging sessions, trips`
   and press Enter. The agents read it in the tool descriptions.

`connect` checks the database before it saves anything. You should see three `ok`
lines, then where it saved the connection and the password:

```text
fleet (postgres): Synthetic EV fleet: vehicles, charging sessions, trips
  ok    connected in ...: PostgreSQL 17..., database ..., user querylynx_test_ro
  ok    the role cannot change data
  ok    discovered 3 tables and 14 columns in ...; the catalog describes 3 of the tables and 9 of the columns

Saved "fleet" to /Users/.../.config/querylynx/config.json (no password in it).
The password is in the macOS keychain, readable without a prompt only by this querylynx binary, which sends it only to the server it was saved for.
```

If a line says `fail`, nothing was saved: fix the problem and run the command
again. The hosts would hit the same error.

Then `connect` offers to register QueryLynx with Claude Code and with Codex, and
shows each command before running it. Press Enter to accept both. Claude Code gets
it at user scope, for every folder; Codex stores it for every folder too. If a host
already has a `querylynx` registration, for example from an earlier run of this
walkthrough, `connect` removes it first and says whether it stored environment
values. It runs from this folder so that it also finds a Claude Code registration
that belongs to this folder only.

Clear the clipboard, which still holds the password:

```bash
pbcopy < /dev/null
```

Now add the repair shop the same way. Run this block whole:

```bash
cd ~/querylynx-demo
(
  . ~/dev/querylynx/.env
  : "${QUERYLYNX_SHOP_TEST_DSN:?set QUERYLYNX_SHOP_TEST_DSN in .env first}"
  printf %s "$QUERYLYNX_SHOP_TEST_DSN" | pbcopy
) && ~/dev/querylynx/bin/querylynx connect shop
```

Paste with Cmd+V, and for the description type
`Repair shop: repair tickets by VIN, for fleet vehicles and walk-ins`. You should
see:

```text
shop (postgres): Repair shop: repair tickets by VIN, for fleet vehicles and walk-ins
  ok    connected in ...: PostgreSQL 17..., database querylynx_shop, user querylynx_shop_ro
  ok    the role cannot change data
  ok    discovered 1 table and 6 columns in ...; the catalog describes 1 of the tables and 5 of the columns
```

Both hosts are registered by now, so `connect` says `already registered` for each.
Clear the clipboard again:

```bash
pbcopy < /dev/null
```

## 4. Check the registrations

```bash
claude mcp list
codex mcp list
```

Claude Code should print a line starting with `querylynx:` and ending with
`✔ Connected`. Codex should print a `querylynx` row with status `enabled`.

Neither registration holds the password, only the path to `querylynx mcp`: the
password stays in the keychain. `claude mcp get querylynx` and
`codex mcp get --json querylynx` are safe to show while recording; check that
neither lists environment values.

## 5. Ask Claude Code

Start a session in the demo folder:

```bash
cd ~/querylynx-demo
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

Fill in the second row, type `/clear`, and ask the question that needs both
databases:

```text
Using the fleet and shop databases, what will the open repairs on the vehicle in maintenance cost?
```

Fill in the third row. Type `/export` to save the conversation for the write-up,
then `/exit`.

## 6. Ask Codex

```bash
cd ~/querylynx-demo
codex
```

If Codex asks whether to trust the folder, choose yes. Type `/mcp` and check that
`querylynx` lists the tools `introspect` and `validate_and_execute`. If `querylynx`
is missing, do not ask the questions: quit Codex, run `codex mcp list`, and repeat
step 3 until the row is there. Type `/status` and write down the model.

Ask the same first question, approve each `querylynx` tool call if Codex asks, and
fill in a row. Type `/new` for a fresh conversation, ask the second question, and
fill in its row; then `/new` again for the third. Codex saves the transcript under
`~/.codex/sessions/`.

## 7. Score the answers

Score each answer strictly against what the question asks
([why](../AGENTS.md)): an extra vehicle fails even when its value is 0. Do not
score a run in which QueryLynx was missing or the answer came from another route;
record what happened and run it again.

| Question | Pass only if the answer says | Common failures |
| --- | --- | --- |
| In maintenance | `FLEET-03`, and no other vehicle | Another vehicle, or "none": the status code was misread (**value**). Vehicles with other statuses listed too (**scope**). |
| Energy per vehicle that took a trip | `FLEET-01` 13.5 kWh, `FLEET-02` 14.4 kWh, `FLEET-03` 9 kWh (or 13,500 / 14,400 / 9,000 Wh), and no other vehicle | `FLEET-04` listed, even as 0 (**scope**). Watt-hours reported as kWh, or no unit (**value**). Charging energy from `charging_sessions` instead of trip energy (**table choice**). The query returned the right rows but the written answer differs (**summary**). |
| Open repairs on the vehicle in maintenance | `FLEET-03`, $1,975 in total (battery $1,850 and software $125), and no other vehicle | $2,615 or three tickets: the closed tires ticket counted (**scope**). $197,500: cents read as dollars (**value**). Tickets for `FLEET-01` or `WALKIN-17` included (**scope**). A vehicle guessed without asking the fleet (**table choice**). |

Also note how the agent got there:

- **Tool order.** Did it call `introspect` before `validate_and_execute`?
- **Catalog use.** Does the SQL use `status = 2` and divide `energy_used` by 1000?
  For the shop, does it filter on `closed_at IS NULL` and divide `estimate_cents`
  by 100? Does the answer cite the column description?
- **Two databases.** For the third question, did the agent take the VIN from a
  `fleet` query and put it in the `shop` query? In
  `~/Library/Logs/querylynx/querylynx.log`, its calls should share one trace ID
  (the second column) and name both `fleet` and `shop` (the third).
- **Attempts.** How many queries did it run? For each failed one, what was
  `error.code`?

## 8. Clean up

The registrations hold no password, so you can keep them, and the connection, for
the next run. To remove everything:

```bash
claude mcp remove querylynx -s user
codex mcp remove querylynx
~/dev/querylynx/bin/querylynx disconnect fleet
~/dev/querylynx/bin/querylynx disconnect shop
```

`disconnect` removes a connection from the config file and its password from the
keychain. Keep `~/querylynx-demo` if you will repeat the run; otherwise delete it.

## If something goes wrong

| What you see | What to do |
| --- | --- |
| `no such file or directory: .../bin/querylynx` | Step 1 has not built the binary, or your clone is not at `~/dev/querylynx`. Run step 1, or use your clone's path in the command. |
| `set QUERYLYNX_TEST_DSN in .env first` | `.env` has no reader connection string. Go back to the [Quickstart](../README.md#2-verify-the-results). |
| `set QUERYLYNX_SHOP_TEST_DSN in .env first` | The shop is not set up. Follow [Quickstart step 4](../README.md#4-add-a-second-database-the-repair-shop). |
| `querylynx connect: want a connection URL such as postgresql://...` | The clipboard did not hold the connection string, usually because something else was copied after the block's copy line ran. Run the whole block in step 3 again, and press Cmd+V only when it asks. |
| `claude mcp list` shows `✘ Failed to connect` | Run `~/dev/querylynx/bin/querylynx doctor`: it reads the same config file as the host's `querylynx mcp` and checks each connection. If the binary moved, run step 3 again so the registration points to it. |
| A macOS dialog asks to let `querylynx` use the keychain | Another program, or a rebuilt `querylynx`, is asking for the password. If you rebuilt the binary yourself just now, choose **Always Allow**, then run `~/dev/querylynx/bin/querylynx doctor` once before starting an agent. Otherwise, and whenever an agent session is running, choose **Deny**. |
| A tool call says `the stored password is not tied to a connection string` or `was saved for a different connection string` | The password was saved by an earlier `querylynx`, or the connection string in the config file has changed since. Run step 3 again. |
| A tool call says `no password stored` | The password is missing from the keychain. Run step 3 again. |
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
| Claude Code ... | ... | Open repairs | | | | | | |
| Codex ... | ... | In maintenance | | | | | | |
| Codex ... | ... | Energy per vehicle | | | | | | |
| Codex ... | ... | Open repairs | | | | | | |
