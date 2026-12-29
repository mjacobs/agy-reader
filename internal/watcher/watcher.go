package watcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mjacobs/agy-reader/internal/cache"
	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/discovery"
	"github.com/mjacobs/agy-reader/internal/session"
	"github.com/mjacobs/agy-reader/internal/storepath"
	"github.com/mjacobs/agy-reader/internal/subagent"
	"github.com/mjacobs/agy-reader/internal/vcache"
	"github.com/mjacobs/agy-reader/internal/watchlock"
)

// Watcher holds the state of a --watch session that persists across ticks: the
// current daemon base URL (which goes stale whenever agy restarts on a new
// port), the client bound to it, and the consecutive-failure streak used for
// retry/log bookkeeping.
type Watcher struct {
	Ctx                 context.Context
	Root                string
	BaseURL             string
	Client              *daemon.Client
	UrlPinned           bool
	Logger              *log.Logger
	ConsecutiveFailures int
	AuthBlocked         bool
	// authRefused records that the last poll got a 401 or 403, even one
	// that did not block the watch, so this poll rediscovers the daemon.
	authRefused bool
	// forbiddenOnly lists conversations the daemon refuses while serving
	// others with the same endpoint and credential; their refusals do not
	// count toward the idle timeout.
	forbiddenOnly          forbiddenOnly
	Held                   RefusalMemo
	Verification           *vcache.Cache
	VerificationSaveFailed bool
	// given is the path this root was named by. While pending is set, it is
	// resolved again on every poll until the operating system can open it; Root is
	// what it resolved to.
	given   string
	pending bool
	// unopenable is set once the log says that a pending root cannot be opened.
	unopenable bool
	// late is set once a pending root has opened.
	late      bool
	watchLock *os.File
	// lockedStore is the folder that Root opened when it took watchLock.
	lockedStore os.FileInfo
	// originStore is the folder that Root first opened, used to distinguish a
	// retargeted alias from an ordinary primary root when its path closes.
	originStore os.FileInfo
	// lockedOnce is set once this root, not a repeat, got a lock of its own. If it
	// then leads to a store that it cannot lock, that is no error, and the watch ends
	// as idle only if polling the store would have let it.
	lockedOnce bool
	// polled is the store that a poll may write to: the one whose lock this
	// process holds for it. Without one, as in a single Tick, nothing is checked.
	polled          os.FileInfo
	watchRootRecord *os.File
	// recordedRoot is the path in watchRootRecord.
	recordedRoot    string
	waitingForOwner bool
	// standingBy is set while another root of this process syncs the store that
	// this one opens.
	standingBy bool
	// repeat marks a root that led, at the start, to the same store as an earlier
	// one. It syncs the store only while no other root of this process does, and
	// otherwise has no effect on the watch.
	repeat bool
	// takenOver is set while this root, a repeat or one without the lock of its
	// own, syncs a store in place of another root.
	takenOver      bool
	lockUnwritable bool
	verifier       *copyVerifier
	// slowCurrent lists current conversations whose check outlasted the
	// check deadline (agy-reader#3xjr, #grsx option 2).
	slowCurrent slowCurrent
	// daemonSightings lists the daemons that fallback discovery has found.
	daemonSightings daemonSightings
	// lookup finds the daemon of this root. undecided is set while a T3 Code port
	// has not answered it yet: that poll syncs nothing, keeps the daemon it knew,
	// and is no evidence for or against the idle timeout (agy-reader#zf3b).
	lookup    discovery.ACPLookup
	undecided bool

	Interval    time.Duration
	IdleTimeout time.Duration
	IdleTicks   int
	IdleExpired bool
}

func NewWatcher(
	ctx context.Context,
	root string,
	conn discovery.Connection,
	urlPinned bool,
	logger *log.Logger,
	interval, idleTimeout time.Duration,
	verification *vcache.Cache,
) *Watcher {
	return &Watcher{
		Ctx:          ctx,
		Root:         root,
		BaseURL:      conn.BaseURL,
		Client:       session.NewDaemonClient(root, conn),
		UrlPinned:    urlPinned,
		Logger:       logger,
		Interval:     interval,
		IdleTimeout:  idleTimeout,
		Verification: verification,
	}
}

const daemonDiscoveryTimeout = 2 * time.Second

func discoverDaemonConnection(ctx context.Context, root string) (discovery.Connection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, daemonDiscoveryTimeout)
	defer cancel()
	return discovery.DiscoverConnectionContext(probeCtx, root)
}

func discoverRecoveryConnections(ctx context.Context, root string) []discovery.Connection {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, daemonDiscoveryTimeout)
	defer cancel()
	return discovery.ConnectionsContext(probeCtx, root)
}

// Tick performs one watch iteration: (re)discover the daemon URL when needed,
// then sync stale sidecars.
func (w *Watcher) Tick() (idleExpired bool) {
	ctx := w.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	// A silent service at a T3 Code address must not hold up the other stores.
	ctx = daemon.LimitIdentification(ctx, discovery.ACPAnswerLimit)
	w.undecided = false
	haveScannedToken := false
	wasAuthBlocked := w.AuthBlocked
	priorURL, priorToken := w.BaseURL, ""
	if w.Client != nil {
		priorToken = w.Client.CSRFToken
	}
	if (w.ConsecutiveFailures > 0 || w.AuthBlocked || w.authRefused || w.BaseURL == "") && !w.UrlPinned {
		next, moved := w.rediscover(ctx, w.BaseURL)
		if ctx.Err() != nil {
			return false
		}
		switch {
		case moved:
			w.BaseURL = next.BaseURL
			w.Client = session.NewDaemonClient(w.Root, next)
			haveScannedToken = w.Client.CSRFToken != ""
		case next.Token != "":
			w.Client.CSRFToken = next.Token
			w.Client.Shared = next.Shared
			haveScannedToken = true
		}
	}
	if holds, dropped := w.confirmSharedServer(); holds {
		haveScannedToken = true
		w.undecided = false
	} else if dropped {
		// Look for a standalone session or a replacement shared server
		// now rather than idling a poll.
		if next, moved := w.rediscover(ctx, ""); moved {
			w.BaseURL = next.BaseURL
			w.Client = session.NewDaemonClient(w.Root, next)
			haveScannedToken = w.Client.CSRFToken != ""
		}
		if ctx.Err() != nil {
			return false
		}
	}
	if w.undecided {
		w.Logger.Printf("tick: 0 synced, 0 skipped, 0 up-to-date, 0 failed (waiting for T3 Code to answer; retrying every %s)", w.Interval)
		return false
	}
	if w.BaseURL == "" {
		w.Logger.Printf("tick: 0 synced, 0 skipped, 0 up-to-date, 0 failed (agy daemon not found yet; retrying every %s)", w.Interval)
		return w.UpdateIdle(true)
	}
	if !haveScannedToken {
		if token, shared := discovery.DiscoverCredentialForURL(w.Root, w.BaseURL); token != "" {
			w.Client.CSRFToken, w.Client.Shared = token, shared
		}
	}
	if w.AuthBlocked && (w.Client.BaseURL != priorURL || w.Client.CSRFToken != priorToken) {
		// The rejection was for the previous endpoint or credential. Nothing
		// is known yet about the new pair, so it starts unblocked.
		w.AuthBlocked = false
	}
	if w.Held == nil {
		w.Held = RefusalMemo{}
	}
	if w.forbiddenOnly == nil {
		w.forbiddenOnly = forbiddenOnly{}
	}
	if w.slowCurrent == nil {
		w.slowCurrent = slowCurrent{}
	}
	if w.Verification != nil {
		w.Verification.ResetStats()
	}
	refused := false
	confirmed := 0
	if w.verifier != nil {
		w.verifier.confirms = w.IdleTimeout > 0
	}
	synced, skipped, upToDate, failed, authBlocked := watchTickCachedPolicy(ctx, w.Client, w.Root, w.Logger, &w.ConsecutiveFailures, w.UrlPinned, w.Held, w.Verification, w.verifier, w.AuthBlocked, &refused, w.forbiddenOnly, w.slowCurrent, &w.daemonSightings, &confirmed, newLockedFolder(w.Root, w.polled))
	w.authRefused = refused
	if w.Verification != nil {
		if err := w.Verification.Save(); err != nil {
			if !w.VerificationSaveFailed {
				w.Logger.Printf("watch: verification cache save failed (continuing in memory): %v", err)
			}
			w.VerificationSaveFailed = true
		} else {
			w.VerificationSaveFailed = false
		}
	}
	w.BaseURL = w.Client.BaseURL
	if wasAuthBlocked && !authBlocked && synced > 0 {
		w.Logger.Printf("watch: authentication recovered; syncing resumed")
	}
	w.AuthBlocked = authBlocked
	cacheNote := ""
	if w.Verification != nil {
		reused, checked, private, deferred := w.Verification.DetailedStats()
		cacheNote = fmt.Sprintf(" (verification: %d reused, %d checked (%d private, %d deferred))", reused, checked, private, deferred)
	}
	w.Logger.Printf("tick: %d synced, %d skipped, %d up-to-date, %d failed%s", synced, skipped, upToDate, failed, cacheNote)
	if synced+confirmed == 0 && w.ConsecutiveFailures == 0 {
		err := w.lookup.ConfirmQuiet(ctx, w.BaseURL)
		if ctx.Err() != nil {
			return false
		}
		if errors.Is(err, discovery.ErrACPUndecided) {
			// A refused conversation shows that the daemon answered this poll.
			// Without one, the question alone does not end an idle streak.
			return refused && w.UpdateIdle(false)
		}
		if err != nil {
			w.Logger.Printf("watch: the daemon at %s did not confirm its earlier listing", w.BaseURL)
			w.BaseURL = ""
			w.Client = session.NewDaemonClient(w.Root, discovery.Connection{})
			return w.UpdateIdle(true)
		}
	}
	// A slow-current conversation served in full by a liveness fetch was
	// synced on main, whichever daemon served it, so it keeps this poll out of
	// the idle streak as main's sync did (agy-reader#4616).
	return w.UpdateIdle(pollCountsTowardIdle(synced+confirmed, w.ConsecutiveFailures))
}

// pollCountsTowardIdle is the one decision whether a finished poll counts
// toward the idle timeout. A poll in which any conversation synced keeps watch
// running, whichever daemon served it: the watcher's own, a standalone session
// after the shared CLI server failed, or the isolated verifier. That holds
// also when the same poll was refused or then found its daemon unreachable
// (Matt on agy-reader#8d4y, 2026-12-07). Otherwise the poll counts while the
// failure streak runs. The streak itself, and which daemon a refusal belongs
// to, are not changed by a sync elsewhere.
func pollCountsTowardIdle(synced, consecutiveFailures int) bool {
	return synced == 0 && consecutiveFailures > 0
}

// minIdlePolls is how many consecutive counted polls a root needs before it can
// expire. Each counted poll is credited one interval, so an interval at least
// as long as the idle timeout used to expire the root on its first counted
// poll, before any second request could show the daemon recovered, for example
// after one quick rejection at startup (agy-reader#kgvv, Matt's option 2: "Go
// with option 2, as the December 8 comment recommends"). Requiring two polls
// changes nothing when the interval is shorter than the timeout, which already
// needs at least two, and only keeps watch running longer otherwise.
const minIdlePolls = 2

func (w *Watcher) UpdateIdle(idle bool) (idleExpired bool) {
	if !idle {
		w.IdleTicks = 0
		w.IdleExpired = false
		return false
	}
	w.IdleTicks++
	if w.IdleTimeout <= 0 {
		return false
	}
	if w.IdleTicks >= minIdlePolls && time.Duration(w.IdleTicks)*w.Interval >= w.IdleTimeout {
		if !w.IdleExpired {
			if w.AuthBlocked {
				w.Logger.Printf("watch: daemon rejected authentication for ~%s; root is idle (still polling; the process exits once every root is idle)", w.IdleTimeout)
			} else {
				w.Logger.Printf("watch: daemon unreachable for ~%s; root is idle (still polling; the process exits once every root is idle)", w.IdleTimeout)
			}
		}
		w.IdleExpired = true
		return true
	}
	return false
}

