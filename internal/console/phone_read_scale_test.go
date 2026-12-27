package console

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/demokit"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// What one answer of the owner API may weigh at the owner's scale (the
// fixture of `cmd/demoseed -review -scale`: about 1,500 memories, 700 notes
// and 55 projects). A phone reads over a mobile link: a list's default page
// stays under apiPageMax and its largest page under apiLargestMax.
const (
	apiPageMax    = 128 << 10
	apiLargestMax = 512 << 10
)

// TestOwnerAPI_SizesAtTheOwnersScale measures every answer of the owner API
// over the scale fixture, through the real edge and the real console, and
// holds each list to its bounds. It seeds the whole fixture, so it runs only
// when asked: OWNERAPI_SCALE=1.
func TestOwnerAPI_SizesAtTheOwnersScale(t *testing.T) {
	if os.Getenv("OWNERAPI_SCALE") == "" {
		t.Skip("OWNERAPI_SCALE=1 seeds the owner's scale and measures every answer")
	}
	dir := t.TempDir()
	seeder, err := demokit.New(dir)
	require.NoError(t, err)
	_, _, err = seeder.SeedReviewScale()
	require.NoError(t, err)
	require.NoError(t, seeder.Close())
	db, err := store.Open(filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	rec := events.NewRecorder(db)
	svc, err := New(Config{
		DB: db, Files: mgr, Events: rec, DataDir: dir, APIKey: testKey,
		Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
		Features: config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true, MessageBoard: true},
	})
	require.NoError(t, err)
	s := apiServe(t, db, rec, svc, nil)
	p := s.pair("phone-one")

	type row struct {
		name        string
		bytes, rows int
		took        time.Duration
		bound       int
	}
	var table []row
	measure := func(name, path string, out any, rows func() int, bound int) string {
		t.Helper()
		began := time.Now()
		raw := s.get(p, path, out)
		r := row{name: name, bytes: len(raw), took: time.Since(began), bound: bound}
		if rows != nil {
			r.rows = rows()
		}
		table = append(table, r)
		if bound > 0 {
			require.LessOrEqual(t, len(raw), bound, "%s weighs %d bytes", name, len(raw))
		}
		return raw
	}

	// The lists: the default page, the largest page, and every page walked.
	var needsPage, needsMost ownerapi.Needs
	measure("needs (50)", "needs", &needsPage, func() int { return len(needsPage.Items) }, apiPageMax)
	measure("needs (200)", "needs?limit=200", &needsMost, func() int { return len(needsMost.Items) }, apiLargestMax)
	require.LessOrEqual(t, len(needsPage.Items), 50)
	walked, next := 0, ownerapi.Cursor("")
	for pages := 0; ; pages++ {
		require.Less(t, pages, 200)
		var n ownerapi.Needs
		path := "needs"
		if next != "" {
			path += "?after=" + url.QueryEscape(string(next))
		}
		s.get(p, path, &n)
		walked += len(n.Items)
		if next = n.Next; next == "" {
			break
		}
	}
	table = append(table, row{name: "needs, every page", rows: walked})

	var plansPage, plansMost, shipped ownerapi.Plans
	measure("plans (50)", "plans", &plansPage, func() int { return len(plansPage.Plans) }, apiPageMax)
	measure("plans (200)", "plans?limit=200", &plansMost, func() int { return len(plansMost.Plans) }, apiLargestMax)
	measure("plans shipped, all (200)", "plans?lens=shipped&window=all&limit=200", &shipped, func() int { return len(shipped.Plans) }, apiLargestMax)
	var tasksPage, tasksMost ownerapi.Tasks
	measure("tasks (50)", "tasks", &tasksPage, func() int { return len(tasksPage.Tasks) }, apiPageMax)
	measure("tasks (200)", "tasks?limit=200", &tasksMost, func() int { return len(tasksMost.Tasks) }, apiLargestMax)

	// The single reads: the heaviest of each kind among what the lists name.
	heaviest := func(name string, paths []string) {
		t.Helper()
		if len(paths) == 0 {
			table = append(table, row{name: name + ": none in the fixture"})
			return
		}
		top := row{name: name}
		for _, path := range paths {
			began := time.Now()
			raw := s.get(p, path, nil)
			if len(raw) > top.bytes {
				top.bytes, top.took = len(raw), time.Since(began)
			}
		}
		top.rows, top.name = len(paths), fmt.Sprintf("%s, heaviest of %d", name, len(paths))
		table = append(table, top)
		require.LessOrEqual(t, top.bytes, 2<<20, name)
	}
	var paths []string
	for _, it := range needsMost.Items {
		paths = append(paths, "item?id="+url.QueryEscape(it.ID))
	}
	heaviest("item", paths)
	paths = nil
	for _, pl := range append(plansMost.Plans, shipped.Plans...) {
		project := pl.Project
		if project == "" {
			project = "global"
		}
		paths = append(paths, "plan?project="+url.QueryEscape(project)+"&plan="+url.QueryEscape(pl.Plan))
	}
	heaviest("plan", paths)
	paths = nil
	for _, tk := range tasksMost.Tasks {
		paths = append(paths, "task?id="+tk.ID)
	}
	heaviest("task", paths)
	paths = nil
	for back := range 14 {
		paths = append(paths, "diary?day="+time.Now().AddDate(0, 0, -back).Format("2006-01-02"))
	}
	heaviest("diary", paths)

	var b strings.Builder
	fmt.Fprintf(&b, "\n%-34s %10s %6s %8s %10s\n", "answer", "bytes", "rows", "ms", "bound")
	for _, r := range table {
		bound := ""
		if r.bound > 0 {
			bound = fmt.Sprint(r.bound)
		}
		fmt.Fprintf(&b, "%-34s %10d %6d %8d %10s\n", r.name, r.bytes, r.rows, r.took.Milliseconds(), bound)
	}
	t.Log(b.String())
	// OWNERAPI_SCALE_OUT names a file to keep the table in.
	if out := os.Getenv("OWNERAPI_SCALE_OUT"); out != "" {
		require.NoError(t, os.WriteFile(out, []byte(b.String()), 0o600))
	}
}
