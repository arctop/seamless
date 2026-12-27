package console

// What Home draws around its queue (plan:console-next I5): the getting-started
// path (firstrun.go) and the health line. They came with the address: Home is
// the console's first screen, so what only the first screen says is said here.
// The queue itself, its rail and its pane are inbox.go's.

import (
	"context"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// homeFrame is the parts around the queue (HTML only).
type homeFrame struct {
	// FirstRun is the getting-started path, above the queue until it is done
	// or hidden; nil from then on.
	FirstRun *firstRun
	// Health is the "is it working?" line: which agents work here, semantic
	// recall, the last briefing, backups and the version.
	Health []healthFact
}

// homeFrameFor reads the frame. A read that fails costs its part, never the
// page.
func (s *Service) homeFrameFor(ctx context.Context) homeFrame {
	facts, err := store.GetHealthFacts(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: health strip", "error", err)
	}
	// The parts of the server that need attention come first, each linked to
	// its section (system_trouble.go).
	out := homeFrame{Health: append(s.partFacts(ctx, time.Now()), s.healthFacts(facts)...)}
	if lvl := s.consoleLevel(ctx); err == nil {
		out.FirstRun = s.firstRunFor(ctx, facts, lvl, time.Now())
	}
	return out
}

// homeOnlyThePath reports whether the page is the path and nothing else: it is
// open, nothing at all was recorded and nothing waits. The empty queue is one
// quiet line then, not a panel beside a rail; a housekeeping line is on the
// health line at the foot as well, and one that is broken is always drawn.
func homeOnlyThePath(data homeData) bool {
	fr := data.Frame.FirstRun
	if fr == nil || fr.State != firstRunOpen || data.Brief == nil || data.Brief.First == nil || len(data.Recent) > 0 {
		return false
	}
	for _, lane := range data.Lanes {
		for _, row := range lane.Rows {
			if lane.Key != homeLaneTend || row.Sev == "danger" {
				return false
			}
		}
	}
	return true
}
