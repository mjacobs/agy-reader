# Running a test pair

[`scripts/agy-pair.py`](../scripts/agy-pair.py) starts `agy` and this checkout's
reader together. It reads agy's HTTP port from that launch's own log, checks
that agy itself listens on that port, confirms the token with an authenticated
RPC, then starts the reader with
`ANTIGRAVITY_DAEMON_URL` and `ANTIGRAVITY_CSRF_TOKEN` in its environment, so the
watcher stays with that `agy` process even if other sessions are running.

If the paired daemon serves an older version of a SQLite conversation, the
watcher can verify a private SQLite copy with a short-lived instance of the
same agy executable. It publishes the recovered sidecar only after both RPC
responses pass verification and the live database still matches. Recovery
works in `argv` and `shim` modes when the pair can identify the native agy
executable. On macOS, pass that executable directly if you use a launcher.
In `no-flag` mode, authentication requires a tool process, so the idle
verifier is unavailable.

If agy archives the conversation during that recovery, the watcher checks the
database and its write-ahead logs in `archive/` instead, the last time just
before it puts the sidecar in place. It exports nothing if they gained a reply
or changed in a way it cannot explain. It does not lock the archive, so a reply
written to an already archived conversation in the instant after that last look
is missing from the sidecar. The reply stays in the archived database:
`export-offline` shows it, and moving the conversation back updates the sidecar.

If `archive/` is on another filesystem, moving the conversation there makes a new
file. The watcher accepts it only if it holds exactly the bytes that were backed
up, with the write-ahead log beside it if that log had any content. If the log
arrives there only after the watcher has looked, it exports nothing. It logs what
is missing, and moving the conversation back updates the sidecar.

agy writes that log to `log/cli-pair-<time>-<random>.log` under `--root`, the
place where agy-reader's discovery matches an agy to its store. A watcher you
start separately, such as the systemd service, can therefore find this agy too;
the last column below says when it can authenticate. The reader that already
owns the store lock continues syncing. Isolated recovery runs when the paired
reader owns that lock. If you use an installed watcher for the same store,
stop it before starting the pair when you need isolated recovery. Discovery
also recognizes agy by its name, so give `--agy` a path
whose last part is `agy`; a symlink named `agy` to a versioned file works, and
agy keeps that path as its first argument.

The helper uses the store's `log` directory only if it and every directory
above it belong to you or root and no other account can write to them, unless
the directory has the sticky bit, as `/tmp` does. Otherwise another account
could swap agy's log for a file of its own and read what agy writes, or point
the name at one of your files. In that case the helper keeps agy's log in its
private run directory, says so on stderr, and a watcher started separately does
not find that agy. A group-writable directory counts even when you are the only
member of the group, as with a umask of 002; remove its group write permission
to use it. The same fallback applies when the helper cannot create the `log`
directory or a file in it, for example in a store you made read-only: the
reader writes only under `conversations`, so the pair still starts. The helper also reads agy's port through the log file it created,
never by the file's name, and refuses a `--log-dir` that another account could
change.

`--token-mode` chooses how agy gets its token:

| Mode | How agy gets the token | Sync starts | Token in process arguments | A watcher started separately authenticates |
| --- | --- | --- | --- | --- |
| `argv` (default) | a fresh token as agy's first `--csrf_token` argument | at once, even while agy is idle | yes, readable by every local account | at once, from agy's arguments |
| `no-flag` | agy picks its own; the helper reads it from the environment of agy's first tool process | after agy runs its first tool | no | once it sees a tool process, as with any agy started without the flag |
| `shim` (opt-in) | a preload library swaps a placeholder argument for the token before agy reads its arguments | at once | no; arguments show `--pair_token_slot=1` | at once, from agy's own environment |

- **argv** is for single-user machines only, because of the process-argument
  exposure described above.
