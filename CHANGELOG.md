# Changelog

## Unreleased

### Added

- `agy-reader compare A B` sets two saved conversations side by side: request,
  model, time, tokens, files, checks, interruptions, subagents and each agent's
  last reply. See [Compare two sessions](docs/offline-export.md#compare-two-sessions).
- `agy-reader export` finds a conversation by name and exports it with nothing
  else running: `export last`, the start of an id, or words from its first message
  or project folder. When several match, it lists them and exports nothing. See
  [Export by name](docs/offline-export.md#export-by-name).
- `agy-reader search "health check"` finds steps that mention both words in
  saved conversations, even with Antigravity closed. Each match includes a
  snippet and a `show --around` command to read it in context. See
  [Search saved conversations](docs/offline-export.md#search-saved-conversations).
- `agy-reader show` lists and opens saved conversations with Antigravity closed,
  also when agy has deleted the session file and only the JSON copy remains.
  `show --list` gives each one's title, last activity, store and source state;
  `show latest` or `show --around 3 ID` opens one, with secrets hidden. It warns
  when it uses an older copy. See
  [Read saved conversations](docs/offline-export.md#read-saved-conversations).
- `agy-reader brief latest` summarizes a saved conversation offline. It shows
  recorded check results, flags later edits and gives a command to open each
  step. See [Session brief](docs/offline-export.md#session-brief).
- `agy-reader handoff latest --out handoff.md` writes a short, masked Markdown
  summary of a conversation for another agent. The MCP server returns the same
  text from `get_handoff`. See [Hand a session to another agent](docs/handoff.md).
- `agy-reader history FILE` traces a recorded file change back to the request,
  shows the diff and the commands that followed, and separates the agent's
  claims from recorded exit codes. Each entry opens offline with `show --around`.
  See [Trace a file change](docs/offline-export.md#trace-a-file-change).
- `--list` shows each conversation's project folder and first message when it
  writes to a terminal. Piped output keeps its format; `--titles` adds the two
  columns there, and `--titles=false` turns them off.
- `agy-reader usage --task=all|SESSION_ID` shows tokens by task: a session and
  its linked subagents, with large calls and the steps behind them, recorded
  retries, repeated file reads and the cache-hit rate around each large call. Tokens
  of subagents without a saved link, and of the subagents below them, have their own
  total. The report without the option is unchanged. See [Task view](docs/usage.md#task-view).

- On Linux, activity in a T3 Code store can start an on-demand watcher. The
  supplied systemd trigger watches only the CLI and IDE stores, so once the watcher
  had stopped while idle, T3 Code conversations waited until one of those was used.
  Enable the new `agy-reader-store@.path` for each such store. See
  [Other stores](docs/event-driven-startup.md#other-stores).
- `agy-reader --sync ID` and `audit-sweep` can check a conversation completely even
  when its executor metadata is too large to save (from about 64 MB, up to 512 MB).
  These records say why a turn ended and which settings and customizations it ran
  with; the reader used to skip them. It now saves the transcript, compares each
  record with agy, one at a time to keep memory low, and saves a digest of it.
  Watch mode still saves only the transcript of such a conversation. `doctor` lists
  those not checked yet, with the command. See
  [Partial responses and verified transcripts](docs/completeness.md#partial-responses-and-verified-transcripts).

### Changed

- Watch mode needs far less memory. After each sync it checks which conversation
  started which, and it used to hold every transcript in the store in memory to
  do so. It now reads them one at a time, and on Linux and macOS it skips those
  that have not changed. Checking a saved conversation against its database also
  takes about half the CPU time, and finding a conversation by id no longer opens
  every other database.
- Watch mode uses less CPU when an agy daemon keeps serving unfinished copies of
  conversations it loaded too early. It asked for each one again every 30
  seconds; it now waits 30 seconds, 2 minutes, then 10 minutes between tries. A
  change to the conversation, or another agy starting, still brings the next try
  forward. See [Watch mode](docs/watch-mode.md).

### Fixed

- Sync agy 1.6.6 interactive Orchestrator and swarm sessions. Orchestrator sessions
  save a return target (`PlanExecuteConfig.return_target`) that the reader refused as an
  unknown field; `swarm_wait` can now omit `since` (empty arguments or `mentions_only`
  alone), and an early `post_message` rejection before board tools load is accepted.
  `audit_format.sh --record` now also recognizes shared-server CLI roots
  (`daemon/cli-server.json` or `daemon/cli-server.log`). See
  [Orchestrator return target and swarm calls](docs/completeness.md#orchestrator-return-target-and-swarm-calls-in-agy-166)
  and [agy 1.6.6 compatibility](docs/compatibility/agy-1.6.6.md).
- Sync interactive agy sessions in which you answered a permission prompt. "No" to an
  edit or a command, "Yes" to a command outside the sandbox, "always allow in this
  conversation", or Escape while a command ran each blocked the whole conversation. So
  did a call that a PreToolUse hook denied without a reason, which agy 1.6.5 words
  differently, and a file call with a relative path, a web address or a `file://`
  address. See
  [Calls stopped before they ran](docs/completeness.md#calls-stopped-before-they-ran-and-file-addresses-in-agy-165)
  and [agy 1.6.5 compatibility](docs/compatibility/agy-1.6.5.md).
- `show`, search, `handoff` and the MCP server hide more in recorded output: whole
  blocks of environment variables in JSON, YAML, TOML, code and Dockerfiles, defaults
  such as `${NAME:-value}`, blocks behind `grep -A` or `bat` line numbers, the output
  of more secret stores, with options in any place, and the contents of more secrets
  files. They also hide passwords in typed code, calls and comparisons, in Markdown
  labels and tables, and in XML and SQL, and the output of PowerShell, `cmd` and other
  commands that print the environment. See [Redaction](NOTES-mcp.md#redaction).
- `agy-reader doctor` no longer fails for a healthy desktop IDE store because a
  separately installed `agy` is another version than the one recorded. It still
  shows the difference as a warning, and a CLI store still fails. See
  [Doctor](docs/doctor.md).
- The last page of MCP `get_session` reports turns that ended early. A canceled
  turn used to end with only “End of session.”
- Watch mode keeps saving a conversation after it gains something the reader
  cannot verify. It used to leave the last saved transcript as it was, so later
  messages were missing from it and would be lost if agy deleted the session. The
  newer version is now saved beside a verified transcript as
  `<id>.trajectory.unverified.json`, and an unverified transcript is updated in
  place. `doctor` counts the new files. See the
  [sidecar contract](docs/sidecar-contract.md).
- `audit-sweep --save-full` no longer reports a conversation as verified when the
  daemon answered differently the second time and the two saved responses do not
  match the source. It records the conversation as not verified and keeps no full
  response for it, so the fixture scrubber refuses that sweep.
- Sync and export more conversations from headless agy 1.6.4 runs and swarms. One
  call that was refused at a permission prompt, canceled, or rejected for its
  arguments blocked the whole conversation. The reader now accepts the forms
  these runs saved, including edits that matched nothing in the file. See
  [`prompts164`](docs/completeness.md#supported-representation).
- T3 Code conversations sync again with agy 1.6.0 and later on Linux. That agy
  refuses requests without its token, and the reader only looked for the token
  when T3 Code's server ran as `antigravity acp`, not as `agy acp`. The watcher
  picks the token up while the agent runs a command, then also catches up on
  older conversations. See
  [T3 Code sessions](docs/surfaces.md#t3-code-antigravity-acp-sessions).
- On macOS, the reader finds the token of an agy started with
  `agy --csrf_token=...`, even while agy is idle. Before, it ignored that token
  and waited for agy to run a command. It also finds an agy whose program file is
  named `antigravity`. See [Watch mode](docs/watch-mode.md).
- Watch mode on Linux could use a full CPU core when many conversations could not
  be verified. agy opening and closing their databases reset the growing wait
  between retries to 30 seconds. Reported and fixed by @nabil-boutaleb-sf.
- Watch mode could leave a conversation without a transcript when agy archived it
  while the watcher checked a private copy, although nothing in it had changed.
  This happened when `archive/` was on another filesystem, when an empty database
  log arrived there after the database, or when a canceled write had made the log
  too large for the folder of that copy. See
  [Running a test pair](docs/test-pair.md).
- Sync conversations that read a `SKILL.md` with more header fields, such as
  `allowed-tools`, `version`, `license` or `metadata`, or with a `>` or one-line
  description. The reader refused them. Contributed by @nabil-boutaleb-sf. See
  [`skillfrontmatter164`](docs/completeness.md#supported-representation).
- Sync a conversation while a command runs in agy 1.6.4. The reader refused it until
  agy moved the command to the background, often 5 or 10 seconds, and until the
  command finished if a PreToolUse hook had allowed it. See
  [`running164`](docs/completeness.md#supported-representation).
- The MCP server hides a secret that a web address or file location writes with
  percent escapes. `get_session` showed a token in an attachment's address when,
  for example, its underscore was written as `%5F`, and the link's label showed
  the token decoded. Links to ordinary encoded names are unchanged.
- `agy-reader search` and MCP `search_sessions` find a viewed or edited file by the
  name that its step shows, also when that name has an underscore together with a
  space, parenthesis or asterisk, such as `my_notes (old).md`.
- `show`, `search`, `brief`, `history` and the MCP server hide a token after
  `Bearer+` in a web address, where the plus sign stands for a space. They also
  withhold the contents of a secrets file whose path has percent escapes, such as
  `%2Eenv`.
- Those commands and the MCP server show and find an attachment by its file name
  when another part of its address holds a secret. `final%20report.pdf` in a
  folder named after a token was shown with its escape, and a search for "final
  report.pdf" missed it. A search also missed it when the address escapes a letter,
  as in `%66inal%20report.pdf`.
- Those commands and the MCP server hide the whole value after a secret name that
  is written with percent escapes. In `api%5Fkey=one%2Ctwo` the part after the
  encoded comma was shown, and so was a whole value that starts with an encoded
  dollar sign.
- Those commands and the MCP server hide a key that follows directly on a written
  escape, such as `\n` in a JSON log line, or on a terminal code, such as a colour.
  In a list of variables where each line starts with a colour, they hide the values
  of lower-case names too, as they do without the colours.
- Sync a conversation where agy refused a board read with
  `unknown tool: "read_board"`, although later reads worked. That one step blocked
  the whole conversation. See
  [`unknownboard164`](docs/completeness.md#supported-representation).
- Sync and export a conversation where `agy -p` refused a command that had a
  notification timeout, because nobody could answer the permission prompt. That
  one step blocked the whole conversation. See
  [`timedprompt164`](docs/completeness.md#supported-representation).
- Verify more conversations that earlier agy versions saved, most of them in T3 Code.
  One step in a form the reader did not know kept the whole conversation
  unverified. It now knows approved commands with a notification timeout, more
  canceled commands, approved MCP calls without timestamps, reads of protected
  files, and some rejected or canceled calls. See
  [`saved164`](docs/completeness.md#supported-representation).
- A token no longer goes to another program that takes over the port of T3 Code or the
  CLI. Once the watcher had found a daemon on a port, it kept sending
  `ANTIGRAVITY_CSRF_TOKEN` there, also after the daemon had quit and another local
  program had taken the port. It now identifies the daemon again on every new
  connection before it sends a token, for T3 Code and for a CLI whose process it can
  see. See [T3 Code sessions](docs/surfaces.md#t3-code-antigravity-acp-sessions).
- One T3 Code port that does not answer no longer delays every other store by 2
  seconds at each poll. A T3 Code server that needs 2 to 10 seconds to list its
  conversations is now found, and a watch with an idle timeout no longer ends while
  it waits for that list. See [Watch mode](docs/watch-mode.md).
- Watch mode no longer goes back to re-checking quiet conversations every few
  minutes when a second upgrade soon after the first changes the verification
  rules without rewriting the sidecars. It forgot which sidecars it had written
  and took them for recent activity. See [Watch mode](docs/watch-mode.md).

## v0.2.0 (2026-12-24)

### Added

- Sync and export conversations started with `agy -p` or stream-json input in agy
  1.6.4. agy now marks them in the saved conversation, and the reader refused
  every one. It also accepts several failed or unusual calls that blocked a whole
  conversation: subagents that could not start, reads with a media option the
  model lacks or a window that starts after its end, questions asked after a
  hook's permission check or in a headless run, workbooks with more than one
  sheet, and background commands a hook allowed. See
  [agy 1.6.4 compatibility](docs/compatibility/agy-1.6.4.md) and
  [Antigravity desktop 2.43.1 compatibility](docs/compatibility/antigravity-2.43.1.md).
- Sync and export conversations from agy 1.6.3 and Antigravity desktop 2.43.0 in
  which the agent opened a picture, PDF, Word or PowerPoint file, video or
  sound. Both now save a file path in place of the content, and the reader
  refused the whole conversation. The transcript keeps the path, not a copy of
  the file. See [agy 1.6.3 compatibility](docs/compatibility/agy-1.6.3.md) and
  [Antigravity desktop 2.43.0 compatibility](docs/compatibility/antigravity-2.43.0.md).
- Sync and export agy 1.6.2 conversations. agy 1.6.2 saves two new settings in
  every conversation, and the reader refused all of them. It also accepts the
  edits agy 1.6.2 rejects for leaving out the replacement text. See
  [agy 1.6.2 compatibility](docs/compatibility/agy-1.6.2.md).
- Sync and export agy 1.6.1 conversations that save subagent model descriptions
  or read XLSX workbooks. Spreadsheet views retain the stored file reference
  and selected sheet and cells.
- Sync `agy 1.6.0` conversations that persist `CascadeExecutorConfig.background_task_idle_nudge_gate_enabled` and `LogArtifactsConfig.hide_model_thinking` in executor metadata, and inline image reads carrying `display_name`, `source_uri`, and `intrinsic_metadata.sha256` (`config160`).
- `agy-reader usage` reports model calls, uncached and cached input, output
  and cache-hit rate by day, session and model for a time range, and lists
  calls that sent 100K or more uncached input tokens. It reads the saved
  `.trajectory.json` files only and counts each call once, even when the
  daemon retried it or a restored copy repeats it. See
  [Token usage](docs/usage.md).
- `agy-reader-mcp`, a read-only MCP server, lets Claude Code, opencode and
  other MCP clients list, search and read saved sessions. It hides values that
  look like passwords, keys or tokens; this works by pattern, so it can miss
  some. `make install` and the release archives now include it next to
  `agy-reader`. See [MCP server](README.md#mcp-server).
- Live fetch, sync and watch find agy 1.5.25's experimental shared CLI server
  (`agy server start` with `AGY_ENABLE_SHARED_SERVER=1`) through the
  `daemon/cli-server.json` file it publishes, after checking that a running agy
  owns the file's port and this store's server log. Before, a store used only
  through the server was taken for an IDE store, and a session attached to the
  server sent the reader to the session's local language server, which
  rejected it with HTTP 401. See
  [Shared CLI server](docs/watch-mode.md#shared-cli-server).

### Fixed

- A `Source File` link in a Markdown export opens the right file when the saved
  location is percent-escaped, such as `my%20shot.png` for `my shot.png`. The
  attachment's display name decides when a name could be read both ways. Without
  a matching name, a source location is read as escaped and a stored one as a
  plain path, unless it starts with `file://localhost/`.
- Conversations sync again after an ordinary failed file read, such as a missing
  file read with only one line number, a missing `SKILL.md`, or a read the user
  denied.
- Conversations sync again after the agent tried to stop a subagent that was not
  running, stopped two at once, or stopped all when none was running.
- Conversations that use the built-in browser of Antigravity desktop 2.43.0 sync,
  as do questions the agent asked without saying whether several answers are
  allowed.
- Conversations in which agy 1.6.1 or later read a skill file sync again. These
  releases save the file without line numbers, and the reader looked for the
  numbers to find the skill's name and description.
- `export-offline ../chat.pb` reads a legacy `.pb` session even when its own absolute path is
  over Linux's 4,096-byte limit, by opening it relative to the working directory. Before, it
  failed with "file name too long" (agy-reader#k0nt).
- A relocated IDE store is still the IDE store when a link inside it goes up to `~/.gemini`
  and names the store's folder again, such as `conversations` linked to `../moved/live`.
  Before, a root that led there by `antigravity/conversations/..` was read as a CLI store
  (agy-reader#ygvp). A store reached by its own name stays what it was, also when the
  path first goes through the entry, leaves it with `..`, names the CLI store, then visits
  a folder in it and returns, as in `antigravity/../antigravity-cli/conversations/..`
  (agy-reader#g4en).
- `usage` with a `HOME` that Linux refuses to open (more than 40 links) warns that it
  cannot search for stores there and fails when nothing was read. Before, it exited 0
  with zero sidecars and no message (agy-reader#tn6j).
- Conversations written by agy 1.5.32 sync and export again when they use a
  subagent, a background command or an attached image. agy now saves which step
  a message came from and where an attached image is stored, and the reader
  refused any conversation with either record. See
  [agy 1.5.32 compatibility](docs/compatibility/agy-1.5.32.md).
- `--watch` syncs a T3 Code store that the default IDE path also leads to
  through more links than the operating system follows. Before, the IDE path took
  the store's place and failed on every poll, and the store's own path was never
  tried. The same holds when two roots name one store and the one that syncs it
  stops opening it (agy-reader#225d).
- `--watch` on a path that cannot be opened yet, such as `missing/../store`, says
  so and starts syncing once the path opens. Before, it never did, and had to be
  restarted. A root that becomes a second name of a store the same watch already
  syncs no longer keeps the watch from ending when idle (agy-reader#2es1). Watch also
  waits for a root with `..` that ends in too many links, instead of exiting
  (agy-reader#698w), and for a store that appears later than the folder before the
  `..` (agy-reader#8s1e). A path that Linux refused only for a moment is watched
  where it leads, not where its text points (agy-reader#k8vq), and a store that a
  second root no longer leads to is free for another watch (agy-reader#czcv).
- `--watch` on a link that comes to lead to another store waits for that store's
  lock before it writes there. Before, two watch processes could sync one store
  at once (agy-reader#1hvz). Sidecar writes stay strictly inside the locked store's own
  directory handle even when its link-free path is too long for the system, such
  as a deep store of about 4,080 bytes behind a short link, and refuse external
  symlinks inside the locked store (such as a `conversations` link pointing
  outside it) so a moved link cannot write to another store; the parent-link pass
  also stays inside the locked store's pinned `conversations` handle when its
  link-free path fits and is skipped when any sidecar in it is too long there
  (agy-reader#2js5, agy-reader#sb88, agy-reader#z1q6).
- `export-offline` given only the filename of a background session, from a
  folder entered through a link named `implicit`, exports its steps and
  workspace scope again, as it does with the full path (agy-reader#qvzk).
- `export-offline` run from a folder whose own path is longer than 4,096 bytes
  reads a session that `../` leads back to, instead of failing with "file name
  too long" (agy-reader#fxkz).
- A `--root` or `ANTIGRAVITY_CLI_ROOT` with `..` that needs more links than the
  operating system follows in one path is refused again. Before, `--list` could
  show the conversations of the folder behind it, because each part of the path
  was checked on its own (agy-reader#hb6q).
- Conversations that read a skill file with a quoted name or description, or
  with `allowed-tools` and `hidden: true` after a plain description, now sync.
  agy shows that skill's name and description, and the reader refused the whole
  conversation because it did not expect them. Some other skill headers are
  still refused; see
  [the supported forms](docs/completeness.md#quoted-skill-fields-and-tool-restrictions-in-agy-1530-and-1531).
- `--watch` no longer fetches an unchanged conversation every 30 seconds when
  agy shows content the reader does not recognize. It waits 30 seconds, 2
  minutes, 10 minutes and then an hour between tries, and tries on the next
  poll when the conversation, its sidecar or the daemon's address changes.
- A `--root` or `ANTIGRAVITY_CLI_ROOT` with `..` after a link now reads the
  store the operating system opens at that path. Before, `link/..` was
  cancelled as text, so `--list` could report an empty store, or another
  store's conversations (agy-reader#cysh). A path the operating system cannot
  open, such as `missing/../store`, no longer reads another folder
  (agy-reader#a597). `export-offline --with-children` finds the children of a
  session named by such a path (agy-reader#aq1p).
- A relative `--root` used after `cd` through a link now means the same folder
  for finding the daemon as for reading conversations. Before, the daemon
  lookup followed the spelling in `$PWD`, so `--root ..` in a T3 Code store
  could select the IDE's daemon and leave the store unsynced (agy-reader#7pjq).
- A relative `HOME`, such as `..` or `link/..`, now names the folder the
  operating system opens, both for the default stores and for recognizing the
  IDE store. Before, `--watch` could take a linked IDE store for a CLI store
  and leave it unsynced (agy-reader#v3zs, #4ng2, #txa0x).
- `--watch` no longer re-checks every unchanged conversation again and again
  for about a day after an upgrade that changes the verification rules. Such
  an upgrade rewrites every sidecar, and the watcher took its own writes for
  recent activity, so each conversation got the short reuse limit. On a store
  of about 1,250 conversations that averaged 0.8 of a core for the first 3 h
  41 min. The watcher's own writes no longer count; a changed source, or a
  sidecar changed by anything else, still does (agy-reader#mfkv).
- Sync and offline export now keep conversations where agy rejected a
  `read_file` call for a bare filename such as `notes.txt`. The failed read
  and its error remain visible alongside any successful retry.
- Watch: a stopped pinned daemon now times out when the only conversation is
  current but slow to check, and a paired watch sends a slow current
  conversation's content mismatch to its isolated verifier instead of timing
  out (agy-reader#8fdn, #dxp3). Known limit documented: a daemon that stops
  mid-poll after a slow current conversation can end watch one poll earlier
  than before grsx (agy-reader#n9g8).
- `--watch` no longer logs a line every 30 seconds for each conversation
  whose daemon serves an early copy of it. A daemon that loads a conversation
  while another agy process, such as a headless run, is still writing it keeps
  that copy, so each retry got the same answer; a batch of
  headless runs once left 106 such conversations and about 20,000 journal
  lines in four hours. The refusal now names this case (`daemon serves an
  earlier copy of the saved trajectory`) and is logged once until the daemon
  endpoint, the conversation, its sidecar or the profile changes. Watch still
  retries it every 30 seconds, as before, so another daemon that has the whole
  conversation is still found. The conversation stays unsynced until a daemon
  returns the saved trajectory (agy-reader#fzpd).
- `--watch` names and logs once an early daemon copy of a conversation large
  enough to be fetched as a transcript (one whose executor metadata exceeds
  the source budget). Before, its record-count refusal was logged again at
  every 5-minute retry. When the daemon's totals differ from the source, the
  reader now fetches the daemon's own transcript, within 5 seconds per watch
  poll for all such checks, and labels
  the refusal only if it is an earlier copy by the same rule as above. Later
  retries of a reported copy skip that fetch. Retries, other daemons
  and paired verification are unchanged (agy-reader#mez7).
- `--watch` no longer exits after its idle timeout when a shared CLI server
  refuses one conversation with HTTP 401 and returns a stale copy of another
  that a standalone `agy` session then supplies. Before, the poll credited the
  standalone session instead of the shared server, so the server's 401 was not
  remembered as specific to its conversation and the next polls counted it
  toward the idle timeout, although the server had just answered with the
  same endpoint and token. The server's own reply now counts, as it already
  did when the server failed with an error; a server whose replies carried no
  conversation is judged as before (agy-reader#zqm3).
- `--watch` with an interval at least as long as `--watch-idle-timeout` (for
  example `--watch-interval=30s --watch-idle-timeout=30s`) no longer exits on
  its first rejected or unreachable poll. Before, that poll was credited the
  whole timeout at once, so one quick HTTP 401 at start-up ended the watch
  before a second fetch, even if the daemon accepted the same token again
  seconds later. A root now needs two idle polls in a row, so the edge case
  gets one more poll. With an interval shorter than the timeout, such as the
  installed service's 30 s and 5 m, nothing changes (agy-reader#kgvv).
- `--watch` no longer re-reads every stale conversation each poll while the
  daemon rejects its credential. Before, each poll read every unsynced
  conversation database twice and then failed it with HTTP 401; on one
  machine with about 490 CLI conversations that cost about 1.7 CPU cores for
  as long as the token stayed wrong (agy-reader#mcfe). Now a conversation
  that has not changed since it was found stale first gets only the fetch's
  opening request, and a 401 or 403 there is taken as its refusal without
  reading its database. Every conversation is still tried every poll, and the
  idle timeout counts as before.
- One conversation entry that cannot be read (a link into a folder you cannot
  search, or a link that points at itself) no longer hides readable
  conversations or fails commands that do not depend on it. `--list` with two
  `--root` values prints both roots' rows whichever order they are in, then
  exits 1 naming the entry. A fetch of any other ID reaches the daemon. A fetch
  of an ID the entry may be the source of (its filename is the ID, and no
  readable `.db` of that ID shadows it) fails naming the entry and never asks a
  daemon for a transcript it could not check against that source. With
  `--root`, a root holding such an entry fails the fetch unless an earlier root
  holds the ID readably. With default roots that store is skipped with a
  warning, another store that holds the ID readably can still serve it, and
  when none does the fetch fails. `audit-qualify` qualifies the IDs you name
  unless one of them has that entry's name. An
  unreadable `.pb` beside a readable `.db` of the same conversation is only
  named in a warning, since the `.db` wins. `doctor` exits 1 and names a store
  it could not read even when another store is healthy. `--watch` keeps
  syncing the readable conversations and exits no sooner than before. See
  [Troubleshooting](docs/troubleshooting.md).
- On macOS, an idle watcher no longer copies every unchanged conversation
  database into memory on each poll. A verified result is now reused within
  the running process until the conversation's files change, as on Linux. It
  is still never saved to disk there, since macOS has no boot ID
  (agy-reader#wsqy).
- Antigravity desktop sidecars no longer stop at a step the reader did not
  recognize. Five shapes the desktop saved are now verified: failed
  multi-edit `edit_file` calls, missing-file reads with `StartLine` 1 alone
  or a range past line one, `skipped` checklist items, literal skill
  descriptions without a blank line, and commands whose working directory
  was gone. Before, the watcher refused such a conversation and kept its
  older sidecar, so later turns were missing from it (on one machine, 12 of
  316 desktop conversations). A conversation with an `AskQuestion` payload
  is still refused. See
  [the completeness notes](docs/completeness.md#antigravity-desktop-step-shapes-that-held-sidecars-back-agy-readeryakm).

- Two more saved shapes no longer stop a conversation from syncing or
  exporting (agy-reader#5rmg, agy-reader#1xmt). Antigravity desktop saved an
  `edit_file` call it had rejected for lacking `Path`, with an `Edits` list as
  its only argument; the reader refused it as `unsupported generic wrapper`
  and kept an older sidecar whose attestation was in a previous format.
  agy 1.5.26 saved a short CLI conversation whose `write_file` created
  a plan with `RequestFeedback` true in its artifact metadata; the reader had
  allowed that only on an overwrite and refused it as `unsupported 1.4.3 tool
  projection`. Each is accepted only as saved: another error, argument, status
  or tool, or an empty summary, still fails closed. The completeness profile
  changes once for both, so conversations the watcher held for either shape are
  tried again after this version is installed, and existing attestations are
  rechecked under the updated profile. See
  [the completeness notes](docs/completeness.md#saved-shapes-the-reader-refused-agy-reader5rmg-agy-reader1xmt).
- CLI conversations with a web search now sync and export (agy-reader#vmek).
  agy 1.5.26 and 1.5.27 save a CLI `search_web` result without the timestamp
  lines that T3 Code and desktop searches have, so the reader refused every
  such conversation as `unsupported search_web projection`. It now accepts
  the CLI searches as saved: with or without web documents or a domain
  filter, a result that opens with `Duration: 12s` for a search of 10
  seconds or more, and a search, with or without a domain filter, that failed
  with `no summary returned from GenerateContent`. Another provider, error,
  argument or result text still fails closed. The completeness profile changes, so the watcher tries held
  conversations again after this version is installed. See
  [the completeness notes](docs/completeness.md#cli-web-searches-in-agy-1526-and-1527-agy-readervmek).
- The offline Markdown export no longer prints "No additional details stored
  for this step type" for four more kinds of step whose payload the JSON export
  carried: `FIND`, `READ_URL_CONTENT`, `LIST_RESOURCES` and `RPC_ACTION`, done
  or failed. Each now shows what it saved: a search's directory, pattern and
  found files, a URL read's address, document and page text, a resource
  listing's server and resources, and a call's service, method, arguments and
  result. Anything stored that Markdown does not show by name is printed as
  JSON under a note, so nothing is dropped quietly. None of the four was in a
  sample of 54 CLI session databases, so this closes a gap rather than a
  frequent loss (agy-reader#tdwv). See
  [Offline export](docs/offline-export.md).
- A search source whose address is an IPv6 literal, such as
  `http://[::1]:8080/guide`, is linked with the brackets around the address
  intact in the Markdown export. Before, they were percent-encoded to `%5B` and
  `%5D`, which made a link that could not open. Brackets in the path, query
  and fragment are still encoded (agy-reader#2nt5).
- With `--with-children`, a child's `<child-id>.db` that the reader cannot read
  (an SQLite version it does not support, or a file that is not a database)
  now fails the export when the child is in the exported tree, naming the file.
  Before, a renamed backup of the same conversation was exported in its place
  with older messages, after a warning about the current file. The links of
  the backups and other copies still place the child, so a child that only a
  backup's agent path or a parent's text names is not dropped either. A child
  outside the tree is still only reported and skipped, and an unreadable legacy
  archive or a file that spells the ID in another letter case is only
  reported (agy-reader#z3dm). See [Offline export](docs/offline-export.md).
- A T3 Code conversations folder that lists file names but cannot be searched
  (for example mode `0400`) is now reported as unreadable. `--list` fails with
  a permission error, or warns and keeps listing when another store is
  readable, and `doctor` names the store and exits 1. Before, both reported a
  healthy empty store. A file that disappears while the folder is listed is
  still skipped, and one unreadable entry (such as a symlink loop) no longer
  stops `--list` or `--watch` from using the readable ones.
- When T3 Code's providers directory (`~/.t3/userdata/providers/antigravity`)
  cannot be listed, the stores inside it are no longer missed without a word.
  `--list`, `--watch` and a fetch warn when they start, `doctor` names the
  directory and exits 1, and `usage` fails instead of reporting zero calls when
  it read no other store.
- A conversation that mixes a command whose ordinary response shows its saved
  wait (a 5000 ms `IsDaemon` command or a canceled timed command) with a
  command whose response omits it now verifies, as each command does alone.
  A wait shown on a command that has no qualified wait still requires the
  saved wait on every command.
- Offline export no longer reports success for a saved command whose terminal
  record, at any depth of its display data, reports a different exit code,
  such as `7` against an exported `0`. Steps that keep their terminal records,
  such as background task status checks, export them unchanged.
  The export now fails with "saved terminal exit code differs from the
  reconstructed command", like other records it cannot reproduce.
- Offline export also fails when a saved command's terminal record names a
  different command line or working directory from the exported command
  ("saved terminal command line differs" or "saved terminal working directory
  differs"). With `--with-children`, any of these conflicts in a linked child
  session now fails the export without writing a file, as the guide says;
  before, the child was skipped with a warning and the parent transcript was
  written without it. A later file with the conflicting child's conversation
  ID, such as a renamed older backup, cannot replace it, and a conflict deeper
  than the eight child levels Markdown expands is only reported. Terminal
  output is still not compared.
- A saved call of a built-in tool that stores an argument agy saves as a JSON
  boolean, number or object as a string instead (for example `"true"` for
  `Overwrite` true, or `"5000"` for `WaitMsBeforeAsync` 5000) no longer
  verifies or exports. The saved wrapper keeps every argument as text, so the
  string used to match as well, including on ordinary file creations. Typed
  arguments, by tool: `define_subagent` `EnableMCPTools`,
  `EnableSubagentTools`, `EnableWriteTools` (boolean); `read_file` `StartLine`,
  `EndLine` (number); `run_command` `BypassSandbox`, `IsDaemon` (boolean),
  `WaitMsBeforeAsync` (number); `run_workflow` `WaitMsBeforeAsync` (number);
  `schedule` `IsDaemon` (boolean), `DurationSeconds` (number); `swarm` `all`
  (boolean); `write_file` `Append`, `Overwrite` (boolean), `ArtifactMetadata`
  (object). Other tools and arguments, such as the fields of a structured
  `finish` result, are compared as before. A running watcher's saved checks
  from an older reader are not reused, so it rechecks each session once.
  The completeness guide now says the 1.5.26 feedback
  creation is accepted at any path, not only in the brain directory, and shows
  the current profile string. The watch guide no longer claims a store with
  unreadable conversation entries never goes idle: with no daemon address
  found, `--watch-idle-timeout` still ends the watch.
- A canceled timed foreground command saved without a working directory or
  shell name verifies and exports again, as it did before the 1.5.23
  qualification. Other canceled command forms still require both.
- `agy-reader --watch` with `--watch-idle-timeout` now exits when every daemon
  rejects its credential with HTTP 401 or 403. It used to treat a rejection as a
  live daemon and retry every poll indefinitely. A poll that syncs any
  conversation, through any daemon, a standalone session or the isolated
  verifier, does not count toward the idle timeout, even if the same poll was
  refused or then found its daemon unreachable (Matt, agy-reader#8d4y: "any
  successful sync keeps watch running for that poll, regardless of route").
  A refusal stays the refusing daemon's own: a sync through another daemon
  does not excuse it once polls stop syncing. A valid token found later also
  keeps the watch running, and a
  refusal that follows the daemon returning that conversation's trajectory does
  not count (a reply counts as a trajectory only if it carries a conversation
  identity or a step). A refusal no longer ends the poll, so a refused
  conversation cannot keep the others from syncing. A conversation the daemon
  refuses while it serves another with the same endpoint and token is
  forbidden-only: its refusals do not count, so the watch keeps running while
  the other conversations are up to date, until that daemon serves it, the
  endpoint or token changes, or it is no longer listed. Idle checks against a
  directly reachable daemon still send no credential; through a forward proxy
  they send the listing RPC with it, as before, but its answer only shows the
  daemon is reachable. After a refusal through a forward proxy, only a fetch
  that returns a conversation resets the idle count or clears the rejection
  (Matt, agy-reader#qv0r: "A successful listing alone doesn't prove the token
  was accepted"), so a listing that answers without checking the token no
  longer keeps a rejected watch running. See
  [Watch mode](docs/watch-mode.md#known-limits) for the cases that keep a
  rejected watcher alive.
- agy 1.5.25 conversations can now sync and export. The reader refused every
  release conversation for an unknown stored field: a trajectory conversion
  setting agy now saves in each executor record. Checklist updates whose
  saved result is a bare `OK` no longer block offline export. A sandboxed
  command whose permission prompt was rejected, or approved for the rest of
  the conversation, now verifies. See the
  [1.5.25 compatibility audit](docs/compatibility/agy-1.5.25.md).
- CLI 1.5.23 and Antigravity desktop 2.38.0 conversations using image intrinsic
  metadata (`Media.intrinsic_metadata`), canceled `run_command` payloads,
  2-argument `INVALID` `run_command` calls without `toolSummary`,
  auto-approved canceled `read_file` steps, failed `call_mcp_tool` /
  `send_message` calls, timed `BypassSandbox` or 5000 ms `IsDaemon` commands,
  desktop `PERMISSION_SCOPE_ONCE` / 1000 ms timed commands, 3-child
  `manage_subagents` kills, and fired `schedule` timers without
  `TimerCondition` now verify and export cleanly.

- Idle watchers no longer create empty WAL and shared-memory files beside unchanged conversations when a verification check expires.

- agy 1.5.24 conversations that load skills, rules or other customizations
  can now sync and export. The reader refused them for an unknown stored
  field: the scope agy now saves on each loaded customization. Plan-mode
  steps whose saved result no longer carries timestamps no longer block
  offline export or sync. An explicitly empty raw-thinking value, which
  1.5.24 can now save, is kept rather than dropped. See the
  [1.5.24 compatibility audit](docs/compatibility/agy-1.5.24.md).

- Antigravity desktop conversations that read a long skill file with a folded
  description can sync again. The desktop saves that read with timestamps and
  cut at the byte limit, which the reader did not expect, so verification
  reported a different presentation. Seen with 2.38.0 and the build before it.

- agy 1.5.23 conversations can now sync and export when a model response
  carries safety verdicts. The reader previously refused them for unknown
  stored fields. It now preserves the verdicts in offline JSON and verifies
  them during sync. See the
  [1.5.23 compatibility audit](docs/compatibility/agy-1.5.23.md).

- Watch mode skips reading conversation IDs from every database on each poll.
  A conversation that needs syncing still gets its ID from the verified source.

- Idle Linux watchers reuse verified conversations when SQLite creates or
  removes empty WAL files during reads.

## v0.1.0 (2026-12-01)

### Added

- Release archives for Linux and macOS (x86-64 and ARM64). Pushing a `vX.Y.Z`
  tag builds them with `make dist` and publishes them with a checksum file, so
  installing no longer requires Go. See
  [Releasing](docs/development.md#releasing).
- `agy-reader --version` prints the reader's version.

### Changed

- The README now covers what the reader does, installation and the common
  commands. Its reference sections moved into `docs/` with only their
  cross-references adjusted: offline export, features, IDE and T3 Code sessions, watch mode,
  the test pair, doctor, verification, troubleshooting, running as a service,
  the sidecar contract, and development. Links that pointed at README
  sections now point at those files.

### Fixed

- agy 1.5.19 conversations can now sync and export when a subagent message
  records where it came from or an executor records its background-task
  idle interval. The reader preserves both in offline JSON and verifies
  them during sync. See the [1.5.19 compatibility audit](docs/compatibility/agy-1.5.19.md).

- T3 Code conversations from agy 1.5.18 can now sync after an approved read
  of a missing file, a background command with a notification timeout, or a
  web search. The reader verifies these steps against the saved conversation
  and both daemon responses before replacing a transcript.

- On Linux, `agy-reader doctor` verifies that a watcher holds the store lock
  and is polling that store. It reports `unknown` when it cannot confirm
  ownership, including for older watchers that do not report their polling
  path. This avoids false `running` reports when a store is moved or when
  separate stores share a lock file.

- agy 1.5.18 checkpoints can record whether a subagent is running. The
  reader preserves that field in offline JSON and checks it during sync,
  including when agy explicitly records that the subagent has stopped.
  See the [1.5.18 transcript audit](docs/compatibility/agy-1.5.18.md).
- agy 1.5.17 conversations now sync and export when they contain command
  environment settings or commands with notification timeouts. The reader
  preserves foreground and background approvals, declined calls, and the
  still-running and completion messages for background commands. It can also
  read commands while they run, after cancellation, and after a daemon restart.
  See the [1.5.17 compatibility audit](docs/compatibility/agy-1.5.17.md).

- agy 1.5.8 conversations now sync and export with its unpopulated redundant
  render/permission columns and zero generator-size markers. The reader supports
  modern subagent definitions, completed MCP results and approval records,
  user-rule MCP denials, and the failed-read and canceled-command forms found
  in the release audit. Complete persisted payload comparison remains required;
  populated duplicate columns still have to agree. Historical protobuf fields
  remain decodable, and prior attestations require reverification.

- Nine older conversations that agy 1.5.0 fetched and rendered but the reader
  could not verify now sync. Six read a skill whose frontmatter has a plain
  `name` first and then a `description` written as a double-quoted string, a
  folded (`>-`) block, or a literal (`|`) block containing a blank line, with
  blocks indented by two spaces; one of the folded reads was cut at the byte
  limit. agy 1.5.0 shows the skill's name and description for these, and the
  reader now derives the same values from the saved read. Three were refused
  for sync and offline export because of one of four step shapes: a background
  command canceled after a 10000 ms wait (only 5000 ms was accepted); a command
  with a 10000 ms wait canceled before it moved to the background; a background
  command with a 10000 ms wait and `BypassSandbox` true, canceled without a
  recorded transition; and a failed `read_file` of lines 1 to N of a missing
  file. The reader accepts exactly these combinations. Other frontmatter
  layouts, other waits or `BypassSandbox` settings on each command shape, and
  other errors on those historical hook-bearing ranged reads still fail closed. Existing attestations are rechecked under the updated completeness
  profile.
- `scripts/agy-pair.py status` reports a detached pair's exit status with
  tmux 3.1 to 3.5a built with utempter, such as Ubuntu 24.04's tmux 3.4. That
  tmux can miss the exit of a pane process and keep showing the pane as dead
  with no status, so `status` printed `exited (status unknown)` for good. The
  helper now has tmux collect the exit, as tmux 3.6 does itself. A pair ended
  by a signal is now reported as `exited (signal NAME)`.
- Conversations in which agy 1.4.12 canceled a `run_command` at its permission
  prompt, or a `PreToolUse` hook denied one, can now be synced and exported.
  agy 1.4.12 calls carry no `Cwd`, and the reader required it for a command
  that never ran, refusing the conversation as `unsupported generic
  arguments`. This also affected a retry after a call rejected for `Cwd`. Both
  shapes were captured natively; other argument sets still fail closed.
  Existing attestations are rechecked under the updated completeness profile.
- Conversations in which agy 1.4.12 rejected a `run_command` call for its
  `Cwd` argument, which agy no longer accepts, can now be synced and exported;
  the reader used to refuse them as `unsupported invalid generic wrapper`. The
  shape was captured natively. Other rejected arguments still fail closed.
  Existing attestations are rechecked under the updated completeness profile.
- Conversations where a `PreToolUse` hook denied a `read_file` or `manage_task`
  call, or where the agent killed a background task that had already finished,
  can now be synced and exported; the reader used to refuse them as
  `unsupported generic result`. Each shape was captured natively with agy
  1.4.12. Other failed calls of these tools still fail closed. Existing
  attestations are rechecked under the updated completeness profile.
- Conversations that read or edit a file whose name contains spaces,
  punctuation such as `& , # % ?`, or non-ASCII characters, for example
  `Project Notes — Phase 1 & 2.md`, can now be synced and exported; the reader
  used to refuse them. Contributed in #4. File names with a backslash still
  fail closed, because agy shows the backslash as `/` and cannot open such a
  file. Existing attestations are rechecked under the updated completeness
  profile.
- agy 1.4.11 conversations that overwrite an existing file with `write_file`,
  or whose `write_file` or `edit_file` call failed, can now be synced and
  exported. So can conversations captured while a command is still running,
  and commands whose call passed `IsDaemon: false`. Unqualified variants still
  fail closed. Existing attestations are rechecked under the updated
  completeness profile.
- Markdown transcripts now note turns that ended early, such as a
  `--print-timeout` cancellation or a `PreInvocation` hook that stopped the
  turn. Before, such a transcript simply stopped after the prompt.
- Markdown transcripts now name the file a `write_file` call wrote, including
  failed calls, and say when it replaced an existing file. Only edit commands
  showed their file before.
- agy 1.4.7 conversations with modern command wait fields or inline JPEG,
  PNG and WebP reads can now pass native verification. Historical command
  output remains supported, while altered waits and media still fail strict
  comparison. Offline exports retain command waits. Existing attestations
  are rechecked under the updated completeness profile.
- A conversation that read a plugin's `SKILL.md` which agy had not registered
  as a skill can now be verified. agy 1.4.6 marks every modern read of a file
  named `SKILL.md` as a skill-file read, whether or not that skill is
  registered; the reader had predicted the marker only for registered skills,
  so it refused such conversations. The reader now follows agy's path rule.
  Existing attestations are rechecked under the updated completeness profile.
- A conversation whose failed read of a file agy refused before reading it
  (a legacy `view_file`) named an unregistered `SKILL.md`, or a registered skill
  file with another name, will no longer be reported as incomplete. agy 1.4.6
  marks those failed reads by file name alone, as it does modern reads, while
  the reader still predicted the marker from the skill registry. No saved
  conversation tells the two rules apart yet. Existing attestations are
  rechecked under the updated completeness profile.
- agy 1.4.3 sessions using modern command, file, task, timer and subagent
  payloads can produce verified sidecars. The reader now projects six observed
  payload types while retaining strict source/RPC equality and rejection of
  unqualified fields and outcomes. Existing attestations are rechecked under
  the updated completeness profile.

- An idle watcher no longer keeps about a fifth of a core busy re-checking
  sessions that have not changed. The verification cache trusted unchanged
  file metadata for only four to five minutes, then checked every session in
  full again; on a store of 342 sessions, one such pass costs about 56
  CPU-seconds. Reuse now grows with how long a session had been quiet when it
  was checked: a session that changed in the last 20 minutes or so keeps the
  four-to-five-minute limit, and a quieter one is reused for a quarter of its
  quiet time, up to five to six hours (never six). Held unsupported sessions
  follow the same rule. Quiet time counts from the later of each file's mtime
  and ctime, so backdating a file cannot lengthen reuse, and any change the
  file metadata or the WAL-index header shows still forces a full check on the
  next tick. On a synthetic store of 60 sessions quiet for two days, an idle
  watcher at a 1-second interval used 0.20% of a core with no full checks in
  ten minutes, against 4.40% and 120 full checks before.
- A watcher no longer risks leaving a session unsynced for up to five minutes
  when agy's write to it stalls partway. SQLite writes a commit's WAL frames
  before it makes them visible to readers. A verification check in that gap
  saw the previous content, and the verification cache kept that result under
  the new file metadata until it expired, because making the commit visible
  changes nothing the cache compared. The cache now also compares the
  WAL-index header that SQLite updates when it makes a commit visible, and
  does not reuse a check while the WAL holds frames that header has not yet
  made visible. A session agy has open and is not changing is still reused,
  at about 0.07 ms per tick. A session whose rollback journal has content, or
  whose WAL has content while that header cannot be read, is checked in full
  on every tick.
- An idle watcher no longer keeps more than a core busy re-reading sessions
  it cannot verify. On every tick it read and decoded each held unsupported
  source in full to confirm its content had not changed. On one store, six
  such sessions (60 MB together) cost 1.35 CPU-seconds per tick, so the
  1-second polling that `scripts/agy-pair.py` uses ran at about 155% CPU with
  nothing to sync. A held source is now read once to confirm the hold; after
  that, unchanged file metadata (identity, size, mtime and ctime of the
  database, WAL and journal) stands in for the read until the confirmation
  expires under the reuse limit the verification cache allows (see the entry
  above: four to five minutes for a recently changed source, up to six hours
  for a quiet one). The same check for all six now takes about 30
  microseconds. A source held because it could not be read is still read on
  every tick, so it is retried as soon as it becomes readable. So is a source
  whose WAL or rollback journal has content, such as one agy is still writing:
  SQLite writes a commit's WAL frames before readers can see them, so a read
  during a commit can see the previous content under the new file metadata.
- A session in which a command was canceled while its permission prompt was
  still open can now be verified. This happens when agy is stopped before
  anyone answers the prompt. The reader had refused the whole session as
  `unsupported generic fields`: the step is a `run_command` wrapper with
  status `CANCELED`, the arguments, and no result, error or interaction
  record. The daemon presents it as a canceled `RUN_COMMAND` step built from
  the arguments, so the reader now builds the same step and compares, and the
  transcript shows the command as canceled with no output. The step must
  record one `allow` hook result and a status history ending in a wait for the
  answer, then cancellation; an error, a grant, an interaction record, an
  extra argument or field, or another status is still refused.
- Sessions in which a command's permission request was rejected can now be
  verified. This happens when a user running agy in review mode answers "No,
  cancel" or "No, deny", and when agy soft-denies a command that a subagent of
  a headless `-p` run asked for. The reader had refused the whole session as
  `unsupported generic wrapper`: the step is a `run_command` wrapper with
  status `ERROR`, the arguments, no result and no grant, an outer error saying
  the user denied the command, and the completed request answered without
  `allow`. The daemon presents it as a `RUN_COMMAND` step built from the
  arguments that keeps the error and the request, so the reader now builds the
  same step and compares. An answer that allows, another trigger, a changed
  error, a missing record, an extra field or another status is still refused.
- A session in which the agent asked for permission with `ask_permission`
  can now be verified. The reader had refused it as `unsupported generic
  result`: the step is a generic wrapper with status `DONE`, the `Action`,
  `Reason` and `Target` arguments, and a result of only text and render
  information, and the projection did not list it as a payload-free tool. The
  daemon's ordinary response presents it unchanged, so the reader now accepts
  that shape as presented. Any other set of arguments, a payload, any other
  result field, an outer error, task details or permission records, or any
  other status is still refused.
- Sessions that called `list_permissions` can now be verified. The reader had
  refused them as `unsupported generic result`: the step is a generic wrapper
  with status `DONE`, no arguments, and a result of only text and render
  information, and the projection did not list it as a payload-free tool. The
  daemon's ordinary response presents it unchanged, so the reader now accepts
  that shape as presented. An argument, a payload, any other result field, an
  outer error or task details, or any other status is still refused.
- Sessions with a successful `generate_image` call stored as an embedded
  `GENERATE_IMAGE` step can now be verified. The reader had refused them as
  `unsupported native tool projection`, because it accepted that stored form
  only for a failed call. The daemon presents the embedded step unchanged and
  drops the wrapper's arguments, result text and media, so the reader now
  accepts the call only when the step is `DONE` inside and out with no error,
  the wrapper's one media item equals the step's generated media, and the
  wrapper's prompt, image name and aspect ratio equal the step's. Changed
  media or arguments, an unknown field, or another status is still refused.
- Sessions with a `write_to_file` call that appends to a file can now be
  verified. The reader had refused them as `unsupported generic arguments`,
  because the projection did not know the `Append` argument. The daemon's
  ordinary response still shows the value, in the presented tool call and as
  `append` on the file-creation spec, so the reader now accepts `Append` only
  when both agree with it. A changed value, a value other than `true` or
  `false`, or the argument on another tool is still refused.
- A watcher you start yourself, such as the systemd service, can now
  authenticate to an agy started by `scripts/agy-pair.py`. It never found such
  an agy before, in any token mode including `argv`: discovery matches an agy
  to its session store only through an open log in that store, and the helper
  gave agy a log in its temporary run directory. The helper now writes agy's
  log to `log/cli-pair-*.log` under `--root` and links it from the run
  directory as `agy.log`. In `shim` mode the token now stays in agy's own
  `/proc/<pid>/environ`, which only your user and root can read, and discovery
  reads it there, so the watcher authenticates while agy is idle; tools agy
  runs still do not inherit it. In `no-flag` mode the watcher authenticates
  once it sees a tool process, as with any agy started without the flag. The
  helper puts agy's log in the store only if no other account can change that
  `log` directory or a directory above it; otherwise the log stays in the
  private run directory, and a separately started watcher does not find that
  agy. The helper reads agy's port through the log file it created rather than
  by name, sends a token only to a listener agy itself holds, and refuses a
  `--log-dir` that another account could change.
- Sessions with a `view_file` call that agy rejected before running it, such
  as a view of a named pipe or `/dev/null`, can now be verified. The reader
  had refused them as `unsupported resultless view_file`, because the daemon
  presents such a step as a `VIEW_FILE` step built from the call's arguments
  rather than as stored. The reader now builds the same step and accepts it
  only when the path cannot be a skill file: the daemon marks skill files
  with a flag the source does not record, and in retained sessions it never
  set that flag for a path without `skill` in it. A view of a path containing
  `skill`, an unusual path, any other argument, or a changed line range is
  still refused with the same message.
- A forked conversation no longer stops `audit-sweep`, appears twice in
  `--list`, or makes the watcher fail on every tick. agy 1.2.17 writes
  `<id>.pb` when a conversation is forked and `<id>.db` once the fork
  continues, and leaves both. The reader had listed each file as a session, so
  `audit-sweep` refused the whole store with `invalid or duplicate session ID`,
  and the watcher fetched the `.pb` entry every tick and then failed to write
  its sidecar because the `.db` beside it had no matching attestation. The
  reader now lists such an id once, with the `.db` as its source, because the
  `.db` holds the later, complete history; the `.pb` is not read. A `.pb` with
  no `.db` beside it is still a legacy session.
- Current agy 1.2.16 sessions that read a file with an explicit
  `ContentOffset`, cancel a running command, or fail a `manage_task` call sync
  again. Ordinary sync and the watcher had refused them as `unsupported generic
  arguments`, `unsupported wrapper/native status difference`, or `unsupported
  generic wrapper`. The reader now accepts exactly the presentation the daemon
  gives these three steps, and still refuses a changed offset, a canceled
  command whose inner status is not `ERROR`, an outer error on any other
  payload-free wrapper, and unknown arguments.
- Sessions with tool calls that failed inside a generic wrapper can now be
  verified. Sync had refused them as `unsupported generic wrapper` or
  `unsupported generic fields`. The reader now accepts exactly three observed
  shapes, with the presentation the daemon gives each: an outer error over an
  embedded run-command, code-action or view-file Step; a failed
  `generate_image` call, which embeds an image Step under an outer error; and
  a `write_to_file`, `view_file`, `find_by_name`, `list_dir` or `schedule`
  call that failed before its tool ran and so stored no result, with status
  `ERROR` (or `INVALID`, for `write_to_file` only). The error text appears on
  the rendered step. An outer error over any other native Step, including an
  `invoke_subagent` Step, still fails, as do an outer error that does not
  repeat the native Step's own error, an extra wrapper field, an unknown
  argument, and a changed status.
- The watcher no longer refetches, on every tick, a conversation whose own
  source it cannot support. Each refetch made the daemon load the trajectory
  again: with 178 unsupported conversations a paired watcher spent about 25
  seconds per tick on them and logged each refusal on every tick. Watch now
  logs such a refusal once and skips the conversation until its source content
  or modification time, its sidecar, or the daemon endpoint changes. A refusal
  caused by the daemon's response rather than the source, such as malformed
  JSON or an enum name outside the profile, is still retried on every tick, as
  are incomplete (stale daemon) responses.
- Generated images and subagent invocations now show what they stored. A
  `GENERATE_IMAGE` step lists its prompt, model, aspect ratio, image name, and
  generated media link and type instead of "No additional details". An
  `INVOKE_SUBAGENT` step lists each requested agent's type, role, model, and
  prompt, and each child conversation's id and result-log link. Inline image
  bytes are summarised by length, never printed.
- Sessions that set a timer with `schedule`, list or stop subagents with
  `manage_subagents`, or define one with `define_subagent` can now be verified.
  Ordinary sync and the watcher had refused them as `unsupported generic
  result`. The daemon shows these steps exactly as stored, so the reader now
  accepts them unchanged, including a failed `schedule` call with its error. It
  still refuses unknown or unrelated arguments, unexpected result fields or
  metadata, statuses other than the observed ones, and payload-free steps from
  any other tool.
- Format audits no longer offer a compatibility record for conversations the
  reader cannot sync. `audit-sweep` still fetches and renders every
  conversation, and now also runs ordinary sync's verification on each SQLite
  session without writing sidecars, recording `readerSync` per session in a
  version 2 manifest and printing verified and not-verified counts separately
  from fetch/render counts. `audit_format.sh` refuses a record unless the
  newest conversation, plus any listed in `AGY_QUALIFY_SESSIONS`, is natively
  verified: from the sweep manifest beside the corpus, or else from its live
  sidecar attestation. An explicit corpus no longer stands in for a missing
  live sidecar. Older unverified conversations are reported but do not block a
  broad audit. The new `audit-qualify` subcommand performs this check. The
  newest conversation uses the modification time the reader's watcher uses,
  so an open conversation whose latest writes are still in its `-wal` file
  counts, and the helper's own test step no longer inherits
  `AGY_QUALIFY_SESSIONS`, which had failed audits that named valid scenario
  conversations.
- Subagent messages no longer create reversed parent links or parent cycles.
  Parent discovery now prefers native parent metadata and structured invocation
  results, rejects cycles, and excludes existing cycles from Markdown trees.
  Use `backfill-parent-links --repair` on a complete sidecar corpus to recompute
  historical stamps, clearing links without supporting directional evidence.
- Image views no longer render as an empty text read. A `VIEW_FILE` step that
  carries media now shows the file link, media type, stored media link, and
  byte size instead of a `Lines 0-799` range and an empty code fence.
- `audit-sweep` no longer counts a daemon answer about another conversation
  as the selected one's evidence. It had accepted any valid trajectory ID, so a
  wrong answer could be stored in the corpus under the selected filename and
  the same conversation could appear twice. The sweep now requires the
  answer's ID to be the filename's ID or the internal ID recorded in that
  session file, refuses an ID the sweep already fetched for another file, and
  stops with an incomplete manifest like any other fetch failure.
- `audit-qualify --manifest` no longer qualifies a conversation whose source
  changed after the sweep. It had trusted the sweep's saved result, so a
  conversation that later gained a persisted field the profile does not
  support still qualified a compatibility record although ordinary sync now
  refused it. Each verified sweep entry now records the digest of the source
  it verified and the completeness profile, and `audit-qualify` reads a fresh
  snapshot of each required conversation and compares both. A changed,
  undecodable or missing source is refused with "rerun audit-sweep". The
  manifest version is now 4, and `audit-qualify` refuses a version 3
  manifest, which has no source digests, with "rerun audit-sweep".
- `sidecar_metadata.py` now protects the timestamps a rollback restores.
  Rollback copies the backup back with `cp -p`, but `verify` had checked only
  the backup's content, so a backup whose timestamp changed would have restored
  the wrong freshness timestamp. `backup` now confirms each copy carries the
  sidecar's timestamp, and `verify` fails with `backup timestamp changed` when
  a backup file's timestamp differs from the manifest.
- A watcher reaching its daemon directly no longer stops a whole batch when
  one conversation's fetch fails with an HTTP error that quotes a refused
  connection or unknown host, such as a 502 `dial tcp ...: connection refused`.
  It had counted the daemon as down, so the older conversations behind that
  one were never synced and an idle timeout could end the watcher while the
  daemon still answered. The watcher now asks the daemon's own listing RPC,
  once per tick. If it answers, that conversation is skipped and the batch
  goes on; if not, the daemon counts as down as before, so a reverse proxy
  pinned as the daemon URL whose daemon has stopped still idles the watcher
  out. Refused connections, and HTTP answers through a forward proxy, are
  handled as before.

### Changed — completeness profile `sqlite-v1-format0-agy-1.3.0-19be6af38f7b-planner50-permission2-prompt23`

- **Existing SQLite attestations need re-verification.** The profile id
  changed, so every attestation minted under
  `sqlite-v1-format0-agy-1.3.0-19be6af38f7b-planner50-permission2` reads as
  `unknown` until the next live sync or watch re-verifies it.
- Historical CLI sessions that store ChatMessagePrompt field 23 are no longer
  refused outright as `unknown persisted protobuf fields`. 15 retained
  sources, written between mid-June and late July 2026, carry it 47 times. It
  holds a structured copy of a `grep_search` step's results on the tool-result
  prompt that answers it; later builds write the same content to field 25,
  which the reader already compares. The daemon never returns field 23, so the
  reader now accepts it as a second declared source-only field, by number and
  wire type only, with no invented name. It is accepted only on a generator
  record's chat-model prompt, once, on a tool-result prompt that names its tool
  call and step, when the payload is a strict `google.protobuf.Struct` of the
  observed shape and every value in it comes from the named `grep_search`
  step: each path, line and line number + 1 from the matching result, and any
  remaining count from `total_results`. Anything else is still unknown. These
  sources still have to pass the projection checks before they verify.
- An attestation's `sourceOnly` record now has one entry per declared field
  present: field 50 first, then field 23, each with its own count, SHA-256
  and payloads.

### Changed — completeness profile `sqlite-v1-format0-agy-a759ce7c7a23-planner50`

- **Existing SQLite attestations need re-verification.** The profile id
  changed, so every attestation minted under
  `sqlite-v1-format0-agy-a759ce7c7a23` (84 standard attestations at the time)
  reads as `unknown` until the next live sync or watch re-verifies it.
- Historical sessions that store CascadePlannerConfig field 50 are no longer
  refused outright as `unknown persisted protobuf fields`. 78 retained sources
  (72 CLI, 6 IDE) carry it in generator and executor metadata. The current
  schema reserves the number and the daemon never returns it, so the full RPC
  could never match. The reader now accepts it as a declared source-only
  field, by number and wire type only, with no invented name or type, and only
  with the payloads seen so far: empty, or nested fields 2 and/or 4 set to
  zero. It is accepted at the two places it was observed and nowhere else:
  `planner_config` in a generator record and `cascade_config.planner_config`
  in an executor record. Every other planner is still unknown, including an
  executor record's `request_override_config.planner_config` and a planner
  nested deeper, for example in an agent definition, as is any other number,
  wire type, location or nested content. ChatMessagePrompt field 23 stays
  unknown. These sources still have to pass the projection checks before they
  verify.
- The attestation for such a source carries the reason
  `verified except declared source-only fields absent from RPC` and records
  the declared path, the number of occurrences, a SHA-256 of the stored bytes,
  and the payloads themselves, so the sidecar keeps them under `agyReader`.
  The source digest still covers the bytes; only the comparison with the RPC
  leaves them out.
- Each output that reports a verification result shows such a source apart
  from plain verified. `audit-qualify` prints `VERIFIED WITH SOURCE-ONLY
  FIELDS` and the reason instead of `VERIFIED`. `doctor` counts it as
  `verified with source-only fields`, separately from `verified`. An
  `audit-sweep` manifest records the reason for that conversation and counts
  it in a new `verifiedSourceOnly` field, which the summary line prints as
  `verified-with-source-only-fields`; `verified` now counts plain verified
  results only. The manifest version is now 3, and `audit-qualify` refuses a
  version 2 manifest with "rerun audit-sweep", because its `verified` does not
  mean the same thing. Watch and `--sync` add the reason to their `synced` and
  `wrote` lines, and the format-audit helper's `Reader sync: PASS` line and
  the record it writes say how many of the required conversations verified
  with source-only fields. Nothing else changes: such a source is fresh, needs
  no re-sync, keeps doctor healthy, and qualifies a format-audit record as a
  plain verified one does.

### Changed — bare invocations now cover every session store that exists

Previously a bare `agy-reader` (no `--root`, no `ANTIGRAVITY_CLI_ROOT`)
operated only on the CLI store `~/.gemini/antigravity-cli`. It now operates on
**each default store that exists on disk**: the CLI store and the
Antigravity 2.0 (IDE) store `~/.gemini/antigravity`.

What this means for existing CLI users:

- If your machine does not have `~/.gemini/antigravity`, nothing changes.
- If it does, bare `--list`/`--watch`/`doctor` now also see the IDE store's
  sessions. `--list` gains a trailing surface column (`cli`/`ide`) whenever
  more than one root is in play; single-root output is unchanged.
- The IDE surface never breaks the CLI one: a store whose daemon is down (the
  IDE is closed) is treated as *waiting* — `--watch` polls it quietly while
  continuing to sync the CLI root, and `doctor` still exits 0 as long as a
  discovered root is healthy. Only explicitly requested roots (`--root`,
  `ANTIGRAVITY_CLI_ROOT`) are hard requirements.
- To pin the old behavior exactly, set `ANTIGRAVITY_CLI_ROOT` or pass
  `--root ~/.gemini/antigravity-cli` — explicit configuration suppresses store
  discovery.

### Added

- `scripts/agy-pair.py --token-mode` can now pair agy with a reader without
  putting agy's token in any process's arguments, where other local accounts
  could read it. `no-flag` lets agy pick its own token and catches it from
  agy's first tool process, so sync starts after that tool. `shim` (opt-in,
  built with `make shim`, Linux and glibc only) hands agy the token through a
  preload library before agy reads its arguments, so sync starts at once;
  `--agy` must then name the agy executable itself, not a wrapper. The default
  stays `argv`, which still passes `--csrf_token` on the command line.
- `audit-sweep --out NEW_DIRECTORY` fetches and renders a fresh corpus from
  one store without cached-sidecar fallback, with a private completion manifest.
- A metadata repair/rollback runbook and Python backup/verification helper
  check payloads, freshness timestamps, parent cycles, and idempotence.
  Installation and audit runbooks now cover service paths, prerequisites,
  and rebuilding the embedded compatibility record. Audit file selection
  and hashing use Python 3 instead of GNU-only utilities.
- Sidecars now carry an optional reader-owned
  `agyReader.parentCascadeId` immediate-parent pointer for subagent sessions.
  Sync/watch resolve relationships in a second directory-wide pass, while the
  `backfill-parent-links` command migrates historical sidecars offline. Raw
  daemon JSON values are preserved across both paths, conflicts are diagnostic,
  and repeated backfill is a no-op.
- Sidecar shape fingerprints completely exclude the reader-owned `agyReader`
  subtree, keeping daemon-format compatibility checks byte-stable as reader
  metadata changes.
- `--root` is repeatable: `--root A --root B` operates on both roots in order.
  Sync-by-id searches the roots in order and uses the daemon, CSRF config, and
  sidecar location of the root that holds the session; an id on no root's disk
  is probed against each root's daemon in order.
- `--watch` runs one loop per root in a single process, with per-surface log
  labels; each loop (re)discovers its own daemon independently.
  `--watch-idle-timeout` exits only once every root has been idle that long.
- The example systemd units (`deploy/systemd/`) trigger on Antigravity 2.0
  activity too: the `.path` unit also watches the IDE's logs dir and its
  `conversations/`, so an idle-exited service re-arms on IDE activity, not just
  agy's.
- `doctor` prints one block per root and reports a `surface:` line plus, for
  IDE roots, a `csrf:` line; IDE daemon port and CSRF token are discovered
  automatically from the Antigravity 2.0 logs. The `watch:` line is root-aware:
  it reports a watcher as running only when that watcher actually covers the
  reported root (explicit `--root` match, or a bare watcher for default roots).
