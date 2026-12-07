package discovery

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDarwinSharedServerFiles(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(root, "daemon", "cli-server.log")
	fields := strings.Join([]string{
		"p500", "\nf2", "tREG", "n" + logFile,
		"\nf15", "tIPv4", "n127.0.0.1:33057", "TST=LISTEN",
		"\nf17", "tIPv4", "n127.0.0.1:46391", "TST=LISTEN",
		"\nf18", "tIPv4", "n127.0.0.1:46391->127.0.0.1:50000", "TST=ESTABLISHED",
	}, "\x00") + "\x00"
	listeners, hasLog := darwinSharedServerFiles([]byte(fields), logFile)
	if !hasLog || !slices.Equal(listeners, []string{"127.0.0.1:33057", "127.0.0.1:46391"}) {
		t.Fatalf("listeners %v, log %v", listeners, hasLog)
	}
	if _, hasLog := darwinSharedServerFiles([]byte(fields), filepath.Join(t.TempDir(), "cli-server.log")); hasLog {
		t.Fatal("matched another store's log")
	}
}
