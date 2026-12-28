package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mjacobs/agy-reader/internal/session"
)

// PowerShell passes -- to native programs but consumes it for shell functions.
// Have a native child report its actual argument vector, without installing
// agy-reader or relying on an interactive profile.
func parseCommand(t *testing.T, command string) ([]string, error) {
	t.Helper()
	if runtime.GOOS != "windows" {
		raw, err := exec.Command("sh", "-c", "set -- "+command+`; printf '%s\000' "$@"`).Output()
		if err != nil {
			return nil, err
		}
		return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00"), nil
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("pwsh.exe", "-NoProfile", "-NonInteractive", "-Command",
		`& $env:AGY_TEST_ARGV '-test.run=^TestShellWord$' -- `+command)
	cmd.Env = append(os.Environ(), "AGY_TEST_ARGV="+exe)
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var args []string
	err = json.NewDecoder(bytes.NewReader(raw)).Decode(&args)
	return args, err
}

// Let the shell parse the printed command, then pass its arguments to the
// real dispatch without relying on an installed agy-reader.
func openShowCommand(t *testing.T, command string) string {
	t.Helper()
	args, err := parseCommand(t, command)
	if err != nil {
		t.Fatalf("parse %q: %v", command, err)
	}
	if len(args) < 3 || args[0] != "agy-reader" || args[1] != "show" {
		t.Fatalf("want a show command, got %q", args)
	}
	var out, msg bytes.Buffer
	if err := Run(args[1:], &out, &msg); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, &msg)
	}
	return out.String()
}

func TestShellWord(t *testing.T) {
	if os.Getenv("AGY_TEST_ARGV") != "" {
		if err := json.NewEncoder(os.Stdout).Encode(flag.Args()); err != nil {
			t.Fatal(err)
		}
		return
	}
	words := []string{"plain-1.2/a", "", "a b", "it's $HOME `x`", "[REDACTED]", `back\\slash\n`, "-odd'雪", "~/x",
		"line\nbreak", "store\n\x1b[31m", "tab\tand 'quote' and 100% and \\0101", "zero\u200bwidth 7",
		"session\n", "it's\n\n", "\n", "a\nb\n", "tab\t\n", "a\"b", "‘x’ “y”", "$(1+1)", "a & b; x", "C:\\a b\\"}
	if runtime.GOOS == "windows" {
		var quoted []string
		for _, word := range words {
			quoted = append(quoted, shellWord(word))
		}
		line := strings.Join(quoted, " ")
		if strings.ContainsAny(line, "\r\n\t\x1b") {
			t.Fatalf("raw control character in %q", line)
		}
		got, err := parseCommand(t, line)
		if err != nil || !slices.Equal(got, words) {
			t.Fatalf("PowerShell returned %q, %v; want %q", got, err, words)
		}
		return
	}
	for _, shell := range []string{"sh", "dash", "bash", "zsh"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		for _, want := range words {
			out, err := exec.Command(shell, "-c", "printf %s "+shellWord(want)).Output()
			if err != nil || string(out) != want {
				t.Errorf("%s: %s gave %q, %v; want %q", shell, shellWord(want), out, err, want)
			}
		}
	}
}

func TestMaskedShowRoot(t *testing.T) {
	const original = "hidden store"
	line := showStep(1, shellRoot(original, "[REDACTED]"), "latest")
	if strings.Contains(line, original) || strings.Contains(line, "[REDACTED]") {
		t.Fatalf("command includes original path or mask: %q", line)
	}
	t.Setenv("ANTIGRAVITY_CLI_ROOT", "")
	if args, err := parseCommand(t, line); err == nil {
		t.Fatalf("empty root allowed: %q", args)
	}
	const store = "store's $backup"
	t.Setenv("ANTIGRAVITY_CLI_ROOT", store)
	checkShowArgs(t, line, store, "latest")
}

func checkShowArgs(t *testing.T, line, store, id string) {
	t.Helper()
	got, err := parseCommand(t, line)
	want := []string{"agy-reader", "show", "--around", "1", "--root", store, "--", id}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

// The command that checks executor metadata is built outside this package, and is
// quoted for the same shell as the show commands.
func TestCheckCommandInShell(t *testing.T) {
	for _, store := range []string{"/fixture/store", "store's $backup", `C:\Jo's "store" [1]`} {
		line := session.CheckCommand(store, "it's $1")
		got, err := parseCommand(t, line)
		want := []string{"agy-reader", "--root", store, "--sync", "it's $1"}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: got %q, %v; want %q", line, got, err, want)
		}
	}
}
