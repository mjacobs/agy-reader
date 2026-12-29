# agy 1.6.5 compatibility

The updated reader syncs and exports conversations written by agy 1.6.5. The
previous build verified all 1,801 conversations in the CLI store under agy 1.6.5,
but it refused 34 of the 66 made for this check, including all ten interactive
sessions. The updated build verifies all of them.

## What changed

agy 1.6.5 words one saved error differently. When a PreToolUse hook denies a call
and gives no reason, the error now names the hook.

The other forms came from trying more ordinary actions than earlier checks did. The
reader now accepts them:

- a call that the user rejected or canceled at its permission prompt, and the other
  calls of that turn, which never started;
- a command that ran after "Yes", with any mix of a notification timeout, leaving the
  sandbox and running as a daemon, or after "always allow in this conversation";
- a command canceled while it ran in an interactive session;
- a call that a hook denied, for sixteen tools, also when an earlier hook allowed it;
- a file call whose path is relative, a web address or empty, which agy refuses;
- a file call that names its file by a `file://` address.

[Completeness](../completeness.md#calls-stopped-before-they-ran-and-file-addresses-in-agy-165)
describes each rule.

The conversation and tool definitions in the
[schema](../../artifacts/proto-snapshots/agy-1.6.5-effda63696d5/snapshot.json)
gained three fields since 1.6.4 and lost one message and one enum. The new fields are
`media_output_note` on a file read, `battle_id` on a conversation, and `enable_youtube`
in the settings of the read tool. None was seen saved, and the reader still refuses them.

The program's text says that `read_file` can take a YouTube address. It did not work on
the account used here: agy refused it like any other web address. A conversation that
saves one of the new fields will be refused until the reader learns it.

## Release exercise

The 66 conversations hold 1,165 steps. Forty started with `agy -p` in a private store,
and 16 are their subagents. Ten are interactive sessions in the live store, one of them
a fork.

- One headless conversation read the release notes, used a skill, and started a subagent
  in its own Git worktree. In a later turn it messaged the subagent and made two edits.
- Others read pictures and PDFs with a Claude and a Gemini model. Gemini also read Office
  files, video and sound, which agy refuses for the Claude model. Others started subagents
  down to the nesting limit, ran a two-worker swarm, called a local MCP server, or were
  stopped by `--print-timeout`.
- Five folders had PreToolUse hooks. Four refused calls, with a reason, an empty one or
  none, and one allowed every call. One set of prompts asked for each tool once.
- In the interactive sessions, edits, new files, commands, reads outside the folder and
  an MCP call were answered "Yes" or "No", and some commands "always allow in this
  conversation". Calls were canceled at their prompts, before they started and while
  commands ran. A question was answered and another skipped. One session was compacted and then forked.

The updated reader verified all 66 against the full and ordinary responses. Offline JSON
matched every ordinary response after removing only reader-owned metadata, and Markdown
kept every step. All 342 altered copies of a response were refused.

## CLI store

A fresh 1.6.5 daemon reopened private copies of the CLI store and fetched and rendered
every conversation. The previous build ran as six parallel parts with one daemon each.
The updated one ran once, with the exercise added.

| Result | Previous build | Updated |
| --- | ---: | ---: |
| Verified without source-only fields | 1,790 | 1,856 |
| Verified with declared source-only fields | 10 | 10 |
| Verified, executor metadata checked but not saved | 1 | 1 |
| Not verified | 0 | 0 |
| Total | 1,801 | 1,867 |

The 1,801 shared conversations kept their steps and gave identical ordinary responses in
both runs. So did the 1,457 shared with the 1.6.4 audit. The five that audit could not
verify in full now do, with the previous build too.

## Format and limits

SQLite remained at user version 1 with seven tables, two indices and the
[same schema fingerprint](../../COMPATIBILITY.md). The sidecar union went from 2,503
to 2,541 paths: 41 more and three fewer. The additions are answers to questions, discovery
settings for workflows, and agent settings under a checkpoint. The
three that are gone belong to a hook that asks the user for permission, which this exercise
did not include. The new shape fingerprint is
`sha256:8ace3c63e496da93ff6beb0ba680a5f46493ef5e5dd096227eec2bcc0fd55695`.

The exercise did not cover a hook that asks, an answer stored in the settings, remote
sessions, plugins, ACP, the web interface or shared servers. Antigravity desktop was still 2.43.1, which its
[own report](antigravity-2.43.1.md) covers, and was not checked again.

## Reproduction

- agy 1.6.5 Linux executable SHA-256
  `effda63696d55f797d5035dcbb36337b02d74ac627c1d01ea2919feef2007056`.
- Previous build: commit `a4db0da718b62741642a35cd8074340a8cf5963a`, reader SHA-256
  `b7ca01491d4cc01b452220329591bffd355f9e99c0b5d5e5f220f8d9c13217af`.
- Updated decoder: commit `6f934d7971bf53bab72dd5e877089ed93e2a65d0`,
  tree `f8301c9e99e215773b7b0b54f3879dc53b61f0ce`, reader SHA-256
  `82fa278170b3a6b4cf8788658042641b048112fa96ed1510746ab202dcc2fab3`. The recorded
  sweep used this build.
