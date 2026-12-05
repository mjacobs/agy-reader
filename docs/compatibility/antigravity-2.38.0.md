# Antigravity desktop 2.38.0 qualification

The December 4, 2026 Linux audit covered 94 desktop SQLite conversations
with 14,669 native steps, about 26 of them written since the desktop updated
to 2.38.0 that afternoon. Electron's application metadata reported 2.38.0.
The verified listener belonged to the bundled `language_server`, which
independently reported 2.38.0 in its startup log and served the default
`~/.gemini/antigravity` store. The audit used that running server, with the
store in use.

## Persisted schema and presentation

No conversation stored a field the reader does not declare, and 2.38.0
needed no new declaration. One presentation needed a reader change. Three
conversations, one created under 2.38.0 and two under the build before it,
read a long skill file that the desktop saved with two timestamp lines and
cut at the byte limit, with a folded (`>-`) description. The server
presented the skill's name and description for that read. The reader
refused to derive metadata from a timestamped partial read, so strict
verification reported a different presentation and the watcher skipped all
three. The reader now accepts that combination for a folded description
only. With the change, offline JSON for all three matched the ordinary
response exactly.

## Audit results

| Check | Previous reader (`831e8a2`) | Candidate reader, with the skill fix |
| --- | --- | --- |
| Fetched and rendered | 94/94 | 94/94 |
| Strictly verified against full and ordinary RPC | 85, six with declared source-only fields | 88, six with declared source-only fields |

Both readers ran against the same server within the same hour. Every
conversation the previous reader verified also verified with this one.

The final build (`f3f24cf`) ran again after the desktop restarted its
language server, which ran the same 2.38.0 binary. The desktop was in heavy
use by then, and the store held 121 conversations with 17,258 steps. The
reader fetched and rendered all 121 and verified 110, six of them with
declared source-only fields. Every conversation verified in the first sweep
still verified. Offline JSON and Markdown exported for 111 of the 121, and
apart from the reader's own top-level `agyReader` metadata, offline JSON
matched the swept ordinary response for all 111.

Eleven conversations remain unverified, none for a shape new in 2.38.0. Ten
stop at a canceled command that the reader does not qualify. Seven of those
ten were created under 2.38.0, five of them after the first sweep; each of
those five canceled a command that had a background wait set. The same refusal
appears in CLI conversations from agy 1.5.23. The eleventh has a canceled
read. Ten of the eleven export in neither format; one of those stops earlier,
on a `manage_subagents` call. These are tracked separately.

The audit did not take a desktop schema snapshot, since no new field
appeared. The bundled language server had SHA-256
`d1bd1a7b41e6e55a0680a2a4fd967307510a014046456b8ed0d6fe30ffed1607`.
