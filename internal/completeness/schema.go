// Package completeness compares a supported persisted trajectory with RPC data.
// An undecodable or unsupported source is unknown, never implicitly complete.
package completeness

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Profile identifies the independently checked SQLite/descriptor representation.
// It names the agy release and binary hash the descriptors were extracted from.
// The planner50 suffix adds the declared source-only CascadePlannerConfig field
// 50 (sourceonly.go). The permission2 suffix marks the stricter
// permission-record rule: a native RUN_COMMAND or VIEW_FILE step that carries a
// permission record under a wrapper without one is refused, where earlier
// profiles accepted it (permission1 did so for RUN_COMMAND alone). The prompt23
// suffix adds the declared source-only ChatMessagePrompt field 23 (prompt23.go)
// and a second kind of entry in an attestation's source-only record.
// The tools143 suffix adds the six qualified modern tool payload mappings.
// The combined tools143-permission1 suffix additionally refuses permission
// grants and completed interactions on those modern wrappers. This is separate
// from the historical native-Step permission1/permission2 rules above.
// The tools144 suffix adds qualified canceled background commands, modern
// subagent lists, inherited-workspace invocations and skill-file read markers,
// with the same permission restrictions. The skill1 suffix bound skill markers
// to the step executor's persisted enabled-skill registry; skill146 replaces it.
// The history2 suffix adds qualified historical generic wrappers, task input
// metadata and legacy failed-read skill registrations, preserving unmarked reads
// without enabled skill evidence that history1 unnecessarily refused;
// failedread146 replaces its failed-read skill rule.
// The ide225 suffix adds completed modern read permission records, zero byte
// offsets, and artifact file metadata qualified against IDE 2.25.0.
// The options145 suffix adds three agy 1.4.5 configuration fields to this
// historical descriptor base: browser auto-invoke, per-tool output overrides,
// and skip-plugin-logo. It does not enable unrelated newer definitions or BASH.
// Per-tool map entries are checked before protobuf decoding can discard bytes.
// The compaction146 suffix adds captured checkpoint requests (text and media),
// plus optional context-window and captured-media-token checkpoint settings.
// It also retains the kind-enablement map persisted by native 1.4.6 startup
// configuration, with strict map-wire checks and no source-only exemption.
// The skill146 suffix derives a modern read's skill marker from its stored path,
// as agy 1.4.6 does when it presents the read: the path ends in /SKILL.md.
// Executor registrations no longer decide it.
// The finish147 suffix adds the structured-result Finish payload and its
// qualified conversion to a native FINISH step, plus the missing-file read
// wrappers observed in the same capture.
// The replay147 suffix qualifies image reads and both complete historical and
// 1.4.7 command-wait presentations. No source-only declarations change.
// The failedread146 suffix replaces history2's registry rule for the skill
// marker of a failed legacy view_file with the skill146 path rule, as agy
// 1.4.6 viewFileFromArgs sets it. Executor registrations no longer decide it.
// The subagents148 suffix adds persisted subagent state and the captured
// single-child list/kill, rejected agent-definition, and artifact-overwrite
// presentations.
// The media149 suffix adds planner response media and generic structured result
// declarations. Unknown nested fields and unqualified structured-result
// projections remain unsupported. The tools149 suffix qualifies empty subagent
// lists and failed read presentations captured from agy 1.4.9.
// The sendmessage149 suffix adds completed native SendMessage payloads and
// their recipient metadata, plus rejected Priority calls presented unchanged,
// retaining the legacy payload-free behavior.
// The files1411 suffix adds the file-tool presentations captured from agy
// 1.4.11: write_file over an existing file (payload kind OVERWRITE), failed
// edit_file and write_file calls that keep only an error, and brain scratch
// files created without an Overwrite argument.
// The media1410 suffix accepts an image read whose result text names a PNG while
// the stored media is a JPEG, as agy 1.4.10 does after downscaling an image
// over 2000 pixels per side. A JPEG saved with a .png name needed no change.
// The parentmsgs1410 suffix adds the captured_parent_messages field to
// CortexStepCheckpoint, which agy 1.4.10 and later write when a subagent is
// compacted.
// The paths1410 suffix accepts clean, valid UTF-8 absolute paths without ASCII
// control characters or backslashes in modern Path-based file tool projections
// (ReadFile, FileEdit, image read_file, failed read_file, and failed
// edit_file/write_file), matching the verbatim "file://" + path presentation
// captured natively on agy 1.4.12.
// The denied1412 suffix accepts the hook-denied read_file and manage_task and
// the late manage_task kill captured natively on agy 1.4.12 (agy-reader#gs51).
// The cwd1412 suffix accepts a run_command that agy 1.4.12 rejected for its Cwd
// argument, presented unchanged (agy-reader#qw3t).
// The unrun1412 suffix accepts an agy 1.4.12 run_command without Cwd that was
// canceled at the permission prompt or denied by a pre-tool hook, presented
// without a working directory (agy-reader#m2ng).
// The config150 suffix retains browser webview and subagent model options
// observed in agy 1.5.0, with full/default equality and no source-only exemption.
// The skill150 suffix additionally compares a whole source-derived projection
// with plain name/description skill frontmatter, as captured on agy 1.5.0.
// The frontmatter150 suffix extends that projection to the observed
// double-quoted, folded (">-") and literal ("|") descriptions and to a folded
// read cut at the byte limit; the bgcancel150 suffix accepts three observed
// canceled render-only run_command combinations (canceledCommandShapes); the
// readlines150 suffix accepts a failed read_file of lines 1 to N of a missing
// file. All were rechecked from retained conversations with agy 1.5.0
// (agy-reader#t5zw).
// The tools153 suffix adds the observed SubagentSpec.model_option field,
// completed reads with a retained byte offset, and the canceled background
// command with a short history and no bypass argument (agy-reader#vqss).
// Attestations and saved audit manifests minted under a previous profile read
// as unknown until re-verified.
// tools154 qualifies empty text reads, feedback artifact overwrites, and
// completed canceled non-background commands with a retained bypass argument.
// tools155 qualifies captured swarm calls, share/branch workspace invocations,
// two-child management, empty task lists and timestamp-prefixed skill reads.
// images155 separately qualifies timestamp-prefixed image reads so builds
// predating that rule cannot reuse their verification checks.
// tools156 adds captured hook-free background cancellations, extended swarm
// calls, timestamped empty/folded reads and the authenticated CHAINED executor
// termination enum. No source-only allowance changes.
// retained156 adds captured cron, board, file and daemon-command forms.
// legacychoices156 records retired model-choice fields through a source-only
// alternative while preserving exact historical equality when RPC retains them.
// runtime157 adds authenticated template overrides and captured task input,
// permission, cancellation, zero-iteration cron and extended swarm forms.
// planexecute157 retains the authenticated planner plan/execute configuration,
// including execution-model presence, in both generator and executor metadata.
// Every historical declaration and source-only rule remains intact.
// tools158 accepts absent redundant SQLite columns, retained DefineSubagent
// payloads and matching MCP approval records captured on agy 1.5.8.
// workflow159 retains the workflow child's source title and qualifies captured
// completed plan changes and completed/failed workflow wrappers without dropping
// their scripts, results, render information or errors.
// schedule1510 retains the timer countdown and qualifies captured running and
// completed timer presentations and inline PDF reads.
// policy1510 retains the three PolicyGuardianConfig fields observed in executor metadata.
// refs1511 retains the observed agy 1.5.11 render-reference fields.
// tools1512 projects the observed skill, file, command, timer and list results.
// features1513 retains explicit false model flags and the 1.5.13 trajectory fields.
// config1514 retains the new plan mode, customization scope and tool settings.
// snapshot1515 retains directory snapshot and Orchestrator metadata and
// qualifies the observed uncompleted background cancellation from agy 1.5.15.
// sandboxhosts159 accepts the agy 1.5.9 allowedHosts/allowed_hosts JSON spelling of SidecarSandboxConfig field 5.
// uniquejson refuses duplicate JSON object keys during daemon response assembly, RPC decoding, and attestation checks.
// config1517 retains command environments, model icons, and policy coverage settings.
// acp1516 qualifies the permission records T3 Code's Antigravity ACP sessions keep on
// commands, file edits and MCP calls (see projection_acp1516.go).
// subagents1518 preserves the optional running state on subagent checkpoints.
// acptools1518 qualifies approved failed reads, timed commands and typed web searches.
// messages1519 retains agent message origins and background task idle settings.
// ide236 retains desktop browser subagent model selection and client message IDs.
// safety1523 declares the exa.cortex_pb.safety_signals step extension that agy
// 1.5.23 persists on planner responses and presents in both RPC verbosities.
// scope1524 retains the customization scope agy 1.5.24 saves on each loaded
// customization in executor metadata, and the presence of its raw-thinking
// strings, so an explicitly empty value is kept.
// plans1524 accepts the bare plan-mode results agy 1.5.24 saves without
// timestamp lines.
// skillpartial238 derives skill metadata from a timestamped folded skill read
// cut at the byte limit, as Antigravity desktop 2.38.0 presents it.
// media1524 declares MediaIntrinsicMetadata and Media.intrinsic_metadata and
// qualifies image reads carrying size and positive dimensions; sha256,
// page_count, duration, and PDF intrinsic metadata stay refused.
// canceledcmd1523 qualifies CANCELED RunCommand payloads (foreground,
// background, daemon, BypassSandbox, and NotificationTimeoutSeconds), DONE
// BypassSandbox commands with positive NotificationTimeoutSeconds, and fired
// schedule timers without TimerCondition.
// invalidsummary1523 qualifies the 2-argument INVALID run_command missing toolSummary.
// canceledread238 qualifies canceled read_file steps with one decision=auto_approve hook.
// mcperror1523 qualifies failed call_mcp_tool MCP_TOOL steps and failed send_message steps.
// desktopcmd238 qualifies desktop prompted timed background commands, one-time
// PERMISSION_SCOPE_ONCE command approvals, 1000 ms auto-approved background
// commands, and 3-child builtin manage_subagents kills.
// conversion1525 retains the trajectory conversion setting agy 1.5.25 saves in
// each executor record (TrajectoryConversionConfig field 24).
// checklist1525 accepts the bare "OK" result agy 1.5.25 saves for update_steps.
// rejected1525 qualifies a sandboxed run_command whose default-fallback
// permission prompt the user rejected, presented as an unrun RUN_COMMAND.
// approval1525 qualifies the same command approved "always allow in this
// conversation", keeping its persisted rule and grant.
// workflow1526 qualifies a completed run_workflow that agy 1.5.26 ran as a
// background task, whose result opens with "Duration: <d>" instead of timestamps.
// desktopyakm qualifies five shapes Antigravity desktop saved in December 2026
// (agy-reader#yakm): failed multi-edit edit_file calls, missing-file reads
// with StartLine 1 alone or a range past line one, "skipped" checklist items,
// timestamped literal skill descriptions without a blank line, and commands
// that could not start because their working directory was gone.
// savedshapes5rmg1xmt qualifies two shapes refused as unsupported: an edit_file
// call Antigravity desktop rejected for its missing Path (agy-reader#5rmg), and
// an artifact creation written with RequestFeedback=true, as agy 1.5.26 saved
// it (agy-reader#1xmt). One profile change for both, so conversations held
// for either shape are tried again.
// clisearch1526 qualifies the search_web steps agy 1.5.26 and 1.5.27 saved in
// CLI conversations (agy-reader#vmek): completed searches without timestamp
// lines, with or without web documents or a domain filter, and the observed
// failed search.
// relativeread1530 accepts read_file calls rejected for a bare filename.
// rejected1530 qualifies rejected review and plan-mode calls.
// desktop2401 declares the error effect agy 1.5.31 and Antigravity desktop
// 2.40.1 save on error steps, the desktop's step compaction settings, and its
// question and browser payloads (agy-reader#dmpx). It qualifies answered,
// skipped, cancelled and waiting questions, built-in browser calls, BMP and
// MP4 reads, and literal skill descriptions read without timestamps.
// skillquoted1530 derives metadata for complete skill reads with quoted fields
// or trailing allowed-tools and hidden directives.
// sources1532 declares the source steps and saved attachment files agy 1.5.32
// records, and accepts a finished sandboxed background command with a
// notification timeout and IsDaemon false.
// config160 declares the executor background-task idle-nudge gate and
// log-artifact hide-model-thinking flags that agy 1.6.0 persists in
// ExecutorMetadata, and qualifies inline image reads carrying matching
// display_name, source_uri, and intrinsic_metadata.sha256.
// reads161 retains subagent model descriptions and projects XLSX reads with
// their stored media URI, sheet selection and data layer.
// retained161 qualifies cleared CLI calls, an unavailable subagent, a failed
// byte-offset read without EndLine and a cancelled unconditional timer.
// config162 declares the parallel-tool and retained-skill limits that agy 1.6.2
// persists in ExecutorMetadata.
// edits162 qualifies edit_file calls agy 1.6.2 refuses for a missing
// replacement, in the single-target and ordered-list forms.
// skillunnumbered161 derives skill metadata from reads agy 1.6.1 and later save
// without line numbers.
// media163 declares the document layers and qualifies pictures, documents,
// videos and sounds that read_file saves as a file reference, as agy 1.6.3 and
// Antigravity desktop 2.43.0 do.
// subagentstop163 qualifies a call to stop a subagent that is not running, and
// a kill_all that stops two or none.
// desktop243 qualifies browser screenshots saved with their size and hash, a
// page visit approved once with its grant, and a question whose call leaves out
// is_multi_select, as Antigravity desktop 2.43.0 saves them.
// failedread163 qualifies failed reads with any line numbers, a media option or
// a SKILL.md path, whatever the error, and reads the user denied.
// headless164 declares the marker agy 1.6.4 saves on a conversation started
// with agy -p or a stream-json session.
// failedinvoke164 qualifies an invoke_subagent call that failed, whatever the
// error: before any subagent was proposed, such as one past the agy 1.6.4 nesting
// limit, or after, such as one whose Git worktree a hook refused.
// rejectedread164 qualifies a read_file call rejected because the model's tool
// has no such media option.
// mediawindow164 qualifies a read_file call that failed on its media window
// before it had a result, and failed workbook reads with a selection.
// question164 qualifies a question asked after a PreToolUse hook sent it for
// permission, one no user could answer in a headless run, and one submitted
// without a choice.
// workbook164 qualifies workbook reads of every sheet, one whole sheet, or a
// range agy filled in or trimmed.
// webview164 qualifies an approved browser script that found no window.
// hookallowed164 qualifies a finished command with a notification timeout that a
// PreToolUse hook allowed.
// prompts164 qualifies what headless agy 1.6.4 runs and their swarms saved
// around calls that did not run or finish (projection_prompts164.go), and three
// small variations of calls already accepted: a board read with both a limit and
// message numbers, a finished foreground command with a notification timeout and
// IsDaemon false, and an unnumbered skill read with disable-slash-command.
// skillfrontmatter164 qualifies Agent Skills SKILL.md frontmatter carrying
// standard optional metadata keys (allowed-tools, version, author, license,
// compatibility, nested metadata blocks), single-line folded >- blocks, and
// folded > blocks.
// running164 qualifies a running command with a notification timeout before it
// moves to the background, and one that a PreToolUse hook allowed.
// unknownboard164 qualifies one board read that agy 1.6.4 refused as a tool it
// does not have (unknownBoardRead164).
// timedprompt164 qualifies a command with a notification timeout that agy 1.6.4
// refused at a prompt nobody could answer (timedCommandRefused164).
// saved164 qualifies steps that earlier releases saved, most of them in T3 Code,
// as agy 1.6.4 presents them (projection_saved164.go).
// refused165 qualifies calls that agy 1.6.5 stopped before the tool ran: those a
// PreToolUse hook denied, with or without a reason, and file calls whose path is
// not absolute (projection_refused165.go), calls the user stopped at a permission
// prompt (projection_stopped165.go), and files named by address
// (projection_fileaddress165.go).
// planreturn166 declares PlanExecuteConfig.return_target and ReturnTarget saved
// by agy 1.6.6 Orchestrator sessions.
// swarm166 qualifies swarm_wait calls omitting since (empty args or
// mentions_only boolean alone) and the INVALID unknown-tool post_message
// rejection observed in agy 1.6.6.
// VerifierRevision names verifier rule changes that refuse more without
// changing Profile, which would invalidate every saved attestation. Caches of
// successful checks (the watch verification cache) must include it so that a
// check an older rule passed is not reused after a stricter rule. Change it
// whenever the verifier starts refusing a shape the same Profile accepted.
// "retainedtypes1": retained tool-call argument JSON types (agy-reader#jz9a).
// "mediasuffix1": a resized picture's text names no resolution or window that
// its record lacks (agy-reader#8knp).
// "savedapproval1": a completed read with ".." in its path has no approval, and
// an approved MCP call without timestamps has an output link.
const VerifierRevision = "savedapproval1"