// Run polls every session root each interval, fetching trajectories for
// any conversations/ .pb whose sidecar is missing or older than the source's
// ModTime.
//
// A root that the operating system cannot open has to be passed as it was given,
// not resolved (see storepath.Resolve), so that it can be resolved again later.
func Run(roots []string, interval, idleTimeout time.Duration, retryUnwritable bool) error {
	if interval <= 0 {
		return fmt.Errorf("--watch-interval must be positive, got %s", interval)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return runLoop(ctx, roots, interval, idleTimeout, retryUnwritable)
}

func WatchLogLabels(roots []string) []string {
	if len(roots) == 1 {
		return []string{""}
	}
	surfaces := make([]discovery.Surface, len(roots))
	counts := map[discovery.Surface]int{}
	for i, r := range roots {
		surfaces[i] = discovery.DetectSurface(r)
		counts[surfaces[i]]++
	}
	labels := make([]string, len(roots))
	for i := range roots {
		label := string(surfaces[i])
		if counts[surfaces[i]] > 1 {
			label = roots[i]
		}
		labels[i] = "[" + label + "] "
	}
	return labels
}

// RunLoop watches caller-specified roots until cancellation or idle timeout.
func RunLoop(ctx context.Context, roots []string, interval, idleTimeout time.Duration) error {
	return runLoop(ctx, roots, interval, idleTimeout, false)
}

func runLoop(ctx context.Context, roots []string, interval, idleTimeout time.Duration, retryUnwritable bool) error {
	pinned := strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL")) != ""
	verifier := pairedVerifierConfig()
	labels := WatchLogLabels(roots)
	watchers := make([]*Watcher, 0, len(roots))
	seen, names := map[string]bool{}, map[string]bool{}
	defer func() {
		for _, w := range watchers {
			if w.watchRootRecord != nil {
				_ = w.watchRootRecord.Close()
			}
			if w.watchLock != nil {
				_ = w.watchLock.Close()
			}
		}
	}()
	for i, root := range roots {
		if ctx.Err() != nil {
			break
		}
		// Never poll the spelling as given: joined to a file name, its ".." would
		// be cleaned as text. The path can open by now although it did not when the
		// caller resolved it (agy-reader#k8vq).
		given := root
		root = storepath.Resolve(root)
		// A default root over a limit has its own retry (retryableDefaultLockError),
		// which lets the watch end as idle.
		pending := storepath.Unopenable(root) || !retryUnwritable && storepath.Blocked(given, root)
		key, err := storepath.Abs(root)
		if err != nil {
			return err
		}
		if names[key] {
			continue
		}
		names[key] = true
		if resolved, err := filepath.EvalSymlinks(key); err == nil {
			key = resolved
		}
		var originStore os.FileInfo
		if !pending {
			originStore, _ = storepath.Identity(root)
		}
		logger := log.New(os.Stderr, labels[i], log.LstdFlags)
		w := &Watcher{
			Ctx:         ctx,
			Root:        root,
			given:       given,
			UrlPinned:   pinned,
			Logger:      logger,
			Interval:    interval,
			IdleTimeout: idleTimeout,
			originStore: originStore,
			pending:     pending && !seen[key],
			repeat:      seen[key],
		}
		// EvalSymlinks follows more links than the operating system. A path that
		// does not open must not put another name of its store in reserve.
		seen[key] = seen[key] || !pending
		if !w.repeat && !w.pending && !w.connect(verifier) {
			break
		}
		watchers = append(watchers, w)
	}

	tickAll := func() (allIdleExpired bool, err error) {
		allIdleExpired = true
		// taken holds the stores that roots without a lock of their own sync, or
		// wait for, in this poll.
		var taken []os.FileInfo
		take := func(w *Watcher) {
			if store, err := os.Stat(w.Root); err == nil {
				taken = append(taken, store)
			}
		}
		for _, w := range watchers {
			if ctx.Err() != nil {
				return false, nil
			}
			if w.repeat {
				continue
			}
			// While the path given for this root does not open, there is nothing
			// to sync or lock. Its idle state is unknown, so it does not end
			// the watch either.
			if w.pending && (!w.reopen() || !w.connect(verifier)) {
				allIdleExpired = false
				continue
			}
			if w.originStore == nil {
				w.originStore, _ = storepath.Identity(w.Root)
			}
			if w.watchLock != nil {
				if w.leadsElsewhere() {
					// Another process may own the store that the path leads to now,
					// and another watch may want the one it left (agy-reader#1hvz).
					w.Logger.Printf("watch: %s leads to another store now; its lock is needed before syncing goes on", w.Root)
					_ = w.giveLock().Close()
					w.waitingForOwner, w.lockUnwritable = false, false
				} else if w.retargetedAliasDeleted(watchers) {
					// A retargeted alias whose path is removed cannot keep its new
					// store locked while another root still watches its original store
					// (agy-reader#ea2f). Ordinary deleted primary roots keep their lock.
					w.Logger.Printf("watch: %s closed after retargeting; releasing its store lock", w.Root)
					_ = w.giveLock().Close()
					w.waitingForOwner, w.lockUnwritable = false, false
				}
			}
			if w.watchLock == nil {
				lock, err := acquireWatchLock(w.Root)
				if err != nil {
					w.takenOver = false
				}
				if err != nil && w.lockedOnce {
					if !w.lockUnwritable {
						w.Logger.Printf("watch: cannot lock the store at %s; retrying: %v", w.Root, err)
					}
					w.lockUnwritable, w.waitingForOwner = true, false
					if !w.idleWithoutLock() {
						allIdleExpired = false
					}
					continue
				}
				// A root that opened later must not end a watch that has been
				// syncing the other roots without it.
				late := w.late && err != nil && !errors.Is(err, os.ErrNotExist)
				if late || retryUnwritable && retryableDefaultLockError(w.Root, err) {
					if !w.lockUnwritable {
						w.Logger.Printf("watch: cannot write store lock for %s; retrying: %v", w.Root, err)
					}
					w.lockUnwritable = true
					w.waitingForOwner = false
					if !w.idleWhileLockUnwritable() {
						allIdleExpired = false
					}
					continue
				}
				w.lockUnwritable = false
				if errors.Is(err, os.ErrNotExist) {
					if !w.UpdateIdle(true) {
						allIdleExpired = false
					}
					continue
				}
				if err != nil {
					return false, fmt.Errorf("watch: lock store %s: %w", w.Root, err)
				}
				if lock == nil {
					switch holder := lockHolder(watchers, w.Root); {
					case holder == nil:
						w.standingBy = false
						if !w.waitingForOwner {
							w.Logger.Printf("watch: another watcher owns this store; waiting for it to exit")
							w.waitingForOwner = true
						}
						take(w)
						if w.lockedOnce {
							w.UpdateIdle(false)
						}
						allIdleExpired = false
						continue
					case holder.repeat:
						// Without the repeat, this root would have got the lock.
						lock = holder.giveLock()
					case syncedHere(w.Root, watchers, taken):
						// This store is synced under another of its names, whose
						// idle state decides for both. Waiting for the lock of this
						// very process would keep it from ever ending.
						if !w.standingBy {
							w.Logger.Printf("watch: this store is already synced under another root; standing by")
						}
						w.standingBy = true
						w.takenOver = false
						w.waitingForOwner = false
						if w.lockedOnce {
							w.UpdateIdle(false)
						}
						continue
					default:
						// The root that locked the store no longer opens it.
						if !w.takeOver(holder, verifier) {
							return false, nil
						}
						take(w)
						if !w.poll(holder) {
							allIdleExpired = false
						}
						continue
					}
				}
				w.standingBy, w.takenOver = false, false
				w.lockedOnce = true
				w.holdLock(lock)
				if lockHolder(watchers, w.Root) != w {
					// The path changed while its store was being locked.
					_ = w.giveLock().Close()
					allIdleExpired = false
					continue
				}
				w.recordRoot(w.Root)
				w.Logger.Printf("watch: acquired store lock; syncing enabled")
				// The previous owner may have saved newer reuse entries while
				// this process waited. Load them only after taking ownership.
				w.Verification = vcache.New(w.Root)
			} else if w.recordedRoot != w.Root && lockHolder(watchers, w.Root) == w {
				w.recordRoot(w.Root)
			}
			if !w.poll(w) {
				allIdleExpired = false
			}
		}
		// The other names of those stores. One helps only when its store opens and
		// no root above syncs it, because that root cannot be opened, or closed, or
		// now leads elsewhere (agy-reader#225d). Its own failures are no one's
		// concern: the watch goes on, or ends, as it would without it.
		for _, w := range watchers {
			if ctx.Err() != nil {
				return false, nil
			}
			if !w.repeat {
				continue
			}
			if w.watchLock != nil && (w.leadsElsewhere() || lockHolder(watchers, w.Root) != w) {
				// Its path leads to another store now, or to none. Another process
				// can sync the one it left (agy-reader#czcv).
				_ = w.giveLock().Close()
			}
			if _, err := os.Stat(w.Root); err != nil || syncedHere(w.Root, watchers, taken) {
				w.takenOver, w.waitingForOwner = false, false
				continue
			}
			holder := w
			if w.watchLock == nil {
				lock, err := acquireWatchLock(w.Root)
				if err != nil {
					if !w.lockUnwritable && !errors.Is(err, os.ErrNotExist) {
						w.Logger.Printf("watch: cannot write store lock for %s; retrying: %v", w.Root, err)
						w.lockUnwritable = true
					}
					w.takenOver = false
					continue
				}
				w.lockUnwritable = false
				if lock != nil {
					w.holdLock(lock)
					if lockHolder(watchers, w.Root) != w {
						// The path changed while its store was being locked.
						_ = w.giveLock().Close()
						allIdleExpired = false
						continue
					}
				} else if holder = lockHolder(watchers, w.Root); holder == nil {
					if !w.waitingForOwner {
						w.Logger.Printf("watch: another watcher owns this store; waiting for it to exit")
					}
					w.waitingForOwner, w.takenOver = true, false
					take(w)
					allIdleExpired = false
					continue
				}
			}
			if !w.takeOver(holder, verifier) {
				return false, nil
			}
			take(w)
			if !w.poll(holder) {
				allIdleExpired = false
			}
		}
		return allIdleExpired, nil
	}
	processLogger := log.New(os.Stderr, "", log.LstdFlags)
	exitLine := func() {
		processLogger.Printf("watch: all roots idle for ~%s; exiting (a path-triggered unit relaunches on the next agy/IDE activity)", idleTimeout)
	}
	if ctx.Err() != nil {
		processLogger.Printf("watch: shutdown signal received")
		return nil
	}

	allIdle, err := tickAll()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		processLogger.Printf("watch: shutdown signal received")
		return nil
	}
	if allIdle {
		exitLine()
		return nil
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			processLogger.Printf("watch: shutdown signal received")
			return nil
		case <-t.C:
			allIdle, err := tickAll()
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				processLogger.Printf("watch: shutdown signal received")
				return nil
			}
			if allIdle {
				exitLine()
				return nil
			}
		}
	}
}

// connect finds the daemon of a root before its first poll. It returns false if
// the watch was told to stop meanwhile.
func (w *Watcher) connect(verifier verifierConfig) bool {
	conn := discovery.Connection{}
	if v := strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL")); v != "" {
		conn.BaseURL = v
	} else if discovered, err := w.discover(w.Ctx); err == nil {
		conn = discovered
	} else if w.Ctx.Err() == nil {
		w.Logger.Printf("watch: daemon not running yet; starting with auto-discovery pending: %v", err)
	}
	if w.Ctx.Err() != nil {
		return false
	}
	w.Logger.Printf("watch: root=%s daemon=%s interval=%s idle-timeout=%s", w.Root, conn.BaseURL, w.Interval, w.IdleTimeout)
	w.BaseURL = conn.BaseURL
	w.Client = session.NewDaemonClient(w.Root, conn)
	if w.UrlPinned && len(verifier.Command) > 0 && discovery.DetectSurface(w.Root) == discovery.SurfaceCLI {
		w.verifier = &copyVerifier{config: verifier, lastAttempt: make(map[string]time.Time)}
	}
	return true
}

