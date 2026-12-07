# Watch mode

```bash
agy-reader --watch                       # 30s interval (default)
agy-reader --watch --watch-interval=10s  # custom interval
```

Polls every session root, fetches a trajectory for any conversation `.db` or
legacy `.pb` whose sidecar is missing or stale, and writes the sidecar
atomically. After writing the batch it resolves and stamps unambiguous
immediate-parent links across the sibling sidecars. With multiple roots (the
default when both stores exist) one
process runs one loop per root, with log lines labeled by surface; each loop
discovers and re-discovers its own daemon independently, so an IDE restart on
one surface never disturbs the other. Daemon errors are non-fatal —
connection-refused logs once per failure streak and the loop retries on the
next tick; a root whose daemon is down (e.g. the IDE is closed) simply waits.
SIGINT or SIGTERM drains in-flight work and exits cleanly. With
`--watch-idle-timeout` set, the process exits only once **every** root's
daemon has been idle that long.

Only one watch process syncs a session root at a time. It holds an operating
system lock on `<root>/.agy-reader-watch.lock` until it exits. An overlapping
watcher logs once that it is waiting, continues syncing its other roots, and
takes over on a later tick after the owner exits. This prevents different
reader versions from repeatedly invalidating each other's verification
records. The lock works across different cache directories and root symlinks,
and is released even if the owner crashes. Leave the lock file in place.
Watchers from before this locking support must be restarted with the updated
binary to participate.

If a default store is read-only, the watcher reports its path, keeps syncing
the writable stores, and retries the lock on each poll. A store selected with
`--root` or `ANTIGRAVITY_CLI_ROOT` must allow the watcher to open its lock
for writing.

On Linux, watch mode remembers successful SQLite and legacy protobuf verification checks in memory
and in `$XDG_CACHE_HOME/agy-reader/verification-<root-hash>.json` (normally
`~/.cache/agy-reader/`). A later tick or watcher process can reuse a check while
the database, WAL, rollback journal and sidecar retain the same file identity,
size, mtime and ctime. A missing WAL and a zero-byte WAL with a fresh or
absent WAL-index header count as the same state. SQLite can create those
empty files during a read. While the WAL has content, as it does for a session agy
still has open, the WAL-index header in the `-shm` file must also be unchanged,
and the WAL must hold no frames after the ones that header publishes. SQLite
writes a commit's WAL frames before it publishes them in that header, so a check
during a commit can see the previous content under the new WAL metadata, and
publishing changes only the header. If the writer stops before publishing, the
next connection to open the database makes the commit visible with no change on
disk. A session whose WAL has content is checked in full on every tick while its
header cannot be read consistently or its WAL holds unpublished frames. A
session whose rollback journal has content is always checked in full. Logs
distinguish `verification: N reused, M checked (P private, D deferred)`;
reused checks mean previously verified content with unchanged file metadata,
not a new content comparison. Both SQLite and legacy `.pb` checks are counted in
`reused` and `checked`; held unsupported sources are excluded from those counts,
while private or deferred reads during held-refusal re-reads are counted in
`private` and `deferred`. Legacy reuse tracks the source and
sidecar, and stops if a sibling SQLite file appears. A held unsupported source gets the
same reuse in memory: after one full read confirms its content is unchanged, it
is not read again until its file metadata changes or that confirmation expires
under the rule below. A held source whose WAL or rollback journal has content is
read on every tick.

On Linux and macOS, when a verification check misses the cache (an expired or
absent record) or re-reads a held refusal on a quiet WAL-format database, the
watcher reads a guarded in-memory copy of the main `.db` file instead of
opening the database through SQLite in place, so unchanged conversations get no
new `-wal` or `-shm` files and no `-shm` modifications. A `.db` source is quiet
when its SQLite header is WAL-format (bytes 18 and 19 are both `2`), its `-wal`
and `-journal` files are absent or empty, its size is at most 128 MiB, and its
raw metadata has been settled for more than two seconds. On Linux the copy opens
the file with `O_NOATIME` where permitted and rejects the snapshot if raw source
metadata changes during the read. Rollback-format databases, sources with WAL or
journal content, and files above 128 MiB keep the live read. If a quiet-shape
source changed within two seconds or a writer or reader raced the copy, the
check is deferred for that poll (counted as skipped, and held refusals stay held
without refreshing their match timestamp); after three consecutive deferrals of
the same source, the next check uses the live read and resets the count. Sync
fetches, provisional refusal captures, `doctor`, one-shot reads, and the paired
copy verifier always read the database live.

How long a check is reused depends on how long the session had been quiet when
it was checked, counted from the latest mtime or ctime of the database, a WAL or
rollback journal with content, and the sidecar. A session that changed in the
last 20 minutes or so keeps a limit of four to five minutes. A quieter one is
reused for a quarter of its quiet time: 15 minutes after an hour of quiet. The
limit stops growing at five to six hours, reached after about a day of quiet,
and never reaches six hours. Both limits are staggered by source. Any change the
comparison above can see, such as a write, a chmod or a newly published WAL
commit, still forces a full check on the next tick, however long the limit; the
limit only bounds how long a change that leaves all of that metadata as it was
could go unnoticed. ctime is set by the kernel and cannot be set back, so
backdating a file's mtime cannot lengthen reuse. Entries are discarded
across reboots or verification-profile/cache-format changes. Only full successful
checks create entries; errors and incomplete results remain retryable. The cache
contains paths, file metadata, and an optional `Read` diagnostic (`"private"` or
`"live"`), not transcript content or credentials. It is
written atomically with private permissions; missing or damaged cache files cause
full checks, and write failures leave the watcher working with its memory cache.
Deleting the cache files is safe. Other platforms retain full checks.

