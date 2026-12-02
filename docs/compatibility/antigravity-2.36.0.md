# Antigravity desktop 2.36.0 qualification

The December 2, 2026 Linux audit covered 48 desktop SQLite conversations
with 9,401 native steps. Electron's application metadata reported 2.36.0.
The verified listener belonged to the bundled `language_server`, which
independently reported 2.36.0 in its startup log and served the default
`~/.gemini/antigravity` store.

## Persisted schema and presentation

The previous reader refused both export formats for 41 sources. The first
unsupported field was `AntigravityBrowserToolConfig.browser_subagent_webview_model`
(32, optional string) in 32 and `CortexStepUserInput.client_message_id`
(19, string) in nine. The browser setting occurred in 41 sources and the
message ID in nine. Both fields now participate in full and ordinary
comparison. The regressions change each field and remove an explicitly empty
browser model to check that the reader rejects the altered RPC.

The [schema snapshot](../../artifacts/proto-snapshots/ide-2.36.0-d76a6d8b8d79/cortex.protoset)
wraps the raw `third_party/jetski/cortex_pb/cortex.proto` descriptor in a
one-file `FileDescriptorSet`. The bundled language server has SHA-256
`d76a6d8b8d798799f4e4cf0a99bc6a39352f4e929b649271acb3e3efd76a902d`.
`scripts/extract_descriptors.py` found the 223,728-byte record at byte
91,018,449 with SHA-256
`c040de5f5a102f366daa4f45560310b845f52aca97b3f4ba0ebdb8283a32275b`.
The overlay copies only the two observed field declarations, including the
browser model's presence declaration, into the historical schema.

The desktop RPC retains focus updates, cleared wrappers and commands rejected
for an extra argument. It presents the captured failed reads and canceled file
and command calls from their saved arguments and payloads. Completed command
presentations retain the wait and any recorded approval. Remembered approvals
with unqualified argument shapes stop verification and offline projection. The
desktop also adds metadata to the captured subagent definition, three-child kill and
already-finished task timer, presents the domain-filtered web search, and
derives skill name and description from a read that also carries an argument
hint. The profile checks these presentations against the full persisted data.

## Audit results

| Check | Result |
| --- | --- |
| Offline JSON and Markdown | 48/48 in each format, 9,401/9,401 steps |
| Export JSON versus a fresh ordinary RPC, at the same source digest | 48/48 identical apart from reader metadata |
| Strict SQLite, full RPC and ordinary RPC verification | 42 fully verified, six verified with previously declared omissions, zero unresolved |
| Newer SQLite sessions at the verification sweep | Zero |

All six earlier sidecars had the same step count as the SQLite source. One
differed only in generator and executor planner metadata, where it carried the
historical `contextEngineConfig` field that the current RPC omits. The other
five also differed in top-level trajectory metadata and individual step
fields. Fresh ordinary responses agreed with the exports for all six at the
same source digest. The sweep identifies which copy matches the current
daemon and native data. Its evidence does not date the earlier differences.
