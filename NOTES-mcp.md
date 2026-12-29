# MCP server: notes for Matt

Written on branch `mcp-server`, on top of the agy 1.5.31 work, for a fast-forward onto local
`main`. Nothing is pushed and no PR is open.

## What works

`agy-reader-mcp` is a read-only MCP server over stdin and stdout. Agents can list, search and
read your saved sessions from the CLI, IDE and T3 Code stores. The README has setup steps for
Claude Code and opencode.

It is a separate binary (`cmd/agy-reader-mcp`, with the code in `internal/mcp`) because a
subcommand would have meant editing `internal/cli/cli.go`. No existing Go file changed.

| Tool | Arguments |
| --- | --- |
| `list_sessions` | `since`, `until`, `workspace`, `model`, `limit`, `offset` |
| `search_sessions` | `query`, the same filters, `matches_per_session`, `limit`, `offset` |
| `get_session` | `session_id`, `start_step`, `step_offset`, `max_steps`, `max_chars` |
| `get_tool_calls` | `session_id`, `name`, `include_results`, `max_chars`, `limit`, `offset` |

- Sidecars come first. If one is missing or damaged, the session file is read with the
  `export-offline` code. `get_session` and `get_tool_calls` also do this when a sidecar is
  older than its session file. Listing and search use the older copy and say so, because
  decoding a session file can take seconds.
- About 600 conversations survive only as sidecars, because agy deleted the originals. They are
  listed and searched too.
- Session directories stay untouched. SQLite can create files beside a database even when it
  opens it read-only, so databases are read from memory or from a private temporary copy. A
  test compares every file before and after all four tools run.
- When two stores hold the same session id, the first one with the session file wins.
- There is no search index on disk, since that would be a second copy of private transcripts.

## Redaction

Hidden: known token formats, long opaque keys with a vendor prefix, private keys, auth and cookie
headers, passwords in URLs, values of secret-sounding names, and every `NAME=value` with an
upper-case name. Output is withheld for commands such as `env`, `printenv X` and `gh auth token`,
and contents are withheld for files such as `.env` and `id_ed25519`. Redaction runs before paging
and before a search match counts, so a page break can't expose half a token and a search can't
confirm a guess.

A block of environment variables is hidden up to its closing bracket, whatever its values hold. It is
known by its name (`env`, `environment`, `containerEnv`, `env_vars`), as an object or list in JSON or
code, a block in YAML, a section in TOML or `ENV` in a Dockerfile. If the text is cut before the
bracket, all that follows is hidden, up to the next file or part of a diff or of `grep` output. In
`${NAME:-value}` the value is hidden for an upper-case or secret-sounding name; a small number, a switch
or a plain folder such as `/tmp` stays. The numbers and file names that `grep`, `cat -n` and `bat` put
before a line do not hide a block from this.

In code, the literal that belongs to a secret-sounding name is hidden also when a type, a call or an
operator stands between them, as in `API_KEY: str = "x"`, `getenv("DB_PASSWORD", "x")` or
`password == "x"`. The same goes for XML, property lists, SQL passwords and user names with a password
in front of `@tcp(`. In Markdown, the value after a bold label, in the next cell of a table or below a
heading such as `Password` is hidden. Types, short words such as `required`, numbers and names of
settings stay. A value that PowerShell, `setx` or fish puts in the environment is hidden whatever its
name, as with `export`.

Commands that print the environment are recognized in PowerShell and `cmd` too, such as `gci env:`,
`$env:NAME` or `echo %NAME%`, and in programs such as `awk`, `jq`, `lua` or `systemctl show`. Paths such
as `$env:TEMP` do not count unless they are all that is printed.

Commands of secret stores, such as `kubectl get secret`, `terraform output` or `gcloud secrets versions
access`, are recognized with options in any place. The list is in `internal/mcp/secretstores.go`.
A file named just `token`, `password` or `api_key` counts as a secrets file when it is viewed or
printed, but a folder or a source file such as `token.go` does not.

Text with percent escapes is checked as written and as it reads decoded, since a link's label shows
the decoded name: `%5F` in a token is an underscore, and `%255F` is one after two rounds. Only the
part that holds the secret is replaced. The rest of an address keeps its spelling. The path of a
secrets file is recognized the same way, so the contents of `%2Eenv` are withheld like those of `.env`.
In `api%5Fkey=one%2Ctwo` the encoded comma is part of the value, as it is after a plain `api_key=`.

An escape such as `\n` or `\u001b[31m`, as JSON writes it, and a real terminal code count as a space in
front of a key, although they end in a letter. Other spellings count too, such as `\33[31m`, `^[[31m`
and `#033[31m`. A sign written as `\u0026` or `\x26` counts as a sign. The text as written is checked
as well. At the start of a line, a terminal code does not keep an assignment such as `region=eu west`
out of a run of three or more, which is hidden whole.