`doctor` and one-shot operations always verify independently. This optimization
assumes ordinary local filesystem metadata behavior; it is not protection against
someone deliberately forging cache files or filesystem metadata. A changed active
session still needs content verification and, after a successful sync, parent-link
resolution across the sidecar corpus.

On Linux and macOS, run `agy-reader --watch` under the same account as a normal
`agy` session. The reader checks the daemon's open session log and listening
socket, then uses the credentials agy exports to a readable tool process. On
macOS, this means a subprocess started by that `agy`, such as a shell command.
The watcher keeps the token in memory after the tool exits, so later text-only
turns can sync. A new watcher or `doctor` needs to see a live tool process to
discover the token for a plain launch. Commands shorter than the watch interval
can finish between polls. The macOS CLI path was verified with agy 1.5.10 on
Apple Silicon.

**Single-user Linux machines only:** for reliable discovery even while agy is
idle or the watcher restarts, launch agy with a fresh token:

```sh
agy --csrf_token="$(uuidgen)"
```

Keep `--csrf_token` first, before any other agy arguments. This launch flag was
verified with agy 1.2.5 but is omitted from its help output. agy-reader reads it
from the live process's arguments and pairs it only with the HTTP listener
recorded in that process's open log. It does not change the token of an
already-running agy session.

A command's arguments are world-readable on Linux through
`/proc/<pid>/cmdline`, unlike its environment. On a host you share with other
Unix accounts, anyone with a local login can therefore read a launch token,
find the loopback listener, and make authenticated RPCs to the daemon —
including listing and reading conversations. Do not use the launch
flag there; stay on the exported-environment path above, which keeps the token
out of other users' reach, or use the test-pair helper's `no-flag` or `shim`
mode ([Running a test pair](test-pair.md)), which pair a watcher with agy without
putting the token in any process's arguments. On a shared host, mounting
`/proc` with `hidepid=invisible` (or `hidepid=2`) also hides other accounts'
processes, including their arguments. agy-reader itself never logs the token or
writes it to disk.

An agy started by the test-pair helper in `shim` mode shows only a placeholder
in its arguments. Its token stays in agy's own `/proc/<pid>/environ`, which only
your user and root can read, and discovery reads it there. So a watcher you
start yourself, such as the systemd service, can authenticate to that agy even
while it is idle.

CLI process discovery requires an open daemon log under the selected root
(`cli.log` or `log/cli-*.log`). Linux uses `/proc` in the same network namespace.
macOS uses the system `/usr/sbin/lsof` to check the daemon's files and sockets,
and the OS process table to find readable tools under the same user. Restricted
process access, custom log locations, and other platforms can use the
`ANTIGRAVITY_DAEMON_URL` and `ANTIGRAVITY_CSRF_TOKEN` overrides.

### Shared CLI server

agy 1.5.25 added an experimental shared server: with
`AGY_ENABLE_SHARED_SERVER=1`, `agy server start` runs one background language
server, and interactive `agy` sessions started afterwards attach to it. Their
conversations run in the server, so they keep going after the terminal closes.
`agy -p` does not attach.

The server publishes its port and token in `daemon/cli-server.json` inside the
CLI store and logs to `daemon/cli-server.log`. On Linux and macOS, agy-reader
uses that server first. It reads the file only when it and the `daemon`
directory belong to you and nobody else can write them. It uses the token only
after checking that the process the file names is a running agy that has this
store's `cli-server.log` open and listens on the published port, and that the
log names that port as HTTP. A file left behind by a crashed server fails those
checks and is ignored.

A session attached to the server still starts a local language server of its
own, but that server holds none of the session's conversations and rejects the
shared server's token. Discovery skips a session whose log says it attached.
Sessions started apart from the server remain candidates when a conversation
fetched from the server is incomplete. A conversation that is on no disk yet
and that the server cannot serve is asked of those sessions too, for at most
5 seconds each.

If you pin `ANTIGRAVITY_DAEMON_URL` to the server's address, written as an IP
address such as `http://127.0.0.1:41767`, the reader sends the published token
with it. It sends no token to a host name such as `localhost`, which can reach
another service over IPv6.

`doctor` reports a `shared:` line whenever a published server was not used,
with the reason, including when `ANTIGRAVITY_DAEMON_URL` pins another address.

The watcher confirms the shared server once per poll, just before syncing. When
it cannot, it stops sending the server's token. An unpinned watcher also drops
the address and looks for another daemon; one pinned with
`ANTIGRAVITY_DAEMON_URL` keeps trying the pinned address, without the token
unless `ANTIGRAVITY_CSRF_TOKEN` supplies one. If the server stops after that
check and another program takes its port within the same poll, that program can
still receive the token. A shared server that keeps returning an outdated copy
of a conversation is asked again on each poll before a standalone session is,
which slows those polls but does not change what is written.

Only version 1 of `cli-server.json` is accepted. If a later agy changes it,
discovery falls back to the other methods and `doctor` reports why.
Authentication rejection stops the batch
with one `authentication failed; sync blocked` message per poll instead of
repeating the same failure for every session.
