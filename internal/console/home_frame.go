package console

// What Home draws around its parts (plan:console-next I5): the getting-started
// path (firstrun.go) and the health line. They came with the address: Home is
// the console's first screen, so what only the first screen says is said here.
// The deck and the day beside it are home_deck.go's and home_today.go's; the
// queue, with its rail and its pane, is inbox.go's, and draws neither.

import (
	"context"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// homeFrame is the parts around Home's page (HTML only).
type homeFrame struct {
	// FirstRun is the getting-started path, above the deck until it is done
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

// homeSaidOnce keeps Home to one line for one thing. Backups have two lines
// that may speak at once: the upkeep line under For when there is time
// (needBackup: none yet, or an old one) and the health line's fact. Backups
// in trouble (stopped, failing, overdue) are the health line's to say, and
// the upkeep line goes; backups that are only due are the upkeep line's,
// which leads to the screen that makes one, and the health line's fact goes.
// It is called only for a page that draws the upkeep lines.
func homeSaidOnce(quiet []homeRow, health []healthFact) ([]homeRow, []healthFact) {
	const part = "backups"
	upkeep := slices.ContainsFunc(quiet, func(r homeRow) bool { return r.Kind == needBackups })
	trouble := slices.ContainsFunc(health, func(f healthFact) bool { return f.Part == part && f.Trouble })
	switch {
	case trouble:
		quiet = slices.DeleteFunc(slices.Clone(quiet), func(r homeRow) bool { return r.Kind == needBackups })
		health = slices.DeleteFunc(slices.Clone(health), func(f healthFact) bool { return f.Part == part && !f.Trouble })
	case upkeep:
		health = slices.DeleteFunc(slices.Clone(health), func(f healthFact) bool { return f.Part == part })
	}
	return quiet, health
}

// homeOnlyThePath reports whether the page is the path and nothing else: it is
// open, nothing at all was recorded and nothing waits. The empty deck is one
// quiet line then, not a page of empty parts; a housekeeping line is on the
// health line at the foot as well, and one that is broken is always drawn.
func homeOnlyThePath(data homeData) bool {
	fr, day := data.Frame.FirstRun, data.Today
	if fr == nil || fr.State != firstRunOpen || day == nil || !day.First || day.Deck.Cards > 0 {
		return false
	}
	for _, row := range day.Quiet {
		if row.Kind == needGatesOthers || row.Sev == "danger" {
			return false
		}
	}
	return true
}
