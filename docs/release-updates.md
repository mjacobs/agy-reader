# Updating the reader for a new agy release

This guide takes a new `agy` or Antigravity desktop release from "is it
supported?" to a pull request. Anyone can follow it. You need a checkout, the
new release signed in to your own account, and the tools listed under each step.
You do not need the maintainer's machine, saved history or review tools.

You do not have to do every step. A schema snapshot, a small fix with a test, or
an issue that quotes the reader's refusal is useful on its own. Say in the pull
request which steps you ran.

| Step | Needs the new release | Result |
| --- | --- | --- |
| [1. Set up](#1-set-up) | yes | a baseline build and a private work folder |
| [2. Exercise the release](#2-exercise-the-release) | yes | saved conversations that use what changed |
| [3. Check them](#3-check-the-conversations) | yes | which ones the reader refuses, and why |
| [4. Compare the schema](#4-compare-the-schema) | only its program file | a snapshot and its differences |
| [5. Fix and test](#5-fix-and-test) | no | a code change with tests |
| [6. Add a public fixture](#6-add-a-public-fixture) | yes | a safe test conversation |
| [7. Open the pull request](#7-open-the-pull-request) | no | a change ready for review |

The maintainer then does the [remaining steps](#what-the-maintainer-does-afterwards).

## Keep your data private

Conversations, sweep output, logs and daemon responses can hold your prompts,
files and account details. Keep them outside the checkout and never attach them to
an issue or pull request. Share counts, field names, tool names and the reader's
refusal reasons instead. Only fixtures made in [step 6](#6-add-a-public-fixture)
belong in the repository.

## 1. Set up

Install these first:

- Go 1.25 or later from [go.dev](https://go.dev/dl/). Ubuntu's own Go package
  leaves out a license file that one of the tests needs.
- Git, `make`, Python 3 and the `sqlite3` command.
- A C compiler with its headers, such as `build-essential` on Ubuntu or the Xcode
  command line tools on macOS.
- agy, using the command in
  [its README](https://github.com/google-antigravity/antigravity-cli#installation).
  If your shell cannot find `agy` afterwards, add `~/.local/bin` to your `PATH`.

Start `agy` once and sign in. Over SSH it prints a link to open in a browser on
another computer. A new sign-in also shows Google's terms and asks whether it may
collect your interactions. Read that before you decide; the reader does not need it.

Read the last qualified version in [`COMPATIBILITY.md`](../COMPATIBILITY.md) and
its report in [`docs/compatibility/`](compatibility/). Then read every newer
release block in `agy changelog` and note what could change a saved conversation:
new tools or tool options, new kinds of step, compaction, subagents, storage. An
agy that was already up to date still needs checking if it is newer than that
version.

Update agy, then build the reader from an unmodified `main` before you change
anything. You will run this baseline and your own build on the same conversations.

```sh
agy update
work=$(mktemp -d "${TMPDIR:-/tmp}/agy-release.XXXXXX")
mkdir "$work/exercise"
go build -o "$work/baseline" .
git rev-parse HEAD
agy --version
python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' \
  "$(command -v agy)"
```

Note the commit, version and hash for the pull request. If `agy` on your `PATH` is
a launcher script, hash the program it starts instead. Your system may clear its
temporary folder, so choose another place for `work` if this will take days.

## 2. Exercise the release

Put small made-up files in `$work/exercise`, including a marker file with a
distinctive word. Start the new agy there and give it a prompt like this one:

> Read the current release block in `agy changelog` and the files in this folder.
> Identify the changes since [last qualified version] that could affect a saved
> conversation. Exercise [specific release behavior] using [named files and
> ordinary tools]. Read the marker file afterwards so we can check that the
> conversation continued. Describe which tools you actually invoked, what each
> returned, and which changes you could not exercise here. Limit this session to
> these files and harmless local actions. Leave security fixes, account changes,
> remote operations and system configuration outside the exercise.

Add a follow-up turn, a subagent, or an interactive action such as `/compact` when
the change needs one. Some data is saved only then: in agy 1.5.18, a subagent that
had already finished gained new fields after compaction.

You can also give the prompt with `agy -p "PROMPT"`, which saves a conversation
and exits. It cannot ask for permission, so it refuses commands that you have not
allowed. Allow only the ones you need, for that run only:

```sh
agy --settings '{"permissions":{"allow":["command(agy changelog)"]}}' -p "PROMPT"
```

Note each conversation's ID, including subagents. Agy's own summary is a lead, not
proof. The saved conversation and the reader's output decide what happened.

[`scripts/agy-pair.py`](test-pair.md) can start agy and a reader together, which
makes sure that the reader talks to the agy you started. Its default mode is for
single-user machines only. For the desktop app, run the same kind of exercise in
the app and use its store, `~/.gemini/antigravity`, in the next step.

## 3. Check the conversations

The reader needs a running agy that it can sign in to. An idle `agy` that you
opened normally usually does not qualify. Use the pair from step 2, or start agy's
background server, which works after `agy -p` too:

```sh
AGY_ENABLE_SHARED_SERVER=1 agy server start
```

If several are running, use `doctor` to confirm which one the reader found, or
[select one](format-audits.md#prerequisites). One started before the update still
runs the old version.

```sh
root="$HOME/.gemini/antigravity-cli"   # desktop app: "$HOME/.gemini/antigravity"
"$work/baseline" --root "$root" doctor
"$work/baseline" audit-sweep --root "$root" --out "$work/sweep-baseline"
"$work/baseline" audit-qualify --root "$root" \
  --manifest "$work/sweep-baseline/manifest.json" ID...
```

`doctor` may warn that agy is newer than the reader. It lists conversations as missing or
stale, and exits with 1 before their first sync. That is expected. The sweep
reads every conversation in that store, so it can take a while with a long history.
It writes no transcripts to the store, though agy can update the store as it loads
conversations. `failures=0` in its summary means that they were fetched and
rendered. Only `audit-qualify` shows that the reader can verify the ones you
name.

Also export each exercise conversation without agy, and check that the Markdown has
the marker and the tool results you expect:

```sh
"$work/baseline" export-offline --format=md --out="$work/ID.md" \
  "$root/conversations/ID.db"
"$work/baseline" export-offline --format=json --out="$work/ID.json" \
  "$root/conversations/ID.db"
```

Then run the [format audit](format-audits.md#compare-and-record) without
`--record`, with the same IDs separated by spaces:

```sh
ANTIGRAVITY_CLI_ROOT="$root" AGY_QUALIFY_SESSIONS="ID..." \
  AGY_SIDECAR_CORPUS="$work/sweep-baseline/corpus" \
  skills/agy-format-audit/scripts/audit_format.sh --corpus-swept
```

It compares the database and transcript structure with the last release and prints
a record that you can quote. `DRIFT` in the sidecar shape is normal for a small
store, because the recorded shape comes from many more conversations. A changed
schema is worth reporting.

If everything verifies, there may be nothing to fix. A snapshot, a fixture and the
results are still a useful pull request.

## 4. Compare the schema

Follow [`agy-proto-snapshot`](../skills/agy-proto-snapshot/SKILL.md) to save the
definitions inside the new program and compare them with the last snapshot in
`artifacts/proto-snapshots/`. It needs Python protobuf, `grpcio-tools` and Go, and
never runs the program. For the desktop app, use its bundled `language_server`.

If the folder already has a snapshot of the same program, the tool refuses to
overwrite it. Use that one; there is nothing to add.

A new definition shows what agy could save. It does not show that any conversation
contains it.

## 5. Fix and test

For each refusal, find the saved field or tool result behind it and how agy
presents the same data. [Supported formats and limits](completeness.md) describes
the existing rules, and the code is in `internal/completeness/`.

- Make the smallest change that accepts what you saw. Keep refusing forms you have
  not seen, and keep the behavior for earlier releases.
- Add a regression test. Also show that changing or removing the affected value in
  a **test copy** is refused.
- If the reader needs a new definition, follow
  [Schema provenance and maintenance](completeness.md#schema-provenance-and-maintenance).
  If that is more than you want to take on, open the pull request with the snapshot
  and describe the refusal.

Build your version and repeat [step 3](#3-check-the-conversations) with it,
writing to a new output directory. Conversations that verified with the baseline
must still verify. To avoid mistaking an outdated copy in agy's memory for a
problem in the reader, restart agy first.

## 6. Add a public fixture

A fixture lets everyone's tests cover the release from then on. Do not make one
from your own store, even from the exercise: agy also saves details of your setup,
which the scrubber may not recognize.

[`scripts/capture_public_corpus.py`](../scripts/capture_public_corpus.py) runs
prompts in a temporary home folder with none of your settings or conversations.
Before you run it, note that:

- it uses your agy sign-in and your quota;
- it skips agy's permission prompts, so tools run as you without asking. The
  temporary folders do not confine them, so use only harmless prompts;
- it needs agy's sign-in file in `~/.gemini/antigravity-cli/`, and stops if there is
  none, as when agy keeps your sign-in in the macOS keychain;
- it covers the CLI's `agy -p` mode only, not the desktop app or interactive
  actions such as `/compact`.

If the script cannot capture the change, describe the conversation's structure in
the pull request and build a synthetic case by hand.

1. Add an entry for the new behavior to `DEFAULT_EXERCISES` in the script. Give it
   a `slug` that no existing case uses.
2. Capture only that entry. `--id-start` must be higher than every ID in
   `testdata/validation/`. It takes a decimal number, while the IDs end in
   hexadecimal.

   ```sh
   python3 -B scripts/capture_public_corpus.py --live --only SLUG \
     --id-start 4096 --out "$work/fixture"
   ```

3. Read both JSON files from start to end. The scrubber cannot recognize every
   kind of private text.
4. Copy the case folder, named `live-SLUG`, into `testdata/validation/cases/` and
   add it to `testdata/validation/manifest.json`. See
   [Adding new release fixtures](validation.md#adding-new-release-fixtures) for
   the fields and the rules on names and addresses.
5. Run `make validate`. It picks up the new case from the manifest.

## 7. Open the pull request

Run the checks that CI runs:

```sh
go mod download   # one test needs every module, even unused ones
make check PYTHON="$py"
go test -race -count=1 ./...
```

`$py` is a Python with the
[snapshot tool's packages](../skills/agy-proto-snapshot/SKILL.md#requirements).
`make check` also needs [golangci-lint](https://golangci-lint.run/), built with a
Go version at least as new as yours; 2.16.0 works with Go 1.27. If you lack
either, run `make validate` and `make test`, and let CI do the rest.

Run the two suites one after the other, because some tests depend on timing. Each
takes about 10 minutes on four cores.

Put a snapshot in its own commit. Leave `COMPATIBILITY.md` alone: the reader uses
it to tell people which release was fully checked, so the maintainer records it
after the last checks.

In the description, include:

- the agy or desktop version, your operating system and the program's SHA-256;
- what the exercise did, and which changes you could not try;
- how many exercise conversations each build verified, and each refusal reason;
- the format audit's schema and shape results;
- which steps you skipped.

State only what a command showed you, and keep its output until the pull request is
merged in case a reviewer asks.

## What the maintainer does afterwards

You can stop at the pull request. The maintainer:

- rechecks a large private history for regressions;
- records the release in `COMPATIBILITY.md` and writes its report;
- runs the project's own review and merges;
- installs the merged reader and checks it against live conversations.

These steps are in the
[`agy-release-update` skill](../skills/agy-release-update/SKILL.md).
