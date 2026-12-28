package events

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// trimEvery is how much of the log has to come due before TrimInjectedText
// looks again: a text goes within a day of its time, and the passes between
// read and write nothing.
const trimEvery = 24 * time.Hour

// withoutText is an injection's payload without the text that reached the
// agent: the ids of the memories it held, their count, its size, the prompt it
// answered and everything else stay. An event from before the size was recorded
// gets it here, from the text about to go and at retrieve.EstimateTokens' rate,
// so that no total changes.
const withoutText = `json_set(json_remove(payload, '$.content'),
	'$.emitted_estimated_tokens', CASE WHEN COALESCE(json_extract(payload, '$.emitted_estimated_tokens'), 0) > 0
		THEN json_extract(payload, '$.emitted_estimated_tokens')
		ELSE (octet_length(json_extract(payload, '$.content')) + 3) / 4 END,
	'$.` + core.InjectedTextRemoved + `', json('true'))`

// TrimInjectedText removes the text of what reached agents strictly before
// cutoff (store.InjectionsWithText says which events) and returns how many it
// took it from. It is the one change the log makes to an event it keeps: which
// memories reached which session, and when, stays for good, as every domain
// event does, and the wording goes. One whose list of memories is not exact, or
// that has none, keeps its text, which says what the list cannot. A zero cutoff
// removes nothing.
func (r *Recorder) TrimInjectedText(ctx context.Context, cutoff time.Time) (int64, error) {
	if cutoff.IsZero() {
		return 0, nil
	}
	done, _, err := store.SettingTime(ctx, r.db, store.SettingInjectedTextTrimmed)
	if err != nil {
		return 0, fmt.Errorf("events.TrimInjectedText: %w", err)
	}
	if !done.IsZero() && cutoff.Sub(done) < trimEvery {
		return 0, nil
	}
	due, err := store.InjectionsWithText(ctx, r.db, done, cutoff)
	if err != nil {
		return 0, fmt.Errorf("events.TrimInjectedText: %w", err)
	}
	var total int64
	for batch := range slices.Chunk(due, pruneBatch) {
		ids, err := json.Marshal(batch)
		if err != nil {
			return total, fmt.Errorf("events.TrimInjectedText: %w", err)
		}
		res, err := r.db.ExecContext(ctx, `UPDATE events SET payload = `+withoutText+`
			WHERE id IN (SELECT value FROM json_each(?))`, string(ids))
		if err != nil {
			return total, fmt.Errorf("events.TrimInjectedText: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("events.TrimInjectedText: rows affected: %w", err)
		}
		total += n
	}
	if err := store.SetSettingTime(ctx, r.db, store.SettingInjectedTextTrimmed, cutoff); err != nil {
		return total, fmt.Errorf("events.TrimInjectedText: %w", err)
	}
	return total, nil
}
