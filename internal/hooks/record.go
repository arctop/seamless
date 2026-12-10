package hooks

import (
	"context"
	"time"
)

// A hook's event writes -- its hook errors, injections, rule matches, prompts,
// plan and session events -- outlive the hook's deadline. The failure most
// worth recording is the hook's context ending: a store held past the hook's
// budget, or a client that gave up on it. A write on that context would fail
// with it, and the hook.error that says so would be lost.
//
// So each write runs on a context that keeps the request's values (the View
// and the account the recorder stamps) but not its end, with a deadline of
// its own (eventWriteDeadline). The hook waits for the write only while its
// own context lives: a write that is still going when the hook's deadline
// passes, or that starts after it, finishes in the background, and the hook
// answers when it would have. A hook whose answer is already written does not
// wait at all (recordBehind): a matched pre-tool-use call. Wait (and serve's
// WaitFor) waits for them.

// record runs write, one of a hook's event writes, on a context detached from
// ctx's end and bounded by eventWriteDeadline, and waits for it while ctx
// lives. write must make its own reads on the context it is given, not on
// ctx: a read on an ended ctx fails as the write would have.
func (h *Handler) record(ctx context.Context, write func(context.Context)) {
	done := h.recordBehind(ctx, write)
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// recordBehind is record without the wait: it starts write and returns at
// once, with a channel closed when the write is done. A hook that has already
// answered uses it, so its answer never waits for the store's writer (a
// matched pre-tool-use call: answerMatch). Started from the handler, the
// write is one of the writes under way that Wait (and serve's WaitFor, before
// the database closes) waits for, as record's are.
func (h *Handler) recordBehind(ctx context.Context, write func(context.Context)) <-chan struct{} {
	wctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), h.eventWriteDeadline(ctx, time.Now()))
	done := make(chan struct{})
	h.writes.Go(func() {
		defer close(done)
		defer cancel()
		write(wctx)
	})
	return done
}

// eventWriteDeadline is the deadline of an event write that starts at now:
// the hook's bound (Config.Timeout, hookTimeout's 2 seconds when unset) from
// now, or the hook's own deadline when that is later, so a write never gets
// less time than it had on the hook's context. It never holds an answer (the
// hook stops waiting when its own context ends), so its size decides only
// how long a held store may keep a write waiting in the background.
func (h *Handler) eventWriteDeadline(ctx context.Context, now time.Time) time.Time {
	d := now.Add(h.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.After(d) {
		return dl
	}
	return d
}
