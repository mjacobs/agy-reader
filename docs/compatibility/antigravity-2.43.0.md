# Antigravity desktop 2.43.0 qualification

The updated reader syncs and exports conversations written by Antigravity desktop
2.43.0. The previous build refused conversations that save an opened picture or
document as a file path, or that hold the new browser details listed below. It
could already read older ones that hold the picture itself or lack those browser
details. In the December 23, 2026 Linux audit, all 350 conversations in the
desktop store verified.

The audit used the running app and its live store. The server's startup log
reported 2.43.0. Desktop 2.42.0 was never audited on its own: the app had
already replaced it. Its saved conversations are part of the store above.

## What the reader recovers

- **Pictures and documents.** The desktop saves a file path in place of the
  content, as [agy 1.6.3](agy-1.6.3.md) does. The transcript keeps the path, not a
  copy of the file.
- **Built-in browser.** Each screenshot now carries its size and hash, and a page
  visit approved once saves its grant.
- **Questions.** The agent may ask a single-choice question without saying whether
  several answers are allowed.
- **Subagents.** One conversation written by desktop 2.42.0 on December 18
  was refused because the agent tried to stop a subagent that was not running and
  later stopped two at once. It now verifies.

## Release exercise

Eight conversations with 243 steps ran through the app's own server, in a folder
of synthetic fixtures. They read pictures, PDFs, Office files, video and sound
with a Claude and a Gemini model, ran commands in the foreground and background,
and started two research subagents. One asked two questions and was then forked;
the fork answered from the earlier reply. One Gemini turn ended in an error
because the service rejected the media, and the reader kept that error.

The browser needs a window showing the conversation, so it ran in a private
headless copy of the same build: 23 steps in two conversations. The agent opened a
local page after an approval, clicked a button twice and reported the count.

The previous build refused six of these ten conversations. The updated reader
verified all ten, and their offline JSON matched the ordinary response.

## Audit results

| Check | Previous build | Updated |
| --- | ---: | ---: |
| Fetched and rendered | 344/344 | 350/350 |
| Verified | 342 | 350 |
| Of those, with declared source-only fields | 6 | 6 |
| Refused | 2 | 0 |

## Format and coverage

The SQLite schema matched the [CLI fingerprint](../../COMPATIBILITY.md). All 418
extracted records matched the bundled `language_server`, and the 38 files in the
trajectory, tools and browser closure compiled back to equivalent definitions.
Compared with 2.41.3 there were 44 wire and 11 descriptor-only changes. The
agy 1.6.3 schema already has all of them.

The exercise did not cover automations, plugins, remote conversations, worktree
forks, compaction, or adding a page to the chat from the browser picker, which
2.42.0 introduced. The separate Antigravity IDE editor is not installed here and
was not checked.

## Reproduction

- [2.43.0 schema snapshot](../../artifacts/proto-snapshots/ide-2.43.0-9f1d7e6c8a4c/snapshot.json)
  for `language_server` SHA-256
  `9f1d7e6c8a4c6b6121e47a24209f28e5756048e998f7d4c9a111006170bb97f7`.
- Reader builds are the ones listed in the
  [agy 1.6.3 report](agy-1.6.3.md#reproduction).
