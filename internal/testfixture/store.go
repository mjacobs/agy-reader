package testfixture

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// MarkCLIRoot writes a minimal cli.log marker so discovery classifies root as CLI.
func MarkCLIRoot(t testing.TB, root string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cli.log"), []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// MarkIDERoot writes a minimal antigravity_state.pbtxt marker so discovery classifies root as IDE.
func MarkIDERoot(t testing.TB, root string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "antigravity_state.pbtxt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// AdvertiseCLIDaemon writes a CLI glog HTTP port line pointing at srvURL.
func AdvertiseCLIDaemon(t testing.TB, root, srvURL string) {
	t.Helper()
	port := mustURLPort(t, srvURL)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	line := "Language server listening on random port at " + port + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(root, "cli.log"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// AdvertiseIDEDaemon writes language_server.log (and main.log when csrfToken is
// non-empty) under configDir/Antigravity/logs so IDE discovery finds srvURL.
func AdvertiseIDEDaemon(t testing.TB, configDir, srvURL, csrfToken string) {
	t.Helper()
	port := mustURLPort(t, srvURL)
	logsDir := filepath.Join(configDir, "Antigravity", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lsLog := "Language server listening on random port at " + port + " for HTTP\n"
	if err := os.WriteFile(filepath.Join(logsDir, "language_server.log"), []byte(lsLog), 0o644); err != nil {
		t.Fatal(err)
	}
	if csrfToken != "" {
		mainLog := "Spawning: /usr/bin/language_server --csrf_token=" + csrfToken + " --other\n"
		if err := os.WriteFile(filepath.Join(logsDir, "main.log"), []byte(mainLog), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// AdvertiseACPDaemon writes a T3 Code ACP server log pointing at srvURL.
func AdvertiseACPDaemon(t testing.TB, root, srvURL string) {
	t.Helper()
	port := mustURLPort(t, srvURL)
	logDir := filepath.Join(root, "log")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := "Language server listening on random port at " + port + " for HTTP\n"
	path := filepath.Join(logDir, "acp-server-20260101_000000-1000.log")
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

// WriteFakeAgy creates an executable POSIX shell stub named "agy" in binDir
// responding to --version and changelog.
func WriteFakeAgy(t testing.TB, binDir, version, changelog string) string {
	t.Helper()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(binDir, "agy")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\n  --version) printf '%%s\\n' %q ;;\n  changelog) printf '%%s' %q ;;\n  *) exit 1 ;;\nesac\n", version, changelog)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// FileDigest captures a file's SHA-256 hex digest, size, and modification time
// for store-immutability checks.
type FileDigest struct {
	IsDir   bool
	SHA256  string
	Size    int64
	ModTime time.Time
}

// SnapshotTree recursively digests every entry under root so tests can assert
// exact byte, mtime, and file-list immutability across read-only operations.
func SnapshotTree(t testing.TB, root string) map[string]FileDigest {
	t.Helper()
	out := make(map[string]FileDigest)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		// Not d.Info: on Windows it gives the folder's copy of the size and time,
		// which can be out of date until somebody opens the file.
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		fd := FileDigest{IsDir: d.IsDir(), Size: info.Size(), ModTime: info.ModTime()}
		if !d.IsDir() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			fd.SHA256 = hex.EncodeToString(sum[:])
		}
		out[rel] = fd
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustURLPort(t testing.TB, srvURL string) string {
	t.Helper()
	trimmed := strings.TrimPrefix(srvURL, "http://")
	trimmed = strings.TrimPrefix(trimmed, "https://")
	_, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		t.Fatalf("parse url %q: %v", srvURL, err)
	}
	return port
}
