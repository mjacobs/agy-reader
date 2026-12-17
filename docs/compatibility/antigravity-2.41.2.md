# Antigravity desktop 2.41.2 qualification

Antigravity desktop 2.41.2 required no schema or decoder changes beyond the
[agy 1.6.0](agy-1.6.0.md) update. In the December 17, 2026 Linux audit, all 323
historical conversations in the desktop store verified under both the baseline
and candidate readers, and a static SQLite backup of the active 2.41.2 session
exported cleanly offline.

The audit used the running app's `language_server` (`2.41.2` in its startup
log) and live store.

## Audit results

| Check | Baseline reader | Candidate reader |
| --- | --- | --- |
| Fetched and rendered | 324/324 | 324/324 |
| Verified | 323 | 323 |
| Of those, with declared source-only fields | 6 | 6 |
| Not verified | 1 | 1 |

The single unverified entry during the live sweep was the active host
conversation itself, which was running a command mid-sweep (`unsupported
running run_command`). A quiescent SQLite backup of that 2.41.2 session decoded
with no unknown protobuf fields and passed `export-offline`.

## Format and coverage

The SQLite schema fingerprint matched the CLI 1.6.0 and 2.40.1 baseline
(`user_version=1`, 7 tables, 2 indices). All 411 extracted records in the 2.41.2
schema snapshot matched the bundled `language_server`, and all 38 files in the
trajectory, tools, and browser closure compiled back to equivalent definitions.

Compared with 2.40.1 there were 14 wire changes and 1 descriptor-only change,
including `CortexStepCheckpoint.grounding_metadata`,
`ViewFileToolConfig.enable_multimodal_read_file`, `McpServerSpec` marketplace
fields, `ModelOutputRetryConfig.feedback_mode`, `SourceMetadata.skip_restart_auto_resume`,
and `PreToolHookResult` field 1 presence. None were observed in the audited
sessions, so they remain outside the embedded schema and fail closed if
persisted.

## Reproduction

- [2.41.2 schema snapshot](../../artifacts/proto-snapshots/ide-2.41.2-dd2e945eb496/snapshot.json)
  for `language_server` SHA-256
  `dd2e945eb4966f6dd7892f52afd52e14bf4d277ee9846d039da84edb7204cecc`.
- Reader builds are the ones listed in the
  [agy 1.6.0 report](agy-1.6.0.md#reproduction).