// reopen resolves the path given for a root that could not be opened, as the
// operating system would open it now, and reports whether it can. Once it can,
// Root stays what it resolved to, as for a root that opens at the start. While it
// cannot, the log says so once (agy-reader#2es1). A ".." that can be applied is not
// enough: the store after it can still be missing (agy-reader#8s1e).
func (w *Watcher) reopen() bool {
	root := filepath.Clean(storepath.Resolve(w.given))
	if _, err := os.Stat(root); err == nil {
		w.Root = root
		w.pending, w.late = false, true
		return true
	}
	if w.unopenable {
		return false
	}
	if storepath.Unopenable(w.given) {
		w.unopenable = true
		w.Logger.Printf("watch: cannot open %s; restart the watch once the path is repaired", w.given)
	} else if _, err := os.Stat(w.given); err != nil {
		w.unopenable = true
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		w.Logger.Printf("watch: cannot open %s: %v; syncing starts once it opens (retrying every %s)", w.given, err, w.Interval)
	}
	return false
}

// holdLock makes w the holder of lock, the lock of the store its path opens.
func (w *Watcher) holdLock(lock *os.File) {
	w.watchLock = lock
	w.lockedStore, _ = storepath.Identity(w.Root)
}

// leadsElsewhere reports whether the path of w, which holds a lock, opens a store
// other than the locked one. A path that opens nothing does not: w keeps the lock for
// when it opens again.
func (w *Watcher) leadsElsewhere() bool {
	store, err := os.Stat(w.Root)
	return err == nil && !os.SameFile(store, w.lockedStore)
}

// retargetedAliasDeleted reports whether w holds a lock on a store other than
// the one it first opened, its own path no longer exists, and another
// root in watchers still opens w's original store (agy-reader#ea2f, #pat3).
func (w *Watcher) retargetedAliasDeleted(watchers []*Watcher) bool {
	if w.watchLock == nil || w.originStore == nil || w.lockedStore == nil {
		return false
	}
	if os.SameFile(w.lockedStore, w.originStore) {
		return false
	}
	if _, err := os.Stat(w.Root); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	for _, other := range watchers {
		if other == w {
			continue
		}
		if info, err := os.Stat(other.Root); err == nil && os.SameFile(info, w.originStore) {
			return true
		}
	}
	return false
}

// poll runs a Tick of w under the lock of holder.
func (w *Watcher) poll(holder *Watcher) (idleExpired bool) {
	w.polled = holder.lockedStore
	return w.Tick()
}

// Test seams for deterministic symlink-swap reproduction in watcher tests.
var (
	beforeWriteSidecarHook      func(sidecarPath string)
	beforeCaptureSidecarHook    func(sidecarPath string)
	beforeParentLinkResolveHook func()
)

// lockedFolder is the store whose lock a poll runs under. The root can come to lead
// to another store while the poll waits for a daemon, and another process may own that
// one. The methods of a nil *lockedFolder check and change nothing.
type lockedFolder struct {
	root  string
	store os.FileInfo
	// path is the store without links, if known.
	path string
	// dir is a directory handle on the locked store, verified against store. Using
	// dir (and subdirectories opened from it) keeps single-sidecar reads and writes
	// inside the locked store even when root symlinks move or the link-free path
	// exceeds the system path-length limit (agy-reader#2js5, agy-reader#k7jw).
	dir     *os.Root
	subdirs map[string]*os.Root
}

func newLockedFolder(root string, store os.FileInfo) *lockedFolder {
	if store == nil {
		return nil
	}
	f := &lockedFolder{root: root, store: store}
	if path, err := filepath.EvalSymlinks(root); err == nil {
		if info, err := os.Stat(path); err == nil && os.SameFile(info, store) {
			f.path = path
		}
	}
	if r, err := os.OpenRoot(root); err == nil {
		if info, err := r.Stat("."); err == nil && os.SameFile(info, store) {
			f.dir = r
		} else {
			_ = r.Close()
		}
	}
	return f
}

func (f *lockedFolder) close() {
	if f == nil {
		return
	}
	for _, sub := range f.subdirs {
		_ = sub.Close()
	}
	f.subdirs = nil
	if f.dir != nil {
		_ = f.dir.Close()
		f.dir = nil
	}
}

// open reports whether the root leads to the locked store now.
func (f *lockedFolder) open() bool {
	if f == nil {
		return true
	}
	store, err := os.Stat(f.root)
	if err != nil || !os.SameFile(store, f.store) {
		return false
	}
	if f.dir == nil {
		if r, err := os.OpenRoot(f.root); err == nil {
			if info, err := r.Stat("."); err == nil && os.SameFile(info, f.store) {
				f.dir = r
			} else {
				_ = r.Close()
			}
		}
	}
	return true
}

func (f *lockedFolder) openSubdir(relDir string) (*os.Root, error) {
	if f.dir == nil && f.path != "" {
		if r, err := os.OpenRoot(f.path); err == nil {
			if info, err := r.Stat("."); err == nil && os.SameFile(info, f.store) {
				f.dir = r
			} else {
				_ = r.Close()
			}
		}
	}
	if f.dir == nil {
		return nil, errors.New("locked store directory handle unavailable")
	}
	if relDir == "." {
		return f.dir, nil
	}
	if f.subdirs != nil {
		if sub, ok := f.subdirs[relDir]; ok {
			// Re-verify cached handles against f.dir so a mid-poll symlink retarget
			// or directory rename out of the locked store is not reused (agy-reader#yf6x).
			dirInfo, dirErr := f.dir.Stat(relDir)
			subInfo, subErr := sub.Stat(".")
			if dirErr == nil && subErr == nil && os.SameFile(dirInfo, subInfo) {
				return sub, nil
			}
			_ = sub.Close()
			delete(f.subdirs, relDir)
		}
	}
	sub, err := f.dir.OpenRoot(relDir)
	if err != nil {
		return nil, err
	}
	if f.subdirs == nil {
		f.subdirs = map[string]*os.Root{}
	}
	f.subdirs[relDir] = sub
	return sub, nil
}

func (f *lockedFolder) subdirFor(path string) (*os.Root, string, error) {
	rel, err := filepath.Rel(f.root, path)
	if err != nil {
		return nil, "", err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("path %s is outside locked root %s", path, f.root)
	}
	sub, err := f.openSubdir(filepath.Dir(rel))
	if err != nil {
		return nil, "", err
	}
	return sub, filepath.Base(rel), nil
}

// removeNewer deletes the unverified transcript beside a sidecar verified
// against a source last changed at source.
func (f *lockedFolder) removeNewer(sidecarPath string, source time.Time) {
	if f == nil {
		cache.RemoveNewer(sidecarPath, source)
		return
	}
	if sub, name, err := f.subdirFor(sidecarPath); err == nil {
		cache.RemoveNewerIn(sub, name, source)
	}
}

func (f *lockedFolder) statSize(sidecarPath string) int64 {
	if f == nil {
		return SidecarSize(sidecarPath)
	}
	sub, name, err := f.subdirFor(sidecarPath)
	if err != nil {
		return 0
	}
	info, err := sub.Stat(name)
	if err != nil {
		return 0
	}
	return info.Size()
}

func (f *lockedFolder) readSyncSnapshot(ctx context.Context, pbPath string) (*completeness.Snapshot, error) {
	if f == nil {
		return completeness.ReadSyncSnapshot(ctx, pbPath)
	}
	if filepath.Ext(pbPath) == ".pb" {
		if sub, name, err := f.subdirFor(pbPath); err == nil {
			return completeness.ReadLegacySnapshotIn(ctx, sub, name)
		}
	}
	if below, ok := f.below(pbPath); ok {
		pbPath = below
	}
	return completeness.ReadSyncSnapshot(ctx, pbPath)
}

func (f *lockedFolder) replaceVerified(sidecarPath string, traj *daemon.Trajectory, verifiedAt time.Time) (bool, error) {
	if f == nil {
		return cache.ReplaceVerified(sidecarPath, traj, verifiedAt)
	}
	sub, name, err := f.subdirFor(sidecarPath)
	if err != nil {
		return false, err
	}
	if traj != nil && traj.SourcePath != "" {
		if below, ok := f.below(traj.SourcePath); ok {
			pinned := *traj
			pinned.SourcePath = below
			traj = &pinned
		}
	}
	return cache.ReplaceVerifiedIn(sub, name, traj, verifiedAt)
}

type captureSource struct {
	pbPath   string
	dirInfo  os.FileInfo
	fileInfo os.FileInfo
}

func (f *lockedFolder) statSource(pbPath string) (dirInfo, fileInfo os.FileInfo, err error) {
	if pbPath == "" {
		return nil, nil, nil
	}
	if f == nil {
		dirInfo, err = storepath.Identity(filepath.Dir(pbPath))
		if err != nil {
			return nil, nil, err
		}
		fileInfo, err = storepath.Identity(pbPath)
		if err != nil {
			return nil, nil, err
		}
		return dirInfo, fileInfo, nil
	}
	sub, name, err := f.subdirFor(pbPath)
	if err != nil {
		return nil, nil, err
	}
	dirInfo, err = storepath.Pin(sub.Stat("."))
	if err != nil {
		return nil, nil, err
	}
	fileInfo, err = storepath.Pin(sub.Stat(name))
	if err != nil {
		return nil, nil, err
	}
	return dirInfo, fileInfo, nil
}

func verifyCapturedSource(src captureSource, statDir, statFile func() (os.FileInfo, error)) error {
	if src.dirInfo != nil {
		dirInfo, err := statDir()
		if err != nil || !os.SameFile(src.dirInfo, dirInfo) {
			return session.Unverified(completeness.Incomplete, "persisted source changed during fetch")
		}
	}
	if src.fileInfo != nil && src.pbPath != "" {
		fileInfo, err := statFile()
		if err != nil || !os.SameFile(src.fileInfo, fileInfo) {
			return session.Unverified(completeness.Incomplete, "persisted source changed during fetch")
		}
	}
	return nil
}

func (f *lockedFolder) capture(sidecarPath string, traj *daemon.Trajectory, id, reason string, stamp time.Time, src captureSource) (bool, error) {
	if beforeCaptureSidecarHook != nil {
		beforeCaptureSidecarHook(sidecarPath)
	}
	if f == nil {
		if err := verifyCapturedSource(
			src,
			func() (os.FileInfo, error) { return os.Stat(filepath.Dir(sidecarPath)) },
			func() (os.FileInfo, error) { return os.Stat(src.pbPath) },
		); err != nil {
			return false, err
		}
		return cache.Capture(sidecarPath, traj, id, reason, stamp)
	}
	sub, name, err := f.subdirFor(sidecarPath)
	if err != nil {
		return false, err
	}
	if err := verifyCapturedSource(
		src,
		func() (os.FileInfo, error) { return sub.Stat(".") },
		func() (os.FileInfo, error) { return sub.Stat(filepath.Base(src.pbPath)) },
	); err != nil {
		return false, err
	}
	if traj != nil && src.pbPath != "" {
		pinned := *traj
		if below, ok := f.below(src.pbPath); ok {
			pinned.SourcePath = below
		} else {
			pinned.SourcePath = src.pbPath
		}
		traj = &pinned
	}
	return cache.CaptureIn(sub, name, traj, id, reason, stamp)
}

// tempNameRoom is the longest name the cache gives the temporary file that it makes
// beside a sidecar and renames into place: ".trajectory-", a number of up to 10 digits
// and ".json.tmp".
const tempNameRoom = len(".trajectory-4294967295.json.tmp")

