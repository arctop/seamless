package console

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
)

// getPeek issues an authenticated GET and returns the recorder (for asserting on
// the raw body / status).
func getPeek(t *testing.T, mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	return do(mux, req)
}

func writeNote(t *testing.T, mgr *files.Manager, project, slug, title, body string) core.Note {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	n, err := mgr.WriteNote(context.Background(), core.Note{
		ID: id, Title: title, Slug: slug, Project: project, Body: body,
		Created: now, Updated: now,
	})
	require.NoError(t, err)
	return n
}

// insertMemoryRow inserts a bare memories_index row (no file), for the nil-Files
// path where there is no source file to read a body from.
func insertMemoryRow(t *testing.T, db *sql.DB, id, name, project string) {
	t.Helper()
	now := core.FormatTime(time.Now().UTC())
	_, err := db.ExecContext(context.Background(), `
		INSERT INTO memories_index
		    (id, kind, name, description, project, file_path, tags, valid_from,
		     invalid_at, superseded_by, source_session, content_hash, created_at, updated_at)
		VALUES (?, 'gotcha', ?, 'desc', ?, ?, '[]', ?, NULL, NULL, '', 'h', ?, ?)`,
		id, name, project, "memory/"+name+".md", now, now, now)
	require.NoError(t, err)
}

func TestMemoryPeek_FragmentFullJSON(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	_ = db

	target := writeMemory(t, mgr, core.KindGotcha, "seamless", "target-mem", "the target")
	src := writeMemory(t, mgr, core.KindConstraint, "seamless", "src-mem", "the source")
	// Give src a body that links to target.
	src.Body = "prose before [[target-mem]] and after"
	_, err := mgr.WriteMemory(context.Background(), src)
	require.NoError(t, err)

	// Fragment: no layout wrapper, but the linkified body + peek link are present.
	frag := getPeek(t, mux, "/console/memories/"+src.ID+"?peek=1")
	require.Equal(t, http.StatusOK, frag.Code)
	body := frag.Body.String()
	require.NotContains(t, body, "<html", "fragment must not carry the page layout")
	require.Contains(t, body, "src-mem")
	require.Contains(t, body, "/console/memories/"+target.ID)
	require.Contains(t, body, "data-peek")

	// Full page: layout wrapper present.
	full := getPeek(t, mux, "/console/memories/"+src.ID)
	require.Equal(t, http.StatusOK, full.Code)
	require.Contains(t, full.Body.String(), "<html")
	require.Contains(t, full.Body.String(), "src-mem")

	// JSON: raw payload.
	var d memoryDetail
	getJSON(t, mux, "/console/memories/"+src.ID+"?format=json", &d)
	require.Equal(t, "src-mem", d.Name)
	require.True(t, d.BodyLoaded)
	require.Contains(t, d.BodyText, "[[target-mem]]")
	require.Equal(t, "active", d.Status)

	// Missing id -> 404.
	require.Equal(t, http.StatusNotFound, getPeek(t, mux, "/console/memories/nope").Code)

	// Missing id on a fragment fetch -> a fragment-shaped 404 (the pane injects
	// the body verbatim, so a layout-wrapped error page must never come back).
	nf := getPeek(t, mux, "/console/memories/nope?peek=1")
	require.Equal(t, http.StatusNotFound, nf.Code)
	require.NotContains(t, nf.Body.String(), "<html", "error fragment must not carry the page layout")
	require.Contains(t, nf.Body.String(), "peek-entity")
	require.Contains(t, nf.Body.String(), "Not found")
}

