// Package notify says that something began to wait on the owner, to a consumer
// outside the console's page: a push sender, a phone's stream. A Signal is
// four fields and never more: its own id, the kind, the item's id and a time.
// No project, no title, no session, no words.
//
// # What a consumer is promised
//
// The signals are one sequence, in the order they were recorded. A consumer
// keeps the id of the last one it handled as its cursor, and After answers
// exactly the ones that follow: across a reconnect and a restart of the daemon,
// none is missing and none comes twice. Several consumers each keep a cursor of
// their own.
//
//	f := watch.Follow(see)   // the watch runs while at least one is open
//	defer f.Close()
//	if cursor == "" {        // a consumer that has none yet starts at now
//		m, err := f.Now(ctx)
//		cursor = m.Cursor
//	}
//	for range f.More() {     // or a case of a select; closed at the end
//		for {
//			sigs, err := f.After(ctx, cursor, 0)
//			if errors.Is(err, notify.ErrUnknownCursor) { ... }
//			if len(sigs) == 0 { break }
//			// handle them, and keep the last one's ID as the cursor
//		}
//	}
//
// A cursor this log does not hold (another database, an older backup restored
// over it) is ErrUnknownCursor: what was missed cannot be told. The consumer
// asks Now, takes its cursor, and treats Now's Waiting as what waits: a phone
// loads its list again, a sender says "something waits" at most once. After
// never answers it with silence or with the whole sequence again.
//
// # What a signal is
//
// One is recorded when an item of internal/needs that blocks (needs.Blocks,
// which is ownerneeds.Kinds: what Home's badge, the tab's title and the
// desktop's toasts count) begins to wait, and again when it waits again after
// it was settled. Mishaps and gardener proposals never signal. An item that
// only changes while it waits (a gate's question is reworded, so its content
// hash moves) is no new signal; a consumer that shows an item reads it from
// internal/needs, where the hash is. Neither is a gate that was handed to
// somebody else and back between two looks: it waited before and it waits now.
//
// A signal's time is when the wait was noticed: about half a second after it
// began, or, when nothing was following then, when the watch next started.
// An item that began to wait and was settled while nothing followed has no
// signal. A queue the owner turned off holds nothing that waits, and its
// items signal again when it is turned back on.
//
// # Where it comes from
//
// The items are the source, and events are only the reason to look: a lapsed
// claim has no event at all, and an event does not say whom it waits on (a
// gate on a reviewer is the same task.transition as one on the owner). So
// after an event the watch reads the list, once for a whole burst, and once
// more as the next live claim's lease runs out. It compares the list with
// what the event log says waits, and records the difference there: need.began
// for an item that waits and did not, need.ended for one that no longer does
// (events.Recorder.RecordNeed). A signal is a need.began row, and its id is
// the cursor.
//
// Both halves are recorded because the log is then the whole state: what is
// signaled already is the items whose newest row began, wherever a restart
// falls, and an item's rows alternate by the insert's own condition, so one
// wait can never have two. A cursor that is a position in the items' own order
// (the time each began to wait) needs no rows and does not hold the promise.
// An item can enter the list behind a consumer that is already past its time:
// a gate moved from a reviewer to the owner still carries the time the task
// was made, and a project unlocked for a phone brings items of every age.
//
// A wait that ended and began again between two looks shows in neither. The
// log tells it: an event that ended the wait (a gate cleared, a claim, an
// approval, a plan captured again) after the signal makes the next look record
// both rows.
//
// # Who may see what
//
// A signal has two forms: full, and reduced (Signal.Reduced), which is its own
// id, its kind and its time, with no Item. The reduced one stands alone: its id
// is a ULID of the row, a cursor like any other, and says nothing of the item.
//
// The consumer decides which it gets, one project at a time: Follow takes its
// rule, asked for every signal as it is read, so an unlock or a lock counts at
// once. The project judged is the one the item was in when it began to wait.
//
//   - A sender to the outside passes nil: every signal is reduced, so what it
//     sends has one shape and never depends on what the owner locked. It is a
//     hint to fetch, never a fact.
//   - A phone's stream passes the rule of that phone's own view, its live
//     unlocks included, never a list made when it connected. An item in a
//     project the rule refuses comes reduced.
//
// Guaranteed: no signal carries a project, a title, a name or a session. With a
// rule, Item is empty for a refused project, for a board conversation (it
// stands between two projects, and the row names one) and for a thing whose id
// is no ULID (a note's file can say anything); any other Item is a kind and a
// ULID, which says only when the thing was made. Three kinds are the owner's
// own queues, which no filtered handle hides (needs.Reader.Visible), and are
// judged by no rule: an access request, a lock's declaration and a device
// pairing keep their Item whatever project they name. Not hidden: that
// something of this kind began to wait at this time. A consumer that must not
// say even that drops the signals with no Item.
//
// # What it costs
//
// Nothing until something follows: New starts no goroutine and reads nothing,
// and no row is recorded, so an install without a consumer is the install it
// was. While something follows, a look is a fixed number of statements
// whatever waits, a burst of events makes one, and with no event and no live
// claim none is made. The two kinds of row are recorded without being
// published, so no page draws itself again for one, and the log's feeds leave
// them out.
//
// One Watch per daemon, shared by its consumers. It is a domain package over
// needs, ownerneeds, store, events and core, and imports no API surface.
package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerneeds"
)

