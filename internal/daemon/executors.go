package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mjacobs/agy-reader/internal/completeness"
)

const executorMethod = "GetCascadeTrajectoryExecutorMetadatas"

// allowance fails a read past what the current record may still use, so a
// record or page without end cannot fill memory. err is the connection's own
// failure, which the JSON decoder would not tell apart from a page cut short.
type allowance struct {
	r   io.Reader
	n   int64
	err error
}

const errRecordSize = completeness.ExecutorFault("executor record exceeds size limit")

func (a *allowance) Read(p []byte) (int, error) {
	if a.n <= 0 {
		return 0, errRecordSize
	}
	if int64(len(p)) > a.n {
		p = p[:a.n]
	}
	n, err := a.r.Read(p)
	a.n -= int64(n)
	if err != nil && err != io.EOF {
		a.err = err
	}
	return n, err
}

// StreamExecutors calls each for records from through total-1, in order, holding
// one record of a page at a time. The daemon chooses the page length. What is
// wrong with the records themselves is a completeness.ExecutorFault.
func (c *Client) StreamExecutors(ctx context.Context, id string, from, total int, each func(i int, raw json.RawMessage) error) error {
	for next := from; next < total; {
		payload, err := json.Marshal(map[string]any{"cascadeId": id, "executorMetadataOffset": next})
		if err != nil {
			return err
		}
		start := next
		err = c.stream(ctx, executorMethod, "application/json", payload, 64<<10, func(body io.Reader) error {
			return readExecutorPage(body, func(raw json.RawMessage) error {
				if next >= total {
					return completeness.ExecutorFault("agy has more executor records than the source")
				}
				if err := each(next, raw); err != nil {
					return err
				}
				next++
				return nil
			})
		})
		if err != nil {
			return err
		}
		if next == start {
			return completeness.ExecutorFault("agy returned an empty page before the last executor record")
		}
	}
	return nil
}

// readExecutorPage reads one JSON object and hands each element of its
// executorMetadata array to each. Like the reader's other envelopes it matches
// that name in any case, and refuses a repeated one.
func readExecutorPage(body io.Reader, each func(json.RawMessage) error) error {
	in := &allowance{r: body}
	d := json.NewDecoder(in)
	grant := func() { in.n = completeness.MaxExecutorJSON }
	bad := func(err error) error {
		if in.err != nil {
			return fmt.Errorf("read response: %w", in.err)
		}
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return completeness.ExecutorFault(fmt.Sprintf("unusable page of executor records: %v", err))
	}
	delim := func(want json.Delim) error {
		grant()
		t, err := d.Token()
		if err == nil && t != want {
			err = errors.New("unexpected JSON")
		}
		if err != nil {
			return bad(err)
		}
		return nil
	}
	if err := delim('{'); err != nil {
		return err
	}
	seen := map[string]bool{}
	for grant(); d.More(); grant() {
		t, err := d.Token()
		if err != nil {
			return bad(err)
		}
		key, _ := t.(string)
		if key = strings.ToLower(key); seen[key] || len(seen) == 16 {
			return bad(errors.New("duplicate or excess fields"))
		}
		seen[key] = true
		if key != "executormetadata" {
			var skipped json.RawMessage
			if err = d.Decode(&skipped); err != nil {
				return bad(err)
			}
			if !completeness.ObjectKeysUnique(skipped) {
				return bad(errors.New("duplicate fields"))
			}
			continue
		}
		if err = delim('['); err != nil {
			return err
		}
		for grant(); d.More(); grant() {
			var raw json.RawMessage
			if err = d.Decode(&raw); err != nil {
				return bad(err)
			}
			if err = each(raw); err != nil {
				return err
			}
		}
		if err = delim(']'); err != nil {
			return err
		}
	}
	if err := delim('}'); err != nil {
		return err
	}
	grant()
	if _, err := d.Token(); err != io.EOF {
		return bad(errors.New("data after the response"))
	}
	return nil
}
