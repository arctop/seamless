package console

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// rememberService is a console that remembers, over a file database.
func rememberService(t *testing.T) (*Service, *sql.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Remember: true})
	require.NoError(t, err)
	return svc, db
}

// counted is a read that answers how often it ran.
func counted(n *atomic.Int64) func(context.Context, *sql.DB) (int64, error) {
	return func(context.Context, *sql.DB) (int64, error) { return n.Add(1), nil }
}

// aged makes every remembered figure older by d.
func (m *memory) aged(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.kept {
		r.at = r.at.Add(-d)
	}
}

func TestRemember_AFigureIsReadOnceAndAgainBehindThePage(t *testing.T) {
	svc, _ := rememberService(t)
	ctx := context.Background()
	var n atomic.Int64
	ask := func() int64 {
		v, err := remember(ctx, svc, "figure", counted(&n))
		require.NoError(t, err)
		return v
	}
	require.EqualValues(t, 1, ask())
	require.EqualValues(t, 1, ask(), "a figure read a moment ago is not read again")

	svc.memory.aged(rememberFresh + time.Second)
	require.EqualValues(t, 1, ask(), "an aged figure is shown at once")
	require.Eventually(t, func() bool { return ask() == 2 }, 5*time.Second, 5*time.Millisecond, "and read again behind the page, once")

	svc.memory.aged(rememberKeep)
	require.EqualValues(t, 3, ask(), "one past its keep is waited for, never shown")

	other, err := remember(ctx, svc, "another", counted(&n))
	require.NoError(t, err)
	require.EqualValues(t, 4, other, "a figure of another name is its own")
}

// A figure a page can do without is not waited for: the first page has none,
// the next one does, and a reader that warms the figures gets it at once.
func TestRememberedOrSoon(t *testing.T) {
	svc, _ := rememberService(t)
	ctx := context.Background()
	var n atomic.Int64
	_, ok, err := rememberedOrSoon(ctx, svc, "marks", counted(&n))
	require.NoError(t, err)
	require.False(t, ok, "nothing at hand: the page goes without")
	require.Eventually(t, func() bool {
		v, ok, err := rememberedOrSoon(ctx, svc, "marks", counted(&n))
		return err == nil && ok && v == 1
	}, 5*time.Second, 5*time.Millisecond, "read behind that page, once")

	v, ok, err := rememberedOrSoon(context.WithValue(ctx, warmingKey{}, true), svc, "other marks", counted(&n))
	require.NoError(t, err)
	require.True(t, ok)
	require.EqualValues(t, 2, v)
}

func TestRemember_ManyAtOnceReadOnce(t *testing.T) {
	svc, _ := rememberService(t)
	var n atomic.Int64
	hold := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			v, err := remember(context.Background(), svc, "figure", func(ctx context.Context, db *sql.DB) (int64, error) {
				<-hold
				return n.Add(1), nil
			})
			require.NoError(t, err)
			require.EqualValues(t, 1, v)
		})
	}
	time.Sleep(20 * time.Millisecond)
	close(hold)
	wg.Wait()
	require.EqualValues(t, 1, n.Load())
}