// insideFolder returns dir below the locked store (free of links) for dir and the
// files that are to be read or stamped in it, or false when that path or any of those
// files (including temporary files) cannot be opened below the locked store. It never
// falls back to dir's typed spelling, because the parent-link pass walks the whole
// folder after a single check and could otherwise reach another store if a link moved
// mid-pass (agy-reader#49zp, agy-reader#2js5). When f is nil (no store lock is held),
// dir itself is returned.
func (f *lockedFolder) insideFolder(dir string, files []string) (string, bool) {
	if f == nil {
		return dir, true
	}
	if f.path == "" {
		return "", false
	}
	rel, err := filepath.Rel(f.root, dir)
	if err != nil {
		return "", false
	}
	below := filepath.Join(f.path, rel)
	if _, err := os.Lstat(filepath.Join(below, strings.Repeat("x", tempNameRoom))); errors.Is(err, syscall.ENAMETOOLONG) {
		return "", false
	}
	for _, file := range files {
		if _, ok := f.below(file); !ok {
			return "", false
		}
	}
	return below, true
}

// below returns path below the locked store without links, and false when there is
// none to use or the file (with temporary-file room) hits ENAMETOOLONG there.
func (f *lockedFolder) below(path string) (string, bool) {
	if f == nil || f.path == "" {
		return "", false
	}
	rel, err := filepath.Rel(f.root, path)
	if err != nil {
		return "", false
	}
	below := filepath.Join(f.path, rel)
	// The system refuses a path of any length over its limit, whether or not it exists.
	// The longest name made beside the file has to fit too.
	name := filepath.Base(below)
	if len(name) < tempNameRoom {
		name += strings.Repeat("x", tempNameRoom-len(name))
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(below), name)); errors.Is(err, syscall.ENAMETOOLONG) {
		return "", false
	}
	return below, true
}

// recordRoot publishes root as the path polled under the lock that w holds.
func (w *Watcher) recordRoot(root string) {
	if w.watchRootRecord != nil {
		_ = w.watchRootRecord.Close()
	}
	var err error
	w.watchRootRecord, err = watchlock.RecordRoot(w.watchLock, root)
	if err != nil {
		w.Logger.Printf("watch: cannot record lock ownership for doctor: %v", err)
	}
	w.recordedRoot = root
}

// giveLock returns the lock that w holds, which w then no longer has.
func (w *Watcher) giveLock() *os.File {
	lock := w.watchLock
	if w.watchRootRecord != nil {
		_ = w.watchRootRecord.Close()
	}
	w.watchLock, w.lockedStore, w.watchRootRecord, w.recordedRoot = nil, nil, nil, ""
	w.takenOver = false
	return lock
}

// takeOver prepares w to sync the store that it opens under the lock of holder,
// which keeps the lock for when its own path opens the store again. Nothing from
// an earlier turn is kept: the daemon and the sidecars can have changed since. Only a
// root that had a lock of its own keeps its daemon, as when it gets the next lock. It
// returns false if the watch was told to stop meanwhile.
func (w *Watcher) takeOver(holder *Watcher, verifier verifierConfig) bool {
	if holder.recordedRoot != w.Root {
		holder.recordRoot(w.Root)
	}
	if w.takenOver {
		return true
	}
	if w.lockedOnce {
		w.takenOver = true
		w.Verification = vcache.New(w.Root)
		w.Logger.Printf("watch: no other root opens this store now; syncing it here")
		return true
	}
	*w = Watcher{
		Ctx:             w.Ctx,
		Root:            w.Root,
		given:           w.given,
		late:            w.late,
		repeat:          w.repeat,
		takenOver:       true,
		UrlPinned:       w.UrlPinned,
		Logger:          w.Logger,
		Interval:        w.Interval,
		IdleTimeout:     w.IdleTimeout,
		watchLock:       w.watchLock,
		lockedStore:     w.lockedStore,
		originStore:     w.originStore,
		watchRootRecord: w.watchRootRecord,
		recordedRoot:    w.recordedRoot,
	}
	if !w.connect(verifier) {
		return false
	}
	w.Verification = vcache.New(w.Root)
	w.Logger.Printf("watch: no other root opens this store now; syncing it here")
	return true
}

// syncedHere reports whether this process syncs, or waits for, the store that root
// opens under another of its names: one that has its lock and opens it now, or one
// of taken.
func syncedHere(root string, watchers []*Watcher, taken []os.FileInfo) bool {
	store, err := os.Stat(root)
	if err != nil {
		return false
	}
	for _, w := range watchers {
		if w.watchLock == nil || w.repeat {
			continue
		}
		if !os.SameFile(store, w.lockedStore) {
			continue
		}
		if polled, err := os.Stat(w.Root); err == nil && os.SameFile(store, polled) {
			return true
		}
	}
	return slices.ContainsFunc(taken, func(other os.FileInfo) bool { return os.SameFile(store, other) })
}

// lockHolder returns the watcher of this process that holds the lock of the store
// that root opens, or nil. Two stores can share a lock file through a link, and
// then only one is synced, so the store has to be the one that was locked. A
// repeat is named for either: it must not keep the lock from another root.
func lockHolder(watchers []*Watcher, root string) *Watcher {
	file, err := os.Stat(filepath.Join(root, watchLockName))
	if err != nil {
		return nil
	}
	store, err := os.Stat(root)
	if err != nil {
		return nil
	}
	for _, w := range watchers {
		if w.watchLock == nil {
			continue
		}
		held, err := w.watchLock.Stat()
		if err != nil || !os.SameFile(file, held) {
			continue
		}
		if w.repeat || w.lockedStore != nil && os.SameFile(store, w.lockedStore) {
			return w
		}
	}
	return nil
}

// A read-only store can still have a live daemon. Only the idle timeout
// needs to probe it; syncing must wait until this watcher owns the lock.
func (w *Watcher) idleWhileLockUnwritable() bool {
	if w.IdleTimeout <= 0 {
		return false
	}
	ctx := w.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	conn := discovery.Connection{BaseURL: w.BaseURL}
	if !w.UrlPinned {
		var err error
		conn, err = w.discover(ctx)
		if err != nil {
			if ctx.Err() != nil || w.undecided {
				return false
			}
			return w.UpdateIdle(true)
		}
	}
	client := session.NewDaemonClient(w.Root, conn)
	err := daemon.ReachesDaemon(ctx, client)
	if ctx.Err() != nil {
		return false
	}
	return w.UpdateIdle(err != nil)
}

// idleWithoutLock counts a poll of a root that had a lock and cannot get the one of
// the store that it leads to now. The root is idle only when a poll of that store
// surely were: the store can be listed, and no daemon answers that could serve it.
func (w *Watcher) idleWithoutLock() bool {
	if w.IdleTimeout <= 0 {
		return false
	}
	answers := func(conn discovery.Connection) bool {
		client := session.NewDaemonClient(w.Root, conn)
		// Through a proxy only a request with the credential could tell.
		return conn.BaseURL != "" && (daemon.ClientProxied(client) || daemon.ReachesDaemon(w.Ctx, client) == nil)
	}
	_, err := discovery.ListConversationFiles(w.Root)
	idle := discovery.ListProblem(err) == nil && w.verifier == nil && !answers(discovery.Connection{BaseURL: w.BaseURL})
	if idle && !w.UrlPinned {
		idle = !slices.ContainsFunc(discoverRecoveryConnections(w.Ctx, w.Root), answers)
	}
	return w.Ctx.Err() == nil && w.UpdateIdle(idle)
}

func RediscoverDaemonConnection(root, current string, logger *log.Logger) (discovery.Connection, bool) {
	return RediscoverDaemonConnectionContext(context.Background(), root, current, logger)
}

func RediscoverDaemonConnectionContext(ctx context.Context, root, current string, logger *log.Logger) (discovery.Connection, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	next, err := discoverDaemonConnection(ctx, root)
	return judgeRediscovery(ctx, next, err, current, logger)
}

// discover looks for the daemon of w's root without letting a slow or silent T3 Code
// port hold up every poll, and records whether that port is still undecided.
func (w *Watcher) discover(ctx context.Context) (discovery.Connection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	conn, err := w.lookup.Discover(ctx, w.Root)
	w.undecided = errors.Is(err, discovery.ErrACPUndecided)
	return conn, err
}

// rediscover is RediscoverDaemonConnectionContext through discover.
func (w *Watcher) rediscover(ctx context.Context, current string) (discovery.Connection, bool) {
	next, err := w.discover(ctx)
	return judgeRediscovery(ctx, next, err, current, w.Logger)
}

func judgeRediscovery(ctx context.Context, next discovery.Connection, err error, current string, logger *log.Logger) (discovery.Connection, bool) {
	if ctx.Err() != nil {
		return discovery.Connection{}, false
	}
	if errors.Is(err, discovery.ErrUnverifiedACPDaemon) {
		logger.Printf("watch: %v", err)
		// Discard the previous endpoint before this tick can use it again.
		return discovery.Connection{}, current != ""
	}
	if err != nil {
		return discovery.Connection{}, false
	}
	if next.BaseURL == current {
		return next, false
	}
	if current == "" {
		logger.Printf("watch: agy daemon discovered at %s", next.BaseURL)
	} else {
		logger.Printf("watch: agy daemon moved %s -> %s", current, next.BaseURL)
	}
	return next, true
}

