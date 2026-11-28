---
name: agy-release-update
description: Update agy-reader for a new Antigravity CLI release. Drive a paired agy self-analysis, verify native transcripts and schema changes, implement reader fixes, and deliver the qualified release update.
---

# Update agy-reader for a new agy release

Start with the last qualified version in `COMPATIBILITY.md` and its report in
`docs/compatibility/`. The [1.5.18 report](../../docs/compatibility/agy-1.5.18.md)
shows how a child that had already finished produced new data only after
compaction. Use the current changelog to choose this release's exercise.

## Establish the baseline and start the pair

1. Identify the repository, target branch, current upstream, worktree status and
   any existing release issue or PR. Build a baseline reader at the unmodified
   target revision. Keep its binary in private scratch space so later builds
   can run against the same transcript. Record its revision and binary digest.
2. Before changing processes, record which named pairs, CLI processes, reader
   watchers and activation units are running, along with their owners and roots.
   Use process names, PIDs, parentage and service state without printing command
   arguments or environments. Within the requested scope, stop named pairs via
   their supervisor, pause active watcher activation during the audit, and
   gracefully stop remaining identified processes. Recheck for survivors and
   respawns. Preserve the inventory for restoration.
3. Record the installed agy path, version and digest, run `agy update`, and
   resolve and verify the installed executable again. Read the release blocks
   from `agy changelog` back to the recorded baseline. An already-current agy
   still needs auditing when its version exceeds the reader's baseline. If both
   versions already match, check the existing release record and the scope of
   any requested recheck.
4. Make a private scratch directory and put only
   synthetic fixtures and release notes in the exercise workspace. Use a
   dedicated agy store for replay when the version supports one. Verify where
   agy actually writes its conversation before populating a replay store.
   `agy-pair --root` sets the reader root and log location. It does not move
   agy's store. Keep native databases, reports, logs and RPC captures private.
5. Use the launch example below only on a single-user machine or a dedicated
   single-user VM. The pair's default mode puts its temporary credential in
   process arguments. If other accounts can inspect them, move the exercise
   to a single-user environment before launching the pair. From the scratch
   workspace, start the verified binary under a unique session name. On Linux,
   use the helper's authenticated startup to verify that its child owns the
   listener. On macOS, match the pair's reported agy PID and port to a
   listening socket with `lsof -nP -a -p "$agy_pid" -iTCP:"$port" -sTCP:LISTEN`.
   Confirm the serving executable is the verified build on that platform.
   If listener ownership or binary identity cannot be established, report
   the missing provenance and leave the compatibility record in place.
   A separately launched `doctor` can discover a different daemon. Count
   its result as pair evidence only after matching the root and endpoint.

   ```sh
   "$repo/scripts/agy-pair.py" start --session "$pair" --agy "$agy_bin" \
     --reader "$baseline_bin" --root "$store"
   "$repo/scripts/agy-pair.py" status --session "$pair"
   "$baseline_bin" doctor --root "$store"
   ```

## Drive the agy self-analysis

Prepare small, named fixtures and a distinctive marker. Adapt the following
prompt to the release notes, then send it through the pair's interactive agy
session. Ask for actions the installed CLI actually supports.

> Read the current release block in `agy changelog` and the supplied scratch
> fixtures. Identify the changes since the previously qualified release that
> could affect a saved conversation. Exercise [specific release behavior]
> using [named fixtures and ordinary native tools]. Read the marker file
> afterwards so we can check that the conversation continued. Describe which
> tools you actually invoked, what each returned, and which changes you
> could not exercise here. Limit this session to these fixtures and benign
> local actions. Leave security fixes, account changes, remote operations,
> and system configuration outside the exercise.

Use a follow-up turn, a child, or an interactive action such as `/compact`
when the release behavior needs it. Capture distinct conversation IDs and
label multiple states of the same conversation. Verify a completed response
and tool outcomes before using agy's write-up. Pass that report, fixture
expectations and IDs to the Codex audit. Treat its claims as leads until
the native source and reader outputs confirm them.

## Establish what the reader can recover

