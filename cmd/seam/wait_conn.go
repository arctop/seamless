package main

// The connection a waiting command polls on (seam task wait, seam board wait).
// A wait rides out a daemon restart (an automatic update performs one) and a
// daemon too busy to answer: a poll that meets a fault (daemon_fault.go: a
// refused dial, a 5xx, a tool error the daemon marked as its own failure) is
// asked again, on dialretry.go's backoff, until twDialBudget is spent. Every
// poll is a read, so asking again is always safe. A refusal is an answer, and
// ends the wait at once.
//
// A restart between two polls is never seen as one: the connection's session
// id is stateless, so the next poll is answered as usual. The CLI says what
// it is on every request (clientHeader), so a restarted daemon still answers
// it with counts and marks the answer as the CLI's (seamCLIMetaKey). A daemon
// older than both knows the CLI only by its initialize, which a restart
// forgets, and the wait would never wake. So an unmarked answer drops the
// connection, and the next poll dials afresh: against such a daemon every
// poll does, and its initialize names the CLI each time.

import (
	"context"
	"fmt"
	"net/http"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
)

// waitConn is a waiting command's connection: dialed on its first poll, and
// afresh after the daemon went away.
type waitConn struct {
	e *env
	// name is the command, as its outage line names it.
	name  string
	retry *dialRetry
	cli   *mcpclient.Client
	// saidDown is set once the wait has said the daemon is not answering, until
	// it answers: an outage is said once.
	saidDown bool
}

// newWaitConn is the connection command name polls on, on the wait's retry
// policy (twNewRetry).
func newWaitConn(e *env, name string) waitConn {
	return waitConn{e: e, name: name, retry: twNewRetry(twDialBudget)}
}

// call asks a tool once, and returns its answer and what the daemon says waits
// for the wait's session. A poll that meets a fault -- refused while the daemon
// restarts, or a 503 from one too busy to read what it needs -- is asked again
// after dialBackoff until twDialBudget is spent; anything else the daemon
// answers, a refusal included, is the answer.
func (w *waitConn) call(ctx context.Context, tool string, args map[string]any) (map[string]any, pendingCounts, error) {
	start := w.retry.now()
	for n := 1; ; n++ {
		out, counts, err := w.ask(ctx, tool, args)
		if err == nil && !counts.cli {
			w.hangUp()
		}
		if !isFault(err) {
			w.saidDown = false
			return out, counts, err
		}
		elapsed := w.retry.now().Sub(start)
		if ctx.Err() != nil || elapsed >= w.retry.budget {
			return nil, pendingCounts{}, fmt.Errorf("seamlessd did not answer for %s: %w",
				elapsed.Round(100*time.Millisecond), err)
		}
		if !w.saidDown {
			w.saidDown = true
			if isDialError(err) {
				fmt.Fprintf(w.e.stderr, "%s: seamlessd is not answering; dialing it again for up to %s\n", w.name, w.retry.budget)
			} else {
				fmt.Fprintf(w.e.stderr, "%s: seamlessd did not answer; asking it again for up to %s: %s\n", w.name, w.retry.budget, err)
			}
		}
		if werr := w.retry.wait(ctx, min(w.retry.backoff(n), w.retry.budget-elapsed)); werr != nil {
			return nil, pendingCounts{}, werr
		}
	}
}

// ask calls tool on the wait's connection, dialing one first when it has none.
// An error that is the daemon's fault rather than its answer is marked as one
// (isFault).
func (w *waitConn) ask(ctx context.Context, tool string, args map[string]any) (map[string]any, pendingCounts, error) {
	ctx, status := withCallStatus(ctx)
	if w.cli == nil {
		cli, _, err := w.e.dial(ctx)
		if err != nil {
			return nil, pendingCounts{}, markFault(err, status.Load())
		}
		w.cli = cli
		status.Store(0) // the dial's: the call's own is what counts from here
	}
	// A wait reads where a task stands, never its body; a tool that answers no
	// task ignores the key.
	out, counts, err := callToolNotices(ctx, w.cli, tool, args, map[string]any{taskRowsMetaKey: true})
	// A 5xx and a tool error the daemon marked came over a connection that
	// works, and is kept: a busy daemon is not asked to open another.
	works := isFault(err) || status.Load() >= http.StatusInternalServerError
	if err = markFault(err, status.Load()); isFault(err) && !works {
		// The connection went with the daemon. It is dropped, not closed:
		// closing would send its session's DELETE into the refused port.
		w.cli = nil
	}
	return out, counts, err
}

// withheld is the error that ends a wait whose session the daemon does not
// know for its caller's own: it says that it does not tell what waits there
// (pendingCounts.withheld), so the wait would only run out its time. session is
// the --session the wait was given, "" for none.
func (w *waitConn) withheld(session string) error {
	whose := "the session it acts as"
	if session != "" {
		whose = "session " + printable(session)
	}
	return fmt.Errorf("%s would never wake for what waits for %s: Seamless tells that only to the session's own agent, and "+
		"does not know this shell for its. Wait as your own session (leave --session off), or bind to that one with "+
		"session_start and wait again, or read its messages with board_read", w.name, whose)
}

// hangUp drops the wait's connection, if it has one.
func (w *waitConn) hangUp() {
	if w.cli != nil {
		_ = w.cli.Close()
		w.cli = nil
	}
}