func WatchTick(
	ctx context.Context,
	client *daemon.Client,
	root string,
	logger *log.Logger,
	consecutiveFailures *int,
) (synced, skipped, upToDate, failed int, authBlocked bool) {
	return WatchTickPolicy(ctx, client, root, logger, consecutiveFailures, strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_URL")) != "", nil)
}

func WatchTickPolicy(ctx context.Context, client *daemon.Client, root string, logger *log.Logger, consecutiveFailures *int, pinned bool, held RefusalMemo) (synced, skipped, upToDate, failed int, authBlocked bool) {
	return WatchTickCachedPolicy(ctx, client, root, logger, consecutiveFailures, pinned, held, nil)
}

func WatchTickCachedPolicy(ctx context.Context, client *daemon.Client, root string, logger *log.Logger, consecutiveFailures *int, pinned bool, held RefusalMemo, verified *vcache.Cache) (synced, skipped, upToDate, failed int, authBlocked bool) {
	return watchTickCachedPolicy(ctx, client, root, logger, consecutiveFailures, pinned, held, verified, nil, false, nil, nil, nil, nil, nil, nil)
}

// watchTickCachedPolicy runs one poll of root. priorAuthBlocked says the
// daemon rejected this client's credential on an earlier poll; the returned
// authBlocked is the state after this poll.
//
// A 401 or 403 on one conversation does not end the poll: the other pending
// conversations are still fetched, and the refusals are judged once the poll is
// done, so a refused conversation cannot hide one the daemon serves. A refusal
// in a poll where the daemon served another conversation with the same
// endpoint and credential is specific to its conversation: it sets no
// rejection, and forbidden remembers the conversation as forbidden-only. Later
// refusals of a forbidden-only conversation count as daemon contact, as any
// direct 403 did before rejections counted, until the conversation is served,
// the endpoint or credential changes, or it is no longer listed. A refusal
// after the daemon returned that fetch's own trajectory
// (daemon.ErrCredentialAccepted) also shows the credential works.
//
// Any other refusal rejects the credential: the poll counts toward the idle
// timeout, and the rejection stays in force until a fetch, or a listing this
// poll already sends to a directly reachable daemon, succeeds with the
// credential. Through a forward proxy only a fetch that returns a conversation
// clears it or resets the failure streak: the listing may answer without
// checking the credential (agy-reader#qv0r). A poll that only shows
// something is listening (a direct TCP dial, a non-2xx answer) neither clears
// it nor resets the failure streak, so a watcher every daemon rejects reaches
// its idle timeout. Unblocked polls without a fetch keep the plain dial and send
// no credential. authRefused, when not nil, is set when any fetch in this poll
// got a 401 or 403, blocking or not.
//
// While the credential stays rejected (priorAuthBlocked), a conversation whose
// last check found it stale, and whose source and sidecar have not changed
// since, is first sent only the fetch's opening LoadTrajectory request. A 401
// or 403 there is that conversation's refusal, judged exactly as a refused
// fetch, without reading its database: before, every such poll read each
// unsynced database twice, which cost about 1.7 cores on a store of 490
// (agy-reader#mcfe). Any other answer goes on to the full check and fetch, so
// every conversation is still tried every poll.
//
// A check that finishes after its deadline is decided on its real result: a
// current conversation is not fetched (agy-reader#3xjr). It is remembered in
// slow as slow-current. Main fetched it every poll, which also showed that the
// daemon answered and whether it accepted the credential, and synced it. So in
// a poll that nothing synced and that would otherwise count toward the idle
// timeout, for any reason, main's fetch of each slow-current conversation is
// sent, one at a time, until the poll no longer would. The sidecar is not
// rewritten. Its reply is credited as main credited that fetch, and a fetch
// that succeeded, from whichever daemon, is counted in confirmed, which keeps
// the poll out of the idle streak as main's sync did (agy-reader#grsx, option
// 2). This does not restore the timing before grsx (efa7bf8) in every case:
// when the daemon stops partway through a poll after a slow-current
// conversation's turn, watch can exit one poll earlier (agy-reader#n9g8, a
// known limit in docs/watch-mode.md). A confirmation fetch whose answer quotes
// a refused connection gets the main loop's listing check after the pass, so a
// listing that answers shows the credential works, as before grsx
// (agy-reader#y1s1).
//
// locked is the store that root has to lead to while the poll runs. The poll stops
// when it no longer does, which says nothing about the daemon, and writes only to that
// store (agy-reader#1hvz).
func watchTickCachedPolicy(ctx context.Context, client *daemon.Client, root string, logger *log.Logger, consecutiveFailures *int, pinned bool, held RefusalMemo, verified *vcache.Cache, verifier *copyVerifier, priorAuthBlocked bool, authRefused *bool, forbidden forbiddenOnly, slow slowCurrent, daemons *daemonSightings, confirmed *int, locked *lockedFolder) (synced, skipped, upToDate, failed int, authBlocked bool) {
	defer locked.close()
	authBlocked = priorAuthBlocked
	confirmedSlow := 0
	// standaloneConfirmed counts confirmations served by a standalone session
	// after the shared server failed. Like verifiedSlow they keep the poll out
	// of the idle streak without proving the shared credential, so they do not
	// end the confirmation pass or suppress a deferred listing probe
	// (agy-reader#5r11).
	standaloneConfirmed := 0
	// verifiedSlow counts confirmations by the isolated verifier. Like
	// confirmedSlow they keep the poll out of the idle streak, but they are no
	// evidence about the live daemon, so they do not end the confirmation pass
	// (agy-reader#80c6).
	verifiedSlow := 0
	defer func() {
		if confirmed != nil {
			*confirmed = confirmedSlow + standaloneConfirmed + verifiedSlow
		}
	}()
	if ctx.Err() != nil {
		return
	}
	sessions, err := discovery.ListConversationFiles(root)
	// An unreadable entry that cannot be the source of any conversation (an old
	// .pb beside a readable .db of the same id) is not worth a line every poll.
	// Every other one is logged each poll, and the readable sessions below are
	// synced as usual.
	err = discovery.ListProblem(err)
	if err != nil {
		logger.Printf("watch: discovery error: %v", err)
	}
	if err != nil && len(sessions) == 0 {
		// The store cannot be read, so this poll learned nothing about the
		// daemon. An earlier failure streak is cleared the way an empty listing
		// clears it: an unreadable store keeps the watcher running (it may
		// become readable) and never makes it exit sooner than before.
		*consecutiveFailures = 0
		return
	}
	// stopped ends a poll whose root no longer leads to the locked store. What it
	// learned does not count toward the idle timeout, as for an unreadable store.
	stopped := func() bool {
		if locked.open() {
			return false
		}
		logger.Printf("watch: %s stopped leading to the locked store; ending this poll", root)
		*consecutiveFailures = 0
		return true
	}
	defer func() {
		if synced == 0 || !locked.open() {
			return
		}
		var (
			sub    *os.Root
			subErr error
		)
		if locked != nil {
			sub, subErr = locked.openSubdir("conversations")
		}
		if beforeParentLinkResolveHook != nil {
			beforeParentLinkResolveHook()
		}
		// A link added to a sidecar this watcher wrote leaves it this
		// watcher's own (agy-reader#hvee). One anything else wrote does not
		// become so by being stamped. The parent-link pass runs through the
		// locked store's pinned conversations handle, and only when its
		// link-free path (and sidecars) fits the system limit; if too long,
		// skip the pass rather than walking links that could move mid-pass
		// (agy-reader#2js5, agy-reader#49zp, agy-reader#sb88).
		folder := filepath.Join(root, "conversations")
		var files []string
		for _, s := range sessions {
			if filepath.Dir(s.SidecarPath) == folder {
				files = append(files, s.SidecarPath)
			}
		}
		dir, ok := locked.insideFolder(folder, files)
		if !ok {
			logger.Printf("watch: skipping parent-link resolution: locked store path for %s is too long", folder)
			return
		}
		if locked != nil && subErr != nil {
			logger.Printf("watch: parent-link resolution failed: %v", subErr)
			return
		}
		own := map[string]discovery.Session{}
		for _, s := range sessions {
			if verified.OwnsSidecar(s) && filepath.Dir(s.SidecarPath) == folder {
				own[filepath.Clean(filepath.Join(dir, filepath.Base(s.SidecarPath)))] = s
			}
		}
		var (
			report subagent.BackfillReport
			err    error
		)
		if sub != nil {
			report, err = ReconcileParentLinksIn(sub, dir, logger.Writer())
		} else {
			report, err = ReconcileParentLinks(dir, logger.Writer())
		}
		for _, path := range report.StampedPaths {
			if s, ok := own[filepath.Clean(path)]; ok {
				verified.RecordWrite(s)
			}
		}
		if err != nil {
			logger.Printf("watch: parent-link resolution failed: %v", err)
		} else if report.Stamped > 0 {
			logger.Printf("watch: stamped %d parent link(s)", report.Stamped)
		}
	}()

	tickHadSuccess := false
	tickContactedDaemon := false
	// tickAuthenticated: a fetch in this poll got a reply the daemon gives
	// only to an accepted credential.
	tickAuthenticated := false
	triedVerifier := false
	var answerProbe *error
	held.Prune(sessions)
	verified.Prune(sessions)
	if verifier != nil {
		verifier.order(sessions)
	}
	forbidden.prune(sessions, client)
	slow.prune(sessions)
	// pending holds this poll's refusals until the poll shows whether the
	// daemon served another conversation with the same endpoint and credential.
	var pending []pendingRefusal
	served := map[authRefusal]bool{}
	settle := func() (rejected error) {
		for _, p := range pending {
			switch {
			case served[p.key]:
				forbidden.mark(p.path, p.key)
				logger.Printf("watch: skip %s (%v); the daemon serves other conversations with this credential, so it refuses only this one", p.id, p.err)
			case tickAuthenticated:
				logger.Printf("watch: skip %s (%v); the daemon accepted the credential in this poll", p.id, p.err)
			case rejected == nil:
				rejected = p.err
			}
		}
		pending = nil
		return rejected
	}
	// logRejected reports a rejected credential. A poll that synced a
	// conversation elsewhere was not blocked, so it says so instead.
	logRejected := func(rejected error) {
		if synced > 0 {
			logger.Printf("watch: authentication failed; %d other conversation(s) synced this poll, retrying discovery next tick (%v)", synced, rejected)
			return
		}
		logger.Printf("watch: authentication failed; sync blocked, retrying discovery next tick (%v)", rejected)
	}
	// recoveryConnections finds the other daemons a fetch may try, and records
	// them so that a new one ends an early copy's longer wait.
	discovered := false
	recoveryConnections := func(ctx context.Context, root string) []discovery.Connection {
		discovered = true
		conns := discoverRecoveryConnections(ctx, root)
		daemons.note(conns)
		return conns
	}
	// staleCopyMayPass reports whether an early copy tried a while ago is worth
	// asking for again before its longer delay ends: the last poll could not
	// reach the daemon, so another may answer at its address now, or a daemon
	// has appeared that was not there at the last try. It looks for one at most
	// once per poll.
	daemonWasDown := *consecutiveFailures > 0 && !priorAuthBlocked
	staleCopyMayPass := func(h HeldRefusal) bool {
		if !h.StaleCopyLogged {
			return false
		}
		if daemonWasDown {
			return true
		}
		if pinned || daemons == nil {
			return false
		}
		if !discovered {
			recoveryConnections(ctx, root)
		}
		return daemons.newSince(h.TriedAt)
	}
	poll := verified.BeginPoll()
	// Checks that label early transcript copies share one budget per poll, so
	// many large conversations behind a slow daemon delay the rest of the poll
	// by at most this much (agy-reader#mez7).
	earlyCopies := session.NewEarlyCopyBudget(earlyCopyPollBudget)
	// Deferred contact probes share one poll-wide budget so stalled checks
	// cannot stack earlyCopyCheckTimeout per conversation before reaches() runs
	// (agy-reader#w0c5). Probes needed to resolve credential doubt or a refusal
	// keep their own deadline so one stalled probe cannot starve a prompt
	// conversation's evidence (agy-reader#w49d).
	skippedProbeBudget := session.NewEarlyCopyBudget(earlyCopyPollBudget)
	refusedUnread := 0
	heldReader := heldSourceDigest
	liveReader := liveSourceDigest
	if poll != nil {
		heldReader = poll.ReadSourceDigest
		liveReader = poll.LiveSourceDigest
	}
	// credentialDoubted reports whether the poll still has an unproven
	// authentication refusal or carried rejection.
	credentialDoubted := func() bool {
		if tickAuthenticated {
			return false
		}
		if authBlocked {
			return true
		}
		for _, p := range pending {
			if !served[p.key] {
				return true
			}
		}
		return false
	}
	type skippedEarlyCopy struct {
		s       discovery.Session
		id      string
		client  daemon.Client
		key     authRefusal
		proxied bool
		totals  daemon.TranscriptTotalsError
	}
	var skippedEarlyCopies []skippedEarlyCopy
	hasUnservedPendingFor := func(key authRefusal) bool {
		for _, p := range pending {
			if p.key == key && !served[p.key] {
				return true
			}
		}
		return false
	}
	// probeSkippedEarlyCopies replays raw transcript checks that
	// SkipEarlyCopyCheck suppressed if the poll now needs their evidence for
	// credential doubt, an unserved refusal on the same key, a forbidden-only
	// conversation, or daemon contact (for instance when proxied). Probes needed
	// for credential checks run concurrently so multiple stalled probes cannot
	// stack five-second deadlines serially (agy-reader#r8mh), while contact-only
	// probes keep the shared poll budget (agy-reader#w0c5).
	probeSkippedEarlyCopies := func() {
		if ctx.Err() != nil || len(skippedEarlyCopies) == 0 {
			return
		}
		recordProbeOutcome := func(entry skippedEarlyCopy, carried bool, probeErr error) bool {
			if carried {
				tickContactedDaemon = true
				tickAuthenticated = true
				served[entry.key] = true
				forbidden.release(entry.s.PBPath)
				return true
			}
			if !errors.Is(probeErr, daemon.ErrAuthentication) && FetchContactedDaemon(probeErr, entry.proxied) {
				tickContactedDaemon = true
			}
			return false
		}
		var (
			needCred  []skippedEarlyCopy
			contact   []skippedEarlyCopy
			remaining []skippedEarlyCopy
		)
		for _, entry := range skippedEarlyCopies {
			if credentialDoubted() || hasUnservedPendingFor(entry.key) || forbidden.has(entry.s.PBPath, entry.key) {
				needCred = append(needCred, entry)
			} else {
				contact = append(contact, entry)
			}
		}
		if len(needCred) > 0 {
			type probeResult struct {
				idx     int
				carried bool
				err     error
			}
			results := make(chan probeResult, len(needCred))
			cancels := make([]context.CancelFunc, len(needCred))
			done := make([]bool, len(needCred))
			cancelledByUs := make([]bool, len(needCred))
			var wg sync.WaitGroup
			for i, entry := range needCred {
				probeCtx, cancel := context.WithCancel(ctx)
				cancels[i] = cancel
				wg.Add(1)
				go func(idx int, e skippedEarlyCopy, pctx context.Context) {
					defer wg.Done()
					carried, probeErr := session.ProbeEarlierTranscript(pctx, &e.client, e.id, e.totals)
					results <- probeResult{idx: idx, carried: carried, err: probeErr}
				}(i, entry, probeCtx)
			}
			for range needCred {
				res := <-results
				done[res.idx] = true
				cancels[res.idx]()
				if ctx.Err() != nil {
					continue
				}
				entry := needCred[res.idx]
				if recordProbeOutcome(entry, res.carried, res.err) {
					for j, other := range needCred {
						if !done[j] && !cancelledByUs[j] && tickContactedDaemon &&
							!credentialDoubted() && !hasUnservedPendingFor(other.key) && !forbidden.has(other.s.PBPath, other.key) {
							cancelledByUs[j] = true
							cancels[j]()
						}
					}
				} else if cancelledByUs[res.idx] {
					remaining = append(remaining, entry)
				}
			}
			wg.Wait()
			if ctx.Err() != nil {
				return
			}
		}
		for _, entry := range contact {
			if ctx.Err() != nil {
				return
			}
			needCredential := credentialDoubted() || hasUnservedPendingFor(entry.key) || forbidden.has(entry.s.PBPath, entry.key)
			if !needCredential && tickContactedDaemon {
				remaining = append(remaining, entry)
				continue
			}
			probeCtx := ctx
			if !needCredential {
				probeCtx = session.WithEarlyCopyBudget(ctx, skippedProbeBudget)
			}
			carried, probeErr := session.ProbeEarlierTranscript(probeCtx, &entry.client, entry.id, entry.totals)
			if ctx.Err() != nil {
				return
			}
			if !recordProbeOutcome(entry, carried, probeErr) && !needCredential {
				var ce *session.CompletenessError
				if errors.As(probeErr, &ce) && ce.BeforeRPC {
					remaining = append(remaining, entry)
				}
			}
		}
		skippedEarlyCopies = remaining
	}
	// confirmSlow sends main's fetch of each slow-current conversation in
	// candidates while needed reports that the poll would still count toward
	// the idle timeout, and credits each reply as main's loop credited it.
	confirmSlow := func(candidates []discovery.Session, needed func() bool) {
		// quotedRefusal: an answer in this pass quoted a refused
		// connection. The main loop's listing check for it is sent after
		// the pass, if the poll still needs it, so its success does not end
		// the pass before a later conversation is served (agy-reader#y1s1,
		// rv-31q1.1).
		quotedRefusal := false
		// pendingCopy holds the local snapshot taken when a candidate hit a
		// content mismatch. Starting the helper is deferred past later
		// candidates' live requests so its startup never misses a live reply
		// (agy-reader#40ns), while taking the snapshot inline keeps a mid-poll
		// archive move from losing the conversation (agy-reader#9m0n).
		var pendingCopy *preparedCopy
		defer func() {
			defer pendingCopy.close()
			if quotedRefusal && ctx.Err() == nil && needed() && credentialDoubted() {
				if answerProbe == nil {
					probeErr := daemon.RPCResponds(ctx, client)
					answerProbe = &probeErr
				}
				if *answerProbe == nil {
					// The listing answered with the credential: the daemon
					// accepts it. A failed listing changes nothing; the answer
					// still counted as contact, as on b7a1069.
					tickAuthenticated = true
				}
			}
			if pendingCopy != nil && ctx.Err() == nil && standaloneConfirmed == 0 && needed() {
				if _, recoveryErr := pendingCopy.verify(ctx, verifier.config); recoveryErr != nil {
					logger.Printf("watch: isolated verification for current %s failed: %v", pendingCopy.source.CascadeID, recoveryErr)
					return
				}
				verifiedSlow++
				logger.Printf("watch: %s is current; the isolated agy verified it (not rewritten)", pendingCopy.source.CascadeID)
			}
		}()
		for _, s := range candidates {
			if ctx.Err() != nil || !needed() {
				return
			}
			if !slow.has(s) || held.holdsWith(s, client.BaseURL, heldReader, liveReader) {
				continue
			}
			key := refusalKey(client)
			proxied := daemon.ClientProxied(client)
			// The same call main made for this conversation, whose check it
			// treated as stale. Nothing is written: the transcript is current.
			_, _, own, err := session.FetchCandidatesContext(ctx, client, root, s, pinned, recoveryConnections)
			// Credited as main credits that fetch: its own answer for key, and
			// a standalone session that served it after a content mismatch
			// for that session's endpoint and credential (agy-reader#zqm3).
			servedClient := daemon.Served(own)
			if moved := refusalKey(client); err == nil && moved != key {
				tickContactedDaemon = true
				tickAuthenticated = true
				served[moved] = true
				servedClient = true
			}
			if daemon.Served(own) {
				tickContactedDaemon = true
				tickAuthenticated = true
				served[key] = true
				forbidden.release(s.PBPath)
			}
			authErr := errors.Is(err, daemon.ErrAuthentication)
			// A refused connection is no contact, as on the ordinary path,
			// so a stopped daemon keeps its failure streak (agy-reader#8fdn).
			// An answer that only quotes a refusal still came from the
			// daemon and keeps counting as contact, as on b7a1069.
			quoted := IsConnRefused(err, proxied) && AnswerQuotesRefusal(err, proxied)
			refused := IsConnRefused(err, proxied) && !quoted
			if !authErr && !refused && FetchContactedDaemon(own, proxied) {
				tickContactedDaemon = true
			}
			if quoted {
				quotedRefusal = true
			}
			switch {
			case err == nil:
				// Main synced it here, whichever daemon served it
				// (agy-reader#4616). A standalone fallback after a shared
				// server failure leaves client pointing at the shared server
				// and carries no evidence about its credential, so it keeps
				// the poll out of the idle streak without ending the
				// confirmation pass or suppressing a deferred listing probe
				// (agy-reader#5r11).
				if servedClient {
					confirmedSlow++
				} else {
					standaloneConfirmed++
				}
				logger.Printf("watch: %s is current; the daemon served it (not rewritten)", s.CascadeID)
			case authErr:
				if authRefused != nil {
					*authRefused = true
				}
				switch {
				case daemon.Served(own) && own != nil:
					// It returned the trajectory with this credential,
					// credited above.
				case forbidden.has(s.PBPath, key):
					if FetchContactedDaemon(err, proxied) {
						tickContactedDaemon = true
					}
				default:
					pending = append(pending, pendingRefusal{path: s.PBPath, id: s.CascadeID, key: key, err: err})
				}
			case verifier != nil && verifier.confirms && !triedVerifier && canVerifyCopy(s, err) && ctx.Err() == nil:
				// A content mismatch goes to the isolated verifier as on
				// the ordinary path, at most once per poll (agy-reader#dxp3),
				// and only when an idle timeout can end the watch
				// (agy-reader#f31e). Nothing is written and the launch order
				// is left alone.
				triedVerifier = true
				prepared, prepErr := prepareCopy(ctx, verifier.config, s)
				if prepErr != nil {
					logger.Printf("watch: isolated verification for current %s failed: %v", s.CascadeID, prepErr)
					break
				}
				pendingCopy = prepared
			default:
				logger.Printf("watch: credential check with current %s failed: %v", s.CascadeID, err)
			}
		}
	}
	// credit records an answer's evidence for the endpoint and credential
	// that gave it, before any branch below can postpone the conversation
	// (agy-reader#18d3). Only the answer of the endpoint and credential
	// that was asked releases a forbidden-only conversation
	// (agy-reader#x9w6r).
	credit := func(outcome error, identity authRefusal, pbPath string) {
		if daemon.Served(outcome) {
			tickContactedDaemon = true
			tickAuthenticated = true
			served[identity] = true
			forbidden.release(pbPath)
		}
	}
	recordAuthRefusal := func(s discovery.Session, key authRefusal, proxied, accepted bool, err error) {
		if authRefused != nil {
			*authRefused = true
		}
		switch {
		case accepted:
			logger.Printf("watch: skip %s (%v); the daemon returned its trajectory with this credential", s.CascadeID, err)
		case forbidden.has(s.PBPath, key):
			// The daemon refused it before while serving another
			// conversation with this endpoint and credential: it
			// still answers, as main counted a direct refusal.
			if FetchContactedDaemon(err, proxied) {
				tickContactedDaemon = true
			}
			logger.Printf("watch: skip %s (%v); refused for this conversation only", s.CascadeID, err)
		default:
			pending = append(pending, pendingRefusal{path: s.PBPath, id: s.CascadeID, key: key, err: err})
		}
	}
	recordSkip := func(s discovery.Session, endpoint string, err error, previousMismatch HeldRefusal, verifierFailed, captureFailed bool) {
		var refusal *session.CompletenessError
		if digest, ok := HoldableRefusal(err); ok && held != nil && ctx.Err() == nil {
			held.Hold(s, endpoint, digest)
			if digest == "" && filepath.Ext(s.PBPath) == ".db" && !completeness.IsUnsupported(err) && poll.PrivateDecoded(s.PBPath) {
				h := held[s.PBPath]
				h.LiveOpenFailed = true
				held[s.PBPath] = h
			}
			logger.Printf("watch: skip %s (%v); not retrying until its source or the daemon endpoint changes", s.CascadeID, err)
		} else if verifierFailed && held != nil && ctx.Err() == nil {
			if staleDaemonCopy(err) || held.repeatsStaleCopy(s, endpoint, err) {
				if held.holdStaleCopy(s, endpoint, err, captureRetryDelay) {
					logger.Printf("watch: skip %s (%v); retrying isolated verification in %s without logging again until its source or daemon endpoint changes", s.CascadeID, err, captureRetryDelay)
				}
			} else {
				held.holdUntilRetry(s, endpoint, captureRetryDelay)
				logger.Printf("watch: skip %s (%v); retrying isolated verification in %s unless its inputs change", s.CascadeID, err, captureRetryDelay)
			}
		} else if (staleDaemonCopy(err) || held.repeatsStaleCopy(s, endpoint, err)) && held != nil && ctx.Err() == nil {
			if held.HoldStaleCopy(s, endpoint, err, previousMismatch, daemons.newSince(previousMismatch.TriedAt)) {
				logger.Printf("watch: skip %s (%v); retrying %s without logging again until its source or daemon endpoint changes", s.CascadeID, err, staleCopySchedule(err))
			}
		} else if errors.As(err, &refusal) && refusal.Result.State == completeness.Incomplete && held != nil && ctx.Err() == nil {
			delay := held.holdMismatch(s, endpoint, refusal.Result.Reason, previousMismatch)
			if delay == 0 {
				logger.Printf("watch: skip %s (%v); retrying next poll", s.CascadeID, err)
			} else {
				logger.Printf("watch: skip %s (%v); retrying in %s unless its source or daemon endpoint changes", s.CascadeID, err, delay)
			}
		} else if (captureFailed || errors.Is(err, daemon.ErrRecovery)) && held != nil && ctx.Err() == nil {
			held.holdUntilRetry(s, endpoint, captureRetryDelay)
			logger.Printf("watch: skip %s (%v); retrying capture in %s unless its inputs change", s.CascadeID, err, captureRetryDelay)
		} else {
			logger.Printf("watch: skip %s (%v)", s.CascadeID, err)
		}
		skipped++
	}
	writeVerified := func(s discovery.Session, traj *daemon.Trajectory, reason string) (abort bool) {
		if ctx.Err() != nil || stopped() {
			return true
		}
		ours := verified.OwnsSidecar(s)
		if beforeWriteSidecarHook != nil {
			beforeWriteSidecarHook(s.SidecarPath)
		}
		replaced, err := locked.replaceVerified(s.SidecarPath, traj, s.ModTime)
		if err != nil {
			logger.Printf("watch: write sidecar %s failed: %v", s.SidecarPath, err)
			failed++
			return false
		}
		tickHadSuccess = true
		// A sidecar that already held this content stays whoever's it was: a
		// manual sync may have written it during the fetch.
		if replaced || ours {
			verified.RecordWrite(s)
		}
		size := locked.statSize(s.SidecarPath)
		logger.Printf("synced %s (%d steps, %dKB) [%s]%s", s.CascadeID, len(traj.Steps), size/1024, reason, session.VerifiedNote(traj))
		synced++
		return false
	}
	type deferredVerify struct {
		prepared         *preparedCopy
		s                discovery.Session
		endpoint         string
		key              authRefusal
		proxied          bool
		client           daemon.Client
		answer           error
		err              error
		reason           string
		previousMismatch HeldRefusal
	}
	var pendingVerify *deferredVerify
	defer func() {
		if pendingVerify != nil {
			pendingVerify.prepared.close()
		}
	}()
	// finishDeferredVerify starts the isolated verifier from the snapshot
	// taken inline during the main loop. Running helper startup after the live
	// pass and probeSkippedEarlyCopies avoids missing a brief live serving
	// window (agy-reader#r4b9), while the inline snapshot preserves the source
	// across mid-poll moves.
	finishDeferredVerify := func() (abort bool) {
		if pendingVerify == nil {
			return false
		}
		dv := pendingVerify
		pendingVerify = nil
		defer dv.prepared.close()
		if ctx.Err() != nil || stopped() {
			return true
		}
		var (
			traj           *daemon.Trajectory
			err            = dv.err
			reason         = dv.reason
			verifierFailed bool
		)
		recovered, recoveryErr := dv.prepared.verify(ctx, verifier.config)
		if recoveryErr == nil {
			traj, err = recovered, nil
			reason = "verified via isolated agy"
		} else {
			verifierFailed = true
			logger.Printf("watch: isolated verification for %s failed: %v", dv.s.CascadeID, recoveryErr)
		}
		answer := dv.answer
		captureFailed := false
		var refusal *session.CompletenessError
		if errors.As(err, &refusal) && refusal.CaptureID != "" {
			err = captureRefusalLocked(ctx, &dv.client, dv.s, refusal, locked, logger)
			captureFailed = !errors.Is(err, refusal)
			if !daemon.Served(answer) {
				// The capture's own requests are evidence too.
				answer = err
				credit(answer, dv.key, dv.s.PBPath)
			}
		}
		authErr := errors.Is(err, daemon.ErrAuthentication)
		accepted := daemon.Served(answer) && answer != nil
		if !authErr && FetchContactedDaemon(answer, dv.proxied) {
			tickContactedDaemon = true
		}
		if err != nil {
			failed++
			if authErr {
				recordAuthRefusal(dv.s, dv.key, dv.proxied, accepted, err)
				return false
			}
			recordSkip(dv.s, dv.endpoint, err, dv.previousMismatch, verifierFailed, captureFailed)
			return false
		}
		return writeVerified(dv.s, traj, reason)
	}
	// reaches is the daemon check of a poll without daemon contact, sent at
	// most once per poll.
	reachChecked := false
	var reachErr error
	reaches := func() error {
		if !reachChecked {
			reachChecked = true
			reachErr = daemon.ReachesDaemon(ctx, client)
		}
		return reachErr
	}

	for i, s := range sessions {
		if ctx.Err() != nil || stopped() {
			return
		}
		early := false
		if held.holdsWith(s, client.BaseURL, heldReader, liveReader) {
			doubted := (priorAuthBlocked || len(pending) > 0) && !tickAuthenticated
			if !held.mismatchDue(s.PBPath) || !doubted && !staleCopyMayPass(held[s.PBPath]) {
				skipped++
				continue
			}
			early = true
		}
		var previousMismatch HeldRefusal
		takeMismatch := func() {
			previousMismatch = held.takeMismatch(s.PBPath)
			if early {
				// This try checks the credential, or a daemon that came
				// back. It repeats the current delay instead of moving on to
				// the next one.
				previousMismatch.MismatchAttempt--
			}
		}
		// preflight is the refusal of an unchanged stale conversation's
		// LoadTrajectory while the credential is rejected (agy-reader#mcfe).
		var preflight error
		if priorAuthBlocked && poll.KnownStale(s) {
			if err := client.LoadTrajectory(ctx, s.CascadeID); errors.Is(err, daemon.ErrAuthentication) {
				preflight = err
			}
		}
		endpoint := client.BaseURL
		// key and proxied name the endpoint and credential that make this
		// fetch's first request. A content mismatch can move client to a
		// standalone session before the fetch returns (*client = *next), so they
		// are taken here and not from client afterwards (agy-reader#zqm3).
		key := refusalKey(client)
		fetchClient := *client
		proxied := daemon.ClientProxied(client)
		var (
			traj              *daemon.Trajectory
			from              *daemon.Client
			own, err          error
			reason            string
			skippedEarlyCheck bool
		)
		if preflight != nil {
			takeMismatch()
			refusedUnread++
			from, own, err = client, preflight, preflight
		} else {
			var status vcache.CheckStatus
			status, reason = poll.Check(s, session.IsStaleWith)
			slow.observe(s, status, reason, poll.Slow(s.PBPath))
			switch status {
			case vcache.CheckDeferred:
				skipped++
				continue
			case vcache.CheckFresh:
				// The conversation can return to the state its sidecar holds,
				// for example when agy rewinds it.
				locked.removeNewer(s.SidecarPath, s.ModTime)
				upToDate++
				continue
			}
			// A deferred check above asked no daemon, so it keeps the streak.
			takeMismatch()
			fetchCtx := session.WithEarlyCopyBudget(ctx, earlyCopies)
			doubted := (priorAuthBlocked || len(pending) > 0) && !tickAuthenticated
			if held.reportedStaleCopy(s, endpoint) && !doubted {
				fetchCtx = session.SkipEarlyCopyCheck(fetchCtx)
				skippedEarlyCheck = true
			}
			traj, from, own, err = session.FetchCandidatesContext(fetchCtx, client, root, s, pinned, recoveryConnections)
			if stopped() {
				return
			}
		}
		// answer is what the endpoint and credential in key got for this
		// fetch, carrying its reply evidence (daemon.Served). A standalone
		// session that served the conversation after the shared server
		// failed it or returned a copy that did not match the source
		// (agy-reader#8d4y, #2wzn, #zqm3), an isolated agy that verifies a
		// copy, and a capture that fails to save locally after the daemon
		// served the trajectory (agy-reader#zf7k) do not change it.
		answer := own
		credit(answer, key, s.PBPath)
		var skippedErr *session.SkippedEarlyCopyError
		if skippedEarlyCheck && !daemon.Served(answer) && errors.As(own, &skippedErr) && skippedErr.CascadeID != "" {
			skippedEarlyCopies = append(skippedEarlyCopies, skippedEarlyCopy{
				s:       s,
				id:      skippedErr.CascadeID,
				client:  fetchClient,
				key:     key,
				proxied: proxied,
				totals:  skippedErr.Totals,
			})
		}
		// After a content mismatch a standalone session may have served the
		// conversation and become client. Its own success credits its own
		// endpoint and credential, as before, beside the first daemon's reply
		// above (agy-reader#zqm3).
		if moved := refusalKey(client); err == nil && moved != key {
			credit(nil, moved, s.PBPath)
		}
		if err == nil && from != client {
			reason += " via standalone session " + from.BaseURL
		}
		verifierFailed := false
		if verifier != nil && canVerifyCopy(s, err) && ctx.Err() == nil {
			if triedVerifier {
				// This source is still eligible for the next poll. It has
				// not spent its attempt or failed isolated verification.
				skipped++
				continue
			}
			triedVerifier = true
			verifier.lastAttempt[s.PBPath] = time.Now()
			prepared, prepErr := prepareCopy(ctx, verifier.config, s)
			if prepErr == nil {
				if FetchContactedDaemon(answer, proxied) {
					tickContactedDaemon = true
				}
				pendingVerify = &deferredVerify{
					prepared:         prepared,
					s:                s,
					endpoint:         endpoint,
					key:              key,
					proxied:          proxied,
					client:           fetchClient,
					answer:           answer,
					err:              err,
					reason:           reason,
					previousMismatch: previousMismatch,
				}
				continue
			}
			verifierFailed = true
			logger.Printf("watch: isolated verification for %s failed: %v", s.CascadeID, prepErr)
		}
		captureFailed := false
		var refusal *session.CompletenessError
		if errors.As(err, &refusal) && refusal.CaptureID != "" {
			err = captureRefusalLocked(ctx, client, s, refusal, locked, logger)
			captureFailed = !errors.Is(err, refusal)
			if !daemon.Served(answer) {
				// The capture's own requests are evidence too.
				answer = err
				credit(answer, key, s.PBPath)
			}
		}
		authErr := errors.Is(err, daemon.ErrAuthentication)
		// servedThis: this client's fetch succeeded, or a reply in it carried
		// the conversation; accepted: it carried it before a request failed.
		servedThis := daemon.Served(answer)
		accepted := servedThis && answer != nil
		if !authErr && FetchContactedDaemon(answer, proxied) {
			tickContactedDaemon = true
		}
		if err != nil {
			failed++
			if authErr {
				recordAuthRefusal(s, key, proxied, accepted, err)
				continue
			}
			down := IsConnRefused(err, proxied)
			if down && AnswerQuotesRefusal(err, proxied) {
				if answerProbe == nil {
					probeErr := daemon.RPCResponds(ctx, client)
					answerProbe = &probeErr
				}
				down = *answerProbe != nil
				if !down {
					// The listing answered with the credential: the
					// daemon accepts it, whatever this fetch hit.
					tickAuthenticated = true
				}
			}
			if down {
				probeSkippedEarlyCopies()
				// Main fetched, and so synced, each slow-current
				// conversation before this one.
				if synced == 0 && len(slow) > 0 {
					confirmSlow(sessions[:i], func() bool {
						return confirmedSlow == 0 && (standaloneConfirmed == 0 || credentialDoubted())
					})
					probeSkippedEarlyCopies()
				}
				if finishDeferredVerify() {
					return
				}
				if rejected := settle(); rejected != nil {
					authBlocked = true
					logRejected(rejected)
				}
				if *consecutiveFailures == 0 {
					if answerProbe != nil && *answerProbe != nil {
						logger.Printf("watch: daemon unreachable (%v; its listing RPC failed too: %v); retrying next tick", err, *answerProbe)
					} else {
						logger.Printf("watch: daemon unreachable (%v); retrying next tick", err)
					}
				}
				*consecutiveFailures++
				return
			}
			recordSkip(s, endpoint, err, previousMismatch, verifierFailed, captureFailed)
			continue
		}
		if writeVerified(s, traj, reason) {
			return
		}
	}

	if refusedUnread > 0 {
		logger.Printf("watch: credential still rejected; %d unchanged stale conversation(s) refused without re-reading their databases", refusedUnread)
	}
	probeSkippedEarlyCopies()
	if synced == 0 && len(slow) > 0 && ctx.Err() == nil {
		// The poll would count toward the idle timeout: a refusal that
		// nothing served (settle below), a carried rejection not cleared, or
		// no daemon contact and no answer to the check below. Any refusal
		// counts, whichever endpoint and credential it was for.
		confirmSlow(sessions, func() bool {
			if confirmedSlow > 0 {
				return false
			}
			return credentialDoubted() || (!tickContactedDaemon && reaches() != nil)
		})
		probeSkippedEarlyCopies()
	}
	if finishDeferredVerify() {
		return
	}
	if rejected := settle(); rejected != nil {
		logRejected(rejected)
		authBlocked = true
		if daemon.ClientProxied(client) {
			// Through a forward proxy the listing only tells the log whether
			// the daemon is still behind the proxy. Its answer does not show
			// the credential was accepted, since the listing may not check it
			// (agy-reader#qv0r), so it never resets the count.
			if err := daemon.ReachesDaemon(ctx, client); err != nil {
				logger.Printf("watch: daemon not confirmed behind its proxy after the authentication failure (%v); retrying next tick", err)
			}
		}
		// A daemon that rejects the credential is not usable: count it
		// toward the idle timeout.
		*consecutiveFailures++
		return
	}
	if !tickContactedDaemon {
		if err := reaches(); err != nil {
			if *consecutiveFailures == 0 {
				logger.Printf("watch: daemon unreachable during a tick without daemon contact (%v); retrying next tick", err)
			}
			*consecutiveFailures++
			return
		}
		// Through a proxy, ReachesDaemon sent the listing RPC, which shows
		// the daemon answers but not that it accepted the credential
		// (agy-reader#qv0r); a direct dial shows less. Neither clears a
		// rejection.
	}
	if authBlocked && !tickAuthenticated {
		// Only a listener, a listing or a non-2xx answer: the credential is
		// still unproven, so the rejection keeps counting toward the idle
		// timeout.
		*consecutiveFailures++
		return
	}
	authBlocked = false
	if *consecutiveFailures > 0 && tickHadSuccess {
		logger.Printf("watch: daemon recovered after %d failed tick(s)", *consecutiveFailures)
	}
	*consecutiveFailures = 0
	return
}

// captureRefusal returns the original refusal after publication so the watcher
// still records its reason and releases the hold on a profile or source change.
// Its own requests keep their reply evidence: an error, or the returned
// refusal, is marked daemon.ErrCredentialAccepted when one of their replies
// carried the conversation. sidecar is the path to save to.
func captureRefusal(ctx context.Context, client *daemon.Client, s discovery.Session, refusal *session.CompletenessError, sidecar string, logger *log.Logger) error {
	return captureRefusalAt(ctx, client, s, refusal, sidecar, nil, logger)
}

func captureRefusalLocked(ctx context.Context, client *daemon.Client, s discovery.Session, refusal *session.CompletenessError, locked *lockedFolder, logger *log.Logger) error {
	return captureRefusalAt(ctx, client, s, refusal, s.SidecarPath, locked, logger)
}

func captureRefusalAt(ctx context.Context, client *daemon.Client, s discovery.Session, refusal *session.CompletenessError, sidecar string, locked *lockedFolder, logger *log.Logger) (err error) {
	ctx, evidence := daemon.WithReplyEvidence(ctx)
	defer func() { err = evidence.Mark(err) }()
	t := refusal.Presentation
	if t == nil {
		if err := client.LoadTrajectory(ctx, s.CascadeID); err != nil {
			return err
		}
		var err error
		t, err = client.GetCascadeTrajectory(ctx, refusal.CaptureID)
		if err != nil {
			return err
		}
	}
	beforeDir, beforeFile, statErr := locked.statSource(s.PBPath)
	if statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return session.Unverified(completeness.Incomplete, "persisted source changed during fetch")
		}
		return statErr
	}
	after, err := locked.readSyncSnapshot(ctx, s.PBPath)
	afterDir, afterFile, afterStatErr := locked.statSource(s.PBPath)
	if afterStatErr != nil || !os.SameFile(beforeDir, afterDir) || !os.SameFile(beforeFile, afterFile) {
		return session.Unverified(completeness.Incomplete, "persisted source changed during fetch")
	}
	if (refusal.SourceDir != nil && !os.SameFile(refusal.SourceDir, afterDir)) ||
		(refusal.SourceFile != nil && !os.SameFile(refusal.SourceFile, afterFile)) {
		return session.Unverified(completeness.Incomplete, "persisted source changed during fetch")
	}
	var shape *completeness.UnknownShape
	if refusal.BeforeRPC && (t.CascadeID != refusal.CaptureID || len(t.Steps) != refusal.CaptureSteps) {
		return session.Unverified(completeness.Incomplete, completeness.PresentationStepsDiffer)
	}
	sameShape := errors.As(err, &shape) && shape.CascadeID == refusal.CaptureID && shape.StepCount == refusal.CaptureSteps && shape.Error() == refusal.Result.Reason && refusal.BeforeRPC
	if !sameShape && (err != nil || after.Digest != refusal.SourceDigest) {
		return session.Unverified(completeness.Incomplete, "persisted source changed during fetch")
	}
	if locked != nil && !locked.open() {
		return refusal
	}
	saved, err := locked.capture(sidecar, t, refusal.CaptureID, refusal.Result.Reason, s.ModTime, captureSource{
		pbPath:   s.PBPath,
		dirInfo:  afterDir,
		fileInfo: afterFile,
	})
	if err != nil {
		return err
	}
	if saved {
		logger.Printf("watch: saved unverified transcript %s (%s)", s.CascadeID, refusal.Result.Reason)
	}
	refusal.BeforeRPC = false
	return refusal
}

