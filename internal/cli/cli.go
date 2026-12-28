package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/doctor"
	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/subagent"
	"github.com/mjacobs/agy-reader/internal/watcher"
)

// Run executes the agy-reader CLI with the given arguments and I/O streams.
func Run(argv []string, stdout, stderr io.Writer) error {
	// Subcommands with their own flags are dispatched before the global flag
	// set so they can parse their own arguments.
	if len(argv) > 0 {
		switch argv[0] {
		case "export-offline":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunExportOffline(ctx, argv[1:], stdout, stderr)
		case "export":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunExport(ctx, argv[1:], stdout, stderr)
		case "show":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunShow(ctx, argv[1:], stdout, stderr)
		case "brief":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunBrief(ctx, argv[1:], stdout, stderr)
		case "handoff":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunHandoff(ctx, argv[1:], stdout, stderr)
		case "compare":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunCompare(ctx, argv[1:], stdout, stderr)
		case "search":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunSearch(ctx, argv[1:], stdout, stderr)
		case "history":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunHistory(ctx, argv[1:], stdout, stderr)
		case "shape-fingerprint":
			return RunShapeFingerprint(argv[1:], stdout, stderr)
		case "backfill-parent-links":
			return RunBackfillParentLinksTo(argv[1:], stderr)
		case "audit-sweep":
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			return RunAuditSweepTo(ctx, argv[1:], stderr)
		case "audit-qualify":
			return RunAuditQualifyTo(argv[1:], stdout)
		case "verify-contract":
			return RunVerifyContract(argv[1:], stdout, stderr)
		case "usage":
			return RunUsage(argv[1:], stdout, stderr)
		case "doctor":
			return runDoctorSubcommand(argv[1:], stdout, stderr)
		case "--version", "-version":
			// A flag, not a bare word: a positional argument is always a
			// conversation id, and a session file may have any name.
			return runVersion(stdout)
		}
	}

	fs := flag.NewFlagSet("agy-reader", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		listFlag             bool
		titlesFlag           bool
		includeImplicitFlag  bool
		formatFlag           string
		syncFlag             bool
		watchFlag            bool
		watchIntervalFlag    time.Duration
		watchIdleTimeoutFlag time.Duration
		rootFlags            RootsFlag
		outFlag              string
	)
	fs.BoolVar(&listFlag, "list", false, "List syncable conversation sessions and exit")
	fs.BoolVar(&titlesFlag, "titles", false, "With --list, show each conversation's project and first message (on by default in a terminal; --titles=false turns it off)")
	fs.BoolVar(&includeImplicitFlag, "include-implicit", false, "Include unsupported implicit sessions in --list output")
	fs.StringVar(&formatFlag, "format", "md", "Output format: md, json, both")
	fs.BoolVar(&syncFlag, "sync", false, "Fetch and persist sidecar, no rendering to stdout")
	fs.BoolVar(&watchFlag, "watch", false, "Watch for new/updated sessions and sync continuously")
	fs.DurationVar(
		&watchIntervalFlag,
		"watch-interval",
		30*time.Second,
		"Poll interval for --watch (e.g. 15s, 1m)",
	)
	fs.DurationVar(
		&watchIdleTimeoutFlag,
		"watch-idle-timeout",
		0,
		"Exit --watch after the daemon stays unreachable this long (0 = run forever; "+
			"use for path-triggered/event-driven systemd units)",
	)
	fs.Var(
		&rootFlags,
		"root",
		"Antigravity session root (repeatable; defaults to $ANTIGRAVITY_CLI_ROOT or "+
			"~/.gemini/antigravity-cli; pass ~/.gemini/antigravity for Antigravity 2.0 IDE sessions)",
	)
	fs.StringVar(
		&outFlag,
		"out",
		"",
		"Optional file path to write Markdown/JSON to (default stdout for md, sidecar for json)",
	)
	fs.Usage = func() { Usage(stderr, fs) }
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	titlesSet := false
	fs.Visit(func(f *flag.Flag) { titlesSet = titlesSet || f.Name == "titles" })

	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	explicitRoots := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""

	if watchFlag {
		warnDefaultRootProblems(stderr, problems)
		return watcher.Run(watchRoots(rootFlags, roots), watchIntervalFlag, watchIdleTimeoutFlag, !explicitRoots)
	}
	if listFlag {
		warnDefaultRootProblems(stderr, problems)
		if titlesFlag || !titlesSet && isTerminal(stdout) {
			return RunListTitles(context.Background(), stdout, stderr, roots, includeImplicitFlag, !explicitRoots)
		}
		return RunListToPolicy(stdout, stderr, roots, includeImplicitFlag, !explicitRoots)
	}

	args := fs.Args()
	if len(args) > 0 && args[0] == "doctor" {
		if runDoctor(stdout, roots, problems, explicitRoots) != 0 {
			return &ExitError{Code: 1}
		}
		return nil
	}
	if len(args) == 0 {
		fs.Usage()
		return errors.New("missing conversation id (or pass --list)")
	}
	id := strings.TrimSuffix(args[0], ".pb")
	id = strings.TrimSuffix(id, ".db")

	switch formatFlag {
	case "md", "json", "both":
	default:
		return fmt.Errorf("invalid --format %q (want md|json|both)", formatFlag)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	warnDefaultRootProblems(stderr, problems)
	traj, sidecarPath, err := FetchByIDPolicy(ctx, roots, id, !explicitRoots, stderr)
	if err != nil {
		return err
	}

	if syncFlag {
		if sidecarPath == "" {
			return fmt.Errorf("cannot --sync: no on-disk .pb found for %s (sidecar location unknown)", id)
		}
		if err := cache.Write(sidecarPath, traj); err != nil {
			return err
		}
		report, err := watcher.ReconcileParentLinks(filepath.Dir(sidecarPath), stderr)
		if err != nil {
			return err
		}
		if report.Stamped > 0 {
			fmt.Fprintf(stderr, "stamped %d parent link(s)\n", report.Stamped)
		}
		checkErr := checkExecutors(ctx, sidecarPath, traj, stderr)
		fmt.Fprintf(stderr, "wrote %s%s\n", sidecarPath, session.VerifiedNote(traj))
		return checkErr
	}

	if sidecarPath != "" && !traj.FromCache {
		if err := cache.Write(sidecarPath, traj); err != nil {
			fmt.Fprintf(stderr, "warning: could not write sidecar %s: %v\n", sidecarPath, err)
		} else if report, err := watcher.ReconcileParentLinks(filepath.Dir(sidecarPath), stderr); err != nil {
			fmt.Fprintf(stderr, "warning: could not resolve parent links: %v\n", err)
		} else if refreshed, err := cache.Read(sidecarPath); err == nil {
			traj = refreshed
			if report.Stamped > 0 {
				fmt.Fprintf(stderr, "stamped %d parent link(s)\n", report.Stamped)
			}
		}
	}

	// Only Markdown renders subagents; a JSON export never reads their sidecars.
	var resolver render.SubagentResolver
	if formatFlag != "json" {
		resolver = BuildSubagentResolver(sidecarPath, stderr)
	}

	switch formatFlag {
	case "md":
		return WriteMarkdown(outFlag, traj, resolver, stdout)
	case "json":
		return WriteJSON(outFlag, traj, stdout)
	case "both":
		if err := WriteMarkdown(outFlag, traj, resolver, stdout); err != nil {
			return err
		}
		return nil
	}
	return nil
}

// checkExecutors compares the executor records that the sidecar of traj, already
// written, leaves out, and records the outcome there. Only an interrupt is an
// error: the saved transcript stands without the comparison.
func checkExecutors(ctx context.Context, sidecarPath string, traj *daemon.Trajectory, stderr io.Writer) error {
	if traj.CheckExecutors == nil {
		return nil
	}
	fmt.Fprintf(stderr, "transcript saved; checking %d executor metadata records with agy\n", traj.Verification.OmittedExecutors)
	transcript := traj.Verification
	traj.CheckExecutors(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := cache.Write(sidecarPath, traj); err != nil {
		// The conversation changed meanwhile, or the disk is full: the first copy stays.
		// After a new record the cache no longer knows the claim, but the comparison said why.
		reason, check := completeness.ErrExecutorsChanged, traj.Verification.ExecutorCheck
		if errors.Is(err, reason) || check != nil && check.Reason == reason.Error() {
			err = reason
		} else {
			err = fmt.Errorf("the result was not saved: %w", err)
		}
		traj.Verification = transcript.WithExecutors(nil, err)
	}
	return nil
}

func runDoctorSubcommand(argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var rootFlags RootsFlag
	fs.Var(&rootFlags, "root", "Antigravity session root (repeatable)")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	roots, problems, err := ResolveRootsWithProblems(rootFlags)
	if err != nil {
		return err
	}
	explicitRoots := len(rootFlags) > 0 || os.Getenv("ANTIGRAVITY_CLI_ROOT") != ""
	if runDoctor(stdout, roots, problems, explicitRoots) != 0 {
		return &ExitError{Code: 1}
	}
	return nil
}

// runDoctor runs doctor over roots and also reports any default store
// location that could not be searched, as ResolveRootsWithProblems found it.
func runDoctor(stdout io.Writer, roots []string, problems []string, explicitRoots bool) int {
	return doctor.RunToWithProblems(stdout, roots, explicitRoots, problems)
}

func Usage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintf(w, `agy-reader: extract Antigravity transcripts via the local language-server daemon.

Usage:
  agy-reader [flags] <cascade-id>
  agy-reader export [--format=md|json] [--out=NEW_FILE] last|ID|WORDS...
  agy-reader export-offline [--format=md|json] [--out=NEW_FILE] SESSION.db|SESSION.pb
  agy-reader show --list
  agy-reader show [--around=STEP] latest|ID
  agy-reader brief [--format=text|json] latest|ID
  agy-reader handoff [--out=NEW_FILE] [--excerpts] latest|ID
  agy-reader compare A B
  agy-reader search [--workspace=PATH] [--model=MODEL] [--format=text|json] WORDS...
  agy-reader history [--workspace=DIR] [--format=text|json] FILE
  agy-reader --list [--titles]
  agy-reader --watch [--watch-interval=DURATION]
  agy-reader backfill-parent-links [--repair] [--root=PATH]...
  agy-reader audit-sweep --out=NEW_DIRECTORY [--root=PATH] [--timeout=30s]
  agy-reader audit-qualify --root=PATH [--manifest=PATH] CONVERSATION_ID...
  agy-reader verify-contract [--schema] <FILE_OR_DIR...>
  agy-reader usage [--since=TIME] [--until=TIME] [--task=ID|all] [--format=text|json]
  agy-reader doctor
  agy-reader --version

Flags:
`)
	if fs != nil {
		fs.PrintDefaults()
	} else {
		flag.PrintDefaults()
	}
	fmt.Fprintf(w, `
Env:
  ANTIGRAVITY_DAEMON_URL   daemon base URL (optional, defaults to port
                           discovery from CLI and ACP processes on Linux, else
                           cli.log or log/acp-server-*.log; language_server.log
                           for an Antigravity 2.0 root)
  ANTIGRAVITY_CLI_ROOT     pin a single session root (suppresses store
                           discovery; default: each of ~/%s,
                           ~/%s and T3 Code's
                           ~/.t3/userdata/providers/antigravity/*/antigravity-acp
                           that exists)
  ANTIGRAVITY_CSRF_TOKEN   CSRF token override for daemons that enforce one
                           (optional; auto-discovered for Linux CLI tool
                           processes and the Antigravity 2.0 daemon)
`, discovery.DefaultRootSubpath, discovery.DefaultIDERootSubpath)
}

func RequireDaemonConnection(root string) (discovery.Connection, error) {
	return RequireDaemonConnectionContext(context.Background(), root)
}

func RequireDaemonConnectionContext(ctx context.Context, root string) (discovery.Connection, error) {
	v := strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL"))
	if v != "" {
		return discovery.Connection{BaseURL: v}, nil
	}
	discovered, err := discovery.DiscoverConnectionContext(ctx, root)
	if err == nil {
		return discovered, nil
	}
	return discovery.Connection{}, fmt.Errorf("ANTIGRAVITY_DAEMON_URL is not set and auto-discovery failed: %w\n\n"+
		"The agy daemon binds a different port every session. Find the\n"+
		"current one with:\n\n"+
		"    ss -tlnp 2>/dev/null | grep agy        # Linux\n"+
		"    lsof -iTCP -sTCP:LISTEN -anP | grep agy  # macOS\n\n"+
		"Use the port logged as 'for HTTP', not HTTPS/gRPC. Then:\n\n"+
		"    export ANTIGRAVITY_DAEMON_URL=http://127.0.0.1:<port>\n\n"+
		"If the daemon requires CSRF, also set ANTIGRAVITY_CSRF_TOKEN\n"+
		"to the matching token exported to a CLI tool process.\n\n"+
		"A shared CLI server (`agy server start`) publishes its port and\n"+
		"token in daemon/cli-server.json inside the CLI store.", err)
}

func RequireDaemonURL(root string) (string, error) {
	conn, err := RequireDaemonConnection(root)
	return conn.BaseURL, err
}

type ListedSession struct {
	discovery.Session
	Surface discovery.Surface
	Root    string
}

func RunListTo(out, msg io.Writer, roots []string, includeImplicit bool) error {
	return RunListToPolicy(out, msg, roots, includeImplicit, false)
}

// RunListToPolicy lists the sessions under roots. An entry that cannot be read
// is named and never hides the readable rows, in the root that holds it or in
// any other root. The exit status follows what the user asked for:
//
//   - With default roots (skipUnreadable), an unreadable entry or store is a
//     warning. The command fails only when no store could be read at all.
//   - With explicit roots (--root, ANTIGRAVITY_CLI_ROOT), the user named every
//     store and asked for every conversation in it, and an unreadable entry may
//     be one of them. The command prints every readable row from every root,
//     then fails with each entry or store it could not read.
//   - An unreadable .pb beside a readable .db of the same conversation changes
//     neither: the .db is the source, so the .pb is only named in a warning.
func RunListToPolicy(out, msg io.Writer, roots []string, includeImplicit, skipUnreadable bool) error {
	sessions, strictErr, err := collectSessions(msg, roots, includeImplicit, skipUnreadable)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return noSessions(msg, roots, strictErr)
	}
	multi := len(roots) > 1
	for _, s := range sessions {
		marker := " "
		if cache.Exists(s.SidecarPath) {
			marker = "*"
		}
		if multi {
			fmt.Fprintf(out, "%s %s  %s  (%s)  %s\n", marker, s.CascadeID, s.ModTime.Format(time.RFC3339), s.Bucket, s.Surface)
		} else {
			fmt.Fprintf(out, "%s %s  %s  (%s)\n", marker, s.CascadeID, s.ModTime.Format(time.RFC3339), s.Bucket)
		}
	}
	fmt.Fprintf(msg, "\n(* = sidecar present)\n")
	// Explicit roots fail when any entry or store was unreadable, after the
	// readable sessions are shown.
	return strictErr
}

