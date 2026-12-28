package push

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/notify"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

const (
	pwOps    = "example-ops"
	pwLocked = "example-finance"
	pwPhone  = "01PHONEONE"
	pwPath   = "/up/SECRETPATH?token=SECRETQUERY"
)

// pwRig is a daemon with one push service, in memory: its clock is a synctest
// bubble's, so an hour passes at once.
type pwRig struct {
	t     *testing.T
	db    *sql.DB // what the daemon's other parts write through
	rec   *events.Recorder
	path  string
	dir   string
	svc   *ppService
	net   *ppNet
	log   *pwLog
	stmts *pwStatements // of the watch's own handle
	phone ppPhone
	store Store
	mem   *MemoryStore // store, unless a test put another before it
	inDB  bool         // the daemon's own store takes store's place (NewStore)
	on    func(context.Context) bool
	n     int
	*pwDaemon
}

// pwDaemon is what a restart replaces.
type pwDaemon struct {
	worker *Worker
	watch  *notify.Watch
	stop   context.CancelFunc
	read   *sql.DB
}

func pwNew(t *testing.T, subs ...Subscription) *pwRig {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	for _, p := range []string{pwOps, pwLocked} {
		_, err := store.EnsureProject(t.Context(), db, p, p)
		require.NoError(t, err)
	}
	pipe := ppNewPipe()
	r := &pwRig{t: t, db: db, rec: events.NewRecorder(db), path: path, dir: dir, svc: ppServe(t, pipe, "push.example.net", "push2.example.net"),
		net:   &ppNet{names: map[string][]string{"push.example.net": {"8.8.4.4"}, "push2.example.net": {"8.8.4.5"}}, to: pipe.dial},
		stmts: &pwStatements{}, log: &pwLog{}, phone: ppNewPhone(t)}
	r.mem = NewMemoryStore(subs...)
	r.store = r.mem
	return r
}

// sub is a registration of device at the push service, id its own.
func (r *pwRig) sub(id, device string) Subscription {
	return Subscription{ID: id, Device: device, Registration: r.phone.registration(KindUnifiedPush, "https://push.example.net"+pwPath)}
}

// start starts the daemon's half and lets it settle.
func (r *pwRig) start() {
	r.t.Helper()
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(r.path) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	require.NoError(r.t, err)
	read := sql.OpenDB(pwConnector{Connector: inner, log: r.stmts})
	read.SetMaxOpenConns(1)
	if r.inDB {
		r.store = NewStore(read)
	}
	ctx, stop := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	watch := notify.New(ctx, notify.Config{DB: read, Events: r.rec, Logger: logger, Sources: func(context.Context) ownerneeds.Sources {
		return ownerneeds.Sources{Access: true}
	}})
	sender := newSender(SenderConfig{Keys: NewKeys(r.dir), Hosts: ppHosts(r.t, ppUsual...)}, outside{lookup: r.net.lookup, dial: r.net.dial, roots: r.svc.roots})
	r.pwDaemon = &pwDaemon{watch: watch, stop: stop, read: read,
		worker: New(Config{Watch: watch, Store: r.store, Sender: sender, Logger: logger, Enabled: r.on})}
	r.worker.Run(ctx)
	synctest.Wait()
}

// halt stops the daemon's half, in main.go's order.
func (r *pwRig) halt() {
	r.t.Helper()
	r.stop()
	r.worker.Wait()
	r.watch.Wait()
	require.NoError(r.t, r.read.Close())
}

// pass lets d go by, and everything that is due in it finish.
func (r *pwRig) pass(d time.Duration) {
	<-time.After(d)
	synctest.Wait()
}

func (r *pwRig) event(kind core.EventKind, project, thing string, payload map[string]any) {
	r.t.Helper()
	_, err := r.rec.Record(r.t.Context(), core.Event{Kind: kind, ProjectSlug: project, ItemID: thing, Payload: payload})
	require.NoError(r.t, err)
}

