# Validation

`agy-reader` separates repeatable public verification from live Antigravity
(`agy`) compatibility checks. Anyone with a checkout can run the public suite
without private transcripts, a running daemon, or local configuration.

## Two-tier trust model

1. **Tier 1 — Public portable validation (`make validate`).** Runs offline
   against committed synthetic and clean-room fixtures in
   `testdata/validation/`, `internal/completeness/testdata/`, and
   `internal/render/testdata/`. CI runs this suite on Linux (with `-race`) and
   macOS in a hostile environment with no home directory, config directory, or
   ambient `ANTIGRAVITY_*` overrides.
2. **Tier 2 — Clean-room live release capture.** Runs locally against a real
   `agy` release inside an isolated temporary store containing only synthetic
   prompts. Follow the [audit workflow](format-audits.md) to verify the serving
   daemon against the released binary, capture fresh responses with
   `audit-sweep --save-full`, and promote clean-room fixtures into
   `testdata/validation/` for Tier 1 replay.

Tier 1 proves that reader code still honors every contract, refusal, redaction
rule, and fixture captured so far. Tier 2 catches format or behavior changes in
a new `agy` release that committed fixtures cannot know about yet.

## What `make validate` verifies

`make validate` covers five gates across `./internal/validation/...`,
`./cmd/agy-reader-mcp/...`, and `scripts/test_capture_public_corpus.py`:

1. **Wire and storage replay plus mutation controls.** Materializes SQLite,
   WAL, legacy `.pb`, implicit `.pb`, source-only, unknown-field, and shadowed
   fixtures via `internal/testfixture` and replays daemon RPCs through the
   in-process Connect-RPC replay daemon. Automated mutation controls apply
   792 RPC and SQLite mutations across 46 verified cases and require 100%
   refusal with zero minted attestations.
2. **Offline parity, sidecar contract, and shape floor.** Verifies that offline
   exports, Draft 2020-12 contract checks, and `shape-fingerprint` stay aligned
   with the committed corpus (50 cases: 10 clean-room `agy 1.6.4`, 20 promoted,
   and 20 synthetic) and pins canonical path coverage at `minCorpusShapePaths = 1733`
   so coverage regressions fail CI.
3. **Multi-surface lifecycle and audit pipeline.** Exercises CLI, IDE, and ACP
   store discovery, `doctor`, `audit-sweep`, `audit-qualify`, and watch-mode
   lifecycle paths using isolated stores and deterministic fixtures.
4. **MCP stdio, redaction, and immutability.** Exercises `agy-reader-mcp` over
   stdio, checks that synthetic secrets marked for testing are redacted, and
   confirms read-only MCP calls never mutate source stores or sidecars.
5. **Hermeticity and privacy self-audit.** `TestCommittedTestdataPrivacy` scans
   every file under `testdata/validation/`, `internal/completeness/testdata/`,
   and `internal/render/testdata/` for real home paths, private and
   tailnet hostnames, private/CGNAT IPv4 addresses, non-placeholder emails, and
   credential patterns. The capture script's unit tests also run its stricter
   `--check-privacy` rules on `testdata/validation/`.
   `TestValidationPackageRunsHermetically` compiles the validation test binary
   and re-runs `TestCommittedTestdataPrivacy` under
   `HOME=/nonexistent`, `XDG_CONFIG_HOME=/nonexistent`, an empty
   `XDG_CACHE_HOME`, and cleared `ANTIGRAVITY_*` variables.

## Running it anywhere

Run the full public validation gate from the repository root:

```sh
make validate
```

`make validate` executes:

- `go test -race -count=1 ./internal/validation/... ./cmd/agy-reader-mcp/...`
  with `HOME=/nonexistent`, `XDG_CONFIG_HOME=/nonexistent`, a disposable
  `XDG_CACHE_HOME` (removed on exit), and empty `ANTIGRAVITY_DAEMON_URL`,
  `ANTIGRAVITY_CSRF_TOKEN`, and `ANTIGRAVITY_CLI_ROOT`.
- `python3 -B -m unittest scripts/test_capture_public_corpus.py -v` (override
  with `PYTHON=...` if needed).

