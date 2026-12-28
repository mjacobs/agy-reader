package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
)

const rpcPathPrefix = "/exa.language_server_pb.LanguageServerService/"

// CSRFHeader is validated by daemons that enforce CSRF authentication.
const CSRFHeader = "x-codeium-csrf-token"

var ErrAuthentication = errors.New("daemon authentication failed")

// StatusError is an RPC answered with an HTTP error status (300 or above).
// It records only what came back, not who sent it: through a proxy, the
// status may be the proxy's own answer rather than the daemon's, and the
// caller decides what that proves. A 401 or 403 also matches
// ErrAuthentication with errors.Is, and its message never includes the
// response body, which could echo a credential the caller sent.
type StatusError struct {
	Method     string
	StatusCode int
	// Message is the response's Connect error message, or its raw body when
	// it has none. It is empty for a 401 or 403.
	Message string
}

func (e *StatusError) Error() string {
	if e.authentication() {
		return fmt.Sprintf("%v: HTTP %d on %s (check CSRF token discovery or ANTIGRAVITY_CSRF_TOKEN)", ErrAuthentication, e.StatusCode, e.Method)
	}
	return fmt.Sprintf("daemon error %d on %s: %s", e.StatusCode, e.Method, e.Message)
}

// Is reports a 401 or 403 as ErrAuthentication.
func (e *StatusError) Is(target error) bool {
	return target == ErrAuthentication && e.authentication()
}

func (e *StatusError) authentication() bool {
	return e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden
}

// Client talks to an Antigravity daemon's Connect-RPC endpoint — the same
// language server whether spawned by the CLI (`agy`) or the IDE.
//
// The daemon speaks plain JSON over HTTP — no protobuf on the wire. It only
// listens while its host program is running, and binds a different ephemeral
// port each invocation (see docs/troubleshooting.md).
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// CSRFToken, when non-empty, is sent as the x-codeium-csrf-token header
	// on every RPC. Leave empty for older daemons that do not require it.
	CSRFToken string
	// Shared marks a store's shared CLI server, as discovery confirmed it.
	// A request error from it may still leave the conversation available
	// from a standalone agy session in the same store.
	Shared bool
}

// NewClient returns a Client pointing at baseURL with a 30s timeout. The
// caller is responsible for resolving the URL — there is no default, because
// the agy daemon binds a different ephemeral port each session.
func NewClient(baseURL string) *Client {
	return &Client{
		BaseURL: baseURL,
		HTTP:    &http.Client{Timeout: 30 * time.Second, CheckRedirect: checkRPCRedirect},
	}
}

