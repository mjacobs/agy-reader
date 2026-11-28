# agy 1.5.19 compatibility

The previous reader refused JSON and Markdown export for both sides of a
conversation that exchanged messages with a research subagent. The updated
reader preserves the sending conversation, source step index, root
conversation and content kind, plus the executor's background-task idle
interval. A stored step index of zero survives export and verification.
When a system message stores its text only in the nested subagent message,
Markdown uses that text. A SQLite regression fixture checks this form and
the case where the enclosing message already supplies the display text.

## Release conversations

| Exercise | What the saved conversation showed |
| --- | --- |
| Background task and subagent | The 20-step parent read a scratch file and started a child and a timed command. It resumed when the command finished and when the child returned its marker. The six-step child recorded the file read and its message to the parent. |
| Rename and chat-only rewind | Naming an empty conversation created a zero-step database. After two turns it had four steps. Rewinding and resending the second prompt retained the same conversation ID and first two steps. The four-step final transcript contained the replacement prompt and answer. The workspace file kept its original bytes. |
| ACP file read | A successful read returned the fixture lines in a live tool update. A fresh ACP process reloaded the conversation and replayed the same 72-byte result. The four-step native transcript retained the file content, including the native timestamp header lines. |

## Schema and verification

The [binary snapshot](../../artifacts/proto-snapshots/agy-1.5.19-1030610322de/snapshot.json)
matches all 406 extracted descriptor records. All 35 files in the trajectory
and tools closure compiled back to equivalent definitions. Compared with
1.5.18, the closure has six new fields. Of these, the child used the executor
idle interval. The four populated message-origin fields already existed in
1.5.18's descriptors. The previous production decoder lacked their declarations.
The [decoder profile](../completeness.md) adds these five observed fields and
the associated enum. Regression tests change each field in the ordinary and
full daemon responses and require strict verification to refuse each change.

The exercise covered the inline rewind picker and successful ACP file reads.
Full-screen transcript search, API-key-only behavior and successful MCP tool
updates were outside the release exercise.

## Corpus and offline exports

A fresh 1.5.19 daemon reopened 517 distinct SQLite conversations from private
backups. It served all 34,453 steps. The reader rendered every conversation
and strictly verified 516, including ten with declared source-only fields.
The remaining 936-step conversation retained its transcript-only result
with 132 executor records omitted under the existing budget.

The 513 historical conversations account for 34,419 steps. All 510 shared
with the previous audit retained their step counts and verification outcomes,
and every ordinary response for those 510 was equal as parsed JSON. The four
new conversations add 34 steps. All four passed strict verification against
the full and ordinary responses. The empty and pre-rewind captures are
earlier states of the same conversation and count only in the offline checks.

Across those four new conversations, all 33 daemon-owned top-level JSON
fields matched the ordinary responses. Markdown preserved all 34 step headings
in order. Three historical exports matched all 23 fields and all 1,273 headings.
The SQLite schema fingerprint stayed the same. The new conversations added
four path-and-type entries to the ordinary JSON corpus, all under
`systemMessage.agentMessage.sourceMetadata`. All 2,093 prior entries remained.
See the [release evidence](agy-1.5.19-evidence.json) for per-capture results,
canonical JSON hashes and the tested decoder tree.
