package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

func RunAuditQualify(args []string) error {
	return RunAuditQualifyTo(args, os.Stdout)
}

func RunAuditQualifyTo(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("audit-qualify", flag.ContinueOnError)
	fs.SetOutput(out)
	root := fs.String("root", "", "session store the conversations belong to (required)")
	manifestPath := fs.String("manifest", "", "audit-sweep manifest.json to qualify from (default: live sidecar attestations)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ids := fs.Args()
	if *root == "" || len(ids) == 0 {
		return fmt.Errorf("usage: agy-reader audit-qualify --root=PATH [--manifest=PATH] CONVERSATION_ID [CONVERSATION_ID ...]")
	}
	for _, id := range ids {
		if daemon.CanonicalCascadeID(id) == "" {
			return fmt.Errorf("audit-qualify: invalid conversation ID %q", id)
		}
	}
	absRoot, err := storepath.Abs(*root)
	if err != nil {
		return err
	}
	var check func(id string) (string, string)
	source := "live sidecar attestation"
	if *manifestPath != "" {
		m, err := readQualifyingManifest(*manifestPath, absRoot)
		if err != nil {
			return err
		}
		sessions, listErr := discovery.ListConversationSessions(absRoot)
		if listErr != nil && !discovery.IsPartialList(listErr) {
			return listErr
		}
		source = "audit-sweep manifest"
		check = refuseUnreadableSources(manifestQualification(m, sessions), listErr)
		r := m.ReaderSync
		if _, err := fmt.Fprintf(out, "reader sync (whole sweep, not gating): %s\n", r.Counts()); err != nil {
			return err
		}
	} else {
		sessions, listErr := discovery.ListConversationSessions(absRoot)
		if listErr != nil && !discovery.IsPartialList(listErr) {
			return listErr
		}
		check = refuseUnreadableSources(liveQualification(sessions), listErr)
	}
	failed := 0
	for _, id := range ids {
		state, reason := check(id)
		if session.SourceOnlyVerified(state, reason) {
			if _, err := fmt.Fprintf(out, "reader sync: %s VERIFIED WITH SOURCE-ONLY FIELDS (%s): %s\n", id, source, reason); err != nil {
				return err
			}
			continue
		}
		if executorDigestsVerified(state, reason) {
			if _, err := fmt.Fprintf(out, "reader sync: %s VERIFIED WITH EXECUTOR METADATA NOT SAVED (%s): %s\n", id, source, reason); err != nil {
				return err
			}
			continue
		}
		if state == ReaderSyncVerified {
			if _, err := fmt.Fprintf(out, "reader sync: %s VERIFIED (%s)\n", id, source); err != nil {
				return err
			}
			continue
		}
		failed++
		if _, err := fmt.Fprintf(out, "reader sync: %s NOT VERIFIED (%s): %s: %s\n", id, source, state, reason); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("audit-qualify: %d of %d required conversation(s) not verified by the reader; fetch/render success does not qualify a record", failed, len(ids))
	}
	return nil
}

// executorDigestsVerified reports a verified result for a conversation whose
// executor metadata was checked but is not saved. Every stored record was
// compared, so it qualifies like any verified one; outputs name it.
func executorDigestsVerified(state, reason string) bool {
	return state == ReaderSyncVerified && (reason == completeness.ExecutorsReason || reason == completeness.ExecutorsSourceOnlyReason)
}

// refuseUnreadableSources keeps a store entry that could not be listed from
// changing the result for conversations it cannot be the source of, and from
// being passed over for the one it may be. The listing returns every readable
// conversation beside the entries it could not read, so a requested ID that
// none of them can be the source of qualifies as it would in a store without
// them. An entry with a requested ID's filename stem (and no readable .db that
// shadows it) may hold that conversation: what the sweep or sidecar attested
// is not known to be what the entry holds, so the ID is not verified. Only the
// filename can be compared, since the entry cannot be opened.
func refuseUnreadableSources(check func(string) (string, string), listErr error) func(string) (string, string) {
	p := discovery.AsPartialList(listErr)
	if p == nil {
		return check
	}
	return func(id string) (string, string) {
		entries := p.MayBeSourceOf(id)
		if len(entries) == 0 {
			return check(id)
		}
		reasons := make([]string, len(entries))
		for i, e := range entries {
			reasons[i] = e.Error()
		}
		return string(completeness.Unknown), "an entry that may be this conversation's source could not be read: " + strings.Join(reasons, "; ")
	}
}

func readQualifyingManifest(path, absRoot string) (SweepManifest, error) {
	var m SweepManifest
	b, err := os.ReadFile(path)
	if err != nil {
		return m, fmt.Errorf("audit-qualify: read manifest: %w", err)
	}
	if err = json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("audit-qualify: parse manifest: %w", err)
	}
	switch {
	case m.Version < ReaderSyncManifestVersion:
		return m, fmt.Errorf("audit-qualify: manifest version %d predates reader-sync qualification; rerun audit-sweep", m.Version)
	case m.Version < SourceOnlyManifestVersion:
		return m, fmt.Errorf("audit-qualify: manifest version %d does not separate source-only acceptances from verified; rerun audit-sweep", m.Version)
	case m.Version < 4:
		return m, fmt.Errorf("audit-qualify: manifest version %d does not record the source digest each verification covered, so a source changed since the sweep cannot be detected; rerun audit-sweep", m.Version)
	case m.Version < SweepManifestVersion:
		return m, fmt.Errorf("audit-qualify: manifest version %d predates native legacy qualification; rerun audit-sweep", m.Version)
	case m.Version > SweepManifestVersion:
		return m, fmt.Errorf("audit-qualify: unsupported manifest version %d", m.Version)
	case !m.Complete:
		return m, errors.New("audit-qualify: manifest is incomplete; rerun audit-sweep into a new directory")
	case !sameDir(m.Root, absRoot):
		return m, fmt.Errorf("audit-qualify: manifest root %s is not the audited root %s", m.Root, absRoot)
	}
	return m, nil
}