// Signal says that something began to wait on the owner.
type Signal struct {
	// ID is the signal's own id, a ULID, and the cursor that resumes after it.
	ID string `json:"id"`
	// Time is when the wait was noticed, UTC.
	Time time.Time `json:"ts"`
	// Kind is the item's kind, one of ownerneeds.Kinds.
	Kind string `json:"kind"`
	// Item is the item's id in internal/needs, empty in a reduced signal.
	Item string `json:"item,omitempty"`
}

// Reduced is the signal without the item it is about: its own id, its kind and
// its time.
func (s Signal) Reduced() Signal {
	s.Item = ""
	return s
}

// Beginning is the cursor before the first signal: what Now answers while the
// log holds none.
const Beginning = "0"

// ErrUnknownCursor is After's answer to a cursor that is no signal of this
// log, an empty one included. The way on is Now.
var ErrUnknownCursor = errors.New("notify: the cursor is no signal of this event log")

// ErrStopped is Now's answer once the watch's context has ended.
var ErrStopped = errors.New("notify: the watch has stopped")

// Config wires a Watch.
type Config struct {
	// DB is the daemon's own handle, never a filtered one: the watch sees
	// everything that waits, and each consumer's rule judges what it is told.
	DB     *sql.DB
	Events *events.Recorder
	// Sources says which of the owner's queues exist, asked at every look
	// (ownerneeds.SourcesFor over the live features).
	Sources func(context.Context) ownerneeds.Sources
	Logger  *slog.Logger
}

// Watch records what begins to wait on the owner while something follows it.
type Watch struct {
	ctx context.Context // the daemon's: every run ends with it
	cfg Config

	mu        sync.Mutex
	followers map[*Follower]struct{}
	cur       *run            // the run that is on, nil while nobody follows
	last      <-chan struct{} // the newest run's done
}

// run is one stretch of watching, from the first follower to the last.
type run struct {
	cancel context.CancelFunc
	first  chan struct{} // closed once a look has succeeded
	done   chan struct{} // closed once its goroutine has returned
}

// New returns a Watch that ends with ctx. It starts nothing and reads nothing.
func New(ctx context.Context, cfg Config) *Watch {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Watch{ctx: ctx, cfg: cfg, followers: map[*Follower]struct{}{}}
}

// Follower is one consumer.
type Follower struct {
	w    *Watch
	run  *run
	see  func(project string) bool
	more chan struct{}
}

// Follow registers a consumer; the caller must Close it. The first one starts
// the watch. see says whether the consumer may be told which item of a project
// a signal is about; it is never asked about an item with no project or in one
// of the owner's own queues, which is told. A nil see tells of no item at all.
func (w *Watch) Follow(see func(project string) bool) *Follower {
	f := &Follower{w: w, see: see, more: make(chan struct{}, 1)}
	f.more <- struct{}{} // what was recorded before it came
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cur == nil {
		w.start()
	}
	f.run = w.cur
	if w.ctx.Err() != nil {
		close(f.more)
		return f
	}
	w.followers[f] = struct{}{}
	return f
}

// start begins a run, after the one before it has returned. The caller holds
// mu.
func (w *Watch) start() {
	ctx, cancel := context.WithCancel(w.ctx)
	r := &run{cancel: cancel, first: make(chan struct{}), done: make(chan struct{})}
	before := w.last
	w.cur, w.last = r, r.done
	go func() {
		defer close(r.done)
		defer cancel()
		if before != nil {
			<-before
		}
		w.loop(ctx, r)
		if w.ctx.Err() != nil {
			w.end()
		}
	}()
}

