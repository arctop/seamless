package main

// A fault of the daemon, told from an answer. A lock wait asks the same
// question every few seconds for as long as an hour, so it meets the daemon at
// its worst: restarting, or too loaded to read what it needs. "Not now" then
// must never read as "no" -- a wait that takes a 503 for a refusal gives up a
// place it still has, and a job that must not run beside its kind goes without
// its lock.
//
// A fault is a call that got no answer (a refused dial, a connection that
// broke, one that ran out of its time), a 5xx, or a tool error the daemon
// marked as its own failure (retryableMetaKey). Everything else is an answer: a
// refusal, a 4xx, a tool that is not there. A certificate that does not verify
// is no fault either: no retry clears it.
//
// The status is read where the response arrives (statusTransport), since the
// MCP client reports it in an error's text alone.

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/mark3labs/mcp-go/client/transport"
)

// retryableMetaKey is the _meta key that marks a tool error as the daemon's own
// failure (internal/mcp's RetryableMetaKey; call_catalog_test holds the two
// equal).
const retryableMetaKey = "seamless/retryable"

// faultError marks err as a fault: the call may be answered if it is made again.
// It reads as err.
type faultError struct{ err error }

func (f *faultError) Error() string { return f.err.Error() }
func (f *faultError) Unwrap() error { return f.err }

// isFault reports whether err is marked as a fault.
func isFault(err error) bool {
	var f *faultError
	return errors.As(err, &f)
}

// callStatusKey carries one call's *atomic.Int32 to statusTransport.
type callStatusKey struct{}

// withCallStatus returns ctx for a call to the daemon, and where the HTTP
// status of its last response is kept: 0 while none arrived.
func withCallStatus(ctx context.Context) (context.Context, *atomic.Int32) {
	at := new(atomic.Int32)
	return context.WithValue(ctx, callStatusKey{}, at), at
}

// statusTransport keeps each response's status for the call that asked for it
// (withCallStatus), and changes nothing.
type statusTransport struct{ next http.RoundTripper }

func (t statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if at, ok := r.Context().Value(callStatusKey{}).(*atomic.Int32); ok && err == nil {
		at.Store(int32(resp.StatusCode))
	}
	return resp, err
}

// CloseIdleConnections closes the wrapped transport's, as http.Client asks.
func (t statusTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// markFault marks err as a fault when it is one, given the status of the call's
// last response (0 for none), and returns it as it is otherwise.
func markFault(err error, status int32) error {
	if err == nil || isFault(err) {
		return err
	}
	if isDialError(err) || status >= http.StatusInternalServerError {
		return &faultError{err}
	}
	// Past those, only a call the transport gave up on: nothing came back, or
	// a success broke off before its end.
	var (
		broke *transport.Error
		cert  *tls.CertificateVerificationError
	)
	if !errors.As(err, &broke) || errors.As(err, &cert) {
		return err
	}
	if status == 0 || (status >= 200 && status < 300) {
		return &faultError{err}
	}
	return err
}

// untilAnswered makes call until its answer is no fault or ctx is done, on
// dialBackoff, and returns its last error.
func untilAnswered(ctx context.Context, call func(context.Context) error) error {
	for n := 1; ; n++ {
		err := call(ctx)
		if !isFault(err) || waitCtx(ctx, dialBackoff(n)) != nil {
			return err
		}
	}
}

// outage follows a wait's faults: how many in a row, so each pause is longer
// than the one before, and what the wait says of them, once when they begin and
// once when they end.
type outage struct {
	e *env
	// name is the command, as its lines name it.
	name string
	n    int
	last error
}

// failed notes a fault and returns how long to wait before asking again: twice
// as long after each, from lqRetryEvery to four times it. That stays far inside
// core.RepoLockWaitLease, so a wait whose daemon answers within it keeps its
// place in a queue.
func (o *outage) failed(err error) time.Duration {
	o.last = err
	if o.n++; o.n == 1 {
		o.say("seamlessd did not answer; asking again: " + err.Error())
	}
	return lqRetryEvery << min(o.n-1, 2)
}

// answered notes that the daemon answered.
func (o *outage) answered() {
	if o.n > 0 {
		o.say("seamlessd answers again")
	}
	o.n, o.last = 0, nil
}

// say writes one of the outage's lines.
func (o *outage) say(line string) { fmt.Fprintln(o.e.stderr, o.name+": "+line) }

// words is what a wait that ended during an outage adds to its last line, ""
// when the daemon was answering.
func (o *outage) words() string {
	if o.last == nil {
		return ""
	}
	return "; seamlessd was not answering: " + o.last.Error()
}
