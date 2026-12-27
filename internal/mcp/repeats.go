package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// A waiting agent asks the same thing every few seconds and is told the same
// thing: that no message came, that the task has not moved, that the lock is
// still held. Logged one by one those answers were four fifths of an owner's
// event log, each a copy of the one before it and a write on the store's one
// writer connection.
//
// So a repeat is counted and not logged: the same caller asking the same tool
// for the same thing and answered the same. The first call is a tool.call event
// like any other, and so is every answer that differs from the one before it.
// The repeats between them are one tool.repeated event -- how many, from when
// to when -- written when the answer changes, when the asking has stopped for a
// repeatWindow, and every repeatWindow while it goes on.
//
// Only a call that changes nothing can be one: a read by its own annotation
// (hintRead), or a call its handler says is one (onlyReads, stillStands). An error is
// never a repeat, so a refusal is on record each time. The count lives in
// memory: a daemon that dies loses at most a window's worth of it, and never a
// call that said something new.

const (
	// repeatWindow is how long repeats are counted before they are written, and
	// how long after the last one the next is a call of its own again. The
	// console calls a part running when something came through it in the last
	// 15 minutes, so it is under that.
	repeatWindow = 10 * time.Minute
	// repeatSweepEvery is how often runs that stopped are looked for: by the
	// calls, and by KeepRepeats when none come.
	repeatSweepEvery = time.Minute
	// repeatRunsMax bounds the runs kept; past it a call is logged as it comes.
	repeatRunsMax = 4096
)

// repeatKey is who asked for what: the session and project the call is filed
// under, the account and the warrant executor it came from, the tool, and a
// digest of its arguments and of what else sets it apart (stillStands).
type repeatKey struct {
	tool, session, project, account, executor string
	args                                      [sha256.Size]byte
}

// repeatRun is one caller asking one thing again and again.
type repeatRun struct {
	// ctx carries the first call's values, not its end: what is written later is
	// stamped with its account.
	ctx context.Context
	// args are the call's as its event kept them, nil when it kept none.
	args   map[string]any
	answer [sha256.Size]byte

	n           int       // repeats counted since the last event
	since, last time.Time // the first and the newest of them
	slowestMS   int64
	asked       time.Time // the newest call, counted or not
	window      time.Time // when the count began
}

// repeatLine is a tool.repeated event to write.
type repeatLine struct {
	ctx              context.Context
	session, project string
	payload          map[string]any
}

// repeatLog holds the runs under way.
type repeatLog struct {
	mu    sync.Mutex
	runs  map[repeatKey]*repeatRun
	swept time.Time
}

// line is what r has counted as an event's payload, and starts the count
// again. Its caller checked that there is something to write.
func (r *repeatRun) line(k repeatKey, now time.Time) repeatLine {
	p := map[string]any{"tool": k.tool, "repeats": r.n, "since": core.FormatTime(r.since), "until": core.FormatTime(r.last),
		"duration_ms": r.slowestMS}
	if len(r.args) > 0 {
		p["args"] = r.args
	}
	r.n, r.slowestMS, r.window = 0, 0, now
	return repeatLine{ctx: r.ctx, session: k.session, project: k.project, payload: p}
}

// seen takes one call, and reports whether it is a repeat, which is not logged,
// and the lines due: of the run it ends or carries past its window, and of the
// runs that stopped.
func (l *repeatLog) seen(ctx context.Context, k repeatKey, args map[string]any, answer [sha256.Size]byte, now time.Time, durMS int64) (repeat bool, due []repeatLine) {
	l.mu.Lock()
	defer l.mu.Unlock()
	due = l.sweep(now)
	r := l.runs[k]
	if r != nil && r.answer == answer {
		if r.n == 0 {
			r.since = now
		}
		r.n++
		r.last, r.asked, r.slowestMS = now, now, max(r.slowestMS, durMS)
		if now.Sub(r.window) >= repeatWindow {
			due = append(due, r.line(k, now))
		}
		return true, due
	}
	if r != nil && r.n > 0 {
		due = append(due, r.line(k, now))
	}
	if r == nil && len(l.runs) >= repeatRunsMax {
		return false, due
	}
	if l.runs == nil {
		l.runs = map[repeatKey]*repeatRun{}
	}
	l.runs[k] = &repeatRun{ctx: context.WithoutCancel(ctx), args: args, answer: answer, asked: now, window: now}
	return false, due
}

