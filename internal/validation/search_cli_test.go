package validation_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/mjacobs/agy-reader/internal/cli"
)

// Use the same stores and guesses as the stdio client, including every
// synthetic credential and fragment added to its corpus in the future.
func searchCLIParity(t *testing.T, first, second string, secrets []secretItem) func(string, mcpSearchOutput) {
	t.Helper()
	run := func(query string) string {
		t.Helper()
		var out, msg bytes.Buffer
		err := cli.Run([]string{"search", "--root", first, "--root", second, "--format=json", "--matches-per-session=20", "--", query}, &out, &msg)
		if err != nil {
			t.Fatalf("search failed: %v\n%s", err, &msg)
		}
		assertNoSecrets(t, "search", out.String()+msg.String(), secrets)
		return out.String()
	}
	miss := run("absent-search-fixture")
	return func(query string, want mcpSearchOutput) {
		t.Helper()
		text := run(query)
		if len(want.Sessions) == 0 && text != miss {
			t.Errorf("search for a hidden value differed from a miss: %s", text)
		}
		var got mcpSearchOutput
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Sessions) != len(want.Sessions) || got.NextOffset != want.NextOffset || !slices.Equal(got.Warnings, want.Warnings) {
			t.Fatalf("CLI and MCP pages differ: %+v vs %+v", got, want)
		}
		for i, h := range got.Sessions {
			w := want.Sessions[i]
			if h.ID != w.ID || h.Title != w.Title || h.Source != w.Source || h.Surface != w.Surface ||
				h.MatchingSteps != w.MatchingSteps || !slices.Equal(h.Matches, w.Matches) {
				t.Errorf("CLI and MCP hits differ: %+v vs %+v", h, w)
			}
		}
	}
}
