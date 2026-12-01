// Package dialogtest stands in for the in-session approval dialog's bound
// (mcp.Config.DialogBound) in tests: a dialog reaches its bound when the test
// says so -- once the client has done all it does for it -- rather than when
// a clock says so, so a loaded machine's stall before the client's answer
// cannot end a dialog early. It imports nothing internal, so the mcp
// package's own tests use it as well as the daemon's.
package dialogtest

import (
	"context"
	"sync"
	"time"
)

// Bounds hands out the dialogs' bounded contexts (Bound) and ends them as at
// their bound (Reach). The zero value is ready.
type Bounds struct {
	mu   sync.Mutex
	open []*bound
}

// Bound is a mcp.Config.DialogBound: the call's context ctx, with the
// dialog's bound stopAt as its deadline, which ends with
// context.DeadlineExceeded at the next Reach, or as ctx ends.
func (b *Bounds) Bound(ctx context.Context, stopAt time.Time) (context.Context, context.CancelFunc) {
	c := &bound{Context: ctx, stopAt: stopAt, done: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { c.end(ctx.Err()) })
	b.mu.Lock()
	b.open = append(b.open, c)
	b.mu.Unlock()
	return c, func() {
		stop()
		c.end(context.Canceled)
	}
}

// Reach ends every dialog waiting now as at its bound.
func (b *Bounds) Reach() {
	b.mu.Lock()
	open := b.open
	b.open = nil
	b.mu.Unlock()
	for _, c := range open {
		c.end(context.DeadlineExceeded)
	}
}

// bound is one dialog's context.
type bound struct {
	context.Context
	stopAt time.Time
	done   chan struct{}
	once   sync.Once
	err    error // written once, before done closes
}

func (c *bound) Deadline() (time.Time, bool) { return c.stopAt, true }
func (c *bound) Done() <-chan struct{}       { return c.done }

func (c *bound) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (c *bound) end(err error) {
	c.once.Do(func() {
		c.err = err
		close(c.done)
	})
}
