package completeness

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// Synthetic values in the shape observed in SQLite and the ordinary RPC for
// 52 CLI search_web steps saved by agy 1.5.26 and 1.5.27 (agy-reader#vmek).
const (
	search1526Conversation = "00000000-0000-4000-8000-000000000001"
	search1526Query        = `"fixture" query`
	search1526Summary      = "fixture summary\nsecond line"
	search1526Output       = "file:///fixture/home/.gemini/antigravity-cli/brain/" + search1526Conversation + "/.system_generated/steps/7/output.txt"
)

type search1526Shape struct {
	domain    string
	documents bool
	duration  string
}

// search1526Started is the saved start of every fixture search; completedAt
// gives each its run time.
const search1526Started = "2026-01-01T00:00:00Z"

func search1526Metadata(t *testing.T, args map[string]string, final, completedAt string) map[string]any {
	t.Helper()
	call, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"toolCall":    map[string]any{"name": "search_web", "argumentsJson": string(call)},
		"toolSource":  "CORTEX_COMPONENT_SOURCE_BUILTIN",
		"startedAt":   search1526Started,
		"completedAt": completedAt,
		"internalMetadata": map[string]any{"statusTransitions": []any{
			map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
			map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_RUNNING"},
			map[string]any{"updatedStatus": final},
		}},
		"sourceTrajectoryStepInfo": map[string]any{
			"trajectoryId": "fixture-trajectory", "stepIndex": 7, "cascadeId": search1526Conversation,
		},
	}
}

func search1526Trajectory(t *testing.T, step map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"cascadeId": search1526Conversation, "metadata": map[string]any{}, "steps": []any{step}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// search1526Pair returns the saved (full) and presented (ordinary) responses
// for one completed CLI search.
func search1526Pair(t *testing.T, shape search1526Shape) (string, string) {
	t.Helper()
	args := map[string]string{"query": search1526Query}
	parts := []any{map[string]any{"text": search1526Query}}
	search := map[string]any{
		"query":            search1526Query,
		"summary":          search1526Summary,
		"thirdPartyConfig": map[string]any{"provider": "THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI"},
	}
	if shape.domain != "" {
		args["domain"] = shape.domain
		search["domain"] = shape.domain
		parts = []any{map[string]any{"text": shape.domain}, map[string]any{"text": "for"}, parts[0]}
	}
	if shape.documents {
		search["webDocuments"] = []any{
			map[string]any{"documentId": "https://example.org/redirect/1", "url": "https://example.org/redirect/1", "title": "example.org"},
			map[string]any{"documentId": "https://example.org/redirect/2", "url": "https://example.org/redirect/2", "title": "example.net"},
		}
	}
	text := "The search for \"" + search1526Query + "\" returned the following summary:\n" + search1526Summary +
		"\n\nNote: Source URLs are HTTP redirects; check where they resolve if you need the direct link."
	// A search shorter than 10 seconds has no duration line. A longer one
	// shows its run time in whole seconds; this one ran 0.4 s more.
	completedAt := "2026-01-01T00:00:03.500Z"
	if shape.duration != "" {
		text = "Duration: " + shape.duration + "\n" + text
		completedAt = "2026-01-01T00:00:" + strings.TrimSuffix(shape.duration, "s") + ".400Z"
	}
	payload := map[string]any{"@type": "type.googleapis.com/exa.cortex.core.tools.SearchWeb"}
	shown := map[string]any{"searchType": "SEARCH_WEB_TYPE_WEB"}
	for key, value := range search {
		payload[key] = value
		shown[key] = value
	}
	raw := search1526Trajectory(t, map[string]any{
		"type":     "CORTEX_STEP_TYPE_GENERIC",
		"status":   "CORTEX_STEP_STATUS_DONE",
		"metadata": search1526Metadata(t, args, "CORTEX_STEP_STATUS_DONE", completedAt),
		"generic": map[string]any{"args": args, "result": map[string]any{
			"result":        text,
			"fullOutputUri": search1526Output,
			"payload":       payload,
			"stepRenderInfo": map[string]any{
				"titlePrefix": "Searched", "icon": "search", "aggregationKey": "web", "titleParts": parts,
			},
		}},
	})
	presented := search1526Trajectory(t, map[string]any{
		"type":      "CORTEX_STEP_TYPE_SEARCH_WEB",
		"status":    "CORTEX_STEP_STATUS_DONE",
		"metadata":  search1526Metadata(t, args, "CORTEX_STEP_STATUS_DONE", completedAt),
		"searchWeb": shown,
	})
	return raw, presented
}

func requireSearch1526Verified(t *testing.T, raw, shown string) {
	t.Helper()
	source := snapshot1216(t, raw)
	require1216(t, source, raw, shown, Verified)
	offline, err := source.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, source, raw, string(offline), Verified)
}

