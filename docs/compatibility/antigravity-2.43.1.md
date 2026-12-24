# Antigravity desktop 2.43.1 qualification

The updated reader syncs and exports conversations written by Antigravity desktop
2.43.1. The extracted schema is byte for byte the one in 2.43.0. The previous build
verified all 351 conversations saved in the desktop store before the exercise, and
the updated one verifies them too.

## What the reader recovers

The checks found calls that made the previous build refuse a whole
conversation. The reader now accepts them:

- a read with a media option that the model's `read_file` does not have, or with a
  sound window that starts after its own end;
- a workbook read that lists several sheets, selects one whole sheet or only cells,
  asks for formulas or a high resolution, or names a sheet that does not exist;
- a question that a PreToolUse hook first sent to the user for permission, and one
  answered while another question in the same call was left without a choice;
- a browser script the user approved that found no window showing the conversation;
- a finished command with a notification timeout that a PreToolUse hook allowed.

[Completeness](../completeness.md#headless-runs-failed-subagents-questions-and-workbooks-in-agy-164-and-desktop-2431)
describes each rule.

## Release exercise

Eleven conversations with 274 steps ran through the server of a private, headless
copy of the app, in folders of synthetic fixtures. They read pictures, PDFs, Office
files, video and sound, ran commands in the foreground and background, started two
subagents, and asked questions with and without a permission hook.

The previous build refused seven of the eleven. The updated reader verified all of
them against the full and ordinary responses. Offline JSON matched every ordinary
response after removing only reader-owned metadata, Markdown kept every step, and
all 56 altered copies of a response were refused.

## Audit results

The previous build checked the live store through the running app. The updated one
checked a private copy through the private app. That copy also held the eleven
exercise conversations and seven more, made in the live store with the same
prompts. The command that a hook allowed was in one of those seven.

| Check | Previous build | Updated |
| --- | ---: | ---: |
| Fetched and rendered | 351/351 | 369/369 |
| Verified | 351 | 369 |
| Of those, with declared source-only fields | 6 | 6 |
| Refused | 0 | 0 |

The 351 shared conversations kept their steps and gave identical ordinary responses.

## Format and coverage

The SQLite schema matched the [CLI fingerprint](../../COMPATIBILITY.md). All 418
extracted records matched the bundled `language_server`, and the 38 files in the
trajectory, tools and browser closure compiled back to equivalent definitions.

The built-in browser opened no page in this exercise, so successful browser steps
rest on the 2.43.0 audit. The exercise also did not cover forks, automations,
plugins, remote conversations or compaction. The separate Antigravity IDE editor
was not checked.

## Reproduction

- [2.43.1 schema snapshot](../../artifacts/proto-snapshots/ide-2.43.1-82c8f6c368d7/snapshot.json)
  for `language_server` SHA-256
  `82c8f6c368d77976f3d619f28be0eb42c2a371aa90f18a83d5ad031f3a1b400e`.
- Reader builds are the ones listed in the
  [agy 1.6.4 report](agy-1.6.4.md#reproduction).
