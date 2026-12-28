# Offline export

Read a supported CLI or IDE SQLite session or a legacy conversation protobuf directly, even when Antigravity and
the agy-reader service are stopped. Supported mappings include the failed image
reads and empty subagent lists observed with agy 1.4.9, plus IDE 2.25.0 file reads
and artifact edits. The [completeness profile](completeness.md) describes
the accepted shapes and remaining limits:

```bash
agy-reader export-offline /path/to/session.db
agy-reader export-offline /path/to/legacy-conversation.pb
agy-reader export-offline ~/.gemini/antigravity/conversations/SESSION_ID.db
agy-reader export-offline --format=json /path/to/session.db
agy-reader export-offline --format=md --out=/path/to/new-transcript.md /path/to/session.db
```

## Export by name

`agy-reader export` finds the session file for you and then exports it as
`export-offline` does, with the same formats, checks and `--out` rules:

```bash
agy-reader export last
agy-reader export 7d0f3c1e
agy-reader export --out=chat.md health check
```

It searches the stores that `--list` shows; `--root` selects others. The name is
tried in this order:

1. `last` is the most recently changed conversation, leaving out subagents.
2. A full conversation id, which can also name a background `implicit/` record.
3. The first 4 or more characters of an id. If no id starts that way, the text
   is searched for as a word.
4. Words. Every word must appear in the first message or in the name of the
   project folder, in any order and letter case. Later messages are not
   searched. Subagents count only when no other conversation matches.

If several conversations match, the command lists up to 10 and fails without
exporting. The conversation it chose is named on stderr, so stdout holds only
the transcript. When two stores hold the same conversation, an id or words
select the copy in the first store.

Flags can come before or after the name.

## Search saved conversations

