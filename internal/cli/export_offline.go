package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/mjacobs/agy-reader/internal/privatefs"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mjacobs/agy-reader/internal/completeness"
	"github.com/mjacobs/agy-reader/internal/daemon"
	"github.com/mjacobs/agy-reader/internal/render"
	"github.com/mjacobs/agy-reader/internal/storepath"
)

const offlineMarkdownNotice = "> Offline SQLite reconstruction; not daemon-verified.\n\n"

var offlineUUIDInTextRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// RunExportOffline reads one native session without discovery, RPCs, or sidecars.
func RunExportOffline(ctx context.Context, argv []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export-offline", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "md", "Output format: md or json")
	out := fs.String("out", "", "New output file (default stdout; existing paths refused)")
	withChildren := fs.Bool("with-children", false, "Nest resolved child transcripts from sibling session files (md only)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: agy-reader export-offline [--format=md|json] [--out=NEW_FILE] [--with-children] SESSION.db|SESSION.pb")
		fs.PrintDefaults()
	}
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("export-offline requires one session source path")
	}
	if *format != "md" && *format != "json" {
		return errors.New("export-offline format must be md or json")
	}
	if *withChildren && *format == "json" {
		return errors.New("export-offline --with-children is only supported with --format=md")
	}
	path := fs.Arg(0)
	if !offlineSourceName(path) {
		return errors.New("export-offline requires a .db or .pb session")
	}
	return exportOfflineFile(ctx, path, *format, *out, *withChildren, stdout, stderr)
}

// exportOfflineFile writes the transcript of one session file. The format and
// the file name are already checked.
func exportOfflineFile(ctx context.Context, path, format, out string, withChildren bool, stdout, stderr io.Writer) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("export-offline source must be a regular file")
	}
	// The session and the search for its children must use one folder. As text,
	// the folder of "link/../session.db" is not the one the session is read from.
	path = storepath.Resolve(path)
	snapshot, err := completeness.ReadSelectedOfflineSnapshot(ctx, path)
	if err != nil {
		return fmt.Errorf("read offline source: %w", err)
	}
	data, err := snapshot.OfflineJSON()
	if err != nil {
		return err
	}
	if format == "md" {
		var trajectory daemon.Trajectory
		if err = json.Unmarshal(data, &trajectory); err != nil {
			return fmt.Errorf("render offline trajectory: %w", err)
		}
		var resolver render.SubagentResolver
		if withChildren {
			resolver, err = buildOfflineSubagentResolver(ctx, path, info, &trajectory, stderr)
			if err != nil {
				return err
			}
		}
		var buf bytes.Buffer
		if snapshot.Profile == completeness.ImplicitProfile {
			buf.WriteString("> Offline implicit background trajectory; not daemon-verified.\n\n")
		} else if filepath.Ext(path) == ".pb" {
			buf.WriteString("> Offline protobuf reconstruction; not daemon-verified.\n\n")
		} else {
			buf.WriteString(offlineMarkdownNotice)
		}
		if snapshot.OmittedExecutors > 0 {
			fmt.Fprintf(&buf, "> Transcript only: %d executor metadata records omitted (source size limit).\n\n", snapshot.OmittedExecutors)
		}
		if _, err = render.MarkdownTree(&buf, &trajectory, time.Time{}, resolver); err != nil {
			return err
		}
		data = buf.Bytes()
	} else {
		data = append(data, '\n')
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if out != "" {
		return writeNewExport(out, bytes.NewReader(data))
	}
	_, err = io.Copy(stdout, bytes.NewReader(data))
	return err
}

func offlineSourceName(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".db") || filepath.Ext(path) == ".pb"
}

type offlineSubagentResolver struct {
	children map[string][]*daemon.Trajectory
}

func (r *offlineSubagentResolver) Children(cascadeID string) []*daemon.Trajectory {
	if r == nil {
		return nil
	}
	return r.children[daemon.CanonicalCascadeID(cascadeID)]
}

func (*offlineSubagentResolver) ChildPlacementEligible(parentCascadeID string, step daemon.Step) bool {
	return !step.IsInheritedFromAnotherCascade(parentCascadeID)
}

