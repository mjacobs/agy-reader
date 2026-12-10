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

Flags precede the path. Both formats default to stdout; Markdown is the default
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

Unknown schemas, protobuf fields, or unsupported tool projections fail without
publishing an output file. So does a saved command whose terminal record
reports a different exit code, command line or working directory from the one
the export would show, since the conversion drops that record. With
`--with-children`, the same conflict in a linked child session fails the whole
export, and another file carrying the same conversation ID (a renamed backup,
say) is skipped as a duplicate rather than used in its place. A sibling session
that is not part of the exported tree, or a child deeper than the eight levels
Markdown expands, is reported as a warning and skipped. For a background record in `implicit/*.pb`, Markdown identifies the record as
implicit and JSON includes its workspace scope under `agyReader.offline.implicitScope`.

## Known limits

- The command check compares a dropped terminal record's exit code, command
  line and working directory with the exported command. It does not compare
  the record's output with the exported command output. A command line or
  working directory that only the terminal record names is not treated as a
  conflict: the daemon's own presentation of some canceled background
  commands omits the working directory too.