func requireSearch1526Refused(t *testing.T, raw, shown string) {
	t.Helper()
	source := snapshot1216(t, raw)
	require1216(t, source, raw, shown, Unknown)
	if _, err := source.OfflineJSON(); err == nil {
		t.Fatal("unqualified search accepted for offline export")
	}
}

func TestSearchWeb1526ObservedShapes(t *testing.T) {
	for name, shape := range map[string]search1526Shape{
		"documents":                     {documents: true},
		"no documents":                  {},
		"domain with documents":         {domain: "example.org", documents: true},
		"domain without documents":      {domain: "example.org"},
		"long search with documents":    {documents: true, duration: "12s"},
		"long filtered search":          {domain: "example.org", documents: true, duration: "11s"},
		"long search without documents": {duration: "13s"},
	} {
		t.Run(name, func(t *testing.T) {
			raw, shown := search1526Pair(t, shape)
			requireSearch1526Verified(t, raw, shown)

			// Each presented value must agree with the saved step.
			changes := [][2]string{
				{`"summary":"fixture summary\nsecond line"`, `"summary":"other"`},
				{`"provider":"THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI"`, `"provider":"THIRD_PARTY_WEB_SEARCH_PROVIDER_UNSPECIFIED"`},
			}
			if shape.documents {
				changes = append(changes, [2]string{`"title":"example.net"`, `"title":"example.org"`})
			}
			if shape.domain != "" {
				changes = append(changes, [2]string{`"domain":"example.org"`, `"domain":"example.com"`})
			}
			source := snapshot1216(t, raw)
			for _, changed := range changes {
				require1216(t, source, raw, replace1216(t, shown, changed[0], changed[1]), Incomplete)
			}
			// The presented step carries the search type and the query.
			require1216(t, source, raw, replace1216(t, shown, `"searchType":"SEARCH_WEB_TYPE_WEB",`, ""), Incomplete)
			require1216(t, source, raw, mutateJSON158(t, shown, func(step map[string]any) {
				obj(step, "searchWeb")["query"] = "other"
			}), Incomplete)
			// A presentation that drops the documents or adds one is incomplete.
			require1216(t, source, raw, mutateJSON158(t, shown, func(step map[string]any) {
				if shape.documents {
					delete(obj(step, "searchWeb"), "webDocuments")
				} else {
					obj(step, "searchWeb")["webDocuments"] = []any{map[string]any{"documentId": "x", "url": "x", "title": "x"}}
				}
			}), Incomplete)
		})
	}
}