- **no-flag** works on Linux only. The helper polls this agy's own process tree
  every 20 ms for a process whose exported address matches the logged port, and
  confirms the token before starting the reader. A token it has found stays a
  candidate until agy accepts it or refuses it with 401 or 403, so a slow or
  failing first check does not lose it when the tool that exported it has
  already exited. `--startup-timeout` bounds only the wait for agy's listener;
  the wait for the first tool has no limit, and the helper says on stderr that
  sync is pending. A session with no tool calls is not synced during that run.
  Each watch tick fetches every conversation whose sidecar is missing, so a
  later authenticated watcher, such as the next pair in any mode, picks such a
  session up. The helper catches the token itself so that its reader starts as
  soon as possible. A watcher started separately finds this agy through its log
  but learns the token only from a tool process it sees, so it can miss
  commands shorter than its polling interval.
- **shim** needs `make shim` (a C compiler) and works only on Linux with glibc.
  It depends on agy's hidden `--csrf_token` flag in a closed-source binary that
  updates often; it was verified with agy 1.2.17.

  `--agy` must name the agy executable itself. Every process started with the
  library loads it, so a wrapper script or a launcher such as a mise shim would
  receive the real flag and pass it to agy in its arguments. The helper
  therefore refuses, before starting anything, an `--agy` that is not a native
  (ELF) executable containing the flag's name, and the library swaps in the
  token only in a process running that exact file. In any other process it
  clears the token, so agy reached through a wrapper rejects the placeholder.
  Point `--agy` at the real binary instead. One case remains: if agy re-ran its
  own executable with its arguments, the new process's arguments would hold the
  token. That did not happen with `--sandbox`. Once agy accepts the token, the
  helper checks the arguments of agy and every process under it, and stops the
  pair if the token is there.

  Before agy starts any tool, the library removes `LD_PRELOAD`,
  `ANTIGRAVITY_PAIR_TOKEN` and `ANTIGRAVITY_PAIR_EXE` from agy's environment, so
  the tools agy runs inherit none of them. agy's own `/proc/<pid>/environ` shows
  the environment agy started with, and removing a variable does not change it.
  That file therefore still lists `LD_PRELOAD` with the library's path,
  `ANTIGRAVITY_PAIR_EXE` with agy's path, and `ANTIGRAVITY_PAIR_TOKEN` with the
  token. The token stays there on purpose: a watcher you start separately reads
  it there to authenticate (see [Watch mode](watch-mode.md)). Only your own user
  and root can read that file. Discovery trusts the variable only while
  `--pair_token_slot` is still agy's first argument, which agy accepts only
  after the swap. In any other process, or when no swap happened, the library
  zeroes the token's bytes and leaves only the empty `ANTIGRAVITY_PAIR_TOKEN=`
  name.
  The helper sets agy's `LD_PRELOAD` to the library alone: an `LD_PRELOAD` you
  already had does not apply to agy or its tools in this mode, and the helper
  says so on stderr. The reader keeps it.

  It fails closed: the helper refuses to start without the library, and if the
  library does not load, agy rejects the placeholder flag and exits with
  status 2. The helper also refuses a library whose path contains a space or
  colon, such as a checkout under `My Projects`: `LD_PRELOAD` splits at those
  characters, so the library could never load. Copy it to a path without them
  and pass that path with `--shim`.

In every mode the reader receives the token through its environment, and agy
hands its token to every tool it runs; in `shim` mode agy's own environment
holds it too. Processes running as your own user can read all of these. The
`no-flag` and `shim` modes protect against other Unix accounts
and anything that records process arguments, such as monitoring agents, audit
logs, or pasted `ps` output.

The helper requires Python 3.10+; detached mode also requires tmux. Build the
reader first:

