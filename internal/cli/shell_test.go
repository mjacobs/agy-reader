package cli

import (
	"os/exec"
	"testing"
)

func TestShellWord(t *testing.T) {
	for _, shell := range []string{"sh", "dash", "bash", "zsh"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		for _, want := range []string{"plain-1.2/a", "", "a b", "it's $HOME `x`", "[REDACTED]", `back\\slash\n`, "-odd'雪", "~/x",
			"line\nbreak", "store\n\x1b[31m", "tab\tand 'quote' and 100% and \\0101", "zero\u200bwidth 7",
			"session\n", "it's\n\n", "\n", "a\nb\n", "tab\t\n"} {
			out, err := exec.Command(shell, "-c", "printf %s "+shellWord(want)).Output()
			if err != nil || string(out) != want {
				t.Errorf("%s: %s gave %q, %v; want %q", shell, shellWord(want), out, err, want)
			}
		}
	}
}
