package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	sqlite "modernc.org/sqlite"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The Library's one list, its two old addresses and a project's two tabs
// (plan:console-next S4).

func llGet(mux *http.ServeMux, path, accept string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

// The two addresses the one list took in lead to it with their type and every
// parameter, so a bookmark, a link in a note and a landing keep working; JSON
// is still answered where it was, the same as the Library's half.
func TestLibrary_TheOldAddressesLeadToTheList(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	libNote(t, mgr, "example-ops", "notes-one", "Notes one", at, []string{"research"})

	for _, tc := range [][2]string{
		{"/console/memories", "/console/library?type=memories"},
		{"/console/memories?project=example-ops&kind=gotcha&q=body+alpha&sort=reach&status=inactive&n=120",
			"/console/library?kind=gotcha&n=120&project=example-ops&q=body+alpha&sort=reach&status=inactive&type=memories"},
		{"/console/notes?tag=research&agents=1&sort=name&unknown=kept", "/console/library?agents=1&sort=name&tag=research&type=notes&unknown=kept"},
		{"/console/notes?notice=Deleted&type=memories", "/console/library?notice=Deleted&type=notes"},
	} {
		rr := llGet(mux, tc[0], "")
		require.Equal(t, http.StatusSeeOther, rr.Code, tc[0])
		require.Equal(t, tc[1], rr.Header().Get("Location"))
	}
	for path, half := range map[string]string{memoriesListPath: "memories", notesListPath: "notes"} {
		old := llGet(mux, path, "application/json")
		require.Equal(t, http.StatusOK, old.Code, path)
		var whole map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(llGet(mux, libraryPath, "application/json").Body.Bytes(), &whole))
		require.JSONEq(t, old.Body.String(), string(whole[half]))
	}
}

// One list shows both, newest first; the switch narrows it to one and keeps
// the filters both have; one filter reads names, descriptions, tags and the
// texts, its words in any order.
func TestLibrary_OneListOfBoth(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	now := time.Now().UTC()
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", now.Add(-2*time.Minute))
	n := libNote(t, mgr, "example-web", "notes-one", "Notes one", now.Add(-time.Minute), []string{"research"})
	m2 := libMemory(t, mgr, core.KindDecision, "", "beta", now)
	ctx := context.Background()
	m.Tags, m.Body = []string{"research"}, "the resolver answers from a cached copy\n"
	_, err := mgr.WriteMemory(ctx, m)
	require.NoError(t, err)

	all := getHTMLBody(t, mux, libraryPath)
	require.Equal(t, []string{m2.ID, n.ID, m.ID}, mlRows(all))
	require.Contains(t, all, `aria-label="3 memories and notes"`)
	require.Contains(t, all, `<h1>`)
	require.Contains(t, all, `<a class="ml-chip on" href="/console/library" aria-current="true">Everything<span class="n">3</span></a>`,
		"the rail's first row is the whole Library, with what it holds")
	require.Contains(t, all, `<a class="ml-chip" href="/console/library?type=memories">Memories<span class="n">2</span></a>`)
	require.Contains(t, all, `<a class="ml-chip" href="/console/library?type=notes">Notes<span class="n">1</span></a>`)
	require.NotContains(t, libMain(t, all), "reach rate", "no measure of the store on the first view")
	require.NotContains(t, libMain(t, all), "surfaced of")

	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"?type=memories", []string{m2.ID, m.ID}},
		{"?type=notes", []string{n.ID}},
		{"?q=" + "copy+resolver", []string{m.ID}}, // two words of the text, turned around
		{"?q=one+notes", []string{n.ID}},
		{"?tag=research", []string{n.ID, m.ID}},
		{"?tag=research&type=memories", []string{m.ID}},
		{"?tag=research&project=example-web", []string{n.ID}},
		{"?project=global", []string{m2.ID}},
		{"?q=copy+nowhere", nil},
	} {
		require.ElementsMatch(t, tc.want, mlRows(getHTMLBody(t, mux, libraryPath+tc.query)), tc.query)
	}
	tagged := getHTMLBody(t, mux, libraryPath+"?tag=research&q=one")
	require.Contains(t, tagged, `<a class="ml-chip" href="/console/library?q=one&amp;tag=research&amp;type=memories">Memories<span class="n">0</span></a>`,
		"the rail's halves keep what both have, and count under it")
	require.Contains(t, tagged, `<a class="ml-chip" href="/console/library?q=one&amp;tag=research&amp;type=notes">Notes<span class="n">1</span></a>`)
	require.Contains(t, all, `>research<span class="n">2</span></a>`, "a tag chip counts both")

	for _, bad := range []string{"?type=tasks", "?sort=nope", "?type=notes&sort=reach", "?status=nope"} {
		rr := llGet(mux, libraryPath+bad, "")
		require.Equal(t, http.StatusBadRequest, rr.Code, bad)
		require.Contains(t, html.UnescapeString(rr.Body.String()), "invalid ", bad)
	}
}