Limits:

- It works by pattern. A secret with no recognizable form, in ordinary prose, gets through.
- A password behind a quote that is never closed may be shown. A quote left open in one field can also
  hide the start of the next field on the printed page, but only by accident, so a password without a
  label is not hidden reliably there.
- When a web address holds an encoded quote (`%22`) that nothing closes, hiding ends with the address,
  or with the text if a name such as `password=` or `key:` follows the quote.
- A terminal code between a word such as `Bearer` and its token, or inside a key, can still leave the
  secret visible.
- A key stays visible directly after a colour that has lost its ESC (`[31m`), after `\033c` and other
  written codes of one letter, and after bytes above 127 written in octal, such as `\342`.
- A line with an escape or terminal code directly in front of what may be a key is checked twice. A
  conversation of source, JSON logs and coloured diffs takes about 35 to 55% more processor time to
  show for it.
  The text around such a line needs 20 bytes or more of memory for each byte.
- Checking the decoded forms takes memory: about 20 to 35 bytes for each byte of a step that has a
  percent escape anywhere, and up to about 120 in made-up text full of escaped line breaks. A step
  without escapes needs about one. Each step is masked whole before the text is cut to a page, so a
  smaller page does not lower this, and there is no limit on the size of a step.
- When a command prints a variable with `echo`, `printf`, `print`, `<<<` or a here-document, its whole
  output is hidden unless the server can tell that the command set the variable first, as in
  `n=1; echo $n`. It reads only simple shell syntax and hides the output of anything else, such as a
  script with a `case` or a function. On 8,441 real tool calls this hid 13 more outputs than
  guessing did. A variable printed some other way, such as by a program the command runs, can still
  show. `NAME=value` lines are hidden either way.
- A secret in a plain sentence, such as "the password is x", gets through unless it stands in quotes or
  backticks. So does one in a table cell that holds other words as well.
- An unquoted secret of several words is hidden in full only when its name starts the line, as in
  YAML. In the middle of a line, only its first word is.
- A line from an `environment:` block is recognized by the block's heading. Without the heading, a
  value with an ordinary name still shows when a command prints that line, as `grep region
  compose.yaml` does, or when only part of the file was read. Matches of agy's built-in file search
  are covered: every value from a settings file is hidden there, harmless ones too. A settings line
  quoted in another kind of file, such as Markdown or a script, is not.
- A block of variables in YAML or TOML that is written as one JSON string, with `\n` for its line breaks,
  is not recognized in plain output, and neither is a block whose names or line numbers are coloured, or one
  behind numbers in other forms, such as `L5:` or `5)`. Except between colour codes, values of
  upper-case or secret-sounding names are mostly hidden there all the same.
- If `printenv X` runs in the background and a later step reports its output, that bare value
  is not recognized.
- It hides some harmless text, such as `GOOS=linux`, and all the output of a command that
  echoes an environment variable.

## Test results

Every Linux CI step passed again after the rebase: gofmt, `go vet`, build, `go test -race ./...`
(17 packages), the proto printer and both Python helper runs (215 tests each). golangci-lint
passed too, with 2.16.0 where CI pins 2.5.0. A macOS `go vet` passed; the macOS tests were not run.
`agy-check` isn't installed on this machine, so I ran the CI steps instead.

One run had a failure outside this work: `TestRunWatchLoopStalledACPDaemonBoundedAndCancelable` in
`internal/watcher` missed its 5-second limit while the machine was busy. It passed three reruns in a
row. I committed 68c1e70 before noticing that failure; every other commit followed a passing run.

The new code has 36 tests and a benchmark, using made-up sessions and fake credentials built at
run time. They cover 92% of `internal/mcp`.

Checked against your real sessions, with nothing from them committed:

- **Read-only:** a system call trace of the server covered all four tools and 40 sessions. It
  showed more than 3,000 file opens in the stores, all for reading, no changes there and no network sockets.
  Temporary copies of databases in use were deleted.
- **Redaction:** I ran gitleaks over the server's output for several random samples of 250 or
  400 sessions. An early run found a real-looking API key that got through. I
  added general rules and a test for that case, and later scans no longer found it. The last
  scan, 250 sessions and 91 MB on the rebased code, left only hashes, public-key fingerprints
  and one RSA public key.
- **Speed:** with about 1,900 sessions, the first listing took 0.7 to 2.2 seconds and later ones
  less than 0.2. A search of all 3.7 GB took about 1.5 seconds.
- **Clients:** opencode 2.5.1 connected to the server. Claude Code accepted the `claude mcp add`
  command, but I did not see it connect: it skips the check in a folder you haven't trusted.
  I used throwaway configs, so your own client settings are unchanged.

## Code review

