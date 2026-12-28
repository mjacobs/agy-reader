# Windows (experimental, amd64)

Build the CLI and MCP server from a Git checkout on Windows x86-64. Open
PowerShell at the repository root with Go 1.25+ and Git on `PATH`.

```powershell
.\scripts\build-windows.ps1 -Plain
.\bin\agy-reader.exe --version
.\bin\agy-reader.exe --list
.\bin\agy-reader.exe export last --format=json --out=chat.json
```

Omit `-Plain` to embed the console manifest, icon and product metadata using `go-winres` on PATH. The output is two native console programs; no service, WSL, SQLite CLI or C compiler is required. Use a local NTFS folder. Existing export targets are refused. Exports are **not redacted**. Prefer `--out` over shell redirection so the program can apply a protected DACL at creation.

`--root` points to the store containing `conversations`, not the folder of individual databases. For example:

```powershell
$store = Join-Path $env:USERPROFILE '.gemini\antigravity-cli'
.\bin\agy-reader.exe export --root $store last --out=chat.md
```

The `show` commands printed by `search`, `brief` and `history`, and the `--sync`
commands printed by `doctor`, `audit-qualify` and `--watch`, use PowerShell 7.3+
quoting on Windows. Run them in `pwsh` with `agy-reader.exe` on `PATH`. If a
store path is masked, set `$env:ANTIGRAVITY_CLI_ROOT` to that store before
running the command. Check the value first if you switch between stores.

Configure a local MCP client to launch `bin\agy-reader-mcp.exe` by absolute path over stdio. Optional arguments: `--root`, followed by the absolute store path. No network listener is needed. This reader uses the existing offline SQLite/protobuf implementation. Windows metadata is captured by handle; persistent verification reuse stays disabled without a reliable boot identifier.

Offline export recognizes saved drive-letter file reads and edits, including a call and payload that differ only in slash direction. It also handles a Windows MCP result pointing to the same step’s own output and a recorded background cancellation with exit code 1. These are offline reconstructions, not verified daemon mappings. Unknown or inconsistent records can still stop an export. Use `--format=md` for Markdown or `--format=json` for one JSON document, not JSONL. The parent directory must already exist.

## Scope and limits

- Windows tests use synthetic data, a mock daemon and an actual stdio child. They do not certify a real Antigravity version or live store. Linux/macOS process discovery is not ported. Log discovery and the existing explicit daemon settings remain available; never put credentials in command lines or logs.
- Keep `--watch` off production stores until live discovery, concurrent archive moves, handle sharing, daemon restart and permissions are independently validated. An open watch lock can prevent renaming a store directory. During copy verification, open handles can also prevent archiving a database or its write-ahead log (WAL).
- Windows folder permissions, symlink privileges, UNC/network filesystems, redirected profiles, cross-account access and other architectures require separate qualification. A local Windows test run is not a full Unix regression pass.

## Windows CI and local checks

The [Windows (experimental) workflow](../.github/workflows/windows.yml) runs on
Windows Server 2025 for pull requests and pushes to `main`. You can also run it
manually from GitHub Actions. It reports results separately so a Windows failure
doesn't block Linux or macOS releases.

To run the same checks locally, use PowerShell 7.3 or newer at the repository root. Put
Go's bin directory on `PATH` and use an account that can create both file and
directory symlinks.

```powershell
$env:CGO_ENABLED = '0'
go vet ./...
go install github.com/tc-hib/go-winres@v0.3.3
.\scripts\build-windows.ps1
.\scripts\test-windows.ps1
```

The job builds both executables with their Windows resources and runs
`--version` on each. It runs `go test -count=1 ./...` and checks that required
tests actually passed. These include running generated commands through
PowerShell and checking the arguments received by a native program.

When Windows reports a sharing violation on an open SQLite database, the
suite skips the live rename matrix. A separate required test replays a saved
WAL with and without a newer reply and compares the recovered data to SQLite.
That check leaves live renames unverified. CI uses a mock daemon and publishes
no release archives.
