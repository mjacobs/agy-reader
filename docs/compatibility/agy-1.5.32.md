# agy 1.5.32 compatibility

Conversations that used a subagent, a background command or an attached image
stopped syncing and could not be exported. agy 1.5.32 saves two new records in
them, and the previous reader refused any conversation holding either one. The
reader now decodes both. In an audit of 935 saved CLI conversations, the three
new ones held back by these records now verify, and no older conversation
changed.

## What the reader recovers

- **The step a message came from.** `CortexStepMetadata.source_steps` names
  the conversation and step that sent each message between a parent and its
  child. A notice that a background task finished names the step that started
  it.
- **Where an attached image is stored.** agy now saves the image as a file
  beside the conversation, under `.user_uploaded`, and `Media.source_uri` holds
  its path. The inline copy is gone from the prompt. Earlier releases declared
  the field without saving it.

Both daemon responses return the records, and verification compares them.
Markdown links to the saved file but does not embed it, so deleting that file
loses the image. Images the agent reads itself are still saved inline.

One command form also held back the exercise: a background command in the
sandbox with a notification timeout and `IsDaemon: false`. It was accepted
before only outside the sandbox.

## Release exercise

Three sessions ran under 1.5.32 in a folder of synthetic fixtures.

The main one was interactive. The agent read an image and a PDF, was given a
text file named `.pdf`, which came back as plain text, and ran a background
script that printed 40 lines. A research child read one file, then a second
after a follow-up message, and the parent wrote a file from both. A later
prompt attached a PNG and a BMP. After `/model` switched from Gemini to Claude,
the model received a text placeholder for the BMP, and the saved conversation
kept both files. The session continued after `/compact` with a third attached
image. It ended at 49 steps, with 12 in the child.

A print-mode session (`-p`) saved five steps and neither new record. A session
started with `-i` ran a background command and saved seven steps.

The previous reader refused the parent, the child and the `-i` session. With the
change, all four conversations passed strict verification against full and
ordinary RPC. Offline JSON matched every daemon-owned field, and Markdown kept
the markers, results and attachment links.

## Historical conversations

A fresh 1.5.32 process served private SQLite backups of the CLI store. The
reader fetched and rendered all 935 conversations, covering 58,695 steps.
Strict verification passed for 934, including ten with declared source-only
fields. One 936-step conversation remained transcript-only because executor
metadata was omitted.

| Check | Previous reader | Candidate reader |
| --- | --- | --- |
| Fetched and rendered | 935/935 | 935/935 |
| Verified | 931 | 934 |
| Refused | 3 | 0 |
| Transcript only | 1 | 1 |

All 921 conversations from the 1.5.31 audit were still present with the same
verification outcomes, and 919 ordinary responses were identical. The other two
had continued since: they gained 138 and 509 steps, and three of their earlier
steps went from canceled to done.

## Format and coverage

The SQLite fingerprint was unchanged. The sidecar shape gained 30 paths and
lost none. They describe the source steps, the attached files and their size
and checksum, artifact snapshots in a checkpoint, and one planner experiment
setting.

All 412 extracted records matched the installed binary, and all 37 files in the
trajectory and tools closure compiled back to equivalent definitions. Compared
with 1.5.31 there were 13 wire changes and no JSON-facing changes. One unused
tool setting was removed. The release also declares an invocation mode, audio
timing, orchestrator model roles and function behavior. None of these appeared
in the sweep, so the reader would still refuse a conversation that saved one.

agy no longer opens a local HTTPS port beside its HTTP port. The paired reader
and the sweep both connected without it.

The exercise did not test `agy acp`, Remote Control, administrator controls,
plugins, MCP servers and their media, reverts in forked conversations, the
24 MiB attachment limit, account changes or the Windows fixes. It did not
include the Antigravity desktop app.

## Reproduction

- [1.5.32 schema snapshot](../../artifacts/proto-snapshots/agy-1.5.32-810cd9232454/snapshot.json)
  for CLI SHA-256 `810cd92324540c2299b72c291ff4fb10c2f688aa7cfbd4291be5ec030aec41a0`.
- Baseline reader at tree `9b06fd803fd46d91189008f66f5be59c85ef4df3`,
  SHA-256 `fe7e3263812887a3506229b98cf9dd535eabc93edd94f1a850ae69b814de74be`.
- Tested reader before generating the compatibility record, tree
  `2cbab9148f25c8c8b5952060bbcacd12a339b75c`,
  SHA-256 `ecfd9020830f29d6b2547ecd90b72f8fc77593205c254c6a137050404080d9a8`.