// forbiddenOnly maps the source path of a forbidden-only conversation to the
// endpoint and credential that refused it while serving another conversation.
type forbiddenOnly map[string]authRefusal

type authRefusal struct {
	endpoint string
	token    string
}

type pendingRefusal struct {
	path, id string
	key      authRefusal
	err      error
}

func refusalKey(client *daemon.Client) authRefusal {
	return authRefusal{endpoint: client.BaseURL, token: client.CSRFToken}
}

// prune forgets conversations no longer listed, and every conversation when
// the client's endpoint or credential differs from the one that refused it.
func (m forbiddenOnly) prune(sessions []discovery.Session, client *daemon.Client) {
	if len(m) == 0 {
		return
	}
	present := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		present[s.PBPath] = true
	}
	key := refusalKey(client)
	for path, refusal := range m {
		if !present[path] || refusal != key {
			delete(m, path)
		}
	}
}

func (m forbiddenOnly) has(path string, key authRefusal) bool {
	refusal, ok := m[path]
	return ok && refusal == key
}

func (m forbiddenOnly) mark(path string, key authRefusal) {
	if m != nil {
		m[path] = key
	}
}

func (m forbiddenOnly) release(path string) {
	delete(m, path)
}

// slowCurrent maps the source path of a slow-current conversation to the
// fingerprint its files had when its check found it current after the check
// deadline. It stays slow-current until its files change, it is no longer
// listed, or a later check finishes within the deadline.
type slowCurrent map[string]vcache.Files

