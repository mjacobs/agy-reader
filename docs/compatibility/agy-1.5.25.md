# agy 1.5.25 compatibility

agy-reader can now sync and export agy 1.5.25 conversations. The previous
reader refused every release conversation, because 1.5.25 saves a new
setting in each executor record. It also refused offline export of
checklist updates, whose saved result 1.5.25 shortens to a bare `OK`.

## What the release conversation retained

The exercise ran an interactive session with `toolPermission` set to
`request-review` for that session only, so that command calls outside the
allow list raised permission prompts. The workspace held a `PreToolUse` hook
whose command does not exist. Over three turns the agent read three text
fixtures and a small PNG, ran `wc`, edited one file, ran `cat`, and read a
marker file twice. The `cat` prompt was answered "Yes, and always allow in
this conversation", so the next `cat` ran without a prompt. A `head` prompt
was answered "No, cancel". No tool call was blocked by the missing hook
command, which matches the release note that such hooks now fail open. The
hook left no result on any step.

The conversation has 37 steps. Each of its four executor records stored
`TrajectoryConversionConfig.require_user_turn_before_context_role` (field 24)
as `true`, and both RPC verbosities returned it as
`requireUserTurnBeforeContextRole`. The seven `update_steps` results were
saved as `OK` alone, without the `Created At` and `Completed At` lines older
checklist results carry; both RPC verbosities returned the same text.

The reader now declares the setting and accepts the bare checklist result.
It also qualifies the two prompt answers, which no earlier exercise had
produced: the rejected sandboxed command, presented as an unrun
`RUN_COMMAND`, and the conversation-scoped approval, whose step keeps the
request, one persisted `command(cat)` rule and a matching grant. Offline JSON
matched every daemon-owned field of the release daemon's ordinary response
(37 of 37 steps, no differences). Markdown contained the marker. Strict
verification passed against the full and ordinary responses. In tests,
changing or removing the setting, an undeclared field beside it, other bare
checklist text, and altered arguments, triggers, rules, answers or hook
results on either prompt are all refused.

The release declares `CompletedInteraction.completed_at`, a
`PermissionInteraction` review-bypass flag, review-bypass duration and label
fields on `PermissionInteractionSpec`, and new fields on `AgentConfig` and
`SidecarConfig`. None of the three answered prompts stored any of them, so
the reader still refuses them.

## Corpus and schema

A fresh 1.5.25 daemon served private SQLite backups of the CLI store. The
reader fetched and rendered 544 of 544 conversations, covering 35,773 steps.
It strictly verified 542, including ten with declared source-only fields.

All 543 conversations that existed at the 1.5.24 audit kept their step
counts (35,736 in total). 541 of them verified, up from 533: the eight agy
1.5.23 conversations that audit could not verify now pass with reader
changes made since. The two exceptions are unchanged: the 936-step
transcript-only conversation and the one where a hook denied
`exit_plan_mode`.

The SQLite schema fingerprint matched 1.5.24. The sidecar shape changed. The
new paths are a persisted rule in a completed permission answer
(`completedInteractions.response.permission.persistGrants.allow`) and
default grants in a user turn's previous configuration
(`userInput.lastUserConfig...permissionConfig.defaultGrants`). Only the
release conversation presents either, and both follow from its
request-review prompts rather than from a daemon change.

All 409 extracted descriptor records matched the installed binary, and all
37 files in the trajectory and tools closure compiled back to equivalent
definitions. Compared with 1.5.24 there were 8 wire changes, all field
additions, and no JSON-facing or descriptor-only changes. These counts
describe declarations, not what the daemon saves.

The exercise did not cover `auto` mode or the `agy acp` auto-review
metadata, review bypasses, `PreToolUse` hooks that rewrite arguments,
multimodal video, audio or document requests, remote agent sessions, Remote
Control, `/swarm`, `/theme` or other terminal user interface changes.

## Shared CLI server (experimental)

1.5.25 also ships an opt-in shared server (`AGY_ENABLE_SHARED_SERVER=1`,
`agy server start`), which the transcript audit above did not run. It was
checked separately on 2026-12-06 in a throwaway store. The server publishes
its port and token in `daemon/cli-server.json` (`schemaVersion` 1,
`protocolVersion` 1, mode 0600 in a 0700 directory), logs to
`daemon/cli-server.log`, and writes `antigravity_state.pbtxt` into the CLI
store. Interactive sessions attach to it and still start a local language
server, which rejected the server's token with HTTP 401; `agy -p` does not
attach.

Conversations look the same through the server: the reader synced and
strictly verified 3 of 3 (one `agy -p` conversation and two attached
interactive ones), and the watcher used the server without a pinned address.
A server killed with `SIGKILL` leaves `cli-server.json` behind; the reader
then ignores it because the named process is gone. Only these short
conversations were checked through the server; subagents, long-running
turns and Remote Control mode were not.

The tested decoder tree was `9bc0860ad07af09da962dd19a54609e9c77992bc`
at commit `1618ae3`. The baseline reader at `6ca30a7` had SHA-256
`7240a45042e4576cf0bc82675712a4405bbcd1c27675c0364936a9eb794611c7`.
The CLI SHA-256 was
`f3eb9b40b736feb411c086e41f2bb314af91470c60d4fe1973125482f983e449`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.25-f3eb9b40b736/snapshot.json)