func buildOfflineSubagentResolver(ctx context.Context, primaryPath string, primaryInfo os.FileInfo, primary *daemon.Trajectory, stderr io.Writer) (render.SubagentResolver, error) {
	dir := filepath.Dir(primaryPath)
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read sibling sessions in %s: %w", dir, err)
	}
	primaryID := daemon.CanonicalCascadeID(primary.CascadeID)
	entries := map[string]*daemon.Trajectory{}
	if primaryID != "" {
		entries[primaryID] = primary
	}
	// Every readable copy of a conversation, valid or refused, in file-name
	// order. Which one an ID uses is decided after the scan, so that the order
	// of the names cannot decide it (agy-reader#shv7).
	candidates := map[string][]offlineCopy{}
	// ReadDir sorts names, so a migrated SQLite sibling sorts before its
	// same-stem .pb archive. Keep the source the caller selected for the root.
	primaryName := filepath.Base(primaryPath)
	primaryExt := filepath.Ext(primaryName)
	selectedFormat := map[string]string{strings.TrimSuffix(primaryName, primaryExt): strings.ToLower(primaryExt)}
	// Only a refused database needs placement evidence from its superseded archive.
	refusedDatabases := map[string]string{} // filename stem to embedded or exact ID
	archiveLinks := map[string][]*daemon.Trajectory{}
	for _, entry := range dirEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.IsDir() || !offlineSourceName(entry.Name()) {
			continue
		}
		ext := filepath.Ext(entry.Name())
		stem := strings.TrimSuffix(entry.Name(), ext)
		format := strings.ToLower(ext)
		archiveFor := ""
		if selected, ok := selectedFormat[stem]; ok && selected != format {
			archiveFor = refusedDatabases[stem]
			if archiveFor == "" || format != ".pb" {
				continue
			}
		}
		siblingPath := filepath.Join(dir, entry.Name())
		siblingInfo, err := os.Stat(siblingPath)
		if err != nil {
			warnOffline(stderr, "skipping sibling %s: %v", siblingPath, err)
			continue
		}
		if os.SameFile(primaryInfo, siblingInfo) {
			continue
		}
		if !siblingInfo.Mode().IsRegular() {
			warnOffline(stderr, "skipping sibling %s: not a regular file", siblingPath)
			continue
		}
		// A refused migrated database still supersedes the older archive.
		if archiveFor == "" {
			selectedFormat[stem] = format
		}
		data, linkData, err := readOfflineSiblingJSON(ctx, siblingPath)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if archiveFor != "" {
			// The archive can place the refused database only when its content
			// identifies the same conversation. It is never a selectable copy.
			if err != nil {
				data = linkData
			}
			var traj daemon.Trajectory
			if json.Unmarshal(data, &traj) == nil && daemon.CanonicalCascadeID(traj.CascadeID) == archiveFor {
				archiveLinks[archiveFor] = append(archiveLinks[archiveFor], &traj)
				warnOffline(stderr, "skipping sibling %s: using only its links for refused database %s", siblingPath, archiveFor)
			}
			continue
		}
		if err != nil {
			warnOffline(stderr, "skipping sibling %s: %v", siblingPath, err)
			// A sibling refused for a contradicting terminal record fails
			// the export if it turns out to be the child it is chosen as
			// (agy-reader#tf3m). It stays a candidate for its conversation
			// ID, so a renamed backup cannot stand in for it
			// (agy-reader#ads5).
			var traj daemon.Trajectory
			if linkData != nil && json.Unmarshal(linkData, &traj) == nil {
				if id := daemon.CanonicalCascadeID(traj.CascadeID); id != "" && id != primaryID {
					candidates[id] = append(candidates[id], offlineCopy{path: siblingPath, traj: &traj, refusal: err, named: offlineNamedFor(stem, id)})
					if format == ".db" {
						refusedDatabases[stem] = id
					}
				}
			} else if id := daemon.CanonicalCascadeID(stem); id != "" && id == stem && ext == ".db" && id != primaryID {
				// The file named exactly <child-id>.db, the name the daemon gives
				// a conversation's own database, that cannot be read at all (an
				// unsupported database version, say) is still that
				// conversation's named copy and the only one used. No link data
				// comes from it, so the export fails if the links of the
				// conversation's other copies, or the selected conversation's
				// own records, place it in the selected conversation's child
				// tree; a renamed backup never stands in for it
				// (agy-reader#z3dm). Any other unreadable file, a legacy archive
				// or a name in another letter case included, is not that exact
				// copy and stays a warning, so it cannot stop a readable one
				// (agy-reader#wbhp).
				refusedDatabases[stem] = id
				candidates[id] = append(candidates[id], offlineCopy{path: siblingPath, traj: &daemon.Trajectory{CascadeID: id}, refusal: err, named: true})
			}
			continue
		}
		var traj daemon.Trajectory
		if err = json.Unmarshal(data, &traj); err != nil {
			warnOffline(stderr, "skipping sibling %s: decode offline trajectory: %v", siblingPath, err)
			continue
		}
		id := daemon.CanonicalCascadeID(traj.CascadeID)
		if id == "" {
			warnOffline(stderr, "skipping sibling %s: invalid cascadeId %q", siblingPath, traj.CascadeID)
			continue
		}
		if id == primaryID {
			warnOffline(stderr, "skipping sibling %s: duplicate cascadeId %s (already loaded from %s)", siblingPath, id, primaryPath)
			continue
		}
		candidates[id] = append(candidates[id], offlineCopy{path: siblingPath, traj: &traj, named: offlineNamedFor(stem, id)})
	}

	ids := make([]string, 0, len(candidates))
	for id := range candidates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var blocked []blockedOfflineChild
	for _, id := range ids {
		copies := candidates[id]
		chosen, ambiguous := chooseOfflineCopy(id, copies)
		if ambiguous {
			for _, c := range copies {
				warnOffline(stderr, "skipping sibling %s: ambiguous cascadeId %s (several copies, no single file named %s.db)", c.path, id, id)
			}
			b := blockedOfflineChild{id: id, err: ambiguousOfflineChildError(id, copies)}
			for _, c := range copies {
				b.probes = append(b.probes, c.traj)
			}
			b.probes = append(b.probes, archiveLinks[id]...)
			// An ambiguous conversation the export never reaches keeps the
			// treatment it had before this rule: its first copy loads when
			// that copy is valid.
			if copies[0].refusal == nil {
				b.fallback = copies[0].traj
			}
			blocked = append(blocked, b)
			continue
		}
		for i := range copies {
			if &copies[i] != chosen {
				warnOffline(stderr, "skipping sibling %s: duplicate cascadeId %s (using %s, the copy named for it)", copies[i].path, id, chosen.path)
			}
		}
		if chosen.refusal != nil {
			// The refused copy may say nothing of its links (an unreadable one
			// has none), so the other copies' links also decide whether the
			// conversation is in the tree. They only place it; none of them is
			// ever exported in its place.
			probes := []*daemon.Trajectory{chosen.traj}
			for i := range copies {
				if &copies[i] != chosen {
					probes = append(probes, copies[i].traj)
				}
			}
			blocked = append(blocked, blockedOfflineChild{
				id:     id,
				probes: append(probes, archiveLinks[id]...),
				err:    fmt.Errorf("child conversation %s (%s): %w", id, chosen.path, chosen.refusal),
			})
			continue
		}
		entries[id] = chosen.traj
	}
	if err := refuseOfflineBlockedChildren(primaryID, entries, blocked); err != nil {
		return nil, err
	}
	for _, b := range blocked {
		if b.fallback != nil {
			entries[b.id] = b.fallback
		}
	}
	tree := resolveOfflineChildren(entries, stderr)
	if len(blocked) > 0 {
		// Removing a refused sibling can remove competing parent evidence.
		// An ambiguous copy reached in the tree actually sent to Markdown
		// must still fail the export.
		reached := tree.expandedIDs(primaryID)
		for _, b := range blocked {
			if reached[b.id] {
				return nil, b.err
			}
		}
	}
	return tree, nil
}