func checkRPCRedirect(req *http.Request, via []*http.Request) error {
	origin := via[0]
	// net/http normally forwards custom headers across origins. Keep the
	// daemon's credential on the origin the reader selected.
	if origin.Header.Get(CSRFHeader) != "" && (req.URL.Scheme != origin.URL.Scheme || req.URL.Host != origin.URL.Host) {
		return http.ErrUseLastResponse
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// LoadTrajectory tells the daemon to decrypt and load a session into memory.
// Must be called before GetCascadeTrajectory.
func (c *Client) LoadTrajectory(ctx context.Context, cascadeID string) error {
	var out json.RawMessage
	return c.call(ctx, "LoadTrajectory", LoadTrajectoryRequest{CascadeID: cascadeID}, &out)
}

// GetCascadeTrajectory fetches the decrypted trajectory.
func (c *Client) GetCascadeTrajectory(ctx context.Context, cascadeID string) (*Trajectory, error) {
	return c.getTrajectory(ctx, cascadeID, false, GetCascadeTrajectoryRequest{CascadeID: cascadeID})
}

// GetFullRawTrajectory exposes the persisted representation for comparison;
// callers retain the ordinary response for the public sidecar contract.
func (c *Client) GetFullRawTrajectory(ctx context.Context, cascadeID string) (*Trajectory, error) {
	return c.getTrajectory(ctx, cascadeID, true, struct {
		CascadeID          string `json:"cascadeId"`
		Verbosity          string `json:"trajectoryVerbosity"`
		DisableRehydration bool   `json:"disableRehydration"`
	}{cascadeID, "CLIENT_TRAJECTORY_VERBOSITY_FULL", true})
}

func (c *Client) getTrajectory(ctx context.Context, id string, full bool, request any) (*Trajectory, error) {
	ctx, ev := replyEvidence(ctx)
	t, err := c.decodeTrajectory(ctx, id, full, request)
	return t, ev.Mark(err)
}

func (c *Client) decodeTrajectory(ctx context.Context, id string, full bool, request any) (*Trajectory, error) {
	// Decode the envelope only. The trajectory object stays raw until we have
	// retained an owned copy, otherwise typed unmarshalling would discard new
	// daemon fields before cache.Write ever sees them.
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	data, err := c.request(ctx, "GetCascadeTrajectory", "application/json", payload, responseLimit)
	if err != nil {
		return nil, err
	}
	t, err := c.decodeResponse(ctx, id, full, data)
	if err != nil && !errors.Is(err, ErrRecovery) {
		err = &InvalidResponseError{Err: err}
	}
	return t, err
}

// InvalidResponseError is a trajectory reply the daemon sent that could not be
// decoded. A daemon that did not answer, or whose lists could not be completed
// (ErrRecovery), is not one.
type InvalidResponseError struct{ Err error }

func (e *InvalidResponseError) Error() string { return e.Err.Error() }
func (e *InvalidResponseError) Unwrap() error { return e.Err }

func (c *Client) decodeResponse(ctx context.Context, id string, full bool, data []byte) (*Trajectory, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("unmarshal GetCascadeTrajectory response: %w", err)
	}
	if !completeness.ObjectKeysUnique(data) {
		return nil, errors.New("unmarshal GetCascadeTrajectory response: duplicate JSON object key")
	}
	var counts recordCounts
	for _, item := range []struct {
		key string
		dst **int
	}{
		{"numTotalSteps", &counts.Steps},
		{"numTotalGeneratorMetadata", &counts.Generators},
		{"numTotalExecutorMetadata", &counts.Executors},
	} {
		raw, ok, err := lookupEnvelopeField(env, item.key)
		if err != nil {
			return nil, fmt.Errorf("unmarshal GetCascadeTrajectory response: %w", err)
		}
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		if err := json.Unmarshal(raw, item.dst); err != nil {
			return nil, fmt.Errorf("unmarshal GetCascadeTrajectory %s: %w", item.key, err)
		}
	}
	trajRaw, _, err := lookupEnvelopeField(env, "trajectory")
	if err != nil {
		return nil, fmt.Errorf("unmarshal GetCascadeTrajectory response: %w", err)
	}
	if len(trajRaw) == 0 || bytes.Equal(bytes.TrimSpace(trajRaw), []byte("null")) {
		// Preserve the client's historical loose response handling: a few daemon
		// control paths (and lightweight test doubles) return an empty envelope.
		// It decodes to the same zero Trajectory the old typed envelope produced.
		trajRaw = json.RawMessage(`{}`)
	}
	var fields map[string]json.RawMessage
	fieldsErr := json.Unmarshal(trajRaw, &fields)
	if fieldsErr == nil {
		noteFields(ctx, fields)
	}
	if counts.Steps != nil || counts.Generators != nil || counts.Executors != nil {
		if fieldsErr != nil {
			return nil, fieldsErr
		}
		if fields == nil {
			return nil, errors.New("missing trajectory")
		}
		changed, err := c.completeLists(ctx, id, full, fields, counts)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRecovery, err)
		}
		if !changed {
			return trajectoryFromJSON(trajRaw)
		}
		trajRaw, err = json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		if len(trajRaw) > responseLimit {
			return nil, fmt.Errorf("%w: recovered trajectory exceeds size limit", ErrRecovery)
		}
	}
	return trajectoryFromJSON(trajRaw)
}

func trajectoryFromJSON(data json.RawMessage) (*Trajectory, error) {
	var traj Trajectory
	if err := json.Unmarshal(data, &traj); err != nil {
		return nil, fmt.Errorf("unmarshal GetCascadeTrajectory trajectory: %w", err)
	}
	traj.RawJSON = data
	return &traj, nil
}

// FetchTrajectory is the typical two-step convenience: load then get.
func (c *Client) FetchTrajectory(ctx context.Context, cascadeID string) (*Trajectory, error) {
	return c.FetchTrajectoryWithFallback(ctx, cascadeID, "")
}

// FetchTrajectoryWithFallback loads the session using loadID (the filename UUID)
// and gets the decrypted trajectory. If GetCascadeTrajectory fails and fallbackID
// is non-empty and distinct from loadID (e.g. when an SQLite session file's
// internal cascade_id differs from its filename), it retries GetCascadeTrajectory
// using fallbackID.
func (c *Client) FetchTrajectoryWithFallback(ctx context.Context, loadID, fallbackID string) (*Trajectory, error) {
	if err := c.LoadTrajectory(ctx, loadID); err != nil {
		return nil, fmt.Errorf("LoadTrajectory: %w", err)
	}
	traj, err := c.GetCascadeTrajectory(ctx, loadID)
	if err == nil || fallbackID == "" || fallbackID == loadID {
		return traj, err
	}
	fallbackTraj, fallbackErr := c.GetCascadeTrajectory(ctx, fallbackID)
	if fallbackErr == nil {
		return fallbackTraj, nil
	}
	// Both causes are wrapped, not formatted: watch mode tests the result with
	// errors.Is(err, ErrAuthentication) to reach its credential-recovery path,
	// and a %v-formatted fallback error would hide an authentication failure
	// that happened on the second attempt.
	return nil, fmt.Errorf("%w (fallback %s also failed: %w)", err, fallbackID, fallbackErr)
}

