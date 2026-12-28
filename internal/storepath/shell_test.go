package storepath

import (
	"runtime"
	"testing"
)

// The text for PowerShell is the same on every host, so a change to it shows
// without Windows.
func TestPowerShellWord(t *testing.T) {
	for s, want := range map[string]string{
		"":                      `""`,
		`C:\Jo's store\a`:       `"C:\Jo's store\a"`,
		"$HOME `x` \"y\"":       "\"`$HOME ``x`` `\"y`\"\"",
		"a\nb\x1b":              "\"a`u{a}b`u{1b}\"",
		"\u2018x\u2019 \u201cy": "\"`u{2018}x`u{2019} `u{201c}y\"",
	} {
		if got := powerShellWord(s); got != want {
			t.Errorf("%q: got %s, want %s", s, got, want)
		}
	}
}

func TestShellWordFollowsTheHost(t *testing.T) {
	want := `'a $b'`
	if runtime.GOOS == "windows" {
		want = "\"a `$b\""
	}
	if got := ShellWord("a $b"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got := ShellWord("plain-1.2/a"); got != "plain-1.2/a" {
		t.Errorf("quoted a plain word: %s", got)
	}
}
