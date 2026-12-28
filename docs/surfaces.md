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

**Links.** A root is the default IDE store by the directory its path opens,
not by how it is spelled (a `cli.log` or shared CLI server files in the
directory still mean the CLI). If `~/.gemini/antigravity` is a real directory,
any path that opens it is the IDE store. If it is a link to a store that moved,
a path counts when it goes through that name: `~/.gemini/antigravity-cli`
linked to `antigravity`, to `antigravity/.`, or to `antigravity/conversations/..`
is the IDE store, even when that `conversations` folder is itself a link to
another folder of the store, including one whose link goes up to `~/.gemini` and
names the store's folder again (`../moved/live`). Links are followed one element at a time, the way
the operating system follows them, with up to 40 links in each lookup: the
default IDE path (`~/.gemini` and the entry together) is one, and the root is
another. A relative link continues from the folder it sits in, and an absolute
link starts again at the root of the filesystem, so it leaves the store unless
its target goes back through `~/.gemini/antigravity`. A store that
`~/.gemini/antigravity` links to, such as the CLI store, stays the CLI store
when it is reached by its own name. That holds even when the same path first goes
through the entry, leaves it with `..`, names the store's folder, and then visits
a folder in it and returns (`antigravity/../antigravity-cli/conversations/..`). Only
a link that sits inside the store can lead back to it by another name.

**`..` in a root.** In a `--root` or `ANTIGRAVITY_CLI_ROOT`, a `..` leaves the
folder that the name before it opens, as it does for the operating system: if
`~/.gemini/antigravity/conversations` links to `~/archive/live`, then
`--root ~/.gemini/antigravity/conversations/..` reads `~/archive`. When the
operating system cannot apply the `..`, because the name before it is missing, a
file or a broken link, agy-reader opens nothing either, and shows that `..` as
`.. (cannot be opened)`. A root that needs more than Linux's 40 links, or is
longer than it accepts, is not opened either, even when each part of it would
open on its own; that `..` then also names the limit. Linux itself sometimes also
refuses a root of 21 to 40 links while mounts are being made elsewhere on the machine:
it counts the links it had already followed twice when it restarts the lookup. Such a
root looks unopenable for that moment and opens on the next try; up to 20 links this
does not happen. The same holds for `HOME`.
`--watch` logs that it cannot open such a root and keeps running, also past
`--watch-idle-timeout`. It tries the path again on every poll, and syncs the store
once the path opens. This includes a root whose names after the last `..` need too many
links on their own, such as `ok/../chain`. A `--root` or `ANTIGRAVITY_CLI_ROOT`
without any `..` that needs too many links ends `--watch` with the error instead. Only
an unopenable `HOME` still needs a restart after it is repaired.

**A relative root** starts at the folder the process is really in. After `cd`
through a link, `$PWD` still spells the link, but `--root ..` is the folder that
holds the link's target, for reading conversations and for finding the daemon.
So from inside a moved IDE store, `--root .` names the store by its new place,
not by the link at `~/.gemini/antigravity`. If that store has no
`antigravity_state.pbtxt`, pass `--root ~/.gemini/antigravity` instead.

A relative `HOME` is read by the same two rules, so a launcher that sets
`HOME=..` gets the stores and the IDE log in the folder above its working
directory.

As with the CLI, the daemon only runs while the IDE is open; sidecars written
earlier remain readable after it closes.

See the [desktop 2.40.1 qualification](compatibility/antigravity-2.40.1.md) for
the verified export and RPC behavior.

## T3 Code Antigravity ACP sessions

T3 Code's Antigravity provider runs the CLI's language server as
`agy acp` (or `antigravity acp`) `--gemini-dir ~/.t3/userdata/providers/antigravity/<hash>
--app-data-dir antigravity-acp`. Its conversations live in that directory's
`antigravity-acp/conversations/` in the CLI's format, and each server start
logs its ports to `antigravity-acp/log/acp-server-*.log`; there is
no `cli.log`.

A bare invocation covers every such root that exists, after the CLI and IDE
stores. To pin one, pass it with `--root`. If
`~/.t3/userdata/providers/antigravity` itself cannot be listed (for example,
its permissions were changed), agy-reader cannot find the stores inside it.
`--list`, `--watch` and a fetch then warn when they start. `doctor` names the
directory and exits 1. `usage` warns, and fails if it read nothing else. On Linux the daemon is found from
the running `acp` process and the log it holds open; otherwise
agy-reader checks the port in the newest `acp-server-*.log`. It requests a
trajectory listing without credentials and uses the port only if the response
contains a `trajectorySummaries` map. If the server requires authentication
for this check or returns an empty JSON object, discovery reports the port
and log and stops. To use a daemon you have identified independently, set
`ANTIGRAVITY_DAEMON_URL` to its HTTP address.

Another program can take over the port once the server has ended. So before
agy-reader sends a token to a T3 Code server, on every new connection, it checks
again that the server's own process listens there or, where it cannot see that
process, that the service answers the same listing without credentials. The token
then goes over that same connection. On Linux it remembers the listening socket that
passed, and a new connection to that same socket needs no other check. A service that
fails gets no token, and the watcher looks for T3 Code again. The same check protects
a CLI store whose agy process agy-reader can see.

The check has limits. A token can still reach the wrong program when:

- it answers the listing like T3 Code, or passes it on to T3 Code, and the server's own
  process is not running or not visible;
- there is no check: for a CLI daemon known only from `cli.log`, for the IDE, or with
  `ANTIGRAVITY_DAEMON_URL` set, where you chose the address. On Windows no process is
  visible, so a CLI store is never protected there;
- on Linux, it uses the same listening socket: the server handed that socket over, both
  sit behind one port forwarder, or both share the port on purpose (`SO_REUSEPORT`).

It can also delay or stop syncing:

- Outside Linux, a T3 Code server that closes the connection after every answer, or
  whose log was truncated, may get no token, so its conversations are not synced. A
  listing that stalls can delay a reconnect.
- On Linux, a server that closes the connection after every answer syncs more slowly,
  because each new connection is checked.
- With a token, the first connection to a T3 Code server that is slow to list its
  conversations can delay the other stores by up to 10 seconds.
- A watch with an idle timeout under about 2 seconds can end while a T3 Code server that
  did not answer before is still answering.

From agy 1.6.0 on, this server refuses requests without its token. It takes no
`--csrf_token` flag, so on Linux agy-reader reads the token from a command the
agent is running, and the watcher then keeps it until that server exits. Until
a poll coincides with a running command, new T3 Code conversations are not
synced. Once one does, the watcher also catches up on older conversations in
that store. Automatic token discovery for this server is Linux only.

If systemd starts the watcher on demand, T3 Code activity does not start it by
default. Enable [a trigger for each store](event-driven-startup.md#other-stores).
An always-on watcher does not need one.

**A moved T3 Code store.** If the T3 Code store is moved to
`~/.gemini/antigravity`, with a link left at its old path, agy-reader treats
the old path as the IDE store, because that path opens the IDE store's
directory. It then looks for the IDE daemon's `language_server.log`, not the
T3 Code server's `acp-server-*.log`, so it never reaches the T3 Code server:
with the IDE closed it finds no daemon, and that store is not synced. This is
deliberate (agy-reader#95cz): it is the same layout as a custom `--root` that
links to the real IDE store, which has always been the IDE store, and
agy-reader cannot tell the two apart. Keep the T3 Code store at its own path,
or pin its daemon with `ANTIGRAVITY_DAEMON_URL` as above (and
`ANTIGRAVITY_CSRF_TOKEN`, if that server requires a token).
