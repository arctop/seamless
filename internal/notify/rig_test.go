package notify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"log/slog"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Every test that lets time pass runs in a synctest bubble: its clock moves
// only while everything in it waits, so half a second or an hour passes at
// once, and never while a look is still working.

const (
	wkOps    = "example-ops"
	wkLocked = "example-finance"
)

// wkAll is every queue there is.
var wkAll = ownerneeds.Sources{Access: true, Held: true, Locks: true, Proposed: true, Warrants: true, Conversations: true, Devices: true}

// wkRig is a daemon's database, its event log and one watch over them.
type wkRig struct {
	t    *testing.T
	path string
	db   *sql.DB
	rec  *events.Recorder
	log  *wkLog // the watch's own statements
	src  func(context.Context) ownerneeds.Sources
	n    int
	*wkDaemon
}

// wkDaemon is what a restart replaces.
type wkDaemon struct {
	w    *Watch
	stop context.CancelFunc
	read *sql.DB
}

func wkNew(t *testing.T) *wkRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	r := &wkRig{t: t, path: path, db: db, rec: events.NewRecorder(db), log: &wkLog{},
		src: func(context.Context) ownerneeds.Sources { return wkAll }}
	for _, p := range []string{wkOps, wkLocked} {
		_, err := store.EnsureProject(t.Context(), db, p, p)
		require.NoError(t, err)
	}
	r.start()
	t.Cleanup(func() { r.halt(); require.NoError(t, db.Close()) })
	return r
}

// start starts the daemon's half: a watch that reads through a handle of its
// own, which logs each statement.
func (r *wkRig) start() {
	r.t.Helper()
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(r.path) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	require.NoError(r.t, err)
	read := sql.OpenDB(wkConnector{Connector: inner, log: r.log})
	read.SetMaxOpenConns(1)
	ctx, stop := context.WithCancel(context.Background())
	r.wkDaemon = &wkDaemon{stop: stop, read: read, w: New(ctx, Config{DB: read, Events: r.rec,
		Logger:  slog.New(slog.DiscardHandler),
		Sources: func(ctx context.Context) ownerneeds.Sources { return r.src(ctx) }})}
}

func (r *wkRig) halt() {
	r.stop()
	r.w.Wait()
	require.NoError(r.t, r.read.Close())
}

func (r *wkRig) restart() { r.halt(); r.start() }

// pass lets d go by, and everything that is due in it finish.
func (r *wkRig) pass(d time.Duration) {
	<-time.After(d)
	synctest.Wait()
}

// settle is time enough for the look after an event.
func (r *wkRig) settle() { r.pass(2 * lookDelay) }

// follow opens a consumer of everything and starts it at now.
func (r *wkRig) follow() (*Follower, string) {
	r.t.Helper()
	f := r.w.Follow(wkEverything)
	r.t.Cleanup(f.Close)
	m, err := f.Now(r.t.Context())
	require.NoError(r.t, err)
	return f, m.Cursor
}

func wkEverything(string) bool { return true }

func (r *wkRig) after(f *Follower, cursor string) []Signal {
	r.t.Helper()
	sigs, err := f.After(r.t.Context(), cursor, 0)
	require.NoError(r.t, err)
	return sigs
}

func (r *wkRig) event(kind core.EventKind, project, thing string, payload map[string]any) {
	r.t.Helper()
	_, err := r.rec.Record(r.t.Context(), core.Event{Kind: kind, ProjectSlug: project, ItemID: thing, Payload: payload})
	require.NoError(r.t, err)
}

func (r *wkRig) id() string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	return id
}

func (r *wkRig) task(t core.Task) string {
	r.t.Helper()
	now := time.Now().UTC()
	t.ID, t.CreatedBy, t.CreatedAt, t.UpdatedAt = r.id(), "test", now, now
	if t.ProjectSlug == "" {
		t.ProjectSlug = wkOps
	}
	if t.Title == "" {
		t.Title = "a step"
	}
	if t.Status == "" {
		t.Status = core.TaskOpen
	}
	require.NoError(r.t, store.CreateTask(r.t.Context(), r.db, t))
	r.event(core.EventTaskTransition, t.ProjectSlug, t.ID, map[string]any{"to": string(t.Status), "created": true})
	r.pass(time.Millisecond) // the lists sort by the time a task was made
	return t.ID
}