// Each saved value the projection checks refuses the step when it changes.
func TestSearchWeb1526RefusesUnobservedSavedValues(t *testing.T) {
	raw, shown := search1526Pair(t, search1526Shape{domain: "example.org", documents: true, duration: "12s"})
	result := func(step map[string]any) map[string]any { return obj(step, "generic", "result") }
	search := func(step map[string]any) map[string]any { return obj(step, "generic", "result", "payload") }
	document := func(step map[string]any) map[string]any {
		return search(step)["webDocuments"].([]any)[0].(map[string]any)
	}
	for name, change := range map[string]func(map[string]any){
		"wrong tool":        func(s map[string]any) { obj(s, "metadata", "toolCall")["name"] = "other" },
		"running":           func(s map[string]any) { s["status"] = "CORTEX_STEP_STATUS_RUNNING" },
		"other tool source": func(s map[string]any) { obj(s, "metadata")["toolSource"] = "CORTEX_COMPONENT_SOURCE_CUSTOMIZATION" },
		"no tool source":    func(s map[string]any) { delete(obj(s, "metadata"), "toolSource") },
		"other history":     func(s map[string]any) { delete(obj(s, "metadata"), "internalMetadata") },
		"extra step field":  func(s map[string]any) { s["error"] = map[string]any{"shortError": "x", "fullError": "x"} },
		"unrepeated argument": func(s map[string]any) {
			obj(s, "metadata", "toolCall")["argumentsJson"] = `{"query":"other","domain":"example.org"}`
		},
		"extra argument": func(s map[string]any) { setArgument(s, "toolSummary", "Searching", json.RawMessage(`"Searching"`)) },
		"empty domain": func(s map[string]any) {
			setArgument(s, "domain", "", json.RawMessage(`""`))
			delete(search(s), "domain")
			obj(s, "generic", "result", "stepRenderInfo")["titleParts"].([]any)[0] = map[string]any{"text": ""}
		},
		"payload query":         func(s map[string]any) { search(s)["query"] = "other" },
		"payload domain":        func(s map[string]any) { search(s)["domain"] = "example.com" },
		"payload has no domain": func(s map[string]any) { delete(search(s), "domain") },
		"empty summary": func(s map[string]any) {
			search(s)["summary"] = ""
			result(s)["result"] = strings.Replace(result(s)["result"].(string), search1526Summary, "", 1)
		},
		"no provider": func(s map[string]any) { delete(search(s), "thirdPartyConfig") },
		"other provider": func(s map[string]any) {
			search(s)["thirdPartyConfig"] = map[string]any{"provider": "THIRD_PARTY_WEB_SEARCH_PROVIDER_UNSPECIFIED"}
		},
		"document ID not URL":  func(s map[string]any) { document(s)["documentId"] = "1" },
		"empty document title": func(s map[string]any) { document(s)["title"] = "" },
		"empty document URL":   func(s map[string]any) { document(s)["url"] = ""; document(s)["documentId"] = "" },
		"extra document field": func(s map[string]any) { document(s)["text"] = "content" },
		"result metadata":      func(s map[string]any) { result(s)["metadata"] = map[string]any{"future": "x"} },
		"no output link":       func(s map[string]any) { delete(result(s), "fullOutputUri") },
		"output of other step": func(s map[string]any) {
			result(s)["fullOutputUri"] = strings.Replace(search1526Output, "/steps/7/", "/steps/8/", 1)
		},
		"output of other conversation": func(s map[string]any) {
			result(s)["fullOutputUri"] = strings.Replace(search1526Output, search1526Conversation, "00000000-0000-4000-8000-000000000002", 1)
		},
		"output not a file": func(s map[string]any) {
			result(s)["fullOutputUri"] = strings.Replace(search1526Output, "file://", "https://", 1)
		},
		"output path not clean": func(s map[string]any) {
			result(s)["fullOutputUri"] = strings.Replace(search1526Output, "/brain/", "/x/../brain/", 1)
		},
		"output of other name": func(s map[string]any) {
			result(s)["fullOutputUri"] = strings.Replace(search1526Output, "output.txt", "other.txt", 1)
		},
		"different summary text": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "second line", "other", 1)
		},
		"no redirect note": func(s map[string]any) {
			result(s)["result"] = strings.SplitN(result(s)["result"].(string), "\n\nNote:", 2)[0]
		},
		"short duration line": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "Duration: 12s", "Duration: 1s", 1)
			obj(s, "metadata")["completedAt"] = "2026-01-01T00:00:01.400Z"
		},
		"duration disagrees with run time": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "Duration: 12s", "Duration: 20s", 1)
		},
		"run time without duration line": func(s map[string]any) { obj(s, "metadata")["completedAt"] = "2026-01-01T00:00:14.400Z" },
		"long search without duration line": func(s map[string]any) {
			result(s)["result"] = strings.TrimPrefix(result(s)["result"].(string), "Duration: 12s\n")
		},
		"short search without completion time": func(s map[string]any) {
			result(s)["result"] = strings.TrimPrefix(result(s)["result"].(string), "Duration: 12s\n")
			delete(obj(s, "metadata"), "completedAt")
		},
		"short search without start time": func(s map[string]any) {
			result(s)["result"] = strings.TrimPrefix(result(s)["result"].(string), "Duration: 12s\n")
			obj(s, "metadata")["completedAt"] = "2026-01-01T00:00:03.500Z"
			delete(obj(s, "metadata"), "startedAt")
		},
		"short search without either time": func(s map[string]any) {
			result(s)["result"] = strings.TrimPrefix(result(s)["result"].(string), "Duration: 12s\n")
			delete(obj(s, "metadata"), "startedAt")
			delete(obj(s, "metadata"), "completedAt")
		},
		"long search without either time": func(s map[string]any) {
			delete(obj(s, "metadata"), "startedAt")
			delete(obj(s, "metadata"), "completedAt")
		},
		"short search completed before it started": func(s map[string]any) {
			result(s)["result"] = strings.TrimPrefix(result(s)["result"].(string), "Duration: 12s\n")
			obj(s, "metadata")["completedAt"] = "2025-12-31T23:59:59Z"
		},
		"no completion time": func(s map[string]any) { delete(obj(s, "metadata"), "completedAt") },
		"no start time":      func(s map[string]any) { delete(obj(s, "metadata"), "startedAt") },
		"padded duration": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "12s", "012s", 1)
		},
		"fractional duration": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "12s", "12.4s", 1)
		},
		"duration in minutes": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "12s", "0m12s", 1)
		},
		"unparsed duration": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "12s", "soon", 1)
		},
		"negative duration": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "12s", "-12s", 1)
		},
		"empty duration": func(s map[string]any) {
			result(s)["result"] = strings.Replace(result(s)["result"].(string), "12s", "", 1)
		},
		"two duration lines": func(s map[string]any) { result(s)["result"] = "Duration: 1s\n" + result(s)["result"].(string) },
		"running title":      func(s map[string]any) { obj(s, "generic", "result", "stepRenderInfo")["titlePrefix"] = "Searching" },
		"other icon":         func(s map[string]any) { obj(s, "generic", "result", "stepRenderInfo")["icon"] = "globe" },
		"other aggregation":  func(s map[string]any) { obj(s, "generic", "result", "stepRenderInfo")["aggregationKey"] = "other" },
		"title without domain": func(s map[string]any) {
			obj(s, "generic", "result", "stepRenderInfo")["titleParts"] = []any{map[string]any{"text": search1526Query}}
		},
		"title names other query": func(s map[string]any) {
			obj(s, "generic", "result", "stepRenderInfo")["titleParts"].([]any)[2] = map[string]any{"text": "other"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireSearch1526Refused(t, mutateJSON158(t, raw, change), shown)
		})
	}
}

