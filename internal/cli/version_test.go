package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionFlagPrintsReleaseVersion(t *testing.T) {
	old := version
	version = "v9.8.7"
	t.Cleanup(func() { version = old })

	for _, arg := range []string{"--version", "-version"} {
		var stdout, stderr bytes.Buffer
		if err := Run([]string{arg}, &stdout, &stderr); err != nil {
			t.Fatalf("Run(%q): %v", arg, err)
		}
		if got, want := stdout.String(), "agy-reader v9.8.7\n"; got != want {
			t.Errorf("Run(%q) stdout = %q, want %q", arg, got, want)
		}
		if stderr.Len() != 0 {
			t.Errorf("Run(%q) wrote to stderr: %q", arg, stderr.String())
		}
	}
}

func TestVersionWithoutReleaseStampIsNeverEmpty(t *testing.T) {
	old := version
	version = ""
	t.Cleanup(func() { version = old })

	var stdout, stderr bytes.Buffer
	if err := Run([]string{"--version"}, &stdout, &stderr); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := strings.TrimSpace(stdout.String())
	rest, ok := strings.CutPrefix(got, "agy-reader ")
	if !ok || rest == "" {
		t.Errorf("stdout = %q, want \"agy-reader <version>\"", stdout.String())
	}
}

// A bare word is a conversation id, never the version flag: a session file can
// be named anything, including "version".
func TestBareVersionWordIsAConversationID(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ANTIGRAVITY_CLI_ROOT", root)
	t.Setenv("ANTIGRAVITY_DAEMON_URL", "http://127.0.0.1:1")

	var stdout, stderr bytes.Buffer
	err := Run([]string{"version"}, &stdout, &stderr)
	if err == nil {
		t.Fatalf("Run(version) succeeded with stdout %q; want a failed conversation lookup", stdout.String())
	}
	if strings.HasPrefix(stdout.String(), "agy-reader ") {
		t.Errorf("Run(version) printed the program version: %q", stdout.String())
	}
}
