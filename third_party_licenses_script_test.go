//go:build linux

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestThirdPartyLicensesWorkspace(t *testing.T) {
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GONOPROXY", "none")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOFLAGS", "-mod=readonly")
	t.Setenv("GOWORK", "off")

	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "third-party-licenses.sh")
	licenses := func(dir, pkg string) *exec.Cmd {
		cmd := exec.Command("sh", script, pkg)
		cmd.Dir = dir
		return cmd
	}
	output := func(cmd *exec.Cmd) []byte {
		t.Helper()
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v\n%s", cmd, err, &stderr)
		}
		return out
	}
	want := output(licenses(root, "./cmd/agy-reader"))

	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "unlicensed"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(other, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", `module example.org/other

go 1.18

require example.org/unlicensed v0.0.0
replace example.org/unlicensed => ./unlicensed
`)
	write("other.go", "package other\nimport _ \"example.org/unlicensed\"\n")
	write("unlicensed/go.mod", "module example.org/unlicensed\n\ngo 1.18\n")
	write("unlicensed/dep.go", "package unlicensed\n")

	initWork := exec.Command("go", "work", "init", root, ".")
	initWork.Dir = other
	output(initWork)
	t.Setenv("GOWORK", filepath.Join(other, "go.work"))
	if got := output(licenses(root, "./cmd/agy-reader")); !bytes.Equal(got, want) {
		t.Fatalf("agy-reader license output differs between workspace and standalone builds:\n%s\n%s", firstDifference(want, got), workspaceListing(root))
	}

	_, err = licenses(other, ".").Output()
	failure, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("expected the unlicensed dependency to fail the script, got %v", err)
	}
	if !bytes.Contains(failure.Stderr, []byte("no license file for example.org/unlicensed v0.0.0")) {
		t.Fatalf("unexpected license error: %s", failure.Stderr)
	}
}

// firstDifference describes the first line where two outputs differ, with
// the section headers of each, so a failure shows which component changed.
func firstDifference(want, got []byte) string {
	wl, gl := bytes.Split(want, []byte("\n")), bytes.Split(got, []byte("\n"))
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var w, g []byte
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if !bytes.Equal(w, g) {
			return fmt.Sprintf("line %d\nstandalone: %q\nworkspace:  %q\nstandalone headers:\n%s\nworkspace headers:\n%s",
				i+1, w, g, headers(wl), headers(gl))
		}
	}
	return "outputs differ only in length"
}

func headers(lines [][]byte) string {
	var b bytes.Buffer
	for i, line := range lines {
		if i > 0 && bytes.HasPrefix(lines[i-1], []byte("=====")) && !bytes.HasPrefix(line, []byte("=====")) {
			b.Write(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// workspaceListing shows what the script's go list calls return, to tell a
// Go difference from a shell difference when the outputs disagree.
func workspaceListing(dir string) string {
	var b bytes.Buffer
	for _, args := range [][]string{
		{"env", "GOWORK", "GOVERSION"},
		{"list", "-f", "{{.Module.Path}}", "./cmd/agy-reader"},
		{"list", "-deps", "-f", "{{with .Module}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}", "./cmd/agy-reader"},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		fmt.Fprintf(&b, "$ go %q (err %v)\n%s\n", args, err, bytes.Join(uniqueLines(out), []byte("\n")))
	}
	sh, err := exec.Command("sh", "-c", "readlink -f /bin/sh").Output()
	fmt.Fprintf(&b, "sh: %s (err %v)\n", bytes.TrimSpace(sh), err)
	return b.String()
}

func uniqueLines(out []byte) [][]byte {
	seen := map[string]bool{}
	var lines [][]byte
	for _, line := range bytes.Split(out, []byte("\n")) {
		if !seen[string(line)] {
			seen[string(line)] = true
			lines = append(lines, line)
		}
	}
	return lines
}