// A project's Memories and Notes tabs are this list with the project fixed:
// the same rows, filter and boxes, links that stay in the tab, and the global
// memories its sessions get too after its own.
func TestLibrary_AProjectsTabsAreTheListScoped(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "advanced")
	seedIsolationProject(t, db, "example-ops")
	at := time.Now().UTC().Add(-time.Hour)
	a := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	b := libMemory(t, mgr, core.KindGotcha, "example-ops", "beta", at)
	other := libMemory(t, mgr, core.KindGotcha, "example-web", "elsewhere", at)
	n := libNote(t, mgr, "example-ops", "notes-one", "Notes one", at, nil)
	var global []string
	for i := range inheritedShown + 2 {
		global = append(global, libMemory(t, mgr, core.KindConstraint, "", fmt.Sprintf("rule-%02d", i), at).ID)
	}
	const tab = "/console/projects/example-ops?tab=memories"
	page := getHTMLBody(t, mux, tab)
	own := itPart(t, page, `data-library="memories"`, `id="ml-g-inherited"`)
	require.ElementsMatch(t, []string{a.ID, b.ID}, mlRows(own))
	require.Contains(t, own, `aria-label="2 active"`, "the count is the project's own")
	require.NotContains(t, page, "ml-"+other.ID)
	inherited := itPart(t, page, `id="ml-g-inherited"`, `</section>`)
	require.Len(t, mlRows(inherited), inheritedShown)
	require.Subset(t, global, mlRows(inherited))
	require.Contains(t, inherited, fmt.Sprintf(`%d in all</a>`, len(global)))
	require.Empty(t, ldPicks(inherited), "the global ones are decided on the Library")
	require.Equal(t, []string{n.ID}, mlRows(getHTMLBody(t, mux, "/console/projects/example-ops?tab=notes")))

	narrow := getHTMLBody(t, mux, tab+"&q=body+alpha")
	narrow = itPart(t, narrow, `data-library="memories"`, `</footer>`)
	require.Equal(t, []string{a.ID}, mlRows(narrow))
	require.Contains(t, narrow, `<a class="lib-clear" href="/console/projects/example-ops?tab=memories"`)
	require.Contains(t, narrow, `action="/console/projects/example-ops"`)

	// A decision made in the tab lands on the tab.
	landing, undo := ldDecide(t, mux, tab, "archive", nil, a.ID, b.ID)
	require.Equal(t, "/console/projects/example-ops", landing.Path)
	require.Equal(t, "memories", landing.Query().Get("tab"))
	ldUndo(t, mux, undo)

	bad := getHTMLBody(t, mux, tab+"&sort=nope")
	require.Contains(t, bad, "This address filters the list by something it does not know")
}

// A memory that replaced one compares the two line by line, on its page and
// in the panel; any other id is a 400.
func TestLibrary_CompareWithTheOneItReplaced(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	old := libMemory(t, mgr, core.KindGotcha, "example-ops", "resolver", at)
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "resolver-cause", at)
	m.Body = "the first line\n\nthe line that changed\n"
	_, err := mgr.WriteMemory(context.Background(), m)
	require.NoError(t, err)
	lrSupersede(t, mgr, old, m)

	self := "/console/memories/" + m.ID
	page := getHTMLBody(t, mux, self)
	require.Contains(t, page, `href="`+self+`?compare=`+old.ID+`"`)
	require.NotContains(t, page, `class="item-diff"`, "until it is asked for")
	for _, path := range []string{self + "?compare=" + old.ID, self + "?compare=" + old.ID + "&peek=1"} {
		diff := itPart(t, getHTMLBody(t, mux, path), `<section class="item-diff"`, `</section>`)
		require.Contains(t, diff, "Compared with resolver, which it replaced")
		require.Regexp(t, `data-op="add"><span class="held-diff-sign">\+</span>the line that changed`, diff)
		require.Contains(t, diff, `data-op="del"`)
	}
	require.Equal(t, http.StatusBadRequest, llGet(mux, self+"?compare="+m.ID, "").Code)
}

