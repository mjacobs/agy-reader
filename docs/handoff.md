# Hand a session to another agent

`agy-reader handoff` writes a short Markdown file about one saved conversation.
Someone without the session store can read it and see what was asked, what
changed, which checks ran and what is still open.

```bash
agy-reader handoff latest --out handoff.md
agy-reader handoff 22222222
```

**Read the file before you share it.** Values that look like secrets show as
`[REDACTED]`, but masking works by pattern and can miss some. It doesn't look
for names of people, customers or projects. The command sends nothing anywhere
and makes no model call.

Without `--out` the text goes to standard output. `--out` creates a new file
that only you can read. It refuses a name that exists, a link and a folder
inside a session store. Selection and `--root` work as for
[`show`](offline-export.md#read-saved-conversations).

## What it contains

1. **What was asked**: the first request and up to five recent ones.
2. **Where it stands**: what is recorded as done, the last check with an exit
   code, what was not checked, and what is open. That covers failed checks,
   commands and tool calls, turns that ended early and a request without a
   reply. It is worked out from the whole recording. A failure is cleared only
   by a later result of the same command in the same folder. Exit 1 from a
   plain `grep`, `rg`, `diff`, `cmp`, `test` or `which` is an answer, not a
   failure. The newest 20 open items are listed, checks first, with a count of
   the older ones. A canceled turn stays listed after the work was resumed.
3. **Decisions and claims**: the agent's five most recent replies. The
   recording doesn't mark which statements are decisions. A reply that says
   tests passed stays here and never counts as a check.
4. **Files changed, checks and other commands**: what the recording shows, by
   the same rules as the [session brief](offline-export.md#session-brief).
   `cd app && go test ./...` is listed as another command because its exit code
   may not belong to the test. Each command shows the folder it ran in, if
   recorded.
5. **Original session**: the session ID, the state of the saved copy, and
   warnings about missing or older data. Each item above names its step.
6. **Left out**: how much was shortened or omitted, and why.

## What it leaves out

- Command output, diffs, file contents, attachments and the agent's thinking.
  Code blocks in messages are removed too. When it isn't clear where a block
  ends, the text after it can go with it, and the message says so.
- Local paths. A file in the workspace appears as `[workspace]/api/server.go`
  or by its relative path. Other absolute paths, paths under a home folder and
  `file://` links become `[local path]`. A second workspace is `[workspace 2]`.
- Messages after 1,200 characters, commands after 160, and all but the last ten
  events of a kind. The whole text stays under 30,000 characters. That counts
  characters, not bytes, so text in other scripts or with emoji makes a larger
  file.

`--excerpts` adds the masked steps that the handoff names, with diffs and
command output. Each is cut at 3,000 characters and the file stays under 60,000.
Local paths, attachments and the agent's thinking are still left out. Use it
only when the reader needs the detail, since raw output is where private data
is most likely.

## What it can't recognize

- **A log pasted into a message without a code block stays**, up to the first
  1,200 characters of the message. The file's own "Left out" part says so.
- Web routes such as `/health` and `/api/users` stay, and so does any other
  name with a single slash, such as `/acme`.
- The end of an unquoted path with spaces can remain. So can relative paths,
  user names in addresses such as `sam@host`, local paths inside an ordinary
  web address, and slashes written as HTML or octal codes.

## From an MCP client

The [MCP server](../README.md#mcp-server) returns the same text from
`get_handoff` with a `session_id`. It writes no file and offers no excerpts.