Wu's automatic review (OpenAI, since Claude wrote this) read each commit. I fixed all 16 findings
from the first two rounds and, from the rounds after that, all but one that could expose a hidden
value. That one and three search gaps were fixed later; see "Fixed since" below. These are left, all
rare:

- If two stores hold the same session, and the copy with a session file can't be read, a good
  sidecar in the other store is not used.
- A linked database can be reported as newer than its sidecar when it isn't. The text returned is
  still right. The proper fix is in `internal/discovery`, which should use the times of the linked
  file; I left that package alone.
- If a step also records commands the agent considered but did not run, and one of those names a
  secrets file, the output of the command that did run is hidden too.
- Some harmless output is hidden because a command looks as if it prints the environment, such as
  `grep env < settings.txt` or `grep -F 'env(' app.py`. When it isn't clear what a command prints, the server hides the output.
- Some code that sets a secret-sounding name is hidden, such as `token = parts[i+1]`.
- If a step doesn't say which call it ran, every earlier call that has no step shows as `UNKNOWN`,
  even one from an earlier turn that certainly never ran.
- If you restore a database under a session name that already has an equally new or newer sidecar,
  the server returns the sidecar's text, which may be from the old conversation.
- A numeric argument with a secret-sounding name, such as `maxToken`, is hidden in a way that leaves
  the arguments text invalid as JSON.
- `get_tool_calls` shows `call_mcp_tool`, without arguments, for a saved MCP call whose details are
  only inside its result. Filtering by the real tool name misses it.
- A sidecar that holds only `{}` and is newer than its session file makes the session look empty.
- If a parent link is repaired while the server runs, listings can show the old parent until a restart.
- `since` goes by when the last step started, so it can leave out a session whose last command started
  before that time and finished after it.
- `get_tool_calls` doesn't give the file path for some failed file reads.
- If a step changes between two page requests, the second page can skip a few characters.
- If you take away read access to a sidecar while the server runs, listings still show its title.
- A T3 Code store created while the server runs is not seen until a restart.
- If a session can't be read because the disk is full, listings leave it out until the server restarts.

Nine reviews of the branch found 47 different issues. Thirty are fixed. Twenty-five of those exposed
secrets: cookie values, YAML values, unquoted passwords, authorization headers, signed links and,
most often, environment variables printed by a command. Because the reviews kept finding new shell
code that got past the checks for that last group, the server now hides such output by default.
Sixteen were in the list above. The other, that one-step pages come back empty, was wrong; a test now
covers it. Reviews kept finding new ways to write a secret, so expect that others remain.

### Fixed since

- The last page of `get_session` reports the five most recent turns recorded
  as ending early. A cancellation alone does not say what caused it.
- `env -vu TERM` and the other ways to write an option of `env` with its value (`-iu X`, `--uns X`,
  `-S '-u X'`, BSD's `-P`) no longer pass for a command that runs a program. On 12,000 random
  argument lists, the check never cleared one with which GNU `env` 9.4 printed the environment.
- A token that agy saved in two pieces of one reply was redacted piece by piece, so its second half
  showed. The pieces are now joined first.
- Output is also withheld for `declare -p NAME`, `typeset -p`, `readonly -p`, a bare `declare`,
  `bash -c set`, and `ps` with an option that shows each program's environment, such as `ps axe` or
  `ps -auxe`. On thousands of random option lists, that check was compared with procps 4.0.4 too.
- Transcripts and search include the saved matches of agy's built-in file search. Matches from
  secrets files are withheld, and the rest are redacted before they get line numbers: a review found
  that numbers hid a YAML `env:` block from the check. Output of `grep -n` and `cat -n` had the same
  gap. agy also saves a raw copy of the output; it is left out, because its lines can't be judged by
  file.
- Search finds a word saved in pieces, and orders sessions by their last step. The first search
  after a start now takes as long as a first listing, since it reads every session's times.

The reviews did not file their findings as wu issues, so they still show as open there.

## Waiting on you

1. **Packaging.** `make install` and the release archives build only `agy-reader`. If you want
   `agy-reader-mcp` in them, the Makefile needs a small change.
2. **Changelog.** I left `CHANGELOG.md` alone to avoid a conflict. Suggested entry under Added:
   "`agy-reader-mcp`, a read-only MCP server, lets agents list, search and read saved sessions.
   It hides values that look like secrets. See the README."
3. **New dependency.** The server uses the official Go MCP SDK, v1.8.0. Only the new binary links
   it, but `go.mod` gains it and seven indirect modules.
4. **A key in your session history.** The key that the scan found is stored as plain text in a saved
   transcript. It came from a file with `api_key` in its name. Consider replacing that key.
5. **One damaged sidecar.** A conversation from July 2026 has invalid JSON and no session file left
   to rebuild it from. The server skips it with a warning that gives its id.

The daemon and protocol code need no change.
