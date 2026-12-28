# Native Windows console programs; no service or installed runtime required.
[CmdletBinding()]
param([string]$OutputDir = 'bin', [switch]$Plain)
$ErrorActionPreference = 'Stop'
Push-Location (Split-Path -Parent $PSScriptRoot)
$previous = $env:CGO_ENABLED
try {
    if ((go env GOOS) -ne 'windows') { throw 'Run with GOOS=windows' }
    $arch = go env GOARCH
    $env:CGO_ENABLED = '0'
    $version = git describe --always --tags --dirty
    if ($LASTEXITCODE -or $version -notmatch '^[A-Za-z0-9._+-]+$') { throw 'Invalid git version' }
    $null = New-Item -ItemType Directory -Force -Path $OutputDir
    foreach ($name in 'agy-reader','agy-reader-mcp') {
        $exe = Join-Path $OutputDir "$name.exe"
        $object = "cmd/$name/reader_windows_$arch.syso"
        if (Test-Path -LiteralPath $object) { throw "Unexpected existing resource $object" }
        try {
            if (!$Plain) {
                go-winres simply --arch $arch --out "cmd/$name/reader" --manifest cli --icon assets/windows/reader.ico --product-name 'agy-reader' --original-filename "$name.exe" --file-description $name
                if ($LASTEXITCODE -or !(Test-Path -LiteralPath $object)) { throw 'go-winres failed (or use -Plain)' }
            }
            go build -trimpath -ldflags "-X github.com/mjacobs/agy-reader/internal/cli.version=$version" -o $exe "./cmd/$name"
            if ($LASTEXITCODE) { throw "build failed for $name" }
            & (Resolve-Path $exe).Path --version
            if ($LASTEXITCODE) { throw "startup failed for $name" }
            Get-FileHash -Algorithm SHA256 $exe
        } finally {
            if (!$Plain -and (Test-Path -LiteralPath $object)) { Remove-Item -LiteralPath $object }
        }
    }
} finally {
    $env:CGO_ENABLED = $previous
    Pop-Location
}