func TestMemoryPeek_SupersessionAndStats(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	ctx := context.Background()

	old := writeMemory(t, mgr, core.KindGotcha, "seamless", "old-mem", "old")
	newer := writeMemory(t, mgr, core.KindGotcha, "seamless", "new-mem", "new")
	// old is superseded by newer.
	_, err := db.ExecContext(ctx, `UPDATE memories_index SET superseded_by=?, invalid_at=? WHERE id=?`,
		newer.ID, core.FormatTime(time.Now().UTC()), old.ID)
	require.NoError(t, err)

	// Record an injection + a read of newer, then materialize the stats.
	rec := events.NewRecorder(db)
	_, err = rec.Record(ctx, core.Event{Kind: core.EventInjected, ItemID: newer.ID})
	require.NoError(t, err)
	_, err = rec.Record(ctx, core.Event{Kind: core.EventMemoryRead, ItemID: newer.ID})
	require.NoError(t, err)
	require.NoError(t, store.RebuildRetrievalStats(ctx, db))

	// newer: reverse "supersedes" edge + stats.
	var nd memoryDetail
	getJSON(t, mux, "/console/memories/"+newer.ID+"?format=json", &nd)
	require.Len(t, nd.Supersedes, 1)
	require.Equal(t, old.ID, nd.Supersedes[0].ID)
	require.Equal(t, 1, nd.Injects)
	require.Equal(t, 1, nd.Reads)

	// old: forward "superseded by" edge + status.
	var od memoryDetail
	getJSON(t, mux, "/console/memories/"+old.ID+"?format=json", &od)
	require.Equal(t, "superseded", od.Status)
	require.Equal(t, newer.ID, od.ReplacedByID)
	require.Equal(t, "new-mem", od.ReplacedBy)
}

func TestMemoryPeek_NilFilesMetadataOnly(t *testing.T) {
	db, mux := newConsole(t) // no Files subsystem
	insertMemoryRow(t, db, "01MEM", "no-body", "seamless")

	var d memoryDetail
	getJSON(t, mux, "/console/memories/01MEM?format=json", &d)
	require.Equal(t, "no-body", d.Name)
	require.False(t, d.BodyLoaded, "body is unavailable without a Files subsystem")
	require.False(t, d.CanArchive)

	// The fragment still renders (metadata only).
	frag := getPeek(t, mux, "/console/memories/01MEM?peek=1")
	require.Equal(t, http.StatusOK, frag.Code)
	require.Contains(t, frag.Body.String(), "Body unavailable")
}

func TestNotePeek(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	n := writeNote(t, mgr, "seamless", "research-note", "Research Note", "body text here")

	var d noteDetail
	getJSON(t, mux, "/console/notes/"+n.ID+"?format=json", &d)
	require.Equal(t, "Research Note", d.Title)
	require.True(t, d.BodyLoaded)
	require.Contains(t, d.BodyText, "body text here")

	frag := getPeek(t, mux, "/console/notes/"+n.ID+"?peek=1")
	require.Equal(t, http.StatusOK, frag.Code)
	require.NotContains(t, frag.Body.String(), "<html")
	require.Contains(t, frag.Body.String(), "Research Note")

	require.Equal(t, http.StatusNotFound, getPeek(t, mux, "/console/notes/nope").Code)
}

func TestTaskPeek_DepsAndBlocks(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)

	mk := func(id, title string, deps ...string) {
		require.NoError(t, store.CreateTask(ctx, db, core.Task{
			ID: id, ProjectSlug: "seamless", Title: title, Body: "do " + title,
			Status: core.TaskOpen, DependsOn: deps, CreatedAt: base, UpdatedAt: base,
		}))
	}
	mk("TA", "A")
	mk("TB", "B", "TA")
	mk("TC", "C", "TA")

	// A: raw body in JSON + reverse "blocks" (B and C).
	var a taskDetail
	getJSON(t, mux, "/console/tasks/TA?format=json", &a)
	require.Equal(t, "do A", a.BodyText)
	var blocks []string
	for _, r := range a.Blocks {
		blocks = append(blocks, r.ID)
	}
	require.ElementsMatch(t, []string{"TB", "TC"}, blocks)
	require.Empty(t, a.Deps)

	// B: forward "depends on" (A).
	var b taskDetail
	getJSON(t, mux, "/console/tasks/TB?format=json", &b)
	require.Len(t, b.Deps, 1)
	require.Equal(t, "TA", b.Deps[0].ID)

	// Fragment renders the body; missing id 404s.
	frag := getPeek(t, mux, "/console/tasks/TA?peek=1")
	require.Equal(t, http.StatusOK, frag.Code)
	require.Contains(t, frag.Body.String(), "do A")
	require.Equal(t, http.StatusNotFound, getPeek(t, mux, "/console/tasks/nope").Code)
}