func noSessions(msg io.Writer, roots []string, strictErr error) error {
	if strictErr == nil {
		fmt.Fprintf(msg, "no sessions found under %s\n", strings.Join(roots, ", "))
	}
	return strictErr
}

// collectSessions finds the sessions a listing shows, newest first, under the
// rules of RunListToPolicy. strictErr holds what could not be read under
// explicit roots, to be returned after the readable sessions were used; err
// means nothing could be read.
func collectSessions(msg io.Writer, roots []string, includeImplicit, skipUnreadable bool) (sessions []ListedSession, strictErr, err error) {
	read := 0
	var lastErr error
	var strictErrs []error
	for _, root := range roots {
		found, err := listSessionsForDisplayHook(root, includeImplicit)
		if p := discovery.AsPartialList(err); p != nil {
			for _, e := range p.Shadowed() {
				fmt.Fprintf(msg, "warning: ignoring unreadable %s: %v (the readable database of the same conversation is listed)\n", e.Path, e.Err)
			}
			err = discovery.ListProblem(err)
		}
		if err != nil {
			switch {
			case skipUnreadable && len(found) > 0:
				fmt.Fprintf(msg, "warning: listing the readable sessions under %s; unreadable: %v\n", root, err)
				lastErr = err
			case skipUnreadable:
				fmt.Fprintf(msg, "warning: skipping unreadable store %s: %v\n", root, err)
				lastErr = err
			default:
				strictErrs = append(strictErrs, err)
			}
			if len(found) == 0 {
				continue
			}
		}
		// An absent store lists nothing and proves nothing was readable; a
		// store that listed sessions was read even if it moved since.
		if _, statErr := os.Stat(root); len(found) > 0 || statErr == nil || !errors.Is(statErr, fs.ErrNotExist) {
			read++
		}
		surface := discovery.DetectSurface(root)
		for _, s := range found {
			sessions = append(sessions, ListedSession{Session: s, Surface: surface, Root: root})
		}
	}
	slices.SortStableFunc(sessions, func(a, b ListedSession) int {
		return b.ModTime.Compare(a.ModTime)
	})
	if read == 0 && lastErr != nil {
		return nil, nil, fmt.Errorf("no readable stores found: %w", lastErr)
	}
	return sessions, joinErrors(strictErrs), nil
}

