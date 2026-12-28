# Sidecar contract

<a id="sidecar-contract-for-agentsview"></a>

Watch can also preserve a first transcript whose format the reader cannot yet
verify. Its `agyReader.completeness` contains `"state": "unverified"` and a
reason. Doctor counts these files even after agy removes the source. While the
format stays unsupported, watch updates the file as the conversation grows.

If the conversation already has a verified transcript, watch never replaces it
with an unverified one. It saves the newer version beside it as
`<uuid>.trajectory.unverified.json`, with the same marking, and updates that file
as the conversation grows. The name does not end in `.trajectory.json`, so a
program that reads every sidecar in the directory does not see the conversation
twice. Read the second file when later steps matter more than verification. Watch
deletes it once `<uuid>.trajectory.json` is verified against the current
conversation. The daemon can serve an older copy with as many steps as the
session. A reply with the same number of steps and less content therefore does
not replace a saved transcript; watch asks again later.
`agy-reader show`, `agy-reader brief` and the MCP server read the second file
where they would otherwise use the older transcript.

For every syncable `~/.gemini/antigravity-cli/conversations/<uuid>.db` or `.pb`,
agy-reader writes `<uuid>.trajectory.json` in the same directory. When both
`<uuid>.db` and `<uuid>.pb` exist, as agy 1.2.17 leaves them for a forked
conversation (the `.pb` from the moment of the fork, the `.db` once the fork
continues), they are one conversation and the `.db` is its source, because it
holds the later, complete history; the `.pb` is not read. The contents
preserve the raw `GetCascadeTrajectory` trajectory object from the Antigravity
daemon. Unknown fields, nested values, and large JSON numbers survive the
fetch/write boundary. Object formatting and key order are not contractual.
Consumers should tolerate unknown step types and use `metadata.createdAt`
for step timestamps.

A session with very large executor metadata is saved without
`executorMetadatas`, and `agyReader.completeness.omittedExecutorMetadata` says
how many records are missing. Consumers then cannot tell why a turn ended early,
or which settings and customizations it ran with. All steps are present. The
`representation` beside that count says whether the missing records were checked:

| `representation` | Missing records |
|---|---|
| `verified-transcript-executors-v1` | each matched agy's when it was checked, and `executors` holds their SHA-256 digests |
| `verified-transcript-v1` | not checked; `executorCheck`, when present, says why a check failed |

A `verified-transcript-v1` copy may also hold `comparedExecutors`, the digests of an
earlier comparison. The reader uses them to save work; they do not describe the
missing records as they are now. See
[Partial responses and verified transcripts](completeness.md#partial-responses-and-verified-transcripts).

## Machine-enforceable JSON schema & contract verification

Consumers should use [schema/trajectory-sidecar.schema.json](../schema/trajectory-sidecar.schema.json)
as the Draft 2020-12 JSON Schema for the sidecar format and the `agyReader`
metadata block. The CLI embeds a byte-identical copy from `internal/contract/`.

Consumers and local CI pipelines can verify that recorded sidecars adhere to the schema before release:

```bash
# Validate one or more sidecars or directory trees:
agy-reader verify-contract ~/.gemini/antigravity-cli/conversations/
agy-reader verify-contract path/to/<uuid>.trajectory.json

# Export the embedded JSON Schema (Draft 2020-12) to stdout:
agy-reader verify-contract --schema > schema.json
```

## Reader metadata contract v1

agy-reader owns one optional top-level namespace that is deliberately separate
from the daemon schema:

```json
"agyReader": {
  "parentCascadeId": "<bare cascade UUID>"
}
```

- The block is omitted for roots and sessions whose immediate parent cannot be
  resolved unambiguously; an empty parent value is never written.
- `parentCascadeId` names only the immediate parent. Deeper trees are recovered
  by following parent pointers, so there is no depth/level field.
- Old sidecars without `agyReader` remain valid. Unknown sibling fields inside
  `agyReader` are preserved when the parent pointer is stamped or updated.
- The stored ID is deliberately bare. A consumer using qualified session IDs
  must add its own source prefix (for agentsview,
  `antigravity-cli:<parentCascadeId>`) and set the relationship to `subagent`
  explicitly.
- The sidecar-shape fingerprint excludes the entire `agyReader` subtree. Format
  audits therefore continue to measure daemon-owned schema only.

Normal one-shot sync and watch use two passes: first fetch/write every eligible
sidecar in the batch, then resolve relationships across the sibling corpus and
stamp unambiguous children atomically. Existing sidecars can be migrated
offline, without a running daemon:

```bash
agy-reader backfill-parent-links
agy-reader backfill-parent-links --root ~/.gemini/antigravity-cli
agy-reader backfill-parent-links --root ~/.gemini/antigravity-cli --root ~/.gemini/antigravity
```

Backfill is idempotent. Missing parent sidecars do not fail the scan; malformed,
stale, or conflicting evidence is reported diagnostically and never guessed or
silently overwritten.

The resolver prefers the daemon's `metadata.parentConversationId` and
`invokeSubagent.results[].conversationId` fields. Older agent-definition paths
and prompt-matched invocation responses are fallbacks. Messages between agents
do not establish ancestry. Cyclic links are diagnosed before new stamps are
written and excluded from the reader's rendered tree.

To repair existing incorrect stamps, first stop writers to the selected store
and back up its sidecars, then run:

```bash
agy-reader backfill-parent-links --repair --root ~/.gemini/antigravity-cli
```

Repair recomputes every parent from the available directional evidence,
replaces stale pointers, and clears unsupported, conflicting, or cyclic ones.
Use the complete conversations directory: a partial copy may omit the evidence
needed to retain a valid link. Daemon-owned payloads and other `agyReader`
fields are preserved. Re-ingest affected sessions in downstream consumers
afterward. Ordinary sync/watch does not replace historical stamps automatically.

Use the [repair and rollback runbook](metadata-repair.md) for the complete
stop → backup → repair → verify → restart workflow. Its Python helper checks
payload preservation, freshness timestamps, and parent cycles. The repair
command itself needs only the reader binary.
