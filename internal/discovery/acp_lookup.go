package discovery

import (
	"context"
	"errors"
	"time"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// ErrACPUndecided means that the port in the newest T3 Code log accepts connections
// but has not answered yet, and the question to it is still open. Unlike
// ErrUnverifiedACPDaemon it says nothing against an address found earlier.
var ErrACPUndecided = errors.New("no answer yet from the T3 Code daemon")

const (
	// acpFirstWait is how long a lookup waits for a port it knows nothing about.
	acpFirstWait = 2 * time.Second
	// acpRetryWait is how long it waits for one that was slow or silent before.
	acpRetryWait = 150 * time.Millisecond
	// ACPAnswerLimit is how long one question to a port stays open.
	ACPAnswerLimit = 10 * time.Second
)

var errNoACPAnswer = errors.New("no answer in time")

// ACPLookup is DiscoverConnectionContext for a caller that looks up one root again
// and again beside other work, such as a watch with several stores. A T3 Code port
// that accepts connections but is slow or silent holds up only the first lookup. The
// question to it stays open, and a later lookup takes the answer (agy-reader#zf3b).
//
// An answer can be old when it is used, and another program can have the port by
// then. A client from session.NewDaemonClient identifies the service again before
// it sends a token (agy-reader#cry0).
//
// The zero value is ready. It must not be used by two goroutines at once.
type ACPLookup struct {
	log, base string
	late      bool // the last lookup accepted a listing from an earlier poll
	// open receives the answer to the open question, if there is one.
	open chan acpAnswer
	// slow is set when the last question took longer than acpFirstWait.
	slow bool
	// silent is set once a question got no answer within its limit, until one does.
	silent bool

	firstWait, limit time.Duration // for tests; 0 is the default
}

type acpAnswer struct {
	err  error
	took time.Duration
}

// Discover looks up the daemon of root. An open question ends with ctx.
func (l *ACPLookup) Discover(ctx context.Context, root string) (Connection, error) {
	l.late = false
	return discoverConnection(ctx, root, l.identify)
}

// ConfirmQuiet checks the listener once after a late listing on a poll with
// no conversation to fetch. Its own answer may take several polls, and it
// still checks the adopted address if the server log has since been truncated.
func (l *ACPLookup) ConfirmQuiet(ctx context.Context, base string) error {
	if !l.late || base != l.base {
		return nil
	}
	err := l.identify(ctx, l.log, base)
	l.late = errors.Is(err, ErrACPUndecided)
	return err
}

func (l *ACPLookup) identify(ctx context.Context, log, base string) error {
	firstWait, limit := acpFirstWait, ACPAnswerLimit
	if l.firstWait > 0 {
		firstWait = l.firstWait
	}
	if l.limit > 0 {
		limit = l.limit
	}
	if l.log != log || l.base != base {
		// The question about another port ends on its own.
		*l = ACPLookup{log: log, base: base, firstWait: l.firstWait, limit: l.limit}
	}
	take := func(a acpAnswer) error {
		l.open = nil
		l.slow = a.took >= firstWait
		l.silent = errors.Is(a.err, errNoACPAnswer)
		return a.err
	}
	unanswered := func() error {
		if l.silent {
			return errNoACPAnswer
		}
		return ErrACPUndecided
	}
	if l.open != nil {
		select {
		case a := <-l.open:
			if err := take(a); !l.silent {
				l.late = err == nil
				return err
			}
		default:
			return unanswered()
		}
	}
	wait := firstWait
	if l.slow {
		wait = min(wait, acpRetryWait)
	}
	l.open = askACP(ctx, base, limit)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case a := <-l.open:
		return take(a)
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		l.slow = true
		return unanswered()
	}
}

func askACP(ctx context.Context, base string, limit time.Duration) chan acpAnswer {
	answer := make(chan acpAnswer, 1)
	go func() {
		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		err := daemon.IdentifyDaemon(ctx, base)
		if err != nil && ctx.Err() != nil {
			err = errNoACPAnswer
		}
		answer <- acpAnswer{err, time.Since(start)}
	}()
	return answer
}
