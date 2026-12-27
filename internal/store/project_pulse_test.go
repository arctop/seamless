package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A day is the caller's: the night the clocks go back is one day of 25 hours,
// and a session is counted on the day it started, wherever it ended.
func TestSessionStartsByProject(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	zone, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	from := time.Date(2026, 10, 31, 0, 0, 0, 0, zone)
	start := func(id, project string, at time.Time) {
		require.NoError(t, CreateSession(ctx, db, core.Session{
			ID: id, Name: "cc/" + id, ProjectSlug: project, Status: core.SessionCompleted, CreatedAt: at, UpdatedAt: at.Add(72 * time.Hour),
		}))
	}
	start("before", "example-ops", from.Add(-time.Second))
	start("first", "example-ops", from)
	start("long-day", "example-ops", time.Date(2026, 11, 1, 23, 59, 0, 0, zone))
	start("last", "example-ops", time.Date(2026, 11, 2, 0, 0, 0, 0, zone))
	start("other", "", time.Date(2026, 11, 2, 9, 0, 0, 0, zone))
	start("after", "example-web", time.Date(2026, 11, 3, 0, 0, 0, 0, zone))

	got, err := SessionStartsByProject(ctx, db, from, 3)
	require.NoError(t, err)
	require.Equal(t, map[string][]int{"example-ops": {1, 1, 1}, "": {0, 0, 1}}, got)
}
