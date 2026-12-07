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
such as `--watch-interval=2s` helps catch tools that finish quickly. If you set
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

**`no sessions found`**

Set `ANTIGRAVITY_CLI_ROOT` (or pass `--root`) if your sessions are not at the
default locations `~/.gemini/antigravity-cli` / `~/.gemini/antigravity`.
