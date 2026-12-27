package main

// seam board wait -- wait until a message board message waits for the session
// the wait acts as. It is made for an agent harness's background mode, as seam
// task wait is (task_wait.go): the command exits when a message waits, and the
// agent is re-invoked then. A waiting agent makes no prompt and no tool call,
// so this is how a message reaches it at all.
//
// It never takes a message. Each poll is one board_read sent=true limit=1 --
// a read of the record, which moves no read cursor -- and the daemon answers
// every seam call with how many messages wait (a count in the result's _meta,
// markPendingNotices); the agent's first tool call or prompt after the wake
// shows them. Like seam task wait, it rides out a daemon restart (waitConn).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var boardWaitCmd = spec("board wait", groupBoard, "wait until a message waits for this session (it stays waiting)",
	noArgs(), bindBoardWait, runBoardWait).withLong(`Asks the daemon every --interval whether a message waits for the session the
wait acts as, and exits when one does. The wait never takes a message: your
next Seamless tool call or prompt, as that session, shows it, or seam board
read takes it. Run it in your shell's background mode, so you are woken when
it exits. Where hooks bind your shell's seam calls to your session the wait
acts as it; elsewhere pass --session. The server tells what waits for a
session only to its own agent: for another agent's the wait ends at once and
says so.

Each ask is one board_read sent=true limit=1, which marks nothing read. The
one line it prints:

  seam board wait: <n> messages waiting; <seconds>s

Exit 0 when a message waits, 124 when --timeout ends the wait (the line says
timeout), 1 on a refusal or an error (the board switched off on the server and
another agent's session among them), 2 on a bad command line. A daemon restart
does not end the wait: it dials the daemon again for up to 30s.`)

const (
	// bwDefaultTimeout and bwDefaultInterval are task wait's: a waiting
	// agent's wait is bounded the same way, and each ask is a tool call the
	// daemon logs.
	bwDefaultTimeout  = twDefaultTimeout
	bwDefaultInterval = twDefaultInterval
)

type boardWaitOpts struct {
	timeout, interval *time.Duration
	session           *string
}

func bindBoardWait(fs *flag.FlagSet) *boardWaitOpts {
	o := &boardWaitOpts{timeout: new(time.Duration), interval: new(time.Duration)}
	*o.timeout, *o.interval = bwDefaultTimeout, bwDefaultInterval
	fs.Var(&twDurationValue{val: o.timeout, want: "a positive duration, such as 30m or 4h"}, "timeout",
		"give up after `DURATION`, exiting 124")
	fs.Var(&twDurationValue{val: o.interval, floor: &twIntervalFloor, want: "a duration of at least 2s, such as 10s or 1m"},
		"interval", "ask every `DURATION` (each ask is one board_read call)")
	o.session = actorSessionFlag(fs)
	return o
}

func runBoardWait(ctx context.Context, e *env, o *boardWaitOpts, _ []string) error {
	conn := newWaitConn(e, "seam board wait")
	defer conn.hangUp()
	sig, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The deadline bounds every ask too, so a daemon that takes a request and
	// never answers cannot hold the wait past it.
	ctx, cancel := context.WithTimeout(sig, *o.timeout)
	defer cancel()
	start := e.clock()
	args := map[string]any{"sent": true, "limit": 1, "session": *o.session}
	for ctx.Err() == nil {
		_, counts, err := conn.call(ctx, "board_read", args)
		switch {
		case err != nil && ctx.Err() == nil:
			// A refusal or an error, never the deadline or an interrupt; a
			// server that lists no board_read has the board off.
			if conn.cli != nil {
				if off := boardServed(ctx, conn.cli, "board_read"); off != nil {
					return off
				}
			}
			return err
		case err == nil && counts.messages > 0:
			_, werr := fmt.Fprintf(e.stdout, "seam board wait: %d %s waiting; %ds\n", counts.messages,
				bwMessages(counts.messages), bwSeconds(e.clock().Sub(start)))
			return werr
		case err == nil && counts.withheld:
			return conn.withheld(*o.session)
		}
		next := time.NewTimer(*o.interval)
		select {
		case <-next.C:
		case <-ctx.Done():
		}
		next.Stop()
	}
	if sig.Err() != nil {
		return errors.New("the board wait was interrupted")
	}
	if _, err := fmt.Fprintf(e.stdout, "seam board wait: timeout; %ds\n", bwSeconds(e.clock().Sub(start))); err != nil {
		return err
	}
	return &bwTimeoutError{after: *o.timeout}
}

// bwMessages is "message" or "messages", as n says.
func bwMessages(n int) string {
	if n == 1 {
		return "message"
	}
	return "messages"
}

// bwSeconds is a wait's length in whole seconds, never negative.
func bwSeconds(d time.Duration) int64 { return int64(max(d, 0) / time.Second) }

// bwTimeoutError is a board wait whose --timeout ran out: exit 124.
type bwTimeoutError struct{ after time.Duration }

func (e *bwTimeoutError) Error() string {
	return fmt.Sprintf("timed out after %s waiting for a message", e.after)
}

func (e *bwTimeoutError) seamExitCode() int { return twExitTimeout }