// gate makes a task whose gate waits on the owner, lets the watch notice it,
// and returns its id.
func (r *pwRig) gate() string {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := time.Now().UTC()
	require.NoError(r.t, store.CreateTask(r.t.Context(), r.db, core.Task{ID: id, ProjectSlug: pwOps, Title: "SECRETTITLE", Status: core.TaskOpen,
		Gate: core.TaskGate{Who: ownerneeds.Owner, What: "SECRETQUESTION"}, CreatedBy: "test", CreatedAt: now, UpdatedAt: now}))
	r.event(core.EventTaskTransition, pwOps, id, map[string]any{"to": "open", "created": true, "gate": "set"})
	r.pass(time.Second)
	return id
}

func (r *pwRig) clear(id string) {
	r.t.Helper()
	_, err := store.UpdateTaskDetailed(r.t.Context(), r.db, id, store.TaskPatch{ClearGate: &store.TaskGateClear{By: "owner"}}, "", time.Now().UTC())
	require.NoError(r.t, err)
	r.event(core.EventTaskTransition, pwOps, id, map[string]any{"to": "open", "from": "open", "gate": "cleared"})
	r.pass(time.Second)
}

func (r *pwRig) access() string {
	r.t.Helper()
	r.n++
	a, err := store.CreateAccessApproval(r.t.Context(), r.db, store.AccessRequest{Project: pwLocked, Kind: store.AccessKinds[0], Reason: "SECRETREASON",
		Lease: time.Hour, TTL: 15 * time.Minute, ProcessKey: fmt.Sprintf("501:1:%d", r.n), PeerUID: 501, PeerPID: 41}, time.Now().UTC())
	require.NoError(r.t, err)
	r.event(core.EventAccessRequested, pwLocked, a.ID, nil)
	return a.ID
}

// signal is the id of the need.began row about thing, the newest one.
func (r *pwRig) signal(thing string) string {
	r.t.Helper()
	var id string
	require.NoError(r.t, r.db.QueryRowContext(r.t.Context(),
		`SELECT id FROM events WHERE kind = 'need.began' AND item_id LIKE '%' || ? ORDER BY rowid DESC LIMIT 1`, thing).Scan(&id))
	return id
}

// pushed is the id each push named, in order.
func (r *pwRig) pushed() []string {
	r.t.Helper()
	out := []string{}
	for _, q := range r.svc.requests() {
		var m struct{ ID string }
		require.NoError(r.t, json.Unmarshal(r.phone.open(r.t, q.body), &m))
		out = append(out, m.ID)
	}
	return out
}

// offsets is when each push came, from the first.
func (r *pwRig) offsets() []time.Duration {
	out := []time.Duration{}
	for _, q := range r.svc.requests() {
		out = append(out, q.at.Sub(r.svc.requests()[0].at))
	}
	return out
}

func (r *pwRig) cursor(device string) string {
	r.t.Helper()
	sub, _, ok := r.mem.Phone(device)
	require.True(r.t, ok)
	return sub.Cursor
}

// pwOne is a rig with one phone registered, its daemon started.
func pwOne(t *testing.T) *pwRig {
	r := pwNew(t)
	r.mem.Register(r.sub("01REGONE", pwPhone))
	r.start()
	return r
}

// With nothing registered nothing happens: one question to the store as the
// daemon starts, and after that no query, no name asked for, no dial and no key
// file, whatever begins to wait.
func TestWorker_NothingRegistered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		r.start()
		defer r.halt()
		r.gate()
		r.access()
		r.pass(24 * time.Hour)
		require.Equal(t, 1, r.mem.Reads())
		pwNothing(r)
	})
}

