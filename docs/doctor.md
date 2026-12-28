# Doctor

`agy-reader doctor` checks the daemon connection, version compatibility,
sidecar verification status, and watcher. Start here when sessions are missing
from sync output or a downstream tool is showing stale transcripts. It checks
the reader's state; it does not verify that a downstream tool has ingested the
sidecars.

```bash
agy-reader doctor
```

```text
  surface:     cli
  daemon:      reachable (http://127.0.0.1:51847)
  agy version: 1.2.14  (compatible)
  sidecars:    SQLite 23 verified, 0 incomplete, 0 unknown (supported daemon projection)
  watch:       running

  exit 0 — healthy
```

It checks the following:

- **surface** — whether the root belongs to the CLI (`agy`) or the Antigravity
  IDE, which determines where the daemon's port (and CSRF token) are discovered
  from.
- **daemon** — whether the Antigravity daemon is reachable, resolved the same
  way the CLI does: a pinned `ANTIGRAVITY_DAEMON_URL` if set, otherwise
  CLI process discovery (with `cli.log` fallback) or the IDE's
  `language_server.log`. An
  unpinned daemon that is simply not running is informational (it runs only
  while `agy`/the IDE is open). A pinned override that is unreachable is
  actionable, since a stale pin never self-heals and the CLI would keep using
  it.
- **csrf** — whether a CSRF token was discovered. CLI roots show this line when
  a token is available; IDE roots always report it. A reachable IDE
  daemon with no token is actionable: every RPC would be
  rejected until a token is found or pinned via `ANTIGRAVITY_CSRF_TOKEN`.
- **auth** — a reachable CLI daemon that rejects a read-only RPC is reported as
  `rejected — sync blocked`, and fails doctor even if the IDE root is healthy.
  With a plain CLI launch, run doctor while agy is running a readable external
  tool so doctor can discover the current token itself.
- **agy version** — the running `agy --version` compared against the baseline
  recorded in `COMPATIBILITY.md`. For a CLI store, a skew means the format audit
  should re-run. The desktop IDE runs its own daemon, so for an IDE store a skew is
  only a warning about the separate CLI and does not fail the check.
- **sidecars** — SQLite and legacy encrypted `.pb` sessions are verified,
  incomplete, or unknown using native source checks, as in watch mode. Legacy
  files must authenticate and decode before their daemon responses can qualify.
  `verified with executor metadata checked but not saved` counts fully checked
  sessions that were too large to save whole. For `verified transcripts`, those
  records were not checked; a line below lists the sessions, why the last check of
  one failed, and the command that checks them. Another line lists checked sessions
  whose records could not be read again in time; run doctor again for those. Both
  are current. See
  [completeness.md](completeness.md#partial-responses-and-verified-transcripts).
- **transcripts** — shown only when there is something to report: transcripts
  saved unverified, newer versions saved unverified beside an older transcript
  (`*.trajectory.unverified.json`, see the
  [sidecar contract](sidecar-contract.md)), and files that cannot be read.
- **watch** — On Linux, `running` means a watcher holds the exact store lock
  and its recorded polling path still reaches that store. The record lives in
  the watch process and is linked to the locked descriptor. Doctor reads the
  record and checks the kernel's lock information without opening the store
  lock. It reports `unknown` when a watcher is expected to cover the store but
  ownership cannot be confirmed. This includes older watchers with no polling
  record, newly discovered stores outside the watcher's startup paths, and
  stores waiting on a shared lock. `not running` means the scan found no
  watcher for the store. Other platforms report `unknown` for watch ownership.

With multiple roots (the default when both stores exist), `doctor` prints one
block per root, each headed by its root path, and a single exit line.

**Exit codes:** `0` when nothing is actionable, non-zero when there is — stale
or missing sidecars (run `agy-reader --watch` to refresh them all, or
`agy-reader --sync <cascade-id>` per session), an agy-version skew versus the
recorded baseline when a CLI store is checked, or a pinned `ANTIGRAVITY_DAEMON_URL` that is unreachable (a
stale pin never self-heals, since `agy` rebinds a new port each start). A daemon
that is simply not running with no pin is not by itself an error, so `doctor` is
safe to wire into a health check that runs while `agy` is closed.

A store whose conversations could not all be read (an unreadable entry, such as
a link into a folder you cannot search, or a folder that cannot be listed) also
exits 1 and is named in its block. Another root being healthy does not offset
it, even for a discovered root. An unreadable old `.pb` that sits beside a
readable `.db` of the same conversation is listed on an `ignored:` line and does
not count. See [Troubleshooting](troubleshooting.md).

With multiple roots, explicitly requested roots (`--root` or
`ANTIGRAVITY_CLI_ROOT`) are hard requirements: any unhealthy one fails the run.
A discovered root with an unavailable daemon can report *waiting* while another
root is healthy, provided it has no incomplete or unknown native sidecars.
Missing sidecars and older sidecars without completeness evidence are
unknown, so they fail doctor even when their daemon is closed and another root
is healthy. Legacy `.pb` conversations follow the same rule. All-roots-unhealthy,
CLI authentication rejection and an agy-version skew of an existing CLI store also
exit non-zero.