// The timestamped ACP and desktop rule is not loosened: a timestamped search
// with no documents is still refused.
func TestSearchWeb1518StillRequiresDocuments(t *testing.T) {
	raw := mutateJSON158(t, search1518Full, func(step map[string]any) {
		delete(obj(step, "generic", "result", "payload"), "webDocuments")
	})
	shown := mutateJSON158(t, search1518Shown, func(step map[string]any) {
		delete(obj(step, "searchWeb"), "webDocuments")
	})
	requireSearch1526Refused(t, raw, shown)
}

func search1526FailedPair(t *testing.T) (string, string) {
	t.Helper()
	return search1526FailedPairFor(t, "")
}

// search1526FailedPairFor returns a failed CLI search, filtered by domain
// when it is not empty.
func search1526FailedPairFor(t *testing.T, domain string) (string, string) {
	t.Helper()
	args := map[string]string{"query": search1526Query}
	parts := []any{map[string]any{"text": search1526Query}}
	shown := map[string]any{"query": search1526Query, "searchType": "SEARCH_WEB_TYPE_WEB"}
	if domain != "" {
		args["domain"] = domain
		shown["domain"] = domain
		parts = []any{map[string]any{"text": domain}, map[string]any{"text": "for"}, parts[0]}
	}
	failure := map[string]any{"shortError": "no summary returned from GenerateContent", "fullError": "no summary returned from GenerateContent"}
	raw := search1526Trajectory(t, map[string]any{
		"type":     "CORTEX_STEP_TYPE_GENERIC",
		"status":   "CORTEX_STEP_STATUS_ERROR",
		"metadata": search1526Metadata(t, args, "CORTEX_STEP_STATUS_ERROR", "2026-01-01T00:00:04.900Z"),
		"error":    failure,
		"generic": map[string]any{"args": args, "result": map[string]any{"stepRenderInfo": map[string]any{
			"titlePrefix": "Searching", "icon": "search", "aggregationKey": "web", "titleParts": parts,
		}}},
	})
	presented := search1526Trajectory(t, map[string]any{
		"type":      "CORTEX_STEP_TYPE_SEARCH_WEB",
		"status":    "CORTEX_STEP_STATUS_ERROR",
		"metadata":  search1526Metadata(t, args, "CORTEX_STEP_STATUS_ERROR", "2026-01-01T00:00:04.900Z"),
		"error":     failure,
		"searchWeb": shown,
	})
	return raw, presented
}

