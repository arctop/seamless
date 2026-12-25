package console

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

// Every console answer to a signed-in request says how long its handler took,
// in a Server-Timing header: `handler;dur=12.3`, in milliseconds. A browser's
// network panel shows it beside each request and `curl -D -` prints it, so
// "which screen is slow on the server" is read off a page load instead of
// measured with a script.
//
// What is timed is the handler up to the first byte it sends: from the moment
// the registered handler is entered (after the mux has matched the route)
// until it writes its status line. A header cannot follow the body, so this
// is the last moment the number can be said, and it is the right number: a
// page, a patch, a fragment and a JSON answer are each built whole in a
// buffer before anything is written (render.go), so the first byte comes
// after the sign-in check, every query and the template's execution. Only
// copying the finished bytes to the connection is left out. For the event
// stream, which never ends, it is the time to open the stream.
//
// An answer to a request that is not signed in carries no such header. The
// number is the handler's alone, with nothing of the network in it, and
// another local account can reach the port before sign-in: published on the
// login page, a sign-in ceremony, a pairing code or a refusal, it would be a
// clean timing oracle on paths that were not written with one in mind. So
// the wrapper only measures, and auth decides: where it passes a request on
// to its handler it calls serverTimingSignedIn, once, with the credential it
// already read. A route registered outside auth (the static files, the login
// and sign-in routes) is never stamped, whoever asks.

// serverTimingHeader is the response header that carries the handler's time.
const serverTimingHeader = "Server-Timing"

// serverTimingKey is the context key of a request's serverTimingMark.
type serverTimingKey struct{}

// serverTimingMark is what auth tells the wrapper about one request: that it
// is signed in. The wrapper puts it in the request's context and reads it
// when the handler sends its first byte.
type serverTimingMark struct{ signedIn bool }

// serverTimingSignedIn says the request is signed in, so its answer may carry
// its handler's time. auth calls it where it passes the request on, and
// nothing else does. Outside serverTimed it does nothing.
func serverTimingSignedIn(r *http.Request) {
	if mark, ok := r.Context().Value(serverTimingKey{}).(*serverTimingMark); ok {
		mark.signedIn = true
	}
}

// serverTimed wraps a console handler so its answer to a signed-in request
// carries Server-Timing. Register routes every handler through it, beside
// secured, so a route added later is timed without knowing about it.
func serverTimed(next http.HandlerFunc) http.HandlerFunc {
	return serverTimedBy(time.Now, next)
}

// serverTimedBy is serverTimed reading the clock it is given (a test's).
func serverTimedBy(now func() time.Time, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mark := &serverTimingMark{}
		tw := &timingWriter{ResponseWriter: w, now: now, began: now(), mark: mark}
		r = r.WithContext(context.WithValue(r.Context(), serverTimingKey{}, mark))
		if _, ok := w.(http.Flusher); ok {
			// The event stream asks its writer whether it can flush, and
			// refuses to stream when it cannot: only a writer over one that
			// flushes says it does.
			next(timingFlusher{tw}, r)
		} else {
			next(tw, r)
		}
		// A handler that wrote nothing: net/http sends the header once the
		// handler has returned, so it can still be stamped here.
		tw.stamp()
	}
}

// timingWriter stamps Server-Timing on the header the moment the handler
// commits it, when the request is signed in, and is the handler's writer in
// every other way.
type timingWriter struct {
	http.ResponseWriter
	now     func() time.Time
	began   time.Time
	mark    *serverTimingMark
	stamped bool
}

// stamp writes the header once, when the handler commits its answer: the
// time from the handler's start to now, in milliseconds to a tenth, and only
// on an answer to a signed-in request. It adds to a Server-Timing the
// handler set itself.
func (t *timingWriter) stamp() {
	if t.stamped {
		return
	}
	t.stamped = true
	if !t.mark.signedIn {
		return
	}
	ms := float64(t.now().Sub(t.began).Microseconds()) / 1000
	t.Header().Add(serverTimingHeader, "handler;dur="+strconv.FormatFloat(ms, 'f', 1, 64))
}

func (t *timingWriter) WriteHeader(code int) {
	// An informational answer (103 Early Hints) is not the handler's answer:
	// the status line that follows it is. 101 ends the exchange.
	if code >= 200 || code == http.StatusSwitchingProtocols {
		t.stamp()
	}
	t.ResponseWriter.WriteHeader(code)
}

func (t *timingWriter) Write(b []byte) (int, error) {
	t.stamp()
	return t.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the writer underneath (the event
// stream clears its read deadline through it).
func (t *timingWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// timingFlusher is a timingWriter over a writer that can flush.
type timingFlusher struct{ *timingWriter }

// Flush sends what is written so far. A flush before any write sends the
// header, so it is stamped first.
func (t timingFlusher) Flush() {
	t.stamp()
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
