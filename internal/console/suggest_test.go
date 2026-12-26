package console

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	sqlite "modernc.org/sqlite"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// sgCountedConsole is a console whose every read goes through a handle that
// logs its statements (plan_graph_test.go's connector), with a second handle
// on the same database to seed through.
func sgCountedConsole(t *testing.T) (*sql.DB, *Service, *pgQueryLog) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seam.db")
	seed, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = seed.Close() })
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(path) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	counted := sql.OpenDB(pgConnector{Connector: inner, log: log})
	counted.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = counted.Close() })
	svc, err := New(Config{
		DB: counted, Events: events.NewRecorder(counted), APIKey: testKey,
		Retrieve: retrieve.New(counted, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
	})
	require.NoError(t, err)
	return seed, svc, log
}

// sgDraw renders the partial a subject's page draws, as that page would.
func sgDraw(t *testing.T, f gtFixture, page string, sg *suggestion) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, f.svc.pages[page].ExecuteTemplate(&b, "suggest-on", sg))
	return b.String()
}

// A waiting suggestion shows on its subject: the memory an archive names,
// the task a stale-task names, the plan a settlement names. The reader
// answers for every subject a page shows at once, from the proposals as they
// stand, and what is decided on Review alone offers the way there.
func TestSuggest_OnItsSubject(t *testing.T) {
	f := gtConsole(t)
	mem, archive := rvArchive(t, f, "example-ops", "freeze-window", "stage with status done, no update in 14d")
	dropTask, _, stalled, _ := wgSeedWorkRecord(t, f)
	keep := gtMemory(t, f, "example-ops", "deploy-window", "Tuesdays.", "", time.Now().UTC())
	drop := gtMemory(t, f, "example-ops", "deploy-days", "Tuesday.", "", time.Now().UTC())
	merge := gtMerge(t, f, keep, drop)
	taskID := payloadStr(dropTask.Payload, "id")
	plan := suggestPlanKey("example-ops", "rollout")

	got := f.svc.suggestionsFor(f.ctx, []string{mem.ID, taskID, plan, keep.ID, drop.ID, "01NOSUCHSUBJECT"})
	require.Len(t, got, 5, "one for each subject something waits for, none for the rest")
	require.Nil(t, got["01NOSUCHSUBJECT"])
	require.Nil(t, got["01NOSUCHSUBJECT"].At("/console/"), "nothing waits: nothing to draw")

	sg := got[mem.ID]
	require.Equal(t, archive.ID, sg.ID)
	require.Equal(t, "/console/gardener/"+archive.ID, sg.Href)
	require.Equal(t, "Archive memory", sg.Title)
	require.Equal(t, "It is a stage whose Status line reads done, so it gates nothing, and it has not changed in 14 days.", sg.Why)
	require.True(t, sg.Apply)
	require.True(t, sg.CanAct)
	require.Equal(t, dropTask.ID, got[taskID].ID)
	require.Equal(t, "Drop stale task", got[taskID].Title)
	require.Equal(t, stalled.ID, got[plan].ID, "a plan is named by its project and slug")
	require.Equal(t, merge.ID, got[keep.ID].ID)
	require.Same(t, got[keep.ID], got[drop.ID], "both memories of a merge show the one proposal")
	require.False(t, got[keep.ID].Apply, "which memory a merge keeps is a choice: it is decided on Review")
	require.Nil(t, f.svc.suggestionsFor(f.ctx, nil), "a page with no subjects asks nothing")

	// The partial: Apply and Dismiss on the proposal's own routes, naming
	// the page to come back to; nil draws nothing.
	back := "/console/memories/" + mem.ID + "#item-banner"
	html := sgDraw(t, f, "memories", sg.At(back))
	require.Empty(t, sg.Return, "At leaves the shared suggestion as it was")
	require.Contains(t, html, `id="sg-`+archive.ID+`" data-suggestion="`+archive.ID+`"`)
	require.Contains(t, html, "<strong>Suggested: Archive memory.</strong> It is a stage whose Status line reads done")
	require.Contains(t, html, `<a href="/console/gardener/`+archive.ID+`">The evidence, on Review</a>`)
	require.Contains(t, html, `method="post" action="/console/gardener/`+archive.ID+`/apply"`)
	require.Contains(t, html, `<input type="hidden" name="return" value="`+back+`">`)
	require.Contains(t, html, `>Apply</button>`)
	require.Contains(t, html, `formaction="/console/gardener/`+archive.ID+`/dismiss">Dismiss</button>`)
	require.Empty(t, strings.TrimSpace(sgDraw(t, f, "tasks", nil)), "no suggestion, no markup")
	for _, page := range []string{"plans", "tasks", "memories", "projectdetail", "notes"} {
		require.NotNil(t, f.svc.pages[page].Lookup("suggest-on"), "%s can draw the partial", page)
	}
	mergeHTML := sgDraw(t, f, "memories", got[keep.ID].At(back))
	require.NotContains(t, mergeHTML, ">Apply</button>")
	require.Contains(t, mergeHTML, ">Dismiss</button>")

	// Apply from the subject's page lands back on it, at its anchor, with
	// the notice and, for a client that follows, the Undo.
	rr := rvFollow(f.mux, "/console/gardener/"+archive.ID+"/apply", "return="+url.QueryEscape(back))
	require.Equal(t, http.StatusNoContent, rr.Code)
	loc, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Equal(t, "/console/memories/"+mem.ID, loc.Path)
	require.Equal(t, "item-banner", loc.Fragment)
	require.Equal(t, "Applied: Archive memory, freeze-window · example-ops.", loc.Query().Get("notice"))
	require.Equal(t, "/console/gardener/"+archive.ID+"/undo", rr.Header().Get(undoHeader))
	require.Equal(t, store.ProposalApplied, rvStatus(t, f, archive.ID))
	require.Nil(t, f.svc.suggestionsFor(f.ctx, []string{mem.ID})[mem.ID], "decided: it no longer shows on its subject")

	// Dismiss the same way; a return that names no console page is not
	// followed, and the decision lands on Review as it always did.
	rr = postForm(f.mux, "/console/gardener/"+dropTask.ID+"/dismiss", "return=/console/tasks%23tl-"+taskID)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/tasks?notice=Dismissed"), rr.Header().Get("Location"))
	require.True(t, strings.HasSuffix(rr.Header().Get("Location"), "#tl-"+taskID), rr.Header().Get("Location"))
	for i, bad := range []string{"https://example.com/", "//example.com/console/", "/elsewhere"} {
		_, p := rvArchive(t, f, "example-ops", "bad-return-"+strconv.Itoa(i), "no activity in 90d")
		rr = postForm(f.mux, "/console/gardener/"+p.ID+"/dismiss", "return="+url.QueryEscape(bad))
		require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener?notice="), "%s: %s", bad, rr.Header().Get("Location"))
	}
}

// One statement a page, whatever the number of rows: the pending proposals,
// read once.
func TestSuggest_OneStatementWhateverTheRows(t *testing.T) {
	seed, svc, log := sgCountedConsole(t)
	ctx := t.Context()
	var ids []string
	for i := range 40 {
		id := mustID(t)
		ids = append(ids, id)
		payload := map[string]any{"key": "archive:" + id, "id": id, "name": "m", "project": "example-ops", "kind": "gotcha",
			"reason": "no activity in 90d"}
		if i%4 == 0 {
			payload["source"], payload[gardener.PayloadProposedBy] = "request", "cc/a-session"
		}
		_, err := store.CreateProposal(ctx, seed, store.ProposalArchive, payload)
		require.NoError(t, err)
	}
	log.take()
	got := svc.suggestionsFor(ctx, ids)
	statements := log.take()
	require.Len(t, got, 40)
	require.Len(t, statements, 1, "the statements it ran: %v", statements)
	require.Contains(t, statements[0], "FROM gardener_proposals WHERE status = ?")
	log.take()
	require.Len(t, svc.suggestionsFor(ctx, ids[:1]), 1)
	require.Len(t, log.take(), 1, "one row or forty: the same one statement")
}
