# agy 1.6.6 compatibility

The updated reader syncs and exports conversations written by agy 1.6.6. The previous
build verified all 1,919 finished non-exercise conversations in the CLI store under agy
1.6.6, but it refused 3 of the 9 interactive conversations made for this check (plus 1
live host session caught mid-flight). The updated build verifies all 9 exercise
conversations and all 1,928 finished conversations in the audited store copy.

## What changed

Three persisted forms from agy 1.6.6 needed reader support:

- **Orchestrator return target.** Interactive Orchestrator sessions save
  `PlanExecuteConfig.return_target` (field 2, message `ReturnTarget`, with
  `planning_model: MODEL_PLACEHOLDER_M535`) inside `executor_metadata` (`cascade_config`
  and `request_override_config`) and `gen_metadata`. In the main exercise session it
  appeared 13 times, identically in full and ordinary responses. The reader adds the
  `planreturn166` schema overlay and rebuilds `schema.pb.gz` from the verified agy 1.6.6
  snapshot. Neither `custom_model_info_override` nor `completion_config_override` was
  observed saved.
- **`swarm_wait` without `since`.** agy 1.6.6 makes `since` optional, saving `{}` (no
  `generic.args`) and `{"mentions_only":true}` (`generic.args={"mentions_only":"true"}`),
  identically in full and ordinary responses. The reader now accepts empty arguments or a
  lone `mentions_only` boolean whose retained call carries the matching JSON boolean
  literal.
- **Early `post_message` rejection.** When a swarm coordinator called `post_message`
  before board tools loaded, agy 1.6.6 saved an `INVALID` step straight from `PENDING`
  with no result, a single `text` argument, and both `shortError` and `fullError` set to
  `unknown tool: "post_message" — check spelling`, identically in full and ordinary
  responses. The reader now accepts that exact form when the retained call repeats the
  nonempty string `text` with unique JSON object keys.

