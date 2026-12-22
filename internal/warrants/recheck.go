package warrants

// The re-check a sign page asks for. An executor's prechecks on a requested
// warrant are as old as its last look at the target, and what they describe
// can move a moment later: a change request's head, say. So the warrant's
// page asks its executor to look again before the owner signs, and holds its
// sign buttons until the executor answers or RecheckWait passes.
//
// The ask is a mark on the warrant, which warrant_list shows its executor
// alone (recheck_asked_at) until it is answered. An executor answers by
// posting prechecks (warrant_receipt precheck=true) once a list has handed it
// the mark, whether or not its flags changed. Prechecks it posted before that
// list answer nothing: they may describe a look taken before the page opened.
//
// Nothing here decides anything. An executor that knows no mark never answers,
// the page says so when its wait ends, and the owner signs as before; and an
// executor checks every precondition again before it acts, whatever it
// flagged. So the marks live in memory, not in the record: one matters only
// while a page waits for it, and a restarted daemon forgets it.

import (
	"context"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

const (
	// RecheckWait is how long a sign page holds its buttons for the
	// executor's answer.
	RecheckWait = 20 * time.Second
	// RecheckLapse is how long an ask nobody answered stays on the warrant,
	// and longer where the check is known to be slow (RecheckPace). Past it no
	// page listens, so the executor is no longer asked.
	RecheckLapse = time.Minute
	// RecheckFresh is how recent an answer still answers a new ask, so a page
	// loaded again at once asks nothing. The page says how old the answer is.
	RecheckFresh = 15 * time.Second
)

// recheck is what one warrant was asked and answered. asked, handed and
// covered are instants of asks: the newest one made, the newest one a list
// handed the executor, and the newest one its prechecks answer. answered is
// when it last posted prechecks that answer an ask. lapse is how long an ask
// on this warrant stays.
type recheck struct {
	asked, handed, covered, answered time.Time
	lapse                            time.Duration
}

// waiting reports whether an ask is unanswered at now and still worth an
// answer.
func (r recheck) waiting(now time.Time) bool {
	return r.asked.After(r.covered) && now.Sub(r.asked) <= r.lapse
}

// rechecks holds the marks, by warrant id.
type rechecks struct {
	mu sync.Mutex
	by map[string]recheck
	// last is the newest ask's instant: each ask gets one of its own, later
	// than every other, so an answer covers exactly the asks it followed.
	last time.Time
}

// ask marks the warrants of lapses, by id with how long each one's ask stays,
// at now, and returns the ask's instant.
func (m *rechecks) ask(lapses map[string]time.Duration, now time.Time) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.by == nil {
		m.by = map[string]recheck{}
	}
	for id, r := range m.by {
		if !r.waiting(now) && now.Sub(r.answered) > r.lapse {
			delete(m.by, id)
		}
	}
	at := now
	if !at.After(m.last) {
		at = m.last.Add(time.Nanosecond)
	}
	m.last = at
	for id, lapse := range lapses {
		r := m.by[id]
		if !r.waiting(now) && !r.answered.IsZero() && now.Sub(r.answered) <= RecheckFresh {
			r.covered = at
		}
		r.asked, r.lapse = at, lapse
		m.by[id] = r
	}
	return at
}

// hand returns the mark a list shows the executor for warrant id, and records
// that it was handed over; ok is false when there is none.
func (m *rechecks) hand(id string, now time.Time) (at time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, found := m.by[id]
	if !found || !r.waiting(now) {
		return time.Time{}, false
	}
	r.handed = r.asked
	m.by[id] = r
	return r.asked, true
}

// answer records prechecks posted on warrant id: they answer every ask a list
// had handed the executor by then.
func (m *rechecks) answer(id string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, found := m.by[id]
	if !found || !r.handed.After(r.covered) {
		return
	}
	r.covered, r.answered = r.handed, now
	m.by[id] = r
}

// since returns when the executor answered the ask made on warrant id at the
// instant at; ok is false while it has not.
func (m *rechecks) since(id string, at time.Time) (answered time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, found := m.by[id]
	if !found || at.IsZero() || r.covered.Before(at) {
		return time.Time{}, false
	}
	return r.answered, true
}

// Recheckable reports whether a sign page may ask w's executor to look again:
// w waits for the owner's signature, the executor sees it before one
// (cleared_for), it is an action warrant, and the executor posts prechecks at
// all. A page never waits for one that has posted none.
func (s *Service) Recheckable(ctx context.Context, w store.Warrant) (bool, error) {
	if !w.AwaitsSignature(s.now()) || !w.Cleared || w.Kind != warrant.KindAction {
		return false, nil
	}
	return store.WarrantExecutorPrechecks(ctx, s.cfg.DB, w.Executor)
}

// AskRecheck asks the executors of ws to look again, for a page the owner has
// open: those of ws that are Recheckable are marked. It returns the ask's
// instant, which Rechecked takes, and how many were marked; none is no ask.
func (s *Service) AskRecheck(ctx context.Context, ws []store.Warrant) (time.Time, int, error) {
	lapses := map[string]time.Duration{}
	for _, w := range ws {
		ok, err := s.Recheckable(ctx, w)
		if err != nil {
			return time.Time{}, 0, err
		}
		if ok {
			_, lapses[w.ID] = s.RecheckPace(w)
		}
	}
	if len(lapses) == 0 {
		return time.Time{}, 0, nil
	}
	return s.rechecks.ask(lapses, s.now()), len(lapses), nil
}

// RecheckPace is what to expect of a re-check of ws. slow is about how long
// the slowest one takes where the config says that a check outlasts
// RecheckWait (warrants.slow_prechecks), else 0. lapse is how long an ask
// about them stays: RecheckLapse, or three times slow when that is longer,
// since the executor may be at another check when the ask is made.
func (s *Service) RecheckPace(ws ...store.Warrant) (slow, lapse time.Duration) {
	for _, w := range ws {
		slow = max(slow, s.cfg.Warrants.SlowPrecheck(w.Catalog, w.Action))
	}
	return slow, max(RecheckLapse, 3*slow)
}

// Rechecked reports whether warrant id's executor has answered the ask
// AskRecheck made at the instant asked, and when.
func (s *Service) Rechecked(id string, asked time.Time) (time.Time, bool) {
	return s.rechecks.since(id, asked)
}
