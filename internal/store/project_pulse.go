package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// SessionStartsByProject counts the sessions each project started on each of
// days days, the first beginning at from (a midnight in the zone the caller's
// days are in, so a day that is 23 or 25 hours long is still one day). A
// project that started none has no entry.
func SessionStartsByProject(ctx context.Context, db *sql.DB, from time.Time, days int) (map[string][]int, error) {
	rows, err := db.QueryContext(ctx, `SELECT project_slug, created_at FROM sessions WHERE created_at >= ?`, core.FormatTime(from))
	if err != nil {
		return nil, fmt.Errorf("store.SessionStartsByProject: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ends := make([]time.Time, days)
	for i := range ends {
		ends[i] = from.AddDate(0, 0, i+1)
	}
	out := map[string][]int{}
	for rows.Next() {
		var slug, at string
		if err := rows.Scan(&slug, &at); err != nil {
			return nil, fmt.Errorf("store.SessionStartsByProject: %w", err)
		}
		t, err := core.ParseTime(at)
		if err != nil {
			return nil, fmt.Errorf("store.SessionStartsByProject: %w", err)
		}
		for i, end := range ends {
			if t.Before(end) {
				if out[slug] == nil {
					out[slug] = make([]int, days)
				}
				out[slug][i]++
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.SessionStartsByProject: %w", err)
	}
	return out, nil
}
