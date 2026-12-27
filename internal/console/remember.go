package console

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// What describes the past is read once and kept for a moment.
//
// A page is made of two sorts of reads. What waits, what runs and what can
// start is read anew every time: the owner acts on it. How things went (reach,
// coverage, a month of the Diary, a plan's tokens) walks weeks of the event
// log for a figure that is the same a few seconds later, and on a server with
// a long history those walks were most of every page's time. They go through
// remember, which answers with the last figure at once and reads it again
// behind the page when it has aged.
//
//   - The key holds the read handle itself. A request that may see less, or
//     more, reads another handle (store.Views keeps one for each set of hidden
//     projects), so a figure counted with a locked project in it is never
//     shown to a request that does not hold that project open.
//   - An owner's act ages everything (post, in Register): the page that
//     answers it comes at once with the figures as they stood, which are read
//     again behind it, and the next refresh has what the owner changed.
//   - A figure may name a memory, and a memory can move into a project the
//     handle hides: a move, or a change of a project's isolation, forgets what
//     was read before it (movedStamp).
//   - Never remember a queue, a count the sidebar draws, a gate, or anything a
//     decision is taken on.
//   - Never remember an agent's words (a search, a title, a finding): a session
//     or a task that moves into a hidden project records no move, and its words
//     must be gone from the next page.
//   - What is remembered is shared by requests: a caller that changes it
//     copies it first.

const (
	// rememberFresh is how long a figure is shown without being read again,
	// at least: one whose read took long rests rememberRest times as long, so
	// an open page never keeps the server busy with its own figures.
	rememberFresh = 20 * time.Second
	rememberRest  = 60
	// rememberKeep is how old a figure may be shown at all, once, while it is
	// read again behind the page. Past it the page waits for the read.
	rememberKeep = 30 * time.Minute
	// rememberRead bounds a read made behind a page.
	rememberRead = time.Minute
	// rememberMost is how many figures are kept before all are let go.
	rememberMost = 512
)

// rememberKey names one figure read through one handle.
type rememberKey struct {
	db   *sql.DB
	name string
}

// remembered is one figure: its value and when it was read. ready is closed
// once a first read is over; behind says that a read behind a page is under
// way.
type remembered struct {
	value  any
	stamp  string // movedStamp when it was read
	err    error
	at     time.Time
	rest   time.Duration // how long it is shown before it is read again
	ready  chan struct{}
	behind bool
}

// memory is what the service remembers. Its zero value remembers nothing until
// a read is kept; a Service without Config.Remember never keeps one.
type memory struct {
	mu   sync.Mutex
	kept map[rememberKey]*remembered
	// age counts the owner's acts: a read begun before one does not come back
	// as if it were read after it.
	age int
	// warmed is when the figures of each handle were last looked over (warm.go).
	warmed map[*sql.DB]time.Time
}

// grow ages everything remembered: each figure is read again behind the next
// page that shows it.
func (m *memory) grow() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.age++
	for _, r := range m.kept {
		r.rest = 0
	}
}

// remember answers read's figure for the request's handle under name, from
// memory when it was read lately. name says everything the figure depends on
// beside the handle (its window, its day). Two requests that ask at once read
// once. An error is never kept.
func remember[T any](ctx context.Context, s *Service, name string, read func(context.Context, *sql.DB) (T, error)) (T, error) {
	db := s.db(ctx)
	if !s.cfg.Remember {
		return read(ctx, db)
	}
	stamp, err := s.movedStamp(ctx)
	if err != nil {
		s.logger.Warn("console: what moved between projects could not be read; figures are read anew", "error", err)
		return read(ctx, db)
	}
	key := rememberKey{db: db, name: name}
	m := &s.memory
	m.mu.Lock()
	r, ok := m.kept[key]
	if ok && r.stamp != stamp {
		ok = false
	}
	if ok {
		select {
		case <-r.ready:
			if old := time.Since(r.at); r.err == nil && old < rememberKeep {
				if warming(ctx) {
					// Nobody waits: read it in turn, not all at once.
					due, age := old >= warmAge && !r.behind, m.age
					r.behind = r.behind || due
					m.mu.Unlock()
					if due {
						readBehind(s, key, r, age, read)
					}
					return r.value.(T), nil
				}
				if old >= r.rest && !r.behind {
					r.behind = true
					age := m.age
					s.behind(key.name, func() { readBehind(s, key, r, age, read) })
				}
				m.mu.Unlock()
				return r.value.(T), nil
			}
		default: // the first read is under way
			m.mu.Unlock()
			select {
			case <-r.ready:
				if r.err == nil {
					return r.value.(T), nil
				}
			case <-ctx.Done():
				var none T
				return none, ctx.Err()
			}
			return read(ctx, db) // the other request's read failed (its page was left, say): this one's own
		}
	}
	r = &remembered{stamp: stamp, ready: make(chan struct{})}
	// A day's and a project's figures have names of their own, so a daemon up
	// for months would keep one for each it ever drew.
	if m.kept == nil || len(m.kept) >= rememberMost {
		m.kept = map[rememberKey]*remembered{}
	}
	m.kept[key] = r
	age := m.age
	m.mu.Unlock()
	from := time.Now()
	v, err := *new(T), errReadBroke // what waits on ready gets, should read panic
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		r.value, r.err, r.at, r.rest = v, err, time.Now(), restAfter(from)
		if m.age != age {
			r.rest = 0
		}
		close(r.ready)
		if err != nil && m.kept[key] == r {
			delete(m.kept, key)
		}
	}()
	v, err = read(ctx, db)
	return v, err
}

