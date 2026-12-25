# How sync verifies a transcript is complete

A successful daemon response can still contain an old in-memory trajectory.
For supported SQLite sessions, the reader compares a full raw RPC response
against a read-only database snapshot, including committed WAL data. When a watch
check misses the verification cache or re-reads a held refusal on a quiet
WAL-format database (see [Watch mode](watch-mode.md)), it reads that snapshot
from a guarded in-memory copy of the main file rather than opening the source
in place; sync fetches, `doctor`, and one-shot reads always open the source
directly. It also
checks the ordinary RPC response against the supported display projection and
rechecks the source before writing. Equal step counts and matching timestamps
alone cannot pass these checks.

The sidecar keeps the ordinary daemon response, including unknown JSON fields
and large numbers. `agyReader.completeness` records the checked source and
payload digests; existing reader-owned parent links survive refreshes. It
certifies the supported daemon display projection, not an archive of generic
wrapper fields that the ordinary RPC omits. A WAL checkpoint with unchanged
content does not force a rewrite. Old sidecars without evidence are unknown
until a successful verification replaces them.

On a content mismatch, the reader tries at most eight other existing daemon
endpoints admitted by the same root ownership and credential checks. It never
starts or stops a daemon and never overrides `ANTIGRAVITY_DAEMON_URL`. If none
matches, watch leaves the sidecar unchanged and retries later. One-shot reads
may return an existing cache with a warning; that fallback cannot refresh its
contents or freshness evidence.

When the persisted identity is available and the reader encounters unknown
protobuf fields or an unsupported display projection, watch saves the identified
presentation if the sidecar path is empty. An existing file always wins over a
provisional capture. After a compatibility update, watch replaces the provisional
file on successful verification if the source and daemon are still available.

Unknown source fields, schemas, enum values, or projections fail verification and
need a compatibility update. When the source itself causes the refusal (it
cannot be read, lies outside the supported profile, or has a projection the
profile does not support), watch logs it once and does not fetch that
conversation again until its source content or modification time, its
sidecar, or the daemon endpoint changes, or the watcher restarts; it still
counts as skipped on each tick. A refusal caused by the daemon's response,
such as malformed JSON or an enum name outside the profile, is retried on
every tick. An incomplete (stale) response first gets a 30-second retry delay;
source, sidecar, profile or endpoint changes release that delay immediately. The
same endpoint is retried when the delay expires, so a recovering daemon can sync.

One kind of stale response is logged only once. A daemon that loads a conversation
while another agy process is still writing it, such as a headless `agy -p`
run, keeps that early copy: asking it to load the conversation again does not
re-read the file. The reader refuses such a copy with `daemon serves an
earlier copy of the saved trajectory` when its steps are a prefix of the saved
steps, a step the run later finished may appear as `CANCELED`, and the
conversation's identity fields match. Generator and executor metadata are not
compared for this label. Watch asks again after 30 seconds, then 2 minutes, then
every 10 minutes, for as long as it gets the same copy, and logs it only once
until the daemon endpoint, the source, the sidecar or the profile changes
(agy-reader#fzpd). Any of those changes ends the wait at once, and the next
refusal waits 30 seconds again. A retry that gets a copy with a different number
of steps also starts again at 30 seconds. See [Watch mode](watch-mode.md) for
what else ends a longer wait. A conversation large enough to be fetched as a transcript
is refused earlier, when the daemon's record totals differ from the source.
There watch fetches the daemon's own transcript at the daemon's totals,
within 5 seconds shared by all such checks in a watch poll, and applies the
same rule; a match adds the same label to
the refusal, which keeps its 5-minute retry and is likewise logged once
(agy-reader#mez7). A slower daemon leaves the refusal unlabelled, and a
one-shot read never makes this extra fetch. Once watch
has reported an early copy, later retries skip that extra fetch and take a
totals refusal with the same totals from the same endpoint, with the source
unchanged, as the same copy. Paired
copy verification, when configured, treats it like any other content mismatch. The label never accepts content: the
conversation stays unsynced until a daemon returns the saved trajectory. See
[the supported profile](completeness.md)
for its exact limits and schema provenance. These checks do not install a new
watcher or repair historical sidecars until the updated reader is run.
