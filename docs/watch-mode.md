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
daemon has been idle that long. A root is never idle after a single poll: when
the interval is at least the timeout, it still gets a second poll before the
process exits (agy-reader#kgvv).

The stores take turns within a poll. When T3 Code's port accepts connections but does
not answer, the watcher waits up to 2 seconds once and then goes on with the other
stores. The request stays open for up to 10 seconds, and the next poll of that store uses the
answer. Until then the store keeps the address it had and the poll does not count toward
the idle timeout. A port that has not answered within 10 seconds counts as idle again, and each
later request to it holds up a poll for at most 150 milliseconds.

When the daemon's full response matches the saved conversation but its
ordinary response keeps differing in content, watch retries that conversation
after 30 seconds, 2 minutes, 10 minutes, then hourly. The first poll after
each deadline retries it. A change to the source fingerprint, sidecar,
verification profile or daemon endpoint releases the hold on the next poll. A
different failure or a successful fetch ends the streak. This state lasts for
one watcher process. Other conversations keep their normal polling interval.

Every other mismatch can pass without a file changing, for example while the
daemon is catching up, so it is normally retried every 30 seconds. Transcript
capture failures and failed attempts by the test pair's isolated verifier keep
their own schedules. While the daemon is refusing another conversation's
credential, a conversation on a longer hold is tried again after 30 seconds,
since an answer for it shows that the credential still works. Such a try does
not lengthen the delay.

A daemon that loaded a conversation while another agy process was still writing
it keeps serving that [early copy](verification.md). Watch retries it after 30
seconds, 2 minutes, then every 10 minutes while the copy stays the same. The
changes listed above release this hold too. A longer wait also ends, once 30
seconds have passed since the last try, when

- another daemon for the same store appears, since it may have the full
  conversation and may not run for long. The wait then starts again at 30
  seconds. A watcher pinned to one daemon URL does not look for others;
- the last poll could not reach the daemon, since a restarted one reads the
  conversation again.

If a daemon that was already running replaces its early copy with the full one
and nothing else changes, the conversation can take up to 10 minutes to sync.
The wait does not grow while another daemon for the store is still catching up
on the conversation or sends an invalid reply. It does grow while that daemon
cannot be reached or returns an error. An early copy of a conversation
too large for a full response is still retried every 5 minutes when its record
totals differ from the saved ones.

Only one watch process syncs a session root at a time. It holds an operating
system lock on `<root>/.agy-reader-watch.lock` until it exits or the root leads
to another store, for example because a link changed. A poll that is running then
stops, and the next one gives up the old lock and syncs the other store only once
it holds that one's lock. A store that it cannot lock at that point is not an
error: it logs the reason and tries again on each poll. An overlapping
watcher logs once that it is waiting, continues syncing its other roots, and
takes over on a later tick after the owner exits. This prevents different
reader versions from repeatedly invalidating each other's verification
records. The lock works across different cache directories and root symlinks,
and is released even if the owner crashes. Leave the lock file in place.
Watchers from before this locking support must be restarted with the updated
binary to participate.

A poll writes each sidecar strictly inside a handle opened on the locked store's
directory (verified against the lock before use) and refuses symlinks inside the store
that point outside it (such as an external `conversations` link). A link that changes
while the poll runs cannot send a write to another store—even when the store's link-free
path is too long for the system (Linux refuses 4,096 bytes, as for a store of 4,029
bytes or more with UUID sidecars, or about 4,080 bytes behind a short link). That
deep-store protection covers legacy `.pb` sources and sidecar writes; SQLite `.db`
sources still need their resolved database path to fit the system limit so SQLite can
open them.

The parent-link pass after syncing also stays strictly inside a handle opened on the
locked store's `conversations` folder (refusing external symlinks there too), and runs
only when the locked store's link-free path for that folder and its watched sidecars fits
the system's path limit. If that path is too long there, the pass is skipped with a log
line rather than walking the root as given, whose links could move during the pass.

Two roots can be names of one store, or become so while the watch runs, for
example when a missing link appears. One of them syncs the store and the other
stands by: it does not wait for the lock, and does not keep the process from
ending as idle. They count as one store only while both can be opened. If the
first root closes, comes to lead to another store, or is a default store that
needs too many links to open, the other root syncs the store from the next poll
on, until the first one opens it again.

If a default store is read-only, the watcher reports its path, keeps syncing
the writable stores, and retries the lock on each poll. A store selected with
`--root` or `ANTIGRAVITY_CLI_ROOT` must allow the watcher to open its lock
for writing.

On Linux, watch mode remembers successful SQLite and legacy protobuf verification checks in memory
and in `$XDG_CACHE_HOME/agy-reader/verification-<root-hash>.json` (normally
`~/.cache/agy-reader/`). On macOS, which has no boot ID to tie a saved record
to, it remembers them in memory only, so a new watcher process starts with full
checks. A later tick or (on Linux) watcher process can reuse a check while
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
rollback journal with content, and the sidecar. A sidecar the watcher wrote
itself, parent link included, does not count while it stays exactly as written,
so an upgrade that rewrites every sidecar does not shorten reuse for
conversations that have long been quiet. A session that changed in the
last 20 minutes or so keeps a limit of four to five minutes. A quieter one is
reused for a quarter of its quiet time: 15 minutes after an hour of quiet. The
limit stops growing at five to six hours, reached after about a day of quiet,
and never reaches six hours. Both limits are staggered by source. Any change the
comparison above can see, such as a write, a chmod or a newly published WAL
commit, still forces a full check on the next tick, however long the limit; the
limit only bounds how long a change that leaves all of that metadata as it was
could go unnoticed. ctime is set by the kernel and cannot be set back, so
backdating a file's mtime cannot lengthen reuse. Entries are discarded
across reboots or verification-profile/cache-format changes. Which sidecars the
watcher wrote is kept across a restart, also into a build with other verification
rules: every session is then checked once under the new rules, and quiet ones get
their long limit back at once. A reboot or a new cache format forgets it, on
macOS every restart of the watcher does, and so
does a watcher killed before it finishes a poll for that poll's writes; those
sessions start again from the short limit. Only full successful
checks create entries; errors and incomplete results remain retryable. The cache
contains paths, file metadata (including that of each sidecar the watcher
wrote), and an optional `Read` diagnostic (`"private"` or
`"live"`), not transcript content or credentials. It is
written atomically with private permissions; missing or damaged cache files cause
full checks, and write failures leave the watcher working with its memory cache.
Deleting the cache files is safe. Platforms other than Linux and macOS retain
full checks.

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
can finish between polls. The macOS CLI path was verified with agy 1.5.10 and
1.6.4 on Apple Silicon.

**Single-user machines only:** for reliable discovery even while agy is
idle or the watcher restarts, launch agy with a fresh token:

```sh
agy --csrf_token="$(uuidgen)"
```

Keep `--csrf_token` first, before any other agy arguments. This launch flag was
verified with agy 1.2.5 on Linux and 1.6.4 on macOS but is omitted from its help output. agy-reader reads it
from the live process's arguments and pairs it only with the HTTP listener
recorded in that process's open log. It does not change the token of an
already-running agy session.

A command's arguments are world-readable, on Linux through
`/proc/<pid>/cmdline` and on macOS through `ps`, unlike its environment. On a host you share with other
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
fetched from the server is incomplete. For a saved conversation, each recovery
attempt shares one 30-second deadline across its requests. For a conversation
that is still only in memory, each standalone session gets up to 5 seconds.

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
unless `ANTIGRAVITY_CSRF_TOKEN` supplies one. The explicit credential is also
used when the reader tries another daemon through automatic fallback. If the
address is pinned, the server stops after confirmation and another program takes
its port within the same poll, that program can still receive the token. The watcher still tries
the shared server first on each poll if it keeps returning an outdated copy.
That slows the poll, and the reader verifies the copy before writing it.

Only version 1 of `cli-server.json` is accepted. If a later agy changes it,
discovery falls back to the other methods and `doctor` reports why.
A rejected credential is reported with one `authentication failed; sync
blocked` message per poll, however many conversations it refused. In a poll
that synced another conversation the message reads `authentication failed; N
other conversation(s) synced this poll` instead.

A daemon that rejects the credential (HTTP 401 or 403 when fetching a
conversation) counts toward `--watch-idle-timeout` the same way as a daemon
that is down, so a watcher that every daemon rejects exits instead of retrying
forever. The rejection stays in force until a request succeeds with the
credential (a fetch, or, for a directly reachable daemon, a listing the reader
already sends, such as the check after a fetch error that quotes a refused
connection) or discovery finds a different endpoint or token. Through a forward
proxy only a fetch that returns a conversation counts. Until then, a poll that
only shows that the daemon's port is open, or that gets an error such as HTTP
503, does not reset the idle clock.

While the rejection stays in force, a poll does not read every stale
conversation again (agy-reader#mcfe). A conversation whose last check found it
stale, and whose source and sidecar have not changed since, is first sent only
the fetch's opening `LoadTrajectory` request. If the daemon refuses that with
HTTP 401 or 403, the refusal counts exactly as a refused fetch would, and the
conversation's database is not read. Any other answer goes on to the full check
and fetch, so every conversation is still tried every poll, and one the daemon
serves again syncs in that poll. The log says `credential still rejected; N
unchanged stale conversation(s) refused without re-reading their databases`.
Before, every poll read each unsynced database twice; with about 490 CLI
conversations that cost about 1.7 CPU cores. The remembered verdicts are kept
in memory only, so a restarted watcher checks everything once.

A poll in which any conversation syncs does not count toward the idle timeout,
whichever daemon served it: the watcher's own daemon, a standalone session that
served it after the shared CLI server failed, or an isolated agy that verified a
copy. That holds for the whole poll, also when the same poll was refused or
then found its daemon unreachable. Matt's rule, on agy-reader#8d4y
(2026-12-07): "any successful sync keeps watch running for that poll,
regardless of route." The poll does not change whose refusal it was: a
refusal stays the refusing daemon's own. A sync through another daemon does
not make it forbidden-only, does not end a remembered forbidden-only
conversation, and does not clear the rejection, so once nothing syncs, the
refusals count toward the idle timeout again.

A refusal does not end the poll: the reader still fetches every other
conversation that needs it, so one refused conversation cannot hide another
that the daemon serves. A refused conversation is tried again on every poll.
When the daemon serves one conversation (returns its trajectory, even if the
reader then cannot save it) and refuses another in the same poll, with the same
endpoint and token, the refusal is about that conversation, not
the credential: it does not count toward the idle timeout, though the next
poll still rediscovers the daemon. The reader then remembers that conversation
as forbidden-only. Later refusals of it do not count either, even in polls that
fetch nothing else, so the watch keeps running while other conversations are
up to date, as it did before refusals counted. A conversation stops being
forbidden-only when:

- the daemon that refused it serves it (returns its trajectory with the same
  endpoint and token; a standalone session or isolated agy serving it does not
  count);
- the endpoint or token changes, for example after the daemon restarts;
- it is no longer listed in the store.

For example, with `denied` always refused and `allowed` served, the first poll
syncs `allowed`, and later polls keep running while `allowed` is up to date, so
a change to `allowed` still syncs.

The daemon serves a conversation, for all of these rules, when a reply to that
fetch from the same endpoint and token carries a conversation identity (any
non-empty `cascadeId`; the reader does not compare it with the source's) or at
least one step. Every reply counts: the first trajectory reply, the full-detail
copy, each page of the remaining steps, the compact binary reply (its steps are
counted before the reader sets them aside), and the requests that save an
unverified transcript. Once one reply has carried the conversation, a refusal
or other failure later in the same fetch is not a rejected credential, for
example a refused full-detail copy or step page, or a page with more steps than
the daemon announced. A reply that carries neither, such as an empty `{}` or a
binary reply with an empty trajectory (whatever record totals it states), does
not count, and neither does a source the reader refuses after only loading it,
such as one with an empty persisted identity. A copy that an isolated agy
verifies counts only by the daemon's own replies to that fetch. A conversation
that a standalone session serves after the shared CLI server failed it, or
returned a copy that did not match the source, counts only by the shared
server's own replies: if the shared server returned the conversation before its
failure or even a stale copy of it, it served it; if it only failed or returned
nothing, it did not. After a mismatch the standalone session also becomes the
endpoint for the rest of that poll, and its own success and refusals are judged
with its own endpoint and token (agy-reader#zqm3).
The compact binary reply's conversation identity counts even when its header
carries a field this reader does not know.

Through a forward proxy, a listing that answers does not show that the daemon
accepted the credential: the proxy or the daemon may answer the listing without
checking it. Matt's rule, on agy-reader#qv0r (2026-12-08): "after an
authentication error through a forward proxy, reset the failure count only when
an authenticated fetch returns a conversation. A successful listing alone
doesn't prove the token was accepted." So refusals that a served conversation
does not explain count toward the idle timeout through a proxy too, whatever
the listing answers, and a later listing does not clear the rejection. A
forbidden-only refusal through a proxy still relies on the listing to show that
the daemon is reachable, as before.

For a directly reachable daemon, idle checks never send the credential. A poll
with nothing to fetch, such as an empty store or one whose sidecars are all
current, and the read-only lock retry only open a TCP connection, so the reader
learns about a rejected credential only when it next fetches a conversation.
Through a forward proxy a TCP connection proves nothing, so those checks send
the listing RPC with the credential through the proxy, as before. Its answer
shows the daemon is reachable; it does not clear a rejected credential.

## Known limits

- An up-to-date store with a directly reachable daemon keeps the process alive
  while its daemon's port is open, even if another store's daemon rejects the
  credential: the up-to-date store sends no request that could be rejected.
- An up-to-date watcher on a directly reachable daemon does not notice that its
  credential was revoked until a conversation changes and the fetch is refused.
  Until then the watch keeps running, as it did before rejections counted
  toward the idle timeout.
- Two stores can share one daemon and credential, for example the same pinned
  `ANTIGRAVITY_DAEMON_URL` and `ANTIGRAVITY_CSRF_TOKEN` through a forward
  proxy, and each store tracks rejection on its own (agy-reader#17vx). A store
  with nothing to fetch, such as an empty one, sends no fetch the daemon could
  refuse. Through the proxy its idle check sends only the listing, which the
  proxy or daemon may answer without checking the credential, so that check
  leaves the store's failure count at zero and the store never goes idle. The other store's
  refused fetches reach the idle timeout, but the process exits only once
  every store is idle, so it keeps polling and keeps sending those refused
  fetches until a conversation changes in the quiet store or you stop it.
  It is kept because letting one store's rejection idle the other would end a
  watch that keeps running today, which is how the watch behaved before
  rejections counted toward the idle timeout.
- If the credential is revoked while only forbidden-only conversations need
  fetching, the watch keeps running, because their refusals look the same as
  before. It notices once another conversation is refused, or discovery finds
  a different endpoint or token. This matches the behaviour before refusals
  counted toward the idle timeout.
- A conversation refused in a poll in which nothing else was served is treated
  as a rejected credential, even when the daemon would serve other
  conversations that are already up to date: nothing in that poll shows the
  credential works. This happens when the watch starts, or after the endpoint
  or token changes, with only refused conversations left to fetch. It holds
  through a forward proxy too: a listing that answers there does not show the
  credential works, so a restarted proxied watch whose only pending
  conversation is refused exits after its idle timeout.
- With a rejected credential, each poll sends one refused request per
  conversation that needs fetching, until the idle timeout.
- A store that lists no readable conversation because it cannot read its
  conversation entries, for example a `conversations` folder without search
  permission, does not go idle while the watcher has a daemon address for it
  (agy-reader#p40a). Each such poll logs the discovery error and returns
  before it contacts the daemon, and it clears the failure count, so a daemon
  that has stopped does not end the watch even with `--watch-idle-timeout`
  set. It is kept because the store may become readable and the watch then
  resumes syncing without a restart, and because counting these polls toward
  the idle timeout would end a watch that keeps running today. Fix the
  permission, or stop the watcher yourself. A store that still lists at least
  one readable conversation is not affected: it reaches the daemon check as
  usual. When the watcher has no daemon address for the store at all (no
  running agy was found and `ANTIGRAVITY_DAEMON_URL` is unset), each poll
  counts as idle before it reads the store, so `--watch-idle-timeout` still
  ends the watch, as it did before. Restart the watcher after fixing the
  permission and starting agy.
- While a default store's lock file is read-only, its idle check for a directly
  reachable daemon only opens a TCP connection, so a daemon that rejects the
  credential keeps that store from going idle.
- A conversation whose transcript is current, but whose check outlasts the
  five-second check deadline, is not fetched at its turn in the poll. It is
  fetched only once the poll would otherwise count toward the idle timeout
  (agy-reader#grsx). If the daemon stops partway through a poll, after that
  conversation's turn and before a later conversation is fetched, the poll
  counts, so watch can time out one poll earlier than before that change
  (`efa7bf8`), which fetched the slow conversation at its turn while the daemon
  still answered. This holds whatever makes the later conversation need a
  fetch, including a transcript that only a read of its database shows is out
  of date (agy-reader#n9g8). It is kept because every attempt to fetch the slow
  conversation earlier made watch time out early in other cases
  (agy-reader#wkdd).

## Rare failures and how to recover

These five are accepted limits. Each needs unusual timing, and each has so far
only been reproduced or worked out in constructed cases.

Four of them make watch report a rejected credential that in fact works. They all
also need a second conversation that the daemon refuses with HTTP 401 or 403.
The log says `authentication failed; sync blocked`, and with
`--watch-idle-timeout` set watch can then call the store idle (`daemon rejected
authentication for ~...; root is idle`) and, once every store is idle, exit.

Once the daemon is answering normally again, starting watch again helps if the
refused conversation is gone or the daemon now serves it, or if another
conversation needs saving and the daemon serves it. If the refused conversation
is all that watch has to fetch, the new watch reports the same and exits again
(see [Known limits](#known-limits)). In that case run it without
`--watch-idle-timeout`. It then keeps running and logging the message, and the
message clears once it saves a conversation.

- **The conversation listing fails briefly.** Saved transcripts are up to date
  but take more than five seconds to check, an error reply mentions a refused
  connection, and the listing that watch requests to check the daemon fails too.
  If later polls get no conversation from the daemon, the rejection stays after
  it has recovered, even once the refused conversation is gone.
- **A standalone session answers for the shared server.** This needs an unpinned
  watch with a shared CLI server and a standalone session, and a saved
  transcript that is up to date but slow to check. The shared server's error
  reply for it mentions a refused connection, and the standalone session then
  serves it. Watch asks the shared server for its listing only when a fetch ends
  in such an error. If none does, watch does not ask, and nothing shows that the
  credential works.
- **Copying a conversation for the test-pair verifier is slow.** The copy can
  take several seconds, and watch asks about the next conversation only after it.
  If the daemon could serve that one only for a short time, watch misses it in
  that poll. A conversation that still needs saving is asked for again on later
  polls. One whose saved transcript is up to date may not be, and then the
  message stays until watch saves a conversation, for example after one changes.
  Starting watch again does not clear it while the refused conversation is all
  there is to fetch. The [test-pair helper](test-pair.md) never combines the
  verifier with an idle timeout, so with the helper watch does not exit.
- **A forward proxy limits how many requests run at once.** Watch can ask about
  several conversations at the same time when the daemon has been serving early
  copies of them. If one slow request takes the proxy's only free slot, the
  proxy refuses the request that would have shown the credential works. Allow
  more simultaneous requests in the proxy. The rejection clears when a later
  fetch through the proxy returns a conversation, which can take a few polls.

The fifth leaves an archived conversation without its transcript saved. It needs
the test-pair verifier at work while agy archives the conversation, and a move
that takes the `.db` file to `archive/` but leaves its `-wal` file in
`conversations/`. If the two files then no longer read the same, watch logs
`write sidecar ... failed: ... persisted source and its WAL files disagree after
archive`. This can happen, for example, after a partial SQLite checkpoint while
another program is reading the database, or when a new reply reaches the `-wal`
file after a full checkpoint. To recover:

1. Check that nothing has edited the conversation since it was archived. If
   something has, stop here: the `-wal` file left behind may be out of date.
2. Copy the `.db` and `-wal` files somewhere safe.
3. Move the `.db` file from `archive/` back into `conversations/`, next to the
   `-wal` file. The next poll saves the transcript.