const Profile = "sqlite-v1-format0-agy-1.3.4-5b93565c5f04-planner50-permission2-prompt23-tools143-permission1-tools144-skill1-history2-ide225-options145-compaction146-skill146-finish147-replay147-failedread146-subagents148-media149-tools149-sendmessage149-files1411-media1410-parentmsgs1410-paths1410-denied1412-cwd1412-unrun1412-config150-skill150-frontmatter150-bgcancel150-readlines150-config152-tools153-tools154-tools155-images155-tools156-retained156-legacychoices156-runtime157-planexecute157-tools158-workflow159-schedule1510-policy1510-refs1511-tools1512-killall1512-boardpost157-features1513-config1514-snapshot1515-sandboxhosts159-uniquejson-steps1516-notificationcmd-config1517-acp1516-subagents1518-acptools1518-messages1519-edits1522-ide236-safety1523-scope1524-plans1524-skillpartial238-media1524-canceledcmd1523-invalidsummary1523-canceledread238-mcperror1523-desktopcmd238-conversion1525-checklist1525-rejected1525-approval1525-workflow1526-desktopyakm-savedshapes5rmg1xmt-clisearch1526-relativeread1530-rejected1530-desktop2401-sendrunning1531-skillquoted1530-sources1532-config160-reads161-retained161-config162-edits162-skillunnumbered161-media163-subagentstop163-desktop243-failedread163-headless164-failedinvoke164-rejectedread164-mediawindow164-question164-workbook164-webview164-hookallowed164-prompts164-skillfrontmatter164-running164-unknownboard164-timedprompt164-saved164-refused165-planreturn166-swarm166"
const maxBytes = 64 << 20
const maxDepth = 100

