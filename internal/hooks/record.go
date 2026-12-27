package hooks

import (
	"context"
	"net/http"
	"time"

	"github.com/arctop/seamless/internal/core"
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
// answers when it would have. What a call only keeps -- its heartbeat, its
// model, the injection, the prompt, a matched rule -- it does not wait for at
// all (recordBehind). Wait (and serve's WaitFor) waits for them.

// record runs write, one of a hook's event writes, on a context detached from
// ctx's end and bounded by eventWriteDeadline, and waits for it while ctx
// lives. write must make its own reads on the context it is given, not on
// ctx: a read on an ended ctx fails as the write would have.
func (h *Handler) record(ctx context.Context, write func(context.Context)) {
	awaitWrite(ctx, h.recordBehind(ctx, write))
}

// awaitWrite waits for the write done closes for, while ctx lives.
func awaitWrite(ctx context.Context, done <-chan struct{}) {
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// recordBehind is record without the wait: it starts write and returns at
// once, with a channel closed when the write is done, so the call's answer
// never waits for the store's writer. Started from the handler, the write is
// one of the writes under way that Wait (and serve's WaitFor, before the
// database closes) waits for, as record's are. With Config.RecordsFirst, a
// test's, it waits as record does.
func (h *Handler) recordBehind(ctx context.Context, write func(context.Context)) <-chan struct{} {
	wctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), h.eventWriteDeadline(ctx, time.Now()))
	done := make(chan struct{})
	h.writes.Go(func() {
		defer close(done)
		defer cancel()
		write(wctx)
	})
	if h.recordsFirst {
		awaitWrite(ctx, done)
	}
	return done
}

// eventWriteBound is the least time an event write gets. A disk another
// program floods can stop taking writes for seconds, and a write that gives up
// then is a record lost for nothing: no answer waits for it.
const eventWriteBound = 9 * time.Second

// eventWriteDeadline is the deadline of an event write that starts at now:
// eventWriteBound from now, or the hook's bound (Config.Timeout) when that is
// longer, or the hook's own deadline when that is later, so a write never gets
// less time than it had on the hook's context. It never holds an answer (the
// hook stops waiting when its own context ends), so its size decides only
// how long a held store may keep a write waiting in the background; serve
// waits a second longer than eventWriteBound for the ones under way when it
// stops.
func (h *Handler) eventWriteDeadline(ctx context.Context, now time.Time) time.Time {
	d := now.Add(max(h.timeout, h.eventWrite))
	if dl, ok := ctx.Deadline(); ok && dl.After(d) {
		return dl
	}
	return d
}

// hookCall is one hook call as its hook errors name it: the hook, by its
// route's last word, and an id of the call's own.
type hookCall struct{ hook, id string }

// hookCallKey keys a request's hookCall.
type hookCallKey struct{}

// asCall serves next with the request named as one call of hook.
func asCall(hook string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id, err := core.NewID(); err == nil {
			r = r.WithContext(context.WithValue(r.Context(), hookCallKey{}, hookCall{hook: hook, id: id}))
		}
		next(w, r)
	}
}
