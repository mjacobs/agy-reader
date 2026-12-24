# agy 1.6.4 compatibility

The updated reader syncs and exports conversations written by agy 1.6.4. The
previous build refused every exercise conversation started with `agy -p` or with
stream-json input, because agy now saves how such a conversation was started.
Older conversations are unaffected: all 1,457 shared with the 1.6.3 audit kept
their steps and gave identical ordinary responses.

## What changed

agy 1.6.4 saves `cliInvocationMode` on a conversation started without the
interactive screen. Schemas since 1.5.32 declare the field, but no conversation in
the 1.6.3 audit had it. The reader now decodes and compares it.

The exercise also found calls that made the previous build refuse a whole
conversation. The reader now accepts them:

- a subagent that could not start, because of the nesting limit, which 1.6.4 lowers
  from ten to five, or because a Git hook refused its worktree;
- a read with a media option that the model's `read_file` does not have, or with a
  sound window that starts after its own end;
- a workbook read that lists several sheets, selects one whole sheet or only
  cells, names a range larger than the sheet, asks for formulas or a high
  resolution, or names a sheet that does not exist;
- a question in a headless run, where nobody can answer, and a question that a
  PreToolUse hook first sent to the user for permission.

The conversation and tool definitions in the
[schema](../../artifacts/proto-snapshots/agy-1.6.4-043f28fec0cb/snapshot.json)
gained two fields and one message since 1.6.3 and lost one field. None of the new
ones was seen saved, and the reader still refuses them.
[Completeness](../completeness.md#headless-runs-failed-subagents-questions-and-workbooks-in-agy-164-and-desktop-2431)
describes each rule.

## Release exercise

Thirty-two conversations with 543 steps ran in a private store, not the live one.
All were headless runs or their subagents.

- A 50-step parent read the release notes, used a skill, and started a subagent in
  its own Git worktree. After `/compact` it messaged the subagent again and made two
  edits.
- Two chains of subagents went five deep, and the sixth start was refused. In a
  repository whose Git hook refuses new worktrees, two more starts failed.
- Two long conversations read pictures and PDFs, including names with spaces and
  accents. One of them also read Office files, video and sound, with page ranges and
  time windows. It also tried windows that start at or after the end of a clip, which
  1.6.4 now refuses. Three short ones read large pictures and workbooks.
- Others read missing files and folders, tried to stop subagents that were not
  running, ran a background command with a notification timeout, and asked questions
  with and without a permission hook.

The updated reader verified all 32 against the full and ordinary responses.
Offline JSON matched every ordinary response after removing only reader-owned
metadata, and Markdown kept every step. The previous build refused 21 of them. The
other 11 are subagents, which do not carry the new marker. All 184 altered copies
of a response were refused.

## CLI store

A fresh 1.6.4 daemon reopened private copies of the CLI store and fetched and
rendered every conversation: 1,457 for the previous build, and the same 1,457 plus
the exercise for the updated one (122,134 steps). The previous build ran as six
parallel parts with one daemon each.

| Result | Previous build | Updated |
| --- | ---: | ---: |
| Verified without source-only fields | 1,442 | 1,474 |
| Verified with declared source-only fields | 10 | 10 |
| Verified transcript only | 1 | 1 |
| Unsupported | 4 | 4 |

No conversation that verified before stopped verifying. The same four are refused
as in the 1.6.3 audit, for the same reasons: three with `unsupported 1.4.3 tool
projection` and one with `unsupported generic wrapper`. The transcript-only
exception is unchanged.

## Format and limits

SQLite remained at user version 1 with seven tables, two indices and the
[same schema fingerprint](../../COMPATIBILITY.md). The sidecar union went from
2,483 to 2,503 paths, with none removed. The additions are the start marker, a
subagent setting, question and hook permission details, a retry setting, and the
windows of documents, video and sound. The new shape fingerprint is
`sha256:f3b77bcf5c0d9d637d7f2d15375f4368fcd4e36a2398899b2b5991712e51d468`.

The exercise did not cover interactive sessions, so it did not test an edit
approval, a denied read, `!` shell lines, `/fork`, or answering a question in the
terminal. It also did not cover remote sessions, MCP calls, plugins, ACP, swarms, the
web interface or shared servers.

## Reproduction

- agy 1.6.4 Linux executable SHA-256
  `043f28fec0cb2dcf11e48e3789bef1c3588ed820a852bb0f02ddcd666132c9b9`.
- Previous build: commit `7653ffca3a1575129984788cd8bf9a9ea3974e79`, reader SHA-256
  `820085d73cf69ab81b4633462da0d10e1cc7884f6196bbb115d2b19bddf19d52`.
- Updated decoder: commit `920b1ad5ee6dbdef82b3c3a389494398c9ad37a7`,
  tree `f0aa40bab904cbb211b987021a4a13c0acc01e52`, reader SHA-256
  `aa6a6ac42d10415132bc05f3990854170a02fb87c0c77719c4e34ccdf4299ee3`. The recorded
  sweep used this build.
