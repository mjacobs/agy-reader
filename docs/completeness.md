# Supported SQLite completeness profile

Conversation labels such as `conversation-001` are consistent aliases across
these reports, not session IDs. Use actual IDs from your own store when
rerunning commands.

The reader only marks a SQLite sidecar verified when the persisted trajectory,
the full raw RPC, and the ordinary RPC's supported projection agree. This
prevents a reachable daemon with an old in-memory cache from certifying a
partial or same-step stale response.

## Supported representation

Profile `sqlite-v1-format0-agy-1.3.4-5b93565c5f04-planner50-permission2-prompt23-tools143-permission1-tools144-skill1-history2-ide225-options145-compaction146-skill146-finish147-replay147-failedread146-subagents148-media149-tools149-sendmessage149-files1411-media1410-parentmsgs1410-paths1410-denied1412-cwd1412-unrun1412-config150-skill150-frontmatter150-bgcancel150-readlines150-config152-tools153-tools154-tools155-images155-tools156-retained156-legacychoices156-runtime157-planexecute157-tools158-workflow159-schedule1510-policy1510-refs1511-tools1512-killall1512-boardpost157-features1513-config1514-snapshot1515-sandboxhosts159-uniquejson-steps1516-notificationcmd-config1517-acp1516-subagents1518-acptools1518-messages1519-edits1522-ide236-safety1523-scope1524-plans1524-skillpartial238-media1524-canceledcmd1523-invalidsummary1523-canceledread238-mcperror1523-desktopcmd238-conversion1525-checklist1525-rejected1525-approval1525-workflow1526-desktopyakm-savedshapes5rmg1xmt-clisearch1526-relativeread1530-rejected1530-desktop2401-sendrunning1531-skillquoted1530-sources1532-config160-reads161-retained161-config162-edits162-skillunnumbered161-media163-subagentstop163-desktop243-failedread163-headless164-failedinvoke164-rejectedread164-mediawindow164-question164-workbook164-webview164-hookallowed164-prompts164-skillfrontmatter164-running164-unknownboard164-timedprompt164-saved164-refused165-planreturn166-swarm166` supports SQLite
`user_version=1`, the seven known tables and their exact columns, contiguous
zero-based indices, and `step_format=0`. All persisted protobuf fields and enum
values must be known, except the declared source-only fields below.
Decomposed subtrajectories remain unsupported. The decoder checks
redundant step columns against the complete step payload. In particular,
a populated `steps.render_info` must equal `generic.result.step_render_info`,
including empty-message presence. agy 1.5.8 leaves this column and the redundant
`permissions` column NULL: their complete step-payload records remain authoritative.
A populated permissions column must still equal the payload. `gen_metadata.size`
may be the payload byte length or the observed 1.5.8 zero marker; any other value
is refused. Neither omission exempts any protobuf field from decoding or comparison.
Unknown versions, fields, formats, tables, and columns return unknown; they
cannot create or refresh completeness evidence.

The `ide236` suffix retains the desktop browser subagent webview model and
user input client-message ID, and qualifies the presentations observed in
[Antigravity desktop 2.36.0](compatibility/antigravity-2.36.0.md).

The `tools143` suffix qualifies six modern tool payloads observed with agy
1.4.3. `RunCommand` retains outer metadata and task details and presents the
stored result text as command output; `ReadFile` converts one-based ranges to
zero-based `VIEW_FILE` ranges and keeps the stored result text. `FileEdit`
maps CREATE and EDIT results into `CODE_ACTION`, including empty-file diffs.
`InvokeSubagent` preserves the child specifications and results. `ManageTask`
and `Schedule` remain generic, with metadata derived from their payloads.

These are bounded mappings: completed commands, reads, creates and edits;
completed single-task status/list/kill results; a canceled timer; and a
completed subagent invocation without task mode. Other statuses, argument
names, newly populated payload fields, paths requiring URI normalization,
and unsupported outcomes still return unknown. Full persisted/RPC equality
precedes projection, and every presented field must match. The change does
not make a schema fingerprint or equal step counts sufficient evidence.

The combined `tools143-permission1` suffix means the modern 1.4.3 tool
mappings initially refused wrappers with permission grants or
completed interactions. Their presentation has not been qualified by a native
1.4.3 capture; the `ide225` exception below applies to modern reads only.
Older native-Step permission mappings remain separate.

The `tools144` suffix adds mappings observed with agy 1.4.4. Canceled
background `run_command` steps with render-only results become native command
steps with the stored command and empty output. They retain metadata and task
details, require the observed pending/running/canceled history, background
timestamp and 5000 ms wait argument, and do not invent an exit code (the
`bgcancel150` suffix below adds three observed combinations from retained
conversations). Completed
modern `ManageSubagents` list calls with two conversation IDs remain generic;
their result metadata gains the action and comma-joined IDs from the payload.
Modern subagent invocations also accept `Workspace=inherit` when the stored
arguments match the metadata tool call; child specifications and results remain
unchanged. The `skill1` suffix derived modern reads' `isSkillFile` flag from
the exact enabled-skill entry in the step executor's persisted customization
registry. The `skill146` suffix replaces that rule; see below. The
expected flag must match the ordinary RPC along with every other presented
field. Other workspace selectors, actions, ID counts, argument names,
permissions, completed interactions
and unsupported fields remain unknown. These mappings use the existing 1.3.4
descriptor; no schema definition or source-only allowance was added.

The [1.4.4 audit](compatibility/agy-1.4.4.md) records the source/full/default
qualification and the broad corpus checks. Old attestations must be reverified
under the new profile.

The `history2` suffix adds bounded mappings for historical sessions rechecked
with agy 1.4.4: failed `list_resources`, calls rejected for missing
`toolSummary`, a command whose bridge failed while formatting its result,
legacy resultless skill reads, and payload-free `manage_task send_input`.
These rules use persisted arguments, errors, native payloads and, before
`failedread146`, executor registrations. They preserve the full-source comparison and add no descriptor
fields or source-only exceptions. The detailed bounds appear below.

The `options145` suffix adds the three configuration fields qualified with
agy 1.4.5: browser auto-invoke, per-tool output limits, and skipping plugin
logos in file views. Two idle conversations persisted enabled and explicit
false flags, plus absent, zero, negative and positive per-tool limits. Their
SQLite sources, full RPC and ordinary RPC agreed. These fields remain part of
the compared payload; they are not source-only exceptions. This qualifies
serialization and retention, not the options' effects on executing tools.

The per-tool map is checked before protobuf decoding, which otherwise discards
unknown entry fields and repeated keys. Unknown, malformed, wrongly encoded or
duplicate entry members and duplicate map keys are refused, including keys
split across repeated singular enclosing messages. Missing key/value members
keep protobuf defaults. The separate new `BASH` enum remains unsupported.
See the [qualification report](compatibility/agy-1.4.5-options.md).

The `compaction146` suffix preserves captured checkpoint requests and their
attachments, checkpoint context/media settings, and the customization-kind
map carried by native agy 1.4.6 conversations. Four native conversations with
five manual checkpoints passed source/full/default comparison, offline export,
sync, and saved-attestation checks. The customization map receives the same
strict wire checks as the per-tool map. No projection or source-only allowance
was added. Old attestations require reverification under this profile. See the
[feature qualification and its limits](compatibility/agy-1.4.6-compaction.md);
the separate whole-release 1.4.6 audit failed on one skill-file marker case,
which the `skill146` suffix resolves.

