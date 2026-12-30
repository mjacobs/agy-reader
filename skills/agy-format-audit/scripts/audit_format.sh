#!/usr/bin/env bash
#
# audit_format.sh: Deterministic Antigravity session and schema audit helper.
#
# Read-only by default. It inspects the latest session DB, verifies the schema
# against the known baseline, parses the trajectory sidecar, requires the reader
# to verify the newest conversation natively (persisted source plus full and
# default RPC, the check ordinary sync performs), runs the agy-reader test suite
# (and the agentsview consumer suite too, but only when AGENTSVIEW_DIR points at
# it), computes a deterministic schema fingerprint, and prints a copy-paste
# "compatibility record".
#
# The record is the full contents of COMPATIBILITY.md at the repo root. On a
# qualified passing audit you (the human) decide whether the run is citable and
# either paste the block in or re-run with --record to overwrite the file
# wholesale -- the only write this script ever performs, and a single-purpose
# file so there is no README to search-and-edit.
#
# Usage:
#   audit_format.sh                  # audit + print record (read-only)
#   audit_format.sh --record         # audit + overwrite COMPATIBILITY.md on PASS
#   audit_format.sh --corpus-swept   # assert AGY_SIDECAR_CORPUS was fully
#                                    # re-serialized by the version under audit
#
# Flags may be combined in any order.
# AGY_SIDECAR_WAIT_SECONDS controls how long the default newest-session check
# waits for agy-reader's 30-second watcher cycle (default 35; 0 disables).
# AGY_QUALIFY_SESSIONS names further conversation IDs (space or comma
# separated), such as the audit's scenario conversations, that must pass reader
# qualification alongside the newest session.

set -euo pipefail

# Python's standard library keeps timestamp selection and hashing identical
# on Linux and macOS (BSD find has no -printf; sha256sum is not stock macOS).
if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 is required for portable file selection and hashing."
    exit 1
fi
# "Newest" follows agy-reader's discovery rule. A conversation agy holds open
# in WAL mode keeps its committed but uncheckpointed writes in <id>.db-wal, so
# its main file can look older than a conversation it is not writing. A
# nonempty -wal or rollback -journal therefore counts; an empty -wal does not
# (agy touches it just by opening the file). -shm never counts: it holds no
# data, and readers, including this audit, update it.
newest_file() {
    python3 - "$1" "$2" <<'PY'
import pathlib, sys
def changed_ns(p):
    newest = p.stat().st_mtime_ns
    for suffix in ("-wal", "-journal"):
        try:
            st = pathlib.Path(str(p) + suffix).stat()
        except OSError:
            continue
        if st.st_size > 0:
            newest = max(newest, st.st_mtime_ns)
    return newest
paths = [p for p in pathlib.Path(sys.argv[1]).rglob(sys.argv[2]) if p.is_file()]
if paths:
    print(max(paths, key=lambda p: (changed_ns(p), str(p))))
PY
}

RECORD=false
CORPUS_SWEPT=false
for arg in "$@"; do
    case "$arg" in
    --record) RECORD=true ;;
    --corpus-swept) CORPUS_SWEPT=true ;;
    *)
        echo "Error: unknown argument '$arg' (want --record and/or --corpus-swept)."
        exit 2
        ;;
    esac
done

SIDECAR_WAIT_SECONDS="${AGY_SIDECAR_WAIT_SECONDS:-35}"
if ! [[ "$SIDECAR_WAIT_SECONDS" =~ ^[0-9]+$ ]]; then
    echo "Error: AGY_SIDECAR_WAIT_SECONDS must be a non-negative integer (got '$SIDECAR_WAIT_SECONDS')."
    exit 2
fi

# Resolve repo root from the script's own location, independent of cwd, so the
# recorded commit and COMPATIBILITY.md path are always the agy-reader repo.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(git -C "$SCRIPT_DIR" rev-parse --show-toplevel 2>/dev/null || echo "$PWD")"
COMPAT_FILE="$REPO_ROOT/COMPATIBILITY.md"

# 1. Resolve Root Path
AGY_ROOT="${ANTIGRAVITY_CLI_ROOT:-$HOME/.gemini/antigravity-cli}"
CONVS_DIR="$AGY_ROOT/conversations"

# Resolved early: the sidecar corpus scope label below bakes the version in.
AGY_VERSION=$(agy --version 2>/dev/null | head -n1 || echo "unknown")