func (m slowCurrent) prune(sessions []discovery.Session) {
	if len(m) == 0 {
		return
	}
	present := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		present[s.PBPath] = true
	}
	for path := range m {
		if !present[path] {
			delete(m, path)
		}
	}
}

// observe records the result of a check of s in this poll.
func (m slowCurrent) observe(s discovery.Session, status vcache.CheckStatus, reason string, slow bool) {
	if m == nil {
		return
	}
	switch {
	case status == vcache.CheckFresh && slow:
		if files, ok := vcache.Fingerprint(s); ok {
			m[s.PBPath] = files
		}
	case status == vcache.CheckFresh && reason == "verified-cached":
		// Reused: no new timing, so an unchanged entry keeps its state.
	case status != vcache.CheckDeferred:
		delete(m, s.PBPath)
	}
}

// has reports whether s is slow-current and its files are unchanged.
func (m slowCurrent) has(s discovery.Session) bool {
	want, ok := m[s.PBPath]
	if !ok {
		return false
	}
	if got, ok := vcache.Fingerprint(s); ok && got == want {
		return true
	}
	delete(m, s.PBPath)
	return false
}

func FetchContactedDaemon(err error, proxied bool) bool {
	if err == nil {
		return true
	}
	var contentErr *session.CompletenessError
	if errors.As(err, &contentErr) {
		return !contentErr.BeforeRPC
	}
	return !proxied
}