// offlineCopy is one session file for a conversation ID. A refused copy is one
// the export cannot use: a saved terminal record contradicts it, and traj is
// then read without that check and serves only to find the copy's links, never
// to render; or it cannot be read at all, and traj holds nothing but the ID its
// file name claims. named reports that the file name is the conversation ID.
type offlineCopy struct {
	path    string
	traj    *daemon.Trajectory
	refusal error
	named   bool
}

// offlineNamedFor reports whether a file stem is the conversation ID, the name
// the daemon and the CLI give a conversation's own session file. Only
// canonical IDs are compared, so letter case does not matter.
func offlineNamedFor(stem, id string) bool {
	return daemon.CanonicalCascadeID(stem) == id
}

// chooseOfflineCopy picks the copy of one conversation the export uses; it
// never looks at file times, because copying or restoring a backup can make an
// old file look newer than the current one (agy-reader#shv7).
//
//   - A copy named for the conversation is the only one used, valid or
//     refused, whatever the reason: a terminal record that contradicts it, a
//     database version the reader does not support, a file it cannot read. A
//     refused one is never replaced by a backup.
//   - With no such copy, a lone copy is used.
//   - With no such copy and several, the conversation is ambiguous.
func chooseOfflineCopy(id string, copies []offlineCopy) (chosen *offlineCopy, ambiguous bool) {
	// A migrated database and its archive may spell the UUID in different
	// cases. Once both contents identify this conversation, prefer the
	// named database regardless of filename order or whether it was refused.
	hasNamedDB := slices.ContainsFunc(copies, func(c offlineCopy) bool {
		return c.named && strings.EqualFold(filepath.Ext(c.path), ".db")
	})
	exact := id + ".pb"
	if hasNamedDB {
		exact = id + ".db"
	}
	var named *offlineCopy
	namedCount := 0
	for i := range copies {
		if !copies[i].named || (hasNamedDB && filepath.Ext(copies[i].path) == ".pb") {
			continue
		}
		// A case-sensitive directory can hold both the original and a
		// copy spelled in another case. Only one can have the exact name.
		if filepath.Base(copies[i].path) == exact {
			return &copies[i], false
		}
		named = &copies[i]
		namedCount++
	}
	switch {
	case namedCount == 1:
		return named, false
	case namedCount == 0 && len(copies) == 1:
		return &copies[0], false
	}
	return nil, true
}

