package push

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/notify"
)

const (
	// spacing is the least time between two pushes to one phone, and the first
	// wait after a push service that did not take one.
	spacing = 10 * time.Second
	// longestRetry bounds how far the waits grow. A Retry-After may ask for
	// more, up to worth.
	longestRetry = 5 * time.Minute
	// readBound bounds what one look at the log and the Store may take, and the
	// waits after one that failed double between the two others.
	readBound   = 30 * time.Second
	readFloor   = 5 * time.Second
	readCeiling = 5 * time.Minute
)

// Config wires a Worker.
type Config struct {
	Watch  *notify.Watch
	Store  Store
	Sender *Sender
	// Enabled reports whether the owner has the phones on. It is asked before
	// the Store is, at every turn; nil means they are.
	Enabled func(context.Context) bool
	Logger  *slog.Logger
}

// Worker sends the pushes. One per daemon.
type Worker struct {
	cfg     Config
	send    func(context.Context, Subscription, notify.Signal) Result // Sender.Send
	changed chan struct{}
	done    chan struct{}
}

// New returns a Worker. It starts nothing and reads nothing.
func New(cfg Config) *Worker {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Worker{cfg: cfg, send: cfg.Sender.Send, changed: make(chan struct{}, 1)}
}

// Run starts the worker, which ends with ctx. Call it at most once.
func (w *Worker) Run(ctx context.Context) {
	w.done = make(chan struct{})
	w.Changed() // whoever is registered already
	go func() {
		defer close(w.done)
		w.loop(ctx)
	}()
}

// Wait blocks until the worker has returned, at once when it never ran: end
// Run's context first, and close the database after.
func (w *Worker) Wait() {
	if w.done != nil {
		<-w.done
	}
}

// Changed says that a phone registered, that one was revoked, or that the owner
// switched the phones on or off. It never blocks. A change made by another
// process is noticed at the next signal, before anything is sent.
func (w *Worker) Changed() {
	select {
	case w.changed <- struct{}{}:
	default:
	}
}

// phone is what the worker holds of one registration.
type phone struct {
	sub Subscription
	// read is the cursor up to which the signals were read; sub.Cursor's until
	// something was.
	read string
	// due is that there may be something to read or to send.
	due bool
	// say is what the next push names, and has no ID when there is nothing.
	say notify.Signal
	// tried is when say was first pushed, zero before.
	tried time.Time
	// failed counts the pushes in a row that ended Later, and until is when
	// the endpoint may be asked again after one.
	failed int
	until  time.Time
	// stop ends the push that is under way, nil when none is.
	stop context.CancelFunc
}

// answer is a finished push.
type answer struct {
	device, id string
	res        Result
}

// line is the worker's state: only loop's goroutine touches it.
type line struct {
	*Worker
	follower *notify.Follower
	more     <-chan struct{}
	phones   map[string]*phone    // by Device
	last     map[string]time.Time // by Device: when its last push began
	list     bool                 // the registrations may have changed
	answers  chan answer
	underway int
	// readFailed counts the looks in a row that failed, and readAgain is when
	// the next one may be.
	readFailed int
	readAgain  time.Time
}

func (w *Worker) loop(ctx context.Context) {
	l := &line{Worker: w, phones: map[string]*phone{}, last: map[string]time.Time{}, answers: make(chan answer)}
	defer l.end(ctx)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		timer.Stop()
		if at, ok := l.next(); ok {
			timer.Reset(time.Until(at))
		}
		select {
		case <-ctx.Done():
			return
		case <-w.changed:
			l.list = true
		case _, open := <-l.more:
			if !open { // the watch ends with the daemon
				return
			}
			for _, p := range l.phones {
				p.due = true
			}
		case a := <-l.answers:
			l.underway--
			l.answered(ctx, a)
		case <-timer.C:
		}
		if err := l.turn(ctx); err != nil {
			if ctx.Err() != nil || errors.Is(err, notify.ErrStopped) {
				return
			}
			wait := backoff(l.readFailed, readFloor, readCeiling)
			l.readFailed++
			l.readAgain = time.Now().Add(wait)
			w.cfg.Logger.Warn("push: read what waits", "error", err, "retry_in", wait)
		}
	}
}

// end stops what is under way and waits for it. A push the push service took
// is still written down, so the next start does not repeat it.
func (l *line) end(ctx context.Context) {
	for _, p := range l.phones {
		if p.stop != nil {
			p.stop()
		}
	}
	for ; l.underway > 0; l.underway-- {
		if a := <-l.answers; a.res.Outcome == Sent || a.res.Outcome == Gone {
			l.answered(ctx, a)
		}
	}
	l.unfollow()
}

