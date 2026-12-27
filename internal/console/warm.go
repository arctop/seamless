package console

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// The slow figures are read before the page that shows them is opened.
//
// remember keeps a figure once a page asked for it, so without this the first
// view of each screen after a start, or after a lunch, waited for its walk of
// the event log. A daemon that has settled in reads them once (WarmSoon), and
// a page an owner opens later reads them for the others: one at a time, behind
// that page, and again while the console stays in use, so no figure a main
// screen opens with is ever past its keep.

const (
	// warmEvery is how often a console in use looks over its figures. With
	// warmAge it stays under rememberKeep, so a figure in use never runs out.
	warmEvery = 10 * time.Minute
	warmAge   = 15 * time.Minute
	// warmMost bounds one look over them all.
	warmMost = 2 * time.Minute
	// warmSettle is how long a daemon that has just started is left alone:
	// the sessions waiting on it come first.
	warmSettle = 5 * time.Second
)

// warming marks a context whose reads of a figure are for the next page: the
// figure is read again in place, though nobody waits, once it is warmAge old.
type warmingKey struct{}

func warming(ctx context.Context) bool { on, _ := ctx.Value(warmingKey{}).(bool); return on }

// warmDue reports whether the figures read through db are due a look, and
// takes the turn when they are.
func (m *memory) warmDue(db *sql.DB, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if last, ok := m.warmed[db]; ok && now.Sub(last) < warmEvery {
		return false
	}
	if m.warmed == nil {
		m.warmed = map[*sql.DB]time.Time{}
	}
	m.warmed[db] = now
	return true
}

// WarmSoon reads the main screens' figures once the daemon has settled in, so
// the first page after a start opens as fast as any later one. It answers at
// once and stops with ctx. What it reads is what a request that opened no
// locked project reads.
func (s *Service) WarmSoon(ctx context.Context) {
	if !s.cfg.Remember {
		return
	}
	s.behind("after a start", func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(warmSettle):
		}
		if !s.memory.warmDue(s.db(ctx), time.Now()) {
			return // a page was opened first
		}
		ctx, cancel := context.WithTimeout(context.WithValue(ctx, warmingKey{}, true), warmMost)
		defer cancel()
		s.warm(ctx)
	})
}

// warmBehind reads the main screens' figures behind the page r was answered
// with, through the handle r reads through, when they are due.
func (s *Service) warmBehind(r *http.Request) {
	if !s.cfg.Remember || wantsJSON(r) || !s.memory.warmDue(s.db(r.Context()), time.Now()) {
		return
	}
	ctx := context.WithValue(context.WithoutCancel(r.Context()), warmingKey{}, true)
	s.behind("in use", func() {
		ctx, cancel := context.WithTimeout(ctx, warmMost)
		defer cancel()
		s.warm(ctx)
	})
}

// warm asks for each figure a main screen opens with, as that screen asks.
// What fails is said in the log and read again by the page that needs it.
func (s *Service) warm(ctx context.Context) {
	now := time.Now()
	win := store.ResolveRetrievalWindow("", now)
	level := s.consoleLevel(ctx).Level
	for _, figure := range []struct {
		name string
		read func() error
	}{
		{"plan tokens", func() error { _, err := s.planTokens(ctx); return err }},
		{"the month", func() error { _, err := s.dyMonth(ctx, now); return err }},
		{"the usual day", func() error { _, err := s.usualDay(ctx, dyMidnight(now)); return err }},
		{"events by project", func() error { _, _, err := s.eventsByProject(ctx); return err }},
		{"the report", func() error { _, err := s.retrievalReportFor(ctx, win, 0); return err }},
		{"the vitals", func() error {
			if level < levelStandard {
				s.vitalsLineFor(ctx, now)
				return nil
			}
			return s.skyVitalsOf(ctx, &skyPageData{}, win, now)
		}},
	} {
		if ctx.Err() != nil {
			return
		}
		if err := figure.read(); err != nil {
			s.logger.Debug("console: a figure was not read ahead", "figure", figure.name, "error", err)
		}
	}
}