// sweep forgets the runs nobody carried on, at most every repeatSweepEvery, and
// returns their lines. Its caller holds mu.
func (l *repeatLog) sweep(now time.Time) (due []repeatLine) {
	if now.Sub(l.swept) < repeatSweepEvery {
		return nil
	}
	l.swept = now
	for k, r := range l.runs {
		if now.Sub(r.asked) < repeatWindow {
			continue
		}
		if r.n > 0 {
			due = append(due, r.line(k, now))
		}
		delete(l.runs, k)
	}
	return due
}

// drain forgets every run and returns what they counted.
func (l *repeatLog) drain(now time.Time) (due []repeatLine) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, r := range l.runs {
		if r.n > 0 {
			due = append(due, r.line(k, now))
		}
	}
	l.runs = nil
	return due
}

// stopped is sweep for a caller that brings no call of its own.
func (l *repeatLog) stopped(now time.Time) []repeatLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sweep(now)
}

// KeepRepeats writes the count of a run that stopped though no call comes after
// it, until the function it returns is called: that ends it and writes what the
// runs under way have counted. serve calls it as it stops, before the database
// closes.
func (s *Server) KeepRepeats() (stop func()) {
	tick := time.NewTicker(repeatSweepEvery)
	end := s.keepRepeats(tick.C)
	return func() {
		tick.Stop()
		end()
	}
}

// keepRepeats is KeepRepeats on ticks.
func (s *Server) keepRepeats(ticks <-chan time.Time) (stop func()) {
	quit, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-quit:
				return
			case now := <-ticks:
				s.recordRepeats(s.repeats.stopped(now.UTC()))
			}
		}
	}()
	return func() {
		close(quit)
		<-ended
		s.recordRepeats(s.repeats.drain(time.Now().UTC()))
	}
}

// recordRepeats writes lines, best-effort as every event is.
func (s *Server) recordRepeats(lines []repeatLine) {
	for _, l := range lines {
		s.record(l.ctx, core.EventToolRepeated, l.session, l.project, "", l.payload)
	}
}

// repeated reports whether the call that answered result is a repeat of the
// caller's last one, and writes the counts that are due either way. kept are
// the call's arguments as its event keeps them.
func (s *Server) repeated(ctx context.Context, req mcp.CallToolRequest, result *mcp.CallToolResult, session, project string, kept map[string]any, durMS int64) bool {
	if result == nil || result.IsError {
		return false
	}
	var stands string
	reads := s.readTools[req.Params.Name]
	if slot, ok := ctx.Value(attributionSlotKey{}).(*attributionSlot); ok {
		stands, reads = slot.stands, reads || slot.reads
	}
	if stands == "" && !reads {
		return false
	}
	args, err := json.Marshal(req.GetArguments()) // a map's keys are sorted
	if err != nil {
		return false
	}
	answer := sha256.Sum256([]byte(contentText(result)))
	if stands != "" {
		answer = sha256.Sum256([]byte(stands))
	}
	if run, err := lkRun(req); err == nil && run != "" { // one session's lock runs wait apart
		args = append(append(args, 0), run...)
	}
	repeat, due := s.repeats.seen(ctx, repeatKey{tool: req.Params.Name, session: session, project: project,
		account: access.AccountOf(ctx), executor: access.ExecutorOf(ctx), args: sha256.Sum256(args)},
		kept, answer, time.Now().UTC(), durMS)
	s.recordRepeats(due)
	return repeat
}

// onlyReads marks a call of a tool that may write as a read: whatever it did,
// its answer says, so one answered as the last was did nothing new.
func onlyReads(ctx context.Context) {
	if slot, ok := ctx.Value(attributionSlotKey{}).(*attributionSlot); ok {
		slot.reads = true
	}
}

// stillStands marks the call as one that left things as they were and says in
// words where they stand, for a tool that is no read: a call whose words are
// those of the caller's last one is a repeat of it, whatever times its answer
// names.
func stillStands(ctx context.Context, words string) {
	if slot, ok := ctx.Value(attributionSlotKey{}).(*attributionSlot); ok {
		slot.stands = words
	}
}
