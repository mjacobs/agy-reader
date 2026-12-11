package daemon_test

import (
	"encoding/json"
	"testing"

	"github.com/mjacobs/agy-reader/internal/daemon"
)

// A trajectory read back from JSON keeps a step's searchWeb payload, and the
// typed view decodes every field the Markdown renderer shows.
func TestSearchWebPayloadSurvivesDecoding(t *testing.T) {
	const raw = `{"cascadeId":"c","steps":[{"type":"CORTEX_STEP_TYPE_SEARCH_WEB","searchWeb":` +
		`{"query":"q","domain":"d.example","summary":"s","searchType":2,` +
		`"webSearchUrl":"https://d.example/s","thirdPartyConfig":{"provider":"P"},` +
		`"webDocuments":[{"documentId":"i","url":"https://d.example/1","title":"t"}]}}]}`
	var trajectory daemon.Trajectory
	if err := json.Unmarshal([]byte(raw), &trajectory); err != nil {
		t.Fatal(err)
	}
	step := trajectory.Steps[0]
	if len(step.SearchWeb) == 0 {
		t.Fatal("the step's searchWeb payload was dropped")
	}
	w, err := step.SearchWebDetails()
	if err != nil {
		t.Fatal(err)
	}
	want := daemon.SearchWebDocument{DocumentID: "i", URL: "https://d.example/1", Title: "t"}
	if w.Query != "q" || w.Domain != "d.example" || w.Summary != "s" || w.SearchType != "2" ||
		w.WebSearchURL != "https://d.example/s" || w.ThirdPartyConfig.Provider != "P" ||
		len(w.WebDocuments) != 1 || w.WebDocuments[0] != want {
		t.Errorf("decoded %+v", w)
	}
}

func TestSearchWebDetailsRefusesMissingOrMistypedPayload(t *testing.T) {
	if _, err := (&daemon.Step{}).SearchWebDetails(); err == nil {
		t.Error("a step with no searchWeb payload decoded")
	}
	step := daemon.Step{SearchWeb: json.RawMessage(`{"query":5}`)}
	if _, err := step.SearchWebDetails(); err == nil {
		t.Error("a payload whose query is a number decoded")
	}
}