//go:embed schema.pb.gz
var schemaBytes []byte
var schemaOnce sync.Once
var schemaFiles *protoregistry.Files
var schemaTypes *dynamicpb.Types
var schemaErr error

func loadSchema() error {
	schemaOnce.Do(func() {
		r, err := gzip.NewReader(bytes.NewReader(schemaBytes))
		if err != nil {
			schemaErr = err
			return
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
		if err != nil {
			schemaErr = err
			return
		}
		if len(data) > maxBytes {
			schemaErr = errors.New("descriptor size limit")
			return
		}
		var set descriptorpb.FileDescriptorSet
		if err = proto.Unmarshal(data, &set); err != nil {
			schemaErr = err
			return
		}
		schemaFiles, schemaErr = protodesc.NewFiles(&set)
		if schemaErr == nil {
			schemaTypes = dynamicpb.NewTypes(schemaFiles)
			sandboxAliasReachable = buildSandboxAliasReachable(schemaFiles)
		}
	})
	return schemaErr
}

// namespaceOnly lists messages declared without their fields, only to
// enclose a nested declaration (safety1523). They are never a supported Any
// payload: decoding one would silently drop every field it really has.
var namespaceOnly = map[protoreflect.FullName]bool{
	"google.internal.cloud.code.v1internal.GenerateContentResponse":          true,
	"google.internal.cloud.code.v1internal.GenerateContentResponse.Metadata": true,
}

func newMessage(name protoreflect.FullName) (proto.Message, error) {
	if err := loadSchema(); err != nil {
		return nil, fmt.Errorf("supported schema unavailable: %w", err)
	}
	mt, err := schemaTypes.FindMessageByName(name)
	if err != nil {
		return nil, errors.New("unsupported message type")
	}
	return mt.New().Interface(), nil
}

func decode(name protoreflect.FullName, data []byte) (proto.Message, error) {
	var scope sourceOnlyScope
	if sourceOnlyLocations[name] != nil {
		scope.record = name
	}
	m, _, err := decodeIn(name, data, 0, scope)
	return m, err
}

func decodeChild(name protoreflect.FullName, data []byte, sourceOnlyRecord bool) (proto.Message, bool, error) {
	var scope sourceOnlyScope
	if sourceOnlyRecord && sourceOnlyLocations[name] != nil {
		scope.record = name
	}
	return decodeIn(name, data, 1, scope)
}

func decodeIn(name protoreflect.FullName, data []byte, depth int, scope sourceOnlyScope) (proto.Message, bool, error) {
	if len(data) > maxBytes {
		return nil, false, errors.New("protobuf size limit")
	}
	m, err := newMessage(name)
	if err != nil {
		return nil, false, err
	}
	if err = unmarshalRecord(data, m); err != nil {
		return nil, false, errors.New("invalid persisted protobuf")
	}
	var hasSourceOnly bool
	if err = normalizeIn(m.ProtoReflect(), depth, scope, &hasSourceOnly); err != nil {
		return nil, false, err
	}
	return m, hasSourceOnly, nil
}

// unmarshalRecord decodes untrusted bytes into m, a message built from the
// embedded schema. protobuf-go (v1.36.11) can panic instead of failing while
// decoding a map entry into such a dynamic message: when an entry carries its
// key (or a scalar value) a second time with the wrong wire type, the decoder
// discards the first value but keeps the "seen" flag, then stores an empty
// value as the map key. The panic is reported as an ordinary decoding error, so
// the record reads as invalid rather than crashing the process. Generated
// messages such as structpb.Struct take a different decoder and are not
// affected. Regression seed:
// testdata/fuzz/FuzzDescriptorParser/df15c77f1523feba.
func unmarshalRecord(data []byte, m proto.Message) (err error) {
	if err = checkQualifiedMapsWire(data, m.ProtoReflect().Descriptor(), 0); err != nil {
		return err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("protobuf decoder failure: %v", r)
		}
	}()
	return proto.UnmarshalOptions{RecursionLimit: maxDepth, Resolver: schemaTypes}.Unmarshal(data, m)
}