func ambiguousOfflineChildError(id string, copies []offlineCopy) error {
	paths := make([]string, len(copies))
	for i, c := range copies {
		paths[i] = c.path
	}
	return fmt.Errorf("child conversation %s is ambiguous: %s share that ID and no single one is named %s.db", id, strings.Join(paths, ", "), id)
}

// blockedOfflineChild is a conversation the export cannot use: its chosen copy
// is refused, or several copies share its ID and none is named for it. err ends
// the export when the conversation is in the selected conversation's child
// tree. probes are the trajectories that decide whether it is: the refused copy
// first, then the conversation's other copies, or one per copy when ambiguous.
type blockedOfflineChild struct {
	id       string
	probes   []*daemon.Trajectory
	err      error
	fallback *daemon.Trajectory
}

// readOfflineSiblingJSON reads a sibling's offline JSON. When the sibling is
// refused only for a contradicting terminal record, linkData holds its
// presentation without that check, for link resolution only.
func readOfflineSiblingJSON(ctx context.Context, path string) (data, linkData []byte, err error) {
	snapshot, err := completeness.ReadOfflineSnapshot(ctx, path)
	if err != nil {
		return nil, nil, fmt.Errorf("read offline source: %w", err)
	}
	data, err = snapshot.OfflineJSON()
	if err != nil && errors.Is(err, completeness.ErrOfflineTerminalConflict) {
		linkData, _ = snapshot.OfflineLinkJSON()
	}
	return data, linkData, err
}

// refuseOfflineBlockedChildren fails the export when a conversation it cannot
// use would have been placed in the selected conversation's child tree. The
// offline export guide promises that a contradicting terminal record fails the
// export rather than silently dropping the record, and a child left out of the
// tree would drop it too (agy-reader#tf3m, review rv-1d0d). An ambiguous
// conversation fails it for the same reason: the export cannot say which copy
// belongs in the tree. Placement is resolved as if the blocked conversations
// had loaded; one outside the tree keeps the earlier behavior, a warning only.
func refuseOfflineBlockedChildren(primaryID string, entries map[string]*daemon.Trajectory, blocked []blockedOfflineChild) error {
	if primaryID == "" || len(blocked) == 0 {
		return nil
	}
	all := maps.Clone(entries)
	for _, b := range blocked {
		all[b.id] = b.probes[0]
	}
	reached := resolveOfflineChildren(all, io.Discard).expandedIDs(primaryID)
	for _, b := range blocked {
		if reached[b.id] {
			return b.err
		}
	}
	// Copies of one conversation can disagree about their links, so the tree
	// that reaches it may depend on which copy is read. Try each in turn.
	for _, b := range blocked {
		for _, probe := range b.probes[1:] {
			all[b.id] = probe
			if resolveOfflineChildren(all, io.Discard).expandedIDs(primaryID)[b.id] {
				return b.err
			}
		}
		all[b.id] = b.probes[0]
	}
	return nil
}