// joinErrors is nil for none, the error itself for one, and errors.Join for
// several.
func joinErrors(errs []error) error {
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	}
	return errors.Join(errs...)
}

// listSessionsForDisplayHook is ListSessionsForDisplay, replaceable in tests.
var listSessionsForDisplayHook = ListSessionsForDisplay

func ListSessionsForDisplay(root string, includeImplicit bool) ([]discovery.Session, error) {
	if includeImplicit {
		return discovery.ListSessions(root)
	}
	return discovery.ListConversationSessions(root)
}

func FetchByID(ctx context.Context, roots []string, id string) (*daemon.Trajectory, string, error) {
	return FetchByIDPolicy(ctx, roots, id, false, os.Stderr)
}

func FetchByIDPolicy(ctx context.Context, roots []string, id string, skipUnreadable bool, warn io.Writer) (*daemon.Trajectory, string, error) {
	if warn == nil {
		warn = os.Stderr
	}
	id = strings.TrimSuffix(id, ".pb")
	id = strings.TrimSuffix(id, ".db")
	root, sess, found, skipped, err := findSessionRootPolicy(roots, id, skipUnreadable, warn)
	if err != nil {
		return nil, "", err
	}
	if found {
		fallback := sidecarFallback(ctx, root, id, sess)
		conn, err := RequireDaemonConnectionContext(ctx, root)
		if err != nil {
			if ctx != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, "", ctxErr
				}
			}
			for _, cand := range fallback.Candidates() {
				cached, cacheErr := cache.Read(cand.SidecarPath)
				if cacheErr != nil {
					if !errors.Is(cacheErr, fs.ErrNotExist) {
						fmt.Fprintf(warn, "warning: sidecar read failed: %v\n", cacheErr)
					}
					continue
				}
				expectedID, ok := session.CheckSidecarSessionContext(ctx, cached, cand)
				if ctx != nil {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return nil, "", ctxErr
					}
				}
				if !ok {
					fmt.Fprintf(warn, "warning: ignoring cached sidecar %s: cascadeId %q does not match session %q\n", cand.SidecarPath, cached.CascadeID, expectedID)
				} else if !fallback.Admits(cand, expectedID) {
					fmt.Fprintf(warn, "warning: ignoring cached sidecar %s: %s holds a different conversation than %s\n", cand.SidecarPath, cand.PBPath, sess.PBPath)
				} else if cand.CascadeID != id && (!strings.EqualFold(expectedID, id) || !strings.EqualFold(cached.CascadeID, id)) {
					fmt.Fprintf(warn, "warning: ignoring cached sidecar %s: requested id %q does not match session %q\n", cand.SidecarPath, id, expectedID)
				} else {
					if ctx != nil {
						if ctxErr := ctx.Err(); ctxErr != nil {
							return nil, "", ctxErr
						}
					}
					fmt.Fprintf(warn, "warning: daemon unreachable (%v); using cached sidecar without refreshing it\n", err)
					return cached, cand.SidecarPath, nil
				}
			}
			if ctx != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, "", ctxErr
				}
			}
			return nil, "", err
		}
		traj, served, err := session.FetchDiskWithFallback(ctx, conn, root, fallback)
		if err == nil && traj != nil && served.CascadeID != id && !strings.EqualFold(traj.CascadeID, id) {
			return nil, "", fmt.Errorf("session %s resolved to cascadeId %q, does not match requested %q", served.PBPath, traj.CascadeID, id)
		}
		if err != nil && traj == nil {
			// A failed daemon read is not evidence that a sidecar is usable.
			return nil, "", err
		}
		return traj, served.SidecarPath, err
	}

	// No store holds id readably. A store skipped because an entry in it may
	// be id's source (as opposed to one that could not be listed at all) means
	// nothing here can be checked against that source, and a daemon asked for
	// the id would answer without one: fail, naming the entry. Main refuses
	// such a fetch too, before it calls any daemon.
	if sourceErr := unreadableSources(roots, skipped); sourceErr != nil {
		return nil, "", sourceErr
	}

	var errs []error
	for _, r := range roots {
		if skipped[r] != nil {
			continue
		}
		traj, err := FetchFromRootDaemon(ctx, r, id)
		if err == nil {
			return traj, "", nil
		}
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, "", ctxErr
			}
		}
		if len(roots) == 1 {
			return nil, "", err
		}
		errs = append(errs, fmt.Errorf("%s: %w", r, err))
	}
	if len(errs) == 0 {
		// Every store was skipped: say why, since the warnings may be gone.
		var why []error
		for _, r := range roots {
			if err := skipped[r]; err != nil {
				why = append(why, err)
			}
		}
		if len(why) > 0 {
			return nil, "", fmt.Errorf("no readable stores found for %s: %w", id, errors.Join(why...))
		}
		return nil, "", fmt.Errorf("no readable stores found for %s", id)
	}
	return nil, "", errors.Join(errs...)
}

