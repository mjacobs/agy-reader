# agy-reader

Export your [Google Antigravity](https://antigravity.google) conversations to
Markdown or JSON, from both the `agy` CLI and the Antigravity 2.0 IDE.

Antigravity saves each conversation as protobuf inside a SQLite `.db` file (or,
for older sessions, an encrypted `.pb` file) under `~/.gemini/`. Those files
are not readable as they are, and Antigravity has no export command.
agy-reader is a single Go binary that turns them into transcripts you can
read, search, commit, or feed to other tools.

- **Export one conversation** to Markdown or JSON, including while Antigravity
  is closed.
- **See what subagents did.** A parent conversation can be exported with its
  child conversations nested under the step that started them.
- **Keep every conversation in sync.** A watcher writes a JSON copy next to
  each session file as you work, for viewers and scripts to read.
- **Stay current with agy.** Each agy release is audited against the reader
  before it is supported; see [Compatibility](#compatibility).

```bash
agy-reader --list                                 # what you worked on, newest first
agy-reader search "health check"                  # steps that mention both words
agy-reader export last                            # the latest one, as Markdown
agy-reader export --out=chat.md health check      # the one whose first message has these words
```

## What a transcript looks like

Every step is rendered in order: your requests, the agent's replies and
thinking, commands with their output and exit code, file reads, and edits as
diffs. This is part of the Markdown for a short conversation:

````markdown
## Step 3: CODE_ACTION (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:09 UTC*

### Code Action (File Edit/Create)
**Description:** Report the database state in the health check
**File:** [internal/health/handler.go](file:///workspace/internal/health/handler.go)
**Instruction:** Ping the database and return 503 on failure
**Changes:**
```diff
 func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
+	if err := h.db.PingContext(r.Context()); err != nil {
+		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
+		return
+	}
 	w.WriteHeader(http.StatusOK)
 }
```

---

## Step 4: RUN_COMMAND (Status: CORTEX_STEP_STATUS_DONE)
*Timestamp: 2026-01-01 00:00:15 UTC*

### Command Execution
**Directory:** `/workspace`
**Command:** `go test ./internal/health`
**Exit Code:** `0`
**Output:**
```
ok  	example.com/app/internal/health	0.012s

```
````

The excerpt comes from a hand-written sample conversation that the test suite
renders with the real renderer:
[full transcript](internal/render/testdata/readme_sample.golden.md),
[source JSON](internal/render/testdata/readme_sample.trajectory.json).
[Features in detail](docs/features.md) lists what each step type shows.
Transcripts include commands, file contents and approval records, so read one
before you share it.

## Install

The CLI is a single binary with no Python, SQLite CLI, or agent-harness
dependency. Releases cover Linux and macOS. On Windows x86-64, you can
[build the experimental CLI and MCP server from source](docs/windows.md).

**Download a binary.** Each
[release](https://github.com/mjacobs/agy-reader/releases/latest) has archives
for Linux and macOS on x86-64 and ARM64, with a `checksums.txt`. An archive
holds the binary, the optional [MCP server](#mcp-server), the license and the
notices of the libraries built into them; the documentation stays in this
repository:

```bash
tar -xzf agy-reader_v0.2.0_linux_amd64.tar.gz agy-reader
mkdir -p ~/.local/bin
install -m 755 agy-reader ~/.local/bin/
~/.local/bin/agy-reader --version
```

Use the name of the archive you downloaded in the first command, and check
that the last one prints that release's version.

Any directory on your `PATH` works in place of `~/.local/bin`; add that one
to your `PATH` if it is not there already.

On macOS, an archive downloaded with a browser is quarantined, and the
installed binary keeps that flag. If macOS refuses to run it, clear the flag
on the installed copy: `xattr -d com.apple.quarantine ~/.local/bin/agy-reader`.

**Or install with Go** (1.25 or newer):

```bash
go install github.com/mjacobs/agy-reader@latest
```

This puts `agy-reader` in `$(go env GOBIN)` (or `$(go env GOPATH)/bin`); make
sure that directory is on your `PATH`.

**Or build from a checkout:**

```bash
go build .                           # ./agy-reader
make install PREFIX="$HOME/.local"   # ~/.local/bin/agy-reader and agy-reader-mcp
```

`make install` puts `agy-reader` where the supplied Linux user service expects
it. If you install another way, set the service's `ExecStart` to the real
path; see
[event-driven service installation](docs/event-driven-startup.md#install-recommended-event-driven).

## Quick start

List your conversations, newest first. This reads the session directories only
and works with Antigravity closed:

```bash
agy-reader --list
```

```
* 7d0f3c1e-52a4-4b86-9f0e-3a1c5b7d9e21  2026-01-02 09:14  shop-api            The health check returns 200 even when the database is down. Fix it.
  b19a64d8-0c3f-4e75-8a52-6f2e8d4c7b10  2026-01-01 17:40  website             Make the pricing page readable on a phone
```

Each row shows the project folder and the start of your first message. A script
that reads the output through a pipe gets the plain rows it always did, without
those two columns; add `--titles` to include them, as in
`agy-reader --list --titles | grep shop-api`.

### Export a conversation

Name the conversation in any of these ways. Nothing else needs to be running:

```bash
agy-reader export last                          # the most recently changed one
agy-reader export 7d0f                          # an id, or the start of one
agy-reader export health check                  # words from its first message or project
agy-reader export last --out=chat.md            # to a new file
agy-reader export last --format=json
agy-reader export last --with-children          # with its subagents' transcripts
```

When several conversations match, it lists them and exports nothing. `last`
skips subagents, and words match a subagent only when nothing else fits.
Details: [Export by name](docs/offline-export.md#export-by-name).

### Search saved conversations

If you remember a phrase or a file name, search the steps of saved
conversations with Antigravity closed. Each match includes a short excerpt
and a `show --around` command you can copy to read the surrounding steps.

```bash
agy-reader search "health check"       # both words in one step, in either order
agy-reader search '"health check"'     # the phrase, with the quotes kept
agy-reader search handler.go           # the file edit in the sample above
```

In the [sample conversation](internal/render/testdata/readme_sample.trajectory.json),
the first search finds steps 1, 3 and 5. The file name finds step 3.
Search hides likely secrets before matching and warns about unreadable
conversations and older copies. See [filters, pages and JSON output](docs/offline-export.md#search-saved-conversations).

### Read a saved conversation

agy deletes old session files, but the JSON copies that agy-reader saved beside
them stay. `show` lists and opens those too, with Antigravity closed:

```bash
agy-reader show --list                   # every conversation, and what is left of it
agy-reader show latest                   # the most recently active one
agy-reader show 22222222                 # an id, or the start of one
agy-reader show --around 3 22222222      # step 3 and the two steps on each side
```

```
22222222-2222-2222-2222-222222222222  2026-01-01 00:00  cli  copy only  The health check returns 200 even when the database is down. Fix it.
```

It reads the session file when it can, and warns when it has to use a saved copy
instead. When several conversations fit, it lists them and opens none; add
`--root` to choose a store. Values that look like secrets show as `[REDACTED]`,
as in the [MCP server](#mcp-server); `export` hides nothing.
Details: [Read saved conversations](docs/offline-export.md#read-saved-conversations).

### Pick up where a session stopped

```bash
agy-reader brief latest
agy-reader brief 22222222 --format=json
```

See what changed after the last check with a recorded exit code. The brief
keeps failed checks and reruns in order, quotes the agent's last reply
separately, and flags turns that ended early. Each numbered item includes a
`show --around` command to open the evidence. It uses the same masked local
files as `show` and makes no model call.
See [Session brief](docs/offline-export.md#session-brief).
To pass the work on, `agy-reader handoff latest --out handoff.md` writes a [masked summary for another agent](docs/handoff.md).
If you ran a task twice, `agy-reader compare A B` sets the two [side by side](docs/offline-export.md#compare-two-sessions).

### Trace a file change

To see why a file changed and what ran afterward, use its path in the project.
If several projects have the same path, choose one with `--workspace`.

```bash
agy-reader history internal/health/handler.go
agy-reader history --workspace=/workspace internal/health/handler.go
```

In the [sample conversation](internal/render/testdata/readme_sample.golden.md),
you see the request to fix the health check, the diff, and
`go test ./internal/health` with exit code 0. The agent's claim that the fix
works appears separately. Each change includes a `show --around` command to
open that step offline. See [Trace a file change](docs/offline-export.md#trace-a-file-change).

### Offline export

To export a session file by its path, such as one from a backup, use
`export-offline`. Current conversations end in `.db` and older ones end in `.pb`:

```bash
agy-reader export-offline /path/to/session-file
agy-reader export-offline --format=json ~/.gemini/antigravity/conversations/SESSION_ID.db
agy-reader export-offline --with-children --out=transcript.md /path/to/session.db
```

Markdown on stdout is the default. `--out` creates a new file and refuses to
replace an existing one; prefer it to `>`, which empties the target file
before the export runs, even when the export then fails. `--with-children`
nests the transcripts of subagent conversations found in the same directory. A session whose format the
reader does not recognize fails with an error instead of a partial transcript.
Details: [Offline export](docs/offline-export.md).

### Live fetch

While `agy` or the IDE is running, agy-reader can instead ask Antigravity's
local language server for the conversation. On Linux and macOS it finds the
server's port and token by itself; [Watch mode](docs/watch-mode.md) covers the
cases where authentication needs help:

```bash
agy-reader SESSION_ID                                   # Markdown to stdout
agy-reader --format json --out trajectory.json SESSION_ID
agy-reader --sync SESSION_ID                            # write the JSON copy only
```

Take the id from `--list`. A fetch also saves
`SESSION_ID.trajectory.json` next to the session file. If that file cannot
be written, the reader prints a warning and still renders the transcript.

### Watch mode

Keep that JSON copy current for every conversation as you work:

```bash
agy-reader --watch
```

The watcher covers the CLI store, the IDE store and T3 Code's Antigravity
sessions in one process, and waits quietly for any that are closed. Details:
[Watch mode](docs/watch-mode.md), and
[running it as a service](docs/running-as-a-service.md) under systemd or
launchd.

**Known limits**

- Restart the watcher after repointing a store symlink. It can keep querying
  the old daemon and leave conversations in the new store unsynced.
- Stop watchers before moving and recreating a T3 Code store at the same
  path. A watcher can keep the old directory's lock while writing to the
  replacement. A second watcher can then overwrite its verification records.
- A T3 Code daemon that accepts requests but never replies can delay sync for
  healthy stores by up to 30 seconds per pending conversation.
- On Linux, `doctor` can report `watch: unknown` for an active watcher on a
  FUSE mount that forwards file locks, even while transcripts are updating.

### Token usage

See where your Gemini plan quota went: model calls and tokens by day,
session and model, read from the saved JSON copies:

```bash
agy-reader usage --since=2026-12-05T14:00-08:00
agy-reader usage --since=7d --format=json
```

It lists calls that sent 100K or more input tokens without the prompt cache,
which is where a broken cache shows up. It reads only the JSON copies, so run
the watcher to keep them current. Details: [Token usage](docs/usage.md).

### MCP server

`agy-reader-mcp` lets Claude Code, opencode and other MCP clients search and
read your saved sessions. It is a separate binary that talks over stdin and
stdout. Release archives from v0.2.0 on hold it next to `agy-reader`. Extract and
install it the same way, with `~/.local/bin` on your `PATH`:

```bash
tar -xzf agy-reader_VERSION_linux_amd64.tar.gz agy-reader-mcp
install -m 755 agy-reader-mcp ~/.local/bin/
```

The macOS quarantine note under [Install](#install) applies to it too. In a
checkout, `make install` installs both programs. With Go, it also
installs with
`go install github.com/mjacobs/agy-reader/cmd/agy-reader-mcp@latest`.

Add it to Claude Code for all your projects:

```bash
claude mcp add --scope user agy-reader -- agy-reader-mcp
```

Add it to opencode:

```bash
opencode mcp add --global agy-reader -- agy-reader-mcp
```

That command writes this to `~/.config/opencode/opencode.json`:

```json
{
  "mcp": {
    "servers": {
      "agy-reader": {
        "type": "local",
        "command": ["agy-reader-mcp"]
      }
    }
  }
}
```

| Tool | What it returns |
| --- | --- |
| `list_sessions` | sessions by last activity, filtered by date, workspace and model |
| `search_sessions` | sessions with a step that holds every word of a query, with snippets |
| `get_session` | a transcript as Markdown, with recorded early endings on the last page |
| `get_tool_calls` | a session's tool calls, with arguments, status and, on request, output |
| `get_handoff` | a short masked summary of a session for another agent |

It covers the same stores as `agy-reader --list`; pass `--root` to pin others.
It reads the watcher's JSON copies, and the session file itself when a copy is
missing. `get_session` and `get_tool_calls` also read the session file when the
copy is out of date; listing and search use the older copy and say so.

The server is read-only. It never contacts Antigravity or writes to a session
store. While a session file is in use, the server reads a private temporary
copy and then deletes it.

Values that look like passwords, keys or tokens, and the values of environment
variables, are replaced with `[REDACTED]`. The output of commands such as `env`
and the contents of files such as `.env` are withheld. In the matches of a saved
file search, every value from a settings file such as YAML, JSON or TOML is
hidden, because one line does not show whether it sets an environment variable.
This works by pattern, so it hides some harmless text and can miss a secret with
no recognizable form. Everything else in a transcript goes to the client and the
model it uses.

### Doctor

When sessions are missing or a viewer shows stale transcripts, start here:

```bash
agy-reader doctor
```

It reports whether the Antigravity server is reachable and authenticated,
whether your agy version has been verified, and how many JSON copies are
current. Details: [Doctor](docs/doctor.md) and
[Troubleshooting](docs/troubleshooting.md).

<a id="sidecar-contract-for-agentsview"></a>

## For tool authors

The JSON copy is a stable file contract. For a `conversations/<uuid>.db` or
`.pb` that it has fetched or synced, agy-reader writes
`<uuid>.trajectory.json` in the same directory, holding Antigravity's own
trajectory object unchanged plus one `agyReader` block for parent links and
verification records. `agy-reader verify-contract --schema` prints the JSON
Schema the reader enforces, and `agy-reader verify-contract` checks files
against it.
Consumers read these files without importing agy-reader or talking to its
process. A conversation has no file until a fetch or the watcher has saved
one, so a consumer should treat a missing file as "not synced yet". [AgentsView](https://github.com/mjacobs/agentsview), a local session
viewer, is one consumer.

Before the watcher replaces a JSON copy, it compares the server's answer with
the session database, so a stale in-memory answer is not saved as current.
Details: [Sidecar contract](docs/sidecar-contract.md) and
[How sync verifies a transcript is complete](docs/verification.md).

## Documentation

| Topic | Read this when |
| --- | --- |
| [Offline export](docs/offline-export.md) | searching and reading saved conversations, or exporting session files and child conversations |
| [Features in detail](docs/features.md) | you want to know what a transcript shows |
| [IDE and T3 Code sessions](docs/surfaces.md) | using the Antigravity 2.0 IDE store, T3 Code, or `--root` |
| [Watch mode](docs/watch-mode.md) | running the watcher, or authentication is failing |
| [Running the watcher as a service](docs/running-as-a-service.md) | setting up systemd or launchd |
| [Token usage](docs/usage.md) | finding which days, sessions or models used your quota |
| [Doctor](docs/doctor.md) | reading `doctor` output and exit codes |
| [Troubleshooting](docs/troubleshooting.md) | a command fails to find or reach the Antigravity server |
| [Sidecar contract](docs/sidecar-contract.md) | reading `.trajectory.json` files from another tool |
| [How sync verifies a transcript](docs/verification.md) | you need to know what "verified" means |
| [Supported formats and limits](docs/completeness.md) | checking exactly which session shapes are accepted |
| [Running a test pair](docs/test-pair.md) | pairing one `agy` with a reader from this checkout |
| [Updating for a new agy release](docs/release-updates.md) | a new agy release is out and you want to help support it |
| [Development](docs/development.md) | running tests or re-verifying after an agy upgrade |

## Configuration

| Env var                  | Purpose                                                       | Default                             |
| ------------------------ | ------------------------------------------------------------- | ----------------------------------- |
| `ANTIGRAVITY_DAEMON_URL` | Daemon base URL override (optional, auto-detected by default) | unset (optional fallback)           |
| `ANTIGRAVITY_CLI_ROOT`   | Pin a single session root (suppresses store discovery)        | unset (each default store that exists) |
| `ANTIGRAVITY_CSRF_TOKEN` | CSRF token override for daemons that enforce one              | unset (auto-discovered for Linux and macOS CLI and the IDE) |
| `AGY_READER_LIVE`        | Enable live daemon smoke test                                 | unset (test skips)                  |
| `AGY_READER_TEST_UUID`   | Cascade id to use in the live test                            | unset                               |

On platforms other than Linux and macOS, or when process access is
restricted, set `ANTIGRAVITY_DAEMON_URL` and `ANTIGRAVITY_CSRF_TOKEN` by hand;
see [Troubleshooting](docs/troubleshooting.md).

## Compatibility

Antigravity can change its session format in any release. agy-reader refuses
sessions it does not fully recognize instead of guessing, so a new agy release
may need a reader update before its conversations export.

[`COMPATIBILITY.md`](COMPATIBILITY.md) records the last agy version the reader
was verified against, and `agy-reader doctor` reports when your agy differs
from it. Release audits going back to agy 1.2.5 are under
[`docs/compatibility/`](docs/compatibility/), and
[`CHANGELOG.md`](CHANGELOG.md) lists what each update added.
[Updating for a new agy release](docs/release-updates.md) has the steps that
anyone can follow to check a new release and send a fix.

## Status

Active development. Today the reader supports:

- Offline export of SQLite `.db` and legacy encrypted `.pb` sessions.
- Live fetch, sync and watch through the Antigravity language server, with
  automatic port and token discovery on Linux and macOS.
- The `agy` CLI store, the Antigravity 2.0 IDE store, and T3 Code's
  Antigravity sessions, together or selected with `--root`.
- Verification of each synced transcript against its session database.

Background `implicit/` records are listed only with `--include-implicit` and
cannot be synced. [Supported formats and limits](docs/completeness.md) has the
exact boundaries.

## License

MIT