// With the phones switched off not even the store is asked, a phone that is
// registered included.
func TestWorker_SwitchedOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		r.mem.Register(r.sub("01REGONE", pwPhone))
		on := false
		r.on = func(context.Context) bool { return on }
		r.start()
		defer r.halt()
		r.gate()
		r.pass(24 * time.Hour)
		require.Zero(t, r.mem.Reads())
		pwNothing(r)

		on = true
		r.worker.Changed()
		synctest.Wait()
		id := r.gate()
		require.Equal(t, []string{r.signal(id)}, r.pushed())

		on = false
		r.worker.Changed()
		synctest.Wait()
		r.stmts.take()
		reads := r.mem.Reads()
		r.gate()
		r.pass(24 * time.Hour)
		require.Len(t, r.pushed(), 1)
		require.Equal(t, reads, r.mem.Reads())
		require.Empty(t, r.stmts.take(), "nothing follows any more")
	})
}

func pwNothing(r *pwRig) {
	r.t.Helper()
	require.Empty(r.t, r.stmts.take())
	require.Empty(r.t, r.net.lookups)
	require.Empty(r.t, r.net.dialed())
	require.Empty(r.t, r.svc.requests())
	_, err := os.Stat(filepath.Join(r.dir, "push"))
	require.ErrorIs(r.t, err, os.ErrNotExist)
	var rows int
	require.NoError(r.t, r.db.QueryRowContext(r.t.Context(), `SELECT COUNT(*) FROM events WHERE kind LIKE 'need.%'`).Scan(&rows))
	require.Zero(r.t, rows)
}

// What began to wait before a phone registered is on the list it draws; what
// begins after is a push, at once, with nothing of what it is about.
func TestWorker_WhatBeginsToWaitIsPushed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		r.gate()
		r.mem.Register(r.sub("01REGONE", pwPhone))
		r.start()
		defer r.halt()
		r.pass(time.Hour)
		require.Empty(t, r.svc.requests())

		before := time.Now()
		thing := r.access()
		r.pass(time.Second)
		require.Equal(t, []string{r.signal(thing)}, r.pushed())
		got := r.svc.requests()[0]
		require.WithinDuration(t, before, got.at, time.Second)
		require.Equal(t, 1, got.proto)
		require.Equal(t, r.signal(thing), r.cursor(pwPhone))
		_, last, _ := r.mem.Phone(pwPhone)
		require.Equal(t, Result{At: last.At, Outcome: Sent, Status: http.StatusCreated}, last)

		plain := string(r.phone.open(t, got.body))
		var members map[string]any
		require.NoError(t, json.Unmarshal([]byte(plain), &members))
		require.Len(t, members, 4)
		require.Equal(t, "access", members["kind"])
		for _, secret := range []string{thing, pwLocked, "SECRET"} {
			require.NotContains(t, plain, secret)
			require.NotContains(t, fmt.Sprint(got.header, got.host), secret)
		}
		r.pass(24 * time.Hour)
		require.Len(t, r.svc.requests(), 1, "once")
	})
}

// A phone is pushed at most once in ten seconds. What begins in between is
// folded into the next push, which names the newest that still waits.
func TestWorker_FoldsIntoOnePushPerTenSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		first := r.gate()
		second, third, fourth := r.gate(), r.gate(), r.gate()
		require.Equal(t, []string{r.signal(first)}, r.pushed())
		r.clear(fourth)
		r.pass(time.Minute)
		require.Equal(t, []string{r.signal(first), r.signal(third)}, r.pushed(), "the newest was dealt with")
		require.Equal(t, []time.Duration{0, spacing}, r.offsets())
		require.Equal(t, r.signal(fourth), r.cursor(pwPhone), "and everything is behind the cursor")
		require.NotEqual(t, r.signal(second), r.cursor(pwPhone))

		// Everything that began in between was dealt with: nothing to say.
		id := r.gate()
		require.Len(t, r.pushed(), 3)
		r.clear(r.gate())
		r.clear(r.gate())
		r.pass(time.Minute)
		require.Equal(t, r.signal(id), r.pushed()[2])
		require.Len(t, r.pushed(), 3)

		// A steady stream is one push in ten seconds, each naming the newest.
		start := len(r.pushed())
		for range 60 {
			r.gate()
		}
		r.pass(time.Minute)
		times := r.offsets()[start:]
		require.LessOrEqual(t, len(times), 7)
		require.GreaterOrEqual(t, len(times), 6)
		for i := 1; i < len(times); i++ {
			require.GreaterOrEqual(t, times[i]-times[i-1], spacing)
		}
	})
}

