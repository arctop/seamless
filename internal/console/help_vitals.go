package console

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// vitalsLine is what agents got of the knowledge base in the last day, for a
// level that shows no vitals: how many of the active memories reached one, and
// how many of the day's sessions got at least one. The numbers are the
// Knowledge sky's Memory reach and Sessions reached, over the same window. The
// vitals-line partial (templates/vitals_shared.html) draws it.
type vitalsLine struct {
	Reached, Memories         int
	SessionsReached, Sessions int
}

// vitalsLineFor reads the line, nil when there is nothing to say (no active
// memory). A failed read costs the line, never the page.
func (s *Service) vitalsLineFor(ctx context.Context, now time.Time) *vitalsLine {
	since := store.ResolveRetrievalWindow("24h", now).Since
	v, err := remember(ctx, s, "vitals 24h", func(ctx context.Context, db *sql.DB) (store.WindowVitals, error) {
		return store.GetWindowVitals(ctx, db, since, time.Time{})
	})
	if err != nil {
		s.logger.Warn("console: vitals line", "error", err)
		return nil
	}
	if v.ActiveMemories == 0 {
		return nil
	}
	sessions, err := store.CountSessionsWhere(ctx, s.db(ctx), store.SessionFilter{Since: since})
	if err != nil {
		s.logger.Warn("console: vitals line", "error", err)
		return nil
	}
	return &vitalsLine{Reached: v.MemoriesSurfaced, Memories: v.ActiveMemories, SessionsReached: v.SessionsReached, Sessions: sessions}
}

// Text is the line in words.
func (l vitalsLine) Text() string {
	reached := fmt.Sprint(l.Reached)
	if l.Reached == 0 {
		reached = "None"
	}
	out := reached + " of " + plural(l.Memories, "memory", "memories") + " reached an agent in the last 24 hours."
	if l.Sessions > 0 {
		out += fmt.Sprintf(" %d of %s got at least one.", l.SessionsReached, plural(l.Sessions, "session", "sessions"))
	}
	return out
}
