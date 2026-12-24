package completeness

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Opening is what tells one conversation from another in a list.
type Opening struct {
	Message    string // the first user message, or the prompt that started a subagent
	Workspaces []string
	Subagent   bool
	// AgentPaths are the agent definitions the conversation ran with. Older
	// subagents name their parent only there; see daemon.AgentPathParent.
	AgentPaths []string
}

// ReadOpening reads the opening of a session database without decoding the
// rest. It serves lists only and checks no format rules, so it also names
// conversations whose transcripts the reader refuses.
func ReadOpening(ctx context.Context, path string) (Opening, error) {
	db, conn, err := openReadOnlySQLiteWithOptions(ctx, path, !hasLog(path))
	if err != nil {
		return Opening{}, err
	}
	defer db.Close()
	defer func() { _ = conn.Close() }()
	return readOpening(ctx, conn)
}

// hasLog reports whether a database has changes that are not in its main file.
// Without any, it can be opened as immutable, which keeps SQLite from creating
// -wal and -shm files beside it. If agy starts to write at that moment, a list
// can at worst miss one title.
func hasLog(path string) bool {
	// SQLite keeps the log beside the real file, not beside a link to it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		if info, err := os.Stat(path + suffix); err == nil && info.Size() > 0 {
			return true
		}
	}
	return false
}

func readOpening(ctx context.Context, conn *sql.Conn) (Opening, error) {
	var o Opening
	// Both reads must see the same version of the conversation.
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return o, err
	}
	defer tx.Rollback()

	step, err := newMessage("gemini_coder.Step")
	if err != nil {
		return o, err
	}
	fields := step.ProtoReflect().Descriptor().Fields()
	input := fields.ByName("user_input")
	kind := fields.ByName("type").Enum().Values().ByName("CORTEX_STEP_TYPE_USER_INPUT").Number()
	rows, err := tx.QueryContext(ctx, "SELECT step_payload FROM steps WHERE step_type=? ORDER BY idx", int32(kind))
	if err != nil {
		return o, err
	}
	defer rows.Close()
	for o.Message == "" && rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return o, err
		}
		if err := proto.Unmarshal(data, step); err != nil {
			return o, errors.New("invalid persisted step")
		}
		user := step.ProtoReflect().Get(input).Message()
		o.Message = strings.TrimSpace(text(user, "user_response"))
	}
	if err := rows.Err(); err != nil {
		return o, err
	}
	rows.Close()

	// One record of each kind is enough: they repeat the same agent.
	for _, source := range []struct {
		table   string
		message protoreflect.FullName
		path    []protoreflect.Name
	}{
		{"executor_metadata", "exa.cortex_pb.ExecutorMetadata", []protoreflect.Name{"cascade_config", "planner_config", "customization_config"}},
		{"gen_metadata", "exa.cortex_pb.CortexStepGeneratorMetadata", []protoreflect.Name{"planner_config", "customization_config"}},
	} {
		var data []byte
		err := tx.QueryRowContext(ctx, "SELECT data FROM "+source.table+" ORDER BY idx LIMIT 1").Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return o, err
		}
		m, err := newMessage(source.message)
		if err != nil {
			return o, err
		}
		if proto.Unmarshal(data, m) != nil {
			continue // a list can do without it
		}
		config := m.ProtoReflect()
		for _, name := range source.path {
			config = config.Get(config.Descriptor().Fields().ByName(name)).Message()
		}
		if p := text(config, "agent_path"); p != "" {
			o.AgentPaths = append(o.AgentPaths, p)
		}
	}

	var data []byte
	err = tx.QueryRowContext(ctx, "SELECT data FROM trajectory_metadata_blob WHERE id='main'").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	m, err := newMessage("exa.cortex_pb.CortexTrajectoryMetadata")
	if err != nil {
		return o, err
	}
	if err := proto.Unmarshal(data, m); err != nil {
		return o, errors.New("invalid persisted metadata")
	}
	meta := m.ProtoReflect()
	fields = meta.Descriptor().Fields()
	list := meta.Get(fields.ByName("workspaces")).List()
	for i := range list.Len() {
		o.Workspaces = append(o.Workspaces, text(list.Get(i).Message(), "workspace_folder_absolute_uri"))
	}
	list = meta.Get(fields.ByName("workspace_uris")).List()
	for i := range list.Len() {
		o.Workspaces = append(o.Workspaces, list.Get(i).String())
	}
	spec := fields.ByName("subagent_spec")
	o.Subagent = meta.Has(spec) || text(meta, "parent_conversation_id") != ""
	if o.Message == "" {
		o.Message = strings.TrimSpace(text(meta.Get(spec).Message(), "initial_prompt"))
	}
	return o, nil
}

func text(m protoreflect.Message, field protoreflect.Name) string {
	return m.Get(m.Descriptor().Fields().ByName(field)).String()
}