// What began to wait while nothing was sent is held against what waits now: it
// is told if it does, hours later, and not if it was dealt with.
func TestWorker_AnOldSignalIsCheckedFirst(t *testing.T) {
	for _, stands := range []bool{false, true} {
		t.Run(fmt.Sprintf("it waits=%v", stands), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := pwNew(t)
				r.start()
				defer r.halt()
				other := r.watch.Follow(nil) // the watch goes on for somebody else
				defer other.Close()
				handled, old, newest := r.gate(), r.gate(), r.gate()
				r.clear(newest)
				if !stands {
					r.clear(old)
				}
				r.pass(2 * time.Hour)

				sub := r.sub("01REGONE", pwPhone)
				sub.Cursor = r.signal(handled)
				r.mem.Register(sub)
				r.worker.Changed()
				r.pass(time.Minute)
				if stands {
					require.Equal(t, []string{r.signal(old)}, r.pushed())
				} else {
					require.Empty(t, r.svc.requests(), "and the one that waits was told before")
				}
				require.Equal(t, r.signal(newest), r.cursor(pwPhone))
			})
		})
	}
}

// A cursor of another log is answered with one push at most, and none when
// nothing waits; the next start does not repeat it.
func TestWorker_AnUnknownCursorIsOnePushAtMost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		sub := r.sub("01REGONE", pwPhone)
		sub.Cursor = "01MAQ00000000000000000GONE"
		r.mem.Register(sub)
		r.start()
		r.pass(time.Hour)
		require.Empty(t, r.svc.requests(), "nothing waits")
		require.Equal(t, notify.Beginning, r.cursor(pwPhone))
		r.halt()

		r.gate()
		r.gate()
		r.mem = NewMemoryStore(sub)
		r.store = r.mem
		r.start()
		r.pass(time.Hour)
		require.Len(t, r.pushed(), 1)
		var kind string
		require.NoError(t, r.db.QueryRowContext(t.Context(), `SELECT kind FROM events WHERE id = ?`, r.pushed()[0]).Scan(&kind))
		require.Equal(t, "need.began", kind, "a signal of this log")
		require.Equal(t, r.pushed()[0], r.cursor(pwPhone), "the newest one")
		r.halt()
		r.start()
		r.pass(time.Hour)
		require.Len(t, r.pushed(), 1)
		r.halt()
	})
}

// A cursor that was not stored is not acted on: the one push for it would be
// repeated by every start.
func TestWorker_AnUnknownCursorThatCannotBeStoredPushesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		sub := r.sub("01REGONE", pwPhone)
		sub.Cursor = "01MAQ00000000000000000GONE"
		r.mem.Register(sub)
		flaky := &pwFlaky{Store: r.mem, advance: errors.New("the database is locked")}
		r.store = flaky
		r.gate()
		r.start()
		defer r.halt()
		r.pass(time.Hour)
		require.Empty(t, r.svc.requests())
		flaky.set(nil, nil)
		r.pass(readCeiling)
		require.Len(t, r.pushed(), 1)
		r.pass(time.Hour)
		require.Len(t, r.pushed(), 1)
	})
}

// 404 and 410 delete the registration, and with the last one the watch ends.
func TestWorker_AGoneEndpointIsDeleted(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusGone} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := pwOne(t)
				defer r.halt()
				r.svc.answers(status)
				r.gate()
				require.Len(t, r.svc.requests(), 1)
				_, _, ok := r.mem.Phone(pwPhone)
				require.False(t, ok)
				reads := r.mem.Reads()
				r.stmts.take()
				r.gate()
				r.pass(time.Hour)
				require.Len(t, r.svc.requests(), 1)
				require.Equal(t, reads, r.mem.Reads())
				require.Empty(t, r.stmts.take())
			})
		})
	}
}

