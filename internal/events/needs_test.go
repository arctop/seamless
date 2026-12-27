package events

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store/storetest"
)

func ndRecorder(t *testing.T) *Recorder {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return NewRecorder(db)
}

// An item's rows alternate, beginning with one that began, whoever asks.
func TestRecordNeed_AnItemsRowsAlternate(t *testing.T) {
	ctx, r := context.Background(), ndRecorder(t)
	const item, other = "gates:01MAQ0000000000000000000AA", "gates:01MAQ0000000000000000000BB"
	last := int64(0)
	for i, step := range []struct {
		kind core.EventKind
		item string
		want bool
	}{
		{core.EventNeedEnded, item, false}, // nothing began
		{core.EventNeedBegan, item, true},
		{core.EventNeedBegan, item, false},
		{core.EventNeedBegan, other, true}, // each item for itself
		{core.EventNeedEnded, item, true},
		{core.EventNeedEnded, item, false},
		{core.EventNeedBegan, item, true},
		{core.EventNeedEnded, other, true},
	} {
		row, recorded, err := r.RecordNeed(ctx, step.kind, step.item, "example-ops")
		require.NoError(t, err)
		require.Equal(t, step.want, recorded, "step %d", i)
		if !recorded {
			require.Zero(t, row)
			continue
		}
		require.Greater(t, row, last, "a row's place is the order it was recorded in")
		last = row
		id, err := r.IDAt(ctx, row)
		require.NoError(t, err)
		e, ok, err := r.ByID(ctx, id)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, core.Event{ID: id, TS: e.TS, Kind: step.kind, ProjectSlug: "example-ops", ItemID: step.item}, e,
			"no session and no payload")
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		wg.Go(func() {
			_, recorded, err := r.RecordNeed(ctx, core.EventNeedBegan, other, "")
			mu.Lock()
			defer mu.Unlock()
			if err == nil && recorded {
				won++
			}
		})
	}
	wg.Wait()
	require.Equal(t, 1, won, "eight at once, one row")

	_, _, err := r.RecordNeed(ctx, core.EventNoteWritten, item, "")
	require.Error(t, err)
	_, _, err = r.RecordNeed(ctx, core.EventNeedBegan, "", "")
	require.Error(t, err)
}

// A row about what waits is nobody's act: it reaches no live subscriber (so no
// open page draws itself again), wakes nothing, and is in none of the reads
// that walk the log, while a read that names its kind has it.
func TestRecordNeed_IsQuiet(t *testing.T) {
	ctx, r := context.Background(), ndRecorder(t)
	live, stopLive := r.Subscribe()
	defer stopLive()
	wake, stopWake := r.Wake()
	defer stopWake()
	since := time.Now().Add(-time.Minute)

	_, err := r.Record(ctx, core.Event{Kind: core.EventNoteWritten, ProjectSlug: "example-ops"})
	require.NoError(t, err)
	<-live
	<-wake
	for _, kind := range needKinds {
		_, recorded, err := r.RecordNeed(ctx, kind, "gates:01MAQ0000000000000000000AA", "example-ops")
		require.NoError(t, err)
		require.True(t, recorded)
	}
	require.Empty(t, live)
	require.Empty(t, wake)

	tail, err := r.Tail(ctx, 0, 0)
	require.NoError(t, err)
	require.Len(t, tail, 1)
	recent, err := r.RecentExcluding(ctx, 10)
	require.NoError(t, err)
	require.Len(t, recent, 1)
	recent, err = r.RecentExcluding(ctx, 10, core.EventNoteWritten)
	require.NoError(t, err)
	require.Empty(t, recent)
	project, err := r.ProjectEvents(ctx, "example-ops", nil, nil, 0)
	require.NoError(t, err)
	require.Len(t, project, 1)
	pulse, err := r.TimestampsSince(ctx, since, 0)
	require.NoError(t, err)
	require.Len(t, pulse, 1)
	named, err := r.ByKinds(ctx, needKinds, "", "", 10)
	require.NoError(t, err)
	require.Len(t, named, 2)
}

// One token stands for everything recorded since the last was taken, and an
// ignored kind leaves none, however many come before or after.
func TestWake_OneTokenForAllAndNoneForAnIgnoredKind(t *testing.T) {
	ctx, r := context.Background(), ndRecorder(t)
	wake, stop := r.Wake(core.EventToolCall)
	record := func(kind core.EventKind, n int) {
		for range n {
			_, err := r.Record(ctx, core.Event{Kind: kind})
			require.NoError(t, err)
		}
	}
	record(core.EventToolCall, 2*subBuffer)
	require.Empty(t, wake)
	record(core.EventTaskTransition, 3)
	record(core.EventToolCall, 2*subBuffer)
	<-wake
	require.Empty(t, wake)

	_, recorded, err := r.RecordOnce(ctx, core.Event{Kind: core.EventPlanShipped, ItemID: "x"})
	require.NoError(t, err)
	require.True(t, recorded)
	<-wake
	_, _, err = r.RecordOnce(ctx, core.Event{Kind: core.EventPlanShipped, ItemID: "x"})
	require.NoError(t, err)
	require.Empty(t, wake, "a latch that held recorded nothing")

	stop()
	stop()
	_, open := <-wake
	require.False(t, open)
	record(core.EventTaskTransition, 1)
}