// What the owner's act changed, what moved between projects and what failed
// are never answered from memory.
func TestRemember_WhatIsForgotten(t *testing.T) {
	svc, db := rememberService(t)
	ctx := context.Background()
	var n atomic.Int64
	ask := func() int64 {
		v, err := remember(ctx, svc, "figure", counted(&n))
		require.NoError(t, err)
		return v
	}
	require.EqualValues(t, 1, ask())
	svc.aging(func(http.ResponseWriter, *http.Request) {})(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/x", nil))
	require.EqualValues(t, 1, ask(), "the page that answers an owner's act does not wait for a figure")
	require.Eventually(t, func() bool { return ask() == 2 }, 5*time.Second, 5*time.Millisecond, "which is read again behind it")

	for i, kind := range []core.EventKind{core.EventMemoryMoved, core.EventProjectIsolationChanged, core.EventFamilyChanged} {
		_, err := events.NewRecorder(db).Record(ctx, core.Event{Kind: kind, ProjectSlug: "example-vault"})
		require.NoError(t, err)
		require.EqualValues(t, 3+i, ask(), "%s", kind)
	}

	boom := errors.New("boom")
	_, err := remember(ctx, svc, "failing", func(context.Context, *sql.DB) (int, error) { return 0, boom })
	require.ErrorIs(t, err, boom)
	v, err := remember(ctx, svc, "failing", func(context.Context, *sql.DB) (int, error) { return 7, nil })
	require.NoError(t, err)
	require.Equal(t, 7, v, "an error is never kept")
}

// A figure belongs to the handle it was read through: a request that may read
// a locked project and one that may not never share it.
func TestRemember_EachHandleHasItsOwn(t *testing.T) {
	svc, db := rememberService(t)
	ctx := context.Background()
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: "01KX0000000000000000000P01", Slug: "example-vault", Name: "v",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}))
	var path string
	require.NoError(t, db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path))
	views, err := store.OpenViews(path, []string{"example-vault"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = views.Close() })
	closed, err := views.For(nil)
	require.NoError(t, err)
	opened, err := views.For([]string{"example-vault"})
	require.NoError(t, err)
	projects := func(h *sql.DB) int {
		n, err := remember(context.WithValue(ctx, reachKey{}, &reach{db: h}), svc, "projects",
			func(ctx context.Context, db *sql.DB) (int, error) {
				var n int
				err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects`).Scan(&n)
				return n, err
			})
		require.NoError(t, err)
		return n
	}
	require.Equal(t, 1, projects(opened))
	require.Equal(t, 0, projects(closed))
	require.Equal(t, 1, projects(opened))
}

// The move that matters most is the one the request's handle hides: into a
// project it may not read. A figure read before it is read again, though no
// read through that handle can see that anything moved.
func TestRemember_AMoveTheHandleHidesIsNoticed(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := store.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	view, err := store.OpenView(path, []string{"example-vault"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	rec := events.NewRecorder(db)
	svc, err := New(Config{DB: view, WriteDB: db, Events: rec.ReadingFrom(view), APIKey: testKey, Remember: true})
	require.NoError(t, err)
	var n atomic.Int64
	ask := func() int64 {
		v, err := remember(ctx, svc, "figure", counted(&n))
		require.NoError(t, err)
		return v
	}
	require.EqualValues(t, 1, ask())
	require.EqualValues(t, 1, ask())
	_, err = rec.Record(ctx, core.Event{Kind: core.EventMemoryMoved, ProjectSlug: "example-vault"})
	require.NoError(t, err)
	seen, err := store.LastMoveStamp(ctx, view)
	require.NoError(t, err)
	require.Equal(t, "//", seen, "the handle itself shows no move")
	require.EqualValues(t, 2, ask())
}

// Every owner's POST ages the figures, through the routes as they are
// registered; reading a page does not.
func TestRemember_ThePostRoutesAgeTheFigures(t *testing.T) {
	svc, _ := rememberService(t)
	mux := http.NewServeMux()
	svc.Register(mux)
	age := func() int {
		svc.memory.mu.Lock()
		defer svc.memory.mu.Unlock()
		return svc.memory.age
	}
	require.Equal(t, http.StatusOK, getPeek(t, mux, "/console/settings").Code)
	require.Zero(t, age())
	rr := postForm(mux, "/console/settings/level", "level=advanced")
	require.Less(t, rr.Code, http.StatusBadRequest, rr.Body.String())
	require.Equal(t, 1, age())
}

// A search is an agent's own words. They are gone from the next page once
// their session has moved into a project the request may not read.
func TestAskedAndMissing_AMovedSessionsWordsAreNotRemembered(t *testing.T) {
	svc, db := rememberService(t)
	ctx, now := context.Background(), time.Now()
	sess := core.Session{ID: "01KX0000000000000000000S01", Name: "example-session", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, db, sess))
	_, err := events.NewRecorder(db).Record(ctx, core.Event{Kind: core.EventRecallMiss, SessionID: sess.ID, ProjectSlug: sess.ProjectSlug,
		Payload: map[string]any{"query": "the example merger"}})
	require.NoError(t, err)
	var path string
	require.NoError(t, db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path))
	view, err := store.OpenView(path, []string{"example-vault"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	seen := context.WithValue(ctx, reachKey{}, &reach{db: view})

	list, _, _, err := svc.askedAndMissing(seen, now)
	require.NoError(t, err)
	require.Len(t, list, 1)
	sess.ProjectSlug = "example-vault"
	require.NoError(t, store.UpdateSession(ctx, db, sess))
	list, total, _, err := svc.askedAndMissing(seen, now)
	require.NoError(t, err)
	require.Empty(t, list)
	require.Zero(t, total)
}

// Warming reads the figures the main screens open with, so the page that
// asks next is answered from memory, and one look over them is enough for
// warmEvery.
func TestWarm_KeepsTheMainScreensFigures(t *testing.T) {
	svc, db := rememberService(t)
	now := time.Now()
	require.True(t, svc.memory.warmDue(db, now))
	require.False(t, svc.memory.warmDue(db, now.Add(warmEvery-time.Second)))
	require.True(t, svc.memory.warmDue(db, now.Add(warmEvery+time.Second)))

	ctx := context.WithValue(context.Background(), warmingKey{}, true)
	svc.warm(ctx)
	svc.memory.mu.Lock()
	kept := len(svc.memory.kept)
	svc.memory.mu.Unlock()
	require.NotZero(t, kept)
	svc.warm(ctx)
	svc.memory.mu.Lock()
	defer svc.memory.mu.Unlock()
	require.Len(t, svc.memory.kept, kept, "a second look asks for the same figures")
}

// Home does not wait for the usual day, and while it is being read says
// nothing of it: "no usual day yet" is said of a console that has none.
func TestHomeMomentum_SaysNothingOfAUsualDayItHasNotRead(t *testing.T) {
	svc, db := rememberService(t)
	id := ndTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "a task"})
	now := time.Now()
	snMove(t, db, id, "example-ops", now, map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	ask := func() *homeMomentum {
		return svc.homeMomentumOf(httptest.NewRequest(http.MethodGet, homePath, nil), now)
	}
	first := ask()
	require.NotNil(t, first)
	require.Equal(t, 1, first.Today)
	require.Empty(t, first.Words)
	require.Zero(t, first.Fill, "a fill is a share of a usual day")
	require.Eventually(t, func() bool { return ask().Words == "No usual day to compare with yet" }, 5*time.Second, 10*time.Millisecond)
}

// A panic of a read behind a page has no request to end. It is caught there:
// the old figure stands, and the next page tries again.
func TestReadBehind_APanicEndsNothing(t *testing.T) {
	svc, _ := rememberService(t)
	ctx := context.Background()
	var n atomic.Int64
	breaks := func(context.Context, *sql.DB) (int64, error) {
		if n.Add(1) == 2 {
			panic("a row nobody expected")
		}
		return n.Load(), nil
	}
	ask := func() int64 {
		v, err := remember(ctx, svc, "figure", breaks)
		require.NoError(t, err)
		return v
	}
	require.EqualValues(t, 1, ask())
	svc.memory.aged(rememberFresh + time.Second)
	require.EqualValues(t, 1, ask(), "the read behind this page breaks")
	require.Eventually(t, func() bool { return ask() == 3 }, 5*time.Second, 5*time.Millisecond, "and a later page's read replaces the figure")

	var soon atomic.Int64
	_, ok, err := rememberedOrSoon(ctx, svc, "marks", func(context.Context, *sql.DB) (int64, error) {
		soon.Add(1)
		panic("a row nobody expected")
	})
	require.NoError(t, err)
	require.False(t, ok)
	require.Eventually(t, func() bool { return soon.Load() == 1 && !svc.memory.has(svc.cfg.DB, "marks") }, 5*time.Second, 5*time.Millisecond)
}

// The last stage asks how far a project's memories reach. While that is being
// read no project is judged, and none is kept at a stage below its own.
func TestProjectStages_NoneIsJudgedWithoutItsReach(t *testing.T) {
	svc, db := rememberService(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: mustID(t), Slug: "example-ops", Name: "example-ops"}))
	_, err := db.ExecContext(ctx, `UPDATE projects SET created_at = ?`, core.FormatTime(now.AddDate(0, 0, -200)))
	require.NoError(t, err)
	_, err = remember(ctx, svc, "events by project", func(context.Context, *sql.DB) (map[string]int, error) {
		return map[string]int{"example-ops": 5000}, nil
	})
	require.NoError(t, err)
	win := store.ResolveRetrievalWindow("", now)
	rows := []store.ProjectBoardRow{{Project: "example-ops", Memories: 60}} // a board read without the reach
	kept := func() string {
		raw, _, err := store.GetSetting(ctx, db, store.SettingProjectStages)
		require.NoError(t, err)
		return raw
	}
	release := make(chan struct{})
	go func() {
		_, _ = remember(ctx, svc, reportName(win, 0), func(context.Context, *sql.DB) (store.RetrievalReport, error) {
			<-release
			return store.RetrievalReport{ByProject: []store.ProjectReach{{Project: "example-ops", Active: 60, Surfaced: 45, ReachRate: 75}}}, nil
		})
	}()
	require.Eventually(t, func() bool {
		svc.memory.mu.Lock()
		defer svc.memory.mu.Unlock()
		return svc.memory.kept[rememberKey{db: db, name: reportName(win, 0)}] != nil
	}, 5*time.Second, time.Millisecond)
	require.Nil(t, svc.projectStages(ctx, rows, win, now, false), "no mark while the reach is being read")
	require.Empty(t, kept(), "and nothing is kept")
	close(release)
	require.Eventually(t, func() bool {
		return svc.projectStages(ctx, rows, win, now, false)["example-ops"].Stage == store.StageDeepRooted
	}, 5*time.Second, 5*time.Millisecond)
	require.Contains(t, kept(), string(store.StageDeepRooted), "seeded at the stage it holds")
	require.Zero(t, rows[0].Active, "the board's own rows still say no reach")
}

// The project switcher shows a star as it stands, however lately the page
// before it was drawn.
func TestProjectSwitcher_AStarShowsAtOnce(t *testing.T) {
	svc, db := rememberService(t)
	ctx := context.Background()
	id := mustID(t)
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: id, Slug: "example-ops", Name: "example-ops"}))
	menu := []libLink{{Label: "All projects"}, {Label: "example-ops", Value: "example-ops"}}
	starred := func() bool {
		sw, err := svc.projectSwitcher(ctx, menu)
		require.NoError(t, err)
		for _, c := range slices.Concat(sw.Starred, sw.Active, sw.Quiet) {
			if c.Value == "example-ops" {
				return c.Starred
			}
		}
		t.Fatal("the project is not in the switcher")
		return false
	}
	require.False(t, starred())
	_, err := db.ExecContext(ctx, `UPDATE projects SET favorite = 1 WHERE slug = 'example-ops'`)
	require.NoError(t, err)
	require.True(t, starred())
}

// A read made ahead is waited for once, answers what it read, and panics in
// the request that waits for it, never on its own.
func TestSoon(t *testing.T) {
	wait := soonErr(func() (int, error) { return 7, errors.New("late") })
	v, err := wait()
	require.Equal(t, 7, v)
	require.EqualError(t, err, "late")

	broken := soon(func() int { panic("boom") })
	require.PanicsWithValue(t, "boom", func() { broken() })
}
