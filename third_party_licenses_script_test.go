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

// TestThirdPartyLicensesWorkspace runs offline. Inside a go.work, go list
// loads the unpruned module graph, so every module go.mod names must be in
// the module cache: run `go mod download` first (CI does).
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
	licenses := func(dir string, pkgs ...string) *exec.Cmd {
		cmd := exec.Command("sh", append([]string{script}, pkgs...)...)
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
	want := output(licenses(root, "./cmd/agy-reader", "./cmd/agy-reader-mcp"))
	// Only the MCP server links the SDK, so its section shows that packages
	// after the first are covered.
	if !bytes.Contains(want, []byte("\ngithub.com/modelcontextprotocol/go-sdk ")) {
		t.Fatalf("missing MCP SDK license section in output with headers:\n%s", headers(bytes.Split(want, []byte("\n"))))
	}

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
	if got := output(licenses(root, "./cmd/agy-reader", "./cmd/agy-reader-mcp")); !bytes.Equal(got, want) {
		t.Fatalf("agy-reader license output differs between workspace and standalone builds:\n%s", firstDifference(want, got))
	}

	_, err = licenses(other, ".").Output()
	failure, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("expected the unlicensed dependency to fail the script, got %v", err)
	}
	if !bytes.Contains(failure.Stderr, []byte("no license file for example.org/unlicensed v0.0.0")) {
		t.Fatalf("unexpected license error: %s", failure.Stderr)
	}

	workspace := filepath.Join(other, "workspace")
	app := filepath.Join(workspace, "app")
	lib := filepath.Join(workspace, "lib")
	for _, dir := range []string{app, lib} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("workspace/go.work", "go 1.18\n\nuse (\n\t./app\n\t./lib\n)\n")
	write("workspace/app/go.mod", "module example.org/app\n\ngo 1.18\n")
	write("workspace/app/app.go", "package app\nimport _ \"example.org/lib\"\n")
	write("workspace/lib/go.mod", "module example.org/lib\n\ngo 1.18\n")
	write("workspace/lib/lib.go", "package lib\n")
	const libLicense = "License notice for the workspace library.\n"
	write("workspace/lib/LICENSE", libLicense)
	t.Setenv("GOWORK", filepath.Join(workspace, "go.work"))
	got := output(licenses(app, "."))
	const libSection = "\nexample.org/lib: LICENSE\n================================================================================\n\n" + libLicense
	if !bytes.Contains(got, []byte(libSection)) {
		t.Fatalf("missing workspace library license section in output with headers:\n%s", headers(bytes.Split(got, []byte("\n"))))
	}

	if err := os.Remove(filepath.Join(lib, "LICENSE")); err != nil {
		t.Fatal(err)
	}
	_, err = licenses(app, ".").Output()
	failure, ok = err.(*exec.ExitError)
	if !ok {
		t.Fatalf("expected the unlicensed workspace dependency to fail the script, got %v", err)
	}
	if !bytes.Contains(failure.Stderr, []byte("no license file for example.org/lib in ")) {
		t.Fatalf("unexpected workspace license error: %s", failure.Stderr)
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
