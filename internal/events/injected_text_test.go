package events

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

func injectionAt(id string, ts time.Time, hook, text string) core.Event {
	return core.Event{ID: id, TS: ts, Kind: core.EventInjected, SessionID: "S-" + id, ProjectSlug: "seam", Payload: map[string]any{
		"hook": hook, "content": text, "item_ids": []string{"M1", "M2"}, "item_ids_exact": true, "original_item_count": 2,
		"original_estimated_tokens": 9, "emitted_estimated_tokens": 7, "truncated": false, "claude_session_id": "C-" + id,
	}}
}

// What reached an agent before the cutoff loses its text, whichever of the
// three hooks gave it; the event stays, and so does everything it says but the
// words, the prompt among it. One whose list of memories is not exact, or that
// has no list, keeps everything.
func TestTrimInjectedText_TakesTheWordsAndNothingElse(t *testing.T) {
	r := newRecorder(t)
	ctx := context.Background()
	old := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	cutoff := old.Add(time.Hour)
	with := func(e core.Event, more map[string]any) core.Event {
		maps.Copy(e.Payload, more)
		return e
	}
	asked := map[string]any{"prompt": "the owner's words <&> \u2028 \"quoted\""}
	cut := map[string]any{"item_ids_exact": false, "truncated": true}
	listless := injectionAt("01M", old, "session-start", "from before the hooks recorded a list")
	delete(listless.Payload, "item_ids")
	for _, e := range []core.Event{
		listless,
		with(injectionAt("01N", old, "user-prompt-submit", "a message, and no memory"), map[string]any{"item_ids": nil}),
		injectionAt("01A", old, "session-start", "<seam-briefing>old</seam-briefing>"),
		with(injectionAt("01B", old, "user-prompt-submit", "what a prompt matched"), asked),
		injectionAt("01C", old, "subagent-start", "a subagent's"),
		injectionAt("01D", cutoff, "session-start", "not before the cutoff"),
		with(injectionAt("01E", old, "session-start", ""), map[string]any{"text_withheld": true}),
		{ID: "01F", TS: old, Kind: core.EventPlanCaptured, Payload: map[string]any{"hook": "session-start", "content": "a plan"}},
		with(injectionAt("01H", old, "session-start", "<seam-briefing>cut sho"), cut),
		with(with(injectionAt("01J", old, "user-prompt-submit", "<seam-recall>cut sho"), asked), cut),
		injectionAt("01K", old, "pre-tool-use", "what a tool rule showed"),
		injectionAt("01L", old, "post-tool-use", "what a captured plan was shown"),
	} {
		mustRecord(t, r, e)
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, payload) VALUES ('01G', ?, ?, 'not json')`,
		core.FormatTime(old), string(core.EventInjected))
	require.NoError(t, err)
	stored := func() map[string]core.Event {
		out := map[string]core.Event{}
		for _, id := range []string{"01A", "01B", "01C", "01D", "01E", "01F", "01H", "01J", "01K", "01L", "01M", "01N"} {
			e, ok, err := r.ByID(ctx, id)
			require.NoError(t, err)
			require.True(t, ok, id)
			out[id] = e
		}
		return out
	}
	want := stored()

	n, err := r.TrimInjectedText(ctx, time.Time{})
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, want, stored())

	n, err = r.TrimInjectedText(ctx, cutoff)
	require.NoError(t, err)
	require.Equal(t, int64(4), n)
	for _, id := range []string{"01A", "01B", "01C", "01N"} {
		delete(want[id].Payload, "content")
		want[id].Payload[core.InjectedTextRemoved] = true
	}
	require.Equal(t, want, stored())
}

// An event from before the size was recorded gets it from the text that goes,
// so what the log says reached agents, in tokens and in items, does not move.
func TestTrimInjectedText_ChangesNoTotal(t *testing.T) {
	r := newRecorder(t)
	ctx := context.Background()
	old := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	bare := injectionAt("01A", old, "session-start", "naïve, 17 bytes!")
	delete(bare.Payload, "emitted_estimated_tokens")
	delete(bare.Payload, "item_ids_exact") // from before the flag as well
	mustRecord(t, r, bare)
	mustRecord(t, r, injectionAt("01B", old, "session-start", "has its size"))
	report := func() store.RetrievalReport {
		rep, err := store.BuildRetrievalReport(ctx, r.db, store.RetrievalWindow{Key: "all"}, 5)
		require.NoError(t, err)
		return rep
	}
	before := report()
	require.Equal(t, 5+7, before.InjectedTokens)
	n, err := r.TrimInjectedText(ctx, old.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	require.Equal(t, before, report())
	sessions, err := store.InjectedSessions(ctx, r.db, "M1", 0)
	require.NoError(t, err)
	require.Len(t, sessions, 2, "which sessions a memory reached")
}

// More than one batch goes in one call; the next look waits for a day's worth
// to come due, and takes up where the last one ended.
func TestTrimInjectedText_EveryBatchOnceADay(t *testing.T) {
	r := newRecorder(t)
	ctx := context.Background()
	old := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	const due = 2*pruneBatch + 1
	for range due {
		e := injectionAt("", old, "session-start", strings.Repeat("x", 50))
		mustRecord(t, r, e)
	}
	mustRecord(t, r, injectionAt("01LATER", old.Add(2*time.Hour), "session-start", "later"))
	cutoff := old.Add(time.Hour)
	for _, step := range []struct {
		cutoff time.Time
		want   int64
	}{
		{cutoff, due},
		{cutoff, 0},
		{cutoff.Add(trimEvery - time.Minute), 0},
		{cutoff.Add(-30 * trimEvery), 0}, // the owner chose to keep them longer
		{cutoff.Add(trimEvery), 1},
	} {
		n, err := r.TrimInjectedText(ctx, step.cutoff)
		require.NoError(t, err)
		require.Equal(t, step.want, n, step.cutoff)
	}
}