func (l *line) unfollow() {
	if l.follower != nil {
		l.follower.Close()
		l.follower, l.more = nil, nil
	}
}

// free is when p may be pushed, whatever there is to say.
func (l *line) free(p *phone) time.Time {
	at := p.until
	if last, pushed := l.last[p.sub.Device]; pushed && last.Add(spacing).After(at) {
		at = last.Add(spacing)
	}
	return at
}

// ready reports whether p has a turn now.
func (l *line) ready(p *phone, now time.Time) bool {
	return p.due && p.stop == nil && !now.Before(l.free(p))
}

// next is when the next turn is due, if one is.
func (l *line) next() (at time.Time, ok bool) {
	if l.list {
		at, ok = time.Now(), true
	}
	for _, p := range l.phones {
		if p.due && p.stop == nil {
			if free := l.free(p); !ok || free.Before(at) {
				at, ok = free, true
			}
		}
	}
	if ok && at.Before(l.readAgain) {
		at = l.readAgain
	}
	return at, ok
}

// turn does what is due now, and nothing, not a query, when nothing is.
func (l *line) turn(ctx context.Context) error {
	now := time.Now()
	due := l.list
	for _, p := range l.phones {
		due = due || l.ready(p, now)
	}
	if !due || now.Before(l.readAgain) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, readBound)
	defer cancel()
	// The registrations are read before every push: one that another process
	// removed is pushed no more.
	var subs []Subscription
	if l.cfg.Enabled == nil || l.cfg.Enabled(ctx) {
		var err error
		if subs, err = l.cfg.Store.PushSubscriptions(ctx); err != nil {
			return fmt.Errorf("registrations: %w", err)
		}
	}
	l.adopt(subs, now)
	l.list = false
	for _, p := range l.phones {
		if !l.ready(p, now) {
			continue
		}
		if err := l.look(ctx, p); err != nil {
			return err
		}
		p.due = false
		if p.say.ID != "" {
			l.push(ctx, p)
		} else {
			l.settle(ctx, p)
		}
	}
	l.readFailed = 0
	return nil
}

// adopt takes subs as the registrations there are: it follows while there is
// one, and drops, with its push, what is there no more.
func (l *line) adopt(subs []Subscription, now time.Time) {
	for device, p := range l.phones {
		if !slices.ContainsFunc(subs, func(s Subscription) bool { return s.ID == p.sub.ID && s.Device == device }) {
			if p.stop != nil {
				p.stop()
			}
			delete(l.phones, device)
		}
	}
	for _, s := range subs {
		if l.phones[s.Device] == nil {
			l.phones[s.Device] = &phone{sub: s, read: s.Cursor, due: true}
		}
	}
	for device, last := range l.last {
		if now.Sub(last) >= spacing {
			delete(l.last, device)
		}
	}
	switch {
	case len(l.phones) == 0:
		l.unfollow()
	case l.follower == nil:
		l.follower = l.cfg.Watch.Follow(nil)
		l.more = l.follower.More()
	}
}

// look reads the signals p has not been told of, and leaves in p.say the newest
// one whose item still waits.
func (l *line) look(ctx context.Context, p *phone) error {
	var news []notify.Signal
	read := p.read
	for {
		sigs, err := l.follower.After(ctx, read, 0)
		if errors.Is(err, notify.ErrUnknownCursor) {
			return l.restart(ctx, p)
		}
		if err != nil {
			return err
		}
		if len(sigs) == 0 {
			break
		}
		news = append(news, sigs...)
		read = sigs[len(sigs)-1].ID
	}
	if len(news) > 0 || p.say.ID != "" {
		m, err := l.follower.Now(ctx)
		if err != nil {
			return err
		}
		if p.say.ID != "" {
			news = append([]notify.Signal{p.say}, news...)
		}
		p.name(newestWaiting(news, m.Waiting))
	}
	p.read = read
	return nil
}

// restart starts a phone whose cursor is no signal of this log at now. One that
// had a cursor missed something nobody can tell, so it is told of the newest
// thing that waits; a phone that is new here has just drawn its list. The new
// cursor is stored first, so no restart tells it twice.
func (l *line) restart(ctx context.Context, p *phone) error {
	m, err := l.follower.Now(ctx)
	if err != nil {
		return err
	}
	if err := l.cfg.Store.AdvancePush(ctx, p.sub.ID, m.Cursor); err != nil {
		return fmt.Errorf("cursor: %w", err)
	}
	missed := p.read != ""
	p.read, p.sub.Cursor = m.Cursor, m.Cursor
	if missed && len(m.Waiting) > 0 {
		p.name(m.Waiting[len(m.Waiting)-1])
	}
	return nil
}

