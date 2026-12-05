# agy 1.5.24 compatibility

agy-reader can now sync and export agy 1.5.24 conversations. The previous
reader refused every release conversation that loaded a skill, rule or
plugin, because 1.5.24 saves a new field on each loaded customization. It
also refused offline export of plan-mode steps, whose saved result 1.5.24
no longer prefixes with timestamps.

## What the release conversation retained

The exercise ran an interactive session in `accept-edits` mode, the mode
whose sensitive-path protections the release notes say were fixed. Over three
turns the agent read four fixtures, including `.env` and `.vscode/settings.json`,
changed one line in `.vscode/settings.json` and appended one to a notes file,
read `.git/HEAD`, entered and left plan mode on request, and read a marker
file twice. No step showed a permission prompt or refusal, because the
configured tool permission setting approves every call. The release's change
to sensitive-path protection therefore left nothing in this transcript to
check.

The conversation has 38 steps. Its executor metadata listed 162 loaded
customizations, and each one stored `LoadedCustomization.customization_scope`
(field 10) with value 1 (`CUSTOMIZATION_SCOPE_USER_GLOBAL`). Both RPC
verbosities returned it as `customizationScope`. The model planned the first
turn itself, so the conversation also holds three `exit_plan_mode` calls and
one `enter_plan_mode` call. Each saved result was only `Plan mode is off.` or
`Plan mode is on.`, without the `Created At` and `Completed At` lines that all
66 plan-mode results in older sidecars carry.

The reader now declares the scope field and accepts the bare plan-mode
result alongside the timestamped one. Offline JSON matched every
daemon-owned field of a fresh daemon's ordinary response. Markdown contained
all 38 step headings and the marker. Strict verification passed against the
full and ordinary responses. In tests, changing or removing the scope, an
undeclared field beside it, and other plan-mode texts are all refused.

The release also adds `Status` values `STATUS_FORCE_DISABLED` and
`STATUS_DEMOTED` to the same message, apparently for the reworked
customization budget. No conversation stored them, so the reader still
refuses them.

The release made `raw_thinking` optional on planner responses and chat
prompts, so an explicitly empty value can now be saved. The reader declares
that presence too, and tests show an empty value is kept in offline JSON and
compared in strict sync. No daemon response in the corpus presented
`rawThinking`.

## Corpus and schema

A fresh 1.5.24 daemon served private SQLite backups of the CLI store. The
reader fetched and rendered 543 of 543 conversations, covering 35,736 steps.
It strictly verified 533, including ten with declared source-only fields.

Of the 531 conversations that existed at the 1.5.23 audit, 529 verified,
the same as in that audit. The two exceptions are unchanged: the 936-step
transcript-only conversation and the one where a hook denied
`exit_plan_mode`. The other eight unverified conversations were written by
agy 1.5.23 later that evening and were already refused by the installed
reader. Four contain a canceled command the reader does not yet qualify.
Three carry image intrinsic metadata (`Media` field 23), which the reader
does not declare; with it declared on trial, they stopped at the same
tool-projection refusal as the four. One has a command with invalid flags.
These are tracked separately.

The SQLite schema fingerprint matched 1.5.23. The sidecar shape changed. The
only new path is `viewFile.mediaData.intrinsicMetadata`, which the 1.5.24
daemon presents for the three conversations with image metadata.

All 408 extracted descriptor records matched the installed binary, and all
37 files in the trajectory and tools closure compiled back to equivalent
definitions. Compared with 1.5.23 there were 12 wire changes, all additions
or new field presence, and no JSON-facing or descriptor-only changes. These
counts describe declarations, not what the daemon saves.

The exercise did not cover default or auto mode, explicit `Ask` rules,
`force_ask` hooks, corrupt-file quarantine, conversation deletion, remote
agent sessions, voice dictation, `/theme`, `/swarm` or other terminal user
interface changes.

The tested decoder tree was `59ad1a512828052f68c2ca31214575fb73bf5bec`
at commit `f3f24cf`. The baseline reader at `831e8a2` had SHA-256
`15e1d744f8611a1ef38d5adfe225510f54c65ad0f7b51d5d7163d3cf14caddbb`.
The CLI SHA-256 was
`4ac9bb6eb4814e0e9ecaa24b0b053214274cf17913e0395b288ed787f7fb29b9`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.24-4ac9bb6eb481/snapshot.json)
