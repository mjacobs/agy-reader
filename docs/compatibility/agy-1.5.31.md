# agy 1.5.31 compatibility

Conversations that hit a retried or failed model request stopped syncing.
agy 1.5.31 saves what each error led to, and the previous reader refused any
conversation holding that field. The reader now decodes it. In an audit of
921 saved CLI conversations, 19 were held back by the field, 17 of them from
everyday use. All 19 now verify.

Antigravity desktop 2.40.1 saves the same field. Its audit is in a
[separate report](antigravity-2.40.1.md).

## What the reader recovers

`CortexStepErrorMessage.effect` records the outcome of an error step, such as
`ERROR_EFFECT_RETRY_TRANSIENT` after a full server or `ERROR_EFFECT_TERMINAL`
when the turn ends. agy has declared the field since 1.5.28, but the audited
store first holds a value on December 13, 2026. Both daemon responses return
it, and verification compares it. Markdown now shows the saved reason for a
retry where it used to say "error details unavailable".

Five more shapes held back audited conversations and now verify:

- Reads of BMP images, which agy now keeps even when the model cannot use them.
- Timer results that open with the time the timer ran, and a canceled wait
  saved without timestamp lines.
- Timed commands outside the sandbox that asked for a 500 or 5000 ms wait.
- The same commands when agy stopped while they ran. Reopening the
  conversation marks them canceled.

## Release exercise

Two interactive sessions ran under 1.5.31 in a folder of synthetic fixtures.

The first started on a Claude model. A BMP read left a text placeholder for
the model and did not fail the turn. A background script printed 60 lines,
and a research child reported figures that the parent used to write a file.
After `/model` switched the conversation to Gemini, agy rejected an MP4 with
no duration before sending it, and the model received the same BMP as an
image. The conversation then continued after `/compact`. It ended at 42 steps,
with six in the child.

The second ran `/swarm` with two workers. One call switched both workers to
another model, and a worker then finished a further task. The coordinator
saved 25 steps and the workers 22 and 13.

The previous reader refused both parent conversations. With the change, all
five passed strict verification against full and ordinary RPC. Offline JSON
matched every daemon-owned field, and Markdown kept the results and markers.

## Historical conversations

A fresh 1.5.31 process served private SQLite backups of the CLI store. The
reader fetched and rendered all 921 conversations, covering 56,764 steps.
Strict verification passed for 920, including ten with declared source-only
fields. One 936-step conversation remained transcript-only because executor
metadata was omitted.

| Check | Previous reader | Candidate reader |
| --- | --- | --- |
| Fetched and rendered | 921/921 | 921/921 |
| Verified | 898 | 920 |
| Refused | 22 | 0 |
| Transcript only | 1 | 1 |

All 853 conversations from the 1.5.30 audit were still present, with the same
step counts. Every conversation the previous reader verified also verified
with this one.

## Format and coverage

The SQLite fingerprint was unchanged. The sidecar shape gained 39 paths and
lost none. Thirty-six are planner experiment settings. The others are the
error effect, a client message ID on user input, and the definition path of a
slash command.

All 411 extracted records matched the installed binary, and all 37 files in
the trajectory and tools closure compiled back to equivalent definitions.
Compared with 1.5.30 there were ten wire changes and no JSON-facing changes.
Four tool-status fields and two messages were removed from internal step
types. Four fields were added, for account status, checkpoint prompts, restart
behavior and admin controls. None of the four appeared in the sweep.

The exercise did not test `agy acp`, remote sessions, Remote Control,
archiving, plugins, MCP servers, hooks, account changes or the permission
fixes. It confirmed that background output was complete, but did not measure
the reduced disk writes.

## Reproduction

- [1.5.31 schema snapshot](../../artifacts/proto-snapshots/agy-1.5.31-e7d3e36a732a/snapshot.json)
  for CLI SHA-256 `e7d3e36a732ab4feca4021f6443ed154999314ae6674a250c7fee2c8acb05aec`.
- Baseline reader at tree `bb2f352925c850d935f3e3cdb58dfb1c04e82e3b`,
  SHA-256 `c0da34ac4546569b5086d201f5edbdc21d1d0fd8f1cd31177334d9091e2e24b3`.
- Tested reader before generating the compatibility record, tree
  `02928165e7fdfd2c6ac9f02c508b1c17bb7b156b`,
  SHA-256 `8a05b8d90e0bd69edb5dd2efb52500199274c3ff59bb3541f43103c1080edfc8`.