echo "=== ANTIGRAVITY SESSION FORMAT AUDIT ==="
echo "Configured CLI Root: $AGY_ROOT"
echo "agy-reader repo:     $REPO_ROOT"

# Read-only audits of an Antigravity IDE root (same .db schema) are fine, but
# the record's provenance fields (agy version, changelog delta) describe the
# CLI, so recording from an IDE root would mislabel the baseline. Mirror
# discovery.DetectSurface: a cli.log or shared CLI server file
# (daemon/cli-server.json, daemon/cli-server.log) is authoritative for the CLI;
# otherwise the antigravity_state.pbtxt marker OR the default IDE path means IDE.
IDE_DEFAULT_ROOT="$HOME/.gemini/antigravity"
# Portable path canonicalization (readlink -m is GNU-only): resolve existing
# dirs physically; pass nonexistent paths through unchanged.
canon_dir() {
    if [ -d "$1" ]; then (cd "$1" 2>/dev/null && pwd -P); else printf '%s\n' "$1"; fi
}
if [ "$RECORD" = true ] &&
    [ ! -f "$AGY_ROOT/cli.log" ] &&
    [ ! -f "$AGY_ROOT/daemon/cli-server.json" ] &&
    [ ! -f "$AGY_ROOT/daemon/cli-server.log" ]; then
    if [ -f "$AGY_ROOT/antigravity_state.pbtxt" ] ||
        [ "$(canon_dir "$AGY_ROOT")" = "$(canon_dir "$IDE_DEFAULT_ROOT")" ]; then
        echo "Error: $AGY_ROOT looks like an Antigravity IDE root; --record is CLI-only."
        exit 1
    fi
fi

if [ ! -d "$CONVS_DIR" ]; then
    echo "Error: Conversations directory $CONVS_DIR not found."
    exit 1
fi

# 2. Find Most Recent Session Database
RECENT_DB=$(newest_file "$CONVS_DIR" '*.db')

if [ -z "$RECENT_DB" ]; then
    echo "No modern SQLite databases found under $CONVS_DIR."
    echo "Checking for legacy Protocol Buffers (.pb) in implicit/..."
    RECENT_PB=$(newest_file "$AGY_ROOT/implicit" '*.pb')
    if [ -n "$RECENT_PB" ]; then
        echo "Found legacy session file: $RECENT_PB"
    else
        echo "No session files (.db or .pb) detected."
    fi
    exit 0
fi

SESSION_ID=$(basename "$RECENT_DB" .db)
echo "Auditing Latest Session: $SESSION_ID"
echo "Database Path: $RECENT_DB"

# Overall pass/fail accumulators. AUDIT_OK gates whether a compatibility record
# is emitted at all -- we never print a "verified" record for a failing audit.
AUDIT_OK=true
VERSION="unknown"
FP=""
TABLE_COUNT=0
INDEX_LIST="(sqlite3 unavailable)"

# 3. Audit SQLite DB
echo "--- SQLite Database Check ---"
if ! command -v sqlite3 &>/dev/null; then
    echo "Warning: sqlite3 CLI is not installed. Skipping schema inspection and"
    echo "         fingerprinting; a compatibility record cannot be produced."
    AUDIT_OK=false
