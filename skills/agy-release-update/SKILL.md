---
name: agy-release-update
description: Update agy-reader for a new Antigravity CLI or desktop release. Contributors exercise the release, fix the reader and open a pull request. The maintainer also rechecks private history, records compatibility, lands the change, installs the reader and verifies release transcripts live.
---

# Update agy-reader for a new agy release

The work has two parts:

1. **Contributor steps**, in [Updating the reader for a new agy
   release](../../docs/release-updates.md). Anyone can do them. They end with a
   pull request.
2. **Maintainer steps**, in the rest of this file. They need the maintainer's
   private history, review tools and installed reader.

Read the contributor guide in full first, in both cases. Then decide which part
applies. The maintainer is someone who can push to `mjacobs/agy-reader`:

```sh
gh api repos/mjacobs/agy-reader --jq .permissions.push
```

- **`true`:** do both parts by default. Where they differ, this file wins.
  Honor an explicitly narrower request.
- **`false` or `null`:** do the contributor steps only and stop at the
  pull request. Do not stop other processes, record compatibility, or replace an
  installed reader. `wu`, `slam-dunk` and `squash-local-history` are the
  maintainer's own tools, and a contributor does not need them.
- **An error, or no `gh`:** ask the user which part applies.

When a contributor has already opened a pull request for the release, start from
its exercise, fixtures and findings. Read its whole diff, including scripts and
tests, before you build or run it here: this machine holds private conversations
and an agy sign-in. Check its claims again before recording them.

## Establish the baseline and start the pair