func TestFailedSearchWeb1526(t *testing.T) {
	raw, shown := search1526FailedPair(t)
	requireSearch1526Verified(t, raw, shown)
	source := snapshot1216(t, raw)
	for name, change := range map[string]func(map[string]any){
		"query":       func(s map[string]any) { obj(s, "searchWeb")["query"] = "other" },
		"no query":    func(s map[string]any) { delete(obj(s, "searchWeb"), "query") },
		"search type": func(s map[string]any) { delete(obj(s, "searchWeb"), "searchType") },
		"error":       func(s map[string]any) { obj(s, "error")["fullError"] = "other" },
		"no error":    func(s map[string]any) { delete(s, "error") },
		"status":      func(s map[string]any) { s["status"] = "CORTEX_STEP_STATUS_DONE" },
		"summary":     func(s map[string]any) { obj(s, "searchWeb")["summary"] = "invented" },
	} {
		t.Run("presented "+name, func(t *testing.T) {
			require1216(t, source, raw, mutateJSON158(t, shown, change), Incomplete)
		})
	}
}

func TestFailedSearchWeb1526RefusesUnobservedSavedValues(t *testing.T) {
	raw, shown := search1526FailedPair(t)
	render := func(s map[string]any) map[string]any { return obj(s, "generic", "result", "stepRenderInfo") }
	for name, change := range map[string]func(map[string]any){
		"other error": func(s map[string]any) { s["error"] = map[string]any{"shortError": "timeout", "fullError": "timeout"} },
		"error texts differ": func(s map[string]any) {
			obj(s, "error")["fullError"] = "no summary returned from GenerateContent: detail"
		},
		"no error":          func(s map[string]any) { delete(s, "error") },
		"other history":     func(s map[string]any) { delete(obj(s, "metadata"), "internalMetadata") },
		"other tool source": func(s map[string]any) { delete(obj(s, "metadata"), "toolSource") },
		"domain without title": func(s map[string]any) {
			setArgument(s, "domain", "example.org", json.RawMessage(`"example.org"`))
		},
		"unrepeated argument": func(s map[string]any) { obj(s, "metadata", "toolCall")["argumentsJson"] = `{"query":"other"}` },
		"result text":         func(s map[string]any) { obj(s, "generic", "result")["result"] = "partial" },
		"output link":         func(s map[string]any) { obj(s, "generic", "result")["fullOutputUri"] = search1526Output },
		"completed title":     func(s map[string]any) { render(s)["titlePrefix"] = "Searched" },
		"title names other query": func(s map[string]any) {
			render(s)["titleParts"] = []any{map[string]any{"text": "other"}}
		},
		"no title": func(s map[string]any) { delete(obj(s, "generic", "result"), "stepRenderInfo") },
	} {
		t.Run(name, func(t *testing.T) {
			requireSearch1526Refused(t, mutateJSON158(t, raw, change), shown)
		})
	}
}

