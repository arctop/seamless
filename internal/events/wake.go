package events

import (
	"slices"
	"sync"

	"github.com/arctop/seamless/internal/core"
)

// wake is one Wake registration.
type wake struct {
	ch     chan struct{}
	ignore []core.EventKind
}

// set leaves the token, unless one waits already or the kind is ignored.
func (w wake) set(kind core.EventKind) {
	if slices.Contains(w.ignore, kind) {
		return
	}
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

// Wake registers a wake-up for a reader that looks at the database itself: the
// channel holds one token whenever an event of a kind it does not ignore was
// recorded since the token was last taken. It returns the channel with an
// unregister func the caller must invoke when done (idempotent), which closes
// it.
//
// It carries no event, and so loses none: where Subscribe drops an event for a
// full channel, a token that waits already says everything a second one would.
// The event is in the log before the token is left, so a look made after
// taking it sees the event.
func (r *Recorder) Wake(ignore ...core.EventKind) (<-chan struct{}, func()) {
	w := wake{ch: make(chan struct{}, 1), ignore: slices.Clone(ignore)}
	r.mu.Lock()
	if r.wakes == nil {
		r.wakes = make(map[int]wake)
	}
	id := r.nextID
	r.nextID++
	r.wakes[id] = w
	r.mu.Unlock()

	var once sync.Once
	return w.ch, func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.wakes, id)
			close(w.ch)
			r.mu.Unlock()
		})
	}
}
