# agy 1.5.30 compatibility

A failed file read could make an entire conversation unavailable for sync and
offline export. With agy 1.5.30, the reader now preserves the failure and the
successful retry that followed it. Both the parent and its research child
verified before and after reopening the parent.

## What the reader recovers

In an interactive session, the parent tried to read two bare filenames. The
CLI required absolute paths and rejected both calls before opening a file.
The parent checked its working directory, read the release notes and stock
counts by absolute path and asked a research child to read the orders. It
used the reply to write a balance, checked the saved totals and read a marker.
After reopening the parent with `--conversation` in a new process, it read
the balance and a second marker.

The database and full RPC store each rejected `read_file` as a generic error
without a result or a hook decision. The ordinary response shows a failed
`VIEW_FILE` step. In the exercise, `notes.txt` became
`file:///notes.txt` even though the file was in the workspace. The old reader
checked the full response successfully but treated the missing result as a
possible hook denial and refused the ordinary response.

The reader now checks that the retained call and both error messages name
the same file. It also checks the tool source and the sequence of status
changes before reconstructing the URI. It leaves relative paths with directories outside
this rule. The verification profile changed so previously refused sessions
can be checked again. No embedded descriptor change was needed.

The original reader refused both parent exports at 19 steps and again at 26.
The child had six steps in both captures. With the fix, all four captures
passed strict verification against full and ordinary RPC. Removing or changing
the filename in a test copy of the full response or the URI in the ordinary
response failed verification in all four tests. Offline JSON matched every
daemon-owned field, and the Markdown retained the failures, counts and
markers. The two captures of each conversation count only once in the sweep.

## Historical conversations

A fresh 1.5.30 process served private SQLite backups of the CLI store. The
reader fetched and rendered all 853 selected conversations, covering 46,715
steps. Strict verification passed for 848, including ten with declared
source-only fields. One 936-step conversation remained transcript-only
because executor metadata was omitted. Three generic wrappers and one generic
result still prevented verification of four other conversations.

All 851 ordinary responses from the 1.5.29 replay were byte-identical under
1.5.30, with the same step counts and verification outcomes. The two new
conversations account for the remaining 32 steps.

All 683 conversations from the last qualified release, 1.5.28, were still
present. One grew from 202 to 256 steps by the 1.5.29 replay. Its original
202 steps matched exactly, and the added steps included eight more user
turns. The other 682 step counts held. Four conversations previously refused
because of web searches now verify under the reader's existing search rules.
All other verification outcomes matched.

## Format and coverage

The SQLite fingerprint was unchanged. The sidecar shape gained 16 paths
and lost none. Four boolean experiment flags in the research child each
added an object and a value under both static and agent-script planner
configuration. The keys concern MCP hints, browser subagents, knowledge work
and the Linux sandbox. The child's source verified with all four present.

All 411 extracted records matched the installed binary. All 37 files in the
trajectory and tools closure compiled back to equivalent definitions.
Compared with 1.5.28, there were 12 wire changes, no JSON-facing changes and
one reservation of a field number. The changes include checkpoint grounding
metadata, MCP server provenance, a multimodal read setting, output retry
feedback, and explicit presence for the pre-tool hook decision. No checkpoint
grounding metadata appeared in the sweep. The two rejected reads did not
carry hook results. The `installedFrom` values in the exercise belonged to existing
customization records. They did not exercise the new MCP server field.

The exercise covered local reads, a child reply, a file write and reopening
a conversation. It did not test archive selection, interrupted compaction or
undo, workflow completion during a rewind, hooks, remote control, account and
plugin changes, or the terminal and platform fixes in the two releases.

## Reproduction

- [1.5.30 schema snapshot](../../artifacts/proto-snapshots/agy-1.5.30-54665b3dac74/snapshot.json)
  for CLI SHA-256 `54665b3dac7445b08a0c2807e6db12de03ff5872e3d3adb59f8a0a8b1ead9c78`.
- Baseline reader at tree `cdcf123218dfe3452fb391aa71c193e1d1f8181c`,
  SHA-256 `94bb4232e255d6ef2fedbaa7e9c03c4aacb754d54fbb0b6000b23664beb496f6`.
- Tested reader before generating the compatibility record, tree
  `b2b0d4460f6c8b611577ddddc7f928319532907b`,
  SHA-256 `372f155d16b6e0081884f970f3141ac9f5135b10e3bd27e653585ec9556b8ab2`.