// An answer about an endpoint the phone has replaced meanwhile is not about the
// new one; and the ten seconds are the phone's, not the endpoint's.
func TestWorker_AnAnswerIsAboutItsOwnRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		again := r.sub("01REGTWO", pwPhone)
		again.Endpoint = "https://push2.example.net" + pwPath
		r.svc.answer = func(n int, w http.ResponseWriter) {
			if n == 1 { // the phone registers again while its old endpoint answers
				r.mem.Register(again)
				w.WriteHeader(http.StatusGone)
				return
			}
			w.WriteHeader(http.StatusCreated)
		}
		id := r.gate()
		sub, _, ok := r.mem.Phone(pwPhone)
		require.True(t, ok, "the new registration stands")
		require.Equal(t, "01REGTWO", sub.ID)
		r.worker.Changed()
		r.pass(time.Minute)
		require.Equal(t, []string{r.signal(id), r.signal(id)}, r.pushed(), "what the old endpoint never delivered")
		require.Equal(t, "push2.example.net", r.svc.requests()[1].host)
		require.GreaterOrEqual(t, r.offsets()[1], spacing)
	})
}

// A 429, a 5xx and no answer are tried again, later each time, until fifteen
// minutes after the first attempt; then the message is given up and the cursor
// moves on.
func TestWorker_TriesAgainForFifteenMinutes(t *testing.T) {
	seconds := func(ns ...int) (out []time.Duration) {
		for _, n := range ns {
			out = append(out, time.Duration(n)*time.Second)
		}
		return out
	}
	for name, c := range map[string]struct {
		header []string
		want   []time.Duration
	}{
		"its own waits":          {nil, seconds(0, 10, 30, 70, 150, 310, 610)},
		"a short Retry-After":    {[]string{"Retry-After", "1"}, seconds(0, 10, 30, 70, 150, 310, 610)},
		"a longer Retry-After":   {[]string{"Retry-After", "400"}, seconds(0, 400, 800)},
		"one beyond the message": {[]string{"Retry-After", "86400"}, seconds(0, 900)},
		"one that says nothing":  {[]string{"Retry-After", "soon"}, seconds(0, 10, 30, 70, 150, 310, 610)},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := pwOne(t)
				defer r.halt()
				r.svc.answers(http.StatusServiceUnavailable, c.header...)
				id := r.gate()
				_, last, _ := r.mem.Phone(pwPhone)
				require.Equal(t, Later, last.Outcome)
				require.NotEqual(t, r.signal(id), r.cursor(pwPhone), "not dealt with yet")
				r.pass(48 * time.Hour)
				require.Equal(t, c.want, r.offsets())
				_, last, _ = r.mem.Phone(pwPhone)
				require.Equal(t, Result{At: last.At, Outcome: GaveUp, Status: http.StatusServiceUnavailable, wait: last.wait}, last)
				require.Equal(t, r.signal(id), r.cursor(pwPhone))
				require.Equal(t, 2, strings.Count(r.log.String(), "level=WARN"), "the first failure, and the end")

				// The next message is a new one.
				r.svc.answers(http.StatusCreated)
				next := r.gate()
				require.Equal(t, r.signal(next), r.pushed()[len(c.want)])
			})
		})
	}
}

// What was asked for with Retry-After holds for the next message too, for no
// more than fifteen minutes.
func TestWorker_RetryAfterHoldsForWhatComesNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		r.svc.answers(http.StatusTooManyRequests, "Retry-After", "600")
		r.gate()
		r.svc.answers(http.StatusCreated)
		r.pass(time.Minute)
		newest := r.gate()
		require.Len(t, r.pushed(), 1)
		r.pass(time.Hour)
		require.Equal(t, []time.Duration{0, 600 * time.Second}, r.offsets())
		require.Equal(t, r.signal(newest), r.pushed()[1])
	})
}