// expandedIDs returns the IDs the Markdown renderer expands under the
// selected conversation, the selected one included. A child deeper than its
// nesting limit never reaches the output (review rv-g5tg.4).
func (tree *offlineSubagentResolver) expandedIDs(primaryID string) map[string]bool {
	depth := map[string]int{primaryID: 0}
	queue := []string{primaryID}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		if depth[parent] >= render.MaxSubagentDepth {
			continue
		}
		for _, child := range tree.children[parent] {
			id := daemon.CanonicalCascadeID(child.CascadeID)
			if _, seen := depth[id]; !seen {
				depth[id] = depth[parent] + 1
				queue = append(queue, id)
			}
		}
	}
	reached := make(map[string]bool, len(depth))
	for id := range depth {
		reached[id] = true
	}
	return reached
}

func resolveOfflineChildren(entries map[string]*daemon.Trajectory, stderr io.Writer) *offlineSubagentResolver {
	evidence := map[string]map[string]map[string]bool{}
	for child, traj := range entries {
		for _, parent := range traj.AgentPathParentCascadeIDs() {
			addOfflineEvidence(evidence, child, "agentPath", parent)
		}
	}
	collectOfflineInvocationEvidence(entries, evidence)

	native := map[string]map[string]map[string]bool{}
	collectOfflineNativeEvidence(entries, native)
	for child, sources := range native {
		evidence[child] = sources
	}

	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	parents := map[string]string{}
	for _, child := range ids {
		candidates := offlineCandidates(evidence[child])
		if len(candidates) == 1 {
			parents[child] = candidates[0]
		} else if len(candidates) > 1 {
			warnOffline(stderr, "excluding %s from child tree: conflicting parent evidence", child)
		}
	}

	cycles := offlineCyclicNodes(parents)
	index := map[string][]*daemon.Trajectory{}
	for _, id := range ids {
		parent := parents[id]
		if parent == "" {
			continue
		}
		if cycles[id] {
			warnOffline(stderr, "excluding %s from child tree: parent link forms a cycle", id)
			continue
		}
		index[parent] = append(index[parent], entries[id])
	}
	for parent := range index {
		sortOfflineChildren(index[parent])
	}
	return &offlineSubagentResolver{children: index}
}

func addOfflineEvidence(e map[string]map[string]map[string]bool, child, source, parent string) {
	child = daemon.CanonicalCascadeID(child)
	parent = daemon.CanonicalCascadeID(parent)
	if child == "" || parent == "" {
		return
	}
	if e[child] == nil {
		e[child] = map[string]map[string]bool{}
	}
	if e[child][source] == nil {
		e[child][source] = map[string]bool{}
	}
	e[child][source][parent] = true
}

func offlineCandidates(bySource map[string]map[string]bool) []string {
	seen := map[string]bool{}
	for _, parents := range bySource {
		for parent := range parents {
			seen[parent] = true
		}
	}
	out := make([]string, 0, len(seen))
	for parent := range seen {
		out = append(out, parent)
	}
	sort.Strings(out)
	return out
}

func collectOfflineInvocationEvidence(entries map[string]*daemon.Trajectory, evidence map[string]map[string]map[string]bool) {
	for parent, traj := range entries {
		pendingPrompts := map[string]bool{}
		for _, step := range traj.Steps {
			if step.PlannerResponse == nil || step.IsInheritedFromAnotherCascade(parent) {
				continue
			}
			for _, child := range offlineUUIDInTextRe.FindAllString(step.PlannerResponse.ReplyText(), -1) {
				child = daemon.CanonicalCascadeID(child)
				childTraj := entries[child]
				if childTraj == nil || child == parent {
					continue
				}
				prompt := offlineFirstUserPrompt(childTraj)
				if prompt != "" && pendingPrompts[prompt] {
					addOfflineEvidence(evidence, child, "invoke_subagent", parent)
				}
			}
			clear(pendingPrompts)
			for _, call := range step.PlannerResponse.ToolCalls {
				if !isOfflineInvokeTool(call.Name) {
					continue
				}
				for _, prompt := range offlineInvocationPrompts(call.ArgumentsJSON) {
					pendingPrompts[prompt] = true
				}
			}
		}
	}
}

