# agy 1.5.27 compatibility

agy-reader can verify and export a conversation that crosses 64 saved steps,
resumes in a fresh agy 1.5.27 process, and continues after interactive
`/compact`. The existing decoder handled both captured states.

## What the release conversation retained

The first two turns saved 77 steps, including 65 successful native file reads.
After restarting agy and reopening the conversation, the interactive
`/compact` command reported that it summarized 81 steps. The next turn read a
marker file and replied with its contents. The final history held 86 steps,
including 66 file reads and one checkpoint. Both daemon responses retained the
checkpoint and the last read. The ordinary response presented the read as
`viewFile`. The full response carried the corresponding native generic tool
step.

Strict verification passed before and after compaction. Offline JSON matched
every daemon-owned field of the ordinary response at both checkpoints, and
the final Markdown export included the marker from the tool result. The
exercise established that the long conversation could reopen and compact.
It did not reproduce the specific evicted-step type change described in the
release notes.

## Corpus and schema

A fresh 1.5.27 daemon served private SQLite backups of the CLI store. The
sweep selected, fetched and rendered 604 of 604 conversations, covering
38,421 steps. Strict verification passed for 597, including ten with declared
source-only fields. One 936-step export remained transcript-only because its
executor metadata was omitted. The reader refused strict verification for
six other histories.

All 552 conversations from the 1.5.26 audit kept their 36,082 steps and their
verification results. The two existing exceptions were the transcript-only
export and the history where a hook denied `exit_plan_mode`. Of the 52 newly
audited conversations, 47 verified, including the release exercise. The other
five contained unsupported search, generic tool wrappers or older tool
projections. A control replay of those five with the verified 1.5.26 binary
returned the same ordinary JSON and the same refusal reasons.

The SQLite fingerprint matched 1.5.26. The sidecar shape gained 12 paths
under `searchWeb`, including the query, provider and web documents. One of the
newly audited conversations supplied that shape, with 29 search steps. The
same paths appeared in its 1.5.26 control response, so the shape difference
comes from the wider corpus.

All 410 extracted descriptor records matched the installed binary. All 37
files in the trajectory and tools closure compiled back to equivalent
definitions. Compared with 1.5.26, the nine additive wire changes cover plugin
customization paths, an organization-only inheritance mode, the sidecar
composer flag, image annotations, and image URLs on citations. There were
no JSON-facing or descriptor-only changes. The release conversation did not
exercise any of those additions.

The audit did not exercise ACP audio, video or PDFs, Remote Control's
large-output display limit, permissions hooks, account or policy changes,
or the other UI and platform fixes in the release notes.

The tested decoder was commit `baabd8a` with tree
`f67286573a49014c2f8946f96dcdd95883e590a1`. The baseline reader SHA-256 was
`f30bbc3222abf4c0487241cd83b7104e37d1f254d903d9b2c01720fbffd2f16b`.
The agy executable SHA-256 was
`fc82b2d1a2bd7e70eca6aca6e77094cc05026be44ded2de33019f5cb5749ae10`.
[Release schema snapshot](../../artifacts/proto-snapshots/agy-1.5.27-fc82b2d1a2bd/snapshot.json)