// unreadableSources joins, in root order, the reasons skipped stores were skipped
// when they are discovery.UnreadableSourceError, nil when there are none.
func unreadableSources(roots []string, skipped map[string]error) error {
	var errs []error
	for _, r := range roots {
		var src *discovery.UnreadableSourceError
		if errors.As(skipped[r], &src) {
			errs = append(errs, skipped[r])
		}
	}
	return joinErrors(errs)
}

// sidecarFallback says which sidecars may stand in for id when no daemon can
// verify sess. With a daemon, FindByID's conversations/ match is the copy the
// daemon loads and checks. Without one, a newer exact filename match in
// implicit/ (as after restoring sessions into one store) is tried first, then
// the older copies, as listed when the fallback is needed. Another copy serves
// only when its source stores the id sess stored before the daemon was asked
// (see session.SidecarFallback). A session matched only by its internal id, or
// one with no other copy, has no other copies to consider.
func sidecarFallback(ctx context.Context, root, id string, sess discovery.Session) session.SidecarFallback {
	fb := session.SidecarFallback{Primary: sess}
	if sess.CascadeID != id {
		return fb
	}
	if matches, err := discovery.ExactMatchesByID(root, id); err != nil || len(matches) < 2 {
		return fb
	}
	fb.PrimaryID = session.ExpectedCascadeIDContext(ctx, sess)
	fb.Copies = func() []discovery.Session {
		matches, err := discovery.ExactMatchesByID(root, id)
		if err != nil {
			return nil
		}
		return matches
	}
	return fb
}

