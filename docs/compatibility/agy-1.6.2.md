# agy 1.6.2 compatibility

The updated reader syncs and exports conversations written by agy 1.6.2. The
previous build refused all of them. It also verifies 63 conversations from
agy 1.6.1 that had stopped syncing after agy read a skill file.

## What changed

agy 1.6.2 saves two new settings in the executor metadata of every
conversation: `CascadeExecutorConfig.max_parallel_tools` (16 here) and
`CheckpointConfig.max_retained_skills` (10 here). They match two items in the
release notes: running up to 16 parallel-safe tool calls at once, and listing
the skills already read when a conversation is compacted. The reader now
decodes both and compares them in full and ordinary responses. The first field
was already declared in 1.6.1. The second is new in the
[release schema](../../artifacts/proto-snapshots/agy-1.6.2-d44ab3fb5911/snapshot.json).

agy 1.6.2 rejects an edit that leaves out the replacement text. Earlier
releases deleted the matched text. The rejection is saved in two forms. A
single-target edit fails with no result, and the daemon shows it as a failed
file edit. An ordered list of edits is marked invalid, and the daemon shows it
unchanged. The reader accepts both, and only with the exact error text and
arguments observed.

The third change comes from agy 1.6.1, whose audit had no skill read. Since
that release, agy saves a file read without a number before each line. The
reader needed the numbers to find a skill's name and description, which the
daemon adds to the response. It now reads both forms.

## Release exercise

An 83-step parent read the release notes, then six files and a directory
listing in one turn. All seven calls started within 1 ms. It used a skill,
overwrote a CRLF file, which kept its line endings, and made one edit without
its replacement text. After `/compact` it read the skill again, made two
parallel edits, tried the ordered form of the incomplete edit, deleted a line
with an empty replacement, and took a second prompt while a child was working. A 14-step
research child answered twice. A 7-step child ran on a chosen Gemini model.

The previous build verified none of the three conversations and exported none.
The updated reader verified all three against full and ordinary responses.
Offline JSON matched every ordinary response field after removing only
reader-owned metadata. Markdown kept all 104 steps and the markers. Changing a
marker, a new setting's name, either rejection or the skill name in a test
copy of either response failed verification.

## CLI store

A fresh 1.6.2 daemon reopened private copies of the CLI store. Both readers
selected, fetched and rendered every conversation they were given: 1,446 for
the baseline, and the same 1,446 plus the three release conversations for the
updated reader (1,449 conversations, 121,394 steps). The baseline ran as six
parallel parts with one daemon each.

All 1,183 conversations shared with the 1.6.1 audit kept their steps, and their
ordinary responses were identical to those from agy 1.6.1. Three of them that
1.6.1's audit listed as unsupported now verify, under rules added since.

| Result | Baseline | Updated |
| --- | ---: | ---: |
| Verified without source-only fields | 1,363 | 1,429 |
| Verified with declared source-only fields | 10 | 10 |
| Verified transcript only | 1 | 1 |
| Incomplete | 63 | 0 |
| Unsupported | 9 | 9 |

The 63 incomplete conversations are the skill reads described above. No
conversation that verified before stopped verifying.

Nine conversations from 19 and 20 December 2026 remain unsupported. All predate
the local 1.6.2 installation. Two read a PNG that agy saved by reference, three
had a failed read with an incomplete or reversed line range, and one called
`exit_plan_mode` when that tool was unavailable. The other three each contain a
different unqualified call: a failed sandboxed command, a timer tied to a task,
and a read by byte offset through a path with `..`. New conversations can hit
the same cases. The 936-step transcript-only exception is unchanged.

## Format and limits

SQLite remained at user version 1 with seven tables, two indices and the
[same schema fingerprint](../../COMPATIBILITY.md). The sidecar union grew
from 2,455 to 2,464 paths with no removals. The additions covered the parallel
tool limit, an experiment setting, a prompt section override and an error
number. The new shape fingerprint is `sha256:7289a9a77a6ab7c51cee4c0a3f3304130aef108abf72b36abbf21688e692d13b`.

All 420 extracted records matched their byte ranges in the installed binary.
The 37 files in the trajectory and tools closure compiled back to equivalent
definitions. The comparison with 1.6.1 found 13 additive wire changes and no
JSON or descriptor-only changes. New declarations for model features, text
block groups, per-model prompt sections and desktop sidecar badges were not
observed and remain outside the embedded schema.

The exercise did not cover remote sessions and their rewind, plugin review and
hooks that rewrite arguments, large media requests, MCP calls, ACP, the web
interface, shared servers, permission prompts or the IDE.

## Reproduction

- agy 1.6.2 Linux executable SHA-256
  `d44ab3fb5911bb0d5cf11ec64b53c6bb5f53d2958b01431c99ab3c3750052fab`.
- Baseline commit `6b00213dd2e5ede221b42e4b8572f9672cff909a`, reader SHA-256
  `d3f17e567c4355782f987440affd292bca8d1c08b6986bbe08ec4e01895ad5a1`.
- Updated decoder commit `5f610b85434de5238270a21164b6ce9e5ff24140`,
  tree `209694127efff3ea1e1f08516f0c6faed89e971a`, reader SHA-256
  `7f83a765ac7e4d59db7f4b63ca04da33d2e0337268cd3be698d58fc268f574c4`. The
  recorded sweep used this build.
