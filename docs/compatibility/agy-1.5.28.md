# agy 1.5.28 compatibility

agy-reader needs no code change for agy 1.5.28. The existing decoder verified
and exported a 1.5.28 conversation that read an image, ran a subagent, and
continued after being reopened with `--conversation` in a new agy process.
The release adds new protobuf fields, including a tool-call record on generic
steps and an effect on error steps, but none of them appeared in the saved
conversations audited here.

## What the release conversation retained

The exercise ran an interactive session in the default `accept-edits` mode on
synthetic fixtures. In the first turn the agent read the release notes, two
inventory files, an 8×8 PNG and a marker file, listed a directory with `ls`,
and started one research subagent that read one file and sent its answer back
to the parent. The image read was saved as a `viewFile` step carrying the
image as media data. The child's reply was saved as a generic `send_message`
step addressed to the parent, which the parent received as a system message.

After the first turn the parent had 17 steps and the child 6. agy was then
stopped and the parent reopened with `--conversation` in a fresh process. The
second turn read one inventory file and the marker again, leaving the parent
with 24 steps. The child did not change.

Strict verification passed for both conversations at both states. Offline
JSON matched every daemon-owned field of the ordinary response (17 of 17 and
24 of 24 parent steps, 6 of 6 child steps, no differences), and the Markdown
export contained the marker. The release's other conversation-related
changes, including live auto-titles, the removed-model fallback on resume,
queued prompts after a canceled turn, finish-reason handling and ACP session
forking, were not exercised.

## Corpus and schema

A fresh 1.5.28 daemon served private SQLite backups of the CLI store. The
sweep selected, fetched and rendered 683 of 683 conversations, covering
41,263 steps. Strict verification passed for 674, including ten with declared
source-only fields. One 936-step export remained transcript-only because its
executor metadata was omitted. The reader refused strict verification for
eight other histories.

All 552 conversations from the 1.5.26 audit kept their 36,082 steps and their
verification results. Of the 52 conversations first audited with 1.5.27, four
are still refused, for web-search and generic-wrapper steps. The 1.5.27
report counted five; its per-conversation list was not kept, so the fifth
could not be matched. Of the 79 conversations written since, 76 verified,
including the release exercise. The other three were written by agy 1.5.27
and hold Gemini web-search steps that the reader does not yet qualify. A
control replay of those three with the verified 1.5.27 binary returned
byte-identical ordinary JSON and the same refusal.

The SQLite fingerprint matched 1.5.27. The sidecar shape changed because of
four new experiment flag names under the planner configuration's
`experiments.values` map, each in the static and agent-script copies. Two of
them appear in 80 conversations written since December 8, by 1.5.27 and
1.5.28. The other two appear only in the 1.5.28 release conversations. They
are keys in an opaque configuration map, and every conversation that carries
them verified.

All 411 extracted descriptor records matched the installed binary. All 37
files in the trajectory and tools closure compiled back to equivalent
definitions. Compared with 1.5.27, the 29 additive wire changes include
`CortexStepGeneric.tool_call_step`, `CortexStepErrorMessage.effect` with a
new `ErrorEffect` enum, elicitation call and result fields, a
`max_parallel_tools` executor setting, memory and sandbox flags, and admin
control messages for the account API. Seven of the eight descriptor-only
changes mark older fields and messages deprecated, including
`GenericStepResult` field 8; the eighth adds an import to an onboarding file.
There were no JSON-facing changes. The reader's embedded schema was not
extended, so a future conversation that saves one of the new step fields
will be refused until it is qualified.

The audit did not exercise login and logout, usage indicators, Remote
Control, `--remote-agent` swarm views, proxy, quota or OAuth fixes, plugin
validation, permission hooks, or the other UI and platform fixes in the
release notes.

Three reader builds took part. The release exercise, its strict verification
and both export comparisons used the unchanged reader at commit `1f08dcc`,
SHA-256 `7e9c89b9e8bc0c34216b2eca2163a78b501a20f679c44ae33a1b04db8bc9b49b`.
The corpus sweep used a build of the schema-snapshot commit before it was
rebased onto an IDE-store discovery change; its completeness decoder was
identical. The record was then qualified from commit `4792e95`, tree
`c24532e7cd431705e9263f9b69b998cd682f95af`, which rechecked all 674 required
conversations against that sweep and found every source unchanged. With the
final build, offline JSON of both release conversations again matched every
daemon-owned field of the ordinary response, and the Markdown export again
contained the marker. The agy executable SHA-256 was
`ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.28-ac7c7ffdd49a/snapshot.json)
