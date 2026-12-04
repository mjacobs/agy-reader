# agy 1.5.23 compatibility

agy-reader can now export and verify a conversation whose model responses
carry safety verdicts. The previous reader refused such a conversation for
unknown stored fields, so it neither synced nor exported it.

## What the release conversations retained

The exercise used the new `session/fork` method of `agy acp`. An
interactive parent conversation read four fixtures, changed two lines of one
file in a single `edit_file` call, and read a marker file. `agy acp` then
forked it. The fork answered from the inherited history without reading the
file again, wrote one new file, and read the marker. A follow-up turn in the
parent confirmed that the fork had not changed its edited file. An unknown
session ID passed to `session/prompt` returned error `-32002`, as the release
notes describe.

The fork began with the parent's first 16 steps, identical in the ordinary
response, and kept a parent reference of type `FORK` that points at the
parent's last model response. The reader already shows that reference as
"Forked from" in Markdown and does not nest the fork inside the parent.

Three model responses in the fork stored `Step.custom_extensions` with the
`exa.cortex_pb.safety_signals` extension. Each held one introspection verdict
with a classifier name, label and verdict. The daemon returned the same values
under `"[exa.cortex_pb.safety_signals]"` in both full and ordinary RPC. No
earlier conversation in the store used custom extensions, and the
interactive parent did not store any. Which release, model or session
setting produces them is not established.

The reader now declares that extension. Offline JSON matched every
daemon-owned field of the ordinary response for both conversations.
Markdown contained every step heading (22 in the parent, 23 in the fork) and
the marker. Strict verification passed against the full and ordinary
responses. In test copies, changing a verdict, name or label, or removing
the extension, failed verification. An unknown verdict name was refused.
The response messages that only enclose the safety signals are declared
without their fields, so the reader refuses them as embedded payloads.

## Corpus and schema

A fresh 1.5.23 daemon reopened private SQLite backups of the CLI store.
The reader fetched and rendered 531 of 531 conversations, covering 34,732
steps. It strictly verified 529, including ten with declared source-only
fields. The existing 936-step conversation still qualified for
transcript-only export with executor metadata omitted.

One conversation was not verified. In it, a PreToolUse hook denied
`exit_plan_mode` while agy was in plan mode. agy stored the denied call as a
generic step with an error, which the reader does not yet accept. The
reader also does not yet accept the same shape for other denied tools. This
predates 1.5.23 and is tracked separately.

All 528 conversations that existed before the exercise kept the outcome the
baseline reader had recorded in the live store. The private 1.5.22 sweep
manifest was not retained, so step counts were compared only in aggregate.

The SQLite schema fingerprint matched 1.5.22. The ordinary JSON shape
changed. New paths came from server experiment and configuration keys in
conversations created since the previous audit, from the safety signals,
and from the hook results of the unverified conversation.

All 406 extracted descriptor records matched the installed binary, and all
37 files in the trajectory and tools closure compiled back to equivalent
definitions. The closure gained one file. The schema comparison counted 36
wire changes, all additions, and two descriptor changes. Those counts
describe declarations. The safety signal declarations already existed in
1.5.22, outside the closure. The exercise covered fork, multi-edit and
plan-mode exit. Its workspace rule file had a frontmatter description, whose
effect a transcript does not show. Adaptive color schemes, remote-agent bash mode, plugin validation,
permission-rule editing, elicitations, Remote Control and terminal UI
changes were outside this exercise.

The tested decoder tree was `afb40c17720caf2e79ea75e5d1a4def372670ed9`
at commit `9c90204`. The baseline reader at `a354c25` had SHA-256
`c40169a7f1094d0ffe3ba4a77a39ac35e46f551cf4a4ce0995ce8abb1b25c463`.
The CLI SHA-256 was
`df8abb2cbdec63537fef6ff2dc4b9cc5791b5de73630dfcc0e6c83339d18d6c9`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.23-df8abb2cbdec/snapshot.json)