func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func manifestQualification(m SweepManifest, sessions []discovery.Session) func(string) (string, string) {
	byID := map[string]SweepSession{}
	for _, s := range m.Sessions {
		byID[s.FileID] = s
	}
	current := map[string]discovery.Session{}
	for _, s := range sessions {
		current[s.CascadeID] = s
	}
	return func(id string) (string, string) {
		s, ok := byID[id]
		switch {
		case !ok:
			return string(completeness.Unknown), "not in the sweep selection (sweep predates it, or it is not a syncable conversation)"
		case s.Source != SourceSQLite && s.Source != SourceLegacyProtobuf:
			return string(completeness.Unknown), "unsupported source type"
		case s.ReaderSync == "":
			return string(completeness.Unknown), "no reader-sync result recorded"
		case s.ReaderSync != ReaderSyncVerified:
			return s.ReaderSync, s.ReaderSyncReason
		}
		if reason := sourceSinceSweep(s, current); reason != "" {
			return string(completeness.Unknown), reason
		}
		return s.ReaderSync, s.ReaderSyncReason
	}
}

func sourceSinceSweep(entry SweepSession, current map[string]discovery.Session) string {
	if entry.SourceDigest == "" || entry.Profile == "" {
		return "no source digest recorded for the verification; rerun audit-sweep"
	}
	s, ok := current[entry.FileID]
	if !ok {
		return "source no longer present in the root; rerun audit-sweep"
	}
	expected := completeness.ProfileForPath(s.PBPath)
	executors := executorDigestsVerified(entry.ReaderSync, entry.ReaderSyncReason)
	if executors {
		expected = completeness.ExecutorsProfile
	}
	if entry.Profile != expected {
		return "verified under completeness profile " + entry.Profile + ", not the current " + expected + "; rerun audit-sweep"
	}
	if (entry.Source == SourceSQLite) != strings.HasSuffix(s.PBPath, ".db") {
		return "source format changed since sweep; rerun audit-sweep"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	digest, err := sourceDigest(ctx, s.PBPath, executors)
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil) {
		return "source could not be checked in time; run audit-qualify again"
	}
	if err != nil && !errors.Is(err, completeness.ErrExecutorsChanged) {
		return "source unreadable since the sweep (" + err.Error() + "); rerun audit-sweep"
	}
	if err != nil || digest != entry.SourceDigest {
		return "source changed since the sweep; rerun audit-sweep"
	}
	return ""
}

// sourceDigest is the digest that a sweep records for the source at path, with its
// executor records identified one by one if executors is set.
func sourceDigest(ctx context.Context, path string, executors bool) (string, error) {
	if !executors {
		snapshot, err := completeness.ReadSnapshot(ctx, path)
		if err != nil {
			return "", err
		}
		return snapshot.Digest, nil
	}
	snapshot, err := completeness.ReadSyncSnapshot(ctx, path)
	if err != nil {
		return "", err
	}
	return snapshot.ExecutorsDigest(path)
}

func liveQualification(sessions []discovery.Session) func(string) (string, string) {
	byID := map[string]discovery.Session{}
	for _, s := range sessions {
		byID[s.CascadeID] = s
	}
	return func(id string) (string, string) {
		s, ok := byID[id]
		switch {
		case !ok:
			return string(completeness.Unknown), "no syncable conversation with this ID in the root"
		}
		if _, err := os.Stat(s.SidecarPath); err != nil {
			return string(completeness.Unknown), "no sidecar: ordinary sync has not verified and written this conversation"
		}
		r := session.Completeness(s)
		if session.TranscriptOnly(r) {
			switch r.Reason {
			case completeness.TranscriptReason:
				r.Reason += session.CheckFailure(s) + "; to check it: " + session.CheckCommand(filepath.Dir(filepath.Dir(s.PBPath)), id)
			case completeness.TranscriptLateReason:
				r.Reason += "; run audit-qualify again"
			}
			return "transcript-only", r.Reason
		}
		return string(r.State), r.Reason
	}
}