// The profile changes for agy-reader#vmek, so conversations held for a CLI
// search are checked again and an attestation minted under the previous
// profile does not cover them.
func TestSearchWeb1526InvalidatesPreviousProfile(t *testing.T) {
	previous := strings.SplitN(Profile, "-clisearch1526", 2)[0]
	if previous == Profile || !strings.HasSuffix(Profile, "-savedshapes5rmg1xmt-clisearch1526") {
		t.Fatal("profile does not append clisearch1526")
	}
	raw, shown := search1526Pair(t, search1526Shape{documents: true})
	failedRaw, failedShown := search1526FailedPair(t)
	for name, pair := range map[string][2]string{"completed": {raw, shown}, "failed": {failedRaw, failedShown}} {
		t.Run(name, func(t *testing.T) {
			s := snapshot1216(t, pair[0])
			a, r := s.VerifyResponses([]byte(pair[0]), []byte(pair[1]))
			if r.State != Verified {
				t.Fatal(r)
			}
			a.Profile = previous
			if r := s.CheckAttestation([]byte(pair[1]), a); r.State != Unknown {
				t.Fatalf("previous profile accepted: %+v", r)
			}
		})
	}
}

// The retained tool call must give the query and domain as JSON strings, as
// every saved search did (review finding rv-81b2.2). The wrapper keeps every
// argument as text, so the boolean true would otherwise match the text "true".
func TestSearchWeb1526RetainedArgumentsAreStrings(t *testing.T) {
	completed, completedShown := search1526Pair(t, search1526Shape{domain: "example.org", documents: true})
	failed, failedShown := search1526FailedPair(t)
	for name, tc := range map[string]struct {
		raw, shown string
		call       string
	}{
		"completed query":   {completed, completedShown, `{"domain":"example.org","query":true}`},
		"completed domain":  {completed, completedShown, `{"domain":true,"query":"true"}`},
		"failed query":      {failed, failedShown, `{"query":true}`},
		"timestamped query": {search1518Full, search1518Shown, `{"query":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			// Every saved and presented copy of the query, and of the domain
			// when the case changes it, holds the text "true".
			text := func(raw string) string {
				raw = strings.ReplaceAll(raw, strings.Trim(strconv.Quote(search1526Query), `"`), "true")
				raw = strings.ReplaceAll(raw, "fixture query", "true")
				if strings.Contains(tc.call, `"domain":true`) {
					raw = strings.ReplaceAll(raw, "example.org", "true")
				}
				return raw
			}
			raw, shown := text(tc.raw), text(tc.shown)
			typed := strings.ReplaceAll(tc.call, ":true", `:"true"`)
			withCall := func(doc, call string) string {
				return mutateJSON158(t, doc, func(step map[string]any) {
					obj(step, "metadata", "toolCall")["argumentsJson"] = call
				})
			}
			requireSearch1526Verified(t, withCall(raw, typed), withCall(shown, typed))
			requireSearch1526Refused(t, withCall(raw, tc.call), withCall(shown, tc.call))
		})
	}
}

// search1526LiteralPair is a filtered search whose query and domain texts are
// JSON literals, "true" and "1", so that a retained call could give either as
// a boolean or a number of the same text.
func search1526LiteralPair(t *testing.T) (string, string) {
	t.Helper()
	raw, shown := search1526Pair(t, search1526Shape{domain: "example.org", documents: true})
	literal := func(doc string) string {
		doc = strings.ReplaceAll(doc, strings.Trim(strconv.Quote(search1526Query), `"`), "true")
		doc = strings.ReplaceAll(doc, "example.org", "1")
		return mutateJSON158(t, doc, func(step map[string]any) {
			obj(step, "metadata", "toolCall")["argumentsJson"] = `{"domain":"1","query":"true"}`
		})
	}
	return literal(raw), literal(shown)
}

