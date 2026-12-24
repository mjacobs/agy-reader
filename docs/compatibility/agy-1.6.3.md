# agy 1.6.3 compatibility

The updated reader syncs and exports conversations written by agy 1.6.3. When
the agent opens a picture, PDF, Word or PowerPoint file, video or sound with
`read_file`, agy now saves a file path, and the previous build refused every such
conversation. It could already read older ones that hold the picture or PDF
itself. Other conversations already worked, apart from a few failed calls
described below.

## What changed

agy now saves a file path in place of the content when the agent opens one of
those files. Two conversations from December 20, before agy 1.6.2, already had
that form, so 1.6.3 did not introduce it. The transcript keeps the path, not a
copy of the picture. If agy's own copy is deleted, the transcript still verifies
but the picture is gone.

The exercise also found ordinary calls that made the previous build refuse a whole
conversation. They are not new in 1.6.3. The reader now accepts them:

- a failed read of a missing file with only one line number, or of a missing
  `SKILL.md`, and a read the user denied;
- an attempt to stop a subagent that is not running, or to stop all of them when
  none or two are running.

The conversation and tool definitions in the
[schema](../../artifacts/proto-snapshots/agy-1.6.3-a62a01d46bbc/snapshot.json) are
identical to 1.6.2. The rest of the schema is not: a remote-agent service gained a
`GetOrgCustomizationPolicy` method and `net/proto/proto1_features.proto` is gone,
among other changes. The reader uses none of those. It now also decodes
`Media.document_content_layers`, an older field first seen saved here.
[Completeness](../completeness.md#saved-file-references-failed-reads-and-browser-calls-in-agy-163-and-desktop-2430)
describes each rule.

## Release exercise

Six conversations with 189 steps ran in the local CLI store.

- A 49-step parent opened with a bare greeting, then read the release notes and
  used a skill. It started a subagent in its own Git worktree of a repository
  that contains an untracked nested repository, which 1.6.3 fixed. After
  `/compact` and a `!` shell line it messaged the subagent again and made two
  parallel edits.
- A 20-step conversation proposed an edit, which was rejected with a comment.
- An 81-step conversation completed 22 picture and PDF reads: pictures of eight
  types, three resolutions, large pictures that agy scales down, and names with
  spaces and accents. It also tried files the model cannot open, and made the
  failed reads and subagent calls listed above.
- An 11-step conversation read a picture after a permission prompt, and was
  denied another. The other two are subagents.

A seventh conversation of 24 steps, in a private store, repeated the media reads
with a Gemini model, which adds page ranges and video. The desktop exercise covers
sound.

The updated reader verified all seven against the full and ordinary responses.
Offline JSON matched every ordinary response field after removing only
reader-owned metadata, and Markdown kept every step. Across these and the
[desktop exercise](antigravity-2.43.0.md), 98 altered copies of a response were
all refused.

## CLI store

A fresh 1.6.3 daemon reopened private copies of the CLI store. Every
conversation was fetched and rendered: 1,451 for the previous build, and the
same 1,451 plus the six release conversations for the updated one (121,591 steps).
The previous build ran as six parallel parts with one daemon each.

All 1,449 conversations shared with the 1.6.2 audit kept their steps and gave
identical ordinary responses.

| Result | Previous build | Updated |
| --- | ---: | ---: |
| Verified without source-only fields | 1,431 | 1,442 |
| Verified with declared source-only fields | 10 | 10 |
| Verified transcript only | 1 | 1 |
| Unsupported | 9 | 4 |

No conversation that verified before stopped verifying. Five of the nine that the
1.6.2 audit listed as unsupported now verify. The other four each contain a call
that is still unqualified: a failed sandboxed command, a timer tied to a task, a
read by byte offset through a path with `..`, and `exit_plan_mode` when that tool
was unavailable. The transcript-only exception is unchanged.

## Format and limits

SQLite remained at user version 1 with seven tables, two indices and the
[same schema fingerprint](../../COMPATIBILITY.md). The sidecar union went from
2,464 to 2,483 paths, with none removed. The additions cover a generated picture,
a PDF page count, and settings saved for subagents. The new shape fingerprint is
`sha256:4c736cb39d5ee4cd56fe9ad72825a899e79b3245cfa92b05e013dcbe1ca6e5e4`.

An unavailable model could not be produced on this account, and a failed TLS check
stopped agy before it created a conversation. The exercise did not cover remote
sessions, MCP calls, plugins, ACP, the web interface or shared servers.

Two kinds of read were not captured and are still refused: older Office formats and
OpenDocument slides, which the program names as supported, and a cell range of a
workbook that no longer exists.

## Reproduction

- agy 1.6.3 Linux executable SHA-256
  `a62a01d46bbcd45ddc9a22cb67c187fcf1691158fb0a8eeb4b445146943c7feb`.
- Previous build: commit `ec4be92a8dcf79284e008cde93430f8f27e6f90e`, reader SHA-256
  `5a9f38cc9a6aebd2adf32c32d09a206105218c17d4e6469767477190c9deba78`.
- Updated decoder: commit `5659c946bd7b9be418cd356aced79e23e4b78a41`,
  tree `040c2c2bbffcb62b77797ddafdaff2bac4de592b`, reader SHA-256
  `4812acac9a8bc03c5f103d9b6481c0a1dbf9cd64a275ffba4da14444d3e454c8`. The recorded
  sweep used this build.