[Completeness](../completeness.md#orchestrator-return-target-and-swarm-calls-in-agy-166)
describes each rule.

The conversation and tool definitions in the
[schema](../../artifacts/proto-snapshots/agy-1.6.6-3684c5b1a287/snapshot.json) (37 files)
have 4 wire changes, 0 JSON changes, and 1 descriptor change since 1.6.5: they add
`PlanExecuteConfig.return_target`, `PlanExecuteConfig.ReturnTarget`,
`TaskOncePermissionEntry`, and `TaskOncePermissionsState`, and mark
`UserSettings` field 58 `deprecated: true`. Across all 420 extracted files
(`all-extracted.protoset`), there are 14 wire changes, 0 JSON changes, and 3 descriptor
changes, including `devtools/cider/shared/proto/stats.proto` moving from `EDITION_2024`
to `EDITION_2026`. `custom_model_info_override` and `completion_config_override` are
declared as members of `ReturnTarget` in `schema.pb.gz` and accepted when their
contents are supported, though neither was observed saved. `TaskOncePermissionEntry` and
`TaskOncePermissionsState` were not observed saved and remain undeclared and refused.

Other exercised 1.6.6 behaviors verified with the previous build unchanged:

- A `search_web` call saved 5 entries in `searchWeb.webDocuments`.
- Symlinked workspace sessions opened through `sym-link -> sym-real` in `accept-edits`
  mode and `auto` mode (including a child `self` subagent write) completed with all
  steps `DONE`.

In the Orchestrator Neon session (refused by the previous build for
`PlanExecuteConfig.return_target`), checkpoint step 23 after standalone `/compact`
(step 22) kept only the initial user request (1 entry in `capturedUserRequests`,
omitting `/compact`), while checkpoint step 35 after `/compact keep marker context`
(step 34) kept all 3 requests, including `"/compact keep marker context"`. Both
checkpoints verified with the updated reader without checkpoint-specific decoder changes.

## Release exercise

Nine interactive conversations (149 steps total) were created in the CLI store across a
real directory and a symlink to a second directory:

- One Orchestrator Neon session (55 steps) ran `agy changelog`, `read_file`,
  `write_file`, `edit_file`, `run_command`, `invoke_subagent` in a Git branch worktree
  (child: 12 steps), standalone `/compact`, a follow-up turn with `send_message`,
  `/compact keep marker context`, two `BypassSandbox` commands (`uname -s`, `id -u`), and
  two outside-workspace `write_file` calls.
- One `/swarm` coordinator (30 steps) and worker `worker-a` (15 steps) hit the early
  `INVALID` `post_message` rejection, called `swarm_wait {}` and
  `swarm_wait {"mentions_only":true}`, then ran `read_board`, `post_message`,
  `swarm status`, and `swarm kill`.
- Separate sessions checked `search_web` citations (5 steps), `/plan` (7 steps), a
  symlinked workspace in `accept-edits` mode (12 steps), and a symlinked workspace in
  `auto` mode (6 steps) with an inherited `self` subagent (7 steps).

The updated reader verified all 9 against the full and ordinary responses (`audit-sweep
--save-full`, 0 not verified). Offline JSON matched every ordinary response (9/9) after
removing only top-level `agyReader` metadata, and Markdown exports exited 0 with the
exercise marker present (9/9). All 204 altered copies of responses across the 9
conversations were refused (`204/204`).

## CLI store

A fresh agy 1.6.6 daemon (`SHA-256 3684c5b1a287ba1e859959dfc8b3e5a395464a5f9e90e18ebcae9c130d75a770`)
reopened a private SQLite backup copy of the CLI store for both sweeps. The baseline ran
on all 1,929 backed-up conversations (1,919 finished non-exercise, 1 live host session,
and 9 exercise). One live host session running this update had a backup command caught
mid-flight (`PENDING` to `RUNNING` with SQLite status `CANCELED`). Offline export with
the candidate build refused it as `unsupported canceled background command projection`,
so it was excluded before the candidate sweep (1,928 conversations remain).

| Result | Previous build | Updated |
| --- | ---: | ---: |
| Verified without source-only fields | 1,914 | 1,917 |
| Verified with declared source-only fields | 10 | 10 |
| Verified, executor metadata checked but not saved | 1 | 1 |
| Not verified | 4 | 0 |
| Total | 1,929 | 1,928 |

The 4 baseline refusals were the 3 exercise conversations (Orchestrator Neon: `unknown
persisted protobuf fields`; swarm coordinator: `unsupported generic wrapper`; swarm
worker: `unsupported swarm tool projection`) and the excluded live host session (`unknown
persisted protobuf fields`). Finished non-exercise conversations refused by the
baseline: 0/1,919.

All 1,928 shared conversations kept their step counts and produced identical ordinary
responses (byte-for-byte SHA-256 match) in both sweeps. All 9 exercise responses in the
full sweep also matched the `--save-full` exercise sweep byte-for-byte.

For reference, the [1.6.5 audit](agy-1.6.5.md) recorded 1,867 conversations (1,856
without source-only fields, 10 with declared source-only fields, 1 with executor metadata
checked but not saved, 0 not verified). The 1.6.5 sidecar corpus was not retained on
disk, so per-conversation comparison against 1.6.5 was not rerun.

## Format and limits

SQLite remained at user version 1 with seven tables, two indices
(`idx_steps_status,idx_steps_step_type`), and the
[same schema fingerprint](../../COMPATIBILITY.md)
(`sha256:1ca98426f561fe73223c8620a238405030fdb3014444d970e1300a6009f72f43`).

The sidecar shape fingerprint over the 1,928 finished conversations is
`sha256:c80681f578dd339a36836dbf9d77e5a540ebe8a2f7ab31c80f9f067683dce092` (2,526
canonical paths, `explicit-version-scoped`), identical between the 1.6.6 baseline and
candidate corpora with zero path differences. It differs from the 1.6.5 recorded
fingerprint (`sha256:8ace3c63e496da93ff6beb0ba680a5f46493ef5e5dd096227eec2bcc0fd55695`,
2,541 paths); unlike 1.6.5's corpus, which included 56 private headless exercise
conversations, this sweep covers the local CLI store plus 9 interactive exercise
conversations. Because the 1.6.5 sidecar corpus was not retained on disk, individual
added or removed paths relative to 1.6.5 cannot be listed.

`audit_format.sh --corpus-swept` ran from a clean checkout of `c9ab68a7` (avoiding
gitignored scratch Go files under `tmp/`), passed unit tests, and qualified 10
conversations natively via the audit-sweep manifest (the 9 exercise conversations plus
the newest conversation in the audited store copy).

The exercise did not cover:

- headless `-p` or `--input-format stream-json` flags;
- interactive Allow/Deny permission prompts (`BypassSandbox` commands and
  outside-workspace writes ran without prompting);
- `TaskOncePermissionEntry`, `TaskOncePermissionsState`, `custom_model_info_override`,
  and `completion_config_override`;
- streamed overlapping or growing citation merging (only a single 5-document web search
  was checked);
- corrupted annotation-file recovery, concurrent automatic title rename races, config
  reload, custom status-line or terminal-title scripts, remote sessions, plugins, ACP,
  `--hub` web UI, or Windows-specific fixes.

Antigravity desktop was still 2.43.1 (`Language server version: 2.43.1`, verified
418/418 byte ranges against `artifacts/proto-snapshots/ide-2.43.1-82c8f6c368d7`), which
its [own report](antigravity-2.43.1.md) covers.

## Reproduction

- agy 1.6.6 Linux executable SHA-256
  `3684c5b1a287ba1e859959dfc8b3e5a395464a5f9e90e18ebcae9c130d75a770`.
- Previous build: commit `44303960ab36ad9da4f18f679c87bd2128a851bb`, reader SHA-256
  `d4e4ec282c2dfc47ac214a48dc8c7617d5f36104f50aef85b24ebf0effb9af98`.
- Updated decoder: commit `761752ea7e9c8b75bd9e5f64cbd6a220666381eb`, tree
  `35a20f5db8ef1278d39f64ac878e1417d260b48e`, reader SHA-256
  `d2127324f199488efa400e53a641ebe91910f4032be801f04ee9bad89266ff14` (used for the
  candidate sweep).
- Recorded audit commit: `c9ab68a7824e995e972130cf5faf935f69afaddf` (identical
  `internal/completeness` and `cmd` trees to `761752ea`; builds on `abcf0b53`, which
  updated `audit_format.sh` and `internal/validation/audit_pipeline_test.go` so
  `--record` recognizes shared CLI server roots, and updates the 16 prior
  `scripts/test_generate_*.py` overlay tests for `planreturn166`).
- Sweep manifests: baseline SHA-256
  `0cedcd60d187be9080a52eec63c6f2043a96429ab055e5c8ced205f5f45dd532`, candidate SHA-256
  `485833aab22d2d51614928f5ddc552ae3a496cbbb550a10fa83cd78d2c512fff`, exercise
  `--save-full` SHA-256
  `89c6c47f13fc5d3383126cd90e6c7ca0d7c78c78e3ece880e5e6160ecdbb9107`.
