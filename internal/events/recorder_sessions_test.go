package events

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// TallyBySession counts every event of one session, past the limit a timeline
// reads, and none of another session's; and it counts by the rule Add counts
// by, so a short session's page and a long one's agree.
func TestSnTallyBySession_CountsPastTheTimelineLimit(t *testing.T) {
	rec := newRecorder(t)
	ctx := context.Background()
	sess, other := snID(t), snID(t)
	base := time.Now().UTC().Add(-time.Hour)
	for i := range 7 {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventToolCall, SessionID: sess, TS: base.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
	}
	for _, e := range []core.Event{
		{Kind: core.EventToolCall, SessionID: other, Payload: map[string]any{"is_error": true}},
		{Kind: core.EventToolCall, SessionID: sess, Payload: map[string]any{"is_error": true}},
		{Kind: core.EventToolCall, SessionID: sess, Payload: map[string]any{"is_error": false}},
		{Kind: core.EventToolCall, SessionID: sess, Payload: map[string]any{"is_error": "true"}},
		{Kind: core.EventMemoryRead, SessionID: sess, Payload: map[string]any{"is_error": true}},
		{Kind: core.EventToolRepeated, SessionID: sess, Payload: map[string]any{"tool": "tasks_list", "repeats": 118}},
		{Kind: core.EventToolRepeated, SessionID: sess, Payload: map[string]any{"tool": "board_read", "repeats": 2}},
		{Kind: core.EventToolRepeated, SessionID: other, Payload: map[string]any{"repeats": 5}},
	} {
		_, err := rec.Record(ctx, e)
		require.NoError(t, err)
	}

	first, err := rec.BySession(ctx, sess, 5)
	require.NoError(t, err)
	require.Len(t, first, 5, "the timeline's read stops at its limit")
	tally, err := rec.TallyBySession(ctx, sess)
	require.NoError(t, err)
	require.Equal(t, SessionTally{Events: 13, FailedCalls: 1, RepeatedCalls: 120,
		ByKind: map[core.EventKind]int{core.EventToolCall: 10, core.EventMemoryRead: 1, core.EventToolRepeated: 2}}, tally, "the tally does not")
	require.Equal(t, 130, tally.ToolCalls(), "a repeat is a call the session made")
	all, err := rec.BySession(ctx, sess, 50)
	require.NoError(t, err)
	var added SessionTally
	for _, e := range all {
		added.Add(e)
	}
	require.Equal(t, tally, added, "one rule, in SQL and in Go")
	tally, err = rec.TallyBySession(ctx, "")
	require.NoError(t, err)
	require.Zero(t, tally.Events, "an empty id counts none")
}

// Through the console's filtered handle, a locked project's events are not
// counted: the count reads what the timeline reads.
func TestSnTallyBySession_LockedProjectIsAbsent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "seam.db")
	db, err := storetest.OpenFresh(t, dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	view, err := store.OpenView(dbPath, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })

	rec := NewRecorder(db)
	reading := rec.ReadingFrom(view)
	ctx := context.Background()
	sess := snID(t)
	for _, project := range []string{"example-finance", "example-finance", "example-ops"} {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventToolCall, SessionID: sess, ProjectSlug: project})
		require.NoError(t, err)
	}
	n, err := rec.TallyBySession(ctx, sess)
	require.NoError(t, err)
	require.Equal(t, 3, n.Events, "the main handle counts everything")
	n, err = reading.TallyBySession(ctx, sess)
	require.NoError(t, err)
	require.Equal(t, 1, n.Events, "the view counts only what it shows")
}

// snID mints a ULID for a test session.
func snID(t *testing.T) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return id
}
