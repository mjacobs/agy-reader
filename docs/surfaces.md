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

Two things differ from the CLI, and both are handled automatically:

- **Port discovery.** The IDE daemon logs its ephemeral HTTP port to
  `~/.config/Antigravity/logs/language_server.log` (the platform config dir on
  macOS/Windows) instead of a `cli.log` inside the session root. agy-reader
  detects an IDE root — no `cli.log`, plus the `antigravity_state.pbtxt` marker
  or the default IDE path — and reads the right log. `ANTIGRAVITY_DAEMON_URL`
  still overrides everything.
- **CSRF.** The IDE launches its daemon with `--csrf_token <token>`, and that
  daemon rejects RPCs missing the matching `x-codeium-csrf-token` header. The
  CLI in agy 1.2.4 also requires a token; older CLI daemons may not. For the IDE,
  agy-reader reads the token
  from the newest daemon spawn command recorded in the IDE's `main.log` (a fresh
  token is minted on every IDE restart) and attaches the header only when a
  token was found. Set `ANTIGRAVITY_CSRF_TOKEN` to override discovery.

As with the CLI, the daemon only runs while the IDE is open; sidecars written
earlier remain readable after it closes.

## T3 Code Antigravity ACP sessions

T3 Code's Antigravity provider runs the CLI's language server as
`antigravity acp --gemini-dir ~/.t3/userdata/providers/antigravity/<hash>
--app-data-dir antigravity-acp`. Its conversations live in that directory's
`antigravity-acp/conversations/` in the CLI's format, and each server start
logs its ports to `antigravity-acp/log/acp-server-<time>-<pid>.log`; there is
no `cli.log`.

A bare invocation covers every such root that exists, after the CLI and IDE
stores. To pin one, pass it with `--root`. On Linux the daemon is found from
the running `antigravity acp` process and the log it holds open; otherwise
agy-reader checks the port in the newest `acp-server-*.log`. It requests a
trajectory listing without credentials and uses the port only if the response
contains a `trajectorySummaries` map. If the server requires authentication
for this check or returns an empty JSON object, discovery reports the port
and log and stops. To use a daemon you have identified independently, set
`ANTIGRAVITY_DAEMON_URL` to its HTTP address.
