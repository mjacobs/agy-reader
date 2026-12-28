# Token usage

`agy-reader usage` answers "where did my Gemini quota go?" from the
`.trajectory.json` files the reader has already saved. It does not contact the
Antigravity server, run `agy`, or write anything.

```bash
agy-reader usage                                  # the last 7 days
agy-reader usage --since=2026-12-05T14:00-08:00   # since a quota reset
agy-reader usage --since=2026-12-01 --until=2026-12-02 --utc
agy-reader usage --since=36h --format=json
```

The text report has a total line, then tables by day, by model and by session
(largest first), then the calls that sent at least `--large-input` uncached
input tokens (100K by default). A run of large uncached calls in one session
is what a broken prompt cache looks like.

## Columns

| Column | Meaning |
| --- | --- |
| calls | model calls, each counted once |
| uncached in | input tokens the model processed without the prompt cache (`usage.inputTokens`) |
| cached in | input tokens read from the prompt cache (`usage.cacheReadTokens`) |
| output | output tokens, thinking included (`usage.outputTokens`) |
| cache hit | cached input as a share of all input |
| share | the row's tokens as a share of all tokens in the range |

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--since` | `7d` | start of the range: RFC 3339 time, `YYYY-MM-DD` or `YYYY-MM-DDTHH:MM` in the display zone, or an age such as `90m`, `36h`, `7d` |
| `--until` | now | end of the range, exclusive, in the same forms |
| `--root` | the `--list` roots | session root to read; repeatable |
| `--format` | `text` | `text` or `json` (exact counts, every session and large call) |
| `--top` | 15 | sessions and large calls to list in text output, or with `--task` the entries of [each list](#task-view); 0 lists all |
| `--large-input` | 100000 | uncached input at or above which a call is listed; 0 turns the list off |
| `--utc` | off | show times and group days in UTC instead of local time |
| `--task` | off | `all` or a session id: print the [task view](#task-view) instead of the report |

## Task view

`--task` replaces the report with a view of the tasks behind it. It is for
following a spike to the steps and subagents that used the tokens.

```bash
agy-reader usage --task=all --since=36h     # every task with something to show for the range
agy-reader usage --task=SESSION_ID          # one session and its subagents
agy-reader usage --task=SESSION_ID --format=json
```

A task is a session and every session linked below it. The only link used is
`agyReader.parentCascadeId` in the saved copy (see the
[sidecar contract](sidecar-contract.md#reader-metadata-contract-v1)). Run
`agy-reader backfill-parent-links` to add missing links. With a session id, the
view holds that session and its descendants, and names its parent without
counting it.

With `all`, a session without a linked parent heads a task, which is listed when
it has something to show for the range: a counted call, a repeated record, a call
or file read without a time, a repeated read, or an unlinked subagent that has
calls in the range, itself or in the sessions below it. A subagent with no readable
saved copy lists its task when the step that launched it is in the range or has no
recorded time.

The range, `--root`, `--large-input` and `--utc` work as in the report, and
calls are counted as described below. Each task shows its total, one row per
session with that session's own calls, and totals by model.

What is left out of totals has its own line or field:

- **Repeated records and calls without a time**, for the view and per session.
- **Cycles.** Parent links that form a loop are listed and not followed, so each
  session on the loop starts its own task.
- **Missing parents.** A parent that sessions link to but that has no readable
  saved copy is shown as such, with its children below it.
- **Unlinked subagents.** A session that a task's saved copy names as a subagent
  (an `invoke_subagent` result, or the session's own `parentConversationId`) but
  that no parent link puts in the task is listed with the reason, followed by the
  subagents below it. The calls of all of them are totalled as *unassigned*, not
  added to the task. Each may also appear in a task of its own, and it counts
  there.

Text output shortens its lists of tasks, large calls, retries, repeated reads and
unlinked sessions with `--top`; JSON holds every entry. When tasks it leaves out
have unassigned calls, the line that counts them says so.

Step numbers are the `## Step N` numbers of the session's transcript. The view
reports what the saved copies record. It does not say why a number changed,
what it cost, or how much quota is left.

| Term | Definition |
| --- | --- |
| large call | a call with at least `--large-input` uncached input tokens |
| cache-hit change around a spike | for each large call, its cache-hit rate beside that of the previous and next counted calls of the same session, in time order. A neighbor may fall outside the range. |
| recorded retry | a call whose `chatModel.retryInfos` has two or more entries, or an entry with an error. The error text is not shown. |
| repeated read | one session has two or more completed `VIEW_FILE` steps, in the range, with the same `absolutePathUri`, whatever lines they read. Steps copied from another session are not counted, and neither are reads made any other way, such as by a command. Reads without a time are counted on their own line and not compared. |

File names and paths that sessions read are never printed: a repeated file is
numbered within its session, and its step numbers lead to it. Session ids, model
names, store roots and the paths of unreadable sidecars are printed, as the
report prints them. When two saved copies hold one session, its parent link,
reads and subagent results come from the first one read.

## How calls are counted

Each model call leaves one `generatorMetadata[]` entry in its conversation's
JSON copy. The report reads `chatModel.usage` from it: the response id, the
token counts and the model (`chatModel.modelDisplayName` when present).

- **Retries.** `chatModel.retryInfos[]` repeats the usage of each attempt
  when the daemon retried a call. `chatModel.usage` already holds their sum,
  so retry entries are never counted separately.
- **Copies.** A restored or copied conversation can hold the same call again.
  Calls are counted once per response id; the report says how many repeated
  records it skipped.
- **Time.** A call is placed at the earliest creation time of the steps it
  generated. A call with no such time is left out and counted in the report's
  source line.
- **Entries without a response id** record no answered call and are skipped.
- **Unreadable files.** A sidecar that is not valid JSON, whose response id is
  not a string, or that has token counts without a response id is skipped
  with a warning. With the default roots, a store directory that cannot be
  listed is also skipped with a warning; a root named with `--root` or
  `ANTIGRAVITY_CLI_ROOT` must exist and be readable, or the command fails. If anything
  was skipped and no sidecar was read at all, the command fails rather than
  report zero calls. A `HOME` that Linux refuses to open (more than 40 links, or a
  path over its length limit) counts the same way: the command warns that it cannot
  search for stores there, and fails if no sidecar was read.

## Limits

- A conversation's calls appear only once its JSON copy has been saved, by a
  fetch, `--sync`, or the watcher. Run `agy-reader --watch` to keep them
  current; a conversation still in progress may be missing its latest calls.
- The report does not show plan quota (remaining share or reset time).
  Antigravity does not record it in the JSON copies.
