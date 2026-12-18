# Antigravity desktop 2.41.3 qualification

Antigravity desktop 2.41.3 required no schema or decoder changes beyond the
[agy 1.6.0](agy-1.6.0.md) and [Antigravity desktop 2.41.2](antigravity-2.41.2.md)
updates. In the December 17, 2026 Linux audit, all 325 conversations in the
desktop store (324 historical conversations plus one 2.41.3 exercise session)
verified under the baseline reader, and a quiescent SQLite backup of the 2.41.3
session exported cleanly offline.

The audit used the running app's `language_server` (`2.41.3` in its startup
log) and live store.

## Release exercise

A synthetic session ran against the running 2.41.3 server in a private folder
of synthetic fixtures. The agent read a text note, a synthetic PNG image, and a
JSON file, wrote a short summary file, ran a benign `printf` command, and read a
marker file afterwards, finishing in 11 steps (user input, four file reads, one
file write, one command, and four planner responses).

Offline JSON and Markdown exports from a quiescent SQLite backup preserved all
11 steps, the marker, and the command output. Excluding top-level `agyReader`
metadata, the offline JSON matched the daemon's ordinary RPC response on every
daemon-owned field.

## Audit results

| Check | Baseline reader |
| --- | --- |
| Fetched and rendered | 325/325 |
| Verified | 325 |
| Of those, with declared source-only fields | 6 |
| Not verified | 0 |

## Format and coverage

The SQLite schema fingerprint matched the CLI 1.6.0 and 2.41.2 baseline
(`sha256:1ca98426f561fe73223c8620a238405030fdb3014444d970e1300a6009f72f43`,
`user_version=1`, 7 tables, 2 indices). Across the 325 swept desktop sidecars,
the sidecar shape fingerprint was
`sha256:6972444a4d00acd6231e66653a19e39977eaf180b6a6bfe39c23e6a89aa594c7`.

All 411 extracted records in the 2.41.3 schema snapshot matched the bundled
`language_server`, and all 38 files in the trajectory, tools, and browser
closure compiled back to equivalent definitions. Compared with 2.41.2, there
were no protobuf schema differences across either the 38-file closure or all 411
extracted records.

The exercise did not cover built-in browser automation, remote conversations,
automations, plugins, worktree forks, or compaction under 2.41.3.

## Reproduction

- [2.41.3 schema snapshot](../../artifacts/proto-snapshots/ide-2.41.3-cf9214a80d98/snapshot.json)
  for `language_server` SHA-256
  `cf9214a80d989440afbee5e63ee4dc0d8558d22c6ae3fbe5b0281ff3613d73d6`.
- Baseline reader at commit `9d8aa5b55935391c175fb8b4b72bfd23ab42d751`,
  tree `23033fa95f05a1ae556098f46bd049722817de38`,
  SHA-256 `2e2a9d829322170a673adc2fb8fd8a0319972dbe70a426f2718b0e2ba1b2daee`.
