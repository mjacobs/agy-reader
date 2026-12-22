package cli

import (
	"fmt"
	"io"
	"runtime/debug"
)

// version is set at build time for the release binaries of agy-reader and
// agy-reader-mcp (printed by --version):
//
//	go build -ldflags "-X github.com/mjacobs/agy-reader/internal/cli.version=v0.1.0"
//
// It is empty for `go install` and local builds, which report the version the
// Go toolchain recorded instead.
var version string

// Version returns the reader's version: the release tag for a release binary,
// the module version for `go install …@vX.Y.Z`, the toolchain's pseudo-version
// for a build from a checkout, or "dev" when none of those is recorded.
func Version() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}

func runVersion(stdout io.Writer) error {
	_, err := fmt.Fprintf(stdout, "agy-reader %s\n", Version())
	return err
}