Go's own `GOCACHE`, `GOMODCACHE`, and `GOPATH` are read via `go env` before
overriding `HOME` so the toolchain keeps its module and build caches while the
tests see a hostile runtime environment.

`make check` includes `validate`. In CI (`.github/workflows/ci.yml`), the
`linux` job runs the Go validation step with `-race`, the `macos` job runs it
without `-race`, and `linux-python` runs the Python unit test suite including
`scripts/test_capture_public_corpus.py`.

Package tests in `internal/cli`, `internal/doctor`, and `internal/watcher` clear
`ANTIGRAVITY_DAEMON_URL`, `ANTIGRAVITY_CSRF_TOKEN`, and `ANTIGRAVITY_CLI_ROOT`
and isolate `XDG_CACHE_HOME` via `TestMain` (leaving `HOME` intact where tests
inspect `os.UserHomeDir()`). The root package clears `ANTIGRAVITY_DAEMON_URL` and
`ANTIGRAVITY_CSRF_TOKEN` and isolates `XDG_CACHE_HOME`; `internal/discovery`
clears `ANTIGRAVITY_DAEMON_URL` and `ANTIGRAVITY_CSRF_TOKEN`.

## Adding new release fixtures

Never commit files copied from a personal Antigravity store. When a new `agy`
release adds fields, step types, or failure modes, capture them in a clean-room
store with synthetic prompts. [Updating the reader for a new agy
release](release-updates.md) shows where this fits in the whole update:

1. Run the new `agy` release against a fresh temporary `--root` containing only
   synthetic conversations (see [Auditing an agy upgrade](format-audits.md)).
2. Collect both ordinary and full raw RPC responses in a new private output
   directory with `--save-full`:

   ```sh
   go build -o bin/agy-reader .
   bin/agy-reader audit-sweep \
     --root /path/to/clean-room-root \
     --out /path/to/clean-room-sweep --save-full
   ```

   `--save-full` writes `full/<id>.full.json` beside `corpus/` and
   `manifest.json` without changing sweep manifest version 5.
3. Capture and normalize the clean-room cases into `testdata/validation/` with
   `scripts/capture_public_corpus.py`, registering each entry in
   `testdata/validation/manifest.json` (see `internal/testfixture/corpus.go` for
   the `CorpusManifest` and `CorpusCase` fields):

   ```sh
   python3 -B scripts/capture_public_corpus.py --live --out /path/to/out
   python3 -B scripts/capture_public_corpus.py --scrub /path/to/raw --out /path/to/out
   python3 -B scripts/capture_public_corpus.py --check-privacy testdata/validation
   ```

   Optional flags include `--keep-raw`, `--id-start`, `--workspace-path`,
   `--allow-synthetic-secrets`, `--timeout`, and `--only`.

   `--scrub` refuses a whole sweep folder, also with `--only`, if it has no
   `manifest.json`, or if that file records any conversation with a `readerSync`
   other than `verified`, and names each such conversation with its state and
   reason. To import such a conversation on purpose, as a refusal case, copy its
   two saved responses into a folder of their own as `default.json` (from
   `corpus/`) and `full.json` (from `full/`) and scrub that folder. A
   conversation that failed only when its saved responses were checked has no
   file in `full/`.

4. Keep placeholder paths and addresses strictly synthetic:
   - Homes: `/home/fixture` or `/Users/fixture`. The scrubber rewrites every
     other home path to `/home/fixture`.
   - IPs: loopback (`127.0.0.1`) or RFC 5737 documentation ranges (`192.0.2.x`,
     `198.51.100.x`, `203.0.113.x`), never RFC 1918, CGNAT, or `*.ts.net` /
     `*.tailnet` / `*.local` / `*.lan` / `*.internal` hosts.
   - Emails: `example.com`, `example.org`, or `example.test`.
   - Planted secrets for redaction tests: set `"syntheticSecrets": true` on the
     case in `testdata/validation/manifest.json` and include `FAKE_TEST_` inside
     every matched credential value (including synthetic PEM blocks). Both
     privacy checks refuse a `FAKE_TEST_` value in a file of any other case.

   These are the rules for `testdata/validation/`. The Go scan of all three
   testdata roots also accepts a few generic names, such as `/home/alice`.
5. Run `make validate` and confirm every gate passes before committing.
