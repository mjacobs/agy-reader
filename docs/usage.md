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
| `--top` | 15 | sessions and large calls to list in text output; 0 lists all |
| `--large-input` | 100000 | uncached input at or above which a call is listed; 0 turns the list off |
| `--utc` | off | show times and group days in UTC instead of local time |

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