// update patches a task and records the transition as tasks_update does.
func (r *wkRig) update(id string, patch store.TaskPatch, gate string) {
	r.t.Helper()
	res, err := store.UpdateTaskDetailed(r.t.Context(), r.db, id, patch, "", time.Now().UTC())
	require.NoError(r.t, err)
	payload := map[string]any{"to": string(res.Task.Status), "from": string(res.From)}
	if gate != "" {
		payload["gate"] = gate
	}
	r.event(core.EventTaskTransition, res.Task.ProjectSlug, id, payload)
}

func (r *wkRig) status(id string, to core.TaskStatus) { r.update(id, store.TaskPatch{Status: &to}, "") }

func (r *wkRig) gate(id, who, what string) {
	r.update(id, store.TaskPatch{Gate: &store.TaskGatePatch{Who: &who, What: &what}}, "set")
}

func (r *wkRig) clear(id string) {
	r.update(id, store.TaskPatch{ClearGate: &store.TaskGateClear{By: "owner"}}, "cleared")
}

func (r *wkRig) claim(id string, lease time.Duration) {
	r.t.Helper()
	const session = "01MAQ0000000000000000SESSN"
	_, err := store.ClaimTask(r.t.Context(), r.db, id, session, lease, time.Now().UTC())
	require.NoError(r.t, err)
	r.event(core.EventTaskTransition, wkOps, id, map[string]any{"to": "in_progress", "claimed_by": session})
}

// ownerGate is a task whose own gate waits on the owner.
func (r *wkRig) ownerGate(project string) string {
	return r.task(core.Task{ProjectSlug: project, Gate: core.TaskGate{Who: ownerneeds.Owner, What: "decide"}})
}

func (r *wkRig) plan(project, status string) string {
	r.t.Helper()
	id, stamp := r.id(), core.FormatTime(time.Now())
	r.n++
	_, err := r.db.ExecContext(r.t.Context(), `INSERT INTO notes_index (id, title, slug, project, file_path, tags, content_hash, created_at, updated_at)
		VALUES (?, 'a plan', ?, ?, ?, ?, 'h', ?, ?)`, id, "cc-plan-"+id, project, "notes/"+project+"/"+id+".md", wkPlanTags(status), stamp, stamp)
	require.NoError(r.t, err)
	return id
}

func wkPlanTags(status string) string {
	return `["` + plans.TagPlan + `","plan:rate-limits","plan-status:` + status + `"]`
}

func (r *wkRig) planStatus(id, status string, kind core.EventKind) {
	r.t.Helper()
	_, err := r.db.ExecContext(r.t.Context(), `UPDATE notes_index SET tags = ? WHERE id = ?`, wkPlanTags(status), id)
	require.NoError(r.t, err)
	r.event(kind, wkOps, id, nil)
}

func wkSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// wkStacks is every goroutine's stack.
func wkStacks() string {
	buf := make([]byte, 1<<20)
	return string(buf[:runtime.Stack(buf, true)])
}

// needRows counts the log's rows about what waits.
func (r *wkRig) needRows() (began, ended int) {
	r.t.Helper()
	require.NoError(r.t, r.db.QueryRowContext(r.t.Context(), `SELECT COUNT(*) FILTER (WHERE kind = 'need.began'),
		COUNT(*) FILTER (WHERE kind = 'need.ended') FROM events`).Scan(&began, &ended))
	return began, ended
}

// wkItems are the items of sigs, in order.
func wkItems(sigs []Signal) []string {
	out := []string{}
	for _, s := range sigs {
		out = append(out, s.Item)
	}
	return out
}

// wkLog records the statements of a handle, and can put something between two
// of them.
type wkLog struct {
	mu    sync.Mutex
	stmt  []string
	match string
	do    func()
}

// before runs do once, just before the next statement that holds match.
func (l *wkLog) before(match string, do func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.match, l.do = match, do
}

// fired reports whether before's do has run.
func (l *wkLog) fired() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.do == nil
}

func (l *wkLog) add(q string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stmt = append(l.stmt, q)
	if l.do != nil && strings.Contains(q, l.match) {
		l.do()
		l.do = nil
	}
}

func (l *wkLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.stmt
	l.stmt = nil
	return out
}

type wkConnector struct {
	driver.Connector
	log *wkLog
}

func (c wkConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &wkConn{Conn: conn, log: c.log}, nil
}

type wkConn struct {
	driver.Conn
	log *wkLog
}

func (c *wkConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.add(q)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *wkConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.log.add(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
