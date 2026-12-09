package watcher

import (
	"io"
	"log"
	"testing"
	"time"
)

// pollsToExpire counts the consecutive counted polls UpdateIdle needs before a
// root expires, giving up after limit polls.
func pollsToExpire(interval, timeout time.Duration, limit int) int {
	w := &Watcher{Logger: log.New(io.Discard, "", 0), Interval: interval, IdleTimeout: timeout}
	for n := 1; n <= limit; n++ {
		if w.UpdateIdle(true) {
			return n
		}
	}
	return 0
}

// agy-reader#kgvv, Matt's option 2: when the interval is at least the idle
// timeout, a root still gets a second counted poll before it expires. With a
// shorter interval nothing moves: the root expires on the first counted poll
// whose elapsed time (polls times interval) reaches the timeout, exactly as
// before.
func TestIdleExpiryNeedsASecondPollOnlyWhenIntervalReachesTimeout(t *testing.T) {
	// mainPolls is the expiry on a5fff12: the first n with n*interval >= timeout.
	mainPolls := func(interval, timeout time.Duration) int {
		n := 1
		for time.Duration(n)*interval < timeout {
			n++
		}
		return n
	}
	for _, tc := range []struct {
		name              string
		interval, timeout time.Duration
		want              int
	}{
		{"installed unit, 30s every 5m", 30 * time.Second, 5 * time.Minute, 10},
		{"three polls", time.Second, 3 * time.Second, 3},
		{"two polls", time.Second, 2 * time.Second, 2},
		{"uneven ratio rounds up", 10 * time.Second, 25 * time.Second, 3},
		{"just under the timeout", 29 * time.Second, 30 * time.Second, 2},
		{"interval equals timeout (the review's 30s and 30s)", 30 * time.Second, 30 * time.Second, 2},
		{"interval above timeout", time.Minute, 30 * time.Second, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pollsToExpire(tc.interval, tc.timeout, 100)
			if got != tc.want {
				t.Fatalf("expired after %d counted polls, want %d", got, tc.want)
			}
			if tc.interval < tc.timeout {
				if main := mainPolls(tc.interval, tc.timeout); got != main {
					t.Fatalf("interval below the timeout expired after %d polls, main after %d", got, main)
				}
			} else if main := mainPolls(tc.interval, tc.timeout); main != 1 || got != 2 {
				t.Fatalf("edge case expired after %d polls (main %d), want 2 (main 1)", got, main)
			}
		})
	}
}

// A poll that does not count resets the streak, so the guarantee applies to
// each new streak: one counted poll after a recovery is again followed by a
// second before the root can expire.
func TestIdleExpiryGuaranteeAppliesToEveryStreak(t *testing.T) {
	w := &Watcher{Logger: log.New(io.Discard, "", 0), Interval: time.Second, IdleTimeout: time.Second}
	for streak := 1; streak <= 2; streak++ {
		if w.UpdateIdle(true) {
			t.Fatalf("streak %d expired on its first counted poll", streak)
		}
		if !w.UpdateIdle(true) {
			t.Fatalf("streak %d did not expire on its second counted poll", streak)
		}
		if w.UpdateIdle(false) || w.IdleExpired {
			t.Fatalf("a poll that does not count left streak %d expired", streak)
		}
	}
}

// A disabled idle timeout never expires, whatever the interval.
func TestIdleExpiryDisabledTimeoutNeverExpires(t *testing.T) {
	if got := pollsToExpire(time.Hour, 0, 50); got != 0 {
		t.Fatalf("a root with no idle timeout expired after %d polls", got)
	}
}