// end closes every follower's channel: the daemon is stopping.
func (w *Watch) end() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for f := range w.followers {
		close(f.more)
	}
	clear(w.followers)
}

// tell wakes every follower.
func (w *Watch) tell() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for f := range w.followers {
		select {
		case f.more <- struct{}{}:
		default:
		}
	}
}

// Wait blocks until the watch's goroutine has returned, at once when it never
// ran. Call it after ending New's context and before closing the database.
func (w *Watch) Wait() {
	w.mu.Lock()
	last := w.last
	w.mu.Unlock()
	if last != nil {
		<-last
	}
}

// Close ends the follower and closes its More; the last one to go stops the
// watch. It is idempotent.
func (f *Follower) Close() {
	w := f.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, open := w.followers[f]; !open {
		return
	}
	delete(w.followers, f)
	close(f.more)
	if len(w.followers) == 0 {
		w.cur.cancel()
		w.cur = nil
	}
}

// More holds a token whenever there may be signals the follower has not read:
// once as it opens, and after each look that recorded one. Tokens do not add
// up, so read until After answers none. It is closed when the follower or the
// daemon ends.
func (f *Follower) More() <-chan struct{} { return f.more }

// Moment is a point in the sequence.
type Moment struct {
	// Cursor is the point itself: After it answers what begins to wait from
	// then on.
	Cursor string
	// Waiting is the signals up to there whose items still waited, oldest
	// first.
	Waiting []Signal
}

// Now is where a consumer with no cursor starts, and one whose cursor is
// unknown goes on. It waits for the watch's first look, so that what waited
// before anybody followed is behind the cursor, and not a burst after it.
func (f *Follower) Now(ctx context.Context) (Moment, error) {
	if f.w.ctx.Err() != nil {
		return Moment{}, ErrStopped
	}
	select {
	case <-f.run.first:
	case <-f.run.done:
		return Moment{}, ErrStopped
	case <-ctx.Done():
		return Moment{}, fmt.Errorf("notify.Now: %w", ctx.Err())
	}
	row, id, err := newestSignal(ctx, f.w.cfg.DB)
	if err != nil {
		return Moment{}, fmt.Errorf("notify.Now: %w", err)
	}
	if row == 0 {
		return Moment{Cursor: Beginning}, nil
	}
	open, err := openRows(ctx, f.w.cfg.DB, row)
	if err != nil {
		return Moment{}, fmt.Errorf("notify.Now: %w", err)
	}
	return Moment{Cursor: id, Waiting: f.signals(open)}, nil
}

// maxSignals is After's limit when the caller names none.
const maxSignals = 500

// After answers the signals after cursor, oldest first, at most limit of them
// (500 when it is not positive), and none when there are none. cursor is a
// Signal's ID, a Moment's Cursor or Beginning; any other is ErrUnknownCursor.
func (f *Follower) After(ctx context.Context, cursor string, limit int) ([]Signal, error) {
	if limit <= 0 {
		limit = maxSignals
	}
	var row int64
	if cursor != Beginning {
		var err error
		if row, err = signalRow(ctx, f.w.cfg.DB, cursor); err != nil {
			return nil, fmt.Errorf("notify.After: %w", err)
		}
		if row == 0 {
			return nil, ErrUnknownCursor
		}
	}
	rows, err := signalsAfter(ctx, f.w.cfg.DB, row, limit)
	if err != nil {
		return nil, fmt.Errorf("notify.After: %w", err)
	}
	return f.signals(rows), nil
}

func (f *Follower) signals(rows []needRow) []Signal {
	out := make([]Signal, 0, len(rows))
	for _, r := range rows {
		out = append(out, f.signal(r))
	}
	return out
}

// ownersQueues are the kinds needs.Reader.Visible does not judge.
var ownersQueues = []string{needs.Access, needs.Locks, needs.Device}

// signal is what the follower is told of a row: in full only where the package
// comment allows it.
func (f *Follower) signal(r needRow) Signal {
	kind, thing, _ := strings.Cut(r.item, ":")
	s := Signal{ID: r.id, Time: r.at, Kind: kind, Item: r.item}
	if f.see == nil || kind == needs.Conversation {
		return s.Reduced()
	}
	if r.project != "" && !slices.Contains(ownersQueues, kind) && !f.see(r.project) {
		return s.Reduced()
	}
	if _, err := ulid.ParseStrict(thing); err != nil {
		return s.Reduced()
	}
	return s
}