func isOfflineInvokeTool(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	return normalized == "invoke_subagent" || normalized == "spawnagents" || normalized == "spawn_agents"
}

func offlineInvocationPrompts(argumentsJSON string) []string {
	var args struct {
		Subagents []struct {
			Prompt string `json:"prompt"`
		} `json:"subagents"`
	}
	if json.Unmarshal([]byte(argumentsJSON), &args) != nil {
		return nil
	}
	out := make([]string, 0, len(args.Subagents))
	for _, child := range args.Subagents {
		if prompt := strings.TrimSpace(child.Prompt); prompt != "" {
			out = append(out, prompt)
		}
	}
	return out
}

func offlineFirstUserPrompt(t *daemon.Trajectory) string {
	if t == nil {
		return ""
	}
	for _, step := range t.Steps {
		if step.UserInput != nil {
			if prompt := strings.TrimSpace(step.UserInput.UserResponse); prompt != "" {
				return prompt
			}
		}
	}
	return ""
}

func collectOfflineNativeEvidence(entries map[string]*daemon.Trajectory, evidence map[string]map[string]map[string]bool) {
	for id, traj := range entries {
		if parent := entries[traj.WorkflowParentCascadeID()]; parent != nil {
			if index, ok := traj.WorkflowStep(parent); ok && !parent.Steps[index].IsInheritedFromAnotherCascade(parent.CascadeID) {
				addOfflineEvidence(evidence, id, "sourceMetadata.tool", parent.CascadeID)
			}
		}
		var parent string
		if json.Unmarshal(traj.Metadata.ParentConversationID, &parent) == nil {
			addOfflineEvidence(evidence, id, "parentConversationId", parent)
		}
		for _, step := range traj.Steps {
			if step.Type != "CORTEX_STEP_TYPE_INVOKE_SUBAGENT" || step.IsInheritedFromAnotherCascade(id) {
				continue
			}
			details, err := step.InvokeSubagentDetails()
			if err != nil {
				continue
			}
			for _, result := range details.Results {
				addOfflineEvidence(evidence, result.ConversationID, "invokeSubagent.results", id)
			}
		}
	}
}

func offlineCyclicNodes(parents map[string]string) map[string]bool {
	cycles, done := map[string]bool{}, map[string]bool{}
	for start := range parents {
		path := []string{}
		position := map[string]int{}
		for id := start; id != "" && !done[id]; id = parents[id] {
			if at, ok := position[id]; ok {
				for _, member := range path[at:] {
					cycles[member] = true
				}
				break
			}
			position[id] = len(path)
			path = append(path, id)
		}
		for _, id := range path {
			done[id] = true
		}
	}
	return cycles
}

func sortOfflineChildren(children []*daemon.Trajectory) {
	sort.SliceStable(children, func(i, j int) bool {
		ti, tj := children[i].FirstStepTime(), children[j].FirstStepTime()
		pi, errI := time.Parse(time.RFC3339Nano, ti)
		pj, errJ := time.Parse(time.RFC3339Nano, tj)
		validI, validJ := errI == nil, errJ == nil
		if validI != validJ {
			return validI
		}
		if validI && !pi.Equal(pj) {
			return pi.Before(pj)
		}
		if !validI && ti != tj {
			return ti < tj
		}
		ci, cj := daemon.CanonicalCascadeID(children[i].CascadeID), daemon.CanonicalCascadeID(children[j].CascadeID)
		if ci != cj {
			return ci < cj
		}
		return children[i].CascadeID < children[j].CascadeID
	})
}

func warnOffline(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "warning: "+format+"\n", args...)
}

// Create a new file without replacing any existing directory entry, including
// dangling symlinks. Encode and validate the transcript before calling this.
// Remove the new file on a reported write/close failure; process termination
// during a write can still leave a partial file.
func writeNewExport(path string, data io.Reader) error {
	f, err := privatefs.Create(nil, path)
	if err != nil {
		return fmt.Errorf("create new export: %w", err)
	}
	_, err = io.Copy(f, data)
	if err = CloseOutput(f, err); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
