# Troubleshooting

**`Auto-discovery failed and ANTIGRAVITY_DAEMON_URL is not set`**

On Linux and macOS, `agy-reader` first looks for a running
[shared CLI server](watch-mode.md#shared-cli-server) in the store's
`daemon/cli-server.json`, then for the active CLI process and its
credentials. As a fallback, it scans `cli.log` inside the
session root directory
(`~/.gemini/antigravity-cli/` or `$ANTIGRAVITY_CLI_ROOT`) to locate the active
HTTP port. For an IDE root (`~/.gemini/antigravity`) it scans
`~/.config/Antigravity/logs/language_server.log` instead — that log only exists
once the IDE has run on this machine.

If the log file is missing, empty, or the server is unresponsive, auto-discovery
will fail. You can troubleshoot by:

1. Ensuring `agy` is running, as the daemon is only active during an active
   session.
1. Manually overriding the port if necessary. Find the port using:
   ```bash
   ss -tlnp 2>/dev/null | grep agy            # Linux
   pgrep -x agy                             # macOS: find the CLI PID
   lsof -nPa -p <pid> -iTCP -sTCP:LISTEN     # macOS: inspect that PID's listeners
   ```
   Use the port explicitly logged as `for HTTP`, not the HTTPS/gRPC port.
   For CLI versions that require CSRF, also supply the matching token exported
   to a CLI tool process. Export the HTTP endpoint manually:
   ```bash
   export ANTIGRAVITY_DAEMON_URL=http://127.0.0.1:<port>
   ```

**`authentication failed; sync blocked` on macOS**

Start the watcher under the same macOS account as `agy`. If the daemon is idle,
wait for agy to run a shell command or another external tool. A shorter interval
such as `--watch-interval=2s` helps catch tools that finish quickly. On a Mac
only you use, you can instead start agy with its own token, which the reader
finds even while agy is idle: `agy --csrf_token="$(uuidgen)"`. See
[Watch mode](watch-mode.md) for why not to do this on a shared Mac. If you set
an endpoint or token override for a previous session, unset it and restart the
watcher. Use `agy-reader doctor --root "$HOME/.gemini/antigravity-cli"` while the
tool is running to check authentication and sidecar coverage.

**`connection refused`**

The daemon only listens while `agy` (Antigravity CLI) is running, and the port
changes each time `agy` restarts. Ensure `agy` is running. If you are manually
specifying `ANTIGRAVITY_DAEMON_URL`, remember to update the port to match the
new session.

**`daemon error 5xx` or unknown cascade id**

The daemon only knows about sessions it has loaded. Calling `LoadTrajectory`
first (which `agy-reader` does automatically) usually solves this, but the
daemon will refuse if the session truly doesn't exist or its key is unavailable.
The current daemon `LoadTrajectory` request accepts only a cascade ID and
resolves it under `conversations/`; `implicit/` files are hidden by default and
are not synced by watch mode. Use `--list --include-implicit` only when
debugging those unsupported background traces.

**`read <store>/conversations/<id>.pb: ... permission denied` (or `too many levels of symbolic links`)**

One entry in a conversations folder could not be read, for example a symbolic
link whose target is in a folder you cannot search, or a link that points at
itself. The entry is named and never hides the readable conversations, in its
store or any other. What it changes beyond that follows from what you asked for:

- `--list` with default roots warns and succeeds. With `--root` or
  `ANTIGRAVITY_CLI_ROOT` it prints every readable conversation from every
  root, then exits 1 naming each entry: you named the store, and the entry may
  be one of its conversations. A folder that cannot be listed at all fails the
  same way.
- A fetch by ID works as usual unless the entry is, or may be, that
  conversation's source (its filename is the ID, and no readable `.db` of that
  ID shadows it). Then the fetch fails and names the entry, and no daemon is
  asked for a transcript there is no source to check. With `--root` or
  `ANTIGRAVITY_CLI_ROOT`, a root holding such an entry fails the fetch unless
  an earlier root holds the ID readably. With default roots that store is skipped with a warning: another store that
  holds the ID readably can still serve it (checked against its own copy), and
  when none does the fetch fails. A store that cannot be listed at all is
  skipped the same way, but it does not stop a daemon from answering an ID that
  is on no disk.
- `doctor` exits 1 and names the store, even when another store is healthy.
- `audit-qualify` qualifies the IDs you pass unless the entry has one of their
  names, which it refuses with the entry named. `audit-sweep` fails, since it
  covers every conversation.
- `--watch` logs the entry each poll and syncs the readable conversations as
  it would without the entry. The entry never makes it exit, or stop syncing,
  sooner than before.

An unreadable `.pb` beside a readable `.db` of the same conversation changes
none of this: the `.db` wins and the `.pb` is never read, so it is named in a
warning (`doctor` prints an `ignored:` line) and nothing more. An unreadable
`.db` beside a readable `.pb` is not harmless, because the `.db` would have won.
Fix the link or its target's permissions to clear the report.

**`no sessions found`**

Set `ANTIGRAVITY_CLI_ROOT` (or pass `--root`) if your sessions are not at the
default locations `~/.gemini/antigravity-cli` / `~/.gemini/antigravity`.
