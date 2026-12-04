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
every tick. An incomplete (stale) response gets a 30-second retry delay; source,
sidecar, profile or endpoint changes release that delay immediately. The same
endpoint is retried when the delay expires, so a recovering daemon can sync. See
[the supported profile](completeness.md)
for its exact limits and schema provenance. These checks do not install a new
watcher or repair historical sidecars until the updated reader is run.
