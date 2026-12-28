package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"time"
)

// SettingInjectedTextSizes is the settings key holding the count of the text
// that reached agents, by day (InjectedTextSizes): what Settings > Backups
// estimates from. Counting reads every text once, seconds over a year of a busy
// log, so the upkeep counts each day as it closes and a page reads this row.
const SettingInjectedTextSizes = "injected_text_sizes"

// InjectedTextSizes is how many bytes of the event log are text the retention
// may remove (InjectionsWithText), by UTC day.
type InjectedTextSizes struct {
	// Through is the midnight the count goes up to: a day still running is not
	// in it.
	Through time.Time `json:"through"`
	// Days are the days that hold any, keyed 2006-01-02.
	Days map[string]int64 `json:"days"`
}

// ReadInjectedTextSizes returns the stored count; found is false while there is
// none, and for a row that does not decode, which the next count replaces.
func ReadInjectedTextSizes(ctx context.Context, db *sql.DB) (sizes InjectedTextSizes, found bool, err error) {
	raw, ok, err := GetSetting(ctx, db, SettingInjectedTextSizes)
	if err != nil {
		return InjectedTextSizes{}, false, fmt.Errorf("store.ReadInjectedTextSizes: %w", err)
	}
	if !ok || json.Unmarshal([]byte(raw), &sizes) != nil || sizes.Through.IsZero() {
		return InjectedTextSizes{}, false, nil
	}
	return sizes, true, nil
}

// CountInjectedText brings the stored count up to the last midnight before now:
// the days that closed since the last one, or every day the first time. trimmed
// is the time the text was just removed up to, zero when it was not: the days
// before it hold none any more, and its own day is counted again.
func CountInjectedText(ctx context.Context, db *sql.DB, now, trimmed time.Time) error {
	const op = "store.CountInjectedText"
	sizes, found, err := ReadInjectedTextSizes(ctx, db)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if sizes.Days == nil {
		sizes.Days = map[string]int64{}
	}
	today := now.UTC().Truncate(24 * time.Hour)
	changed := false
	count := func(from, before time.Time) error {
		days, err := injectedTextByDay(ctx, db, from, before)
		if err == nil {
			maps.Copy(sizes.Days, days)
			changed = true
		}
		return err
	}
	if found && !trimmed.IsZero() {
		cut := trimmed.UTC().Truncate(24 * time.Hour)
		maps.DeleteFunc(sizes.Days, func(day string, _ int64) bool { return day <= cut.Format(time.DateOnly) })
		if err := count(cut, cut.Add(24*time.Hour)); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
	}
	if !found || sizes.Through.Before(today) {
		if err := count(sizes.Through, today); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		sizes.Through = today
	}
	if !changed {
		return nil
	}
	raw, err := json.Marshal(sizes)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return SetSetting(ctx, db, SettingInjectedTextSizes, string(raw))
}

// injectedTextByDay counts the text recorded in [from, before), as the log
// stores it, by UTC day.
func injectedTextByDay(ctx context.Context, db *sql.DB, from, before time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	err := eachRow(ctx, walkHandle(db), `SELECT substr(ts, 1, 10), SUM(octet_length(payload -> '$.content')) FROM events `+
		injectionsWithText+` GROUP BY 1`, injectionSpan(from, before), func(rows *sql.Rows) error {
		var day string
		var n int64
		if err := rows.Scan(&day, &n); err != nil {
			return err
		}
		out[day] = n
		return nil
	})
	return out, err
}

// InjectedTextEstimate is what keeping the text for a number of days would come
// to, from the install's own count.
type InjectedTextEstimate struct {
	// Now is all the text there is, and Deletes how much of it is older than
	// the days: what goes at the next upkeep.
	Now, Deletes int64
	// Saves is how much less text there would be a year from now than with
	// every text kept, at the pace of PerDay.
	Saves int64
}

// PerDay is the text that came in a day, on average over the last 30 closed
// days, or as many as there are since the first; known is false with less than
// a week to go by.
func (z InjectedTextSizes) PerDay() (bytes int64, known bool) {
	first := z.Through
	for day := range z.Days {
		if at, err := time.Parse(time.DateOnly, day); err == nil && at.Before(first) {
			first = at
		}
	}
	span := min(int(z.Through.Sub(first)/(24*time.Hour)), 30)
	if span < 7 {
		return 0, false
	}
	return z.newer(z.Through.AddDate(0, 0, -span)) / int64(span), true
}

// Estimate is what keeping the text for days comes to; 0 keeps every text.
func (z InjectedTextSizes) Estimate(days int) InjectedTextEstimate {
	e := InjectedTextEstimate{Now: z.newer(time.Time{})}
	if days <= 0 {
		return e
	}
	e.Deletes = e.Now - z.newer(z.Through.AddDate(0, 0, -days))
	perDay, known := z.PerDay()
	if !known {
		return e
	}
	// In a year: what came in since, and of today's text what is still within
	// the days then.
	kept := perDay * int64(min(days, 365))
	if days > 365 {
		kept += z.newer(z.Through.AddDate(0, 0, 365-days))
	}
	e.Saves = max(e.Now+perDay*365-kept, 0)
	return e
}

// newer is the text of the days from on.
func (z InjectedTextSizes) newer(from time.Time) (n int64) {
	day := from.Format(time.DateOnly)
	for d, bytes := range z.Days {
		if from.IsZero() || d >= day {
			n += bytes
		}
	}
	return n
}