// What is dealt with while its push is tried again is not pushed again.
func TestWorker_WhatIsDealtWithIsNotTriedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		r.svc.answers(http.StatusBadGateway)
		id := r.gate()
		r.clear(id)
		r.pass(time.Hour)
		require.Len(t, r.pushed(), 1)
		require.Equal(t, r.signal(id), r.cursor(pwPhone))
	})
}

// One phone's silent push service does not hold up another phone, and a phone
// that is revoked is pushed no more.
func TestWorker_PhonesStandAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		silent := r.sub("01REGONE", pwPhone)
		well := r.sub("01REGTWO", "01PHONETWO")
		well.Endpoint = "https://push2.example.net" + pwPath
		r.mem.Register(silent)
		r.mem.Register(well)
		var hangs atomic.Int32
		dial := r.net.to
		r.net.to = func(ctx context.Context, addr string) (net.Conn, error) {
			if addr == "8.8.4.4:443" {
				hangs.Add(1)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return dial(ctx, addr)
		}
		r.start()
		defer r.halt()
		id := r.gate()
		require.Equal(t, []string{r.signal(id)}, r.pushed())
		require.EqualValues(t, 1, hangs.Load())
		r.pass(dialTimeout)
		_, last, _ := r.mem.Phone(pwPhone)
		require.Equal(t, Result{At: last.At, Outcome: Later, Why: WhyTimeout}, last)
		require.EqualValues(t, 1, hangs.Load())
		r.pass(spacing)
		require.EqualValues(t, 2, hangs.Load(), "tried again")

		r.mem.Revoke(pwPhone)
		r.worker.Changed()
		r.gate()
		r.pass(time.Hour)
		require.EqualValues(t, 2, hangs.Load())
		require.Len(t, r.pushed(), 2)

		// Another process revokes the other, and tells nobody.
		r.mem.Revoke("01PHONETWO")
		r.gate()
		r.pass(time.Hour)
		require.Len(t, r.pushed(), 2)
	})
}

// A revocation ends the push that is under way.
func TestWorker_ARevocationEndsAPushUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		ended := make(chan time.Time, 1)
		r.svc.answer = func(_ int, w http.ResponseWriter) {
			<-w.(ppAnswer).gone.Done() // no answer until the sender hangs up
			ended <- time.Now()
		}
		r.gate()
		require.Len(t, r.svc.requests(), 1)
		require.Empty(t, ended)
		now := time.Now()
		r.mem.Revoke(pwPhone)
		r.worker.Changed()
		require.Equal(t, now, <-ended)
		r.pass(time.Hour)
		require.Len(t, r.svc.requests(), 1)
	})
}

// So does registering again: the push goes to the new endpoint, and what the old
// one's end looked like is nothing to it.
func TestWorker_RegisteringAgainWhileAPushIsUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		r.svc.answer = func(n int, w http.ResponseWriter) {
			if n == 1 {
				<-w.(ppAnswer).gone.Done()
				return
			}
			w.WriteHeader(http.StatusCreated)
		}
		id := r.gate()
		again := r.sub("01REGTWO", pwPhone)
		again.Endpoint = "https://push2.example.net" + pwPath
		r.mem.Register(again)
		r.worker.Changed()
		r.pass(time.Second)
		require.Len(t, r.svc.requests(), 1, "ten seconds are the phone's")
		r.pass(time.Minute)
		require.Equal(t, []string{r.signal(id), r.signal(id)}, r.pushed())
		require.Equal(t, []time.Duration{0, spacing}, r.offsets())
		sub, last, _ := r.mem.Phone(pwPhone)
		require.Equal(t, "01REGTWO", sub.ID)
		require.Equal(t, r.signal(id), sub.Cursor)
		require.Equal(t, Sent, last.Outcome)
		require.Zero(t, r.log.count("outcome=later"))
	})
}