func FetchFromRootDaemon(ctx context.Context, root, id string) (*daemon.Trajectory, error) {
	conn, err := RequireDaemonConnectionContext(ctx, root)
	if err != nil {
		return nil, err
	}
	// Decided before the fetch: the server may stop while it runs.
	shared := strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL")) == "" && isSharedServer(root, conn)
	traj, err := FetchTrajectory(ctx, conn, root, "", id, "")
	// With no disk copy, a reply without a conversation id is not the
	// conversation, whichever server sent it.
	if err == nil && (traj == nil || traj.CascadeID == "" || shared && !strings.EqualFold(traj.CascadeID, id)) {
		// The address is left out: a pinned URL may carry credentials.
		err = fmt.Errorf("daemon did not return conversation %s", id)
	}
	if err == nil || !shared || (ctx != nil && ctx.Err() != nil) {
		return traj, err
	}
	// The id is on no disk, so only the server holding it in memory can
	// serve it. Discovery prefers a shared CLI server, but the conversation
	// may be running in a standalone agy session in the same store. Ask
	// those briefly, so a stalled one cannot hold up the next store, and
	// accept only a reply that is this conversation.
	if ctx == nil {
		ctx = context.Background()
	}
	attempts := 0
	for _, cand := range rootConnections(ctx, root) {
		if sameEndpoint(cand.BaseURL, conn.BaseURL) {
			continue
		}
		if attempts >= 8 || ctx.Err() != nil {
			break
		}
		attempts++
		attemptCtx, cancel := context.WithTimeout(ctx, fallbackFetchTimeout)
		next, nextErr := FetchTrajectory(attemptCtx, cand, root, "", id, "")
		cancel()
		if nextErr == nil && next != nil && strings.EqualFold(next.CascadeID, id) {
			return next, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, err
}

// fallbackFetchTimeout bounds each request to a standalone server tried after
// the shared CLI server could not serve a conversation.
var fallbackFetchTimeout = 5 * time.Second

// isSharedServer reports whether discovery chose root's confirmed shared CLI
// server for conn; tests replace it.
var isSharedServer = func(_ string, conn discovery.Connection) bool { return conn.Shared }

// rootConnections lists a store's servers; tests replace it.
var rootConnections = discovery.ConnectionsContext

func sameEndpoint(a, b string) bool {
	return strings.TrimSuffix(a, "/") == strings.TrimSuffix(b, "/")
}

func FetchTrajectory(ctx context.Context, conn discovery.Connection, root, sidecarPath, id, fallbackID string) (*daemon.Trajectory, error) {
	client := session.NewDaemonClient(root, conn)
	traj, daemonErr := client.FetchTrajectoryWithFallback(ctx, id, fallbackID)
	if daemonErr == nil {
		return traj, nil
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
	}

	if sidecarPath != "" {
		if cached, err := cache.Read(sidecarPath); err == nil {
			fmt.Fprintf(os.Stderr, "warning: daemon unreachable (%v); using cached sidecar\n", daemonErr)
			return cached, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "warning: sidecar read failed: %v\n", err)
		}
	}
	return nil, fmt.Errorf("daemon fetch failed and no usable cache: %w", daemonErr)
}

// BuildSubagentResolver indexes the subagent sidecars beside sidecarPath. A
// parent served from implicit/ (a restored copy) also takes children saved
// under the store's conversations/, where subagent transcripts normally live;
// a child saved in both keeps its implicit/ copy and that copy's parent link.
func BuildSubagentResolver(sidecarPath string, errw io.Writer) render.SubagentResolver {
	if sidecarPath == "" {
		return nil
	}
	dir := filepath.Dir(sidecarPath)
	dirs := []string{dir}
	if filepath.Base(dir) == "implicit" {
		dirs = append(dirs, filepath.Join(filepath.Dir(dir), "conversations"))
	}
	res, err := subagent.BuildDirs(dirs, errw)
	if err != nil {
		fmt.Fprintf(errw, "warning: could not index subagents: %v\n", err)
		return nil
	}
	return res
}

func WriteMarkdown(out string, t *daemon.Trajectory, r render.SubagentResolver, stdout io.Writer) error {
	if out == "" {
		_, err := render.MarkdownTree(stdout, t, time.Time{}, r)
		return err
	}

	f, err := os.Create(out)
	if err != nil {
		return fmt.Errorf("create markdown output: %w", err)
	}
	_, writeErr := render.MarkdownTree(f, t, time.Time{}, r)
	if err := CloseOutput(f, writeErr); err != nil {
		return fmt.Errorf("write markdown output %s: %w", out, err)
	}
	return nil
}

func WriteJSON(out string, t *daemon.Trajectory, stdout io.Writer) error {
	if out == "" {
		return EncodeTrajectoryJSON(stdout, t)
	}

	f, err := os.Create(out)
	if err != nil {
		return fmt.Errorf("create json output: %w", err)
	}
	writeErr := EncodeTrajectoryJSON(f, t)
	if err := CloseOutput(f, writeErr); err != nil {
		return fmt.Errorf("write json output %s: %w", out, err)
	}
	return nil
}

func EncodeTrajectoryJSON(w io.Writer, t *daemon.Trajectory) error {
	if t != nil && len(t.RawJSON) > 0 {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, bytes.TrimSpace(t.RawJSON), "", "  "); err != nil {
			return fmt.Errorf("format raw trajectory JSON: %w", err)
		}
		pretty.WriteByte('\n')
		_, err := w.Write(pretty.Bytes())
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(t)
}

func CloseOutput(f *os.File, writeErr error) error {
	closeErr := f.Close()
	if writeErr != nil && closeErr != nil {
		return errors.Join(writeErr, closeErr)
	}
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