// CheckAuthentication checks a read-only RPC without loading any trajectory.
func (c *Client) CheckAuthentication(ctx context.Context) error {
	return c.call(ctx, listingMethod, struct{}{}, nil)
}

// CheckResponds makes the read-only RPC of CheckAuthentication, with the
// client's CSRF token like every RPC, and succeeds only when the answer
// decodes as that RPC's response message. Something between the client and
// the daemon that answers on its own (an error, or a login page served as 200)
// fails it, whatever its status code.
//
// The response message is recognised by its trajectorySummaries map: the
// answer must be the empty object (protobuf JSON omits an empty map, so a
// daemon with no sessions sends {}) or carry trajectorySummaries as a JSON
// object. Other fields are allowed beside it, so a daemon that adds fields to
// this message still passes; any other JSON object, such as a proxy's
// {"error":"upstream unavailable"}, fails.
func (c *Client) CheckResponds(ctx context.Context) error {
	return c.checkListing(ctx, false)
}

// listingMethod is the read-only RPC that lists a daemon's conversations.
const listingMethod = "GetAllCascadeTrajectories"

func (c *Client) checkListing(ctx context.Context, requireSummaries bool) error {
	data, err := c.request(ctx, listingMethod, "application/json", []byte("{}"), responseLimit)
	if err != nil {
		return err
	}
	return checkListingBody(data, requireSummaries)
}

// checkListingBody checks the answer to listingMethod. An empty message passes
// unless requireSummaries is set.
func checkListingBody(data []byte, requireSummaries bool) error {
	var out map[string]json.RawMessage
	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("unmarshal %s response: %w", listingMethod, err)
	}
	if out == nil {
		return errors.New("GetAllCascadeTrajectories answered null, not a response message")
	}
	if len(out) == 0 && !requireSummaries {
		return nil
	}
	var summaries map[string]json.RawMessage
	if json.Unmarshal(out["trajectorySummaries"], &summaries) != nil || summaries == nil {
		return errors.New("answer is a JSON object without a trajectorySummaries map, not a GetAllCascadeTrajectories response")
	}
	return nil
}

func (c *Client) call(ctx context.Context, method string, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	data, err := c.request(ctx, method, "application/json", payload, responseLimit)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err = json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("unmarshal %s response: %w", method, err)
	}
	return nil
}

func (c *Client) request(ctx context.Context, method, media string, payload []byte, limit int) (respBody []byte, err error) {
	err = c.stream(ctx, method, media, payload, limit, func(body io.Reader) error {
		var readErr error
		respBody, readErr = io.ReadAll(io.LimitReader(body, int64(limit)+1))
		if readErr != nil {
			return fmt.Errorf("read response: %w", readErr)
		}
		if len(respBody) > limit {
			return fmt.Errorf("%w: %s response exceeds size limit", ErrRecovery, method)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return respBody, nil
}

// stream hands a successful response body to read. limit bounds an error body.
func (c *Client) stream(ctx context.Context, method, media string, payload []byte, limit int, read func(io.Reader) error) error {
	endpoint, err := url.JoinPath(c.BaseURL, rpcPathPrefix+method)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("new request: %w", err)
	}
	req.Header.Set("Content-Type", media)
	if c.CSRFToken != "" {
		req.Header.Set(CSRFHeader, c.CSRFToken)
	}

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call %s: %w (is `agy` running?)", method, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		// The status line is the answer, so it is reported even when the body
		// that follows is cut short.
		statusErr := &StatusError{Method: method, StatusCode: resp.StatusCode}
		if statusErr.authentication() {
			// Don't echo an authentication response body: it could contain a
			// credential supplied by the caller.
			return statusErr
		}
		statusErr.Message = string(respBody)
		var errEnv struct {
			Message string `json:"message"`
		}
		if readErr != nil {
			statusErr.Message = fmt.Sprintf("%s (response body cut short: %v)", respBody, readErr)
		} else if json.Unmarshal(respBody, &errEnv) == nil && errEnv.Message != "" {
			statusErr.Message = errEnv.Message
		}
		return statusErr
	}
	return read(resp.Body)
}