// A stop ends a push under way and leaves its signal for the next start; a push
// the service took is written down though the daemon stops.
func TestWorker_Stop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		r.start()
		r.halt()
		r.halt2()

		r.mem.Register(r.sub("01REGONE", pwPhone))
		dial := r.net.to
		r.net.to = func(ctx context.Context, _ string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
		r.start()
		id := r.gate()
		start := time.Now()
		r.halt()
		require.Less(t, time.Since(start), time.Second)
		require.Empty(t, r.svc.requests())
		require.NotEqual(t, r.signal(id), r.cursor(pwPhone))
		_, last, _ := r.mem.Phone(pwPhone)
		require.Zero(t, last, "a stop is no failure of the push service")

		r.net.to = dial
		r.svc.answer = func(n int, w http.ResponseWriter) {
			w.WriteHeader(http.StatusCreated)
			if n == 1 {
				r.stop() // the daemon stops as the push service answers
			}
		}
		r.start()
		r.pass(time.Second)
		r.halt()
		r.start()
		r.pass(time.Hour)
		require.Len(t, r.pushed(), len(r.svc.requests()))
		require.LessOrEqual(t, len(r.pushed()), 2, "at worst once more")
		require.Equal(t, r.signal(id), r.pushed()[0])
		require.Equal(t, r.signal(id), r.cursor(pwPhone))
		r.halt()
	})
}

// halt2: Wait may be called again, and on a worker that never ran.
func (r *pwRig) halt2() {
	r.worker.Wait()
	New(Config{Sender: NewSender(SenderConfig{})}).Wait()
}

// A store that fails is asked again; a cursor it did not keep does not make the
// running daemon push twice.
func TestWorker_AStoreThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwNew(t)
		r.mem.Register(r.sub("01REGONE", pwPhone))
		flaky := &pwFlaky{Store: r.mem, list: errors.New("the database is locked")}
		r.store = flaky
		r.start()
		defer r.halt()
		r.pass(time.Hour)
		require.Less(t, r.log.count("read what waits"), 20, "it waits longer each time")
		flaky.set(nil, nil)
		r.pass(readCeiling)

		flaky.set(nil, errors.New("the database is locked"))
		first := r.gate()
		r.pass(time.Hour)
		require.Equal(t, []string{r.signal(first)}, r.pushed())
		require.NotEqual(t, r.signal(first), r.cursor(pwPhone))
		flaky.set(nil, nil)
		second := r.gate()
		r.pass(time.Hour)
		require.Equal(t, []string{r.signal(first), r.signal(second)}, r.pushed())
		require.Equal(t, r.signal(second), r.cursor(pwPhone))
	})
}

// Whatever becomes of a push, the log and the kept result hold the host of the
// endpoint and nothing else of it, nor of the message.
func TestWorker_TheLogNamesTheHostAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := pwOne(t)
		defer r.halt()
		results := []Result{}
		keep := func() {
			_, last, _ := r.mem.Phone(pwPhone)
			results = append(results, last)
		}
		for _, status := range []int{201, 307, 403, 429, 503} {
			r.svc.answers(status, "Location", "https://push.example.net/up/SECRETPATH", "Retry-After", "1", "X-Why", "SECRETANSWER")
			r.gate()
			keep()
			r.pass(2 * time.Hour)
		}
		names := r.net.names
		for _, to := range []map[string][]string{{}, {"push.example.net": {"127.0.0.1"}}} {
			r.net.mu.Lock()
			r.net.names = to
			r.net.mu.Unlock()
			r.gate()
			keep()
			r.pass(2 * time.Hour)
		}
		r.net.mu.Lock()
		r.net.names = names
		r.net.mu.Unlock()
		r.svc.answers(410)
		r.gate()
		require.Len(t, results, 7)

		log := r.log.String()
		for _, outcome := range []Outcome{Sent, Refused, RegisterAgain, Later, GaveUp, NotSent, Gone} {
			require.Contains(t, log, "outcome="+string(outcome))
		}
		require.Contains(t, log, "host=push.example.net")
		all := log + fmt.Sprint(results)
		for _, secret := range []string{"SECRET", "/up", "token", b64.EncodeToString(r.phone.key.PublicKey().Bytes()), b64.EncodeToString(r.phone.auth), "vapid t="} {
			require.NotContains(t, all, secret)
		}
	})
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{10, 20, 40, 80, 160, 300, 300}
	for i, w := range want {
		require.Equal(t, w*time.Second, backoff(i, spacing, longestRetry))
	}
	require.Equal(t, longestRetry, backoff(1<<20, spacing, longestRetry))
}