// newestWaiting is the last of news that is in waiting, and no signal when none
// is.
func newestWaiting(news, waiting []notify.Signal) notify.Signal {
	ids := make(map[string]bool, len(waiting))
	for _, s := range waiting {
		ids[s.ID] = true
	}
	for _, s := range slices.Backward(news) {
		if ids[s.ID] {
			return s
		}
	}
	return notify.Signal{}
}

// name sets what the next push says. Another signal is another message, with
// its own time to be tried in.
func (p *phone) name(s notify.Signal) {
	if s.ID != p.say.ID {
		p.say, p.tried = s, time.Time{}
	}
}

// push sends p.say, beside the loop.
func (l *line) push(ctx context.Context, p *phone) {
	now := time.Now()
	l.last[p.sub.Device] = now
	if p.tried.IsZero() {
		p.tried = now
	}
	// It outlives the turn, whose context bounds the reads alone.
	ctx, p.stop = context.WithCancel(context.WithoutCancel(ctx))
	sub, sig := p.sub, p.say
	l.underway++
	go func() { l.answers <- answer{device: sub.Device, id: sub.ID, res: l.send(ctx, sub, sig)} }()
}

// answered does what a finished push asks for. The daemon may be stopping: what
// happened is written down all the same.
func (l *line) answered(ctx context.Context, a answer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readBound)
	defer cancel()
	p := l.phones[a.device]
	if p == nil || p.sub.ID != a.id {
		return // revoked, or registered again: the new one reads for itself
	}
	p.stop()
	p.stop = nil
	res, now := a.res, time.Now()
	var retry time.Duration
	if res.Outcome == Later {
		retry = max(backoff(p.failed, spacing, longestRetry), res.wait)
		p.failed++
		p.until = now.Add(retry)
		if p.until.Sub(p.tried) > worth {
			res.Outcome = GaveUp
		}
	} else {
		p.failed = 0
	}
	l.log(p, res, retry)
	if res.Outcome == Gone {
		if err := l.cfg.Store.DeletePush(ctx, a.id); err != nil {
			l.cfg.Logger.Warn("push: remove a registration", "phone", a.device, "error", err)
		} else {
			delete(l.phones, a.device)
			if len(l.phones) == 0 {
				l.unfollow()
			}
			return
		}
	}
	if err := l.cfg.Store.RecordPush(ctx, a.id, res); err != nil {
		l.cfg.Logger.Warn("push: keep a result", "phone", a.device, "error", err)
	}
	if res.Outcome == Later {
		p.due = true
		return
	}
	p.name(notify.Signal{})
	l.settle(ctx, p)
}

// settle stores that everything p has read is dealt with. A cursor that could
// not be stored is stored with the next one; until then a restart may repeat a
// push.
func (l *line) settle(ctx context.Context, p *phone) {
	if p.read == p.sub.Cursor {
		return
	}
	if err := l.cfg.Store.AdvancePush(ctx, p.sub.ID, p.read); err != nil {
		l.cfg.Logger.Warn("push: keep a cursor", "phone", p.sub.Device, "error", err)
		return
	}
	p.sub.Cursor = p.read
}

// log says what became of a push: the host of an endpoint and never more of it.
func (l *line) log(p *phone, res Result, retry time.Duration) {
	args := []any{"phone", p.sub.Device, "host", p.sub.Host(), "outcome", string(res.Outcome)}
	if res.Status != 0 {
		args = append(args, "status", res.Status)
	}
	if res.Why != "" {
		args = append(args, "why", res.Why)
	}
	if res.cause != nil {
		args = append(args, "error", res.cause)
	}
	if res.Outcome == Later {
		args = append(args, "retry_in", retry)
	}
	level := slog.LevelWarn
	if res.Outcome == Sent || (res.Outcome == Later && p.failed > 1) {
		level = slog.LevelDebug // a run of failures is one line, and the end of it another
	}
	l.cfg.Logger.Log(context.Background(), level, "push: "+string(res.Outcome), args...)
}

// backoff is the wait after a failure that failures came before: floor, doubled
// each time, at most ceiling.
func backoff(failures int, floor, ceiling time.Duration) time.Duration {
	wait := floor
	for range failures {
		if wait *= 2; wait >= ceiling {
			return ceiling
		}
	}
	return wait
}
