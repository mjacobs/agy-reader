package cli

import (
	"fmt"
	"os"
	"testing"
)

// TestMain clears ambient Antigravity overrides and redirects XDG_CACHE_HOME to
// a disposable directory so tests behave the same regardless of developer host
// configuration. HOME is left intact for tests that inspect os.UserHomeDir().
func TestMain(m *testing.M) {
	// On Windows, writeDoctorAgy installs this test executable as agy.exe.
	if version := os.Getenv("AGY_READER_TEST_AGY_VERSION"); version != "" && len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(version)
		os.Exit(0)
	}
	for _, k := range []string{"ANTIGRAVITY_DAEMON_URL", "ANTIGRAVITY_CSRF_TOKEN", "ANTIGRAVITY_CLI_ROOT"} {
		os.Unsetenv(k)
	}
	dir, err := os.MkdirTemp("", "agy-reader-test-cache-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CACHE_HOME", dir); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
