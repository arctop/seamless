package console

import (
	"context"
	"net/http"
)

// A page's reads that need nothing of each other run side by side: the handles
// a page reads through keep a few connections (store.Views, the hook readers'
// pool), and SQLite serves them at once. What a page is drawn through
// (sinceShown) is still read before anything it shows.

// soon starts read on its own and returns what waits for its answer. A panic
// of read is the waiter's, so it ends the request it belongs to and never the
// daemon. Every soon is waited for before its handler returns: the request's
// context ends with it.
func soon[T any](read func() T) (wait func() T) {
	var (
		value  T
		broken any
		done   = make(chan struct{})
	)
	go func() {
		defer close(done)
		defer func() { broken = recover() }()
		value = read()
	}()
	return func() T {
		<-done
		if broken != nil {
			panic(broken)
		}
		return value
	}
}

// answer is a read's figure and its error, for soon.
type answer[T any] struct {
	value T
	err   error
}

// soonErr is soon for a read that can fail.
func soonErr[T any](read func() (T, error)) (wait func() (T, error)) {
	w := soon(func() answer[T] {
		v, err := read()
		return answer[T]{v, err}
	})
	return func() (T, error) {
		a := w()
		return a.value, a.err
	}
}

// navAheadKey is the context key of the sidebar's counts read ahead.
type navAheadKey struct{}

// navAhead starts reading the sidebar's counts for a page that is about to
// read its own: withChrome waits for them there and reads none of its own. A
// request that draws no sidebar (JSON, a fragment) is left as it is.
func (s *Service) navAhead(r *http.Request) *http.Request {
	q := r.URL.Query()
	if wantsJSON(r) || q.Has("peek") || q.Has("reader") {
		return r
	}
	ctx := r.Context()
	wait := soon(func() navCounts { return s.navCounts(ctx, s.effectiveFeatures(ctx)) })
	return r.WithContext(context.WithValue(ctx, navAheadKey{}, wait))
}

// navOf is the sidebar's counts: the ones navAhead began to read, else read
// now.
func navOf(ctx context.Context, read func() navCounts) navCounts {
	if wait, ok := ctx.Value(navAheadKey{}).(func() navCounts); ok {
		return wait()
	}
	return read()
}
