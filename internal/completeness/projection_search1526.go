package completeness

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// searchWebNote1518 ends every saved search_web result.
const searchWebNote1518 = "\n\nNote: Source URLs are HTTP redirects; check where they resolve if you need the direct link."

// searchWebFailure1526 is the only failure observed for a CLI search.
const searchWebFailure1526 = "no summary returned from GenerateContent"

// projectSearchWeb1526 qualifies a completed search_web step as agy 1.5.26 and
// 1.5.27 saved it in CLI conversations (agy-reader#vmek). Unlike the ACP and
// desktop searches of projectSearchWeb1518, the result text has no timestamp
// lines: it opens with the search sentence, or with a "Duration: 12s" line for
// a search that ran 10 seconds or longer (searchDurationBody1526); without
// it, the saved run time must be under 11 seconds. A completed
// search may return no web
// documents, and it may carry a domain filter, which the saved title repeats.
// Each observed step used the built-in Gemini provider, the transitions
// PENDING, RUNNING and DONE, document IDs equal to their URLs, and an output
// file under brain/<conversation>/.system_generated/steps/<step index>/. Any
// other wrapper, argument, payload field or result text stays unsupported.
func projectSearchWeb1526(step, generic, result, payload protoreflect.Message) (proto.Message, error) {
	unsupported := errors.New("unsupported search_web projection")
	query, _ := genericArg(generic, "query")
	domain, filtered := genericArg(generic, "domain")
	wantedParts := []string{query}
	argsMatch := exactGenericArgs(step, generic, "query")
	if filtered {
		wantedParts = []string{domain, "for", query}
		argsMatch = domain != "" && exactGenericArgs(step, generic, "query", "domain")
	}
	if genericToolName(step) != "search_web" || statusName(step) != "CORTEX_STEP_STATUS_DONE" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic")) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_DONE") ||
		!onlyFields(generic, fieldSet("args", "result")) ||
		!onlyFields(result, fieldSet("result", "payload", "full_output_uri", "step_render_info")) ||
		query == "" || !argsMatch || !searchOutputURI1526(step, tool143Get(result, "full_output_uri").String()) {
		return nil, unsupported
	}
	decoded, err := decode("exa.cortex.core.tools.SearchWeb", tool143Get(payload, "value").Bytes())
	if err != nil {
		return nil, err
	}
	search := decoded.ProtoReflect()
	summary := tool143Get(search, "summary").String()
	provider := tool143Get(search, "third_party_config").Message()
	documents := tool143Get(search, "web_documents").List()
	if !onlyFields(search, fieldSet("query", "web_documents", "summary", "third_party_config", "domain")) ||
		tool143Get(search, "query").String() != query || tool143Get(search, "domain").String() != domain || summary == "" ||
		!onlyFields(provider, fieldSet("provider")) ||
		enumName(provider, provider.Descriptor().Fields().ByName("provider")) != "THIRD_PARTY_WEB_SEARCH_PROVIDER_GEMINI" {
		return nil, unsupported
	}
	for i := 0; i < documents.Len(); i++ {
		document := documents.Get(i).Message()
		url := tool143Get(document, "url").String()
		if !onlyFields(document, fieldSet("document_id", "url", "title")) ||
			url == "" || tool143Get(document, "document_id").String() != url || tool143Get(document, "title").String() == "" {
			return nil, unsupported
		}
	}
	text := tool143Get(result, "result").String()
	if strings.HasPrefix(text, "Duration: ") {
		body, ok := searchDurationBody1526(step, text)
		if !ok {
			return nil, unsupported
		}
		text = body
	} else if ran, ok := searchRunTime1526(step); !ok || ran >= 11*time.Second {
		// Without the line, the search ran under 10 seconds, give or take
		// the line's one-second tolerance (review rv-zeph.1).
		return nil, unsupported
	}
	if text != "The search for \""+query+"\" returned the following summary:\n"+summary+searchWebNote1518 ||
		!searchRender1526(tool143Get(result, "step_render_info").Message(), "Searched", wantedParts) {
		return nil, unsupported
	}

	out := proto.Clone(step.Interface())
	native := tool143Native(out.ProtoReflect(), "SEARCH_WEB", "search_web")
	tool143Copy(native, search, "query", "web_documents", "summary", "third_party_config", "domain")
	setSearchWebType(native)
	return out, nil
}

