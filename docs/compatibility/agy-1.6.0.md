# agy 1.6.0 compatibility

agy 1.6.0 conversations stopped syncing and could not be exported because
executor metadata records two new boolean settings and inline image reads carry
their filename, source URI, and SHA-256 digest. The reader now decodes and
compares all five fields. In an audit of 943 saved CLI conversations, all four
1.6.0 conversations now verify alongside 937 historical sessions.

## What the reader recovers

- **Executor settings.** `CascadeExecutorConfig.background_task_idle_nudge_gate_enabled`
  and `LogArtifactsConfig.hide_model_thinking` are retained in
  `ExecutorMetadata` and compared across the persisted source, both daemon RPC
  responses, and offline JSON export.
- **Image read metadata.** Inline image reads (`image/jpeg`, `image/png`,
  `image/webp`) now accept `Media.display_name` (matching the file's basename),
  `Media.source_uri` (matching `"file://" + path`), and
  `Media.intrinsic_metadata.sha256` (matching the SHA-256 hex digest of
  `inline_data`). PDF, BMP, and MP4 reads still refuse these fields.

## Release exercise

Two sessions ran under agy 1.6.0 in a folder of synthetic fixtures.

The main session was interactive. The agent read the 1.6.0 changelog excerpt,
a text fixture, a synthetic PNG image, and a JSON fixture, wrote a summary file,
ran a background script to completion, and invoked a `research` subagent (which
ran non-interactively by default under 1.6.0). After `/compact` summarized 29
steps, a follow-up turn read the marker file again and ended at 34 steps, with
6 steps in the child. A second headless session (`-p`) read the marker file and
saved 4 steps.

The baseline reader refused the parent, the child, the `-p` session, and one
earlier 1.6.0 session in the store as `unknown persisted protobuf fields`. With
the update, all three exercise conversations exported cleanly to JSON and
Markdown with the marker preserved before and after compaction, and their
offline JSON matched the daemon's ordinary RPC response on every daemon-owned
field.

## Historical conversations

A fresh agy 1.6.0 process served private SQLite backups of the CLI store. The
reader fetched and rendered all 943 conversations. Strict verification passed
for 941, including ten with declared source-only fields. Two older
conversations remained unverified: the 936-step transcript-only conversation
(omitted executor metadata) and one pre-existing session with an unsupported
1.4.3 tool projection.

| Check | Baseline reader | Candidate reader |
| --- | --- | --- |
| Fetched and rendered | 943/943 | 943/943 |
| Verified | 937 | 941 |
| Of those, with declared source-only fields | 10 | 10 |
| Not verified | 6 | 2 |

## Format and coverage

The SQLite schema fingerprint was unchanged (`user_version=1`, 7 tables, 2
indices). The sidecar shape fingerprint changed to
`sha256:ff16af9aabeca3177f61d8bb5c8429553e4edbea5e1c74c8df840baa8169c6ed` over
2,429 path entries, adding `displayName`, `sourceUri`, and
`intrinsicMetadata.sha256` under `steps.[].viewFile.mediaData`.

All 416 extracted records matched the installed binary, and all 37 files in the
trajectory and tools closure compiled back to equivalent definitions. Compared
with 1.5.32 there were 14 wire changes, no JSON-facing changes, and no
descriptor-only changes. `genai.Function.Behavior` and `genai.Function.behavior`
were removed (never in the reader's embedded schema). Unobserved 1.6.0
declarations — including `gemini_coder.Trajectory.active_window`,
`EnterpriseToolConfig` policy flags, `OrgPolicyProvenance`,
`InternalSearchResults`, and `SidecarUIView.tab_key_params` — remain outside
the embedded schema and fail closed if persisted.

The exercise did not test `agy agentview`, `agy server` shared-daemon mode,
`--hub` Web UI, `--remote-agent`, `/btw`, `/theme`, `/swarm`, voice dictation,
custom-agent `rules:`, or `agy acp`.

## Reproduction

- [1.6.0 schema snapshot](../../artifacts/proto-snapshots/agy-1.6.0-46f8a7a8ecf4/snapshot.json)
  for CLI SHA-256 `46f8a7a8ecf450c1beab8af0efc0de1093f910f87eb057f650952a74ded674df`.
- Baseline reader at commit `c7511a96594dc14083d70179fe438e8db33a395c`,
  tree `8cb4868cc5dd6a37e59474b1c33b50acf313ab53`,
  SHA-256 `5228794ad3739b43718ef23dffc1b6570a115fe01b18274186f37cc97b7e1128`.
- Tested candidate reader before recording `COMPATIBILITY.md` at commit
  `6daa621ce6ff9022454a8e9c1f8c0c4e663e1438`,
  tree `1ea6fb011cf97d0c9de003899e6a3478449082d4`,
  SHA-256 `887010ecc6f577ca116ecd2fca3564b3b1ccaa92d2d2f1300c8614f6241f4e75`.