The `skill146` suffix sets a modern read's `isSkillFile` flag from its stored
path alone: the flag is set when the path, with backslashes read as slashes,
ends in `/SKILL.md` or is exactly `SKILL.md`. Case matters, so `skill.md` and
`SKILL.MD` stay unmarked. The executor's skill registry, the filesystem and the
file content play no part. This is what agy 1.4.6 does when it rebuilds a
stored `ReadFile` result as a `VIEW_FILE` step for the ordinary RPC; the
installed 1.4.6 binary's `rehydrateReadFile` calls a path-only `isSkillFile`
check and stores its answer unconditionally. The earlier registry rule
predicted no marker for a read of an unregistered plugin `SKILL.md`, while
agy marked it (agy-reader#xpeh). Across the 405-conversation 1.4.6 corpus,
the path rule agrees with all 76 presented modern reads (6 marked, 70
unmarked); the registry rule disagreed on one. Every preserved native capture
from 1.4.4 and 1.4.6 still verifies. Legacy native `VIEW_FILE` steps keep their
stored flag. Failed legacy reads kept the `history2` registry rule until the
`failedread146` suffix below.
Old attestations require reverification under this profile.

The `failedread146` suffix applies the same path rule to the `isSkillFile` flag
of a failed legacy `view_file` that agy presents as a `VIEW_FILE` step (the
resultless rule below). agy 1.4.6 builds that step in `viewFileFromArgs`, which
calls the same path-only `isSkillFile` check as `rehydrateReadFile` and stores
its answer unconditionally; a static read of the installed 1.4.6 binary found
these two functions to be its only callers (agy-reader#xpeh verdict). The
`history2` rule instead marked such a read only from an enabled skill
registration, so it predicted no marker for an unregistered `SKILL.md` and a
marker for a registered file with another name, where agy does the opposite
(agy-reader#2f8f). No preserved conversation separates the two rules: the 44
failed reads in the 1.4.6 corpus are one registered `SKILL.md`, marked
(`conversation-098` step 62), and 43 other files, unmarked. Every preserved
native capture still verifies. Old attestations require reverification under
this profile.

## Current rules by tool and step type

This index summarizes the active projection, comparison, and source-only rules under the current profile. Full bounds and native captures remain in the chronological sections below.

| Tool / step category | Active profile suffixes | Rule summary |
| --- | --- | --- |
| `read_file` / `view_file` | `permission2`, `tools143`, `history2`, `ide225`, `options145`, `skill146`, `failedread146`, `replay147`, `tools149`, `paths1410`, `denied1412`, `frontmatter150`, `readlines150`, `tools153`, `tools154`, `images155`, `tools156`, `runtime157`, `tools158`, `canceledread238`, `relativeread1530`, `media163`, `failedread163` | Modern `ReadFile` projects to `VIEW_FILE` (1-based to 0-based lines, verbatim `file://` clean UTF-8 path without backslashes/control chars, canonical `ByteOffset`, empty/timestamped reads, inline images including PNG-to-JPEG downscale, timestamps, and `media1524` image `intrinsic_metadata`). `is_skill_file` uses path alone (`/SKILL.md` or `SKILL.md`). Frontmatter (`name`/`description` plain, quoted, folded, literal, or timestamped) is source-derived. Completed reads keep paired `permissions`/`completed_interactions` (`ide225`). Failed (`ERROR`), hook-denied, inverted-range, hook-decode-error, and canceled `read_file` (hook-free or one `auto_approve` hook under `canceledread238`) project to argument-built `VIEW_FILE`. A resultless legacy `view_file` with `ERROR` and a recorded `BUILTIN` source projects to an argument-built `VIEW_FILE` when its arguments and wrapper meet the bounds below. Under `failedread146`, it uses the same path-only `is_skill_file` rule as modern reads. `INVALID` missing-`toolSummary` legacy `view_file` stays generic. Legacy native `VIEW_FILE` keeps its stored skill flag and requires matching wrapper permissions (`permission2`). A call rejected for a media option the tool lacks stays generic (`rejectedread164`). A media window that starts after its own end, or a failed workbook selection, is a failed view (`mediawindow164`). A call that a hook, its path or the user stopped before it ran, and a path given as a file address, have their own rules (`refused165`). |
| `write_file` / `edit_file` | `tools143`, `ide225`, `subagents148`, `paths1410`, `files1411`, `tools154`, `retained156`, `runtime157`, `acp1516` | Modern `FileEdit` (`CREATE`, `EDIT`, `OVERWRITE`) projects to `CODE_ACTION` with verbatim `file://` path, keeping empty-file diffs, `diff_stats`, `is_artifact_file`, `artifact_metadata` (`RequestFeedback=false`, paired on creates/overwrites/edits), explicit `Append=false` on creates (`retained156`), and `Append=true` on overwrites (`runtime157`). `edit_file` keeps strict-mode paired `permissions`/`completed_interactions` (`runtime157`). T3 Code ACP edits, creates, overwrites and failed edits keep `TYPE_DEFAULT_GRANT` `write_file(/)` approvals (`acp1516`). Resultless `ERROR`/`INVALID` `write_to_file` stays generic; failed `write_file` (without `Overwrite`) and failed `edit_file` (`ERROR`, render-only result) project to `CODE_ACTION` with error. So do calls stopped before they ran (`refused165`). |
| `run_command` | `permission2`, `tools143`, `tools144`, `history2`, `replay147`, `files1411`, `denied1412`, `cwd1412`, `unrun1412`, `bgcancel150`, `tools153`, `tools154`, `tools156`, `retained156`, `runtime157`, `acp1516`, `canceledcmd1523`, `invalidsummary1523`, `desktopcmd238`, `rejected1525`, `approval1525`, `sources1532` | Completed and canceled `RunCommand` payloads project to `RUN_COMMAND` (matching `uint64` `WaitMsBeforeAsync`, foreground/background `BypassSandbox` with positive `NotificationTimeoutSeconds`, 5000 ms `BypassSandbox` `IsDaemon=true` calls under `canceledcmd1523`, canceled `exitCode=-1` payloads with optional `BypassSandbox`/`IsDaemon`/`taskDetails`, desktop `PERMISSION_SCOPE_ONCE` and 1000 ms auto-approved background commands under `desktopcmd238`, and sandboxed agy 1.5.25 commands approved "always allow in this conversation" under `approval1525`). T3 Code ACP commands with `toolSummary` and a `TYPE_DEFAULT_FALLBACK` approval, completed or canceled in the background, also project (`acp1516`). Running wrappers (`RUNNING`) stay generic (`files1411`). Resultless canceled background/blocking commands, hook-denied, user-rule-denied, and prompted-rejected calls project to `RUN_COMMAND` with empty output and no exit code. `INVALID` missing-`toolSummary` (6-arg legacy or 2-arg modern `invalidsummary1523`) and `Cwd`-rejected (`cwd1412`) wrappers stay generic; bridge-template formatting failures present the native `DONE` payload as `ERROR`; legacy native `RUN_COMMAND` requires matching wrapper permissions (`permission2`). Current commands stopped by a hook or at their prompt follow `refused165`. |
| `invoke_subagent` / `manage_subagents` / `define_subagent` | `tools143`, `tools144`, `history2`, `subagents148`, `tools149`, `config150`, `config152`, `tools153`, `tools155`, `tools158`, `subagentstop163` | `invoke_subagent` (`InvokeSubagent`) projects to `INVOKE_SUBAGENT` for `inherit`, `share`, and `branch` workspaces, preserving `SubagentSpec.model_option` (`tools153`) and child results. `manage_subagents` stays generic: empty/one-/two-child `list`/`kill` payloads populate `action` and comma-joined IDs/step indices, and payload-free `DONE` keeps `killed_conversation_ids`. A failed `invoke_subagent` shows the proposed subagent, if any, with its error (`failedinvoke164`). A failed `kill` that names a conversation which is not a running subagent has only its error (`subagentstop163`). `define_subagent` stays generic: payload-free `DONE` (`history2`) and `DefineSubagent` payloads (`tools158`, deriving lowercase `definition` arg and `name` metadata while retaining `description` and `agent_config`). |
| `manage_task` / `schedule` | `tools143`, `history2`, `denied1412`, `tools155`, `retained156`, `runtime157` | Both stay generic (`GENERIC` wrapper). `manage_task` admits `ManageTask` payloads (`tools143`), empty native task lists (`tools155`), payload-free `DONE`/`ERROR` with bounded metadata, `DONE` `send_input` (`history2`) and payloaded `send_input` (`runtime157`), hook-denied `ERROR`, and late `kill` (`DONE` task error, `denied1412`). `schedule` admits `Schedule` payloads (canceled timer `tools143`, canceled `DONE` cron with `mode`/`outcome`/`iterations` `retained156`), canceled in-flight daemon cron on reload (`runtime157`), and payload-free `DONE`/`ERROR` (`history2`). |
| `swarm` / `read_board` / `post_message` / `swarm_wait` | `tools155`, `tools156`, `runtime157`, `swarm166` | All stay generic (`GENERIC` wrapper) with bounded argument sets and preserved text, output URI, and render info. `swarm` admits `status`, `models` (and `all=true` via `runtime157`), `title`, `kill`, `model`, and `add` (`inherit`/`share`/`branch`, positive `n` or nonempty `tasks`, `fork`); failed mid-turn `model`/`add` errors and canceled `coordinator` branch forks have bounded rules (`tools156`). One `read_board` refused as an unknown tool (`unknownboard164`) and one `post_message` refused as an unknown tool (`swarm166`) are also accepted. `read_board` admits empty args, `status=true`, `since`/`limit` combinations, and single/list `seqs`; `post_message` requires nonempty `text`; `swarm_wait` admits empty args, boolean `mentions_only` alone (`swarm166`), `since`, and `since` with `mentions_only`. |
| `call_mcp_tool` | `tools158`, `mcperror1523` | Completed and failed (`ERROR` under `mcperror1523`, matching plain error to `result_string`) `call_mcp_tool` with `McpTool` payload (`server_name`, `tool_call`, `result_string`) projects to native `MCP_TOOL`; matching `call_id` and JSON arguments are required, with optional `TYPE_EFFECTIVE_GRANT` paired `permissions`/`completed_interactions` on completed steps. User-configured deny-rule `ERROR` stays generic with its exact resource error (`tools158`); historical embedded `gemini_coder.Step` outer-error pass-through remains supported. |
| `mcp_<server>_<tool>` (T3 Code ACP) | `acp1516` | Stays generic. Payload-free `DONE` (timestamped result) and `ERROR` (repeated error, render-only result) calls with `toolSummary` keep a `TYPE_DEFAULT_FALLBACK` approval whose `<server>/<tool>` target rebuilds the tool name. |
| `enter_plan_mode` / `exit_plan_mode` / `run_workflow` | `workflow159`, `workflow1526` | All stay generic (`GENERIC` wrapper). Completed `enter_plan_mode` (`reason`) and `exit_plan_mode` (`plan`) require `DONE` and the body `Plan mode is on.` / `Plan mode is off.`, after `Created At` and `Completed At` lines or, from agy 1.5.24 (`plans1524`), alone. `run_workflow` requires `Description`, either `Script` or verbatim `ScriptPath`, optional verbatim `Cwd`, JSON-object `Args`, or `WaitMsBeforeAsync=10000`, and either `DONE` timestamped completion output, `DONE` background completion output from agy 1.5.26 (`workflow1526`: a `Duration: <d>` line and `task_details` with only a `<conversation UUID>/task-<n>` ID, a clean `file://` log path ending in `brain/<conversation>/.system_generated/tasks/task-<n>.log` for that ID, the `Description` as description and title, and the background time), or `ERROR` matching `workflow execution failed (line N): ...` with `step_render_info`. Child `ToolSourceMetadata.title` (field 4) is preserved. |
| `send_message` | `history2`, `sendmessage149`, `mcperror1523` | Stays generic (`GENERIC` wrapper). Completed `SendMessage` payload calls require nonempty matching `Recipient`/`Message` (no `Priority`) and add `recipient`/`recipient_name` metadata (`sendmessage149`). `ERROR` missing-recipient failures (`mcperror1523`) and `INVALID` `Priority: high` additional-property rejections (`sendmessage149`) stay generic unchanged. Historical payload-free `DONE` calls keep `Message`/`Priority`/`Recipient` bounds (`history2`). |
| Checkpoints & media | `compaction146`, `replay147`, `media149`, `media1410`, `parentmsgs1410`, `images155`, `media1524`, `sources1532`, `media163` | Native `CortexStepCheckpoint` retains `captured_user_requests` (text + `Media`, `compaction146`), `captured_parent_messages` (`parentmsgs1410`), and `CheckpointConfig` settings (`context_window`, `max_user_request_media_tokens`). `CortexStepPlannerResponse.media` and `GenericStepResult.result_value` are declared (`media149`); populated `result_value` still fails closed. Image `read_file` accepts inline JPEG/PNG/WebP (`replay147`), downscaled `image/png` stored as `image/jpeg` (`media1410`), two-timestamp headers (`images155`), and `Media.intrinsic_metadata` size and dimensions (`media1524`). Attached files keep `Media.source_uri` (`sources1532`). Files that `read_file` saves by reference keep that reference, their page or time window and layers (`media163`). |
| Declared source-only fields | `planner50`, `prompt23`, `legacychoices156` | Three bounded historical allowances dropped by daemon RPC: (1) `CascadePlannerConfig` field 50 (`ContextEngineConfig`, empty or varint fields 2/4=0) at `generator_metadata[].planner_config` and `executor_metadatas[].cascade_config.planner_config` (`planner50`); (2) `ChatMessagePrompt` field 23 (`google.protobuf.Struct` shape matching a `GREP_SEARCH` step) on `CortexStepGeneratorMetadata.chat_model.message_prompts[]` (`prompt23`); (3) retired `SubagentModelOption` fields 1 (`name`) and 2 (`model`) in `invoke_subagent.model_options.options[]` when omitted by RPC (`legacychoices156`). All three remain hashed in `sourceDigest` and recorded under `sourceOnly` / `sourceOnlyFields`. |

### Verify the schema overlay chain

`make maintenance-test` runs the overlay verifier against the checked-in
`internal/completeness/schema.pb.gz`. The verifier strips the overlays back to
the pinned 1.3.4 base, rebuilds every overlay, and checks each step's raw hash,
gzip length, and gzip hash. It checks that the final gzip matches the
checked-in file byte for byte before writing any output.

Use a Python environment with protobuf and a compatible zlib. The pinned gzip
streams are reproducible with upstream zlib 1.3.1 and 1.3.2. Python builds
linked to other compressors, including Fedora's zlib-ng, can produce different
compressed bytes and will fail the exact check. The individual generators'
decompressed descriptor checks still work across compressors.

For example, use a fresh virtual environment with Python 3.12 linked to
upstream zlib:

```sh
uv venv --python 3.12 /tmp/agy-proto-venv
uv pip install --python /tmp/agy-proto-venv/bin/python protobuf==7.36.2 grpcio-tools==1.84.0
make maintenance-test PYTHON=/tmp/agy-proto-venv/bin/python
```

### agy 1.4.9 messages and tool results

The `tools149` suffix lets the reader export and verify the failed image reads
and empty subagent lists observed with agy 1.4.9:

- A modern `read_file` with `ERROR` status may carry any nonempty error text when
  `short_error` and `full_error` are equal. Both remain in the compared and
  presented step. The result must contain only rendering information, and
  `Path` must be an ordinary absolute path that does not name `SKILL.md`. The stored
  arguments must match the retained tool call. Line-range arguments,
  permission-bearing wrappers, unequal error texts and other result fields
  remain unsupported. This extends the existing missing-file mapping to the
  corrupt-image diagnostic without dropping either error field.
- A completed `manage_subagents` list with no conversation IDs and no subagent
  states gains only `action: list` in its result metadata. It does not invent
  empty ID or step-index metadata. The existing two-ID lists and qualified
  single-child list/kill mappings keep their earlier bounds; arbitrary counts
  and states are still unsupported.

The `media149` suffix registers `CortexStepPlannerResponse.media` and
`GenericStepResult.result_value`. Native planner media is retained through
source/full/default comparison and offline JSON export. Knowing the wire
declaration does not qualify a new tool presentation: generic results with a
populated `result_value` still fail closed because no presentation mapping has
been established. Unknown nested fields and the unqualified
`Media.encoded_preprocessed_input` field remain unsupported. Neither suffix
adds a source-only exception; previous attestations require reverification.

Markdown now lists media on user requests and planner responses, using the
same metadata and stored-reference rendering as captured checkpoint requests.
Inline data and thumbnails are summarized by size. User media was already
declared before 1.4.9, and raw sidecars already retained it; this change makes
those attachments visible in the transcript.

### Native SendMessage results in agy 1.4.9

The `sendmessage149` suffix qualifies completed native `SendMessage` results.
The daemon keeps the generic step and adds `recipient` and `recipient_name`
result metadata from the payload. The reader preserves the message, recipient,
recipient name, output reference, render information and tool arguments during
verification and offline export. No schema change or source-only exception is
needed; existing attestations require reverification.

Both `Recipient` and `Message` must be nonempty and match the payload and
retained tool call. The recipient name must be present. Calls with unqualified
arguments, statuses, existing result metadata, media or structured results
remain unsupported. In particular, agy 1.4.9 rejects the `Priority` argument;
the completed-call mapping does not admit it. The captured result-free
`INVALID` call with `Priority: high` is preserved unchanged when all three
arguments match the tool call and both error fields contain exactly the
observed additional-property rejection. Other invalid shapes fail closed.
Older payload-free calls keep their existing
pass-through rule, including their separately qualified priority argument.

### File tools and running commands in agy 1.4.11

The `files1411` suffix adds six presentations from native agy 1.4.11
sessions. Each was checked against its stored source and both RPC responses
from the daemon that owned the conversation:

| Shape | Daemon presentation | Native evidence |
| --- | --- | --- |
| `write_file` over an existing file: payload `FileEdit` kind `OVERWRITE` | `CODE_ACTION` creating the file with `overwrite: true`; the edit result keeps the diff and does not mark the file as created | 24 calls in one session |
| `write_file` refused before writing (the file existed and `Overwrite` was absent) | `CODE_ACTION` creating the file from `Path`, with the error and no action result | 1 call |
| `edit_file` that failed, for example because the target text was not found | `CODE_ACTION` edit command for `Path`, with the error (added in `72ae24a`) | 1 call |
| Brain scratch file created without an `Overwrite` argument | Unchanged artifact mapping that keeps `is_artifact_file` (added in `72ae24a`) | 1 call |
| `run_command` still running, before and after it moved to the background | The generic wrapper, unchanged, with or without task details | 2 mid-run captures |
| Completed `run_command` whose call passed `IsDaemon: false` | The existing `RUN_COMMAND` mapping; `is_daemon` stays unset | 1 call |

Overwrites must set `Overwrite` to `true`, repeat every argument in the
retained tool call, name the payload path, and carry no artifact flag or
metadata. The historical `CREATE` kind with `Overwrite: true` keeps its own
presentation, which has no overwrite flag and marks the file as created. The
`OVERWRITE` enum value predates 1.4.11, so these sessions show that 1.4.11
emits it, not which release started.

Both failed-file mappings require an `ERROR` status, a result holding only
render information, equal and nonempty short and full errors, a plain
absolute path, and a retained call that repeats every argument. A failed
`write_file` with `Overwrite` was not observed and stays unsupported.

The running-command rule adds nothing to the presentation, so the full
comparison covers every byte of the step. It admits only the observed
`CommandLine`, `IsDaemon` and `WaitMsBeforeAsync` arguments, a single allowing
pre-tool hook result, and no error. A conversation captured while a command
runs therefore syncs with the steps so far and syncs again once the step
completes. If agy writes between the three reads, comparison fails and the
watcher retries. `IsDaemon` is admitted only as `false`, repeated as the same
JSON literal in the retained call; `true` stays unsupported.

No schema declaration or source-only exception changes. Earlier attestations
require reverification under the new profile.

### Background commands ended with `manage_task` (agy 1.4.12)

No profile change. A native agy 1.4.12 session in a throwaway `HOME` ran a
`grep` with `WaitMsBeforeAsync` 5000, which agy moved to the background. The
agent then ended it with `manage_task` `kill`. Checked against the stored
source and both RPC responses from a daemon that had not loaded the
conversation, the sequence verifies under the existing profile, and offline
JSON export succeeds. The full and default responses are preserved, scrubbed,
in `internal/completeness/testdata/taskkill1412/` (signatures, prompt text and
command output became length-tagged placeholders; the sandbox path and session
ID were replaced; the SQLite source is not kept).

| Step | Stored form | Rule that admits it |
| --- | --- | --- |
| `run_command`, status `CANCELED`, with task details | render-only result | `tools144` canceled background command |
| `manage_task` `kill`, status `DONE` | `ManageTask` payload with one task ID | `tools143` payload mapping |

The `task_notification` system message (hidden render information and an agent
message) appeared in earlier native sessions of the same shape and verified
there, but not in the preserved capture: nine later runs produced none. Its
test fixture is therefore synthetic and is labelled so; it is presented
unchanged, so any difference is a mismatch.

The same command with a wait of 3000 ms stays unsupported: `tools144` accepted
only 5000 ms, and `bgcancel150` adds only the observed 10000 ms. A `kill` that arrives after the command has already
finished was refused as `unsupported generic result` until the `denied1412`
suffix (next section).
The refusal reported in `agy-reader#z0wh` (`unsupported 1.4.3 tool projection`)
did not reproduce. Tests: `projection_taskkill_test.go`; each guard has its own
refusal test (removing the 5000 ms pin, the command argument allow-list or the
`manage_task` allow-list fails exactly one case).

### Rejected reviews and plan-mode calls (agy 1.5.30)

The `rejected1530` profile checks three resultless calls from the CLI. Each
keeps the original tool arguments, status history and matching short and
full errors. The reader checks each rejection independently of later retries.

- A rejected `finish` stays generic. The captured review calls have one or
  two findings, each missing `end_line`. The error must name each missing
  property in order. The step goes from pending to invalid without a hook.
- A denied `exit_plan_mode` stays generic. The single hook denial must
  explain the error, and the retained call must repeat the nonempty plan.
- An `edit_file` blocked by plan mode records an allow followed by a denial
  with the plan-mode error. The ordinary response shows a failed
  `CODE_ACTION` for the requested file. The retained call preserves the
  ordered edits. Both denied calls go from pending to running to error.

### Hook-denied `read_file` and `manage_task`, and a late kill (agy 1.4.12)

`refused165` later widened both rules in this section to more tools, paths and
arguments. See [Calls stopped before they ran](#calls-stopped-before-they-ran-and-file-addresses-in-agy-165).

With `relativeread1530`, the reader can verify a built-in `read_file` that
agy rejected because the model supplied just a filename. The only argument
must be a string `Path` repeated in the retained call. It must be a plain
filename without a directory, other than `.`, `..` or `SKILL.md`. The step
must move from pending to running to error, without a hook result. Both
error messages must name that file and say the path must be absolute.
The ordinary response presents `notes.txt` as a failed `VIEW_FILE` with URI
`file:///notes.txt`. That URI does not mean agy opened a file at the root.

The `denied1412` suffix accepts three failed calls that agy 1.4.12 stores as a
`GENERIC` wrapper with status `ERROR`, an outer error and no result
(agy-reader#gs51). Each was captured natively with `agy -p` in a throwaway
`HOME` and checked against the stored source and both RPC responses from an
idle daemon in that `HOME` that had not loaded it. Before this suffix the
reader refused each conversation as `unsupported generic result`, for sync and
for offline export.

| Call | How it was produced | Daemon presentation | Native evidence |
| --- | --- | --- | --- |
| `read_file` denied by a `PreToolUse` hook | Workspace hook denying only `read_file` | `VIEW_FILE` built from the arguments: status, metadata and error kept, `file://` plus `Path`, one-based `StartLine`/`EndLine` as zero-based `start_line`/`end_line` | 2 calls (lines 1-1 and 2-3) |
| `manage_task` denied by a `PreToolUse` hook | Workspace hook denying only `manage_task`; `Action` `list` | The wrapper, unchanged | 1 call |
| `manage_task` `kill` after the task finished | No hook; a backgrounded `run_command` finished before the kill | The wrapper, unchanged | 1 call |

All three keep equal, nonempty short and full error text and nothing else in
the outer error, and record exactly one pre-tool hook result. A hook denial is
the rule `agy-reader#azya` qualified for `run_command`: one `deny` result
holding only a decision and a reason, and a short error of
`tool call denied by pre-tool hook: ` followed by that reason. The three tools
now share that check; how the step is presented stays per tool. The late kill
records one `allow` result with no reason (agy writes it with no hook
configured) and the error `cannot kill task "<TaskId>": task is not running
(status: DONE)`, with the task ID quoted as Go `%q`.

Bounds. The denied read requires the built-in tool source, exactly the
arguments `Path`, `StartLine` and `EndLine` repeated by the retained call,
`1 <= StartLine <= EndLine`, and a path that `plainAbsolutePath` accepts and
that is not a `SKILL.md`; a read without lines, of a skill file or of a path
with other characters was not observed. A failed `manage_task` admits only
`Action` and, with it, `TaskId`, repeated by the retained call. The late kill
requires `Action` `kill`, a task ID and the exact error, with `DONE` as the
only task status in it. Another hook result, a second one, another status,
another error, task details, permission records or any other wrapper field
stay unsupported.

The late kill is the same stored and presented shape as the denied
`manage_task`, a resultless failed wrapper shown unchanged; only the hook
result and the error differ, so one rule covers both causes. The rest of that
conversation (two backgrounded commands that completed with task details, and
their `task_notification` system messages) already verified.

The full and default responses are preserved, scrubbed, in
`internal/completeness/testdata/hookdenied1412/` (`readfile`, `readlines`,
`managetask`) and `internal/completeness/testdata/latekill1412/`: signatures and
long texts became length-tagged placeholders and the sandbox directory became
`/fixture-home`; the SQLite sources are not kept. Tests:
`projection_denied1412_test.go`. No schema declaration or source-only exception
changes. Earlier attestations require reverification under the new profile.

### `run_command` rejected for its `Cwd` argument (agy 1.4.12)

agy 1.4.12 no longer accepts a `Cwd` argument on `run_command`. When a model
passes one, agy rejects the call before any hook or the tool runs and stores a
`GENERIC` wrapper with status `INVALID`, no result and the error
`invalid arguments:\n- additional properties 'Cwd' not allowed` (where `\n` is
a newline) (agy-reader#qw3t). Before the `cwd1412` suffix the reader refused
such a conversation as `unsupported invalid generic wrapper`, for sync and for
offline export, because the only `INVALID` `run_command` it knew was the
missing-`toolSummary` rejection below.

Two native captures, each made with `agy -p` in a throwaway `HOME` and a
prompt that asked for a `Cwd` argument, stored the same shape: one during
agy-reader#gs51 (kept privately) and one preserved as a fixture. Checked against
the stored source and both RPC responses from an idle daemon in that `HOME`
that had not loaded it, the daemon presents the wrapper unchanged, so the
pass-through comparison covers every byte of it.

The rule requires exactly that error as short and full text and nothing else
in the outer error, the history `PENDING, INVALID`, the built-in tool source,
no pre-tool hook result, no other wrapper field, and exactly the arguments
`CommandLine`, `Cwd`, `WaitMsBeforeAsync` and `toolSummary`, repeated by the
retained call. Another or an additional rejected property, another argument,
status, history, tool source or hook result stays unsupported.

This is its own rule, beside the missing-`toolSummary` rejection and the
rejected `send_message` `Priority` (`sendmessage149`), which are presented
unchanged too. It is not one of the `denied1412` failures: those have status
`ERROR` and a hook result, and a denied `run_command` is presented as a
`RUN_COMMAND` step built from its arguments.

The full and default responses are preserved, scrubbed, in
`internal/completeness/testdata/invalidcwd1412/` (signatures and long texts
became length-tagged placeholders and the sandbox directory became
`/fixture-home`; the SQLite source is not kept). Tests:
`projection_invalidcwd1412_test.go`. No schema declaration or source-only
exception changes. Earlier attestations require reverification under the new
profile.

### `run_command` without `Cwd`, canceled or denied before it ran (agy 1.4.12)

Because agy 1.4.12 rejects `Cwd` (previous section), its `run_command` calls
carry exactly `CommandLine`, `WaitMsBeforeAsync` and `toolSummary`. Two kinds
of call that never ran are stored as before, apart from the missing `Cwd`
(agy-reader#m2ng):

| Call | How it was produced | Stored form |
| --- | --- | --- |
| Canceled at the permission prompt | `agy -p`; the model retried a call rejected for `Cwd` without it, and headless agy, which cannot ask for the `command` permission, canceled the retry | status `CANCELED`, one `allow` hook result, history ending `WAITING, RUNNING, CANCELED`, no error |
| Denied by a `PreToolUse` hook | `agy -p`; a workspace hook denied `run_command` | status `ERROR`, one `deny` hook result, the denial as the error |

The ordinary response presents both as the `RUN_COMMAND` step built for any
command that never ran, with the `cwd` field unset. Before the `unrun1412`
suffix the reader required `Cwd` for that step and refused such a
conversation as `unsupported generic arguments`, for sync and for offline
export. The canceled retry is the step that kept the agy-reader#gs51 capture
(5208bd26) from exporting after the `cwd1412` rule.

There is one rule for that step, shared by the canceled, hook-denied and
rejected calls: the call must carry `CommandLine` and `WaitMsBeforeAsync`,
the retained tool call must repeat its arguments, and either it carries
`Cwd`, presented as the working directory, or its arguments are exactly the
1.4.12 set above. Without `Cwd`, `toolAction`, a flag such as `BypassSandbox`
or `IsDaemon`, another argument, or a missing `toolSummary` fails. Each kind
of call keeps its own status, error, hook-result and history checks. A
rejected permission request (agy-reader#xyfe) was captured only on agy 1.3.1,
and without `Cwd` it stays unsupported.

Each case was captured natively in a throwaway `HOME` on the first attempt and
checked against the stored source and both RPC responses from an idle daemon
in that `HOME` that had not loaded it. The full and default responses are
preserved, scrubbed, in `internal/completeness/testdata/canceledretry1412/`
and `internal/completeness/testdata/hookdenied1412/runcommand/` (signatures
and long texts became length-tagged placeholders and the sandbox directory
became `/fixture-home`; the SQLite sources are not kept). Tests:
`projection_unrun1412_test.go`. No schema declaration or source-only exception
changes. Earlier attestations require reverification under the new profile.

### Retained conversations rechecked with agy 1.5.0

The agy 1.5.0 audit fetched and rendered all 499 retained conversations but
could not verify nine of them (agy-reader#t5zw). Each was rechecked against
its SQLite source, kept privately, and the ordinary response the audit's sweep
saved. The full response was not kept, but the sweep compared it with the
source before refusing (full equality precedes projection), so it equalled the
source. All nine refusals reproduced on the base commit; all nine verify under
the three suffixes below.

| Suffix | Stored step | Presented as | Conversations |
| --- | --- | --- | --- |
| `frontmatter150` | modern skill read from line one: plain `name` first, then a `description` that is a single-line double-quoted string, a folded (`>-`) block, or a literal (`\|`) block with a blank line, blocks indented by two spaces; a read cut at the byte limit (header `Partial read (lines 1-`) only with a folded description, also after the two timestamp lines (`skillpartial238`) | `viewFile.skillMetadata` with the name and description | 6 |
| `bgcancel150` | canceled `run_command` with a render-only result, moved to the background (history pending, running, canceled), wait 10000 ms, no `BypassSandbox` | `RUN_COMMAND` from the arguments, as under `tools144` (which keeps 5000 ms) | 2 |
| `bgcancel150` | the same, canceled before it moved to the background (no task details), wait 10000 ms, no `BypassSandbox` | the same, with `blocking` true | 1 |
| `bgcancel150` | a background command canceled with history ending pending, running, no completion time, wait 10000 ms and `BypassSandbox` `"true"` (required) | the same, `BypassSandbox` left to the retained tool call | 1 |
| `readlines150` | failed `read_file` with `Path`, `StartLine` 1 and `EndLine` above 1, error `file does not exist` | `VIEW_FILE` with the zero-based end line (lines 1-80 as `endLine` 79) | 2 |

`frontmatter150` stays one function, `skillFrontmatter150`, which also keeps
the `skill150` plain form unchanged: two plain fields, `name` and
`description` in either order. The new forms accept only the layouts seen in
the 499 saved responses. Its
values are what agy presented: a quoted value without its quotes; a folded
block's lines joined by single spaces; a literal block's lines joined by line
breaks, blank lines kept, without the final line break YAML would keep. A
folded block has at least two lines and no blank line; a literal block has at
least one blank line; neither starts or ends with one. A new-form
description before the name, a quoted or block name, other indentation, a one-line folded block, a
literal block without a blank line, a cut read with any description but a
folded one, escapes, inner or single quotes, other chomping or indentation
indicators, a third key, and a read that does not start at line one derive
nothing, so the comparison needs the presentation without metadata. The later
`skillquoted1530` and `skillfrontmatter164` forms are the exceptions, described in their own sections. Across the 499 saved
ordinary responses, the rule agrees with every one of the 23 numbered skill
reads from line one and derives nothing where agy showed nothing. Offline
export still omits skill metadata, as under `skill150`.

`bgcancel150` keeps one canceled-command rule with a list of the observed
shapes (`canceledCommandShapes`), each with its history, task details, waits
and `BypassSandbox` value. A background command with the full history takes
5000 (tools144) or 10000 ms and no `BypassSandbox`; a blocking one only
10000 ms and no `BypassSandbox`; the short history only 10000 ms with
`BypassSandbox` `"true"`. `blocking` is set exactly when the step has no task
details. `readlines150` accepts a range on a failed read only from line 1 to a
later line with the error `file does not exist`, presented with the same line
conversion as every other `VIEW_FILE` built from arguments
(`zeroBasedLineArgs`); a later start line, a one-line range or another error
stays unsupported. The path-only failed read keeps its earlier bounds.

Fixtures in `internal/completeness/testdata/frontmatter150/`, `bgcancel150/`
and `readlines150/` keep only the steps under test. The full file is the
source as protobuf JSON and the default file is the sweep's response, both
scrubbed alike: workspace and generator metadata dropped, signatures (where
the step has one), commands, summaries and outputs replaced, paths moved under `/fixture-home`,
and each frontmatter word replaced by a scrambled word of the same length and
case, keeping the YAML structure. Tests: `projection_retained150_test.go`.
No schema declaration or source-only exception changes. Earlier attestations
require reverification under the new profile.

### Image reads in agy 1.4.10 and later

The `media1410` suffix changes one rule for a `read_file` of an image. Before
it, the result text ("Showing binary file of type ...") had to name the same
type as the stored media. agy 1.4.10 caps images at 2000 pixels per side and
sends a large PNG as a JPEG, and the daemon's record keeps the file's own type
in the text while storing the converted image. A native agy 1.4.11 session
read two synthetic images; each was checked against its stored source and both
RPC responses:

| Image read | Result text | Stored media | Reported size | Verdict |
| --- | --- | --- | --- | --- |
| 3200x2400 PNG (39,202,418 bytes) | `image/png` | `image/jpeg`, 2000x1500, 431,893 bytes | the file's size | refused before `media1410`, verified after |
| 800x600 JPEG saved with a `.png` name (63,797 bytes) | `image/jpeg` | `image/jpeg`, same size as the file | the file's size | verified before and after |

The JPEG with a `.png` name needed no change: the record names the JPEG type
in both the text and the media, so the `.png` name does not appear in either. Only one new
pair is admitted: result text naming `image/png` with stored media of type
`image/jpeg`. Every other disagreement stays unsupported, including WebP
stored as JPEG, JPEG stored as PNG, and PNG stored as WebP. The rest of the
1.4.7 rule is unchanged: one inline image, the `Path` argument alone, a
payload with only `path` and `file_num_bytes`, a completed step, and no
omitted bytes. The reader still copies the image bytes and the reported size
from the stored result and never reads the file.

Not captured, so unqualified beyond the rule above: an oversized JPEG or WebP,
an oversized PNG that stays a PNG after the cap, a GIF, several images in one
read, and the `media_compression_config` setting. No capture showed that field
or `dynamic_discovery`.

Earlier attestations require reverification under the new profile.

### Subagent compaction in agy 1.4.10 and later

The `parentmsgs1410` suffix adds `CortexStepCheckpoint.captured_parent_messages`
(field 31, repeated `exa.cortex_pb.CapturedUserRequest`), which agy 1.4.10 and
later write when a subagent is compacted. The field uses the same message type
already supported as `captured_user_requests`.

The stored source, default RPC, and full RPC present the field identically, so
no new projection rule is added. Markdown transcripts render captured parent
messages under their own heading following "Captured User Requests" in the same
style, preserving message text and attachment metadata. Offline JSON export
retains the field and its contents. Unknown nested fields remain unsupported.
Earlier attestations require reverification under the new profile.

### Verbatim file URI paths

The `paths1410` suffix widens the path rule of the five modern `Path`-based
file-tool projections: `ReadFile`, `FileEdit` (create, edit and overwrite),
image `read_file`, failed `read_file`, and failed `edit_file` / `write_file`.
They accept any clean absolute path that is valid UTF-8 and contains no ASCII
control character and no backslash. The default RPC presents such a path as
`"file://" + path`, with nothing escaped or normalized; the full RPC keeps the
generic step and has no file URI.

A [native agy 1.4.12 capture](compatibility/agy-1.4.12-file-uri-paths.md)
showed this for spaces, `&`, `,`, `#`, `%`, `?`, a literal `%20`, an em dash and
a decomposed accent, in every one of those tools. Two conversations that the
previous profile refused verified. The contributor reported the same
presentation on agy 1.4.10; no capture from that version was retained.

A backslash is presented as `/` (a failed read of `back\slash.md` showed
`file:///…/back/slash.md`), and agy could not read or edit an existing file
with a backslash in its name, so those paths stay unsupported. Legacy
`AbsolutePath` resultless `view_file` wrappers keep the stricter
`plainAbsolutePath` character set. Relative paths, unclean dot segments,
invalid UTF-8 and control characters remain unsupported. Earlier attestations
require reverification under the new profile.

### IDE 2.25.0 file tools

The `ide225` suffix fixes offline export of the file-tool wrappers observed in
Antigravity IDE 2.25.0. On 2026-10-22, a frozen SQLite source with 76 steps matched
the running IDE's full unrehydrated RPC. The extended projection then matched
all fields of its ordinary response. This qualifies these shapes in that
conversation, not every possible IDE tool or outcome:

- Three completed `read_file` wrappers retain their permission grants and
  completed interactions unchanged. Both fields must be present together.
  There is no permission record synthesis or removal; full-source equality and
  presentation equality cover their complete contents. Other modern tools
  still refuse permission-bearing wrappers.
- Ten reads accept `ByteOffset=0`, with all arguments repeated in the retained
  tool call. Nonzero and noncanonical offsets remain unsupported.
- Seven artifact creates and six artifact edits retain `isArtifactFile`.
  Creates also retain the payload's summary, update timestamp and user-facing
  flag. Their `ArtifactMetadata` argument must match the retained tool call and
  payload, with `RequestFeedback=false`. Metadata on edits, missing artifact
  flags and unqualified metadata fields remain unsupported.

The IDE daemon executable's SHA-256 was
`c1deaf112e8d5b634ef5774d063cc763795c5796b98f3cf3151ca553f62339b6`.
Synthetic source/presentation pairs in `projection_ide225_test.go` cover the
mapping and refusals without storing conversation content. The descriptors and
source-only allowances are unchanged. Existing attestations need reverification
under the new profile; offline exports still carry no completeness attestation.

### Declared source-only field: CascadePlannerConfig field 50

Historical sources (78 retained ones, 72 CLI and 6 IDE) store
`exa.cortex_pb.CascadePlannerConfig` field 50, wire type 2, inside
`generator_metadata` and `executor_metadatas` records. The current descriptor
reserves that number, and the daemon's RPC never returns it, so the full RPC
can never equal these sources.

The field's historical definition is known. The official agy CLI 1.0.4 and
1.0.10 release binaries both declare it as `context_engine_config`, of type
`exa.cortex_pb.ContextEngineConfig`
([declarations](../artifacts/historical-schema-recovery/provenance.json),
[descriptor excerpts](../artifacts/historical-schema-recovery/recovered-definitions.json),
[summary](../artifacts/historical-schema-recovery/README.md)). In 1.0.10 that
message has five fields: `enable_prehook` (1), `enable_tools` (2),
`rpc_timeout_seconds` (3), `enable_reflection_agent` (4) and
`reflection_agent_model` (5)
([cortex.proto](../artifacts/historical-schema-recovery/1.0.10-proto/third_party/jetski/cortex_pb/cortex.proto)).
1.0.4 declares only fields 1 to 3, and the IDE 2.0.1 build only field 1;
neither declares field 4, which the accepted shapes below include. Read with
the 1.0.10 definition, each payload the profile accepts is an empty
message or sets `enable_tools` and/or `enable_reflection_agent` explicitly to
false.

The profile still identifies the field by number and wire type and checks its
payload bytes against the observed shapes below. It does not decode the payload
with the recovered type, and the recovered name appears nowhere in the
comparison or the attestation.

- Accepted only at the two locations observed in the retained sources:
  `CortexStepGeneratorMetadata.planner_config` and
  `ExecutorMetadata.cascade_config.planner_config`. It may occur once per
  message, with no other unknown field beside it.
  `ExecutorMetadata.request_override_config.planner_config` was never observed
  carrying it and stays unknown.
- Its payload must be one of the observed shapes: empty, or varint fields 2
  and/or 4, each once, in that order, with value zero.
- Any other field number, wire type, location or nested content is unknown.
  That includes another message, trajectory metadata, parent references,
  battle-mode infos, a step, an embedded Any, and every `CascadePlannerConfig`
  nested deeper inside a record. The descriptor nests planners recursively (an
  agent definition in a planner's customization settings, or in
  `ExecutorMetadata.agent_config_resolution`, carries its own cascade and
  planner configuration), so the allowance names exact paths rather than "any
  planner in the record". A test walks the embedded descriptor from both
  record types, entering each message type at most twice on one path, places
  the field on every planner it reaches, and checks that exactly these two
  paths accept it. It also checks that no step or trajectory message is
  reachable from either record outside an embedded Any.

### Declared source-only field: ChatMessagePrompt field 23

15 retained CLI sources, written between 2026-06-17 and 2026-07-20, store
`exa.chat_pb.ChatMessagePrompt` field 23, wire type 2, 47 times. It is a
structured copy of the results of the `grep_search` step that the tool-result
prompt answers. Later builds write the same content to field 25
(`prompt_struct`, of type `genai.Struct`), which the reader compares like any
other field. The current descriptor reserves 23, and the daemon's RPC drops it.

The field's historical definition is known. The official agy CLI 1.0.4 and
1.0.10 release binaries both declare it as `prompt_struct`, of type
`exa.codeium_common_pb.Struct`
([declarations](../artifacts/historical-schema-recovery/provenance.json),
[chat.proto](../artifacts/historical-schema-recovery/1.0.10-proto/third_party/jetski/chat_pb/chat.proto)).
That type is a custom Struct: a list of `Field` entries, each a `name` (1) and
a `Value` (2), where `Value` holds one of null, number, string, bool, nested
Struct, list (members 1 to 6) or `Media` (member 7)
([codeium_common.proto](../artifacts/historical-schema-recovery/1.0.10-proto/third_party/jetski/codeium_common_pb/codeium_common.proto)).
It is not `google.protobuf.Struct`, and it is not the `genai.Struct` of field 25.
A shared field name does not make the encodings interchangeable, so the reader
does not treat field 23 as an older copy of field 25.

The profile still identifies the field by number and wire type, as for field
50, and parses the payload with `google.protobuf.Struct` rather than with the
recovered type. That is a strict reader for the narrow shape the profile
accepts, not a claim about the declared type. Within that shape the two encode
the same way: in both, Struct field 1 holds repeated entries of a string at 1
and a Value at 2, and Value members 1 to 6 have the same numbers and wire types
([google/protobuf/struct.proto](../artifacts/historical-schema-recovery/1.0.10-proto/google/protobuf/struct.proto)).
What the custom type allows beyond that is refused: a `Media` value arrives as
unknown field 7 and fails the no-unknown-field rule, and a repeated name, which
a list allows but a map merges, makes the payload re-encode shorter than
itself.

- Accepted only on an element of
  `CortexStepGeneratorMetadata.chat_model.message_prompts`, at most once per
  prompt, with no other unknown field beside it. A test walks the descriptor
  from generator and executor records and from a step, places the field on
  every `ChatMessagePrompt` it reaches, and checks that only this path accepts
  it.
- The prompt must be a tool result: `source` is `CHAT_MESSAGE_SOURCE_TOOL`,
  `tool_call_id` and `step_idx` are set, and `prompt_struct` is not.
- The payload must parse as `google.protobuf.Struct` with no unknown field at
  any depth, and re-encode to its own length (so nothing was dropped or
  merged, such as a repeated key). Its shape must be the observed one: a
  `results` list of 1 to 50 objects, either all `{path}` or all
  `{path, line_content, line_number}`, with strings where strings belong and
  a whole `line_number` of at least 1; and optionally a whole, positive
  `num_elided_results`. Nothing else.
- The values must be derived from the step that `step_idx` names, which must
  be a `GREP_SEARCH` step whose tool call ID equals the prompt's
  `tool_call_id`. The list has as many entries as the step has results, in the
  same order. Entry *i*'s `path` equals result *i*'s relative or absolute path;
  its `line_content` equals result *i*'s `content`; its `line_number` equals
  result *i*'s `line_number` + 1. Path-only entries belong to a search with
  `match_per_line` false, and line entries to one with it true.
  `num_elided_results` is present exactly when `total_results` is larger than
  the number of results, and equals the difference.
- Any other location, wire type, prompt, shape or value is unknown. The step
  check runs when the whole source has been read, so a field-23 payload that
  does not match its step refuses the source like an unknown field.

### What the recovered definitions establish, and what they do not

They give each field's authentic name and type in the 1.0.4 and 1.0.10
releases. They do not change any rule above. Both fields stay source-only:
the daemon's RPC drops them, so no definition could let full-raw equality cover
their bytes. Every location, shape, value, step and byte rule still applies.

The sources carry no build stamp, so which binary wrote any one session is
still unproven. The 2026-06-17 field-23 source, for example, was written before
1.0.10 was published.

A separate check decoded the payloads in four retained sessions with the 1.0.10
definitions: all 16 field-50 payloads as `ContextEngineConfig` and all nine
field-23 payloads as `exa.codeium_common_pb.Struct`, with no unknown fields
([results](../artifacts/historical-schema-recovery/recovered-payload-validation.json)).
The four sessions are not a separate sample. They are retained sources
(created 2026-06-02 to 2026-07-16), taken from the older-SQLite compatibility
sample. The nine field-23 payloads are 9 of the 47 occurrences above: six in
`conversation-021` and three in
`conversation-035`. The other 38 were not decoded with the
recovered type. The 16 field-50 payloads come from retained field-50 sources
(`conversation-005`, `conversation-021` and `conversation-079`), so they are part of the 78-source
population too.

So the check shows that the definitions fit the bytes of a subset of the
retained corpus. It is not independent corroboration, it is not a completeness
attestation, and it does not show that every historical trajectory decodes
under one version.

### Source-only bytes in the comparison and the attestation

The source digest keeps the bytes of both fields. The full-raw and presentation comparisons
use a copy with them removed. A verified attestation for such a source carries
the reason `verified except declared source-only fields absent from RPC` and a
`sourceOnly` record with one entry per declared field present (field 50
first, then field 23): the declared path, the number of occurrences, the
SHA-256 of their stored encodings in traversal order, and each occurrence's
location and payload. The sidecar therefore keeps the bytes under
`agyReader.completeness`. A recheck requires that record to match the current
source; a changed record is incomplete, like a changed payload.

Each output that reports a verification result shows such a source apart
from plain verified: `audit-qualify` prints `VERIFIED WITH SOURCE-ONLY FIELDS`
with the reason, `doctor` counts it as `verified with source-only fields`, an
`audit-sweep` manifest records the reason and counts it in
`verifiedSourceOnly` (its `verified` count holds plain results only), watch
and `--sync` add the reason to their `synced` and `wrote` lines, and the
format-audit helper's summary and record count it. It is otherwise a verified
result: fresh, not re-synced, and qualifying a format-audit record.

Changing the profile identifier makes every attestation minted under the
previous profile read as unknown until the next live sync or watch re-verifies
it. The identifier names the agy release and the first 12 hex digits of the
binary's SHA-256 that the descriptors came from. Suffixes identify additions
or restrictions to the qualified representation. Saved audit manifests from
an earlier profile cannot certify the new rules. For example, the historical
`permission1` suffix refuses a native `RUN_COMMAND` step whose permission
record has no copy on its wrapper, and `permission2` refuses a native `VIEW_FILE`
step in the same case. The newer combined `tools143-permission1` suffix
refuses permission grants and completed interactions on modern tool wrappers;
it does not replace or relax those historical native-Step rules. The `planner50` and `prompt23` suffixes mark the
declared source-only fields; `prompt23` also adds a second kind of
`sourceOnly` entry, so it replaced
`sqlite-v1-format0-agy-1.3.0-19be6af38f7b-planner50-permission2`. The 1.3.0 profile replaced
`sqlite-v1-format0-agy-a759ce7c7a23-planner50` (the 1.2.16 descriptors), under
which the CLI store held 154 attestations on 2026-10-06: 105 standard and 49
with source-only fields. That profile had replaced
`sqlite-v1-format0-agy-a759ce7c7a23` (84 standard attestations at the time).

The full RPC uses `CLIENT_TRAJECTORY_VERBOSITY_FULL` and
`disableRehydration=true`. It must equal the reconstructed persisted protobuf.
The default response must equal its supported display projection:

- Ordinary steps pass through unchanged.
- Generic wrappers containing recognized run-command, code-action, view-file,
  or invoke-subagent native Steps are replaced with the embedded Step. Outer
  task details are preserved; conflicting or inner-only task details fail.
  Wrapper and native status must match except for the qualified command
  cases. A run-command wrapper `CANCELED` over a native `ERROR` with error
  details, or a native `RUNNING` without an error, is presented with the outer
  `CANCELED` status. Other canceled/native status combinations fail. The
  separate command formatting failure below presents `ERROR` over a stored
  `DONE` command.
- A run-command or view-file step whose call asked for permission and was approved
  stores the record on the wrapper and on the native Step: `permissions` (the
  grant) and `completed_interactions` (the request and its answer). The
  ordinary response presents the native Step's copy, with the pre-tool hook
  results in its metadata, and drops the wrapper's. Both copies must be present
  and equal, both steps `DONE`, and the record must be the shape observed in
  the agy 1.2.17 audit: one allowing `command` grant whose target, and resource
  target, is the command that ran; one permission request for that command,
  raised by a `TYPE_FORCE_ASK_HOOK` trigger and answered with `allow`, with an
  empty `persist_grants`. Any other field in the grant, request or answer, a
  rejected request, another trigger, a record on one copy only, or a wrapper
  record for any other tool or over any other native type fails. A rejected
  request leaves a different step, with no result and no grant; see the
  resultless wrappers below.
  A view-file step (agy 1.2.16, agy-reader#axnr) carries the same two copies:
  one allowing `read_file` grant whose target, and resource target, is the
  `AbsolutePath` argument; one permission request for that file with only a
  resource and an action description (no trigger), answered with `allow` and an
  empty `persist_grants`. The same equality, `DONE` and unknown-field rules apply.
- A view-file `ContentOffset` argument is accepted only when it is a canonical
  decimal and the presented native Step carries the same value, both in its
  tool-call arguments and in `view_file.content_offset`. The ordinary response
  therefore still shows the offset that the dropped argument recorded.
- A `write_to_file` `Append` argument is accepted only when it is `true` or
  `false` and the presented native code-action Step records the same value
  twice: as the same JSON literal in its tool-call arguments, and in
  `code_action.action_spec.create_file.append` (set for true, unset for
  false). Only `true` was observed, in one retained agy 1.2.16 session. Any
  other value, a call to another tool, a native Step without a `create_file`
  spec, or a tool call that lacks or changes the value fails with
  `unsupported write_to_file append`.
- A failed wrapper with status `ERROR` may carry an outer `error` over an
  embedded native Step only for the types observed with one: run-command,
  code-action, view-file, generate-image, grep-search, MCP-tool,
  read-URL-content, search-web and list-resources. Except for the command
  formatting failure below, that Step must also be `ERROR` and its own error
  must have the same short error. The ordinary response presents the native
  Step with its inner error. The outer error may hold only
  short and full error text; it is dropped from the presentation and still
  covered by full raw equality. A failed `generate_image` call embeds a native
  image Step instead of a `GenerateImage` Any and is qualified the same way,
  with its prompt, image name and aspect ratio arguments. Successful embedded
  image Steps use a separate mapping that requires both statuses to be `DONE`
  and the wrapper's single media item to match the native generated media.
  An outer error over an invoke-subagent Step, or over any other native type,
  fails; a type joins this list only with an observed source, full RPC and
  default RPC triplet.
- A failed `list_resources` call is qualified only as an `ERROR` wrapper over
  an `ERROR` native `LIST_RESOURCES` Step with the same short error. The
  `ServerName` argument must equal the native `server_name`, and all wrapper
  arguments must equal the native metadata's tool call. The native resource
  body may contain only that server name; the wrapper result may contain only
  text, the native payload and an output URI. Task details, permission records,
  interaction records and successful list calls remain unqualified.
- A `run_command` bridge formatting failure stores a successful `DONE` native
  command inside an `ERROR` wrapper. The wrapper's short and full errors must
  match and start with
  `bridged adapter run_command: to string: template execution error: `.
  Its result contains only the native payload. The ordinary response presents
  that payload with status `ERROR`, preserving all
  native command output and metadata while omitting the wrapper's error.
  Qualification requires exit code zero, a blocking sandboxed Bash command,
  a 5000 ms wait, and matching command, proposed command, working directory
  and tool-call arguments. Both steps must record the built-in tool source
  and one `allow` hook; their histories must be `PENDING, RUNNING, ERROR`
  outside and `PENDING, RUNNING` inside. Native errors, task details,
  permission or interaction records, other result fields and other command
  outcomes fail. Full raw equality still checks the omitted formatting error
  and wrapper metadata.
- A wrapper that failed before its tool ran stores arguments and an outer
  `error` but no result. With status `ERROR`, the ordinary response presents
  it unchanged for `write_to_file`, `view_file` without a recorded tool source,
  `find_by_name`, `list_dir` and `schedule`, with arguments bounded per tool.
  `write_to_file` is also accepted with status `INVALID`. A `generate_image`
  call whose arguments the tool rejected has status `INVALID` only, an outer
  error starting `invalid arguments:` and the arguments `AspectRatio`,
  `ImageName` and `Prompt`; the ordinary response presents it unchanged. A
  `run_command` call that a `PreToolUse` hook denied has status `ERROR`, an
  outer error starting `tool call denied by pre-tool hook: ` and the arguments
  `CommandLine`, `Cwd` and `WaitMsBeforeAsync` (from agy 1.4.12 without `Cwd`;
  see the `unrun1412` section); its metadata must record
  exactly one hook result, a `deny` whose reason the error repeats. The
  ordinary response presents it as a `RUN_COMMAND` step that keeps the status,
  metadata and error, with the command line (also as the proposed command
  line), working directory, a blocking call and empty combined output taken
  from the arguments. Both outer errors may hold only short and full error
  text. A hook-denied `read_file` and a failed `manage_task` (denied by a hook,
  or a `kill` of a task that had finished) follow the `denied1412` rules above.
  A resultless wrapper without an outer error (other than the canceled
  prompt below), with extra wrapper fields, or for any other tool fails.
- A resultless `run_command` or `view_file` rejected for missing
  `toolSummary` stays generic. Both error strings must be exactly
  `invalid arguments:\n- missing property 'toolSummary'` (where `\n` is a
  newline), the status must be `INVALID`, the tool source `BUILTIN`, and the
  history `PENDING, INVALID`.
  The arguments must equal the retained metadata tool call. The command shape
  requires `CommandLine`, `Cwd`, `WaitMsBeforeAsync`, `IsDaemon=false`,
  `RunPersistent=false` and `toolAction`; the read shape requires
  `AbsolutePath`, `StartLine`, `EndLine` and `toolAction`. A result,
  `toolSummary`, other arguments, task details, permission or interaction
  records, or another error fails. This mapping preserves the entire wrapper;
  it does not synthesize a native failed command or file read. An `INVALID`
  `run_command` that carries `toolSummary` was not rejected for missing it and
  follows the `cwd1412` rule instead. An `INVALID` `edit_file` rejected for a
  missing `Path` is described under
  [Saved shapes the reader refused](#saved-shapes-the-reader-refused-agy-reader5rmg-agy-reader1xmt).
- A `run_command` call whose permission request was rejected (agy 1.3.1,
  agy-reader#xyfe) is also resultless. agy writes it when a user in review mode
  answers "No, cancel" (or "No, deny" for a subagent's command), and when it
  soft-denies a request from a subagent of a headless `-p` run, which nobody
  can answer; the three observed samples were alike. The wrapper has status
  `ERROR`, the arguments `CommandLine`, `Cwd` and `WaitMsBeforeAsync` (the
  headless child also `BypassSandbox` `"false"`), no result and no
  `permissions` grant. Its metadata records exactly one pre-tool hook result,
  `{decision: allow}`, with no reason (agy writes it with no hook
  configured). Its outer error holds only short and full text, both exactly
  `permission check failed for command "<command>": user denied permission to
  run command:`, the command, and agy's advice not to circumvent the denial,
  on three lines. It keeps the completed request in `completed_interactions`:
  one permission request for that `command` with only a resource, a suggested
  persist type and pattern, an action description, the shell name and a
  `TYPE_DEFAULT_FALLBACK` trigger with no detail, answered with no `allow`
  field and an empty `persist_grants`. The ordinary response presents it as a
  `RUN_COMMAND` step built like the hook-denied one, keeping the status,
  metadata, error and completed request, so a transcript shows the command
  with the rejection as its error. The dropped arguments must repeat the
  presented tool call. The quoted command in the error is taken to be Go
  `%q` quoting; only plain commands were observed, and a different quoting
  fails closed. An answer that allows, another trigger, a changed error, a
  missing or second interaction, a grant, a hook result other than the one
  `allow`, another status, `BypassSandbox` `"true"`, or any other field
  fails.
- A `run_command` call canceled while its permission prompt was still open
  (agy 1.3.1, agy-reader#3cxt) is the one resultless wrapper without an outer
  error. It was observed once, in conversation `conversation-114`, when agy was
  stopped with the prompt unanswered. The wrapper has status `CANCELED`, the
  arguments `CommandLine`, `Cwd` and `WaitMsBeforeAsync` (from agy 1.4.12
  without `Cwd`; see the `unrun1412` section), no result, no
  error, no `permissions` grant and no interaction record, pending or
  completed. Its metadata records exactly one pre-tool hook result,
  `{decision: allow}`, as on the rejected request, and a status history whose
  last three entries are `WAITING`, `RUNNING`, `CANCELED`: the step waited for
  the answer and was canceled when it resumed, with no answer recorded. The
  rejected requests end `WAITING`, `RUNNING`, `ERROR` the same way, and their
  commands did not run. The ordinary response presents it as a `RUN_COMMAND`
  step built like the hook-denied one, keeping the status and metadata, so a
  transcript shows a canceled command with no exit code and no output. The
  dropped arguments must repeat the presented tool call. An outer error, a
  grant, an interaction record, task details, `BypassSandbox` or any other
  argument, a hook result other than the one `allow`, a status history that
  does not end that way, another status or another tool fails.
- A resultless `view_file` with status `ERROR` that records the `BUILTIN`
  tool source is presented instead as a `VIEW_FILE` step built from its
  arguments: the wrapper's status, metadata and error, no generic arguments,
  and a `view_file` with `absolute_path_uri` `file://` plus the path and the
  one-based `StartLine` and `EndLine` as zero-based `start_line` and
  `end_line`. agy produces it when it rejects a view before running it, for
  example of a named pipe or `/dev/null` (`path is a device, pipe, or socket,
  not a standard file`). The arguments must equal the presented tool call,
  which still shows them, and
  are limited to the path and either both lines or neither, with
  `1 <= StartLine <= EndLine`. The path must be absolute, already clean, and
  made only of letters, digits and `/ . _ - @ +`, the characters observed
  copied into the URI unescaped. Another tool source, another status,
  an outer error with more than short and full text, any other argument,
  or another path or line shape fails with
  `unsupported resultless view_file`.

  The `failedread146` rule sets `is_skill_file` from the path alone, as for
  modern reads: the flag is set when the path ends in `/SKILL.md`, compared
  case-sensitively. Executor registrations, execution identities and executor
  ordering play no part, so an unregistered `SKILL.md` is marked and a
  registered skill file with another name is not. The earlier `history2` rule
  derived the flag from an exact-path enabled skill registration saved by the
  current executor or a qualified earlier executor, and refused ambiguous
  registries. A different flag in the ordinary response makes the result
  incomplete.

  `history2` resolved the earlier refusal of `conversation-098`
  (agy-reader#3193): its failed read at step 62 has a qualifying registration
  in a prior executor. Its path ends in `/SKILL.md`, so `failedread146` marks
  it too.
  The 2026-10-21 source/full/default check verifies all 355 steps. The
  [earlier recovery report](compatibility/recovery-rerun-2026-10-07.md)
  records the former limitation. Modern `ReadFile` payloads follow the
  `skill146` rule (see above), which applies the same path check.
- Payload-free `manage_task` and `send_message` steps remain generic, with
  bounded arguments and result fields. Task metadata keys are limited to the
  observed `task_description`, `task_id`, and `tool_name`, except for the
  qualified `send_input` shape below. A failed `manage_task` step with status
  `ERROR` may also carry an outer `error`, which the ordinary response presents
  unchanged. An outer error on any other
  payload-free wrapper fails except for the schedule case below.
- A payload-free `manage_task` with `Action=send_input` remains generic when
  it is `DONE` and has nonempty `TaskId` and `Input` arguments matching the
  retained metadata tool call. Its result metadata must contain exactly
  `input`, `task_id`, `task_description` and `tool_name`: input and task ID
  must repeat the arguments, and the target tool must be `run_command`.
  Qualification requires the built-in tool source and exactly one `allow`
  hook. Result text, output URI and render information are retained. Empty or
  mismatched input, other actions or target tools, extra metadata, outer
  errors, task details, permission or interaction records remain unknown.
- Payload-free `schedule`, `manage_subagents`, and `define_subagent` steps also
  remain generic and are presented unchanged. Each is bounded to its observed
  arguments (`DurationSeconds`, `Prompt`, `TimerCondition`; `Action`; either
  `definition` alone or `description`, `enable_mcp_tools`,
  `enable_subagent_tools`, `enable_write_tools`, `name`, `system_prompt`), to
  the result text, output URI, and render information, and to status `DONE`.
  Only `schedule` may carry outer task details. As the one exception to the
  outer-error rule above, a `schedule` step may also fail with status `ERROR`
  and an outer error that holds only short and full text. A `manage_subagents`
  result may carry only the `killed_conversation_ids` metadata key. A
  payload-free step for any other tool still fails.
- A payload-free `list_permissions` step also remains generic and is presented
  unchanged. It is bounded to no arguments, a result of only text and render
  information (no output URI, metadata, media, or payload), no outer task
  details or error, and status `DONE`.
- A payload-free `ask_permission` step also remains generic and is presented
  unchanged. It is bounded to exactly the `Action`, `Reason` and `Target`
  arguments, a result of only text and render information (no output URI,
  metadata, media, or payload), no outer task details, error or permission
  records, and status `DONE`.
- The `generate_image` tool's `exa.cortex.core.tools.GenerateImage` Any becomes
  a native image step. It preserves outer metadata and maps prompt, image name,
  aspect ratio, model name, and the single returned media item. The media URI
  must agree with the payload's image URI. Unqualified payload fields, missing
  or multiple media items, and other Any types fail closed.

Arguments and wrapper/result fields are bounded separately for each projection.
Wrapper result text, media, output URI, arguments, and metadata omitted by the
ordinary RPC still have to match the full raw RPC. Image byte count is also
checked by raw equality even though the ordinary image step omits it. Unknown
RPC-only JSON fields remain in the saved payload and its digest.

The source digest includes the complete reconstructed protobuf and profile.
The payload digest includes all ordinary RPC fields except the reader-owned
`agyReader` namespace, with exact JSON numbers and canonical object order.
A matching existing attestation can be rechecked offline. Missing evidence is
unknown; changed source or payload is incomplete. Content can change after any
snapshot; the next watch/doctor check detects it without trusting mtime.

## agy 1.5.4 captured projections

The `tools154` profile supports zero-length text reads, artifact overwrites
with matching feedback metadata, and the captured canceled non-background
command with a 5000 ms wait and retained sandbox-bypass argument. The
[1.5.4 audit](compatibility/agy-1.5.4.md) records the native evidence and bounds.
No embedded descriptors or source-only declarations change.

## Schema provenance and maintenance

`internal/completeness/schema.pb.gz` contains a transitive descriptor set for
`gemini_coder.Trajectory` plus `third_party/jetski/cortex/core/tools_pb/tools.proto`,
based on definitions extracted from the agy 1.3.4 binary with SHA-256
`5b93565c5f04ea4f7b79d49d5c3237449bf6ce47b6779e8cf46c1fae97957c98`.
The second root supplies `exa.cortex.core.tools.GenerateImage`, which travels
inside an Any and is absent from the trajectory's ordinary import closure.
The retained base, `internal/completeness/schema-base-agy134.pb.gz`, contains
31 descriptors (137,394 compressed bytes), with SHA-256
`90bd669c32e044ef769763f3e4dc5b27fb187972cc9ff518189ff3933ed8fd92`.
All 343 extracted records were checked against bytes at their manifest offsets
in that binary before generation. The bundle contains schema definitions only,
no conversation payloads or credentials.

The bundle adds exactly five declarations from the verified 1.4.5
binary `8af8e7a2a68f72fa7164e00bb59b8902c018fa43e528fc401ad7db8c2972583c`:
`AntigravityBrowserToolConfig.enable_browser_subagent_auto_invoke`,
`ViewFileToolConfig.skip_plugin_logo`, `ToolOutputConfig.per_tool`, its nested
`PerToolEntry`, and `ToolOutputOverride`. That intermediate bundle has
137,843 compressed bytes with SHA-256
`941e3c1eb080db629d2d627b15c7e268d076ed7f43acb9578bac82b0e5ee3aed`.
Every original definition remains intact, including historical
`PolicyGuardianConfig.use_v2` field 14, which a full 1.4.5 replacement would
remove. BASH and other intervening additions are not enabled.

The `compaction146` overlay adds six declarations from the verified 1.4.6
binary `128780f5776959ba6a991bde1f0a8b699eee37a59ed30deb9926147fedfa56c4`:
`CortexStepCheckpoint.captured_user_requests`, `CapturedUserRequest`,
`CheckpointConfig.context_window`, `CheckpointConfig.max_user_request_media_tokens`,
and `CustomizationDiscoveryConfig.kind_enablement` with its nested map entry.
The customization map is a necessary prerequisite: real 1.4.6 compaction
conversations carry it in planner and executor configuration. It is compared
against both RPC responses, not treated as source-only content. The existing
`Media` and `Blobref` definitions match the snapshot and remain unchanged.

The intermediate 1.4.6 bundle contains 31 descriptors, 137,988 compressed bytes
with SHA-256
`3d9a1ebb2ae55b316ab35cf19875f50d9f9c568ff16d8a04b95c90703ef026fa`.
Every earlier declaration remains intact, including legacy checkpoint
`user_requests`. The new request text and media participate in exact native,
full-RPC, and default-RPC comparison. Native checkpoint steps need no new
projection rule. Both qualified maps are checked before protobuf decoding can
discard unknown entry fields or duplicate keys; unrelated new fields remain
unsupported.

The `finish147` overlay adds only `exa.cortex.core.tools.Finish` from the
verified 1.4.7 snapshot. That intermediate bundle contains 31 descriptors, 138,024
compressed bytes, with SHA-256
`12b303d5dc3cd50630f82a48a3e1616863067b7448a6283b241a55c1434b97b9`.
Every earlier declaration remains intact. The new projection supports completed
Finish calls with a result schema, and the same capture qualifies missing-file
read wrappers. The [offline export follow-up](compatibility/agy-1.4.7.md#offline-export-follow-up)
records their bounds. The later `replay147` projection keeps this descriptor
and every source-only declaration unchanged. It accepts two complete command
presentations justified by same-source 1.4.6 and 1.4.7 captures: modern
`RunCommand` payloads either omit waits throughout, or copy each stored
`WaitMsBeforeAsync` argument as an unsigned 64-bit integer. Mixed forms and
altered values fail comparison. Explicit zero still selects the latter form,
so it cannot hide a nonzero source value as a historical omission. Embedded
native command steps and other command mappings are unchanged. Offline export
uses the form that preserves stored waits.

`replay147` also qualifies completed image reads with one persisted inline JPEG,
PNG or WebP media item. The source path must match the argument, and the result
text must identify that MIME type. The reader copies the media, byte count,
path, text and outer metadata exactly. Line-range arguments, permission records,
external media URIs, multiple media items and other MIME types remain outside
this rule. Full-source comparison still checks all dropped wrapper content.
Previous attestations become unknown under the new profile.

The `subagents148` overlay adds `ManageSubagents.subagents` and its nested
`SubagentState` from the authenticated 1.4.8 closure. All historical declarations
remain intact. That intermediate bundle contains 31 descriptors, 138,089
compressed bytes, with SHA-256
`c0044f05838b41be3a0329070bf0e6e5ec07fcff49f27d8cdf97c96ce616dea8`.
The [offline follow-up](compatibility/agy-1.4.8-offline.md) records the additional
qualified presentations and the remaining scenario gaps.

The `media149` overlay adds only `CortexStepPlannerResponse.media` (field 20),
`GenericStepResult.result_value` (field 11), and the required cortex import of
the existing `genai.Value` definition. These declarations come from the
[verified 1.4.9 snapshot](../artifacts/proto-snapshots/agy-1.4.9-1c9102d0a361/snapshot.json),
whose binary SHA-256 is
`1c9102d0a36194d57f6b4a66249217ece0bf563e108bcdd1046b81c5b6d6004c`.
Every historical declaration remains intact. The intermediate 1.4.9 bundle contains
31 descriptors, 138,147 compressed bytes, with SHA-256
`ca24422544d1d5570edaa1528cb26b71bc488415b18ddefcc5c0e26b67431123`.
The 1.4.9 closure input is pinned to SHA-256
`1db2f7b0fd919476541e2dc0ec7aadc9b3f7e56ba5f8cf26c06663ad1eaa0f68`.

The `parentmsgs1410` overlay adds `CortexStepCheckpoint.captured_parent_messages`
(field 31) from the verified 1.4.12 closure, whose binary SHA-256 is
`1edfb30477447825f0aaa05fd9a91d82f9adf26686f41cd4f5c70b90abe383e8`.
Every historical declaration remains intact. That intermediate bundle contains
31 descriptors, 138,179 compressed bytes, with SHA-256
`675f67f23a03f46f183a2df72d8321d2083b994d22e54865b69552265880330c`.
The 1.4.12 closure input is pinned to SHA-256
`801110a449d02729f2a2ae23d466215e954839521e6b2b519ce4fc450ec1419e`.

The `config150` overlay retains three configuration fields observed in the agy
1.5.0 audit: `AntigravityBrowserToolConfig.enable_browser_subagent_webview`
(field 30), `InvokeSubagentToolConfig.model_options` (10), and
`CascadeConfig.model_tiers` (15). It copies four supporting messages:
`ModelCatalogKey`, `SubagentModelOption`, `SubagentModelOptions`, and
`ModelTierConfig`. The definitions come from the verified 1.5.0 closure,
SHA-256 `817e08196b0d1e8bc5c206153e1755722eed24d69c6658fcacd6e066e4614bf8`,
extracted from binary
`b9043860a06a3bfa70b68f06c3d4527abc16207767f14ae9d1e06e3026081862`.
The pre-1.5.2 bundle has 31 descriptors and 138,407 compressed bytes, SHA-256
`c812976330495d3df357080872b420aaf21bd7b3c987d5ff77e8060ad650d0d7`.
The generator preserves every historical declaration and optional-field
presence. No source-only exemption is added.

The `config152` overlay adds the 1.5.2 `SubagentModelOption` oneof fields
`inherit` (4) and `named_model` (5), with its nested `NamedModel` message.
Historical fields 1 and 2 remain available to decode older conversations.
The intermediate bundle has 138,479 compressed bytes, SHA-256
`13eeb9592877fc93b33b098abcd7737b963d48eb9c544b0ee478862e2b7a9831`.
The generator authenticates both the previous bundle and the 1.5.2 snapshot.

The `tools153` overlay adds only `SubagentSpec.model_option` (string field 12)
from the [verified 1.5.3 closure](../artifacts/proto-snapshots/agy-1.5.3-7ca212748ca0/snapshot.json).
The parent invocation and child trajectory metadata retain the field in both
RPC representations. The generator authenticates the prior descriptor bytes
and the 1.5.3 closure. That intermediate bundle has 138,499 compressed bytes,
SHA-256 `a19794bc09715060f9e3d4e49f62d27e2295dce58b52fe8588f0dbf1601171dd`.
The `tools156` overlay adds only `ExecutorTerminationReason` value 12,
`EXECUTOR_TERMINATION_REASON_CHAINED`, from the authenticated 1.5.6 snapshot.
That intermediate bundle has 138,520 compressed bytes, SHA-256
`6055d1577da39c0c66115c18e4d9a96f2902fb41d597b91df75109774cb372f4`.
Compressed bytes can differ across zlib versions; generators pin decompressed
descriptor hashes. The overlay preserves every previous declaration and adds
no source-only exception.

The same profile accepts completed text reads with a canonical nonnegative
`ByteOffset` when the retained tool call repeats the saved arguments. The
presentation still uses the stored payload's line range and byte counts.
It also accepts a canceled background command with a 10000 ms wait, no
completion timestamp, pending and running transitions, and no bypass argument.
Full-source equality still covers the wrapper in both cases.

The `skill150` presentation alternative derives skill name and description
from saved numbered file-read output. It accepts only a read starting at line
one with a four-line frontmatter block containing plain single-line `name`
and `description` fields. It compares the whole trajectory, preserving the
older representation as an alternative. It never reads the current skill file
or copies metadata from the RPC. The `frontmatter150` suffix extends it to
the observed quoted, folded and literal layouts and to a folded read cut at
the byte limit (see
[Retained conversations rechecked with agy 1.5.0](#retained-conversations-rechecked-with-agy-150));
extra-key and otherwise unsupported frontmatter remains outside the rule. Native
steps already carrying skill metadata retain it unchanged. Offline export
uses the same source-derived skill metadata as the current presentation. See the
[1.5.0 audit](compatibility/agy-1.5.0.md) for evidence and limits.

Rebuild the historical intermediate bundle and apply the later overlays:

```sh
python3 internal/completeness/generate_config150.py \
  artifacts/proto-snapshots/agy-1.4.5-8af8e7a2a68f/extracted \
  artifacts/proto-snapshots/agy-1.4.6-128780f57769/extracted \
  artifacts/proto-snapshots/agy-1.4.7-40349135371a/all-extracted.protoset \
  artifacts/proto-snapshots/agy-1.4.8-70b1d27f1812/closure.protoset \
  artifacts/proto-snapshots/agy-1.4.9-1c9102d0a361/closure.protoset \
  artifacts/proto-snapshots/agy-1.4.12-1edfb3047744/closure.protoset \
  artifacts/proto-snapshots/agy-1.5.0-b9043860a06a/closure.protoset \
  /tmp/schema-config150.pb.gz
python3 internal/completeness/generate_config152.py \
  /tmp/schema-config150.pb.gz /tmp/schema-config152.pb.gz
python3 internal/completeness/generate_tools153.py \
  /tmp/schema-config152.pb.gz /tmp/schema-tools153.pb.gz
python3 internal/completeness/generate_tools156.py \
  /tmp/schema-tools153.pb.gz /tmp/schema-tools156.pb.gz
python3 internal/completeness/generate_config157.py \
  /tmp/schema-tools156.pb.gz /tmp/schema-runtime157.pb.gz
python3 internal/completeness/generate_planexecute157.py \
  /tmp/schema-runtime157.pb.gz /tmp/schema-planexecute157.pb.gz
python3 internal/completeness/generate_tools158.py \
  /tmp/schema-planexecute157.pb.gz /tmp/schema-tools158.pb.gz
python3 internal/completeness/generate_workflow159.py \
  /tmp/schema-tools158.pb.gz internal/completeness/schema.pb.gz
```

This authenticates the prior inputs, all 380 records in the 1.4.6 snapshot,
and the pinned 1.4.7, 1.4.8, 1.4.9 and 1.4.12 descriptor-set hashes. It preserves
optional-field presence, loads the resulting pool, and writes atomically. Maintenance tests require
exactly six additions over the intermediate 1.4.5 bundle, then only the Finish
message over that 1.4.6 bundle, then the subagent state additions, the two 1.4.9
fields and their import, the parent messages field, the config150 and config152
model declarations, the single tools153 field, the single tools156 enum value,
the runtime157 template-map field and entry, the planexecute157 field and
message, the tools158 MCP/subagent declarations, and the workflow159 child title.
The tests also reproduce
the embedded bundle.
The [native qualification report](compatibility/agy-1.4.6-compaction.md)
records the observed attachment representations and configuration values.

To reproduce only the historical 1.4.5 intermediate bundle, use a separate
output file:

```sh
python3 internal/completeness/generate_options145.py \
  artifacts/proto-snapshots/agy-1.4.5-8af8e7a2a68f/extracted \
  /tmp/schema-options145.pb.gz
```

That generator checks the base and manifest hashes, the manifest's binary
identity, and all 379 extracted record hashes, lengths and names. It copies the
authentic declarations and their optional-field presence, loads the resulting
descriptor pool, and replaces the output atomically. Maintenance tests require
an exact five-addition delta and no unrelated changes.

The original `generate_schema.py` builds the descriptor closure for a
whole-release base from extracted `FileDescriptorProto` records. It checks
the manifest's binary identity against `BINARY_SHA256` and each input record's
name and hash against the manifest. It drops five named annotation-only files
and their imports, removes extension declarations and unknown fields, and
loads the descriptor pool before writing deterministic gzip output. Any other
missing import stops it.
The descriptor delta from 1.3.0 adds `DefaultAgentConfig.surface` (field 5, enum
`AgentSurface`), `RunCommandToolConfig.enable_fast_output_close` (field 24, bool),
`TaskDetails.moved_to_background_at` (field 8, Timestamp),
`McpServerSpec.plugin_auth_provider` (field 30, string), `CortexStepMcpTool.app_view`
(field 14, McpAppView), `CascadeNUXConfig.session` (field 22, enum),
`HookArgsCommon.caller_context` (11) and `root_conversation_id` (12), and
`StepRenderInfo.TitlePart.agent` (field 5, AgentRef).
These schema definitions are extracted directly from the binary descriptors;
not all additive fields are exercised by the native audit scenarios. The
1.3.4 profile includes the extracted subagents and background task schema additions.

### Refresh the schema for a new agy release

Use the [compatible Python environment above](#verify-the-schema-overlay-chain)
for generation and maintenance tests. Set `PYTHON` to the path to that
environment's interpreter. Run the commands from the repository root.

#### Add an overlay for new declarations

1. Capture and verify a descriptor snapshot from a stable copy of the release
   binary. Keep the binary identity and extraction evidence with the snapshot.
   For a closure, pass the roots needed for the new declarations to
   `scripts/agy_proto_snapshot.py snapshot`, then run its `verify` command on
   the resulting snapshot directory. The
   [1.5.9 snapshot](../artifacts/proto-snapshots/agy-1.5.9-39816d49d5ab/snapshot.json)
   is an example.
2. Use the current `schema.pb.gz` as the input to a new overlay generator.
   Authenticate the input and snapshot, copy only the required declarations
   from the snapshot, and verify that the resulting descriptor pool loads.
   For a protoset input, expose `augment(bundle, snapshot)` for the chain's
   forward pass, as `generate_workflow159.py` does. Generate a candidate at a
   separate path. Add a generator test that checks the exact descriptor delta,
   including any imports and optional-field presence declarations the new
   fields need.
3. Append an entry to `OVERLAY_CHAIN` in
   `internal/completeness/apply_overlays.py`. Record the generator module, the
   snapshot path and kind, and the SHA-256 of the protoset or extracted
   manifest. For an extracted manifest, also pin the binary SHA-256. Use the
   preceding step's raw output SHA-256 as the new input pin. Record the
   candidate's raw SHA-256, gzip SHA-256, gzip byte count, and gzip header OS
   byte if it differs from the default of 255.
4. Wire the reverse operation into `strip_step` so it restores the preceding
   descriptor set exactly. For example, `generate_workflow159.py` exports
   `strip(bundle)` and `strip_step` explicitly dispatches to it. Update
   `EXPECTED_MODULES` in `scripts/test_apply_overlays.py` with the new
   generator in chain order. The CLI test uses this inventory for its expected
   overlay count.
5. Update generator tests that read the shipped `schema.pb.gz`.
   Apply the new reverse strip before the older strips so each test still
   sees the intermediate bundle it expects. Start with
   `test_generate_workflow159.py`, `test_generate_tools158.py`, and the
   `strip_tools158` helper in `test_generate_planexecute157.py`, which several
   earlier tests share. Extend the forward rebuild in
   `test_generate_config150.py` through the new overlay so its comparison
   reaches the new production bundle.
6. Verify the candidate against the pinned base.

```sh
"$PYTHON" -B internal/completeness/apply_overlays.py --production /tmp/schema-candidate.pb.gz
```

After verification succeeds, install the candidate as
`internal/completeness/schema.pb.gz` and run `make maintenance-test PYTHON="$PYTHON"`.

#### Requalify the whole-release base

Use the base generator when deliberately replacing the qualified base.
Set `AGY_COPY` to the path of a stable copy of the release binary and
`SCRATCH` to an empty scratch directory. Extract the descriptors first.

```sh
"$PYTHON" -B scripts/extract_descriptors.py "$AGY_COPY" "$SCRATCH/descriptors"
```

Check the binary SHA-256 and record inventory against the qualification
evidence. Update `BINARY_SHA256` in
`internal/completeness/generate_schema.py` for the chosen binary and write a
candidate base.

```sh
"$PYTHON" -B internal/completeness/generate_schema.py \
  "$SCRATCH/descriptors" "$SCRATCH/schema-base-candidate.pb.gz"
```

Compare the candidate with the current base and augmented bundle. Check
removals and changed declarations against retained conversations as well as
checking the new additions. For example, a whole-release 1.4.5 base would
drop the historical `PolicyGuardianConfig.use_v2` field retained by the
overlay. Reconcile which overlay declarations the candidate already contains
and which still need to be carried forward. Update the base artifact,
`DEFAULT_BASE` and the `BASE_*` pins in `apply_overlays.py`, and any retained
generator and test pins that depend on the old base. Rebuild and pin the
remaining chain, update its expected module inventory, and use the verifier
and maintenance suite to check the resulting production bundle.

For either path, update the schema provenance here and `Profile` in
`internal/completeness/schema.go` when adopting the new bundle. Keep
attestation tests pointed at actual earlier profiles, including the test in
`internal/completeness/tools158_test.go` that trims the `-workflow159` suffix,
and run `make test`. Qualify any new projection against the native source and
both RPC representations, and extend the synthetic rejection tests before
accepting new content.

The generator is a maintenance aid, not a runtime dependency. It needs Python
and `google.protobuf`; ordinary builds need Go 1.25 or later. Runtime decoding
uses the pinned Go protobuf and pure-Go SQLite modules in `go.mod`, without
Python or a SQLite CLI.

The normal test suite uses synthetic SQLite and HTTP fixtures. The opt-in
`TestNativeEvidence` accepts explicitly supplied disposable DB/raw/default RPC
files through `AGY_READER_SCRATCH_DB`, `AGY_READER_SCRATCH_RAW`, and
`AGY_READER_SCRATCH_PRESENTATION`; it does not discover live profiles or daemons.

## Legacy encrypted protobuf sources

Legacy `.pb` conversations now use native verification through the same fetch,
cache-write, watcher and doctor paths as SQLite. They no longer rely on sidecar
mtime. When both extensions exist for one conversation, SQLite still wins.

The supported envelope is a 12-byte nonce, AES-256-GCM ciphertext and a 16-byte
tag, with no additional authenticated data. The authenticated plaintext is a
serialized `gemini_coder.Trajectory`. Authentication precedes protobuf decoding;
invalid tags, truncation, oversized files, unknown fields and unsupported
projections fail closed. The 64 MiB plaintext and existing recursion limits apply.
The reader never decrypts into a file or changes the encrypted source.

`legacy_key.bin` is the fixed format key distributed in agy, not an account key
or user credential. Static inspection of agy 1.4.4 binary SHA-256
`337dcde668441a2828968644d7982829c2d2a5e0c4144f346e1f3fc6abb3cdc7`
identified the key copy at virtual address `0x8d77ee6` from file offset
`0x5807f90`, passed to `WithEncryptionKey` (`0x853ec40`), and the corresponding
`DiskSaver.loadUnlocked` (`0x8540940`). The compiled reader embeds those 32
format bytes; it does not depend on binary offsets or an installed agy binary
at runtime. Unknown encryption keys/layouts remain unsupported.

`LegacyProfile` prefixes the unchanged SQLite schema/projection profile with
`legacy-aes256gcm-v1-agy-1.4.4-337dcde66844/`. Its source digest covers the profile
and exact encrypted file, including nonce and tag. A rewritten ciphertext
invalidates evidence even if the decoded trajectory is unchanged. SQLite
attestations remain valid under their existing profile. Legacy sidecars without
attestations are re-fetched and verified against full/unhydrated and default
responses from one endpoint, bracketed by native source snapshots.

Audit-sweep manifest version 5 counts both formats and records their distinct
profiles. `verified` and `verifiedSourceOnly` cover both formats; `sqlite` and
`protobuf` count sources. `notVerified` counts failures across both formats,
and `legacyUnverifiable` is the legacy subset of those failures. Audit-qualify
requires version 5 and rechecks each source's current profile and digest.
Legacy watcher checks use the same bounded metadata reuse as SQLite, keyed by
both format profiles. Source or sidecar changes, expiry, and a sibling SQLite
file force another native check. Legacy authentication/schema refusals also
reuse unchanged source metadata within that bound. Doctor and one-shot reads
always check native content. No source-only field allowances were added.

## Historical command notification timeouts

The `notificationcmd` profile qualifies four retained builtin `run_command`
calls with `NotificationTimeoutSeconds`. Two completed background commands
carry native command results. Both present the saved 10,000 ms wait in the
ordinary response. The older daemon presentation that omitted waits was
qualified on commands without a notification timeout. A canceled background
command carries empty output. A call rejected for the timeout argument
retains the original generic step and error. Each mapping checks the recorded
status history and the typed arguments in the retained call. Sync compares
the full raw response against the native snapshot and the ordinary response
against the projected trajectory before issuing an attestation.

## Direct offline export

Offline export accepts SQLite sessions and authenticated legacy conversation
protobufs. It preserves recorded in-flight status and can reconstruct saved
command, file and subagent tool presentations with permission interactions.
Sync verification still requires its independently qualified RPC mapping.
When executor metadata exceeds the source budget, the SQLite export keeps
the transcript steps and reports the count in `omittedExecutorRecords` and
in the Markdown notice. Background implicit trajectories use another schema.

JSON stores that distinction under `agyReader.offline` (version 1), with the
snapshot profile and digest. Declared source-only records retain their bytes,
locations, counts and hashes under `sourceOnlyFields`. There is no
`agyReader.completeness` record. Markdown has a visible offline notice. These
exports do not change the sync/cache verification rules or profile identifiers.

See the [offline export usage](offline-export.md) for WAL handling,
output protection and scope. An opt-in regression test compares direct exports
with an independently captured agy 1.4.4 audit-sweep corpus:

```bash
AGY_READER_OFFLINE_MANIFEST=/private/sweep/manifest.json \
AGY_READER_OFFLINE_SOURCES=/private/conversations \
  go test ./internal/cli -run '^TestExportOfflineCorpus$' -count=1 -v
```

The test checks every SQLite source's profile and digest against the manifest,
then compares the entire parsed JSON after removing reader provenance and making
an omitted empty `steps` array explicit. It compares Markdown rendered from the
saved daemon JSON with the command output, excluding only the generation time
and offline notice. Both sides render only the selected session.

The [agy 1.4.4 comparison record](compatibility/agy-1.4.4-offline-export.md)
records the corpus coverage and representation differences.

## agy 1.5.5 swarm and workspace results

The `tools155` suffix qualifies completed payload-free swarm status, models,
title, add and kill calls, board reads with either since or limit, message posts,
and swarm waits. Their arguments must match the retained tool call, and the
captured argument sets, result fields and status remain bounded. Swarm additions
currently qualify only the observed explicit `inherit` workspace. The wrapper,
text, output reference and rendering metadata are preserved unchanged.

Native subagent invocations additionally accept the observed `share` and
`branch` workspace selectors. One- and two-child list/kill payloads require
ordered matching unique IDs and states; list indices must be -1, kill indices
absent, and kill arguments must match every returned ID. The empty native task
list adds only its action metadata. Plain skill frontmatter may follow the two
valid RFC3339 timestamp lines captured in 1.5.5; extraction still uses saved
numbered content and keeps the original output intact. Other timestamp-prefixed
frontmatter forms remain unqualified. Image reads may also follow those two
valid RFC3339 timestamp lines, matching either the stored media MIME type or
the qualified downscaled PNG-to-JPEG pair while preserving the complete
timestamped result text in the native `VIEW_FILE` step.

These mappings need no embedded descriptor changes and no source-only
exemptions. Existing attestations require reverification. All four captured
release scenarios pass source/full/default comparison, offline export, sync and
attestation validation. See the [1.5.5 compatibility report](compatibility/agy-1.5.5.md)
for exact coverage and the ten unchanged historical source/RPC mismatches.


## agy 1.5.6 swarm and hook-free command results

The `tools156` profile qualifies the captured hook-free canceled background
command: render-only result, task with background timestamp, completion time,
pending/running/canceled history, 5000 ms wait and no bypass argument. Other
hook-free cancellation combinations remain unsupported; historical one-allow
hook mappings retain their bounds. Full-source equality precedes projection.

Completed swarm calls now accept explicit worker/coordinator model changes,
omitted model/workspace defaults, `share` and `branch` workspaces, positive
canonical `n`, nonempty string task lists, and member-name `fork` selectors.
`n` and `tasks` together remain unsupported. Completed board calls additionally
accept no arguments, since/limit together, a single sequence ID, status with a
limit, and waits with either boolean mention filter. The complete generic
wrapper remains unchanged. Captured mid-turn model-switch and coordinator-fork
errors, and the copied canceled coordinator-fork step, have separate bounded
rules. Other errors, statuses and wrapper fields fail closed.

Empty file reads may carry two valid RFC3339 timestamp lines before exactly
`File is empty`; all zero-count and zero-range guards remain. Timestamped
folded `>-` skill descriptions use the saved numbered frontmatter. Both keep
the entire original text. Later sections add timestamped literal descriptions
and the `skillquoted1530` forms; other timestamped non-plain skill layouts
remain unqualified.

Multi-worker rendering uses the returned parallel names/ID arrays, with unique
nonempty IDs, matching requested count, and ordered `<name>-1`, `<name>-2`, etc.
It only places already-resolved children. Failed or malformed additions do not
supply placement IDs, and unmatched children remain visible. Existing
attestations require reverification under this profile. See the
[1.5.6 qualification report](compatibility/agy-1.5.6.md) for native coverage,
remaining refusals and exercise limits.


## Retained agy 1.5.6 conversations

The `retained156` suffix qualifies the captured canceled cron schedules. They
finish with `DONE`, mode `cron`, outcome `cancelled`, a positive iteration
count, and daemon task details with a background timestamp. Their retained
call repeats `CronExpression`, `Prompt` and `IsDaemon=true`. The daemon adds
mode, outcome and iteration metadata while preserving the entire wrapper.
Historical canceled timers keep their existing mapping.

Board reads also accept `status=true` alone and nonempty lists of unique,
positive sequence IDs. Timestamped folded skill frontmatter may end with the
captured `disable-slash-command: true` flag. The reader keeps that flag in the
saved content and derives only the displayed name and description. Other
extra frontmatter remains unqualified.

File tools admit explicit `Append=false` on captured creates, paired artifact
metadata on edits with feedback disabled, and artifact overwrites without
metadata. Every admitted metadata argument repeats the saved payload and call.
Completed commands admit the captured `IsDaemon=true`, 1000 ms wait and absent
task. Canceled daemon commands require both argument and task flags, completed
pending/running/canceled history, a 1000 ms wait, one allowing hook and no
bypass argument. These mappings preserve task records and add no exit code to
a canceled command.

### Declared source-only legacy model choices

The `legacychoices156` suffix supports two complete RPC representations of
historical subagent model choices. When RPC retains `SubagentModelOption.name`
and `.model`, the reader requires exact equality and records ordinary verified
evidence. When RPC omits both fields, it may match the source-derived
representation described here, with explicit source-only evidence.

The authenticated agy 1.5.0 snapshot declares field 1 as `string name` and
field 2 as `ModelCatalogKey model`. The authenticated 1.5.6 and 1.5.7 snapshots reserve
both numbers and names. All ten historical full-source mismatches reproduced
under a fresh 1.5.6 daemon are these omissions. No other difference is allowed
by this declaration.

Only these locations qualify, with list indices recorded for each occurrence:

- `generator_metadata[].planner_config.tool_config.invoke_subagent.model_options.options[]`
- `executor_metadatas[].cascade_config.planner_config.tool_config.invoke_subagent.model_options.options[]`

A legacy option must contain a nonempty name and a model with a nonempty
`model_name`. It may additionally contain a description. The model may carry
only `model_name` and `thinking_level`. Newer `inherit` and `named_model`
options remain fully compared. Static configurations, user configurations,
other nested locations, partial legacy pairs and unknown stored fields gain
no allowance.

The alternative removes only the two declared fields from a cloned source.
It leaves option order, descriptions, newer choices and every other field in
the full comparison. Fields are never removed from incoming RPC data. A
partial omission or an altered retained value cannot match either complete
representation.

The source digest still covers the complete normalized stored trajectory.
Two `SourceOnlyField` records preserve the retired values under paths ending
in `SubagentModelOption#1/wire2` and `SubagentModelOption#2/wire2`. Each
occurrence records its exact indexed location. Its payload is the UTF-8 name
or deterministic protobuf encoding of `ModelCatalogKey`; the record digest
covers concatenated field encodings with tags and lengths. These are canonical
encodings of known stored values. Offline export keeps the same records under
`agyReader.offline.sourceOnlyFields`.

New attestations and doctor distinguish these ten conversations as verified
with source-only fields. Cached checks compare the source digest, complete
source-only records and their matching presentation. An omitted, altered or
forged record fails. Prior attestations require reverification under the new
profile. The fix verified all 500 copied CLI sources, with 490 ordinary
verifications and ten source-only verifications. All 26 prior refusals pass
native full/default comparison, exact offline output comparison, isolated sync
and serialized-attestation validation.

The same 500 sources also pass fresh agy 1.5.7 full/default RPC qualification.
See the [1.5.7 verification report](compatibility/agy-1.5.7.md).


## agy 1.5.7 runtime follow-up

The `runtime157` profile extension qualifies the runtime forms documented in
[the 1.5.7 report](compatibility/agy-1.5.7.md). Modern task-input payloads must
repeat their input and task identity in the saved call. Strict command/edit
approvals retain both permission records and require one matching grant and
allowing interaction. Canceled path-only reads, hook-free prompt cancellations,
user-rule command denials and explicit prompted rejections are separately
bounded. Running wrappers remain intact; reloaded background commands require
the captured pending/running history, task details and no completion timestamp.
Cron cancellation supports zero iterations and the captured payload-free reload
form. Swarm model enumeration accepts its explicit `all=true` argument. Modern
append writes preserve their explicit argument while displaying the payload's
overwrite result. Full raw equality still covers every projected-away field.

The descriptor overlay adds only field 5 `template_overrides` and its nested
`TemplateOverridesEntry` to `exa.cortex_pb.PromptSectionCustomizationConfig`.
Both declarations come from the authenticated 1.5.7 closure, decompressed
SHA-256 `f3de51c7f2a7317d073cabcea13cd42a7f7f1adf3986c3bf5b3f07035b120d46`.
The generator pins the preceding bundle and snapshot, preserves all historical
definitions, loads the resulting descriptor pool and publishes atomically.
The template map participates in ordinary full/default comparison in generator
and executor metadata. Its entries get the same strict pre-decoding wire
checks as the earlier qualified maps; duplicate keys and unknown entry members
cannot disappear during decoding. No source-only rule changed.

The `runtime157` intermediate compressed bundle is 138,560 bytes, SHA-256
`2ce6f4cebef928bca35f94365bf9abaf14067fc9ab841bf6eed2d001b58f25ab`;
its decompressed descriptor SHA-256 is
`e603b335cff88609a63b131cf92491c8af64f9c402e8282d967b060d61a6336a`.
The configuration intermediates in the overlay chain above are reproduced with:

```sh
python3 internal/completeness/generate_config157.py \
  /tmp/schema-tools156.pb.gz /tmp/schema-runtime157.pb.gz
python3 internal/completeness/generate_planexecute157.py \
  /tmp/schema-runtime157.pb.gz /tmp/schema-planexecute157.pb.gz
```

### Plan/execute planner configuration

The `planexecute157` profile extension retains `CascadePlannerConfig` field 60
`plan_execute_config` and its `PlanExecuteConfig` message, copied from the
same authenticated agy 1.5.7 closure as `runtime157`. The nested optional
`execution_model` enum uses the existing historical `Model` definition; no
other fields, model values or historical declarations change.

This setting can occur in both generator and executor metadata. Previously,
either occurrence stopped offline export with `unknown persisted protobuf
fields`. Both now participate in ordinary full/default comparison and remain
in offline JSON, including explicit zero-value presence. No source-only
allowance or new step projection is introduced. The profile changes so saved
attestations must be verified again.

The generator authenticates the prior uncompressed descriptor bundle with
SHA-256 `e603b335cff88609a63b131cf92491c8af64f9c402e8282d967b060d61a6336a`
and the source closure with SHA-256
`f3de51c7f2a7317d073cabcea13cd42a7f7f1adf3986c3bf5b3f07035b120d46`.
Maintenance tests reproduce the bundle and require exactly this two-declaration
addition. Synthetic SQLite tests check both metadata locations, absent and
explicit-zero execution models, full/default equality, rejection of changes
and omissions, and lossless offline export. Unknown fields, unsupported enum
values and incorrect wire types still fail closed.

A private copy of the reported native database exports both persisted steps
as JSON and Markdown after the addition. No native RPC comparison was available
because daemon discovery failed during this investigation; this result proves
offline export, not native full/default RPC qualification for the new setting.

The resulting compressed bundle is 138,615 bytes, SHA-256
`a98ccbf848a2ec82dd489484dfdbf9684c171014d366c6a1db8fbb3d41bff0ec`;
its decompressed descriptor SHA-256 is
`f05ed42c8ceb5eea6cb003f354b1fffbe8f4169cdce2a297049849624bde4680`.


## agy 1.5.8 storage and tool follow-up

The `tools158` profile suffix qualifies absent redundant render/permission
columns and zero generator-size markers observed on native 1.5.8 sources. The
complete persisted payload still supplies the content and must match full RPC
before presentation can be verified. Populated duplicate columns must agree;
unknown fields, malformed bytes and other size markers remain refused.

The authenticated overlay adds only `DefineSubagent.description` (field 4),
`DefineSubagent.agent_config` (field 5), and `McpTool` from the verified
[1.5.8 snapshot](../artifacts/proto-snapshots/agy-1.5.8-9db59b637110/snapshot.json).
The removed historical `DefineSubagent.tool_names` and `agent_path` fields stay
in the decoder; the new projection does not admit them. No whole-release
replacement or new source-only allowance is used. `generate_tools158.py`
checks the prior uncompressed bundle hash
`f05ed42c8ceb5eea6cb003f354b1fffbe8f4169cdce2a297049849624bde4680`
and snapshot closure hash
`82b4b9b0d3949c99528ab0d597bd2e82a0956cea9617c61b115ab8f996b66250`.
The resulting bundle has 138,787 compressed bytes, SHA-256
`baa0efc42f14d2187a785414ebb348a5bc0763bf3c458d4ad5dc1acfc87910d1`;
its decompressed SHA-256 is
`6708a33891214c32c2a4b85fab1c93e2974cc25e69038d488e369414f700f799`.
The generator tests strip exactly this overlay and reproduce the historical
bundle, including every old declaration.

`DefineSubagent` remains generic. The reader derives the daemon's lowercase
`definition` argument and result name metadata from the saved PascalCase
arguments; its complete agent configuration remains in both comparisons.
Modern completed MCP string results become native `MCP_TOOL` steps. Server,
tool, argument JSON and call identity must match the payload. An approval must
contain both the grant and completed interaction for that exact `mcp` resource,
with an effective-grant trigger and an allowing answer; both records stay on
the projected step. A user-rule denial stays generic and must match the
captured resource-specific error.

The audit transcript also qualifies resultless missing-file reads, an inverted
line range whose error repeats both arguments, a hook JSON decode failure,
and a completed hook-free background cancellation with a 10000 ms wait. Each
projection preserves the stored error, metadata and task details. Other
unobserved outcomes remain refused. See the [1.5.8 report](compatibility/agy-1.5.8.md)
for native coverage and the known historical board-post exception.

## agy 1.5.9 workflows and plan tools

The `workflow159` profile adds `ToolSourceMetadata.title` (string field 4)
from the authenticated [1.5.9 snapshot](../artifacts/proto-snapshots/agy-1.5.9-39816d49d5ab/snapshot.json).
Four native workflow children persist this field. The generator pins the
previous uncompressed bundle hash
`6708a33891214c32c2a4b85fab1c93e2974cc25e69038d488e369414f700f799`
and snapshot closure hash
`2134e03f83ba5d97a3fd8b5fa7574154be0cb71294e373a90a5cad3fd7e481d2`.
It preserves every historical declaration. The other unexercised 1.5.9
additions are not admitted, and no source-only allowance changes.

Completed `enter_plan_mode` and `exit_plan_mode` retain their generic wrapper,
one `reason` or `plan` argument, and timestamped result. Completed inline and
file-based `run_workflow` calls also stay generic, including their entire
script, arguments, output URI and nested render information. The captured
workflow execution error retains equal short/full error text and a result
containing only render information. Arguments must match the recorded tool
call. Other statuses, permission/task records, result metadata and payloads
remain unsupported. The captured wait value is 10000 ms; different values
remain unsupported. Full source equality and default presentation equality
are both required. Earlier attestations require reverification.

Workflow children identify their immediate parent through
`metadata.sourceMetadata.tool`. Relationship reconciliation and Markdown
placement require its conversation ID, step index, call ID, tool name and
argument JSON to match the parent's completed workflow call. The root
conversation ID and IDs in log text establish no relationship. Conflicting
native pointers remain unresolved. Multi-turn workers retain all their turns
under one child conversation. See the [1.5.9 report](compatibility/agy-1.5.9.md)
for qualification and limits.

## agy 1.5.10 timers and PDF reads

The `schedule1510` profile adds `Schedule.fire_time` (Timestamp field 5)
and its import from the authenticated
[1.5.10 snapshot](../artifacts/proto-snapshots/agy-1.5.10-20d6f74672ce/snapshot.json).
The overlay preserves historical declarations. Earlier attestations require
reverification, and the existing source-only fields policy still applies.

The captured running timer keeps its task details, render information and
countdown timestamp. The ordinary RPC adds `mode` to the generic result
metadata. Cancelled and naturally fired timers finish with status `DONE`.
Their payload drops the countdown and carries the outcome, which the ordinary
RPC repeats in result metadata. The older `CANCELED` timer and cancelled cron
projections remain supported. These rules require equality with the stored
step and the full and ordinary RPC responses.

A completed `read_file` with one inline `application/pdf` item projects to
`VIEW_FILE`. The path repeats the recorded call, the result text identifies
the MIME type, and the stored byte count matches the inline data. The projected
step preserves the filename, full byte sequence and MIME type. Markdown names
the media and reports its size. See the [1.5.10 audit](compatibility/agy-1.5.10.md)
for the native evidence and its limits.

The `policy1510` profile adds `PolicyGuardianConfig.deployment` (string
field 15), `enable_irreversible_vetting` (optional boolean field 18), and
`enable_reversibility_adjudication` (optional boolean field 19). The fields
occur together in a stored command assessor configuration in executor
metadata. The full and ordinary responses preserve all three, including
explicit boolean presence. SQLite verification and offline JSON retain
them under the same equality rules as the surrounding metadata.

### Partial responses and verified transcripts

When agy reports more records than it returned, the reader resumes each short
list at its returned length. Verification still compares the assembled full
and presented responses with SQLite. An empty page before the advertised end,
a count overrun, or a content mismatch prevents verified publication.

For SQLite sessions whose executor metadata would exceed the cumulative
64 MiB source budget, sync can publish a smaller representation. A
`verified-transcript-v1` attestation covers the header, steps, generator
metadata, parent references, and battle-mode records. The sidecar omits
`executorMetadatas` and records the number excluded in
`agyReader.completeness.omittedExecutorMetadata`. Changes confined to those
omitted payloads are outside its digest. Both daemon envelopes must report the
source counts, and the reader checks the source again before publication.
Doctor counts these transcripts separately. Watch saves nothing more, so that no
transcript waits for a longer check.

`agy-reader --sync ID` and `audit-sweep` also check the omitted records. They
save the transcript first. Then they compare every record with agy, one at a time
to keep memory low, under the same rules as in a smaller session. When all of them
match, the attestation becomes `verified-transcript-executors-v1`. Its `executors`
block keeps the SHA-256 of each record's stored bytes and one digest over all of
them in order, which `sourceDigest` includes. `doctor` and the audit commands read
the stored bytes again, so they notice a change in a single record, and count an
unchanged session as fully checked. `doctor`, the sync message and `audit-qualify`
name the command for a session that has not been checked.

Reading the stored bytes again may take 15 seconds. On slower storage the session is
reported as not checked in time, which says nothing about a change: run the same
command again.

The records themselves are not in the sidecar: why a turn ended early, the
settings each turn ran with, and the customizations it loaded. They stay in the
session database. If agy deletes that, the digests can prove a record found
elsewhere, but cannot restore one.

When the comparison fails, the transcript stays as it was saved, and an
`executorCheck` block and the message say why. `doctor` and `audit-qualify` repeat
that reason beside the command. `--sync` allows the comparison 5 minutes, and
`audit-sweep` the time in `--timeout`. A session that changes meanwhile has to be
checked again, so run the command when it is not in use. After the comparison the
reader reads the transcript and every record once more, and directly before it saves
the result it looks whether the database files were written to since. Only a write
in the instant between that look and the saving goes unnoticed; the next `doctor`
or `audit-qualify` finds it. A record with a
[source-only field](#source-only-bytes-in-the-comparison-and-the-attestation)
fails the comparison, since agy never sends that field. Records over a limit (4 MiB
for one, 512 MiB or 10,000 records in total) are not compared.

Watch leaves a fully checked sidecar alone until the transcript changes. It then
saves the new transcript, which is no longer fully checked, and keeps the digests of
the last comparison in `comparedExecutors`, so that the next `--sync` asks agy only
for records from the first new or changed one on. That block says nothing about the
records stored now. Watch does not notice a change in executor metadata alone.

A reader from before this check accepts a `verified-transcript-v1` sidecar as its
own, whichever blocks it has, and replaces a `verified-transcript-executors-v1` one
with its own transcript. Full-source exports, such as `audit-sweep --save-full`,
still need a session within the budget.

The `boardpost157` rule covers a failed, resultless `post_message` from a killed
swarm member. The stored text argument and tool call must agree, and the short
and full errors must name the same member. The daemon retains the whole step.

The `killall1512` profile verifies the observed single-child `kill_all`
result against the child's identity in both persisted result lists. The
presented action and both ID strings must match.

### agy 1.5.13 model features and trajectory fields

The `features1513` overlay preserves explicit false values for all 27
`ModelFeatures` booleans whose presence changed in 1.5.13. A custom-model
session with thinking and tool calls disabled lost both values in offline
export under the preceding profile. The new profile distinguishes each
disabled flag from an absent flag.

The overlay also copies the release's six added trajectory and configuration
fields, the interaction-mode enum, and the CLI settings message with its
agent-mode enum dependency. The generator test compares these declarations
to the verified snapshot. The historical base and source-only rules still
apply. New descriptor coverage does not by itself qualify a tool projection.

### agy 1.5.14 plan mode and tool settings

The `config1514` overlay retains the plan-mode enum value, response language,
customization scope and inheritance, tool summaries, sandbox proxy RPC settings,
and policy guardian checks. See the [release audit](compatibility/agy-1.5.14.md)
for transcript verification and coverage.

### agy 1.5.15 directory snapshots and Orchestrator

The `snapshot1515` overlay adds `SnapshotMetadata.x20_directory` (field 7),
its `artifact_dir_snapshot` oneof, and the `X20DirectorySnapshot` message from
the [verified 1.5.15 snapshot](../artifacts/proto-snapshots/agy-1.5.15-7b004d26c3fd/snapshot.json).
The path and timestamp are decoded and compared as ordinary metadata. The
overlay also decodes the optional `DefaultAgentConfig.plan_execute` flag
(field 6) carried by the two Orchestrator conversations in the audit. Older
declarations in the reader’s schema are preserved.

### agy 1.5.9 sandbox allowlist spelling

The `sandboxhosts159` profile suffix accepts agy 1.5.9's original JSON names
(`allowedHosts` and `allowed_hosts`) for `exa.cortex_pb.SidecarSandboxConfig`
field 5 during RPC JSON verification and attestation rechecks. Both 1.5.9 and
1.5.10–1.5.14 encode field 5 on the wire identically, so SQLite decoding is
unchanged and offline JSON export retains the canonical `allowedHttpHosts` name.
Conflicting field-5 spellings or combining `allowedHosts` with 1.5.14
`allowedRpcs` returns `unknown`, and earlier attestations require
reverification.

### Duplicate JSON object keys

The `uniquejson` profile suffix refuses duplicate JSON object keys during
daemon response assembly (including paginated continuations), RPC decoding,
and attestation checks. Sidecar refreshes drop malformed duplicate-key
`agyReader` blocks so sync can repair them in place, and earlier attestations
require reverification.

The `steps1516` overlay decodes structured GenAI steps in chat prompts
(field 28) and planner responses (field 21). It also decodes policy coverage
in field 25 of `PolicyGuardianConfig`. The historical decoder retains its
historical media fields and includes the release content descriptor
used by structured steps, including named document attachments. The existing
restriction on the BASH code-execution enum still applies. Unknown nested fields still prevent verification.

Completed `update_steps` checklist updates have the same generic step in
the native record and both RPC responses. The reader checks the saved and
called arguments, the timestamped result (or, from agy 1.5.25, the bare
`OK` under `checklist1525`), and the hidden checklist render
fields before comparing the complete record. The release exercise covered
pending, in-progress and done entries.

### agy 1.5.17 command environments and notification timeouts

The `config1517` overlay decodes the environment map in
`RunCommandToolConfig`, model icon details, and new guardian settings and
coverage areas. It copies their declarations from the [verified 1.5.17
snapshot](../artifacts/proto-snapshots/agy-1.5.17-f3f384bd2c15/snapshot.json).
The closure SHA-256 is
`6adfd4ce8a28380ce9ce091f54d0f89d99df48af0b3127d3c5f8dc8c7d2c54e0`.
Reapplying the overlays to the historical base produces a 146,110-byte
compressed decoder schema with SHA-256
`5de3bfff7a85fa54a82d25e7c761190e778bce88468ec1f46ab4db4850ad27cd`.

In the [release exercise](compatibility/agy-1.5.17.md), the stored tool call
retained `NotificationTimeoutSeconds`. The ordinary RPC response kept the
argument in the call metadata. A command that outlasted its timeout also
produced two separate task notifications. The first said it was still running,
and the second reported its exit code and output. A foreground command that
finished before its timeout produced neither notification. Completed timed
commands must retain their saved wait in the ordinary response. In strict
mode the reader also checks the matching grant and approval, or the recorded
denial for a command that never ran. A running background command remains a
generic step. After an explicit cancellation or a daemon restart, its ordinary
response shows a canceled command with the saved task details and no exit code.

### agy 1.5.18 subagent checkpoints

The `subagents1518` overlay retains the optional `running` field on each
subagent snapshot in a checkpoint. Offline JSON preserves an explicit
`false` as well as `true`. Older checkpoints can omit the field. Strict
sync checks the stored value and its presence against both daemon responses.
The field declaration comes from the [verified 1.5.18 snapshot](../artifacts/proto-snapshots/agy-1.5.18-7c96ad8c944c/snapshot.json).

In the [release exercise](compatibility/agy-1.5.18.md), a child finished
its task before the parent conversation was compacted. The checkpoint in
SQLite explicitly stored `running: false`. The previous reader refused to
export the parent after compaction because it encountered an unknown field.

## T3 Code Antigravity ACP sessions (agy 1.5.16)

T3 Code runs the Antigravity 1.5.16 language server as `antigravity acp` and
answers its permission prompts over ACP. Its sessions use the CLI's SQLite
format, but every command, file edit and MCP call keeps both permission records
(`permissions` and `completed_interactions`) on the generic wrapper, with
triggers no earlier capture used. The `acp1516` profile suffix qualifies only
the shapes observed in five idle T3 Code conversations (375 steps), where the
SQLite source, the full unhydrated RPC and the ordinary RPC agreed. The
ordinary RPC keeps both records on the presented step unchanged, so they stay
on the projected step and are compared in full.

Every qualified record has one allowing grant whose action and target repeat
its resource, and one completed request for the same resource, answered with
`allow` and an empty `persist_grants`, whose response names its trajectory. A
persist suggestion is either `SUGGESTED` with a pattern, `BLOCKED` without one
(commands only), or absent together with its pattern. The wrapper arguments
must equal the retained tool call, because the projections drop them.

- **Commands** (`run_command` with a `RunCommand` payload): trigger
  `TYPE_DEFAULT_FALLBACK` with no detail, action `command`, target the payload's
  command line, and the payload's shell named in the request. The arguments
  are exactly `CommandLine`, `WaitMsBeforeAsync` and `toolSummary`. The step
  projects to `RUN_COMMAND` as other completed commands do, blocking only
  without task details. Offline export also accepts an explicit `IsDaemon: false`
  and preserves the boolean in the saved tool call. Strict verification still
  returns `Unknown` for this four-argument form.
- **Canceled background commands** (no payload, render-only result): the same
  approval, a 10000 ms wait, task details with a background time, a completion
  time, no hook results, the builtin source, and the history pending, running,
  waiting, running, canceled. The step projects to `RUN_COMMAND` with the
  command and empty output.
- **File edits** (`edit_file` and `write_file` with a `FileEdit` payload):
  trigger `TYPE_DEFAULT_GRANT` with detail exactly `write_file(/)`, action
  `write_file`, target the payload path, and no shell. The existing `CODE_ACTION`
  mappings for edits, creates and overwrites apply unchanged. A `write_file`
  wrapper may carry these records only with a `FileEdit` payload.
- **Failed edits** (`edit_file`, `ERROR`, render-only result, an error repeating
  one message): the same approval and exactly `Path`, `Target` and
  `Replacement`. The step projects to the argument-built `CODE_ACTION` used for
  other failed edits.
- **MCP calls** (`mcp_<server>_<tool>`, no payload): they stay generic. The
  grant's target `<server>/<tool>` must rebuild the tool name, the trigger is
  `TYPE_DEFAULT_FALLBACK` with no detail, and the request holds only the
  resource, the description `Run <tool> from MCP server <server>` and the
  trigger. A completed call keeps a timestamped result, output URI and render
  information; a failed call keeps only render information and an error that
  repeats one message. Every observed call carried `toolSummary`.

Other triggers, details, answers, persist combinations, statuses and argument
sets remain unknown. No schema definition or source-only allowance was added.
Synthetic regression fixtures are in `internal/completeness/testdata/acp1516`.
Earlier attestations require reverification under this profile.

### T3 Code tool results in agy 1.5.18

The `acptools1518` profile covers three additional tool records observed in
four T3 Code conversations. Each was checked against SQLite, the daemon's
full response and its ordinary response.

- An approved `read_file` of a missing file becomes a file-view error.
  The permission request, grant and rendered file link must identify the
  requested path. The ordinary step retains the approval and the error.
- An approved background command can include `NotificationTimeoutSeconds`.
  While it runs, the ordinary response keeps the generic step, including
  progress and the transition through waiting for approval. Once it finishes,
  the command step carries its saved wait and completion details. If output
  changes between the SQLite and daemon reads, the comparison still fails.
- A completed `search_web` can carry a typed `SearchWeb` result. The decoder
  takes its declaration from the verified 1.5.18 schema. For the observed
  query-only Gemini searches, the ordinary step retains the query, documents,
  summary and provider and marks the search type as web.

Existing sidecars require verification under the new profile. Offline export
reconstructs the same tool steps from SQLite.

### Agent message origins in agy 1.5.19

The `messages1519` profile preserves the origin of a message exchanged with
a subagent. Both the parent and child transcripts in the release exercise
stored the sending conversation, source step index, root conversation and
content kind in `systemMessage.agentMessage.sourceMetadata`. The step index
is optional. An explicitly stored zero denotes the first step.

These four declarations already existed in agy 1.5.18. The 1.5.19 schema
also adds `backgroundTaskIdleNudgeSeconds`, which the child stored in its
executor configuration. The reader takes these five fields and the content
kind enum from the [verified 1.5.19 schema](../artifacts/proto-snapshots/agy-1.5.19-1030610322de/snapshot.json).
Strict sync compares their saved values, and offline JSON retains them.

### Model safety signals in agy 1.5.23

The `safety1523` profile retains the safety verdicts that agy 1.5.23 saved on
model responses. In the release exercise, three planner responses of a
conversation forked through `agy acp` stored `Step.custom_extensions` with
the `exa.cortex_pb.safety_signals` extension (field 113). Each held one
introspection verdict with a classifier name, label and verdict. The daemon
returned the same value under `"[exa.cortex_pb.safety_signals]"` in both full
and ordinary RPC. No earlier conversation in the store used
`custom_extensions` at all.

The extension and its `SafetySignals` message already existed in agy 1.5.22
but sit outside the trajectory closure. The reader takes the extension file
and `SafetySignals`, with its nested results and verdict enums, from the
binary's complete descriptor set in the
[verified 1.5.23 schema](../artifacts/proto-snapshots/agy-1.5.23-df8abb2cbdec/snapshot.json).
`GenerateContentResponse` and its `Metadata` are kept only as empty
namespaces, and an `Any` payload of either type is refused rather than
decoded without its fields. RPC validation now also checks enum names inside a declared
extension key. Strict sync compares the saved verdicts, and offline JSON
retains them. Any other extension remains unknown.

### Customization scope and plan-mode results in agy 1.5.24

The `scope1524` profile retains the customization scope that agy 1.5.24
saves on every loaded customization. In the release exercise, each of the
162 `ExecutorMetadata.loaded_customizations.customizations` entries stored
`LoadedCustomization.customization_scope` (field 10, enum
`CustomizationScope`) with value 1 (`CUSTOMIZATION_SCOPE_USER_GLOBAL`). Both
RPC verbosities returned it as `customizationScope`. The reader takes the
field from the
[verified 1.5.24 schema](../artifacts/proto-snapshots/agy-1.5.24-4ac9bb6eb481/snapshot.json);
the enum was already declared. Strict sync compares the saved scope, and
offline JSON retains it. The release also adds `Status` values 5
(`STATUS_FORCE_DISABLED`) and 6 (`STATUS_DEMOTED`) to the same message. No
conversation stored them, so they remain unsupported.

The same profile declares presence for `CortexStepPlannerResponse.raw_thinking`
(field 16) and `ChatMessagePrompt.raw_thinking` (field 17), which agy 1.5.24
made `optional`. An explicitly empty raw-thinking string is now kept in offline
JSON and compared in strict sync, instead of decoding as absent. No conversation
in the audited corpus stored either field, and no daemon response presented
`rawThinking`.

The `plans1524` profile accepts completed `enter_plan_mode` and
`exit_plan_mode` calls whose saved result is only `Plan mode is on.` or
`Plan mode is off.`. Earlier releases saved the same text after
`Created At` and `Completed At` lines; agy 1.5.24 saved one `enter_plan_mode`
and three `exit_plan_mode` results without them, and both RPC verbosities
returned the bare text. Every other condition of the `workflow159` rule
still applies, and a single timestamp line or any other text is refused.

### Timestamped partial skill reads in Antigravity desktop 2.38.0

The `skillpartial238` profile derives the skill name and description from a
timestamped skill read cut at the byte limit, when the description is a
folded (`>-`) block. Three desktop conversations, one created under 2.38.0
and two under the build before it, read the same 771-line skill this way:
two timestamp lines, the header `Partial read (lines 1-771 of 771)` and a
folded description. The daemon presented `skillMetadata` for each, and the
reader, which refused that combination, reported the presentation as
different. That profile refused a timestamped partial read with any other
description form; `skillfrontmatter164` accepts them.

Any partial read, timestamped or not, now yields skill metadata only when its
header shows a byte window starting at zero (`Showing bytes 0-`). A window
that starts later can begin partway through the first line, where a `---`
need not open frontmatter. The closing `---` must also come before the last
line of the window the header names (`lines 1-K`), and the next numbered
line must be present, since the byte limit can cut the text short at any
line. Every partial skill read in the audited corpora started
at byte zero and closed its frontmatter well before the end of its window.

### Image intrinsic metadata, canceled commands, and failed calls in agy 1.5.23 and desktop 2.38.0

The `media1524` overlay adds `exa.codeium_common_pb.MediaIntrinsicMetadata` and
`Media.intrinsic_metadata` (field 23) from the verified 1.5.24 snapshot
(matching the 1.5.23 declarations). Image reads carrying `intrinsic_metadata`
are qualified when they record `size_bytes` equal to the stored `inline_data`
length and positive `width_px` and `height_px`. Unobserved `sha256`,
`page_count`, and `duration` fields on `read_file`, and `intrinsic_metadata` on
inline PDF reads, remain refused. Prompt media entries in `generator_metadata`
preserve and compare `intrinsicMetadata` identically in both RPC verbosities.

The `canceledcmd1523`, `invalidsummary1523`, `canceledread238`, `mcperror1523`,
and `desktopcmd238` suffixes qualify the remaining shapes observed across the
Dec 3 CLI 1.5.23 conversations and Antigravity desktop 2.38.0 (and earlier
desktop) transcripts:

- Canceled `run_command` steps storing a `RunCommand` payload (`exit_code` -1,
  non-empty `command_line`, `cwd`, `shell_name`, builtin `tool_source`, empty
  hooks, `completed_at`, and `PENDING -> RUNNING -> CANCELED` transitions)
  project to `RUN_COMMAND` with `wait_ms_before_async`, retaining optional
  `task_details` (including `progress` and `is_daemon` paired with `IsDaemon:
  true`), `BypassSandbox: true` (requiring `ran_in_sandbox=false`), and positive
  `NotificationTimeoutSeconds`.
- Completed (`DONE`) `BypassSandbox: true` commands accept positive
  `NotificationTimeoutSeconds` with `WaitMsBeforeAsync: 10000` in both
  foreground and background, and 5000 ms `BypassSandbox: true`, `IsDaemon: true`
  commands (foreground or backgrounded with `task_details.is_daemon=true`) keep
  `wait_ms_before_async: 5000`. Fired `schedule` timers (`DONE`, `outcome:
  "fired"`) may omit `TimerCondition` when `DurationSeconds` is a positive
  integer and `Prompt` is non-empty.
- Modern 2-argument `INVALID` `run_command` calls omitting `toolSummary`
  (`CommandLine` and numeric `WaitMsBeforeAsync` with `completed_at`) stay
  generic.
- Canceled `read_file` steps (`PENDING -> RUNNING -> WAITING -> RUNNING ->
  CANCELED` with `completed_at`) accept a single `{decision: "auto_approve"}`
  pre-tool hook result alongside hook-free canceled reads.
- Failed `call_mcp_tool` steps (`status: ERROR`) whose `McpTool` payload
  carries a non-empty `result_string` equal to `error.short_error` project to
  `MCP_TOOL` (`ERROR`); failed `send_message` steps (`status: ERROR`) whose
  empty generic result reports `recipient "<id>" not found` stay generic.
- Desktop `run_command` steps also cover prompted timed background commands
  with `task_details`, one-time `PERMISSION_SCOPE_ONCE` command approvals
  matching the full command line, auto-approved 1000 ms timed background
  commands, and builtin 3-child `manage_subagents` `kill` calls.

### Conversion setting, checklist results and command prompts in agy 1.5.25

The `conversion1525` overlay declares
`TrajectoryConversionConfig.require_user_turn_before_context_role` (field 24,
`bool`) from the
[verified 1.5.25 schema](../artifacts/proto-snapshots/agy-1.5.25-f3eb9b40b736/snapshot.json).
In the release exercise every one of the four `ExecutorMetadata` records
stored it as `true` under `cascade_config.trajectory_conversion_config`, and
both RPC verbosities returned it as `requireUserTurnBeforeContextRole`.
Strict sync compares it, and offline JSON retains it. The release also
declares `CompletedInteraction.completed_at`, `PermissionInteraction` field 7
and `PermissionInteractionSpec` fields 12 and 13 for review bypasses,
`AgentConfig` field 5 and `SidecarConfig` field 14. No conversation stored
them, including three answered permission prompts, so they remain unknown.

The `checklist1525` rule accepts a completed `update_steps` result that is
only `OK`. agy 1.5.25 saved all seven checklist results of the exercise this
way, without the `Created At` and `Completed At` lines earlier releases wrote,
and both RPC verbosities returned the bare text. Every other condition of the
checklist rule still applies; any other bare text is refused.

Two `run_command` shapes from the release exercise's permission prompts are
qualified. Both are builtin, sandboxed calls (`BypassSandbox: false`) with
exactly `BypassSandbox`, `CommandLine`, `WaitMsBeforeAsync` `5000` and a
nonempty `toolSummary`, no pre-tool hook result, a
`PENDING -> RUNNING -> WAITING -> RUNNING` history, and one completed
`TYPE_DEFAULT_FALLBACK` request for the command whose response names the
step's own trajectory and index.

- `rejected1525`: the user answered "No, cancel". The wrapper ends `ERROR`
  with the "permission check failed for command ... user denied permission"
  error and an answer without `allow`. The ordinary response presents an
  unrun `RUN_COMMAND` without a working directory, as for earlier rejected
  prompts.
- `approval1525`: the user answered "Yes, and always allow in this
  conversation for commands that start with" the suggested pattern. The
  wrapper ends `DONE` with a `RunCommand` payload. The request suggests a
  pattern equal to the command's first word, the answer allows with exactly
  one persisted rule `command(<pattern>)`, and the step holds one allowing
  grant for that pattern. The ordinary response keeps both records on the
  `RUN_COMMAND` step and shows the 5000 ms wait.

A hook result, a bypassed sandbox, another wait, trigger, pattern, answer or
scope, or any other field stays unsupported.

### Error effects, questions and browser steps in agy 1.5.31 and desktop 2.40.1

The `desktop2401` overlay copies six declarations from the
[verified desktop 2.40.1 schema](../artifacts/proto-snapshots/ide-2.40.1-e5c07aebcdc2/snapshot.json).
The [1.5.31 CLI schema](../artifacts/proto-snapshots/agy-1.5.31-e7d3e36a732a/snapshot.json)
declares the error effect and compaction settings identically.

- `CortexStepErrorMessage.effect` (field 6) and its `ErrorEffect` enum. Both
  products save it on every error step, such as `ERROR_EFFECT_RETRY_TRANSIENT`
  for a request retried after a full server. agy has declared the field since
  1.5.28; a reader without it refused any conversation holding a saved value.
- `CheckpointConfig.step_compaction_config` (field 38) and
  `StepCompactionConfig`, saved in the executor record of a browser subagent.
- The `AskQuestion` and `WebviewBrowser` tool payloads.

Both RPC verbosities return the new fields, and strict sync compares them.

An `ask_question` call is presented as a native `ASK_QUESTION` step holding the
payload's questions. The presentation drops the call's arguments and result
text, so both must agree with the payload: question text, option order and
multi-select flags, then one `A1: ` line per question with the chosen options
and any written answer, or `User Skipped`. The saved request and reply must
name the same questions and the same step. Four states are qualified:
answered, skipped, cancelled (`user cancelled ask_question`) and still waiting
for an answer.

A `webview_browser` call keeps its whole wrapper in both verbosities. Qualified
calls are a finished script with its page text and PNG screenshots, and a call
refused because no window showed the conversation. A script may carry one
approved request: a visit remembered for the conversation, with its grant and
persisted rule, or a download approved once, which saves no grant.

The same profile covers eight smaller forms:

- `read_file` results holding one inline BMP or MP4, whose saved size equals the
  inline data. They are presented like PNG reads.
- `Duration: 2m14s` before a question's or timer's result. The value must be
  whole seconds, at least one, within a second of the step's saved run. A fired
  timer's result holds nothing else.
- Completed `BypassSandbox` commands with a notification timeout and a 500 or
  5000 ms wait. The presentation shows the wait the call asked for.
- A timed `BypassSandbox` background command with `IsDaemon: false` that was
  still running when agy stopped. Reopening the conversation marks it canceled,
  and the presentation shows the command without output.
- A timer cancelled by waiting messages, saved without timestamp lines.
- A skill read with a literal description, no blank line and no timestamps.
  The desktop presents its name and description as for a timestamped read.
- A `write_file` append to an existing artifact, with its metadata. It is
  presented as an overwrite, without the appended text.
- A `read_file` with only a path that a hook denied, presented without lines.

### Failed messages and running timed commands in agy 1.5.31

The `sendrunning1531` profile covers two forms found in live conversations just
after the 1.5.31 audit:

- A `send_message` to a recipient agy cannot find (`recipient "..." not found`),
  saved without a result and presented unchanged. The same failure with an
  empty result was already supported. Another error, argument, hook result or
  history stays refused.
- A background `BypassSandbox` command with a notification timeout and no
  `IsDaemon`. While it runs, both RPC verbosities keep the wrapper unchanged.
  If agy stops first, reopening the conversation marks the command canceled, and
  the presentation shows it without output, as for `IsDaemon: false` above.

### Source steps and saved attachments in agy 1.5.32

The `sources1532` overlay copies three declarations from the
[verified 1.5.32 schema](../artifacts/proto-snapshots/agy-1.5.32-810cd9232454/snapshot.json):

- `CortexStepMetadata.source_steps` (field 40) and its `SourceStep` message.
  agy saves the conversation and step that sent each message between a parent
  and its child, and the step that started a finished background task.
- `Media.source_uri` (field 25). agy now stores an image attached to a prompt
  as a file beside the conversation, and records where that file is instead of
  an inline copy. Earlier releases declared the field, but this is the first
  release seen to save it. Generator prompts and checkpoints repeat the record.

Both RPC verbosities return both fields, and strict sync compares them. The
reader does not open the attached file. Markdown links to it, so the image
itself is missing from a transcript once agy or the user deletes the file.
Every captured attachment saved the same path in `uri` and `source_uri`;
Markdown adds a `Source File` link only when they differ.

The release also declares an invocation mode, audio timing and orchestrator
model roles. No audited conversation saved them, so they remain unknown.

The same profile accepts one more timed command: a sandboxed `run_command` with
`NotificationTimeoutSeconds` and `IsDaemon: false` that went to the background
and finished, without an approval prompt. The presentation shows the wait the
call asked for, as it does without `IsDaemon`. The same call in the foreground
or after an approval was not observed and stays refused.

### Antigravity desktop step shapes that held sidecars back (agy-reader#yakm)

On 2026-12-08, 12 of 316 desktop sidecars held fewer steps than their
databases. The watcher had refused each conversation at one step it did not
recognize and held it until its source changed, so every later turn stayed
out of the sidecar. The `desktopyakm` profile qualifies five of those shapes.
Each was compared with the desktop daemon's ordinary response:

- A failed `edit_file` whose call carries an ordered `Edits` list instead of
  `Target` and `Replacement` ("no edits were applied; fix these and send all
  the edits again"). It is presented like a failed single edit: a
  `CODE_ACTION` with `isEdit` and the file URI, keeping the error and
  metadata. The retained call must hold exactly `Path` and a nonempty list of
  objects with only a string `Target` and `Replacement`.
- A missing-file `read_file` with `StartLine` `1` and no `EndLine`, presented
  without a line range; and one with a range starting past line one,
  presented zero-based (`200`–`420` became `start_line` 199 and `end_line`
  419). Another lone `StartLine`, or an end line of 1, stays refused.
- An `update_steps` checklist item with status `skipped`, rendered `[-]`. The
  step is presented unchanged.
- A timestamped, complete skill read whose literal (`|`) description has no
  blank line. The daemon presents its lines joined by line breaks with no
  final line break, as for the literal blocks with blank lines qualified
  earlier. Untimestamped or partial reads in this form stay refused.
- A `run_command` that could not start because its working directory was
  gone. The payload sets `exit_code_unknown` and has no exit code. The call
  holds exactly `CommandLine`, `WaitMsBeforeAsync` `5000` and `toolSummary`,
  with no hook result and a `PENDING -> RUNNING -> DONE` history, and after
  the two timestamp lines the result is exactly `Command failed to run:
  <cwd>: no such directory.`, a blank line, and `No output from the
  command.` The daemon presents the command with the 5000 ms wait and no exit
  code. The projection carries that wait itself, so the conversation-wide
  wait rule does not reach other commands. A payload with both fields, or any
  other wait or result text, is refused.

A conversation whose ordinary response omits the skill metadata for such a
literal read, while showing it for another skill read, verified before these
rules and still does: the comparison also tries the metadata derived without
the new literal form.

The last of those 12 conversations asked the user a question. The
`desktop2401` profile, described above, supports it.

### Retained tool-call argument types (agy-reader#jz9a)

A generic wrapper keeps every argument as text, so `"true"` in the wrapper
matches both the JSON boolean `true` and the string `"true"` in the retained
tool call (`metadata.toolCall.argumentsJson`). For the built-in tools below,
every step whose retained call carries one of these arguments must give it the
JSON type agy saves, or the conversation is refused, both when verifying and
in offline export. The tool is the retained call's name; the same argument
name under any other tool, including a caller-defined field of a structured
`finish` result, is not typed.

| Tool | Boolean | Number | Object | String |
| --- | --- | --- | --- | --- |
| `define_subagent` | `EnableMCPTools`, `EnableSubagentTools`, `EnableWriteTools` | | | |
| `read_file` | | `StartLine`, `EndLine` | | |
| `run_command` | `BypassSandbox`, `IsDaemon` | `WaitMsBeforeAsync` | | |
| `run_workflow` | | `WaitMsBeforeAsync` | | |
| `schedule` | `IsDaemon` | `DurationSeconds` | | |
| `search_web` | | | | `query`, `domain` |
| `swarm` | `all` | | | |
| `write_file` | `Append`, `Overwrite` | | `ArtifactMetadata` | |

The same holds for the retained call of a native step embedded in the
wrapper, which is what the daemon presents. A retained call that is absent or
not a JSON object is left to each shape's own checks. Arguments not listed
keep the text comparison.

### Saved shapes the reader refused (agy-reader#5rmg, agy-reader#1xmt)

Each conversation below was refused at one step, so the watcher held it and
kept its older sidecar (or none). The `savedshapes5rmg1xmt` profile qualifies
both shapes, so the sidecar profile changes once and held conversations are
tried again after the new reader is installed.

- **An `edit_file` call rejected for a missing `Path`** (Antigravity desktop,
  agy-reader#5rmg). The model sent an ordered `Edits` list and no `Path`. The
  daemon records an `INVALID` generic wrapper with no result, and presents it
  unchanged, as for the rejected `run_command` above. The reader used to
  refuse it as `unsupported generic wrapper`, because it accepted an
  `INVALID` wrapper only for `run_command`, `view_file`, `write_to_file`,
  `generate_image` and `send_message`. It now accepts exactly this step: tool
  source `BUILTIN`, history `PENDING, INVALID`, no hook result, no field
  beyond the type, status, metadata, error and wrapper, the error
  `invalid arguments:\n- missing property 'Path'` as both short and full text,
  and `Edits` as the only argument, repeated by the retained tool call. The
  retained `Edits` must be a JSON list holding at least one object with a
  JSON string `Target` and a JSON string `Replacement` and nothing else; their
  text may be anything, and no file path is involved. A call that has `Path` or `toolSummary`, any
  other argument, another error, status or history, or a result stays refused.

- **An artifact created with `RequestFeedback` true** (agy 1.5.26, agy-reader#1xmt).
  A short CLI conversation (seven steps, all `DONE`) had a `write_file` call that
  wrote a plan into the conversation's brain directory. Its `ArtifactMetadata`
  asked for feedback (`RequestFeedback` true, `UserFacing` true and a summary),
  and the call passed `Overwrite` true although the file did not exist, so the
  `FileEdit` payload has the kind `CREATE`. The daemon presents it as a created
  file with `isArtifactFile`, and keeps `requestFeedback` and `userFacing` in
  `artifactMetadata`. The reader had accepted feedback only on an overwrite, so
  it refused the step, and with it the conversation, as `unsupported 1.4.3 tool
  projection`. It now also accepts feedback on a creation that matches the saved
  one in every respect but its location: the call holds exactly
  `ArtifactMetadata`, `Content`, `Overwrite` true and `Path`, the path repeats
  the payload's, and the metadata has feedback on, user facing on and a
  nonempty summary, each repeated in the retained call and the payload. The
  path may be any path: the reader does not check that it lies in a brain
  directory or names a plan. The retained call must keep `Overwrite` as the
  JSON boolean `true` and `ArtifactMetadata` as a JSON object, as agy saved
  them; the string `"true"` or the object's text as a string is refused
  (agy-reader#jz9a). An edit that asks for feedback, a creation with `Append`,
  another argument, `Overwrite` absent or false, an empty summary or a
  creation that is not user facing stays refused.

### CLI web searches in agy 1.5.26 and 1.5.27 (agy-reader#vmek)

Every CLI conversation with a `search_web` step was refused as `unsupported
search_web projection`, so the watcher wrote no verified sidecar for it and
offline export refused it. The `acptools1518` rule expects the result text
of a T3 Code or desktop search, which opens with the `Created At` and
`Completed At` lines. A CLI search saves no timestamp lines, so the rule
refused even a plain search with documents. The `clisearch1526` profile
qualifies the CLI shapes observed in the local store: 52 steps in four
conversations written by agy 1.5.26 and 1.5.27, and a failed search with a
domain filter that agy 1.5.28 saved later. A control replay through agy
1.5.27 and a sweep through 1.5.28 presented them identically. The ACP and
desktop rule is unchanged and still applies to any result with timestamp lines.

- **A completed search.** The step holds only its type, status, metadata and
  wrapper, with tool source `BUILTIN` and history `PENDING, RUNNING, DONE`.
  The call has `query` and optionally a nonempty `domain`, and nothing else.
  The retained tool call repeats both as JSON strings. The `SearchWeb` payload repeats the
  query and the domain, has a nonempty summary and the Gemini provider
  (`THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI`, no other provider field), and may
  hold no web documents. Each document has exactly an ID, a URL and a title,
  all nonempty, and its ID equals its URL. The output link is a file URI whose
  clean path ends in
  `brain/<conversation>/.system_generated/steps/<step index>/output.txt`,
  with both values from the step's own source trajectory record. The result
  text is exactly `The search for "<query>" returned the following summary:`,
  a newline, the summary, a blank line and the redirect note. A search that
  ran 10 seconds or longer opens instead with one line such as
  `Duration: 12s`. The four observed lines gave whole seconds, within half a
  second of the time between the step's saved start and completion; the
  reader requires a whole number of at least 10 seconds within one second of
  that time. Without the line, that time must be under 11 seconds (the
  longest observed was under 10). The title is `Searched`, icon
  `search`, aggregation key `web`, with the parts `<query>`, or
  `<domain>`, `for`, `<query>` for a filtered search. The daemon presents a
  `SEARCH_WEB` step with the payload's query, domain, documents, summary and
  provider and the search type `SEARCH_WEB_TYPE_WEB`.
- **A failed search.** Two steps from agy 1.5.26 and one from agy 1.5.28
  ended with status `ERROR`, history `PENDING, RUNNING, ERROR`, the error
  `no summary returned from GenerateContent` as both short and full text,
  the argument `query` and, in the 1.5.28 step, a nonempty `domain`, each
  repeated as a JSON string by the retained call, and a wrapper result holding
  only its title: `Searching`, icon `search`, aggregation key `web` and the
  same parts as a completed search. The daemon presents a `SEARCH_WEB` step
  with the query, any domain, the web search type and the saved error. Another
  error, a payload, an output link or result text was not observed and stays
  refused.

Any other provider, document field, payload field, argument, history or
result text stays refused. Offline export reconstructs the same steps from
SQLite. Existing sidecars need verification under the new profile.

### Quoted skill fields and tool restrictions in agy 1.5.30 and 1.5.31

The `skillquoted1530` profile derives `viewFile.skillMetadata` from complete,
numbered reads starting at line one, with or without the two timestamp lines.
Eight saved CLI conversations with timestamped reads reproduced eleven missing
metadata records in isolated agy 1.5.30 processes. The saved name and
description were sufficient to reproduce all eleven. agy 1.5.31 saved reads of
synthetic skills without timestamp lines, and its daemon showed metadata for
the same forms.

The additional forms have the name first. A double-quoted description can
follow a plain or double-quoted name. A single-quoted description after a
plain name uses doubled apostrophes for a literal apostrophe. Two plain fields
may also be followed by a single plain `allowed-tools` value and `hidden: true`,
in that order. The directives stay in the read result. Offline export uses
the new rules. Verification still tries the older whole-trajectory projections
when the daemon omits metadata for these reads.

The agy 1.5.31 daemon parses more frontmatter than the reader accepts. For the
same synthetic reads it also showed metadata for a description before the
name, a quoted name with a plain description, two single-quoted fields, escapes
in double quotes, a `license` key, only one of `allowed-tools` and `hidden`,
the two in the other order, and the two after a quoted description. The reader
derives nothing for these, so a conversation with such a read stays unverified.

### Executor and log-artifact settings in agy 1.6.0

The `config160` overlay copies two optional boolean fields from the verified
agy 1.6.0 snapshot: `CascadeExecutorConfig.background_task_idle_nudge_gate_enabled`
(field 31) and `LogArtifactsConfig.hide_model_thinking` (field 8). Both are
retained in `ExecutorMetadata` and compared across the persisted source, full
RPC, ordinary RPC, and offline JSON export. Inline image reads (`image/jpeg`,
`image/png`, `image/webp`) also accept `Media.display_name` (matching the
file's basename), `Media.source_uri` (matching `"file://" + path`), and
`Media.intrinsic_metadata.sha256` (matching the SHA-256 hex digest of
`inline_data`); PDF, BMP, and MP4 reads still refuse these fields. Unobserved
1.6.0 declarations remain outside the embedded schema and fail closed.

The `reads161` overlay copies four fields and one enum from the
[agy 1.6.1 snapshot](../artifacts/proto-snapshots/agy-1.6.1-93a2c733b736/snapshot.json).
The reader compares `SubagentModelOptions.description` (3) wherever saved in
planner configuration. It preserves `Media.sheet_index` (20),
`visible_cells` (21) and `spreadsheet_content_layers` (22, repeated
`SpreadsheetContentLayer`). All five declarations predate 1.6.1.

A completed XLSX read with medium resolution and the data layer becomes a
file view. The reader retains the saved workbook URI, explicitly empty
inline data, source URI, filename, size and result text without opening the
workbook. A default read has no sheet index or range. A selected read keeps
the one-based sheet number in the call and the zero-based index in the
media, including explicit zero. The range must agree across the call,
tool result and media. Other content layers and option combinations remain
outside this projection.

### Historical CLI calls verified with agy 1.6.1

The `retained161` profile covers the three conversations listed as
unsupported in the [original audit](compatibility/agy-1.6.1.md). The reader
checks the entire saved step against the full response before comparing the
ordinary response. The rules add no source-only fields.

- A cleared built-in call retains its name and ID with no arguments or
  recorded transitions. Cleared subagent invocations, edits, writes and web
  searches keep only render information in the generic result. Cleared
  plan-mode transitions omit the generic field entirely. The ordinary
  response preserves all 52 cleared steps in these groups unchanged.
- A failed invocation names the unavailable subagent type in both errors.
  The ordinary response keeps the proposed subagent, its inherited workspace,
  the error and the original call, including the model. There is no child result.
- A failed read with a byte offset past the available content retains the
  offset and error. When the call specified only the starting line, agy
  shows its zero-based value in the file view. The last line in the error
  describes the available content and supplies no requested end line.
- A background timer with no condition can finish with outcome `cancelled`.
  Its measured duration must match the saved run within one second. The
  ordinary response repeats the timer mode and outcome in result metadata.

Earlier attestations require verification under the new profile. The
64 MiB budget and transcript-only fallback are unchanged.

### Settings, rejected edits and skill reads in agy 1.6.2

The `config162` overlay copies two optional integers from the
[agy 1.6.2 snapshot](../artifacts/proto-snapshots/agy-1.6.2-d44ab3fb5911/snapshot.json):
`CascadeExecutorConfig.max_parallel_tools` (30) and
`CheckpointConfig.max_retained_skills` (40). agy 1.6.2 saves both in the
executor metadata of every conversation. The reader compares them in full and
ordinary RPC and keeps an explicit zero distinct from an absent value. The
other fields new in 1.6.2 were not observed and stay outside the embedded
schema.

`edits162` accepts an `edit_file` call that agy refuses because the model left
out the replacement text. Earlier releases ran such an edit and deleted the
target.

- With a single `Target`, the call fails as it starts. The saved step has the
  arguments and the error, and no result. The ordinary response presents a
  failed `CODE_ACTION` for the path, as for other failed edits.
- With an ordered `Edits` list, argument validation rejects the call before it
  runs. The step has status `INVALID`, and the ordinary response presents it
  unchanged. The error must name the one edit without a `Replacement`. More
  than one missing replacement was not observed and is refused.

`skillunnumbered161` derives `skillMetadata` from a skill read saved without
line numbers. agy 1.6.1 stopped writing the numbers but kept the header line.
The frontmatter forms, the byte-limit rules and the forms that supply no
metadata are the same as for a numbered read. A sidecar saved without the
metadata still verifies when the whole conversation omits it.

### Saved file references, failed reads and browser calls in agy 1.6.3 and desktop 2.43.0

`agy` 1.6.3 and Antigravity desktop 2.43.0 no longer put the bytes of an opened
picture, document, video or sound in the conversation. `read_file` copies the
file to the conversation's own folder, saves that path in `Media.uri`, and
leaves `Media.inline_data` explicitly empty. Two `agy` conversations from 20
December 2026, before 1.6.2, already had this form.

`media163` presents such a read as a file view and repeats the saved record and
text, as the ordinary response does. The reader never opens the path, and a
missing file does not matter. It accepts every picture, video and sound type,
because all 16 captured types had the form of their kind. Documents are limited
to the captured PDF, DOCX, PPTX and ODT. XLSX keeps its own rule (`reads161`).

- The name and source address must match the call. agy saves the source address
  percent-escaped (`my%20shot.png`), unlike the address of the view. The plain
  form accepted before 1.6.3 is still accepted.
- The size of a document, video or sound must match the file. A large picture is
  scaled down before it is stored, sometimes as a JPEG, so its size and type may
  differ from the file.
- The last line of the text names the type and the window, such as
  `(StartPage=2, EndPage=3, MediaResolution=medium, ContentLayers=[page_image])`.
  The reader rebuilds that line from the saved record and refuses a difference.
  A picture stored as a JPEG may name another picture type there, but no
  resolution or window that its record lacks.
  Up to two lines before it, about the part shown, are recognized by their
  opening words and repeated as saved.
- The call may add the options of its own kind. The reader keeps them in the call
  but does not compare them with the window, because `agy` caps them, fills them
  in, or ignores them when the model has no such window.
- A read the user approved keeps its grant and request, which must name the same
  file and step.

The overlay copies `Media.document_content_layers` (19) and its
`DocumentContentLayer` enum from the
[agy 1.6.3 snapshot](../artifacts/proto-snapshots/agy-1.6.3-a62a01d46bbc/snapshot.json).
Both existed before 1.6.3 and were first seen saved here.

`failedread163` presents a failed `read_file` as a file view, whatever the error:
a missing file, a folder, a file type the model cannot open, or a bad line range.
The view has the path, each line number the call gave (counted from zero), and
the skill flag for a `SKILL.md` path. The call may give one line number, both, or
the options of one kind of media. Earlier rules accepted only the ranges and
errors seen before, so an ordinary miss, such as `EndLine` without `StartLine`,
blocked the whole conversation. A read the user denied is presented the same way
and keeps its request.

`subagentstop163` accepts three `manage_subagents` results. A `kill` that names a
conversation which is not a running subagent has only an error, which must name
one of the requested IDs. A `kill_all` may stop two subagents, or none; one and
three were already accepted.

`desktop243` covers three details that Antigravity desktop 2.43.0 saves for its
built-in browser and its questions. Each keeps the bounds of `desktop2401`.

- A browser screenshot may carry its size, dimensions and SHA-256. The size and
  hash must match the saved picture.
- A page visit approved once saves its grant. The grant must name the same page
  and the same one-time scope.
- A question may leave `is_multi_select` out of the call. It then counts as
  single choice.

### Headless runs, failed subagents, questions and workbooks in agy 1.6.4 and desktop 2.43.1

`headless164` declares `SourceMetadata.cli_invocation_mode` (11) and its
`CliInvocationMode` enum, copied from the
[agy 1.6.4 snapshot](../artifacts/proto-snapshots/agy-1.6.4-043f28fec0cb/snapshot.json).
`agy` 1.6.4 saves `CLI_INVOCATION_MODE_PRINT` on every conversation started with
`agy -p`, and `CLI_INVOCATION_MODE_STREAM_JSON` on one started with stream-json
input. Schemas since 1.5.32 declare the field. Both responses repeat it, and verification compares it. The other fields
1.6.4 adds to its schema were not seen saved and are still refused.

`failedinvoke164` accepts a failed `invoke_subagent`, whatever the error. A call
past the nesting limit fails before `agy` proposes a subagent, so it saves only
the arguments, and the response shows an empty `INVOKE_SUBAGENT`. A call whose Git
worktree a hook refused saves the one proposed subagent, which must repeat the
type, role and prompt of the call. It has a branch only when the call asked for one.

`rejectedread164` accepts a `read_file` call that carried a media option the
model's tool does not have. `agy` rejects it before it runs, and the response
repeats the saved step. The error must name the one option the call used, whose
value may have any type.

`mediawindow164` accepts a read whose media window starts after its own end. It
fails before it has a result to save. A window that starts past the end of the clip,
which `agy` 1.6.4 now refuses, was already covered by `failedread163`. The suffix also
covers failed workbook reads that selected a sheet or cells.

`question164` covers three `ask_question` forms. Each keeps the bounds of
`desktop2401`.

- A PreToolUse hook sent the question to the user for permission first. The step
  then saves the hook's decision, one grant, and both requests in order.
- Nobody could answer, because the run was headless. The reply is empty, the step
  never waits, and each line of the result is blank after its number.
- The user submitted a question without choosing anything. That is not a skip.

`workbook164` widens the `reads161` rule for XLSX. The text may list every sheet,
and the call may select a whole sheet, only cells, a resolution or more layers.
`agy` trims a range to the cells the sheet uses, so the saved range may be smaller
than the one in the call. The reader rebuilds the last line of the text from the saved record and
refuses a difference, and a sheet named in the call must match.

`webview164` accepts a browser script the user approved that then found no window
showing the conversation.

`hookallowed164` accepts a finished command with a `NotificationTimeoutSeconds` that
one PreToolUse hook answered with a bare `allow`. Both responses keep that answer.

`prompts164` covers calls that headless `agy` 1.6.4 runs, and the swarms they started,
saved without running or finishing. Each needs the built-in tool source, no hook
answer, the exact arguments, the status history of its kind, and a kept tool call
that repeats the arguments.

- A command refused at a permission prompt that nobody could answer. The one request
  names the command, its summary and a shell, and suggests remembering part of the
  command. The response shows an unrun command and keeps the request and the error.
- A command canceled while its prompt was open, now also with a 10000 ms wait.
- An `edit_file` call with an `Edits` list that the default write grant approved, and
  that then failed because an edit could not be applied. The error must be the one
  `agy` writes when it applies none of the edits.
- A `read_file` canceled while it ran. The call has a path, and may ask for a picture in
  high resolution. The response shows only the path.
- A `write_file` rejected because the model sent `Overwrite` as text. This is the only
  call whose `Overwrite` may be a string; any other is still refused.
- A `swarm` member whose brief mentions a name nobody has. The mention in the error must
  occur in the brief.

It also widens three rules. `read_board` may combine `limit` with `seqs`. A finished
foreground command with a `NotificationTimeoutSeconds` may carry `IsDaemon` false. A
complete skill read without line numbers may end its header with
`disable-slash-command: true`, as timestamped reads already could.

`skillfrontmatter164` derives the skill name and description from more `SKILL.md`
headers, in complete and cut reads, with or without line numbers. The name must be
plain and come before the description.

- Other keys may be present: `allowed-tools`, `version`, `author`, `license` and
  `compatibility` with a single-line value, `disable-slash-command: true`, and a
  `metadata:` mapping indented by two spaces per level.
- A `>-` or `>` description may have one line or more.
- A read cut at the byte limit may have any of the description forms a complete read may.
- A `>` or `|` description keeps its final line break when another key follows it, and
  loses it when it is the last key.

The other keys stay in the read's text only. An isolated `agy` 1.6.4 given synthetic reads
showed these values. It showed no metadata for a header that is not valid YAML, repeats a
key, or has a `metadata:` value other than a mapping, and the reader derives none either.
`agy` also accepts unknown keys, which the reader still refuses.

`running164` accepts a command with a `NotificationTimeoutSeconds` while it runs, from its
start. `agy` 1.6.4 adds task details only when it moves the command to the background, after
the call's `WaitMsBeforeAsync`. Until then the step has no task, and the reader refused it.
It also accepts a running command, before or after the move, that one PreToolUse hook
answered with a bare `allow`. Both responses keep the generic step unchanged. Two headless
runs showed these forms, one with a hook and one without. A command with `BypassSandbox`
that has not moved yet, or that a hook allowed, is still refused while it runs, and so is
one with only `IsDaemon` false.

`unknownboard164` accepts one `read_board` call that `agy` 1.6.4 refused as a tool it does
not have, in a conversation where later board reads worked. The step goes from pending to
invalid and has no result. Its short and full errors are both exactly
`unknown tool: "read_board" — check spelling`. Its only argument is `since`, and the kept
tool call repeats it as the same whole number. Both responses keep the generic step
unchanged. Other error text, status or arguments are still refused, and so is the same
error for `post_message` or `swarm_wait`, which were not seen to fail this way.

`timedprompt164` accepts the refused command of `prompts164` when the call also has a
`NotificationTimeoutSeconds`. The timeout and the wait must be positive whole numbers that
the kept tool call repeats. The response shows an unrun command without either, and keeps
the request and the error. One headless run showed this form. The same call with
`BypassSandbox`, `IsDaemon` or a hook answer is still refused, and so is one canceled while
its prompt was open.

`saved164` accepts steps that earlier `agy` releases saved and `agy` 1.6.4 presents. They
came from 46 real conversations that the reader had refused, 40 of them from T3 Code. The
tests use made-up steps with the same structure.

Commands:

- A command that T3 Code approved may have a `NotificationTimeoutSeconds` when it finishes
  in the foreground. With `IsDaemon` false it must have moved to the background. The
  response shows its wait.
- A command that T3 Code approved, and that was canceled in the background, may have saved
  its output and exit code -1, with or without a timeout. If it saved only its title, it may
  have a timeout, and it may lack both a completion time and the canceled transition, as when
  `agy` was closed while the command ran.
- A timed command with `BypassSandbox` may have a wait of 1000 ms.
- A timed background command canceled with its output may have one PreToolUse hook answer, a
  bare `allow`.

MCP calls that T3 Code approved:

- The text of an `mcp_` call may lack the two timestamp lines. The response keeps the step
  unchanged.
- A `call_mcp_tool` may have been approved through the default fallback, with no
  description in the request. Its result may be a link in place of text, and must then be
  the step's own output file.

File reads:

- A read of a path alone may fail because the file is protected. The error may name another
  file than the call, as it does for a link.
- A read with a `ByteOffset` past the content may ask for a later end line than the error
  names. The response shows the requested end line.
- A read of a line range may be canceled after its prompt or before it started.
- A completed read may have `..` in its path. The response keeps the path as it was asked for.

Other steps:

- `agy` refused `read_file` and `manage_task` for an extra `toolSummary`, and
  `exit_plan_mode` as an unknown tool. The response keeps these steps unchanged.
- A timer that ended early within a second may give its duration in tenths of a second. One
  that fired may count its duration from the call instead of from its start.
- `kill_all` may name any number of subagents.

Every approval must be for the exact call, be answered for the same step, and store no
permanent rule. Other error texts, histories, hook answers and arguments are still refused.

### Calls stopped before they ran, and file addresses in agy 1.6.5

`refused165` accepts tool calls that never ran, commands that ran after the user said
"Yes" in an interactive session, and file calls whose `Path` is a `file://` address.
Synthetic `agy` 1.6.5 conversations showed the forms, most of them with a Claude and a
Gemini model. Earlier release checks had not tried most of them.

A call that never ran saves its arguments, which the kept tool call must repeat, and no
result. The response builds its view from those arguments and keeps the error, hook
results and request. It never looks at the file system.

**A PreToolUse hook denied the call.**

- The last hook result is the denial, and any hook before it allowed the call without a
  reason. `agy` stops at the first denial.
- The error repeats the hook's reason. If that is missing or blank, `agy` 1.6.5 writes
  `no reason provided by hook "NAME"`. Earlier releases left the text empty.
- `read_file`, `edit_file`, `write_file`, `run_command`, `search_web` and
  `invoke_subagent` get their usual view. `ask_question`, `call_mcp_tool`,
  `define_subagent`, `manage_subagents`, `manage_task`, `run_workflow`, `schedule`,
  `send_message`, `swarm` and `update_steps` stay generic and unchanged.

**The path of a file call was not absolute, or a read had an empty one.**

- The error must name the path of the call. Hooks may have allowed it.
- The view puts a slash before the path, whatever it is: `notes.txt` becomes
  `file:///notes.txt`, and `https://example.com/a` becomes `file:///https://example.com/a`.
  Backslashes become slashes. An empty path gives a view without an address.
- A read keeps each line number it was given, even when they are out of order.

**The user stopped the call at a permission prompt.** `agy` saves this in one of two ways:

- as a rejection: status `ERROR`, the text `user denied permission`, and the one request
  with its answer. Both must belong to this step and name the same file, command or MCP
  tool. The error calls a command `unsandboxed` if it asked to leave the sandbox or the
  session has none. Feedback typed with the "No" becomes the next message.
- as a cancellation: status `CANCELED`, with no error or request. Escape at a prompt
  gives the same. The other calls of that turn go from pending to canceled, with no start
  time. This covers the tools listed above except `swarm`.

**The user said "Yes" to a command**, for this command or for the conversation, and it
finished or was interrupted. The request, the answer and the grant must name this
command and shell. For the conversation, the answer stores one rule for the suggested
start of the command, and the grant names that. The response shows the wait of the call. An
interactive session also saves an allowing hook result on every command, with or without
a prompt, so an interrupted command may have one.

In all these cases a command may have a `NotificationTimeoutSeconds`, a true
`BypassSandbox` and a true `IsDaemon`, in any combination.

**A `Path` such as `file:///home/me/my%20shot.png`** names the decoded path. The response
of a read shows the address as written, and the saved media record names the decoded
path, so the two must agree. The host may be empty or `localhost`. An edited or created
file is accepted only when its address has no escapes.

Still refused: any other tool, argument, history or hook answer, an address with a query
or fragment, and a path with a control character. An answer that stores its rule in the
settings was not tried. `agy` 1.6.5 also declares `media_output_note`, `battle_id` and `enable_youtube`. None was seen
saved, so the reader does not know them yet.

### Orchestrator return target and swarm calls in agy 1.6.6

`planreturn166` adds `PlanExecuteConfig.return_target` (field 2) and its nested
`ReturnTarget` message (`planning_model`, `custom_model_info_override`,
`completion_config_override`) from the verified `agy` 1.6.6 snapshot. Interactive
Orchestrator sessions persist `return_target` in `executor_metadata` (under both
`cascade_config` and `request_override_config`) and `gen_metadata`, and both RPC
verbosities present it unchanged. There is no source-only exemption: removing or
changing `return_target` or `planning_model` fails strict comparison. `agy` 1.6.6 also
declares `TaskOncePermissionEntry` and `TaskOncePermissionsState`; neither was seen
saved and both remain refused.

`swarm166` admits two swarm forms saved by `agy` 1.6.6:

- `swarm_wait` without `since`: either empty arguments (`{}`) or `mentions_only` alone
  when the retained call carries the JSON boolean literal `true` or `false`. Quoted
  strings, extra arguments, and non-`DONE` statuses stay refused.
- `post_message` refused as `unknown tool: "post_message" — check spelling` before board
  tools load on the next turn: `INVALID` directly from `PENDING`, both error fields
  matching that exact string, no result, and a single nonempty string argument `text`
  repeated by the retained call without duplicate JSON keys. The daemon presents the
  step unchanged. Other tools, errors, histories, and arguments stay refused.
