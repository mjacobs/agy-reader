# agy 1.5.20 compatibility

agy-reader can export a saved conversation after `agy conversations compact`
rewrites its database. The reader used for 1.5.19 passed the 1.5.20 checks
without a decoder change. Compaction can change the executor metadata that
appears in JSON even when every conversation step survives.

## What compaction changed

A new two-turn CLI conversation read three synthetic files, then read one
again and returned its inventory line and marker. Its live sidecar passed
ordinary sync verification. Offline JSON matched all eight daemon-owned
top-level fields, and Markdown contained all 11 step headings and the marker.
The compactor skipped a recently modified private copy. Once the copy met
the ten-minute idle threshold, the CLI reported that it had nothing to reclaim.

On a private copy of a 977-step historical conversation, compaction reduced
the database from 21,823,488 to 19,955,712 bytes. The original and compacted
exports each matched the ordinary response for that state across all eight
daemon-owned fields. The CLI removed repeated requested agent specifications
from 58 executor records and repeated loaded customizations from 57.
Markdown retained all 977 step headings. Only its export timestamp
changed. Undo restored the original database byte for byte.

## Corpus and schema

A fresh 1.5.20 daemon reopened 518 SQLite databases from private backups.
It served all 34,464 steps. The reader rendered all 518 conversations and
strictly verified 517, including ten with declared source-only fields.
The remaining 936-step conversation retained its transcript-only result
with executor metadata omitted. All 517 conversations shared with the
1.5.19 sweep retained their step counts and verification outcomes. Ordinary
JSON matched for 516. The deliberately compacted conversation accounted for
the one difference.

All 406 descriptor records in the [release snapshot](../../artifacts/proto-snapshots/agy-1.5.20-f4fd2a6b777d/snapshot.json)
matched the installed CLI binary. All 35 files in the trajectory and tools
closure compiled back to equivalent definitions and matched the previous
release. Both the SQLite schema fingerprint and the ordinary JSON shape
fingerprint matched 1.5.19.

The CLI SHA-256 was `f4fd2a6b777d25a19f08a48c6959908fd1fbb3bd63d918d4937ae8f925e59b48`.
The tested reader tree was `118d143440a2615efa2d5d9c1f3440bffb48d36d`
at commit `d59618b`. Its baseline binary SHA-256 was
`0f85d497b13041eb417221a9560fff6aa662d73c35301a49eed269f3e7f9c67a`.

The exercise covered compaction, backup creation and undo. Backup deletion,
settings navigation, custom-model reasoning levels, ACP session filtering,
unknown-ID headless errors and inline redraw were outside this exercise.
