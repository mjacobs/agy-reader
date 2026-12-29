package completeness

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	fileScheme165  = "file://"
	readPayload165 = "exa.cortex.core.tools.ReadFile"
)

// projectFileAddress165 covers a read_file, edit_file or write_file call whose Path
// is a file address such as "file:///home/me/my%20shot.png". agy opens the file
// that the address names. The ordinary response of a read shows the address as
// the model wrote it, while the saved media record names the decoded path.
//
// The rules for plain paths decide everything else. This one gives them a copy of
// the step that names the plain path, then puts the address and the original
// metadata back. It reports false when Path is not a file address.
func projectFileAddress165(step protoreflect.Message, offline bool) (proto.Message, error, bool) {
	tool := genericToolName(step)
	if tool != "read_file" && tool != "edit_file" && tool != "write_file" {
		return nil, nil, false
	}
	// A call rejected for its arguments is shown unchanged, whatever its path.
	if statusName(step) == "CORTEX_STEP_STATUS_INVALID" {
		return nil, nil, false
	}
	generic := tool143Get(step, "generic").Message()
	called, _ := calledArguments(step)
	address, ok := literalString(called["Path"])
	if !ok || !strings.HasPrefix(address, fileScheme165) || !argumentsPresented(generic, step) {
		return nil, nil, false
	}
	unsupported := errors.New("unsupported " + tool + " file address")
	path, ok := addressedPath165(address)
	// How agy shows an edited file whose address differs from the plain form was
	// not seen.
	if !ok || (tool != "read_file" && address != fileScheme165+path) {
		return nil, unsupported, true
	}
	plain := proto.Clone(step.Interface()).ProtoReflect()
	if !nameByPath165(plain, called, address, path) {
		return nil, unsupported, true
	}
	native, err := projectStep(plain, offline)
	if err != nil {
		return nil, err, true
	}
	if native == nil {
		return nil, unsupported, true
	}
	shown := native.ProtoReflect()
	tool143Set(shown, "metadata", tool143Get(step, "metadata"))
	if tool == "read_file" {
		view := tool143Get(shown, "view_file").Message()
		if tool143Get(view, "absolute_path_uri").String() != fileScheme165+path {
			return nil, unsupported, true
		}
		tool143Set(tool143Mutable(shown, "view_file"), "absolute_path_uri", protoreflect.ValueOfString(address))
	}
	return native, nil, true
}

// addressedPath165 returns the plain path a file address names. The host is empty
// or "localhost". A query or fragment has no meaning for a file and is refused.
func addressedPath165(address string) (string, bool) {
	rest := strings.TrimPrefix(strings.TrimPrefix(address, fileScheme165), "localhost")
	path, err := url.PathUnescape(rest)
	return path, err == nil && strings.HasPrefix(rest, "/") && !strings.ContainsAny(rest, "?#") && verbatimURIPath(path)
}

// nameByPath165 replaces the address with the plain path in a copied step: in both
// records of the arguments and in the result of a read, which repeats the address.
// An edit's result already names the plain path.
func nameByPath165(step protoreflect.Message, called map[string]json.RawMessage, address, path string) bool {
	quoted, err := json.Marshal(path)
	if err != nil {
		return false
	}
	called["Path"] = quoted
	arguments, err := json.Marshal(called)
	if err != nil {
		return false
	}
	call := tool143Mutable(tool143Mutable(step, "metadata"), "tool_call")
	tool143Set(call, "arguments_json", protoreflect.ValueOfString(string(arguments)))
	generic := tool143Mutable(step, "generic")
	generic.Mutable(generic.Descriptor().Fields().ByName("args")).Map().Set(protoreflect.ValueOfString("Path").MapKey(), protoreflect.ValueOfString(path))
	payload := tool143Get(tool143Get(generic, "result").Message(), "payload").Message()
	if tool143Get(payload, "type_url").String() != "type.googleapis.com/"+readPayload165 {
		return true
	}
	read, err := decode(readPayload165, tool143Get(payload, "value").Bytes())
	if err != nil || tool143Get(read.ProtoReflect(), "path").String() != address {
		return false
	}
	tool143Set(read.ProtoReflect(), "path", protoreflect.ValueOfString(path))
	value, err := proto.MarshalOptions{Deterministic: true}.Marshal(read)
	if err != nil {
		return false
	}
	tool143Set(tool143Mutable(tool143Mutable(generic, "result"), "payload"), "value", protoreflect.ValueOfBytes(value))
	return true
}
