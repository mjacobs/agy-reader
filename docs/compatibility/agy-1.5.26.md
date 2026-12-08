# agy 1.5.26 compatibility

agy-reader can now sync and export agy 1.5.26 conversations that run a
workflow to completion. The previous reader refused the release
conversation, because 1.5.26 runs `run_workflow` as a background task and
saves its result with a `Duration:` line where earlier releases saved
`Created At` and `Completed At` lines. A background workflow that is
canceled or fails was not exercised and is still refused, so a conversation
that holds one still cannot be verified or exported offline.

## What the release conversation retained

The exercise ran an interactive session in the default `accept-edits` mode
on synthetic fixtures. Over two turns the agent read the release notes, two
same-named files (`api/index.ts` and `web/index.ts`) and a marker file, ran
`ls`, left plan mode, and called `run_workflow` with an inline Python
script. The script started two `agent()` children in parallel, each of which
read one of the two files, and printed each handle's new `conversation_id`
property beside the child's reply. The agent then edited both files and read
the marker twice.

The parent conversation has 29 steps and each child has 5. The
`run_workflow` step stored `task_details` with a
`<conversation UUID>/task-<n>` ID, a log URI, the workflow description as
both description and title, and the time it moved to the background. Its
result began `Duration: 12s` followed by the usual
`Workflow "<description>" completed.` body, whose output lists both children's conversation IDs. Both RPC verbosities returned
the step unchanged as a generic tool call. The children are ordinary
workflow workers and already verified with the previous reader.

The reader now accepts this shape alongside the timestamped one, under the
new profile suffix `workflow1526`. The `Duration:` line must hold a
non-negative duration, and the task must carry exactly those five fields,
with the description repeated as its title and a log path ending in
`brain/<conversation>/.system_generated/tasks/task-<n>.log` for the same
conversation and task number as its ID. Offline JSON matched every
daemon-owned field of the release daemon's ordinary response (29 of 29
steps, no differences). Markdown contained the marker. Strict verification
passed against the full and ordinary responses. In tests, a missing or
altered duration, a missing task, timestamps beside a task, a daemon flag,
progress, a different title or description, a padded task index, a task ID
without a conversation UUID, a relative, malformed or mismatched log URI and
changes to either RPC response are all refused.

The release notes also mention medium-verbosity file summaries that keep
parent directories for same-named files. The two edits were saved as
ordinary `edit_file` steps; nothing in either RPC response carried such a
summary, so the reader has nothing new to keep for it.

## Corpus and schema

A fresh 1.5.26 daemon served private SQLite backups of the CLI store. The
reader fetched and rendered 552 of 552 conversations, covering 36,082 steps.
It strictly verified 550, including ten with declared source-only fields.

All 544 conversations that existed at the 1.5.25 audit kept their step
counts (35,773 in total) and their verification results: 542 verified, and
the two exceptions are unchanged, the 936-step transcript-only conversation
and the one where a hook denied `exit_plan_mode`. The eight newer
conversations, including the release parent and its two children, all
verified.

The SQLite schema fingerprint matched 1.5.25. The sidecar shape changed in
two places. In nine recent conversations, the agent script and static
configuration in the trajectory metadata carry seven experiment flags not
seen before, such as `native-swarm-coordination` and
`freeze-customization-prompt`, and the trajectory conversion setting that
1.5.25 added to executor records. And the system message that reports a
finished background workflow now carries the workflow's render blocks,
including one `agent` block per child. Only the release parent presents the
second, and strict sync verified it.

All 409 extracted descriptor records matched the installed binary, and all
37 files in the trajectory and tools closure compiled back to equivalent
definitions. Compared with 1.5.25 there were 10 wire changes, all additions:
a native memory configuration and session snapshot,
`RunCommandToolConfig.working_dir`, two view-file document defaults, and title and display-label strings on MCP
resources and text blocks. There were no JSON-facing changes and one
descriptor-only change (a file option on `google/api/visibility.proto`).
No conversation stored any of the added fields, so the reader still
refuses them.

The exercise did not cover a canceled or failed background workflow,
`agy acp` (HTTP MCP servers, lazy MCP tool loading, the fix that stops
saving client MCP secrets), `--remote-agent` sessions, `/credentials`,
Remote Control, transcript-log recovery after a full disk, conversation and
account switching with pending prompts, or the terminal user interface
fixes.

The tested decoder tree was `d77fb00077668545cc43a20f38d81b5efd148ca9`
at commit `dac4902`. The baseline reader at `cda7b3c` had SHA-256
`1872df9c89ea46e7355ec211ff28a0be9e89e62c0f464884435b42e2b40e2d4b`.
The CLI SHA-256 was
`e3750a6a1ff2fe9270e1ba85fecb3299e425aea6c372b8cc3ae4781803c83d82`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.26-e3750a6a1ff2/snapshot.json)
