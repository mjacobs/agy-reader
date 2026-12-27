# Windows (experimental, amd64)

From this fork in PowerShell, with Go 1.25+ and Git on PATH:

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

Configure a local MCP client to launch `bin\agy-reader-mcp.exe` by absolute path over stdio. Optional arguments: `--root`, followed by the absolute store path. No network listener is needed. This reader uses the existing offline SQLite/protobuf implementation. Windows metadata is captured by handle; persistent verification reuse stays disabled without a reliable boot identifier.

Offline export recognizes saved drive-letter file reads and edits, including a call and payload that differ only in slash direction. It also handles a Windows MCP result pointing to the same step’s own output and a recorded background cancellation with exit code 1. These are offline reconstructions, not verified daemon mappings. Unknown or inconsistent records can still stop an export. Use `--format=md` for Markdown or `--format=json` for one JSON document, not JSONL. The parent directory must already exist.

## Scope and limits

- Windows tests use synthetic data, a mock daemon and an actual stdio child. They do not certify a real Antigravity version or live store. Linux/macOS process discovery is not ported. Log discovery and the existing explicit daemon settings remain available; never put credentials in command lines or logs.
- Keep `--watch` off production stores until live discovery, concurrent archive moves, handle sharing, daemon restart and permissions are independently validated. NTFS may deny renaming a file held open by SQLite. Replaying the saved WAL image tests recovery, not a live rename.
- Windows folder permissions, symlink privileges, UNC/network filesystems, redirected profiles, cross-account access and other architectures require separate qualification. A local Windows test run is not a full Unix regression pass. Some upstream fixtures assume Unix path, shell, link or mode semantics.

## Windows CI and local checks

The `Windows (amd64, selected Go tests)` job in `ci.yml` runs on Windows Server 2025 for pull requests, pushes to `main` and manual CI runs. Reproduce it from the repository root in PowerShell 7 with the Go bin directory on `PATH`:

```powershell
$env:CGO_ENABLED = '0'
go vet ./...
go install github.com/tc-hib/go-winres@v0.3.3
.\scripts\build-windows.ps1
.\scripts\test-windows.ps1
```

The job builds both resource-bearing executables and runs `--version`. It runs six packages in full (`privatefs`, `cache`, `discovery`, `vcache`, `mcp`, `render`), then selected CLI, archive, stdio and watcher tests. Required tests must pass, not just match a filter or skip. Use an account permitted to create directory symlinks. This is not a full Windows suite, a live daemon check or a Windows release job.