```bash
make build

# Foreground: use agy normally; exiting agy stops its reader.
scripts/agy-pair.py run
scripts/agy-pair.py run -- --continue
scripts/agy-pair.py run --token-mode=no-flag
make shim && scripts/agy-pair.py run --token-mode=shim

# Detached: each named pair has its own tmux session.
scripts/agy-pair.py start --session audit
scripts/agy-pair.py attach --session audit
# Detach with Ctrl-b d; both processes keep running.
scripts/agy-pair.py status --session audit
scripts/agy-pair.py restart --session audit
scripts/agy-pair.py stop --session audit
```

`run` and `start` accept the same launch options; put agy's arguments after
`--`. For example, `run --watch-interval=2s -- --conversation ID` resumes a
conversation with a two-second watcher interval. `--reader /path/to/agy-reader`
selects another build. Restart reuses the original arguments, token mode, and
working directory, with a new token and log directory; `--continue` or `--conversation`
is needed if you want agy to resume a conversation on every restart.
tmux runs the detached pair directly, not through your login shell, so agy
receives its arguments exactly as given even when that shell is fish or another
shell that quotes differently from `sh`.

The helper prints the private per-run directory containing `reader.log` and
`agy.log`, a link to agy's log under `--root`; use `tail -f /path/to/reader.log`
to inspect sync activity. Logs remain after shutdown. `--log-dir /path/to/logs`
selects the run directory's parent; agy's log stays under `--root`.
The helper does not print or save its token separately. `status` reports whether
the detached supervisor is running or has exited; the authenticated startup
message and reader log show readiness and sync results. An exited tmux pane
remains available for inspection until you stop or restart it.

The watcher polls every second by default and writes sidecars in the normal CLI
store, `~/.gemini/antigravity-cli`. `--root` changes only the store the reader
watches and where agy's log goes; it does not relocate agy's data or isolate
conversations. Inherited
`ANTIGRAVITY_*` endpoint, token, and reader-root overrides are cleared for the
pair. Existing agy sessions and installed watcher services are left running.

If either process exits, the helper stops its partner. Startup times out after
30 seconds (`--startup-timeout`; in `no-flag` mode it covers only agy's
listener); shutdown allows five seconds before killing
an unresponsive child (`--stop-timeout`). `stop` and `restart` wait up to 15
seconds for cleanup; increase their `--timeout` if you selected a longer stop
timeout. A foreground run preserves agy's exit status; startup or watcher
failure returns nonzero. Very short print-mode runs may exit before the pair
is ready or before the final watcher tick, so a successful launch alone does
not guarantee a final sidecar.

A process the helper is not allowed to signal, such as one an `--agy` wrapper
ran with `sudo`, is reported and left running; the rest of the pair still
stops. The helper also stops what such a process starts, but only what it
finds while it is still stopping the pair. It looks under that process on
each check during the stop timeout, and once more when the timeout ends and
it stops and kills what is left. It never waits for that process to exit. So
these are left running:

- anything it starts after the helper has finished. If everything else exits
  on SIGTERM, the helper finishes at once, so the command that
  `sudo -u "$USER"` runs once its password is typed is usually left running;
- anything it starts after the helper's one last look under it at the end of
  the timeout, even while the helper is still killing the rest. For a
  process that first refuses then, that look comes just after its refusal;
- anything started under a process that first refuses at the end of the
  timeout after the helper's first four looks there. It searches under such
  processes only in those four looks, so that it always finishes; this
  matters only for a chain of them, each started as the one before refuses;
- anything started after the helper's last look at the end of the timeout
  by a process it had stopped (SIGSTOP), when a process it may not signal
  keeps resuming that one (SIGCONT). This can happen however the stop ends:
  after a look that finds nothing new, when the resumed process starts one
  more just before the kill, or at the sixteenth look, where the helper
  stops looking so that it always finishes. Without such a resume, a stopped
  process cannot start another and the helper finishes within a few looks.
  The helper says so when new processes are still appearing at the
  sixteenth look, or when it sees a process it stopped running again; a
  resume just before the kill can go unnoticed. Either way, it kills
  everything it has found.
