package notify

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/store"
)

const (
	// lookDelay is how long after the first event of a burst, or after a
	// lease's end, the watch looks: one look answers the burst, and a claim
	// that lapses is past its end.
	lookDelay = 500 * time.Millisecond
	// retryFloor and retryCeiling bound the wait after a look that failed:
	// nothing else may come to wake it, and what it missed must still be told.
	retryFloor   = 5 * time.Second
	retryCeiling = 5 * time.Minute
)

// cannotBegin are the frequent kinds of event after which nothing new waits:
// the transport rows and the reads. An event of any other kind, one added
// later included, makes the watch look.
var cannotBegin = []core.EventKind{
	core.EventToolCall, core.EventToolRepeated, core.EventHookPrompt, core.EventInjected, core.EventMemoryRead,
	core.EventNoteRead, core.EventRecallMiss, core.EventRuleMatched, core.EventHookError,
}

// loop looks once as it starts and then only when there is a reason to: an
// event, the end of the next live claim's lease, or a look that failed.
func (w *Watch) loop(ctx context.Context, r *run) {
	// Registered before the first look: what is recorded during it wakes the
	// next one.
	wake, stop := w.cfg.Events.Wake(cannotBegin...)
	defer stop()
	timer := time.NewTimer(0)
	defer timer.Stop()
	due := true // the timer is for a look an event asked for, not a lease's end or a retry
	var l looker
	var backoff time.Duration
	seen := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			if !due {
				timer.Reset(lookDelay)
				due = true
			}
			continue
		case <-timer.C:
		}
		due = false
		began, lapse, err := l.look(ctx, w.cfg)
		if began > 0 {
			w.tell()
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			backoff = min(max(2*backoff, retryFloor), retryCeiling)
			w.cfg.Logger.Warn("notify: look at what waits", "error", err, "retry_in", backoff)
			timer.Reset(backoff)
			continue
		}
		backoff = 0
		if !seen {
			seen = true
			close(r.first)
		}
		// The lease ends by the wall clock and the timer runs on the
		// monotonic one, which stands while a computer sleeps: a lease that
		// ran out in its sleep signals that much later, or at the next event.
		if !lapse.IsZero() {
			timer.Reset(max(time.Until(lapse), 0) + lookDelay)
		}
	}
}

// looker holds what the log says waits: the items whose newest row began. It
// is read from the log once a run, and every change to it is a row first.
type looker struct {
	open map[string]needRow // by item id; nil until read
}

// costsNoItem names the reads of needs.Reader.List whose failure leaves every
// item in the list: a name, a hash. Any other failed read costs its kind, and
// an item missing because of it has not ended.
var costsNoItem = map[string]bool{"session names": true, "item hash": true, "proposed task hash": true}

