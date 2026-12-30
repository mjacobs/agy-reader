package completeness

import (
	"encoding/json"
	"strings"
	"testing"
)

const unknownPostMessageText166 = "unknown tool: \"post_message\" — check spelling"

func unknownPostMessage166Fixture(text string) string {
	call, _ := json.Marshal(map[string]any{"text": text})
	b, _ := json.Marshal(map[string]any{"cascadeId": "fixture", "metadata": map[string]any{}, "steps": []any{map[string]any{
		"type": "CORTEX_STEP_TYPE_GENERIC", "status": "CORTEX_STEP_STATUS_INVALID",
		"metadata": map[string]any{
			"internalMetadata": map[string]any{"statusTransitions": []any{
				map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_PENDING"},
				map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_INVALID"},
			}},
			"toolCall": map[string]any{"name": "post_message", "argumentsJson": string(call)},
		},
		"error":   map[string]any{"shortError": unknownPostMessageText166, "fullError": unknownPostMessageText166},
		"generic": map[string]any{"args": map[string]any{"text": text}},
	}}})
	return string(b)
}

func TestSwarmWait166OptionalSince(t *testing.T) {
	for _, args := range []map[string]any{
		{},
		{"mentions_only": true},
		{"mentions_only": false},
	} {
		raw := swarm155Pair("swarm_wait", args)
		s := snapshot1216(t, raw)
		require1216(t, s, raw, raw, Verified)
		offline, err := s.OfflineJSON()
		if err != nil {
			t.Fatal(err)
		}
		require1216(t, s, raw, string(offline), Verified)
		require1216(t, s, raw, strings.Replace(raw, "fixture result", "changed result", 1), Incomplete)
	}
	// String-typed mentions_only, invalid values, extra args, wrong status, and missing argumentsJson stay refused.
	for name, change := range map[string]func(map[string]any){
		"string true": func(x map[string]any) {
			obj(x, "generic")["args"] = map[string]any{"mentions_only": "true"}
			obj(x, "metadata", "toolCall")["argumentsJson"] = `{"mentions_only":"true"}`
		},
		"string false": func(x map[string]any) {
			obj(x, "generic")["args"] = map[string]any{"mentions_only": "false"}
			obj(x, "metadata", "toolCall")["argumentsJson"] = `{"mentions_only":"false"}`
		},
		"invalid mentions_only": func(x map[string]any) {
			obj(x, "generic")["args"] = map[string]any{"mentions_only": "yes"}
			obj(x, "metadata", "toolCall")["argumentsJson"] = `{"mentions_only":"yes"}`
		},
		"extra arg": func(x map[string]any) {
			obj(x, "generic")["args"] = map[string]any{"mentions_only": "true", "extra": "1"}
			obj(x, "metadata", "toolCall")["argumentsJson"] = `{"mentions_only":true,"extra":"1"}`
		},
		"missing argumentsJson": func(x map[string]any) {
			delete(obj(x, "metadata", "toolCall"), "argumentsJson")
		},
		"error status": func(x map[string]any) {
			x["status"] = "CORTEX_STEP_STATUS_ERROR"
		},
	} {
		t.Run(name, func(t *testing.T) {
			base := swarm155Pair("swarm_wait", map[string]any{"mentions_only": true})
			bad := (denied1412Case{}).editStep(t, base, change)
			require1216(t, snapshot1216(t, bad), bad, bad, Unknown)
		})
	}
}

func TestUnknownPostMessage166(t *testing.T) {
	raw := unknownPostMessage166Fixture("@worker-a start")
	s := snapshot1216(t, raw)
	require1216(t, s, raw, raw, Verified)
	export, err := s.OfflineJSON()
	if err != nil {
		t.Fatal(err)
	}
	require1216(t, s, raw, string(export), Verified)
}

func TestUnknownPostMessage166Refusals(t *testing.T) {
	args := func(stored map[string]any, call string) func(map[string]any) {
		return func(x map[string]any) {
			obj(x, "generic")["args"] = stored
			obj(x, "metadata", "toolCall")["argumentsJson"] = call
		}
	}
	errorText := func(short, full string) func(map[string]any) {
		return func(x map[string]any) { x["error"] = map[string]any{"shortError": short, "fullError": full} }
	}
	both := func(text string) func(map[string]any) { return errorText(text, text) }
	status := func(name string) func(map[string]any) {
		return func(x map[string]any) { x["status"] = "CORTEX_STEP_STATUS_" + name }
	}
	history := func(names ...string) func(map[string]any) {
		return func(x map[string]any) {
			list := []any{}
			for _, name := range names {
				list = append(list, map[string]any{"updatedStatus": "CORTEX_STEP_STATUS_" + name})
			}
			obj(x, "metadata", "internalMetadata")["statusTransitions"] = list
		}
	}
	base := unknownPostMessage166Fixture("@worker-a start")
	for name, change := range map[string]func(map[string]any){
		"other text":        both("board is unavailable"),
		"prefix":            both("error: " + unknownPostMessageText166),
		"suffix":            both(unknownPostMessageText166 + "."),
		"short differs":     errorText("error: "+unknownPostMessageText166, unknownPostMessageText166),
		"full differs":      errorText(unknownPostMessageText166, unknownPostMessageText166+"."),
		"error status":      status("ERROR"),
		"done status":       status("DONE"),
		"canceled status":   status("CANCELED"),
		"short history":     history("INVALID"),
		"ran":               history("PENDING", "RUNNING", "INVALID"),
		"empty result":      func(x map[string]any) { obj(x, "generic")["result"] = map[string]any{} },
		"result":            func(x map[string]any) { obj(x, "generic")["result"] = map[string]any{"result": "posted"} },
		"extra step field":  func(x map[string]any) { x["taskDetails"] = map[string]any{"id": "unexpected"} },
		"empty text":        args(map[string]any{"text": ""}, `{"text":""}`),
		"number text":       args(map[string]any{"text": "1"}, `{"text":1}`),
		"bool text":         args(map[string]any{"text": "true"}, `{"text":true}`),
		"extra argument":    args(map[string]any{"text": "hi", "extra": "1"}, `{"text":"hi","extra":"1"}`),
		"missing stored":    args(map[string]any{}, `{"text":"hi"}`),
		"missing call":      args(map[string]any{"text": "hi"}, `{}`),
		"argument differs":  args(map[string]any{"text": "hi"}, `{"text":"bye"}`),
		"repeated argument": args(map[string]any{"text": "hi"}, `{"text":"old","text":"hi"}`),
		"swarm_wait tool": func(x map[string]any) {
			obj(x, "metadata", "toolCall")["name"] = "swarm_wait"
			both(strings.Replace(unknownPostMessageText166, "post_message", "swarm_wait", 1))(x)
		},
	} {
		t.Run(name, func(t *testing.T) {
			edit := func() string { return (denied1412Case{}).editStep(t, base, change) }
			bad := snapshot1216(t, edit())
			require1216(t, bad, edit(), edit(), Unknown)
			if _, err := bad.OfflineJSON(); err == nil {
				t.Fatal("export accepted unsupported source")
			}
			good := snapshot1216(t, base)
			require1216(t, good, base, edit(), Incomplete)
			require1216(t, good, edit(), base, Incomplete)
		})
	}
}
