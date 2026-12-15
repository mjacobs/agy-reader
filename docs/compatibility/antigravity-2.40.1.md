# Antigravity desktop 2.40.1 qualification

Desktop conversations stopped syncing when they asked the user a question,
used the built-in browser, or hit a model error. The reader now supports all
three. In the December 15, 2026 Linux audit, all 323 conversations in the
desktop store verified.

The audit used the running app and its live store. The server's startup log
reported 2.40.1, and the process serving the audited port ran the bundled
`language_server`. The newest saved conversation was from December 9, before
this version, so the 2.40.1 evidence comes from the exercise below.

## What the reader recovers

- **Questions.** An answered, skipped, canceled or still waiting question is
  presented as a question step with its options and answers. The desktop
  drops the original call and result text from that step, so the reader first
  checks that both agree with the saved answers.
- **Built-in browser.** Browser calls keep their whole record, including page
  text, screenshots, and approved visits and downloads. A call refused because
  no window showed the conversation is kept as a failure.
- **Errors.** Error steps save what the error led to, as in
  [agy 1.5.31](agy-1.5.31.md). Browser subagents also save how their older
  steps are compacted.
- **Smaller shapes.** BMP and MP4 reads, an append to an existing artifact, a
  hook-denied read without line numbers, and a literal skill description read
  without timestamps.

## Release exercise

The exercise sent prompts through the desktop's own server, in a folder of
synthetic fixtures.

- One conversation read PNG and BMP images, ran a background script, and
  received a child's report. It then asked three sets of questions. The
  first had a single choice and a multiple choice with a written answer, the
  second was skipped and the third canceled. The reader also verified a copy
  taken while the first set waited.
- A fork taken after step 28 continued with its own turn. It saved a `FORK`
  reference to its parent, which no earlier desktop conversation held.
- The browser needs an app window showing the conversation, so it ran in a
  private headless copy of the same build. It opened a local page after an
  approval prompt, clicked a button twice and reported the count.
- One conversation read an MP4 with no duration. Desktop 2.40.1 sent it to the
  model, and the turn failed with `INVALID_MEDIA`. agy 1.5.31 rejects the file
  before sending it.

The exercise saved seven conversations with 113 steps. The previous reader
refused five of them. All seven passed strict verification, and their offline
JSON matched the ordinary response.

## Audit results

| Check | Previous reader | Candidate reader |
| --- | --- | --- |
| Fetched and rendered | 318/318 | 323/323 |
| Verified | 315 | 323 |
| Of those, with declared source-only fields | 6 | 6 |
| Refused | 3 | 0 |

The five extra conversations are from the exercise. The two run in the private
copy were swept separately, and both verified. The 318 common conversations
returned identical responses and step counts in both sweeps.

## Format and coverage

The SQLite fingerprint matches the one recorded for agy 1.5.31. All 411 records
in the schema snapshot matched the bundled server, and all 38
files in its closure compiled back to equivalent definitions. The reader
copies six declarations from it. The error and compaction declarations are
identical in agy 1.5.31.

The release notes for 2.40.1 describe fewer disk writes for step updates and
background logs. The exercise confirmed that the saved steps and output were
complete, but did not measure writes. It did not cover remote conversations,
automations, plugins, personal API keys, worktree forks or browser downloads
under 2.40.1. Approved downloads were checked in an earlier conversation.

## Reproduction

- [2.40.1 schema snapshot](../../artifacts/proto-snapshots/ide-2.40.1-e5c07aebcdc2/snapshot.json)
  for `language_server` SHA-256
  `e5c07aebcdc24f2562035dcc90e30fe02be7899a4c2e77e01289af841d8d5630`.
- The reader builds are the ones listed in the
  [agy 1.5.31 report](agy-1.5.31.md#reproduction).
