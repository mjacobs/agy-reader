package completeness

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// Desktop 2.43.0 saves the size, dimensions and hash of each screenshot.
func TestWebview243ScreenshotDetails(t *testing.T) {
	details := func(size, hash string) func(object2401) {
		return func(x object2401) {
			item := item2401(obj(x, "generic", "result")["media"], 0)
			data, err := base64.StdEncoding.DecodeString(item["inlineData"].(string))
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			if size == "" {
				size = strconv.Itoa(len(data))
			}
			if hash == "" {
				hash = hex.EncodeToString(sum[:])
			}
			item["intrinsicMetadata"] = object2401{"sizeBytes": size, "widthPx": 8, "heightPx": 6, "sha256": hash}
		}
	}
	good := details("", "")
	full, shown := edit2401(t, desktop2401(t, "full", "script"), good), edit2401(t, desktop2401(t, "ordinary", "script"), good)
	s := snapshot1216(t, full)
	requireOfflineMatchesRPC(t, s, full, shown)
	options145RequireBoth(t, s, full, replace1216(t, full, `"widthPx":8`, `"widthPx":9`))
	for name, change := range map[string]func(object2401){
		"size": details("99999", ""), "hash": details("", strings.Repeat("0", 64)),
	} {
		if _, err := snapshot1216(t, edit2401(t, full, change)).OfflineJSON(); err == nil {
			t.Errorf("accepted a screenshot with another %s", name)
		}
	}
}

// Desktop 2.43.0 also saves the grant of a page visit approved once.
func TestWebview243VisitOnce(t *testing.T) {
	once := func(x object2401) {
		item2401(obj(x, "permissions")["permissionGrants"], 0)["scope"] = "PERMISSION_SCOPE_ONCE"
		obj(item2401(x["completedInteractions"], 0), "response")["permission"] = object2401{"allow": true, "scope": "PERMISSION_SCOPE_ONCE"}
	}
	full, shown := edit2401(t, desktop2401(t, "full", "visit"), once), edit2401(t, desktop2401(t, "ordinary", "visit"), once)
	requireOfflineMatchesRPC(t, snapshot1216(t, full), full, shown)
	for name, change := range map[string]func(object2401){
		"grant for longer": func(x object2401) {
			item2401(obj(x, "permissions")["permissionGrants"], 0)["scope"] = "PERMISSION_SCOPE_CONVERSATION"
		},
		"grant for another page": func(x object2401) {
			item2401(obj(x, "permissions")["permissionGrants"], 0)["target"] = "other.test"
		},
		"no grant": func(x object2401) { delete(x, "permissions") },
		"saved rule": func(x object2401) {
			obj(item2401(x["completedInteractions"], 0), "response", "permission")["persistGrants"] = object2401{"allow": []any{"execute_url(*)"}}
		},
	} {
		if _, err := snapshot1216(t, edit2401(t, full, change)).OfflineJSON(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// The model may leave is_multi_select out of a single-choice question.
func TestQuestion243WithoutSelectMode(t *testing.T) {
	without := func(from string) func(object2401) {
		return func(x object2401) {
			var asked []map[string]json.RawMessage
			if err := json.Unmarshal([]byte(obj(x, "generic", "args")["questions"].(string)), &asked); err != nil {
				t.Fatal(err)
			}
			removed := false
			for _, q := range asked {
				if string(q["is_multi_select"]) == from {
					delete(q, "is_multi_select")
					removed = true
				}
			}
			if !removed {
				t.Fatal("fixture has no such question")
			}
			text, _ := json.Marshal(asked)
			setArgument(x, "questions", string(text), text)
		}
	}
	full := edit2401(t, desktop2401(t, "full", "answered"), without("false"))
	call := func(x object2401) {
		var stored struct {
			Steps []struct{ Metadata json.RawMessage }
		}
		if err := json.Unmarshal([]byte(full), &stored); err != nil {
			t.Fatal(err)
		}
		var metadata any
		if err := json.Unmarshal(stored.Steps[0].Metadata, &metadata); err != nil {
			t.Fatal(err)
		}
		x["metadata"] = metadata
	}
	shown := edit2401(t, desktop2401(t, "ordinary", "answered"), call)
	requireOfflineMatchesRPC(t, snapshot1216(t, full), full, shown)
	multi := edit2401(t, desktop2401(t, "full", "answered"), without("true"))
	if _, err := snapshot1216(t, multi).OfflineJSON(); err == nil {
		t.Fatal("accepted a multiple-choice question the call did not ask for")
	}
}