// normalize rejects unsupported content before canonicalizing embedded Any
// messages. Any.value bytes can differ only in protobuf field/map ordering;
// comparing those bytes directly would reject otherwise identical messages.
//
// A generator_metadata or executor_metadatas record, decoded on its own or
// reached from the top-level trajectory, may carry a declared source-only
// field at the locations in sourceOnlyLocations (see declaredUnknown).
// Nothing else may carry unknown fields.
func normalize(m protoreflect.Message, depth int) error {
	var scope sourceOnlyScope
	if name := m.Descriptor().FullName(); depth == 0 && sourceOnlyLocations[name] != nil {
		scope.record = name
	}
	return normalizeIn(m, depth, scope, nil)
}

func normalizeIn(m protoreflect.Message, depth int, scope sourceOnlyScope, hasSourceOnly *bool) error {
	if depth > maxDepth {
		return errors.New("protobuf nesting limit")
	}
	if unknown := m.GetUnknown(); len(unknown) > 0 {
		if !declaredUnknown(scope, m, unknown) {
			return errUnknownFields
		}
		if hasSourceOnly != nil {
			*hasSourceOnly = true
		}
	}
	if m.Descriptor().FullName() == "google.protobuf.Any" {
		fields := m.Descriptor().Fields()
		typ := m.Get(fields.ByName("type_url")).String()
		data := m.Get(fields.ByName("value")).Bytes()
		if typ == "" && len(data) == 0 {
			return nil
		}
		name := typ[strings.LastIndex(typ, "/")+1:]
		mt, err := schemaTypes.FindMessageByName(protoreflect.FullName(name))
		if err != nil || namespaceOnly[mt.Descriptor().FullName()] {
			return shapeError("unsupported Any payload type")
		}
		nested := mt.New().Interface()
		if err = unmarshalRecord(data, nested); err != nil {
			return errors.New("invalid Any payload")
		}
		// The source-only allowance never extends into an embedded Any.
		if err = normalizeIn(nested.ProtoReflect(), depth+1, sourceOnlyScope{}, nil); err != nil {
			return err
		}
		data, err = (proto.MarshalOptions{Deterministic: true}).Marshal(nested)
		if err != nil {
			return err
		}
		m.Set(fields.ByName("value"), protoreflect.ValueOfBytes(data))
		return nil
	}
	root := depth == 0 && m.Descriptor().FullName() == trajectoryName
	check := func(f protoreflect.FieldDescriptor, v protoreflect.Value) error {
		switch f.Kind() {
		case protoreflect.MessageKind, protoreflect.GroupKind:
			next := scope.child(f.Name())
			if root && sourceOnlyRecordField(f.Name()) {
				next = sourceOnlyScope{record: f.Message().FullName()}
			}
			return normalizeIn(v.Message(), depth+1, next, hasSourceOnly)
		case protoreflect.EnumKind:
			if f.Enum().Values().ByNumber(v.Enum()) == nil {
				return shapeError("unsupported enum in " + string(f.FullName()))
			}
		}
		return nil
	}
	// Reflection does not prescribe iteration order. Validate populated fields
	// by field number so a source with multiple errors has a stable refusal.
	var buffer [8]protoreflect.FieldDescriptor
	fields := buffer[:0]
	m.Range(func(f protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		switch f.Kind() {
		case protoreflect.MessageKind, protoreflect.GroupKind, protoreflect.EnumKind:
			fields = append(fields, f)
		}
		return true
	})
	slices.SortFunc(fields, func(a, b protoreflect.FieldDescriptor) int {
		return cmp.Compare(a.Number(), b.Number())
	})
	for _, f := range fields {
		v := m.Get(f)
		switch {
		case f.IsMap():
			value := f.MapValue()
			switch value.Kind() {
			case protoreflect.MessageKind, protoreflect.GroupKind, protoreflect.EnumKind:
				entries := v.Map()
				keys := make([]protoreflect.MapKey, 0, entries.Len())
				entries.Range(func(key protoreflect.MapKey, _ protoreflect.Value) bool {
					keys = append(keys, key)
					return true
				})
				slices.SortFunc(keys, func(a, b protoreflect.MapKey) int {
					return cmp.Compare(a.String(), b.String())
				})
				for _, key := range keys {
					if err := check(value, entries.Get(key)); err != nil {
						return err
					}
				}
			}
		case f.IsList():
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				if err := check(f, list.Get(i)); err != nil {
					return err
				}
			}
		default:
			if err := check(f, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// Snapshot is one supported read-only database transaction. Its digest covers
// the complete reconstructed protobuf, including normalized embedded messages
// and declared source-only bytes. trajectory has the fixed source-only fields
// removed and recorded in sourceOnly. Legacy model choices keep their original
// fields until a complete RPC match selects the source-only alternative.
type Snapshot struct {
	Profile          string
	Digest           string
	StepCount        int
	OmittedExecutors int
	// ExecutorsTooLarge says that the omitted records are over a limit of the
	// comparison; executors identifies them once ReadExecutors has read them.
	ExecutorsTooLarge bool
	executors         *ExecutorSet
	executorsLate     bool // reading them ran out of time
	trajectory        proto.Message
	sourceOnly        []SourceOnlyField
	implicitScope     json.RawMessage
	projCache         *projectionCache
}

// projectionCache holds the projection of one Snapshot's trajectory.
type projectionCache struct {
	once      sync.Once
	projected proto.Message
	err       error
}

// projected returns project(s.trajectory), computed once per Snapshot. The result
// is shared and may be s.trajectory itself, so callers must not modify it.
func (s *Snapshot) projected() (proto.Message, error) {
	if s.projCache == nil {
		return project(s.trajectory)
	}
	s.projCache.once.Do(func() {
		s.projCache.projected, s.projCache.err = project(s.trajectory)
	})
	return s.projCache.projected, s.projCache.err
}

type State string

const (
	Verified   State = "verified"
	Incomplete State = "incomplete"
	Unknown    State = "unknown"
)

type Result struct {
	State  State
	Reason string
}

// CompareFullRaw compares the disableRehydration/full RPC representation only.
// It does not certify a separate hydrated response. Unsupported daemon fields
// or enum values are unknown; every persisted field must be known and equal.
// The declared source-only fields are the one exception: the comparison copy
// omits them, and the attestation records them instead. Retired model-choice
// metadata also has an explicit complete alternative (legacy_choices156.go).
// No user text is included in diagnostics.
func (s *Snapshot) CompareFullRaw(raw []byte) Result {
	_, result := s.rpcSnapshot(raw)
	return result
}

func finishSnapshot(m proto.Message) (*Snapshot, error) {
	return finishSnapshotProfile(m, Profile)
}

func finishSnapshotProfile(m proto.Message, profile string) (*Snapshot, error) {
	var hasSourceOnly bool
	if err := normalizeIn(m.ProtoReflect(), 0, sourceOnlyScope{}, &hasSourceOnly); err != nil {
		return nil, err
	}
	comparable := m
	if hasSourceOnly {
		comparable = proto.Clone(m)
	}
	return finishNormalizedSnapshot(m, comparable, profile, hasSourceOnly)
}

// finishSnapshotOwned finishes a freshly assembled trajectory whose child
// messages were already normalized at depth 1 via decodeChild. It validates
// root-level enums, hashes the deterministic serialization without cloning m,
// and strips declared source-only fields in place only when any were observed.
func finishSnapshotOwned(m proto.Message, profile string, hasSourceOnly bool) (*Snapshot, error) {
	rm := m.ProtoReflect()
	if unknown := rm.GetUnknown(); len(unknown) > 0 {
		return nil, errUnknownFields
	}
	var enumFields [4]protoreflect.FieldDescriptor
	enums := enumFields[:0]
	rm.Range(func(f protoreflect.FieldDescriptor, _ protoreflect.Value) bool {
		if f.Kind() == protoreflect.EnumKind {
			enums = append(enums, f)
		}
		return true
	})
	slices.SortFunc(enums, func(a, b protoreflect.FieldDescriptor) int {
		return cmp.Compare(a.Number(), b.Number())
	})
	for _, f := range enums {
		v := rm.Get(f)
		if f.Enum().Values().ByNumber(v.Enum()) == nil {
			return nil, shapeError("unsupported enum in " + string(f.FullName()))
		}
	}
	return finishNormalizedSnapshot(m, m, profile, hasSourceOnly)
}

func finishNormalizedSnapshot(m, comparable proto.Message, profile string, hasSourceOnly bool) (*Snapshot, error) {
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(profile))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(data)
	var sum [sha256.Size]byte
	// The RPC never carries the source-only fields, so every comparison uses a
	// copy without them. The digest above still covers the stored bytes.
	var sourceOnly []SourceOnlyField
	if hasSourceOnly {
		sourceOnly, err = stripSourceOnly(comparable.ProtoReflect())
		if err != nil {
			return nil, err
		}
	}
	rm := m.ProtoReflect()
	return &Snapshot{
		Profile:    profile,
		Digest:     hex.EncodeToString(h.Sum(sum[:0])),
		StepCount:  rm.Get(rm.Descriptor().Fields().ByName("steps")).List().Len(),
		trajectory: comparable,
		sourceOnly: sourceOnly,
		projCache:  &projectionCache{},
	}, nil
}

// CascadeID is the authoritative persisted identity, independent of filename aliases.
func (s *Snapshot) CascadeID() string {
	m := s.trajectory.ProtoReflect()
	return m.Get(m.Descriptor().Fields().ByName("cascade_id")).String()
}