func ReconcileParentLinks(dir string, logw io.Writer) (subagent.BackfillReport, error) {
	report, err := subagent.BackfillWithCache(dir, logw, parentEvidenceCache)
	if err != nil {
		return report, fmt.Errorf("resolve parent links in %s: %w", dir, err)
	}
	return report, nil
}

// ReconcileParentLinksIn resolves and stamps parent links strictly inside the
// pinned directory dir, using displayDir for reported paths and diagnostics.
func ReconcileParentLinksIn(dir *os.Root, displayDir string, logw io.Writer) (subagent.BackfillReport, error) {
	report, err := subagent.BackfillInWithCache(dir, displayDir, logw, parentEvidenceCache)
	if err != nil {
		return report, fmt.Errorf("resolve parent links in %s: %w", displayDir, err)
	}
	return report, nil
}

func SidecarSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func AnswerQuotesRefusal(err error, proxied bool) bool {
	if proxied {
		return false
	}
	var statusErr *daemon.StatusError
	if !errors.As(err, &statusErr) {
		return false
	}
	var urlErr *url.Error
	var dnsErr *net.DNSError
	return !errors.As(err, &urlErr) && !errors.As(err, &dnsErr) && !refusedSocket(err)
}

func IsConnRefused(err error, proxied bool) bool {
	if err == nil {
		return false
	}
	// Another service at the daemon's address means that the daemon is gone.
	if refusedSocket(err) || errors.Is(err, daemon.ErrUnidentified) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var statusErr *daemon.StatusError
	if proxied && errors.As(err, &statusErr) {
		return false
	}

	s := err.Error()
	return strings.Contains(s, "connection refused") ||
		strings.Contains(s, "no such host") ||
		strings.Contains(s, "connect: connection")
}

// sharedServerConnection finds the store's shared CLI server; tests replace it.
var sharedServerConnection = discovery.SharedServerConnection

// confirmSharedServer checks the store's shared CLI server once per tick,
// right before syncing, and reports whether the client now holds its token.
// A shared server's port outlives it, so a server that can no longer be
// confirmed loses its token before another program on the port can see it.
// An unpinned watcher moves to a confirmed shared server, also after it
// restarted on another port while a standalone session was in use.
func (w *Watcher) confirmSharedServer() (holds, dropped bool) {
	shared, ok, _ := sharedServerConnection(w.Root)
	explicitToken := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN")) != ""
	if w.UrlPinned {
		if ok && discovery.SameNumericEndpoint(w.BaseURL, shared.BaseURL) {
			w.Client.Shared = true
			if !explicitToken {
				w.Client.CSRFToken = shared.Token
			}
			return true, false
		}
		if w.Client != nil && w.Client.Shared {
			w.Logger.Printf("watch: shared CLI server at %s is gone; not sending its token", w.BaseURL)
			w.Client.Shared = false
			if !explicitToken {
				w.Client.CSRFToken = ""
			}
		}
		return false, false
	}
	if ok {
		if w.Client == nil || !w.Client.Shared || w.BaseURL != shared.BaseURL {
			if w.BaseURL != shared.BaseURL {
				w.Logger.Printf("watch: using shared CLI server at %s", shared.BaseURL)
			}
			w.BaseURL = shared.BaseURL
			w.Client = session.NewDaemonClient(w.Root, shared)
		}
		if explicitToken {
			w.Client.CSRFToken = strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
		} else {
			w.Client.CSRFToken = shared.Token
		}
		return true, false
	}
	if w.Client != nil && w.Client.Shared {
		w.Logger.Printf("watch: shared CLI server at %s is gone; waiting for a daemon", w.BaseURL)
		w.BaseURL = ""
		w.Client = session.NewDaemonClient(w.Root, discovery.Connection{})
		return false, true
	}
	return false, false
}