`agy-reader search` looks through messages, commands, output and file edits.
It uses the [MCP server's](../README.md#mcp-server) matching and masking rules.
All words must appear in the same step, in any order and letter case. Keep
double quotes in the query to match a phrase. The outer single quotes in
the second command keep the shell from removing them.

```bash
agy-reader search health check
agy-reader search '"health check"' --workspace=shop --since=2026-01-01
agy-reader search handler.go --limit=5 --format=json
```

Each conversation shows its title, store, [source state](#read-saved-conversations)
and number of matching steps. Each excerpt comes with a `show --around`
command for that step in that store. Run it from the same directory if you
gave a relative path. If the store path itself was masked, set
`ANTIGRAVITY_CLI_ROOT` to that store before running the command.

Flags can come before or after the query. To search for a command with flags,
put `--` before it, as in `agy-reader search -- test --verbose`.

| Flag | What it selects |
| --- | --- |
| `--root=PATH` | A store to search. Repeat for several. The default is the same as `--list`. |
| `--workspace=TEXT`, `--model=TEXT` | Part of a workspace path or model name, ignoring case. Both filters apply when given together. |
| `--since=TIME` | Conversations active at or after this local date (`YYYY-MM-DD`) or RFC 3339 time. |
| `--until=TIME` | Conversations started by the end of this local date or before this RFC 3339 time. |
| `--limit=N` | Matching conversations per page, most recently active first. Default 10, maximum 50. |
| `--offset=N` | Matching conversations to skip. Repeat the search with the offset printed at the end of the page. |
| `--matches-per-session=N` | First matching steps to show in each conversation. Default 3, maximum 20. |
| `--format=text\|json` | Text by default. JSON gives `sessions`, `warnings` when present and `next_offset` when another page is available. Each session has `matching_steps` and `matches` with a step number, snippet and `open` command. |

Search reads the saved JSON copy when possible, otherwise the session file.
When stores share an id, the first store with a session file wins, or the
first with a copy if none has the file. Search writes no index, changes
nothing in the stores and contacts no daemon.

A search with no matches succeeds with `No matches.` or an empty `sessions`
array. An empty query is an error. Check stderr or the JSON warnings even
on an empty page. Unreadable conversations or steps are skipped, and an
older copy may lack recent steps or the model you filtered by. The
`show` command prefers the session file, so you may see newer text when
you open a match. A failure to list a store you named exits with status 1.

## Read saved conversations

`agy-reader show` prints a conversation from whatever is left of it on disk. Use
it when the session file is gone and only `<id>.trajectory.json` remains, which
`--list`, `export` and `export-offline` do not read:

```bash
agy-reader show --list
agy-reader show latest
agy-reader show --around 3 22222222
agy-reader show --around 3 --context 10 22222222
```

`--list` prints one row for each copy of each conversation: id, last activity,
store, source state and title. The store is `cli` or `ide`, or its path when two
stores have the same name. Listing reads every saved copy, so it takes longer
than `agy-reader --list`. The source states are:

| State | Meaning |
| --- | --- |
| `original` | the session file, with no saved copy, an unreadable one or one that holds another conversation |
| `original+copy` | both, and the copy is as new as the session file |
| `copy only` | the session file is gone |
| `older copy` | the session file changed after the copy was saved, or cannot be opened; the row comes from the copy |
| `unreadable` | neither file could be read; a warning gives the reason |

The states come from the files' names and times. They do not say that a copy was
checked against its session file, or that an `original+copy` session file can be
read.

To open a conversation, give `latest` (or `last`), a full id, or the start of
one. `latest` is the first one in the list that is not a subagent's: one that
says so itself, or that another listed conversation says it started. Before it
opens one, `latest` also asks its session file, and those of conversations with
an older copy that changed after it began. It skips one that they say is a
subagent's, with a warning, and goes by the last step of a restored session file,
not by when it was restored. The list doesn't ask, so it can leave such a row
unmarked or higher up. If a file that may name it as a subagent's cannot be read,
`latest` opens it and warns that it cannot tell for certain. A saved copy dated
as late as its session file, or later, is taken to be complete, so a worker or a
later step that only the session file records can be missed. If a restore dated
every session file later than its copy, `latest` may read them all, which can
take a while in a large store. When the
saved data is too damaged to tell, the list marks it `[subagent?]`, and `latest`
shows that row and opens nothing.

If several
conversations fit, or two stores hold the same id, `show` lists them with their
store paths and opens none. When you give an id, a file that is there but cannot
be opened counts too, by the id in its name, and shows as `unreadable`. `latest`
and [history](#trace-a-file-change) don't count it: they use the copy that opens,
also from another store, and warn about the file. Give more of the id, or name
the store with
`--root=PATH`. Use `show -- last` or `show -- latest` if the id itself is
`last` or `latest`.

`show` reads the session file first, whatever the list used. It falls back to
the saved copy when that file is gone or cannot be read, and the `Source` line
and a warning on stderr say so. The copy is called verified only when it still
holds the contents that sync [verified](verification.md) when it was saved. Even
then, it may miss steps added later. Warnings also report steps that could not
be decoded, omitted executor records, and a file named for one conversation that
holds another.

Values that look like secrets are replaced with `[REDACTED]` by the rules of the
[MCP server](../README.md#mcp-server), also in file names and store paths. A
conversation whose id is masked opens by its real id, the start of that, or the
masked id in quotes. The rules work by pattern, so read a transcript
before you share it. `show` contacts no daemon and writes nothing to a store.
Background `implicit/` records are not included.

## Session brief

Use `brief` to decide what to check when you resume a conversation.

```bash
agy-reader brief latest
agy-reader brief --root=STORE 22222222
agy-reader brief 22222222 --format=json
```

Selection, repeated `--root` flags, masking and source warnings work as for
[`show`](#read-saved-conversations). The command reads local files only. It
doesn't run the recorded commands or send the transcript to a model.

In the [sample](../internal/render/testdata/readme_sample.trajectory.json),
step 3 edits `internal/health/handler.go`, step 4 runs
`go test ./internal/health` with exit 0, and step 5 is the agent's own
account of what passed. Another edit at step 6 would be flagged because the
check came before it. Copy an item's `agy-reader show --around` command to
read that step in context. If the store path was masked, supply it again
with `--root`.

- The brief shows the first request, the last reply, the number of steps
  and the time spanned by the recorded timestamps when available. It counts
  subagent calls and checks for the named child sessions in the same store.
  Child steps are excluded from the parent's totals.
- A completed file action with an edit result counts as an edit. Proposals
  stay out of the command count, including pending calls and commands
  denied at a permission prompt. A missing result has an unknown outcome.
  A step marked done, a line of output or a reply saying tests passed
  cannot supply a missing exit code.
  Failures count recorded step errors and nonzero exits once per step.
  An earlier failure stays in the history after a successful rerun.
- The brief recognizes common checks by command name and arguments, including
  `go test`, `go vet`, `make check`, `pytest`, `npm test` and `cargo test`.
  A command's exit code alone cannot tell you which tests ran. Help and
  version requests, pipelines and command lists keep their own exits.
  Only a recognized check with a known exit sets the point used to flag
  later edits.
- A cancellation or other early ending comes from a recorded turn ending.
  A stale copy can be missing later steps, even when it has no such record.
  A canceled turn can also be followed by another turn. When the recording
  identifies the step, the linked `show` command includes the ending.

Text is the default. `--format=json` gives the same totals, source, warnings
and ordered `events`. Each numbered event includes its one-based `step` and
`show` command. `last_check_step` is absent without a known check exit.
`edits_after_check` counts all later recorded edits. Both formats keep up to
five recent items of each kind and count nonzero exits separately. The last
check with a known exit always appears, even if five later checks have no
exit. The report gives the number of omitted items. Totals cover the entire
available session.

## Compare two sessions

`agy-reader compare A B` sets two saved conversations side by side, for when you
ran the same task twice. Give two full or partial IDs from `show --list`. The
Markdown has one table with each run's request, model, time, tokens, changed
files, checks with their exit codes, interruptions and subagents, followed by
each agent's last reply. A test inside a longer command, such as `cd api && go test`,
is not recognized as a check: the row counts such other commands and lists the
failed ones. Step numbers belong to their own column. Actions are not
matched across the runs, and neither run is judged. Steps a fork copied
from its original are marked, and a line above the table warns about its figures.
What the recording lacks says `unknown`, never zero, and incomplete token totals
say what they leave out.
Tokens include linked subagents and are counted as in [usage reports](usage.md):
a call saved in both sessions counts in only one. Masking and local paths work as
in a [handoff](handoff.md), so read the text before you share it.

## Trace a file change

Use `history` to find the requests and commands around recorded writes to one
file. It reads the same stores as [show](#read-saved-conversations), with the
same masking and warnings. It never opens the project file or contacts a daemon.

```bash
agy-reader history internal/health/handler.go
agy-reader history --workspace=/workspace internal/health/handler.go
agy-reader history /workspace/internal/health/handler.go --format=json
agy-reader history --root=/backup/store internal/health/handler.go
```

`--root` selects a session store and can be repeated. `--workspace` gives the
project directory for a relative path. Without it, an exact match under the
current directory wins. Otherwise the path must identify one file relative to
a workspace named by the action or conversation. If several paths fit, the
command lists them and fails. Use an absolute path when the saved conversation
doesn't name a workspace.

Each entry shows the preceding request, the completed file action and its
diff when available. Commands and agent replies follow in step order up to
the next request. Copy the `agy-reader show --around` command to read that
part of the original session. If the store path was masked, substitute the
real path locally.

- A change needs a completed code action with an edit result. Reads, mentions,
  failed writes and steps inherited from another session don't count. A shell
  command that writes a file leaves no such record on its own. When several
  stores hold the same change, the first readable match supplies the entry.
- A proposal may never have run. A refused command can still have a command
  line. Missing exit codes stay unknown. If exit 0 conflicts with an error or
  cancellation, the command is marked unconfirmed. Even exit 0 cannot tell you whether
  the command tested the change, whether anyone committed it, or what the
  file contains now.
- Check stderr for unreadable sessions, missing steps and older copies before
  drawing conclusions from an empty result. If a step has lost its type, it
  could be a new request, so the reader stops linking later commands to the
  earlier change. If no conversation could be read because of errors, the command fails.

`--format=json` returns `changes`, `warnings` and `limits`. Each change has
a one-based `step`, `sessionId`, `root` and an `open` command. A missing
`request` is null and an unavailable `diff` is empty. For an edit a
subagent made before any message of its own, the request is the prompt that
started it, without a `step`. The `after` list
distinguishes `proposal`, `unconfirmed`, `command` and `claim`. Only a recorded
exit has an `exitCode`, including zero.

## Export a session file

With `export-offline`, flags precede the path. Both formats default to stdout; Markdown is the default
format. `--out` creates a new file (mode `0600` on filesystems with Unix
permissions) and refuses existing paths, including symlinks. Prefer it to shell
redirection when protecting an existing file matters: the shell can truncate a redirected file before the reader starts.
The transcript is validated before the output file is created. Reported write
errors remove the new file; a process kill or power loss during writing may
leave a partial new output file.

When executor metadata exceeds the SQLite read budget, both formats report how many executor records were omitted. The export retains the saved transcript steps, including their recorded in-flight statuses.

The SQLite reader uses one read-only transaction and includes committed WAL
data. Keep the `.db`, `-wal`, and `-shm` files together when reading an active
session, or use SQLite's backup API to make a consistent standalone copy.
SQLite may create coordination files when opening a WAL database. The command
does not discover or contact daemons or read or write sync sidecars.

JSON contains the reconstructed trajectory plus `agyReader.offline` provenance:
format version, decoder profile, native source digest, and any declared
source-only protobuf payloads (base64) with their locations and hashes. Empty
sessions have `steps: []`. Daemon sidecars preserve the RPC response, which
may omit `steps` for an empty session; consumers should treat omission as an
empty list. Markdown carries an offline notice and renders the
selected session. Use `--with-children` to nest linked child transcripts from
session files in the same directory. When a child has both a SQLite database
and a same-stem legacy protobuf, the reader prefers the SQLite copy. The
explicitly selected root file always supplies the parent transcript. Neither format supplies a new daemon completeness
attestation. This is a transcript export, not a lossless database backup;
qualified generic wrappers are converted to their display form.

A web search (`SEARCH_WEB`) step shows in Markdown what it saved. It lists the
query, the domain filter if there was one, the search provider, and the search
type when it is not an ordinary web search. The summary the provider returned
is printed in a code block, so text from the provider cannot change the
transcript's own headings. The sources follow as a numbered list. A source
whose address is a plain `http` or `https` address is a link; any other address
is shown as code and is not linked. A source's ID is shown only when it differs
from its address. A search that returned a summary but no sources says so. A
failed search shows its query and, after it, the error it saved. These are the
only search fields Markdown shows by name: anything else the step stored,
including a field the reader does not know, is printed as JSON under "Other
stored search fields", and a search payload the reader cannot read at all is
printed whole with a note saying so. JSON carries the same payload under
`searchWeb`.

A file-search (`FIND`), URL-read (`READ_URL_CONTENT`), MCP resource-listing
(`LIST_RESOURCES`) or remote procedure call (`RPC_ACTION`) step also shows in
Markdown what it saved, done or failed. A search lists its directory, pattern,
type and limits, and prints the files it found. A URL read shows the address,
where it resolved, the document's title and summary, and the text of each
content chunk, in code blocks because that text comes from a web page. A
resource listing shows the server, the cursors and each resource's name, URI,
type and description. A call shows its service and method, and prints its
arguments and result as JSON. Stored text stays out of the transcript's own
structure, in a code span or a code block, and an address is a link only when
it is a plain `http` or `https` address. Anything else a step
stored, such as a field the reader does not know, a value of an unexpected
type, or a text value that a code span would change (line breaks, repeated
spaces, an empty list entry), is printed as JSON under "Other stored
... fields (not shown above)"; a payload that is not a JSON object is printed
whole with a note saying so. A step that stored no payload says so. JSON
carries the same payloads under `find`, `readUrlContent`, `listResources` and
`rpcAction`.

Unknown schemas, protobuf fields, or unsupported tool projections fail without
publishing an output file. So does a saved command whose terminal record
reports a different exit code, command line or working directory from the one
the export would show, since the conversion drops that record. With
`--with-children`, the same conflict in a linked child session fails the whole
export.

Two or more files in the directory can carry the same child conversation ID (a
renamed or restored backup, say). The export picks the copy by name, never by
file time, because copying or restoring a backup can make it look newer than
the current database:

- The file named `<child-id>.db` is the only copy used for that child. If it
  is refused, the export fails and names it; no backup takes its place. A copy
  is refused when its terminal record conflicts, when it is a SQLite version
  the reader does not support, or when it cannot be read at all. A copy that
  cannot be read cannot name its parent, so whether it belongs to the exported
  tree is judged from the exported conversations' own records of their
  children and from the links the other files with that ID carry, such as a
  renamed backup that names the conversation which started it. Those other
  files are reported as warnings and skipped, whatever their own state; they
  only place the child, and are never exported in its place. Only the file
  named exactly `<child-id>.db` counts this way: an unreadable legacy archive,
  or a file that spells the ID in another letter case, is only a warning and
  never stops a readable copy. A SQLite database named for the child takes
  precedence over its legacy `<child-id>.pb` archive, even when the database
  is refused. If several copies of the same format differ only in letter
  case, the exact lowercase filename wins. Without an exact match, two or
  more such copies are ambiguous.
- With no file named for the child, a single file carrying its ID is used.
- With no file named for the child and two or more files carrying its ID, the
  child is ambiguous and the export fails, naming those files. Rename or move
  the copy that should not be read.

A sibling session that is not part of the exported tree, or a child deeper than
the eight levels Markdown expands, never fails the export, whatever its
copies: it is reported as a warning and skipped. For a background record in
`implicit/*.pb`, Markdown identifies the record as implicit and JSON includes
its workspace scope under `agyReader.offline.implicitScope`.

## Known limits

- The command check compares a dropped terminal record's exit code, command
  line and working directory with the exported command. It does not compare
  the record's output with the exported command output. A command line or
  working directory that only the terminal record names is not treated as a
  conflict: the daemon's own presentation of some canceled background
  commands omits the working directory too.
