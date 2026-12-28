package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// SettingInjectedTextTrimmed is the time up to which the event log's
// injections have had their text removed (events.Recorder.TrimInjectedText), so
// a pass reads the ones that came due since and not every one there ever was. A
// merge of an archive brings in older ones and clears it.
const SettingInjectedTextTrimmed = "injected_text_trimmed_to"

// injectionsWithText is InjectionsWithText's condition; injectionSpan binds it.
const injectionsWithText = `WHERE kind = ? AND ts >= ? AND ts < ?
	AND CASE WHEN json_valid(payload)
		THEN json_extract(payload, '$.hook') IN ('session-start', 'user-prompt-submit', 'subagent-start')
		AND COALESCE(json_extract(payload, '$.content'), '') <> ''
		AND json_type(payload, '$.item_ids') IS NOT NULL
		AND COALESCE(json_extract(payload, '$.item_ids_exact'), 1) <> 0 ELSE 0 END`

func injectionSpan(from, before time.Time) []any {
	since := ""
	if !from.IsZero() {
		since = core.FormatTime(from)
	}
	return []any{string(core.EventInjected), since, core.FormatTime(before)}
}

// InjectionsWithText returns the ids of the injections recorded in
// [from, before) whose event still holds the text that reached the agent; a
// zero from asks from the log's start. They are the retrieval.injected events
// of three hooks: a session's briefing, what a prompt matched, and a subagent's
// briefing. What a tool rule or a captured plan showed is left out, and so are
// two whose text alone says what got through: one that was cut short to fit
// (item_ids_exact false), whose list may name memories that did not, and one
// from before the hooks recorded a list (no item_ids at all; a null is a list
// of none). The read goes through every injection of the span, so it is not
// done on the writer's connection.
func InjectionsWithText(ctx context.Context, db *sql.DB, from, before time.Time) ([]string, error) {
	var ids []string
	err := eachRow(ctx, walkHandle(db), `SELECT id FROM events `+injectionsWithText,
		injectionSpan(from, before),
		func(rows *sql.Rows) error {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store.InjectionsWithText: %w", err)
	}
	return ids, nil
}