else
    # PRAGMA user_version
    VERSION=$(sqlite3 "$RECENT_DB" "PRAGMA user_version;")
    echo "Database user_version: $VERSION"

    # Inspect tables
    TABLES=$(sqlite3 "$RECENT_DB" "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name;")
    TABLE_COUNT=$(echo "$TABLES" | grep -c . || true)
    echo "Tables present in DB:"
    echo "$TABLES" | sed 's/^/  - /'

    # Explicit (non-autoindex) indices -- sql IS NULL filters sqlite_autoindex_*.
    INDEX_LIST=$(sqlite3 "$RECENT_DB" "SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL ORDER BY name;" | paste -sd ', ' - || true)
    [ -z "$INDEX_LIST" ] && INDEX_LIST="(none)"
    echo "Explicit indices: $INDEX_LIST"

    # Verify against expected baseline
    EXPECTED_TABLES=("battle_mode_infos" "executor_metadata" "gen_metadata" "parent_references" "steps" "trajectory_meta" "trajectory_metadata_blob")

    MISSING=()
    for t in "${EXPECTED_TABLES[@]}"; do
        if ! grep -Fxq "$t" <<< "$TABLES"; then
            MISSING+=("$t")
        fi
    done

    EXTRA=()
    while read -r t; do
        [ -z "$t" ] && continue
        is_expected=false
        for exp in "${EXPECTED_TABLES[@]}"; do
            if [ "$t" = "$exp" ]; then
                is_expected=true
                break
            fi
        done
        if [ "$is_expected" = false ]; then
            EXTRA+=("$t")
        fi
    done <<< "$TABLES"

    if [ ${#MISSING[@]} -ne 0 ]; then
        echo "CRITICAL: Missing baseline tables: ${MISSING[*]}"
        AUDIT_OK=false
    fi
    if [ ${#EXTRA[@]} -ne 0 ]; then
        echo "NOTICE: Found newly introduced table(s): ${EXTRA[*]}"
    fi
    if [ ${#MISSING[@]} -eq 0 ] && [ ${#EXTRA[@]} -eq 0 ]; then
        echo "Schema Status: PASS (Matches expected 7 baseline tables)"
    fi

    # Deterministic schema fingerprint: every CREATE statement (tables + explicit
    # indices) ordered stably, plus user_version. Stable across sessions/machines
    # for a given agy version; changes iff the on-disk schema changes.
    FP=$( { sqlite3 "$RECENT_DB" "SELECT sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type, name;"; sqlite3 "$RECENT_DB" "PRAGMA user_version;"; } | python3 -c 'import hashlib, sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())' )
    echo "Schema fingerprint: sha256:$FP"
fi

# 4. Trajectory Sidecar Check
echo "--- Trajectory Sidecar Check ---"
SIDECAR="$CONVS_DIR/$SESSION_ID.trajectory.json"
WAITED_SECONDS=0
if [ ! -f "$SIDECAR" ] && [ -z "${AGY_SIDECAR_CORPUS:-}" ] &&
    [ "$SIDECAR_WAIT_SECONDS" -gt 0 ]; then
    echo "Sidecar not present yet; waiting up to ${SIDECAR_WAIT_SECONDS}s for agy-reader's watcher..."
    while [ "$WAITED_SECONDS" -lt "$SIDECAR_WAIT_SECONDS" ] && [ ! -f "$SIDECAR" ]; do
        sleep 1
        WAITED_SECONDS=$((WAITED_SECONDS + 1))
    done
    if [ -f "$SIDECAR" ]; then
        echo "Sidecar appeared after ${WAITED_SECONDS}s."
    fi
fi
if [ -f "$SIDECAR" ]; then
    echo "Sidecar path: $SIDECAR"
    if command -v jq &>/dev/null; then
        if ! STEPS_COUNT=$(jq -er '.steps | if type == "array" then length else empty end' "$SIDECAR" 2>/dev/null); then
            STEPS_COUNT=""
        fi
    else
        STEPS_COUNT=""
    fi
    if [ -n "$STEPS_COUNT" ]; then
        echo "Sidecar parsed successfully: Yes ($STEPS_COUNT steps detected)"
    else
        echo "Sidecar parsed successfully: Yes (step count unavailable: jq not found or steps array missing)"
    fi
elif [ -n "${AGY_SIDECAR_CORPUS:-}" ]; then
    echo "Sidecar status: MISSING for latest session (configured corpus will be audited instead)"
elif [ "$SIDECAR_WAIT_SECONDS" -eq 0 ]; then
    echo "Sidecar status: MISSING (watcher wait disabled)"
else
    echo "Sidecar status: MISSING after ${WAITED_SECONDS}s (watcher did not generate it)"
fi

# 4b. Sidecar shape fingerprint. The schema fingerprint above covers the .db
#     only; the sidecar content is the bare GetCascadeTrajectory payload, which
#     Google can reshape WITHOUT touching the DB schema -- passing the schema
#     check UNCHANGED while agentsview rendering silently degrades. This is a
#     deterministic, order-insensitive digest over the trajectory JSON's
#     key-structure (field names + value types; values excluded; volatile
#     map keys normalized; opaque config blobs pruned). By default it audits
#     the sidecar paired with the newest DB, which is the session most likely
#     to have been generated by the version under audit. Set
#     AGY_SIDECAR_CORPUS to a curated file/directory produced by that version
#     when a broader optional-feature corpus is available. Historical files
#     are never unioned implicitly because they can mask removed fields. See
#     internal/shapefp for the exact algorithm (reimplementable by agentsview).
echo "--- Sidecar Shape Fingerprint ---"
SHAPE_FP=""
SHAPE_NOTE=""
SHAPE_CORPUS="${AGY_SIDECAR_CORPUS:-$SIDECAR}"
# The scope string is what the drift check uses to decide whether two records
# are machine-comparable, so it must not claim provenance the script cannot
# verify. Pointing AGY_SIDECAR_CORPUS at a directory says nothing about which
# agy version serialized those files, and the union across a stale corpus can
# mask a path the new version removed. So an unasserted corpus is labelled
# partial-<version>-scoped: the version is baked in, which makes the label
# differ at every bump and forces the drift check to report "not comparable"
# rather than a falsely reassuring UNCHANGED. Only --corpus-swept -- the
# operator asserting every sidecar was re-serialized by the version under
# audit -- earns the version-independent, comparable scope.
if [ -n "${AGY_SIDECAR_CORPUS:-}" ]; then
    if [ "$CORPUS_SWEPT" = true ]; then
        SHAPE_SCOPE="explicit-version-scoped"
    else
        SHAPE_SCOPE="partial-${AGY_VERSION}-scoped"
    fi
elif [ "$CORPUS_SWEPT" = true ]; then
    echo "Error: --corpus-swept requires AGY_SIDECAR_CORPUS to be set."
    exit 2
else
    SHAPE_SCOPE="latest-paired-sidecar"
fi
# One reader build serves the shape fingerprint and reader-sync qualification.
READER_BIN=""
READER_BUILD_NOTE=""
if ! command -v go &>/dev/null || [ ! -f "$REPO_ROOT/go.mod" ]; then
    READER_BUILD_NOTE="go toolchain unavailable"
else
    READER_BIN=$(mktemp "${TMPDIR:-/tmp}/agy-reader-audit.XXXXXX")
    trap 'rm -f "$READER_BIN"' EXIT
    if ! (cd "$REPO_ROOT" && go build -o "$READER_BIN" .); then
        rm -f "$READER_BIN"
        READER_BIN=""
        READER_BUILD_NOTE="helper build failed"
    fi
fi
if [ "$READER_BUILD_NOTE" = "go toolchain unavailable" ]; then
    SHAPE_NOTE="go toolchain unavailable"
    echo "Skipped: go toolchain not available; cannot compute the sidecar shape."
elif [ ! -e "$SHAPE_CORPUS" ]; then
    SHAPE_NOTE="configured corpus not found"
    echo "Skipped: sidecar corpus $SHAPE_CORPUS does not exist."
else
    if [ -n "$READER_BIN" ]; then
        SHAPE_RC=0
        SHAPE_OUT=$("$READER_BIN" shape-fingerprint "$SHAPE_CORPUS" 2>/dev/null) || SHAPE_RC=$?
        if [ "$SHAPE_RC" -eq 0 ] && [ -n "$SHAPE_OUT" ]; then
            SHAPE_FP="$SHAPE_OUT"
            if [ -d "$SHAPE_CORPUS" ]; then
                SIDE_COUNT=$(python3 -c 'import pathlib, sys; print(len(list(pathlib.Path(sys.argv[1]).glob("*.trajectory.json"))))' "$SHAPE_CORPUS")
            else
                SIDE_COUNT=1
            fi
            echo "Shape fingerprint: $SHAPE_FP (union over $SIDE_COUNT sidecars, scope: $SHAPE_SCOPE)"
        elif [ "$SHAPE_RC" -eq 3 ]; then
            SHAPE_NOTE="no sidecars present"
            echo "Skipped: no *.trajectory.json sidecars in $SHAPE_CORPUS."
        else
            SHAPE_NOTE="helper exited $SHAPE_RC"
            echo "Unavailable: shape-fingerprint helper exited $SHAPE_RC."
        fi
    else
        SHAPE_NOTE="helper build failed"
        echo "Unavailable: could not build the shape-fingerprint helper."
    fi
fi

# 4c. Reader sync qualification. Fetching and rendering a conversation (the
#     audit-sweep coverage pass) and an unchanged shape fingerprint do not show
#     that the reader can verify and persist it: shape hashing prunes opaque
#     executor/generator metadata and generic payloads, and the ordinary RPC
#     can render content the completeness profile rejects. A record therefore
#     requires native qualification of the newest session plus any IDs in
#     AGY_QUALIFY_SESSIONS: persisted native source decoded under the reader's
#     completeness profile and matched against full and default RPC. With an
#     audit-sweep corpus, the sweep's manifest supplies that evidence (the
#     sweep ran ordinary sync's verification without writing sidecars), and
#     audit-qualify refuses it for a conversation whose source has changed
#     since the sweep; otherwise each conversation's live sidecar attestation is rechecked
#     against its current source. Older sessions the sweep could not verify are
#     reported but never gate the record, so broad historical inspection still
#     works on a store with conversations outside the current profile.
echo "--- Reader Sync Qualification ---"
QUALIFY_IDS=("$SESSION_ID")
IFS=', ' read -r -a EXTRA_QUALIFY_IDS <<< "${AGY_QUALIFY_SESSIONS:-}"
for id in "${EXTRA_QUALIFY_IDS[@]+"${EXTRA_QUALIFY_IDS[@]}"}"; do
    [ -z "$id" ] && continue
    dup=false
    for have in "${QUALIFY_IDS[@]}"; do
        [ "$have" = "$id" ] && dup=true
    done
    [ "$dup" = false ] && QUALIFY_IDS+=("$id")
done
QUALIFY_ARGS=(--root "$AGY_ROOT")
QUALIFY_SOURCE="live sidecar attestation"
if [ -n "${AGY_SIDECAR_CORPUS:-}" ] && [ -d "$AGY_SIDECAR_CORPUS" ]; then
    SWEEP_MANIFEST="$(dirname "${AGY_SIDECAR_CORPUS%/}")/manifest.json"
    if [ -f "$SWEEP_MANIFEST" ]; then
        QUALIFY_ARGS+=(--manifest "$SWEEP_MANIFEST")
        QUALIFY_SOURCE="audit-sweep manifest"
    else
        echo "No audit-sweep manifest beside the corpus; qualifying from live sidecar attestations."
    fi
fi
READER_QUALIFIED=false
# A conversation verified with declared source-only fields qualifies, but the
# summary and the record count it apart from plain verified.
QUALIFY_NOTE=""
if [ -z "$READER_BIN" ]; then
    echo "Unavailable: ${READER_BUILD_NOTE:-reader helper missing}; cannot qualify reader sync."
    AUDIT_OK=false
else
    QUALIFY_RC=0
    QUALIFY_OUT=$("$READER_BIN" audit-qualify "${QUALIFY_ARGS[@]}" "${QUALIFY_IDS[@]}" 2>&1) || QUALIFY_RC=$?
    if [ -n "$QUALIFY_OUT" ]; then
        printf '%s\n' "$QUALIFY_OUT"
    fi
    SOURCE_ONLY_COUNT=$(grep -cF ' VERIFIED WITH SOURCE-ONLY FIELDS (' <<< "$QUALIFY_OUT" || true)
    if [ "$SOURCE_ONLY_COUNT" -gt 0 ]; then
        QUALIFY_NOTE=", $SOURCE_ONLY_COUNT of them with declared source-only fields"
    fi
    if [ "$QUALIFY_RC" -eq 0 ]; then
        READER_QUALIFIED=true
        echo "Reader sync: PASS (${#QUALIFY_IDS[@]} conversation(s) natively verified$QUALIFY_NOTE via $QUALIFY_SOURCE)"
    else
        echo "Reader sync: FAIL -- fetch/render coverage alone does not qualify a record."
        AUDIT_OK=false
    fi
fi

# 5. Run Go tests to confirm compatibility
#
# The suites must not inherit the operator's daemon pinning: a configured
# ANTIGRAVITY_DAEMON_URL / ANTIGRAVITY_CSRF_TOKEN changes discovery and auth
# behavior that the tests assert on, and would make a healthy tree report FAIL.
# (audit-sweep is a separate command that deliberately keeps its explicit
# endpoint so daemon-version provenance stays verifiable; it never runs here.)
# Nor may they inherit this audit's own inputs: the reader suite runs this
# helper against fixture stores, where live AGY_QUALIFY_SESSIONS IDs do not
# exist, so a correctly named scenario would fail the audit's own tests.
# Output is captured and replayed on failure so a FAIL always carries its cause.
run_isolated_tests() {
    local dir="$1" label="$2"
    shift 2
    local log rc=0
    log=$(mktemp "${TMPDIR:-/tmp}/agy-reader-tests.XXXXXX")
    (cd "$dir" && env -u ANTIGRAVITY_DAEMON_URL -u ANTIGRAVITY_CSRF_TOKEN \
        -u AGY_QUALIFY_SESSIONS -u AGY_SIDECAR_CORPUS -u AGY_SIDECAR_WAIT_SECONDS \
        "$@") >"$log" 2>&1 || rc=$?
    if [ "$rc" -eq 0 ]; then
        echo "$label: PASS"
    else
        echo "$label: FAIL (exit $rc); test output follows:"
        sed 's/^/    | /' "$log"
        AUDIT_OK=false
    fi
    rm -f "$log"
}

echo "--- Package Test Diagnostics ---"
if command -v go &>/dev/null; then
    # Run agy-reader tests
    if [ -f "$REPO_ROOT/go.mod" ]; then
        echo "Running agy-reader unit tests..."
        run_isolated_tests "$REPO_ROOT" "agy-reader unit tests" go test ./...
    fi

    # Run agentsview tests if explicitly located via AGENTSVIEW_DIR
    if [ -n "${AGENTSVIEW_DIR:-}" ]; then
        if [ -d "$AGENTSVIEW_DIR" ] && [ -f "$AGENTSVIEW_DIR/go.mod" ]; then
            echo "Running agentsview unit tests from $AGENTSVIEW_DIR..."
            # Agentsview's supported test target stages generated embeds and
            # enables its required fts5 build tag. Plain `go test ./...` can
            # compile a reduced SQLite driver and fail FTS-backed tests even
            # when the consumer is healthy.
            if [ -f "$AGENTSVIEW_DIR/Makefile" ] &&
                grep -q '^test:' "$AGENTSVIEW_DIR/Makefile"; then
                AGENTSVIEW_TEST_CMD=(make test)
            else
                AGENTSVIEW_TEST_CMD=(go test ./...)
            fi
            run_isolated_tests "$AGENTSVIEW_DIR" "agentsview unit tests" "${AGENTSVIEW_TEST_CMD[@]}"
        else
            echo "Warning: AGENTSVIEW_DIR=$AGENTSVIEW_DIR is not a valid Go package directory; skipping."
        fi
    else
        echo "Skipping agentsview integration tests (AGENTSVIEW_DIR not specified)."
    fi
else
    echo "go CLI not found, skipping unit tests."
fi

# 6. Provenance + prior record. Computed here -- ABOVE the pass/fail gate -- so
#    the changelog delta below still prints when the audit has findings: a
#    breaking agy release is exactly when you want to read what changed.
GIT_SHA=$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo "unknown")
RECORD_DATE=$(date +%F)
if [ -n "$(git -C "$REPO_ROOT" status --porcelain 2>/dev/null)" ]; then
    TREE="dirty"
else
    TREE="clean"
fi

PRIOR_FP=""
PRIOR_VER=""
PRIOR_SHAPE_FP=""
PRIOR_SHAPE_SCOPE=""
if [ -f "$COMPAT_FILE" ]; then
    # Schema fingerprint: the first sha256 in the file (the "Schema fingerprint:"
    # line is emitted before the sidecar-shape line, so head -n1 is the schema).
    PRIOR_FP=$(grep -oE 'sha256:[0-9a-f]{64}' "$COMPAT_FILE" | head -n1 | sed 's/sha256://' || true)
    PRIOR_VER=$(grep -oE '\*\*agy version:\*\* *.*' "$COMPAT_FILE" | head -n1 | sed 's/.*\*\* *//' || true)
    # Sidecar shape fingerprint and its corpus provenance. A pre-shape record
    # is "not recorded"; a fingerprint without scope predates version-scoped
    # selection and is "not comparable". Neither state is drift or failure.
    PRIOR_SHAPE_FP=$(grep -E '\*\*Sidecar shape fingerprint:\*\*' "$COMPAT_FILE" | grep -oE 'sha256:[0-9a-f]{64}' | head -n1 || true)
    PRIOR_SHAPE_SCOPE=$(grep -E '\*\*Sidecar corpus scope:\*\*' "$COMPAT_FILE" | head -n1 | sed -E 's/.*`([^`]*)`.*/\1/' || true)
fi

# 7. Changelog delta. Surface what changed in agy between the recorded version
#    and the live one so the human -- and the agy-format-audit skill agent --
#    can scan the release notes for compatibility red flags. Read-only; the
#    delta never gates the audit. `agy changelog` is newest-first, one block per
#    version (header line "X.Y.Z:" + "·" bullets), blocks separated by a blank
#    line, so the delta is every block above the recorded version's header.
echo "--- Changelog Delta (agy ${PRIOR_VER:-?} -> ${AGY_VERSION}) ---"
if ! command -v agy &>/dev/null; then
    echo "agy CLI not found; cannot fetch changelog."
elif [ -n "$PRIOR_VER" ] && [ "$PRIOR_VER" = "$AGY_VERSION" ]; then
    echo "No new agy versions since last record (still $AGY_VERSION)."
    echo "(Re-recording would only refresh the verification date/commit.)"
else
    CHANGELOG=$(agy changelog 2>/dev/null || true)
    # NB: feed $CHANGELOG via here-string, never `printf ... | reader`. With
    # `set -o pipefail`, a reader that exits early (grep -q, awk `exit`) closes
    # the pipe and the upstream printf takes SIGPIPE (141), which pipefail then
    # propagates -- silently flipping a found match to "not found" and aborting
    # the whole script. A here-string is a redirection, not a pipeline: no
    # upstream process, so no SIGPIPE.
    if [ -z "$CHANGELOG" ]; then
        echo "agy changelog returned nothing; skipping delta."
    elif [ -n "$PRIOR_VER" ] && grep -qxF "${PRIOR_VER}:" <<< "$CHANGELOG"; then
        DELTA=$(awk -v stop="${PRIOR_VER}:" '$0 == stop { exit } { print }' <<< "$CHANGELOG")
        NEW_COUNT=$(grep -cE '^[0-9]+\.[0-9]+\.[0-9]+:' <<< "$DELTA" || true)
        echo "New since recorded agy $PRIOR_VER ($NEW_COUNT version(s)):"
        echo ""
        printf '%s\n' "$DELTA"
    else
        # No bound: NEW record, or the recorded version is older than the
        # changelog window. Show just the latest block rather than dumping all.
        echo "Could not bound the delta against recorded version '${PRIOR_VER:-none}';"
        echo "showing the most recent changelog entry for $AGY_VERSION:"
        echo ""
        awk 'NR>1 && /^[0-9]+\.[0-9]+\.[0-9]+:/ { exit } { print }' <<< "$CHANGELOG"
    fi
    echo ""
    echo "REVIEW: scan the notes above for compatibility-affecting changes"
    echo "        (schema / table / column, storage format, trajectory.json"
    echo "        shape, step payload types, encryption / sidecar, DB migrations)."
fi

# 8. Compatibility record (the COMPATIBILITY.md payload)
echo "--- Compatibility Record ---"

if [ "$AUDIT_OK" != true ] || [ -z "$FP" ] || [ -z "$SHAPE_FP" ] || [ "$READER_QUALIFIED" != true ]; then
    echo "Audit did not fully pass; no compatibility record produced."
    echo "=== AUDIT COMPLETED (with findings) ==="
    exit 1
fi

emit_record() {
cat <<EOF
# Compatibility

agy-reader is verified against the Antigravity CLI (\`agy\`) local session format
recorded below. This file is generated by the \`agy-format-audit\` skill and is
replaced wholesale on a qualified passing audit (\`audit_format.sh --record\`).
Do not hand-edit.

- **agy version:** $AGY_VERSION
- **Verified on:** $RECORD_DATE
- **agy-reader commit:** \`$GIT_SHA\` ($TREE working tree)
- **Schema:** user_version=$VERSION, $TABLE_COUNT tables, indices: $INDEX_LIST
- **Schema fingerprint:** \`sha256:$FP\`
- **Sidecar shape fingerprint:** \`$SHAPE_FP\`
- **Reader sync qualified:** ${#QUALIFY_IDS[@]} conversation(s) natively verified$QUALIFY_NOTE
  (newest session plus \`AGY_QUALIFY_SESSIONS\`) via $QUALIFY_SOURCE
- **Sidecar corpus scope:** \`$SHAPE_SCOPE\`
  — deterministic digest over the trajectory JSON's key-structure (see
  \`internal/shapefp\`); catches daemon RPC-response reshaping the schema
  fingerprint cannot see. Corpus-dependent: by default this is the sidecar
  paired with the newest DB; set \`AGY_SIDECAR_CORPUS\` to a stable curated
  corpus generated by the version under audit. A \`partial-<version>-scoped\`
  label means the corpus was not asserted to be fully re-serialized by that
  version, so its union may mask a path the version removed; the version in
  the label makes the next audit report \`not comparable\` instead of a
  falsely reassuring \`UNCHANGED\`. Re-sync every sidecar and re-run with
  \`--corpus-swept\` to earn the comparable \`explicit-version-scoped\` label.
- **IDE surface:** the Antigravity IDE (\`~/.gemini/antigravity\`) writes the
  same conversation \`.db\` schema, verified byte-identical against this
  fingerprint at Antigravity 2.2.1 (2026-07-02); only \`trajectory_meta.source\`
  differs (IDE=1, CLI=17). Spot-check the IDE copy read-only with
  \`ANTIGRAVITY_CLI_ROOT=\$HOME/.gemini/antigravity audit_format.sh\` — never
  \`--record\` from an IDE root.
EOF
}

# Drift detection against the previously recorded fingerprint (parsed above).
if [ ! -f "$COMPAT_FILE" ]; then
    echo "Status: NEW -- no prior COMPATIBILITY.md; this run would establish the baseline."
elif [ -z "$PRIOR_FP" ]; then
    echo "Prior COMPATIBILITY.md found but no fingerprint parsed; treating as new."
elif [ "$PRIOR_FP" = "$FP" ]; then
    echo "Status: UNCHANGED since last verified (agy ${PRIOR_VER:-?}). Format is identical."
else
    echo "Status: DRIFT -- fingerprint differs from recorded (was sha256:$PRIOR_FP)."
    echo "        Review the schema change before recording."
fi

# Sidecar-shape drift, reported alongside the schema status. Independent of the
# schema fingerprint: a change here with an UNCHANGED schema is exactly the
# blind spot this check exists to catch (daemon reshaped the trajectory JSON
# without a DB migration). Like schema DRIFT, it reports but does not gate
# --record -- the human/agent triages against the changelog delta above.
if [ -z "$SHAPE_FP" ]; then
    echo "Sidecar shape: not computed (${SHAPE_NOTE:-unknown})."
elif [ ! -f "$COMPAT_FILE" ]; then
    echo "Sidecar shape: NEW -- no prior COMPATIBILITY.md; this run would establish the baseline."
elif [ -z "$PRIOR_SHAPE_FP" ]; then
    echo "Sidecar shape: not recorded (re-run --record to capture the baseline)."
elif [ -z "$PRIOR_SHAPE_SCOPE" ]; then
    echo "Sidecar shape: not comparable -- the recorded baseline predates"
    echo "        version-scoped corpus provenance; re-run --record after review."
elif [[ "$SHAPE_SCOPE$PRIOR_SHAPE_SCOPE" == *unknown* ]]; then
    # Checked BEFORE the scope-equality test below, on either side of the
    # comparison. An unresolved agy version collapses every release to the same
    # partial-unknown-scoped label, so equality would match two different
    # releases and report a stale corpus as UNCHANGED -- the exact false
    # reassurance the scope label exists to prevent. Ordering it first also
    # means the mixed case (one side resolved) names the broken `agy --version`
    # instead of the generic "scope changed, re-record" advice, which would
    # otherwise walk the operator into recording another unusable label.
    echo "Sidecar shape: not comparable -- corpus scope has an unresolved agy"
    echo "        version ($PRIOR_SHAPE_SCOPE -> $SHAPE_SCOPE); fix 'agy --version'"
    echo "        so the label identifies a release, then re-record."
elif [ "$PRIOR_SHAPE_SCOPE" != "$SHAPE_SCOPE" ]; then
    echo "Sidecar shape: not comparable -- corpus scope changed"
    echo "        ($PRIOR_SHAPE_SCOPE -> $SHAPE_SCOPE); inspect and re-record."
elif [ "$PRIOR_SHAPE_FP" = "$SHAPE_FP" ]; then
    echo "Sidecar shape: UNCHANGED since last verified. Trajectory JSON structure is identical."
else
    echo "Sidecar shape: DRIFT -- structure differs from recorded (was $PRIOR_SHAPE_FP)."
    echo "        The daemon reshaped the trajectory JSON without a schema change;"
    echo "        agentsview rendering may silently degrade. Inspect the diff with:"
    echo "        (cd $REPO_ROOT && go run . shape-fingerprint --paths \"$SHAPE_CORPUS\")"
fi

if [ "$TREE" = "dirty" ]; then
    echo "WARNING: working tree is dirty -- commit '$GIT_SHA' does not capture"
    echo "         uncommitted changes. Commit first if this should be a citable"
    echo "         verification point."
fi

if [ "$RECORD" = true ]; then
    emit_record > "$COMPAT_FILE"
    cp "$COMPAT_FILE" "$REPO_ROOT/internal/doctor/COMPATIBILITY.md"
    echo "Recorded to: $COMPAT_FILE"
else
    echo "Read-only run. To record, decide the run qualifies, then either re-run"
    echo "with --record or paste the block below into $COMPAT_FILE:"
    echo "------------------------------------------------------------"
    emit_record
    echo "------------------------------------------------------------"
fi

echo "=== AUDIT COMPLETED ==="
