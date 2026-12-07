# Antigravity 2.0 (IDE) and T3 Code sessions

## Antigravity 2.0 (IDE) sessions

Antigravity 2.0 stores its conversations at `~/.gemini/antigravity` in the
same shape as the CLI (`conversations/<uuid>.db`, identical SQLite schema — see
[`COMPATIBILITY.md`](../COMPATIBILITY.md)) and runs the same language-server daemon
with the same RPCs. (Sessions from the deprecated pre-2.0 IDE share the same
store.)

**No configuration is needed**: when the store exists, a bare invocation covers
it automatically. `--list` gains a surface column (`cli`/`ide`) whenever more
than one root is in play, `--watch` runs one loop per root in a single process,
and `doctor` reports each root as its own block.

To pin the roots explicitly, pass `--root` — it is repeatable, and explicit
roots suppress store discovery entirely (as does `ANTIGRAVITY_CLI_ROOT`, which
pins a single root):

```bash
agy-reader --root ~/.gemini/antigravity --list           # IDE store only
agy-reader --root ~/.gemini/antigravity <cascade-id>
agy-reader --root ~/.gemini/antigravity-cli --root ~/.gemini/antigravity --watch
agy-reader --root ~/.gemini/antigravity doctor
```

When a cascade id is fetched with multiple roots active, the roots are searched
in order and the daemon, CSRF configuration, and sidecar location all follow
the root that holds the session. An id that is on no root's disk (e.g. one the
daemon holds only in memory) is probed against each root's daemon in order.

The IDE publishes its connection details separately from the CLI.

- **Port discovery.** The IDE daemon logs its ephemeral HTTP port to
  `~/.config/Antigravity/logs/language_server.log` (the platform config dir on
  macOS/Windows) instead of a `cli.log` inside the session root. agy-reader
  detects an IDE root — no `cli.log` and no shared CLI server files
  (`daemon/cli-server.json` or `daemon/cli-server.log`), plus the
  `antigravity_state.pbtxt` marker or the default IDE path — and reads the
  right log. The CLI's shared server writes that marker too, so its files
  take precedence. `ANTIGRAVITY_DAEMON_URL`
  still overrides everything.
- **CSRF.** Desktop 2.36.0 passes a fresh token to the daemon in its
  environment. On Linux, agy-reader uses the PID in the IDE startup log and
  checks that the standalone server for the default IDE store owns the
  logged loopback HTTP listener before reading its credential. For older
  desktops, the reader can use the token in the latest `main.log` spawn.
  On other platforms, set `ANTIGRAVITY_CSRF_TOKEN` for a desktop release
  that supplies its token only in the process environment. The override
  also applies on Linux.

As with the CLI, the daemon only runs while the IDE is open; sidecars written
earlier remain readable after it closes.

See the [desktop 2.36.0 qualification](compatibility/antigravity-2.36.0.md) for
the verified export and RPC behavior.

## T3 Code Antigravity ACP sessions

T3 Code's Antigravity provider runs the CLI's language server as
`antigravity acp --gemini-dir ~/.t3/userdata/providers/antigravity/<hash>
--app-data-dir antigravity-acp`. Its conversations live in that directory's
`antigravity-acp/conversations/` in the CLI's format, and each server start
logs its ports to `antigravity-acp/log/acp-server-<time>-<pid>.log`; there is
no `cli.log`.

A bare invocation covers every such root that exists, after the CLI and IDE
stores. To pin one, pass it with `--root`. If
`~/.t3/userdata/providers/antigravity` itself cannot be listed (for example,
its permissions were changed), agy-reader cannot find the stores inside it.
`--list`, `--watch` and a fetch then warn when they start. `doctor` names the
directory and exits 1. `usage` warns, and fails if it read nothing else. On Linux the daemon is found from
the running `antigravity acp` process and the log it holds open; otherwise
agy-reader checks the port in the newest `acp-server-*.log`. It requests a
trajectory listing without credentials and uses the port only if the response
contains a `trajectorySummaries` map. If the server requires authentication
for this check or returns an empty JSON object, discovery reports the port
and log and stops. To use a daemon you have identified independently, set
`ANTIGRAVITY_DAEMON_URL` to its HTTP address.
