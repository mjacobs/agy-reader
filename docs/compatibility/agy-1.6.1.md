# agy 1.6.1 compatibility

The updated reader verified 31 more saved conversations. All 31 carried
subagent model descriptions that the previous decoder refused. The reader
also preserves the workbook reference, sheet and cell range that agy saves
when reading an XLSX file.

## What changed

The [release schema](../../artifacts/proto-snapshots/agy-1.6.1-93a2c733b736/snapshot.json)
confirmed four fields and an enum missing from the reader. All five were
already declared in 1.6.0. The reader now compares
`SubagentModelOptions.description`, `Media.sheet_index`, `Media.visible_cells`
and `Media.spreadsheet_content_layers` using the `SpreadsheetContentLayer` enum.

The XLSX projection covers completed reads with medium resolution and the
data layer. Both captured reads contained a stored media URI and explicitly
empty inline bytes. The default read had no sheet index or range. The second
read requested sheet 1 and cells A1:B3 of A1:B4. The saved media carried
an explicit zero for the first sheet. The reader checks both representations
and exports the reference without opening the workbook.

## Release exercise

The 19-step parent read the release notes, plain text and a synthetic workbook.
A 7-step research child read the text and a marker. Both text results kept
the line-range header and omitted line-number prefixes. The parent then
accepted a PNG with no prompt text, identified a blue circle and read the
marker again on the next turn.

The baseline refused JSON and Markdown export of both sources. The updated
reader matched the native steps against full and ordinary daemon responses.
Offline JSON matched every ordinary response field after removing only
reader-owned metadata. Markdown retained the marker, cell selection,
image attachment and reply. Changing the marker or range in test copies of
either response failed strict verification.

## CLI store

A fresh 1.6.1 daemon reopened a private copy of the CLI store. Both readers
selected, fetched and rendered all 1,183 conversations (88,413 steps).
The 943 conversations shared with the 1.6.0 audit retained all 59,274 steps,
their identities and their verification outcomes.

| Result | Baseline | Updated |
| --- | ---: | ---: |
| Verified without source-only fields | 1,138 | 1,169 |
| Verified with declared source-only fields | 10 | 10 |
| Verified transcript only | 1 | 1 |
| Unsupported | 34 | 3 |

The same four historical exceptions remained outside full verification.
The 936-step transcript omitted executor metadata. A 136-step conversation
retained an unsupported 1.4.3 tool projection. Two conversations added
since the last audit ended before the local 1.6.1 installation. One contained
a cleared subagent invocation (2,336 steps) and the other a failed read
with a byte offset and starting line (605 steps).

## Format and limits

SQLite remained at user version 1 with seven tables, two indices and the
[same schema fingerprint](../../COMPATIBILITY.md). The sidecar union grew
from 2,429 to 2,455 paths with no removals. The additions covered spreadsheet
selection, media resolution, subagent settings, line numbering, experiment
and executor settings, and an error code. The new shape fingerprint is
`sha256:83903ce7b6a160685b82410bcd1e927cd5669660ceae97afbdd947dd0bd4ec7f`.

All 418 extracted records matched their byte ranges in the installed binary.
The 37 files in the trajectory and tools closure compiled back to equivalent
definitions. The comparison with 1.6.0 found 11 additive wire changes and
no JSON or descriptor-only changes. New declarations for audio and video
generation, policy engine mode, text block descriptions and hook model names
were outside the exercised changes and remain outside the embedded schema.

The exercise did not cover alternate media routes, other Office or OpenDocument
formats, additional content layers, queued media recall, rewind, plugin hooks,
streaming print mode, shared servers, remote sessions or the IDE.

## Reproduction

- agy 1.6.1 Linux executable SHA-256
  `93a2c733b736b700109b4efe9455e553fd97727d69f3dd3974cda0229b899a57`.
- Baseline commit `9a81235624c5a341a8d55d155df90e5513177bb0`,
  tree `99adcd24138043988f8463ac3b50f53372529562`, reader SHA-256
  `cc97268b9c897029f7f34d0ae56628524bb6eeabcc118829fb2b90b6e3c2cd2a`.
- Updated decoder commit `4a2363d0ef2d958cee0d169c6fc344031b071b08`,
  tree `e6c98538dbaab171eae497d9bb4a3dff4e308537`. The sweep used the
  pre-commit build with SHA-256
  `650de814d0d10f90329cc3dd76907fd2b76c6a068390e117801ec28b09240751`.
  The clean build had identical executable code and SHA-256
  `65051b9b80e531d0be3b64b70b1f2e27dffacc40667fda86b4a2cf6edc644e39`.