// Linked from names the notes, memories and tasks whose words hold the item's
// own reference, and never one of a locked project; the outline stands beside
// a text of three headings or more, on the page alone.
func TestLibrary_LinkedFromAndTheOutline(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "advanced")
	at := time.Now().UTC().Add(-time.Hour)
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "resolver-cause", at)
	n := itNote(t, mgr, "example-ops", "ops-notes", "Ops notes", "Read [[resolver-cause]] first.\n\n## One\n\n## Two\n\n## Three\n", at)
	aside := itNote(t, mgr, "example-ops", "aside", "Aside", "resolver, and separately a cause\n\n## One\n\n## Two\n", at)
	task := itTask(t, db, "example-ops", "", "Fix it", core.TaskOpen, at)
	body := "see [[resolver-cause]]"
	_, err := store.UpdateTask(context.Background(), db, task.ID, store.TaskPatch{Body: &body}, "test", at)
	require.NoError(t, err)

	for _, suffix := range []string{"", "?peek=1"} {
		_, cards := itCards(getHTMLBody(t, mux, "/console/memories/"+m.ID+suffix))
		require.Contains(t, cards["linked-from"], `href="/console/notes/`+n.ID+`"`, suffix)
		require.Contains(t, cards["linked-from"], `href="/console/tasks/`+task.ID+`"`, suffix)
		require.Equal(t, 2, strings.Count(cards["linked-from"], "<li>"), "the note that says the words apart is no link")
		_, cards = itCards(getHTMLBody(t, mux, "/console/notes/"+n.ID+suffix))
		if suffix == "" {
			require.Equal(t, 3, strings.Count(cards["outline"], "<li"))
		} else {
			require.NotContains(t, cards, "outline")
		}
	}
	_, cards := itCards(getHTMLBody(t, mux, "/console/notes/"+aside.ID))
	require.NotContains(t, cards, "outline", "two headings are no outline")
}

// The list costs the same statements however many rows it draws, each written
// by a session of its own, and so does a memory's page.
func TestLibrary_NoStatementPerRow(t *testing.T) {
	dir := t.TempDir()
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(filepath.Join(dir, "seam.db")) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	fresh, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	require.NoError(t, fresh.Close())
	log := &pgQueryLog{}
	db := sql.OpenDB(pgConnector{Connector: inner, log: log})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(filepath.Join(dir, "data"), db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), Files: mgr, DataDir: filepath.Join(dir, "data"), APIKey: testKey, Level: "advanced"})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	seedIsolationProject(t, db, "example-ops")
	at := time.Now().UTC().Add(-time.Hour)
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	add := func(from, to int) {
		for i := from; i < to; i++ {
			trap := libMemory(t, mgr, core.KindGotcha, "example-ops", fmt.Sprintf("trap-%02d", i), at)
			trap.SourceSession = mustID(t)
			_, err := mgr.WriteMemory(context.Background(), trap)
			require.NoError(t, err)
			itNote(t, mgr, "example-ops", fmt.Sprintf("n-%02d", i), fmt.Sprintf("Note %d", i), "Read [[alpha]].\n", at)
		}
	}
	add(0, 2)
	paths := []string{libraryPath, libraryPath + "?type=memories", libraryPath + "?type=notes",
		"/console/projects/example-ops?tab=memories", "/console/memories/" + m.ID, "/console/memories/" + m.ID + "?peek=1"}
	few := map[string]int{}
	for _, p := range paths {
		few[p] = len(pgStatements(t, mux, log, p))
	}
	add(2, 20)
	for _, p := range paths {
		n := len(pgStatements(t, mux, log, p))
		t.Logf("%s: %d statements", strings.TrimSuffix(p, m.ID), n)
		require.Equal(t, few[p], n, "%s: eighteen more of each cost no statement", p)
	}
}

// TestLibraryScale_Statements measures the Library on a copy of a seeded
// database, by hand, as TestHomeScale_Statements does Home
// (HOME_SCALE_DB); without the variable it does nothing.
func TestLibraryScale_Statements(t *testing.T) {
	path := os.Getenv("HOME_SCALE_DB")
	if path == "" {
		t.Skip("HOME_SCALE_DB names no database")
	}
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(path) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	db := sql.OpenDB(pgConnector{Connector: inner, log: log})
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "advanced"})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	for _, p := range []string{"/console/memories", "/console/notes", libraryPath, libraryPath + "?type=memories", libraryPath + "?type=notes"} {
		getPeek(t, mux, p)
		log.take()
		rr := getPeek(t, mux, p)
		t.Logf("%s: %d statements, %d bytes, status %d", p, len(log.take()), rr.Body.Len(), rr.Code)
	}
}
