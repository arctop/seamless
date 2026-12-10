package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/arctop/seamless/internal/core"
)

// Tool-time rules (the tool_rules optional feature): memory_triggers mirrors
// each memory's triggers (migration 062; each entry's message since 069). The file is the source of truth and
// this table its rebuildable mirror, written in the transaction that indexes
// the memory (files.Indexer.IndexMemory), so memoryCols and scanMemory never
// carry them.

// TriggerRow is one entry of a memory's triggers as the index holds it.
type TriggerRow struct {
	MemoryID string
	// Position is the entry's place in the list, from 0; -1 for a triggers
	// value that is not a list at all.
	Position int
	Tool     string
	Command  string
	// Mode is the effective mode (warn or refuse) for an entry the indexer
	// applies, and the mode as written for one it skipped.
	Mode string
	// Message is the entry's message as written: the line the agent is shown
	// when it matches, in place of the memory's description; "" for none.
	Message string
	// Problem is why the entry is skipped ("triggers[1].command: ..."), ""
	// for an entry the matcher applies.
	Problem string
}

// triggerExecutor is what MirrorMemoryTriggers writes through: the indexing
// transaction, or a database in a test.
type triggerExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// MirrorMemoryTriggers makes memory_triggers hold exactly rows for memory id,
// replacing whatever it held: every entry the file carries, the skipped ones
// with their problem. It runs inside the transaction that indexes the file,
// on every write and every reindex.
func MirrorMemoryTriggers(ctx context.Context, ex triggerExecutor, id string, rows []TriggerRow) error {
	const op = "store.MirrorMemoryTriggers"
	if id == "" {
		return fmt.Errorf("%s: no memory id", op)
	}
	if _, err := ex.ExecContext(ctx, `DELETE FROM memory_triggers WHERE memory_id = ?`, id); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	for _, r := range rows {
		if _, err := ex.ExecContext(ctx, `INSERT INTO memory_triggers
			(memory_id, position, tool, command, mode, problem, message) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, r.Position, r.Tool, r.Command, r.Mode, r.Problem, r.Message); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
	}
	return nil
}

// ForgetMemoryTriggers drops a memory's rows when the memory leaves the index
// (its file removed).
func ForgetMemoryTriggers(ctx context.Context, ex triggerExecutor, id string) error {
	if _, err := ex.ExecContext(ctx, `DELETE FROM memory_triggers WHERE memory_id = ?`, id); err != nil {
		return fmt.Errorf("store.ForgetMemoryTriggers: %w", err)
	}
	return nil
}

// MemoryTriggerRows returns one memory's rows in list order, the skipped ones
// included (the console's item page, memory_read's note). It reads through the
// read pool (readHandle), as ActiveTriggersForScopes does: Bash's pre-tool-use
// re-reads a matched memory's triggers within its 500 ms.
func MemoryTriggerRows(ctx context.Context, db *sql.DB, id string) ([]TriggerRow, error) {
	rows, err := readHandle(db).QueryContext(ctx, `SELECT memory_id, position, tool, command, mode, problem, message
		FROM memory_triggers WHERE memory_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, fmt.Errorf("store.MemoryTriggerRows: %w", err)
	}
	return scanTriggerRows(rows, "store.MemoryTriggerRows")
}

// ScopedTrigger is an applied trigger with the memory it belongs to: what the
// PreToolUse matcher compiles and renders.
type ScopedTrigger struct {
	TriggerRow
	Name        string
	Kind        core.MemoryKind
	Description string
	Project     string
	FilePath    string
	Account     string
}

// ActiveTriggersForScopes returns the applied triggers of the active memories
// whose project is one of scopes ("" is the global scope), in memory then list
// order. The caller decides the scopes, fences included (retrieve's
// toolRuleScopes); this reads exactly what it is given, through the read pool
// (readHandle): a scope's first Bash call builds its rule set within the
// hook's 500 ms.
func ActiveTriggersForScopes(ctx context.Context, db *sql.DB, scopes []string) ([]ScopedTrigger, error) {
	const op = "store.ActiveTriggersForScopes"
	if len(scopes) == 0 {
		return nil, nil
	}
	args := make([]any, len(scopes))
	for i, s := range scopes {
		args[i] = s
	}
	rows, err := readHandle(db).QueryContext(ctx, `SELECT t.memory_id, t.position, t.tool, t.command, t.mode, t.problem, t.message,
		    m.name, m.kind, m.description, m.project, m.file_path, m.account
		FROM memory_triggers t JOIN memories_index m ON m.id = t.memory_id
		WHERE t.problem = '' AND m.invalid_at IS NULL AND m.project IN (`+placeholders(len(scopes))+`)
		ORDER BY t.memory_id, t.position`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []ScopedTrigger
	for rows.Next() {
		var st ScopedTrigger
		var kind string
		if err := rows.Scan(&st.MemoryID, &st.Position, &st.Tool, &st.Command, &st.Mode, &st.Problem, &st.Message,
			&st.Name, &kind, &st.Description, &st.Project, &st.FilePath, &st.Account); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		st.Kind = core.MemoryKind(kind)
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// TriggerProblem is a skipped trigger with its memory, for doctor.
type TriggerProblem struct {
	TriggerRow
	Name    string
	Project string
	Active  bool
}

// MemoryTriggerProblems returns every skipped trigger, the memory's name and
// project beside it, by project, name and position.
func MemoryTriggerProblems(ctx context.Context, db *sql.DB) ([]TriggerProblem, error) {
	const op = "store.MemoryTriggerProblems"
	rows, err := db.QueryContext(ctx, `SELECT t.memory_id, t.position, t.tool, t.command, t.mode, t.problem, t.message,
		    m.name, m.project, m.invalid_at IS NULL
		FROM memory_triggers t JOIN memories_index m ON m.id = t.memory_id
		WHERE t.problem != ''
		ORDER BY m.project, m.name, t.position`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []TriggerProblem
	for rows.Next() {
		var p TriggerProblem
		if err := rows.Scan(&p.MemoryID, &p.Position, &p.Tool, &p.Command, &p.Mode, &p.Problem, &p.Message,
			&p.Name, &p.Project, &p.Active); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// TriggerCounts is how much the index holds: the applied triggers and the
// active memories carrying at least one (the Settings card's data line).
type TriggerCounts struct {
	Triggers int
	Memories int
}

// CountMemoryTriggers counts the applied triggers of active memories, and
// the memories carrying them.
func CountMemoryTriggers(ctx context.Context, db *sql.DB) (TriggerCounts, error) {
	var c TriggerCounts
	err := db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT t.memory_id)
		FROM memory_triggers t JOIN memories_index m ON m.id = t.memory_id
		WHERE t.problem = '' AND m.invalid_at IS NULL`).Scan(&c.Triggers, &c.Memories)
	if err != nil {
		return TriggerCounts{}, fmt.Errorf("store.CountMemoryTriggers: %w", err)
	}
	return c, nil
}

// RuleMatchCount counts a memory's rule.matched events: how many times one
// of its triggers matched an agent's tool call (the item page's In use card).
func RuleMatchCount(ctx context.Context, db *sql.DB, id string) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE kind = ? AND item_id = ?`,
		string(core.EventRuleMatched), id).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.RuleMatchCount: %w", err)
	}
	return n, nil
}

func scanTriggerRows(rows *sql.Rows, op string) ([]TriggerRow, error) {
	defer func() { _ = rows.Close() }()
	var out []TriggerRow
	for rows.Next() {
		var r TriggerRow
		if err := rows.Scan(&r.MemoryID, &r.Position, &r.Tool, &r.Command, &r.Mode, &r.Problem, &r.Message); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}