// What waits on a task says that it is a gate and who it waits on, as the
// task's own blockers do; a step's own gate is in its answer, and its word
// tells it on the page.
func TestTaskPeek_BlocksNameTheirGates(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	mk := func(id, title string, kind core.TaskKind, gate core.TaskGate, deps ...string) {
		require.NoError(t, store.CreateTask(ctx, db, core.Task{
			ID: id, ProjectSlug: "seamless", Title: title, Status: core.TaskOpen, Kind: kind, Gate: gate,
			DependsOn: deps, CreatedAt: base, UpdatedAt: base,
		}))
	}
	ask := core.TaskGate{Who: "owner", What: "say yes"}
	mk("TA", "A", core.TaskKindStep, core.TaskGate{})
	mk("TG", "a gate", core.TaskKindGate, ask, "TA")
	mk("TS", "a step with a gate", core.TaskKindStep, ask, "TA")
	mk("TP", "a plain step", core.TaskKindStep, core.TaskGate{}, "TA")

	var a taskDetail
	getJSON(t, mux, "/console/tasks/TA?format=json", &a)
	require.Len(t, a.Blocks, 3)
	for _, r := range a.Blocks {
		require.Equal(t, r.ID == "TG", r.Kind == string(core.TaskKindGate), r.ID)
		require.Equal(t, r.ID != "TP", r.Gate != nil, r.ID)
	}
	for _, page := range []string{"/console/tasks/TA?peek=1", "/console/tasks/TA?reader=1", "/console/tasks/TA"} {
		body := getHTMLBody(t, mux, page)
		_, blocks, found := strings.Cut(body, ">Blocks <span")
		require.True(t, found, "%s lists what waits on the task", page)
		blocks, _, _ = strings.Cut(blocks, "</ul>")
		require.Equal(t, 1, strings.Count(blocks, `data-gate-who="owner"`), "%s names who the gate waits on: %s", page, blocks)
	}
}

func TestProjectPeek_Counts(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, "seamless", "Seamless")
	require.NoError(t, err)
	insertMemoryRow(t, db, "01PM", "pm", "seamless")
	require.NoError(t, store.CreateTask(ctx, db, core.Task{
		ID: "01PT", ProjectSlug: "seamless", Title: "t", Status: core.TaskOpen,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}))

	var d projectDetail
	getJSON(t, mux, "/console/projects/seamless?format=json", &d)
	require.Equal(t, "seamless", d.Slug)
	require.Equal(t, 1, d.Memories)
	require.Equal(t, 1, d.OpenTasks)

	require.Equal(t, http.StatusNotFound, getPeek(t, mux, "/console/projects/nope").Code)
}

func TestNotesPage(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	writeNote(t, mgr, "seamless", "n-a", "Alpha Note", "a")
	writeNote(t, mgr, "", "n-b", "Inbox Note", "b")

	var data notesData
	getJSON(t, mux, "/console/notes?format=json", &data)
	require.Equal(t, 2, data.Count)
	// Inbox ("") group sorts first.
	require.Equal(t, "", data.Groups[0].Project)
	require.Equal(t, "seamless", data.Groups[1].Project)

	html := getPeek(t, mux, "/console/notes")
	require.Equal(t, http.StatusOK, html.Code)
	require.Contains(t, html.Body.String(), "Alpha Note")
}