// look reads what waits, records what began and what ended, and returns how
// many began and when the next live claim's lease runs out (zero when none
// does). After an error, what was recorded stands, and the next look goes on.
func (l *looker) look(ctx context.Context, cfg Config) (began int, lapse time.Time, err error) {
	if l.open == nil {
		rows, err := openRows(ctx, cfg.DB, math.MaxInt64)
		if err != nil {
			return 0, time.Time{}, err
		}
		l.open = make(map[string]needRow, len(rows))
		for _, r := range rows {
			l.open[r.item] = r
		}
	}

	now := time.Now().UTC()
	var failed error
	list := needs.Reader{DB: cfg.DB, Now: now, Failed: func(what string, err error) {
		if !costsNoItem[what] {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", what, err))
		}
	}}.List(ctx, needs.Sources{Sources: cfg.Sources(ctx)})
	waits := map[string]bool{}
	for _, it := range list.Items {
		waits[it.ID] = it.Blocks
	}

	// The list reads the tasks in three statements, so one that moves from
	// one set to another meanwhile can be in none of them. This read is one
	// statement: a task it still finds waiting has not ended.
	queue, err := store.OwnerQueueTasks(ctx, cfg.DB)
	if err != nil {
		failed = errors.Join(failed, err)
	}
	still := map[string]bool{}
	for _, t := range queue {
		if kind := taskKinds[ownerneeds.Reason(t, now)]; kind != "" {
			still[needs.ItemID(kind, t.ID)] = true
		} else if end := t.LeaseExpiresAt; end != nil && t.ClaimLive(now) && (lapse.IsZero() || end.Before(lapse)) {
			lapse = *end
		}
	}

	var ended []string
	if failed == nil {
		for _, id := range slices.Sorted(maps.Keys(l.open)) {
			if !waits[id] && !still[id] {
				ended = append(ended, id)
			}
		}
	}
	again, err := l.settledSince(ctx, cfg, list.Items)
	if err != nil {
		failed = errors.Join(failed, err)
	}
	// A row that was not its item's turn was recorded already, by nobody this
	// daemon has: the log is right, and the next look reads it again.
	stale := false
	defer func() {
		if stale {
			l.open = nil
		}
	}()
	for _, id := range append(ended, again...) {
		_, recorded, err := cfg.Events.RecordNeed(ctx, core.EventNeedEnded, id, l.open[id].project)
		if err != nil {
			return 0, time.Time{}, errors.Join(failed, err)
		}
		stale = stale || !recorded
		delete(l.open, id)
	}
	for _, it := range list.Items {
		if _, signaled := l.open[it.ID]; signaled || !it.Blocks {
			continue
		}
		row, recorded, err := cfg.Events.RecordNeed(ctx, core.EventNeedBegan, it.ID, it.Project)
		if err != nil {
			return began, time.Time{}, errors.Join(failed, err)
		}
		stale = stale || !recorded
		l.open[it.ID] = needRow{row: row, item: it.ID, project: it.Project}
		began++
	}
	return began, lapse, failed
}

// taskKinds is the item's kind for each reason a task waits on the owner.
var taskKinds = map[string]string{
	ownerneeds.ReasonGate: needs.Gates, ownerneeds.ReasonLapsed: needs.Lapsed, ownerneeds.ReasonClaimless: needs.Unclaimed,
}

// settledSince returns the items of the list that were signaled, were settled
// after that, and wait again: the look between never happened. Only a task and
// a plan can wait again under the id they had; every other thing (an access
// request, a held write, a lock's declaration, a warrant, a conversation, a
// pairing) is a new one with a new id.
func (l *looker) settledSince(ctx context.Context, cfg Config, items []needs.Item) ([]string, error) {
	var things []string
	oldest := int64(math.MaxInt64)
	for _, it := range items {
		if r, signaled := l.open[it.ID]; signaled && endsWait[it.Kind] != nil {
			things = append(things, it.Thing)
			oldest = min(oldest, r.row)
		}
	}
	if len(things) == 0 {
		return nil, nil
	}
	found, err := settlementsAfter(ctx, cfg.DB, things, oldest)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	var out []string
	for _, it := range items {
		r, signaled := l.open[it.ID]
		if ends := endsWait[it.Kind]; signaled && ends != nil && slices.ContainsFunc(found, func(s settlement) bool {
			return s.thing == it.Thing && s.row > r.row && ends(s)
		}) && !slices.Contains(out, it.ID) {
			out = append(out, it.ID)
		}
	}
	return out, nil
}

// endsWait says, for each kind whose thing can wait more than once, which
// events ended its wait. Any other event leaves the wait as it was: an edit, a
// gate reworded, a claim renewed on a step whose gate waits.
var endsWait = map[string]func(settlement) bool{
	needs.Gates: func(s settlement) bool {
		return s.gate == "cleared" || s.gate == "removed" || core.TaskStatus(s.to).Closed()
	},
	needs.Lapsed: movedClaim, needs.Unclaimed: movedClaim,
	needs.Proposed: func(s settlement) bool { return s.kind == core.EventTaskApproved || core.TaskStatus(s.to).Closed() },
	needs.Plans:    func(s settlement) bool { return s.kind == core.EventPlanCaptured || s.kind == core.EventPlanApproved },
}

// movedClaim: somebody claimed the task, or it left in progress.
func movedClaim(s settlement) bool {
	return s.claimedBy != "" || (s.to != "" && s.to != string(core.TaskInProgress))
}
