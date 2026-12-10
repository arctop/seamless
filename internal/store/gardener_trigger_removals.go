package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// Trigger removals, for the gardener's mishap-trigger pass (tool-time rules).
// The pass proposes a trigger for a memory with none that mishap reports keep
// naming. Once a trigger is removed, the memory has none again, so the same
// reports would qualify it at once; the pass reads when the triggers were
// removed, and holds the memory until a newer report names it, as a
// dismissal holds its key.
//
// A removal is read from the event log: the memory.written event of a write
// that removed triggers carries a mark in its payload. Two writes set one
// today: memory_edit's triggers_clear, on a memory that had any, and the
// gardener's undo of an add_trigger apply. A hand edit of the file records no
// event, so it leaves no mark.

// The payload keys that mark a memory.written event as a trigger removal,
// each true when set.
const (
	// PayloadTriggersCleared marks a write that removed every trigger the
	// memory had (memory_edit's triggers_clear).
	PayloadTriggersCleared = "triggers_cleared"
	// PayloadTriggerRemoved marks a write that removed the one trigger an
	// add_trigger apply had added (the gardener's undo).
	PayloadTriggerRemoved = "trigger_removed"
)

// TriggerRemoval is the newest recorded removal of a memory's triggers.
type TriggerRemoval struct {
	At time.Time
	// SessionID is the session whose write removed them, "" for a write no
	// session made (the owner's undo on the console).
	SessionID string
}

// TriggerRemovals returns, for each of ids that has one, the newest
// memory.written event marked as a trigger removal (the payload keys above).
// A payload that is not valid JSON is no mark.
func TriggerRemovals(ctx context.Context, db *sql.DB, ids []string) (map[string]TriggerRemoval, error) {
	const op = "store.TriggerRemovals"
	out := map[string]TriggerRemoval{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids)+3)
	args = append(args, string(core.EventMemoryWritten), "$."+PayloadTriggersCleared, "$."+PayloadTriggerRemoved)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT item_id, ts, session_id FROM events
		WHERE kind = ? AND CASE WHEN json_valid(payload)
		    THEN json_extract(payload, ?) IS 1 OR json_extract(payload, ?) IS 1 ELSE 0 END
		  AND item_id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, ts, session string
		if err := rows.Scan(&id, &ts, &session); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		at, err := core.ParseTime(ts)
		if err != nil {
			return nil, fmt.Errorf("%s: event time: %w", op, err)
		}
		if prev, ok := out[id]; !ok || at.After(prev.At) {
			out[id] = TriggerRemoval{At: at, SessionID: session}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// AppliedOnlyProposalKeys returns, for each payload key of kind whose rows
// hold an applied proposal and none pending or hidden, when the newest of
// those applies was resolved. ProposalKeyBlocks makes such a key a hard
// block, as it should for a change that stands; a pass whose applied change
// another route can take back (a trigger removed since) reads this to tell
// that apart from a proposal still in the queue or hidden forever. An applied
// row with no resolved_at cannot be compared, so its key is left out.
func AppliedOnlyProposalKeys(ctx context.Context, db *sql.DB, kind string) (map[string]time.Time, error) {
	const op = "store.AppliedOnlyProposalKeys"
	rows, err := db.QueryContext(ctx, `SELECT payload, status, resolved_at FROM gardener_proposals WHERE kind = ?`, kind)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	applied := map[string]time.Time{}
	held := map[string]bool{}
	for rows.Next() {
		var (
			raw, status string
			resolved    sql.NullString
		)
		if err := rows.Scan(&raw, &status, &resolved); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		var p struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal([]byte(raw), &p); err != nil || p.Key == "" {
			continue // ProposalKeyBlocks's rule: no key, no block
		}
		switch status {
		case ProposalDismissed:
			continue
		case ProposalApplied:
			at, err := nullTimePtr(resolved)
			if err != nil {
				return nil, fmt.Errorf("%s: resolved_at: %w", op, err)
			}
			if at == nil {
				held[p.Key] = true
				continue
			}
			if at.After(applied[p.Key]) {
				applied[p.Key] = *at
			}
		default:
			held[p.Key] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	for key := range held {
		delete(applied, key)
	}
	return applied, nil
}
