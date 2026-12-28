package daemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// ErrUnidentified means that the service now listening at a daemon's address did
// not prove to be that daemon, so it was sent no token.
var ErrUnidentified = errors.New("the service at the daemon's address could not be identified again; no token was sent to it")

// identifyTimeout bounds the identification of one connection. It is shorter than
// the client's own timeout, so that a silent service ends as ErrUnidentified.
const identifyTimeout = 25 * time.Second

// errClosesConn is a right answer on a connection that then cannot be used again.
var errClosesConn = errors.New("it does not keep the connection open after a listing")

type identifyLimitKey struct{}

// LimitIdentification returns a context whose requests spend at most limit on the
// identification of a connection (GuardToken).
func LimitIdentification(ctx context.Context, limit time.Duration) context.Context {
	return context.WithValue(ctx, identifyLimitKey{}, limit)
}

// GuardToken makes c identify the daemon again before it sends a token, for an
// address on this machine that another program can take over
// (agy-reader#cry0).
//
// The check belongs to the connection, not to the moment: the listing without a
// token and the requests with it use one TCP connection, whose other end cannot
// change in between. A connection that is used again was identified when it was
// opened, and every new one, also after a retry or a redirect, is identified first.
// Requests without a token use other connections and are not checked.
//
// owned, if not nil, reports whether a process known to be the daemon listens at
// the address now. It can identify a stable Linux listener at setup or an
// open connection at dial time, and replaces the
// listing, which a daemon that wants a token for everything refuses.
//
// On Linux the listening socket that passed is remembered. A new connection to that
// same socket needs no other check, so a daemon that closes every connection, whose
// log was truncated, or whose listing stalls keeps its token.
func (c *Client) GuardToken(owned func() bool) {
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		base = &url.URL{}
	}
	plain := http.DefaultTransport
	if c.HTTP.Transport != nil {
		plain = c.HTTP.Transport
	}
	g := &tokenGuard{plain: plain, base: base, owned: owned}
	// A quiet store may lose its log before the first fetch. Bind current
	// process evidence to one socket, even if no connection is needed yet.
	if owned != nil {
		addr := DaemonDialAddr(base)
		if before := listenerID(addr); before != "" && owned() && before == listenerID(addr) {
			g.listener = before
		}
	}
	g.identified = &http.Transport{
		// The address is on this machine: there is no proxy, which would be
		// identified in place of the daemon.
		Proxy:           nil,
		IdleConnTimeout: 90 * time.Second,
		DialContext:     g.dial,
	}
	c.HTTP.Transport = g
}

// tokenGuard sends requests that carry a token over identified connections only.
type tokenGuard struct {
	plain      http.RoundTripper
	identified *http.Transport
	base       *url.URL
	owned      func() bool
	// listener is the listening socket that passed the check (listenerID).
	mu       sync.Mutex
	listener string
}

func (g *tokenGuard) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	before := listenerID(addr)
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	if g.sameListener(addr) {
		return conn, nil
	}
	if g.owned == nil || !g.owned() {
		err = identifyConn(ctx, conn, g.base)
	}
	if (err == nil || errors.Is(err, errClosesConn)) && before != "" && before == listenerID(addr) {
		g.mu.Lock()
		g.listener = before
		g.mu.Unlock()
	}
	if err == nil {
		return conn, nil
	}
	_ = conn.Close()
	if errors.Is(err, errClosesConn) {
		if conn, dialErr := dialer.DialContext(ctx, network, addr); dialErr == nil {
			if g.sameListener(addr) {
				return conn, nil
			}
			_ = conn.Close()
		}
	}
	// The service controls its answer, so err must not quote it.
	return nil, fmt.Errorf("%w (%v)", ErrUnidentified, err)
}

// sameListener reports whether the socket that passed the check still listens at
// addr. Asked after connecting, it holds for that connection.
func (g *tokenGuard) sameListener(addr string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.listener != "" && g.listener == listenerID(addr)
}

// CloseIdleConnections is called by http.Client.CloseIdleConnections.
func (g *tokenGuard) CloseIdleConnections() { g.identified.CloseIdleConnections() }

func (g *tokenGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get(CSRFHeader) == "" {
		return g.plain.RoundTrip(req)
	}
	if req.URL.Scheme != "http" || req.URL.Host != g.base.Host {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrUnidentified
	}
	return g.identified.RoundTrip(req)
}

// identifyConn sends the listing request of IdentifyDaemon over conn, without a
// token, and leaves conn ready for the next request.
func identifyConn(ctx context.Context, conn net.Conn, base *url.URL) error {
	timeout := identifyTimeout
	if limit, ok := ctx.Value(identifyLimitKey{}).(time.Duration); ok {
		timeout = min(timeout, limit)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Closing conn ends a read or write that waits for the service.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.JoinPath(rpcPathPrefix+listingMethod).String(), bytes.NewReader([]byte("{}")))
	if err != nil {
		return errors.New("its address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	noAnswer := func() error {
		if ctx.Err() != nil {
			return errors.New("it did not answer a listing without a token in time")
		}
		return errors.New("it did not answer a listing without a token")
	}
	if err := req.Write(conn); err != nil {
		return noAnswer()
	}
	// Bound the status line and headers before the HTTP parser allocates them.
	headers := &io.LimitedReader{R: conn, N: 64 << 10}
	r := bufio.NewReader(headers)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		return noAnswer()
	}
	headers.N = math.MaxInt64 // The listing body has its own limit below.
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered a listing without a token with HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
	if err != nil {
		return noAnswer()
	}
	if len(body) > responseLimit || checkListingBody(body, true) != nil {
		return errors.New("its answer to a listing without a token is not a trajectory listing")
	}
	// Bytes after the answer leave nothing that the request with the token could use.
	if r.Buffered() > 0 || !stop() {
		return errors.New("it sent more than its answer to a listing without a token")
	}
	if resp.Close {
		return errClosesConn
	}
	return nil
}