// Without a duration line the saved run time must be under 11 seconds: the
// line's one-second tolerance on the 10-second threshold (review rv-zeph.1).
func TestSearchWeb1526RunTimeWithoutDurationLine(t *testing.T) {
	raw, shown := search1526Pair(t, search1526Shape{documents: true})
	for completedAt, verified := range map[string]bool{
		"2026-01-01T00:00:00Z":     true,
		"2026-01-01T00:00:10.900Z": true,
		"2026-01-01T00:00:11Z":     false,
	} {
		t.Run(completedAt, func(t *testing.T) {
			at := func(doc string) string {
				return mutateJSON158(t, doc, func(step map[string]any) { obj(step, "metadata")["completedAt"] = completedAt })
			}
			if verified {
				requireSearch1526Verified(t, at(raw), at(shown))
			} else {
				requireSearch1526Refused(t, at(raw), at(shown))
			}
		})
	}
}

// A wrapper can embed the native step agy presents (gemini_coder.Step). The
// embedded step's retained call must give the query as a string too, even
// when the outer call does (review rv-zeph.2).
func TestSearchWeb1526EmbeddedNativeCallIsTyped(t *testing.T) {
	raw, shown := search1526FailedPair(t)
	literal := func(doc string) string {
		return strings.ReplaceAll(doc, strings.Trim(strconv.Quote(search1526Query), `"`), "true")
	}
	raw, shown = literal(raw), literal(shown)
	for call, verified := range map[string]bool{`{"query":"true"}`: true, `{"query":true}`: false} {
		t.Run(call, func(t *testing.T) {
			presented := mutateJSON158(t, shown, func(step map[string]any) {
				obj(step, "metadata", "toolCall")["argumentsJson"] = call
			})
			var native map[string]any
			if err := json.Unmarshal([]byte(presented), &native); err != nil {
				t.Fatal(err)
			}
			embedded := native["steps"].([]any)[0].(map[string]any)
			embedded["@type"] = "type.googleapis.com/gemini_coder.Step"
			saved := mutateJSON158(t, raw, func(step map[string]any) {
				obj(step, "metadata", "toolCall")["argumentsJson"] = `{"query":"true"}`
				obj(step, "generic")["result"] = map[string]any{"payload": embedded}
			})
			source := snapshot1216(t, saved)
			_, r := source.VerifyResponses([]byte(saved), []byte(presented))
			_, err := source.OfflineJSON()
			if verified != (r.State == Verified) || verified != (err == nil) {
				t.Fatalf("call %s: %+v, offline error %v", call, r, err)
			}
		})
	}
}

// agy 1.5.28 saved a failed search with a domain filter: the title names the
// domain as a completed search's does, and the daemon presents the domain.
func TestFailedFilteredSearchWeb1526(t *testing.T) {
	raw, shown := search1526FailedPairFor(t, "example.org")
	requireSearch1526Verified(t, raw, shown)
	source := snapshot1216(t, raw)
	require1216(t, source, raw, replace1216(t, shown, `"domain":"example.org"`, `"domain":"example.com"`), Incomplete)
	require1216(t, source, raw, mutateJSON158(t, shown, func(s map[string]any) { delete(obj(s, "searchWeb"), "domain") }), Incomplete)
	render := func(s map[string]any) map[string]any { return obj(s, "generic", "result", "stepRenderInfo") }
	for name, change := range map[string]func(map[string]any){
		"empty domain": func(s map[string]any) {
			setArgument(s, "domain", "", json.RawMessage(`""`))
			render(s)["titleParts"].([]any)[0] = map[string]any{"text": ""}
		},
		"title without domain": func(s map[string]any) {
			render(s)["titleParts"] = []any{map[string]any{"text": search1526Query}}
		},
		"title names other domain": func(s map[string]any) {
			render(s)["titleParts"].([]any)[0] = map[string]any{"text": "example.com"}
		},
		"unrepeated domain": func(s map[string]any) {
			obj(s, "metadata", "toolCall")["argumentsJson"] = `{"domain":"example.com","query":` + strconv.Quote(search1526Query) + `}`
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireSearch1526Refused(t, mutateJSON158(t, raw, change), shown)
		})
	}
}