// rememberedOrSoon is remember for a figure a page can do without: with none
// at hand it answers false at once and reads it behind the page, so the next
// view has it.
func rememberedOrSoon[T any](ctx context.Context, s *Service, name string, read func(context.Context, *sql.DB) (T, error)) (T, bool, error) {
	if s.cfg.Remember && !warming(ctx) && !s.memory.has(s.db(ctx), name) {
		ctx := context.WithoutCancel(ctx)
		s.behind(name, func() {
			ctx, cancel := context.WithTimeout(ctx, rememberRead)
			defer cancel()
			if _, err := remember(ctx, s, name, read); err != nil {
				s.logger.Debug("console: a figure was not read ahead", "figure", name, "error", err)
			}
		})
		var none T
		return none, false, nil
	}
	v, err := remember(ctx, s, name, read)
	return v, err == nil, err
}

// has reports whether name's figure through db was read and may still be shown.
func (m *memory) has(db *sql.DB, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.kept[rememberKey{db: db, name: name}]
	if !ok {
		return false
	}
	select {
	case <-r.ready:
		return r.err == nil && time.Since(r.at) < rememberKeep
	default:
		return false
	}
}

// errReadBroke is the answer of a read that never returned.
var errReadBroke = errors.New("console: a figure's read did not finish")

// readBehind reads a figure again behind the page that was shown the old one,
// and replaces it, unless the owner acted meanwhile: then the old one stands
// and the next page reads it again.
func readBehind[T any](s *Service, key rememberKey, old *remembered, age int, read func(context.Context, *sql.DB) (T, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), rememberRead)
	defer cancel()
	from := time.Now()
	m := &s.memory
	v, err := *new(T), errReadBroke // what stands should read panic
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if err != nil {
			old.behind = false // the old figure stands, and the next page tries again
			s.logger.Debug("console: a figure was not read again", "figure", key.name, "error", err)
			return
		}
		keepBehind(m, key, old, age, v, from)
	}()
	v, err = read(ctx, key.db)
}

// keepBehind puts v, read behind a page from from on, in old's place, unless
// the owner acted since age or old is no longer the figure kept. m is locked.
func keepBehind(m *memory, key rememberKey, old *remembered, age int, v any, from time.Time) {
	if m.age != age || m.kept[key] != old {
		old.behind = false
		return
	}
	done := make(chan struct{})
	close(done)
	m.kept[key] = &remembered{value: v, stamp: old.stamp, at: time.Now(), rest: restAfter(from), ready: done}
}

// behind runs read behind the page, on its own. No request is there to end if
// it panics, and a figure is never worth the daemon: a panic is logged, and the
// figure read again by the page that needs it.
func (s *Service) behind(name string, read func()) {
	go func() {
		defer func() {
			if broken := recover(); broken != nil {
				s.logger.Error("console: a read behind the page broke", "figure", name, "panic", broken, "stack", string(debug.Stack()))
			}
		}()
		read()
	}()
}

// restAfter is how long a figure whose read began at from is shown before it
// is read again.
func restAfter(from time.Time) time.Duration {
	return max(rememberFresh, rememberRest*time.Since(from))
}

// movedStamp says when something last moved between projects or a project's
// isolation last changed: a figure read before that moment is read again. It
// reads the whole log, past the request's handle, because the move that
// matters most is the one the handle hides, and it answers a time alone.
func (s *Service) movedStamp(ctx context.Context) (string, error) {
	return store.LastMoveStamp(ctx, s.writeDB())
}

// aging ages every figure once h, an owner's act, is done.
func (s *Service) aging(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer s.memory.grow()
		h(w, r)
	}
}

// The figures the screens share.

// retrievalReportFor is the retrieval report over win.
func (s *Service) retrievalReportFor(ctx context.Context, win store.RetrievalWindow, top int) (store.RetrievalReport, error) {
	return remember(ctx, s, reportName(win, top), readReport(win, top))
}

// retrievalReportSoon is retrievalReportFor's report without its rows, for a
// page that can do without it: false when none is at hand yet, and then it is
// read behind the page.
func (s *Service) retrievalReportSoon(ctx context.Context, win store.RetrievalWindow) (store.RetrievalReport, bool, error) {
	return rememberedOrSoon(ctx, s, reportName(win, 0), readReport(win, 0))
}

func reportName(win store.RetrievalWindow, top int) string {
	return "report " + win.Key + " " + strconv.Itoa(top)
}

func readReport(win store.RetrievalWindow, top int) func(context.Context, *sql.DB) (store.RetrievalReport, error) {
	return func(ctx context.Context, db *sql.DB) (store.RetrievalReport, error) {
		return store.BuildRetrievalReport(ctx, db, win, top)
	}
}

// projectsBoard is every project's row: the counts of tasks, sessions and
// items read now and, for a caller that draws or answers it, the reach
// remembered. A page that says no reach asks for none, so its first view
// never waits for the walk that counts it.
func (s *Service) projectsBoard(ctx context.Context, win store.RetrievalWindow, now time.Time, reach bool) ([]store.ProjectBoardRow, error) {
	var report store.RetrievalReport
	if reach {
		var err error
		if report, err = s.retrievalReportFor(ctx, win, 0); err != nil {
			return nil, err
		}
	}
	return store.ProjectsWithReport(ctx, s.db(ctx), report, now, s.cfg.SessionIdleTTL)
}

// planTokens is every plan's model tokens.
func (s *Service) planTokens(ctx context.Context) (map[store.PlanRef]store.PlanTokenRollup, error) {
	return remember(ctx, s, "plan tokens", store.PlanTokenRollups)
}

// eventsByProject is how many events each project ever recorded: a walk of
// the whole log, for the small mark of a project's stage alone. A page that
// comes before the walk is done draws no marks (false).
func (s *Service) eventsByProject(ctx context.Context) (map[string]int, bool, error) {
	return rememberedOrSoon(ctx, s, "events by project", store.EventCountByProject)
}