// projectFailedSearchWeb1526 qualifies the failed CLI search observed twice in
// agy 1.5.26 and once, with a domain filter, in agy 1.5.28 (agy-reader#vmek):
// no payload or output, a title still reading "Searching" with the same parts
// as a completed search, and the outer error "no summary returned from
// GenerateContent". The daemon presents a SEARCH_WEB step with the query, any
// domain, the web search type and the saved error. Another error or any other
// saved field was not observed and stays unsupported.
func projectFailedSearchWeb1526(step, generic, result protoreflect.Message) (proto.Message, error) {
	query, _ := genericArg(generic, "query")
	domain, filtered := genericArg(generic, "domain")
	wantedParts := []string{query}
	argsMatch := exactGenericArgs(step, generic, "query")
	if filtered {
		wantedParts = []string{domain, "for", query}
		argsMatch = domain != "" && exactGenericArgs(step, generic, "query", "domain")
	}
	if genericToolName(step) != "search_web" || statusName(step) != "CORTEX_STEP_STATUS_ERROR" ||
		!onlyFields(step, fieldSet("type", "status", "metadata", "generic", "error")) ||
		!historicalToolSource(step, "CORTEX_COMPONENT_SOURCE_BUILTIN") ||
		!historicalTransitions(step, "CORTEX_STEP_STATUS_PENDING", "CORTEX_STEP_STATUS_RUNNING", "CORTEX_STEP_STATUS_ERROR") ||
		!exactHistoricalError(step, searchWebFailure1526) ||
		!onlyFields(generic, fieldSet("args", "result")) || !onlyFields(result, fieldSet("step_render_info")) ||
		query == "" || !argsMatch ||
		!searchRender1526(tool143Get(result, "step_render_info").Message(), "Searching", wantedParts) {
		return nil, errors.New("unsupported failed search_web")
	}
	out := proto.Clone(step.Interface())
	native := tool143Native(out.ProtoReflect(), "SEARCH_WEB", "search_web")
	tool143Set(native, "query", protoreflect.ValueOfString(query))
	if filtered {
		tool143Set(native, "domain", protoreflect.ValueOfString(domain))
	}
	setSearchWebType(native)
	return out, nil
}

func setSearchWebType(native protoreflect.Message) {
	kind := native.Descriptor().Fields().ByName("search_type")
	native.Set(kind, protoreflect.ValueOfEnum(kind.Enum().Values().ByName("SEARCH_WEB_TYPE_WEB").Number()))
}

// searchRender1526 requires the saved search title: the prefix, the search
// icon, the web aggregation key and exactly the wanted text parts.
func searchRender1526(render protoreflect.Message, prefix string, wanted []string) bool {
	parts := tool143Get(render, "title_parts").List()
	if !onlyFields(render, fieldSet("title_prefix", "icon", "aggregation_key", "title_parts")) ||
		tool143Get(render, "title_prefix").String() != prefix || tool143Get(render, "icon").String() != "search" ||
		tool143Get(render, "aggregation_key").String() != "web" || parts.Len() != len(wanted) {
		return false
	}
	for i, text := range wanted {
		part := parts.Get(i).Message()
		if !onlyFields(part, fieldSet("text")) || tool143Get(part, "text").String() != text {
			return false
		}
	}
	return true
}

// searchOutputURI1526 accepts the output file a CLI search saved: a file URI
// whose clean absolute path ends in
// brain/<conversation>/.system_generated/steps/<step index>/output.txt, both
// taken from the step's own source trajectory record.
func searchOutputURI1526(step protoreflect.Message, link string) bool {
	source := tool143Get(tool143Get(step, "metadata").Message(), "source_trajectory_step_info").Message()
	conversation := tool143Get(source, "cascade_id").String()
	index := strconv.FormatUint(tool143Get(source, "step_index").Uint(), 10)
	path, ok := strings.CutPrefix(link, "file://")
	return ok && verbatimURIPath(path) && workflowTaskConversation1526.MatchString(conversation) &&
		strings.HasSuffix(path, "/brain/"+conversation+"/.system_generated/steps/"+index+"/output.txt")
}

// searchDurationBody1526 strips the "Duration: 12s" line that opens the result
// of a CLI search that ran 10 seconds or longer. Each observed line gave whole
// seconds, at least 10, within half a second of the time between the step's
// saved start and completion (review finding rv-81b2.3). Require a canonical
// whole number of at least 10 seconds within one second of that time.
func searchDurationBody1526(step protoreflect.Message, text string) (string, bool) {
	line, rest, ok := strings.Cut(text, "\n")
	value, named := strings.CutPrefix(line, "Duration: ")
	digits, seconds := strings.CutSuffix(value, "s")
	n, err := strconv.ParseUint(digits, 10, 32)
	if !ok || !named || !seconds || err != nil || strconv.FormatUint(n, 10) != digits || n < 10 {
		return "", false
	}
	ran, timed := searchRunTime1526(step)
	if diff := ran - time.Duration(n)*time.Second; !timed || diff > time.Second || diff < -time.Second {
		return "", false
	}
	return rest, true
}

// searchRunTime1526 is the time between a step's saved start and completion.
// Both must be saved (two missing times would read as a zero-second run,
// review rv-pqrd.1), and the completion may not come first.
func searchRunTime1526(step protoreflect.Message) (time.Duration, bool) {
	metadata := tool143Get(step, "metadata").Message()
	fields := metadata.Descriptor().Fields()
	if !metadata.Has(fields.ByName("started_at")) || !metadata.Has(fields.ByName("completed_at")) {
		return 0, false
	}
	at := func(name protoreflect.Name) time.Time {
		m := tool143Get(metadata, name).Message()
		return time.Unix(tool143Get(m, "seconds").Int(), tool143Get(m, "nanos").Int())
	}
	ran := at("completed_at").Sub(at("started_at"))
	return ran, ran >= 0
}
