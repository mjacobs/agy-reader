# Development

## Testing

The Linux audit-script tests also need Bash and Python 3. `make check` runs
formatting, Go vet/tests, the public validation suite, the Python maintenance
tests, and a build. Use `make test` to test the reader's Go packages when the
checkout contains scratch programs under `tmp/`.

```bash
make test
make validate         # hostile-env public validation suite + corpus capture tests
make maintenance-test # Python maintenance tests, including exact schema gzip verification
```

See [Validation](validation.md) for the two-tier trust model, the five gates
covered by `make validate`, and how to add new release fixtures.

The maintenance tests require a Python environment with protobuf and a zlib
build that reproduces the pinned schema. See the [schema maintenance
instructions](completeness.md#verify-the-schema-overlay-chain).

The daemon smoke test is gated. To exercise it against a live `agy`:

```bash
AGY_READER_LIVE=1 AGY_READER_TEST_UUID=<some-cascade-id> go test ./internal/daemon
```

## Compatibility

The Antigravity CLI (`agy`) can change its local session format between
releases. The last `agy` version agy-reader was verified against — along with a
deterministic schema fingerprint and the commit it was verified at — is recorded
in [`COMPATIBILITY.md`](../COMPATIBILITY.md).

To re-verify after an `agy` upgrade, run the audit helper directly:

```bash
skills/agy-format-audit/scripts/audit_format.sh          # read-only: print a record
skills/agy-format-audit/scripts/audit_format.sh --record # overwrite COMPATIBILITY.md
```

These commands require a repository checkout, Go 1.25+, Bash, Python 3,
Git, and the `sqlite3` CLI; `jq` is optional. Python uses only its standard
library. File selection and hashing do not require GNU `find` or `sha256sum`.
The optional agentsview tests require a separate checkout selected with
`AGENTSVIEW_DIR`. See the [full audit workflow](format-audits.md).

For a broad audit, collect fresh responses with the strict sweep first:

```bash
go build -o bin/agy-reader .
bin/agy-reader audit-sweep --out /path/to/new-private-audit
AGY_SIDECAR_CORPUS=/path/to/new-private-audit/corpus \
  skills/agy-format-audit/scripts/audit_format.sh --corpus-swept
```

The sweep selects one store (CLI by default), fetches and renders every
conversation, and writes `corpus/` plus `manifest.json` in a new private
directory. Any fetch or render failure exits nonzero and leaves an incomplete
manifest. It never uses cached sidecars or overwrites live sidecars. It also
records whether ordinary sync could verify each SQLite conversation; rendering
is not syncing. The helper refuses a record unless the newest conversation,
and any listed in `AGY_QUALIFY_SESSIONS`, passes that reader-sync check. After verifying
the serving daemon's version and inspecting the results, add `--record`.

`COMPATIBILITY.md` is embedded in the binary at build time. Recording updates
the checkout only. Rebuild/reinstall the reader and restart its watcher to
update an installed binary's `doctor` baseline; record with a clean source
tree when you need the commit to identify exactly what was tested.

If the newest database has just been created, the helper waits up to 35
seconds for agy-reader's watcher to write its first sidecar. If the sidecar
shape still cannot be computed, the audit exits with a finding and will not
print or overwrite a compatibility record.

It is read-only by default and prints an updated record; pass `--record` to
overwrite `COMPATIBILITY.md` once you've confirmed the run qualifies. A re-run
reports `UNCHANGED` when the schema fingerprint matches the recorded baseline
and `DRIFT` when it does not.

The [agy 1.2.10 audit](compatibility/agy-1.2.10.md) records a live
three-worker scenario and 240 freshly serialized conversations. Storage and
raw-payload checks passed; bidirectional subagent messages exposed the reader
parent-link cycle addressed by directional evidence and the explicit repair in
the [sidecar contract](sidecar-contract.md#reader-metadata-contract-v1).

The [agy 1.2.5 baseline report](compatibility/agy-1.2.5.md) records coverage
from 229 freshly serialized conversations and retains the canonical field/type
list behind its fingerprint. Use its comparison procedure for a broad baseline
after an upgrade. The newest paired sidecar is a spot check; an empty trace does
not exercise the step payloads that a broad corpus covers.

To update the reader for a new agy or Antigravity desktop release, follow
[Updating the reader for a new agy release](release-updates.md). Anyone can do
those steps, and they end with a pull request.

The [`agy-release-update` skill](../skills/agy-release-update/SKILL.md) has an
agent do the same steps. For the maintainer, it adds the private history check,
the compatibility record, landing and the local install. It calls
[`agy-proto-snapshot`](../skills/agy-proto-snapshot/SKILL.md) to compare the
released schemas and [`agy-format-audit`](../skills/agy-format-audit/SKILL.md) to
qualify and record compatibility. Run `make install-skills` to expose all three
skills in this checkout to Claude Code and Codex.

## Releasing

A release is a `vX.Y.Z` tag on a commit of `main` whose CI run passed.
Pushing the tag starts the [release workflow](../.github/workflows/release.yml).
It stops unless a push to `main` started a CI run for that commit and the run
succeeded; if CI is still running, wait for it and re-run the release
workflow. It also refuses to publish if the tag was moved to another commit
while it was building. Do not move a release tag once it is pushed; release a
new version instead. It then runs the Go tests, builds
one archive per platform with `make dist`, checks that both Linux binaries
report the tag, and publishes the archives and
`checksums.txt` as a GitHub release with generated notes. A tag with a suffix,
such as `v0.2.0-rc.1`, is published as a pre-release, so the README's link to
the latest release keeps pointing at the last full release.

```bash
git tag -s v0.1.0 -m "agy-reader v0.1.0"
git push origin v0.1.0
```

To build the same archives locally, without publishing anything:

```bash
make dist VERSION=v0.1.0   # writes dist/*.tar.gz and dist/checksums.txt
```

Archives are built for Linux and macOS on x86-64 and ARM64. Each holds
`agy-reader`, `agy-reader-mcp`, `LICENSE`, and `THIRD_PARTY_LICENSES.txt`, which
[`scripts/third-party-licenses.sh`](../scripts/third-party-licenses.sh) writes
from the license files of the Go standard library and of every module in either
program's build for that platform; a module without a license file fails the
build. `--version` on either program prints the tag for a release binary, the
module version for `go install …@vX.Y.Z`, and the Go toolchain's pseudo-version
for a build from a checkout.