func TestNotesSearchAndSort(t *testing.T) {
	_, mgr, mux := newConsoleWithFiles(t)
	// Written oldest-first so recent order (newest-updated first) is Zeta, Alpha
	// while name order is Alpha, Zeta -- distinguishing the two sorts.
	writeNote(t, mgr, "seamless", "n-alpha", "Alpha design doc", "x")
	writeNote(t, mgr, "seamless", "n-zeta", "Zeta runbook", "y")

	noteTitles := func(d notesData) []string {
		var out []string
		for _, g := range d.Groups {
			for _, n := range g.Notes {
				out = append(out, n.Title)
			}
		}
		return out
	}

	// ?q filters by title substring (case-insensitive).
	var filtered notesData
	getJSON(t, mux, "/console/notes?format=json&q=RUNBOOK", &filtered)
	require.Equal(t, 1, filtered.Count)
	require.Equal(t, "RUNBOOK", filtered.Query) // echoes the raw query; matching is case-insensitive
	require.Equal(t, []string{"Zeta runbook"}, noteTitles(filtered))

	// A miss yields zero, not an error.
	var none notesData
	getJSON(t, mux, "/console/notes?format=json&q=nomatchxyz", &none)
	require.Equal(t, 0, none.Count)

	// Default sort=recent -> newest-updated first.
	var recent notesData
	getJSON(t, mux, "/console/notes?format=json", &recent)
	require.Equal(t, []string{"Zeta runbook", "Alpha design doc"}, noteTitles(recent))

	// sort=name -> alphabetical by title.
	var byName notesData
	getJSON(t, mux, "/console/notes?format=json&sort=name", &byName)
	require.Equal(t, []string{"Alpha design doc", "Zeta runbook"}, noteTitles(byName))

	// An invalid sort is a styled 400, not a silent fallback.
	bad := getPeek(t, mux, "/console/notes?sort=bogus")
	require.Equal(t, http.StatusBadRequest, bad.Code)
}

func TestSessionAndEventPeekFragments(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: "SESS1", Name: "cc/peek1234", ProjectSlug: "seamless", Status: core.SessionCompleted,
		Findings: "the finding text", Source: "startup", Ambient: true,
		CreatedAt: now.Add(-time.Hour), UpdatedAt: now,
	}))
	evID, err := events.NewRecorder(db).Record(ctx, core.Event{
		Kind: core.EventInjected, SessionID: "SESS1", ProjectSlug: "seamless",
		Payload: map[string]any{"hook": "SessionStart", "content": "briefing text"},
	})
	require.NoError(t, err)

	// Session peek: fragment (no layout), full page (layout), with content.
	sp := getPeek(t, mux, "/console/sessions/SESS1?peek=1")
	require.Equal(t, http.StatusOK, sp.Code)
	spBody := sp.Body.String()
	require.NotContains(t, spBody, "<html")
	require.Contains(t, spBody, "cc/peek1234")
	require.Contains(t, spBody, "the finding text")
	require.Contains(t, spBody, `class="session-peek-metrics"`)
	require.Contains(t, spBody, `class="session-peek-outcome"`)
	require.NotContains(t, spBody, `class="peek-kv"`, "session facts use compact grouped values, not a stretched definition list")
	fullBody := getPeek(t, mux, "/console/sessions/SESS1").Body.String()
	require.Contains(t, fullBody, "<html")
	require.Contains(t, fullBody, `id="session-asked"`)
	require.Contains(t, fullBody, `class="session-workspace"`)
	require.Contains(t, fullBody, "Activity timeline")

	// Event peek: fragment shows the injected content + session peek link.
	ep := getPeek(t, mux, "/console/events/"+evID+"?peek=1")
	require.Equal(t, http.StatusOK, ep.Code)
	require.NotContains(t, ep.Body.String(), "<html")
	require.Contains(t, ep.Body.String(), "briefing text")
	require.Contains(t, ep.Body.String(), "/console/sessions/SESS1")
}

func TestPeekFacts_KeepValuesBesideLabels(t *testing.T) {
	css := string(consoleCSS)
	require.Contains(t, css, ".peek-kv dd { margin: 0; text-align: left;",
		"shared peek facts should not push values to the far edge of a wide card")
	require.Contains(t, css, ".session-meta-list > div {")
	require.Contains(t, css, "grid-template-columns: 72px minmax(0, 1fr)",
		"the full session inspector uses a compact label column")
}