// End to end on sockets and the wall clock: an access request to a locked
// project reaches the push service, and says only that one began to wait.
func TestWorker_EndToEnd(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	_, err = store.EnsureProject(t.Context(), db, pwLocked, pwLocked)
	require.NoError(t, err)
	r := ppNewRig(t, ppUsual...)
	mem := NewMemoryStore(r.sub(KindFCM, "https://fcm.googleapis.com/wp/abc"))
	rec := events.NewRecorder(db)
	ctx, stop := context.WithCancel(context.Background())
	watch := notify.New(ctx, notify.Config{DB: db, Events: rec, Sources: func(context.Context) ownerneeds.Sources {
		return ownerneeds.Sources{Access: true}
	}})
	w := New(Config{Watch: watch, Store: mem, Sender: r.Sender})
	w.Run(ctx)
	defer func() { stop(); w.Wait(); watch.Wait() }()
	require.Eventually(t, func() bool { s, _, _ := mem.Phone("01PHONE"); return s.Cursor != "" }, time.Minute, 10*time.Millisecond)

	a, err := store.CreateAccessApproval(t.Context(), db, store.AccessRequest{Project: pwLocked, Kind: store.AccessKinds[0], Reason: "SECRETREASON",
		Lease: time.Hour, TTL: 15 * time.Minute, ProcessKey: "501:1:1", PeerUID: 501, PeerPID: 41}, time.Now().UTC())
	require.NoError(t, err)
	_, err = rec.Record(t.Context(), core.Event{Kind: core.EventAccessRequested, ProjectSlug: pwLocked, ItemID: a.ID})
	require.NoError(t, err)
	select {
	case <-r.svc.seen:
	case <-time.After(time.Minute):
		t.Fatal("no push came")
	}
	plain := string(r.phone.open(t, r.svc.requests()[0].body))
	require.Contains(t, plain, `"kind":"access"`)
	for _, secret := range []string{a.ID, pwLocked, "SECRET"} {
		require.NotContains(t, plain, secret)
	}
}

// pwFlaky is a Store that fails when told to.
type pwFlaky struct {
	Store
	mu            sync.Mutex
	list, advance error
}

func (f *pwFlaky) set(list, advance error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list, f.advance = list, advance
}

func (f *pwFlaky) PushSubscriptions(ctx context.Context) ([]Subscription, error) {
	f.mu.Lock()
	err := f.list
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.Store.PushSubscriptions(ctx)
}

func (f *pwFlaky) AdvancePush(ctx context.Context, id, cursor string) error {
	f.mu.Lock()
	err := f.advance
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.Store.AdvancePush(ctx, id, cursor)
}

// pwLog is the daemon's log.
type pwLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *pwLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *pwLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *pwLog) count(s string) int { return strings.Count(l.String(), s) }

// pwStatements are the statements of a handle.
type pwStatements struct {
	mu   sync.Mutex
	stmt []string
}

func (s *pwStatements) add(q string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stmt = append(s.stmt, q)
}

func (s *pwStatements) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.stmt
	s.stmt = nil
	return out
}

type pwConnector struct {
	driver.Connector
	log *pwStatements
}

func (c pwConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &pwConn{Conn: conn, log: c.log}, nil
}

type pwConn struct {
	driver.Conn
	log *pwStatements
}

func (c *pwConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.log.add(q)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *pwConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.log.add(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