Do this in place of [step 1](../../docs/release-updates.md#1-set-up) of the guide.
Start with the last qualified version in `COMPATIBILITY.md` and its report in
`docs/compatibility/`, and use the current changelog to choose this release's
exercise.

1. Identify the repository, target branch, current upstream, worktree status and
   any existing release issue or PR. Build a baseline reader at the unmodified
   target revision. Keep its binary in private scratch space so later builds
   can run against the same transcript. Record its revision and binary digest.
2. Before changing processes, record which named pairs, CLI processes, reader
   watchers and activation units are running, along with their owners and roots.
   Record the local watcher's configured executable, live CLI store and normal
   activation mode so the same installation can be restored after the audit.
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
   dedicated agy store for replay when the version supports one. For a full
   update, create the release conversations in the actual local CLI store.
   Confirm their native sources there and take a private copy for replay.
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

Use the prompt in [step 2](../../docs/release-updates.md#2-exercise-the-release)
of the guide, adapted to the release notes, and send it through the pair's
interactive agy session. The
[1.5.18 report](../../docs/compatibility/agy-1.5.18.md) shows how a child that had
already finished produced new data only after compaction. Ask for actions the
installed CLI actually supports.

Capture distinct conversation IDs and label multiple states of the same
conversation. Verify a completed response and tool outcomes before using agy's
write-up. Pass that report, fixture expectations and IDs to the Codex audit.
Treat its claims as leads until the native source and reader outputs confirm them.

## Recheck the release and the private history

Do these in addition to steps 3 to 6 of the guide.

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

## Save the output behind each claim

The report is reviewed by another model that cannot see the private stores. It
can accept a result it was shown, listed as "not independently checked". A
statement with no saved output leaves the review incomplete, and
`wu review covered` then refuses the change. So save each output when you run
the step, in one private folder outside the repository, and write the report
from those files.

| The report says | Save |
| --- | --- |
| What the exercise did, tool by tool | `python3 scripts/review_evidence.py calls` on the saved ordinary responses of the exercise conversations |
| JSON and Markdown exports kept everything | For each exercise conversation: step count, whether the JSON matched, how the Markdown was checked and its result, and whether the previous build refused it |
| Altered copies were refused | The output of that check, with the number altered and refused |
| Sweep and verification totals | Totals from each `manifest.json`, the comparison with the previous audit, and that manifest's SHA-256 |
| Which daemon served a sweep | The version it reported and the SHA-256 of its executable, noted while it runs |
| What is still refused, and why | For each refusal, by the previous build too: the tool, the kind of call and the reader's reason |
| SQLite and sidecar fingerprints | The full output of the final format audit, including the required conversations, passed through `python3 scripts/review_evidence.py clean` |
| Sidecar paths added or removed | The comparison of the two `shape-fingerprint --paths` listings |
| Something could not be produced | The command tried and the error it gave |
| The desktop app's version and schema | Its startup log line, and `agy_proto_snapshot.py verify --binary` on its server |
| Hashes of builds and programs | The `sha256sum` output |
| An older conversation behaves some way | Its step types, tool calls and result, without its text |

Then check the draft one statement at a time:

- Name the file that shows it, or the committed file or test, in a `claims.md`
  saved with the rest. If there is none, run the check and save it, or take the
  statement out. A list of what was not tested needs no file.
- Say only what the output shows. "The previous build refused every picture" needs
  a run on every saved form of a picture, including older ones. If only the new
  form was tried, name that form.
- A snapshot comparison covers only the conversation and tool definitions. Before
  calling the whole schema unchanged, also compare the two
  `all-extracted.protoset` files.

These files go to another provider's model, so keep them small and free of
private data. Only the synthetic exercise may show prompts and arguments. For
every other conversation, give counts, tool names and reasons, never its text,
ID or path. Read each file before attaching it. Then list them for the review:

```sh
python3 scripts/review_evidence.py manifest "$evidence" &&
  wu review branch --writer <author family> --evidence-manifest "$evidence/manifest.json"
```

The first command refuses files that name this home folder or a conversation ID,
and anything wu would not accept, such as more than 16 files or 5 MB. It cannot
recognize other private text. Automatic reviews never receive these files, so submit this review
yourself, with a wu from December 23, 2026 or later. Read the claims it lists as
not independently checked before landing. If its limitations name a statement, add
the missing output or remove the statement, then review again.

For a later correction to a published report, review its commit alone and attach
only the output behind the statements it changes.

## Verify and deliver

Run `make check` with a protobuf-equipped Python, `go test -race -count=1 ./...`,
and the applicable system-Python and proto-printer checks from
[CI](../../.github/workflows/ci.yml). Rebuild with the generated record and
repeat JSON and Markdown export on the final build. Verify its embedded
compatibility version. Publish aggregate counts, digests, the tested decoder
tree ID, observed changes and untested areas in the versioned compatibility
report, each with [saved output](#save-the-output-behind-each-claim) behind it.
Keep private source data, fixture paths, session IDs and raw captures out of the
public diff and PR.

For a requested squash and hosted landing, apply `squash-local-history` to
the unpublished topic range, preserving its tested tree, then use `slam-dunk`
to review and publish the result, normally one single-parent commit. With one topic commit already
present, proceed directly to the hosted gates. When a release adds two
snapshots (agy and the desktop app), keep each in its own commit and review each
commit separately, as [agy-proto-snapshot](../agy-proto-snapshot/SKILL.md)
describes. Follow the repository's review
hook policy for commits and rewrites. Flush, wait and settle findings, verify
complete review coverage and source accounting on the final head, and check
`assessment.ready`. Wait for all required PR jobs, verify the landed commit
on the target and check any required post-landing jobs. Clean up only the
integrated topic and its disposable worktree.

## Install the landed reader and verify it live

A full release update includes these local steps by default. Proceed after
landing without a separate install prompt. Honor an explicitly narrower request.

1. Build from a clean checkout of the exact landed target commit. Keep a
   private backup of the installed reader before replacing it. Stage the new
   executable beside the recorded watcher binary and atomically replace the
   resolved target, preserving its executable mode and any launcher symlink.
   The supplied user service runs `~/.local/bin/agy-reader`. Check the installed
   file's SHA-256 against the landed build and its revision with `go version -m`.
2. Stop audit pairs and restore the recorded watcher and activation mode.
   On systemd, re-arm a previously active `agy-reader.path` and any
   `agy-reader-store@` triggers. For a configured
   persistent or path-activated watcher, start a fresh service invocation and
   confirm it launched the installed path and acquired the live store's lock
   before starting a verification pair. If both watcher and trigger were
   inactive before the audit, leave them inactive.
3. Use the installed executable and a matching release daemon serving the
   recorded live CLI store. If a temporary verification pair is needed, pass
   the installed reader to `--reader` and verify its endpoint as above. For
   each distinct release conversation, including children, sync its final
   state and qualify the resulting live sidecars without a sweep manifest.

   ```bash
   for id in "${release_ids[@]}"; do
     "$installed_reader" --root "$live_root" --sync "$id" || exit 1
   done
   "$installed_reader" audit-qualify --root "$live_root" "${release_ids[@]}"
   ```

   Compare each parsed live sidecar with its qualified ordinary response for
   that final state. Exclude only the top-level reader-owned `agyReader` metadata.
   Check step counts, exercise markers and every daemon-owned field. Record any
   declared source-only fields. Earlier states of a rewound session stay in
   the replay evidence.
4. For a restored watcher, confirm a successful pass against the live daemon
   in its own logs. Run `"$installed_reader" doctor --root "$live_root"` and
   check the endpoint and embedded compatibility version. Stop temporary
   verification pairs and confirm the final service state. A path trigger
   can wait with its service idle after a successful pass. See the
   [watcher runbook](../../docs/event-driven-startup.md#verify).

On failure or interruption, stop audit-only processes. If the replacement is
in place and a required post-install check failed or remains incomplete,
restore the saved binary. Restore the recorded watcher setup and verify its
recovery with the executable now installed. Report
the landed and installed revisions, release transcripts verified out of those
required, watcher state, intentionally stopped sessions and any failed check
or rollback.
