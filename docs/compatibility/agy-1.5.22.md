# agy 1.5.22 compatibility

agy-reader can now export and verify a conversation where one `edit_file` call
made two edits. The previous reader refused to sync that conversation and
stopped its offline export at the edit step.

## What the release conversation retained

The CLI changed two lines in one call, preserved the line between them, and
read the edited file and a separate marker file. The database and full
response retained the ordered `Edits` argument. The ordinary response kept
that argument in the tool call and presented a single code action with a
combined diff, two additions and two deletions.

The reader checked the saved arguments against the retained call. Offline
JSON matched every daemon-owned field in the ordinary response. Markdown
contained all 13 step headings and the marker. The user's joined emoji
survived in the saved prompt. Strict verification passed against the full
and ordinary responses. Changing one replacement or removing the edit list
in private copies of the ordinary response failed verification.

## Corpus and schema

A fresh 1.5.22 daemon reopened private SQLite backups. The reader fetched and
rendered 521 of 521 conversations, covering 34,479 steps. It strictly verified
520, including ten with declared source-only fields. The existing 936-step
conversation still qualified for transcript-only export with executor
metadata omitted.

All 518 conversations shared with the 1.5.20 audit retained their step counts
and verification outcomes. Ordinary JSON matched for 517. The previous audit
compacted a private copy of the remaining 977-step conversation. Only its
executor metadata differed when replayed from the live store's backup.

The SQLite schema and ordinary JSON shape fingerprints matched 1.5.20.
All 406 extracted descriptor records matched the installed binary, and all
36 files in the trajectory and tools closure compiled back to equivalent
definitions. The closure gained one file. The schema comparison counted 65
wire changes and five descriptor changes. Those counts describe declarations.
The conversation exercised multi-edit and joined text. Hook behavior, workflow
workers, canceled-step logs, account flows, Windows and terminal UI changes
were outside this exercise.

The tested decoder tree was `9b9a0a11742de20e8edc529ba1e64e38f9e7a1c0`
at commit `902518c`. The baseline reader at `dd7e655` had SHA-256
`f2b36de31975cb5b656c2081d1ae1d363c15f27617179f1ce1d686a6ab3ec5fb`.
The CLI SHA-256 was
`315ce537334df8812d7936b417e2e1adb6327fd4671b1826227b954b8163fb7f`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.22-315ce537334d/snapshot.json)