- Use [agy-proto-snapshot](../agy-proto-snapshot/SKILL.md) on the selected
  release binary. Verify the snapshot against the same binary, check the
  schema round trip, and compare it with the previous qualified snapshot.
  Distinguish declaration changes from fields observed in a transcript.
- Preserve consistent native inputs, including committed SQLite WAL data.
  Use SQLite's backup API or a quiescent, coherent copy. Run the baseline
  and candidate against the same release inputs. Exercise `export-offline`
  in JSON and Markdown, check expected tool results, marker and step counts,
  and compare the daemon-owned fields of offline JSON with the ordinary
  response. Use native strict verification against full and ordinary RPC.
  Keep reader-owned provenance and any declared omissions in the accounting.
- For a mismatch, identify the native field or projection, its descriptor,
  and the corresponding daemon presentation. Add the smallest supported
  decoder, verifier or renderer change and regression test. Confirm that
  altering or removing the affected value in a **test copy** fails the strict
  check. Preserve absent fields and earlier release behavior. If the existing
  build passes and no reader behavior needs changing, a tested compatibility
  record can be the release change.
- Use [agy-format-audit](../agy-format-audit/SKILL.md) and its
  [audit runbook](../../docs/format-audits.md) with the newly built candidate.
  Sweep a private, consistent copy of the CLI conversations with a fresh
  release daemon that can actually reopen that copy. Include the release
  parent and any children. If the generating daemon cached an earlier
  state, use a fresh daemon after the final capture. Verify the serving
  version, root, manifest completion and identities. Distinguish selected,
  fetched and rendered counts from strict verification. Report verified
  conversations with declared source-only fields, transcript-only exports
  with omissions, and unexplained failures separately.
  Compare common historical sessions, their steps and verification outcomes
  with the previous audit; explain exceptions and avoid counting successive
  captures as extra conversations.
- The sweep and format helper each resolve `agy` from their own `PATH`.
  In the sweep process and the shell used for preview and recording, ensure
  `command -v agy` resolves to the verified executable (compare file
  identity or SHA-256). Pin its directory first on `PATH` when necessary.
  In an isolated replay, make the verified binary available as `agy`
  inside that environment as well. Check that the completed manifest's
  `installedAgyVersion`, the preview's version and the verified serving
  release agree before recording. Repeat the executable identity check in
  the recording shell and compare the generated record with the preview.
- Run the format helper first without `--record`. Set `ANTIGRAVITY_CLI_ROOT`
  to the audited CLI store, `AGY_QUALIFY_SESSIONS` to the required IDs, and
  `AGY_SIDECAR_CORPUS` to the fresh sweep corpus. Use `--corpus-swept` only
  for a complete, version-verified sweep. Examine SQLite and JSON shape
  changes and every new verification failure. After qualification, rerun
  with the same inputs plus `--record` from a clean tested revision. This
  generates both copies of `COMPATIBILITY.md`. An incomplete run warrants a
  scoped result and leaves the previous qualified record in place.

## Verify and deliver

Run `make check` with a protobuf-equipped Python, `go test -race -count=1 ./...`,
and the applicable system-Python and proto-printer checks from
[CI](../../.github/workflows/ci.yml). Rebuild with the generated record and
repeat JSON and Markdown export on the final build. Verify its embedded
compatibility version. Publish aggregate counts, digests, the tested decoder
tree ID, observed changes and untested areas in the versioned compatibility
report. Keep private source data, fixture paths, session IDs and raw captures
out of the public diff and PR.

For a requested squash and hosted landing, apply `squash-local-history` to
the unpublished topic range, preserving its tested tree, then use `slam-dunk`
to review and publish one single-parent commit. With one topic commit already
present, proceed directly to the hosted gates. Follow the repository's review
hook policy for commits and rewrites. Flush, wait and settle findings, verify
complete review coverage and source accounting on the final head, and check
`assessment.ready`. Wait for all required PR jobs, verify the landed commit
on the target and check any required post-landing jobs. Clean up only the
integrated topic and its disposable worktree.

At completion or interruption, stop audit-only pairs and confirm what is
running. Restore previously active background activation or services within
the requested end state. Report any intentionally stopped interactive
sessions, verified service state, and the installed reader version if an
installation was requested. A checkout build and hosted merge do not install
a watcher binary.
