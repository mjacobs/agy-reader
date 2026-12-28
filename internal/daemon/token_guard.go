package daemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// ErrUnidentified means that the service now listening at a daemon's address did
// not prove to be that daemon, so it was sent no token.
var ErrUnidentified = errors.New("the service at the daemon's address could not be identified again; no token was sent to it")

// identifyTimeout bounds the identification of one connection. It is shorter than
// the client's own timeout, so that a silent service ends as ErrUnidentified.
const identifyTimeout = 25 * time.Second

type identifyLimitKey struct{}

// LimitIdentification returns a context whose requests spend at most limit on the
// identification of a connection (GuardToken).
func LimitIdentification(ctx context.Context, limit time.Duration) context.Context {
	return context.WithValue(ctx, identifyLimitKey{}, limit)
}

// GuardToken makes c identify the daemon again before it sends a token, for an
// address that is known only from a log and that another program can take over
// (agy-reader#cry0).
//
// The check belongs to the connection, not to the moment: the listing without a
// token and the requests with it use one TCP connection, whose other end cannot
// change in between. A connection that is used again was identified when it was
// opened, and every new one, also after a retry or a redirect, is identified first.
// Requests without a token use other connections and are not checked.
//
// owned, if not nil, reports whether a process known to be the daemon listens at
// the address now. It is asked after the connection is open, and replaces the
// listing, which a daemon that wants a token for everything refuses.
func (c *Client) GuardToken(owned func() bool) {
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		base = &url.URL{}
	}
	plain := http.DefaultTransport
	if c.HTTP.Transport != nil {
		plain = c.HTTP.Transport
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	c.HTTP.Transport = &tokenGuard{plain: plain, base: base, identified: &http.Transport{
		// The address is on this machine: there is no proxy, which would be
		// identified in place of the daemon.
		Proxy:           nil,
		IdleConnTimeout: 90 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if owned != nil && owned() {
				return conn, nil
			}
			if err := identifyConn(ctx, conn, base); err != nil {
				_ = conn.Close()
				// The service controls its answer, so err must not quote it.
				return nil, fmt.Errorf("%w (%v)", ErrUnidentified, err)
			}
			return conn, nil
		},
	}}
}

// tokenGuard sends requests that carry a token over identified connections only.
type tokenGuard struct {
	plain      http.RoundTripper
	identified *http.Transport
	base       *url.URL
}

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
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		return noAnswer()
	}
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
	// Bytes after the answer, or a connection about to close, leave nothing that
	// the request with the token could use.
	if resp.Close || r.Buffered() > 0 || !stop() {
		return errors.New("it does not keep the connection open after a listing")
	}
	return nil
}
