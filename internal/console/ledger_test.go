package console

import (
	"context"
	"database/sql"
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

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// ledgerSection is the ledger's markup on a Review page.
func ledgerSection(t *testing.T, page string) string {
	t.Helper()
	start := strings.Index(page, `<section class="lg" id="ledger"`)
	require.NotEqual(t, -1, start, "no ledger on the page")
	end := strings.Index(page[start:], `<div class="lib-layout"`)
	if end == -1 {
		return page[start:]
	}
	return page[start : start+end]
}

// ledgerRow is one cause's cell of the ledger, "" when the ledger draws none
// for it.
func ledgerRow(lg, key string) string {
	at := strings.Index(lg, ` id="lg-`+key+`"`)
	if at == -1 {
		return ""
	}
	start := strings.LastIndex(lg[:at], "<li ")
	return lg[start : at+strings.Index(lg[at:], "</li>")]
}

// ledgerSessionAt records a session that started in project at the given time.
func ledgerSessionAt(t *testing.T, db *sql.DB, id, project string, at time.Time) {
	t.Helper()
	ts := core.FormatTime(at)
	_, err := db.Exec(`INSERT INTO sessions (id, name, project_slug, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		id, "cc/"+id, project, ts, ts)
	require.NoError(t, err)
}

// ledgerKindMemory writes an active memory of a kind, created at the time.
func ledgerKindMemory(t *testing.T, f gtFixture, kind core.MemoryKind, project, name string, at time.Time) core.Memory {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	body := "body of " + name
	if kind == core.KindStage {
		body = "Status: open\n\n" + body
	}
	m, err := f.mgr.WriteMemory(f.ctx, core.Memory{
		ID: id, Kind: kind, Name: name, Description: name + " in one line",
		Project: project, Body: body, Created: at, Updated: at, ValidFrom: at,
	})
	require.NoError(t, err)
	return m
}

// A cause a pass computes is its group in the queue: the group's head counts
// it and carries its decision in the group's own form, and the ledger does
// not say it a second time. A cause at zero is not drawn, and one no pass
// looks for says so.
func TestLedger_TheQueueSaysWhatThePassesPropose(t *testing.T) {
	f := gtConsole(t)
	rvArchive(t, f, "example-ops", "stage-a", "stage with status done")
	rvArchive(t, f, "example-ops", "stage-b", "stage with status done")
	rvArchive(t, f, "example-ops", "old-note", "no activity in 90d")

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	lg := ledgerSection(t, page)
	require.Contains(t, lg, `3 memories. 0 have reached an agent. 3 can go.`)

	// Said once, in the queue: the count, the decision, the form that names
	// the rows it decides.
	require.Empty(t, ledgerRow(lg, causeFinished))
	require.Empty(t, ledgerRow(lg, causeQuiet))
	require.NotContains(t, lg, "<button", "the ledger decides nothing itself")
	require.NotContains(t, page, ` form="`, "no button outside its form")
	group := rvGroup(t, page, "finished-stage")
	require.Contains(t, group, `>2 finished stages</h2>`)
	require.Contains(t, group, `id="rd-finished-stage"`)
	require.Contains(t, group, `>Archive all 2</button>`)
	require.Contains(t, group, `data-confirm="Applies all 2 finished stages.`, "a decision over several asks first")
	require.Equal(t, 2, strings.Count(group, `name="id"`), "the form names the two rows it counts")
	require.Equal(t, 1, strings.Count(page, `>Archive all 2</button>`), "the decision is on the page once")
	quiet := rvGroup(t, page, "quiet")
	require.Contains(t, quiet, `>Archive</button>`)
	require.NotContains(t, quiet, `data-confirm=`, "one row is decided at one press")

	// Nothing looks for duplicates here: not checked, which is not zero.
	require.NotEmpty(t, f.svc.dedupNotChecked())
	require.Empty(t, ledgerRow(lg, causeDup))
	require.Contains(t, lg, `<span id="lg-unchecked">Not checked: `)
	require.Contains(t, lg, `duplicates (`+f.svc.dedupNotChecked()+`).</span>`)

	// Nothing asked, nothing named: no cell, and no line that lists zeros.
	require.Empty(t, ledgerRow(lg, causeAsked))
	require.Empty(t, ledgerRow(lg, causeMishaps))
	require.Empty(t, ledgerRow(lg, causePassed))
	require.NotContains(t, lg, "At zero")
	require.Equal(t, 1, strings.Count(lg, "<li "), "the one cause the queue does not hold")
	require.Contains(t, ledgerRow(lg, causeWaiting), `<span class="lg-n">3</span>`)

	// A filter that hides the group leaves the cause on the ledger, as a
	// link to its group: nothing is decided through a form that is not on
	// the page.
	filtered := ledgerSection(t, getPeek(t, f.mux, "/console/gardener?group=plans").Body.String())
	fin := ledgerRow(filtered, causeFinished)
	require.Contains(t, fin, `<span class="lg-n">2</span>`)
	require.Contains(t, fin, "stages the Gardener suggests archiving: done, or with no status.")
	require.NotContains(t, fin, "<button")
	require.Contains(t, fin, `<a class="lg-do" href="/console/gardener#rg-finished-stage" aria-label="Review: 2 Finished">Review<`)

	// The CLI's JSON does not move.
	js := getPeek(t, f.mux, "/console/gardener?format=json").Body.String()
	require.NotContains(t, js, "edger")
}

// Passed over: a session started in its project since it was written, and it
// never reached an agent. A constraint or a stage leads, and the count opens
// exactly the rows it counts.
func TestLedger_PassedOverLeadsWithWhatBriefingsPromise(t *testing.T) {
	f := gtConsole(t)
	now := time.Now().UTC()
	rule := ledgerKindMemory(t, f, core.KindConstraint, "example-ops", "never-force-push", now.Add(-48*time.Hour))
	tip := ledgerKindMemory(t, f, core.KindGotcha, "example-ops", "flaky-port", now.Add(-48*time.Hour))
	late := ledgerKindMemory(t, f, core.KindGotcha, "example-ops", "written-after", now.Add(-time.Minute))
	idle := ledgerKindMemory(t, f, core.KindConstraint, "example-idle", "nobody-came", now.Add(-48*time.Hour))
	ledgerSessionAt(t, f.db, "S1", "example-ops", now.Add(-time.Hour))

	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	row := ledgerRow(lg, causePassed)
	require.Contains(t, row, `<li class="lg-cause is-promised" id="lg-passed-over">`)
	require.Contains(t, row, `<span class="lg-n">2</span>`)
	require.Contains(t, row, "1 is a constraint or stage, which briefings promise")
	require.Contains(t, row, `<a class="lg-do" href="/console/gardener?cause=passed-over#lg-rows" aria-label="See why: 2 Passed over">See why<`,
		"the cause's one link opens the rows it counts")
	require.Less(t, strings.Index(lg, `id="lg-passed-over"`), strings.Index(lg, `id="lg-waiting"`))
	require.Equal(t, strings.Index(lg, "<li "), strings.Index(lg, `<li class="lg-cause is-promised" id="lg-passed-over"`), "a promised memory passed over is the first cause")
	waiting := ledgerRow(lg, causeWaiting)
	require.Contains(t, waiting, `<span class="lg-n">2</span>`, "written after the last start, and a project nobody opened")
	require.Contains(t, waiting, "Nothing to do")
	require.NotContains(t, waiting, "<a ", "waiting has no decision and nothing to open")
	require.NotContains(t, lg, `id="lg-rows"`, "the rows are read when the count is opened")

	open := ledgerSection(t, getPeek(t, f.mux, "/console/gardener?cause=passed-over").Body.String())
	require.Contains(t, ledgerRow(open, causePassed), `aria-current="true"`, "the open cause is marked")
	rows := open[strings.Index(open, `id="lg-rows"`):]
	require.Contains(t, rows, `href="/console/memories/`+rule.ID+`" data-peek`)
	require.Contains(t, rows, `href="/console/memories/`+tip.ID+`"`)
	require.NotContains(t, rows, late.ID)
	require.NotContains(t, rows, idle.ID)
	require.Less(t, strings.Index(rows, rule.ID), strings.Index(rows, tip.ID), "the constraint leads")
	require.Equal(t, 2, strings.Count(rows, "<li "), "as many rows as the count")
	require.Contains(t, rows, "1 session could have had it")

	// Once it reaches an agent it is no longer passed over.
	_, err := f.db.Exec(`INSERT INTO retrieval_stats (item_id, inject_count) VALUES (?, 1)`, rule.ID)
	require.NoError(t, err)
	lg = ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	row = ledgerRow(lg, causePassed)
	require.Contains(t, row, `<span class="lg-n">1</span>`)
	require.NotContains(t, row, "is-promised")
	// How many reached an agent is said once, by the reach figure, which has
	// its denominator; the lead no longer says it a second time.
	require.Contains(t, lg, `<span id="lg-reach"><strong>Reach 33%:</strong> 1 of the 3 memories a session in the last 90 days could have received has reached an agent.</span>`,
		"reach is over the memories that could have reached one: example-idle's is not among them")
	require.NotContains(t, lg, "1 has reached an agent")
	require.Regexp(t, `<p class="lg-lead" id="ledger-lead">\d+ memories\. \d+ can go\.</p>`, lg)

	// When every one of them has, the figure says so in words.
	for _, m := range []core.Memory{tip, late} {
		_, err = f.db.Exec(`INSERT INTO retrieval_stats (item_id, inject_count) VALUES (?, 1)`, m.ID)
		require.NoError(t, err)
	}
	lg = ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	require.Contains(t, lg, `<strong>Reach 100%:</strong> all 3 memories a session in the last 90 days could have received have reached an agent.</span>`)
}

// What the gardener's passes compute is a suggestion: a quiet memory with no
// proposal waiting is no "zero" on the ledger while Home counts it as going
// stale. The ledger says nothing of it, and once a proposal waits the queue
// says it, with the horizon it was raised at.
func TestLedger_SaysWhatTheGardenerSuggests(t *testing.T) {
	f := gtConsole(t)
	// The same data, with the gardener's suggestions on.
	rec := events.NewRecorder(f.db)
	svc, err := New(Config{DB: f.db, Files: f.mgr, Events: rec, DataDir: t.TempDir(), APIKey: testKey, Level: "advanced",
		Gardener: gardener.New(f.db, f.mgr, nil, rec, gardener.FromConfig(config.Defaults().Gardener), slog.Default())})
	require.NoError(t, err)
	f.mux = http.NewServeMux()
	svc.Register(f.mux)
	old := time.Now().UTC().AddDate(0, 0, -300)
	m := gtMemory(t, f, "example-ops", "gone-quiet", "body", "", old)
	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	require.Empty(t, ledgerRow(lg, causeQuiet))
	require.NotRegexp(t, `(?i)zero|quiet|finished`, lg, "no proposal waits, which is not that nothing is quiet")
	require.Contains(t, lg, `<span id="lg-unchecked">Not checked: duplicates (no embeddings).</span>`, "suggestions are on: duplicates alone go unchecked")
	require.Equal(t, "1 memory going stale", ndLine(t, ndRead(t, f.mux), needStale).Title)

	_, err = store.CreateProposal(f.ctx, f.db, store.ProposalArchive, map[string]any{
		"key": "archive:" + m.ID, "id": m.ID, "name": m.Name, "project": m.Project, "kind": string(m.Kind), "reason": "no activity in 30d"})
	require.NoError(t, err)
	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Empty(t, ledgerRow(ledgerSection(t, page), causeQuiet), "the queue says it")
	require.Contains(t, rvGroup(t, page, "quiet"), `>1 quiet for 30 days</h2>`)
	hidden := ledgerRow(ledgerSection(t, getPeek(t, f.mux, "/console/gardener?group=plans").Body.String()), causeQuiet)
	require.Contains(t, hidden, "memory the Gardener suggests archiving: not updated, not read, and it reached no agent.")
	require.NotContains(t, hidden, "days", "each proposal has the horizon it was raised at")
}

// A parent's memories reach its children's sessions, so a parent nobody opens
// is passed over and reached by them, as the briefing gives them; with the
// inheritance switched off they wait again.
func TestLedger_AParentsMemoriesReachItsChildren(t *testing.T) {
	f := gtConsole(t)
	now := time.Now().UTC()
	for _, slug := range []string{"example-suite", "example-web"} {
		_, err := store.EnsureProject(f.ctx, f.db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, store.SetProjectParent(f.ctx, f.db, "example-web", "example-suite", now))
	rule := ledgerKindMemory(t, f, core.KindConstraint, "example-suite", "shared-rule", now.Add(-48*time.Hour))
	ledgerSessionAt(t, f.db, "S1", "example-web", now.Add(-time.Hour))
	const idleBand = "nothing could have reached an agent"

	b := config.Defaults().Briefing
	require.NoError(t, store.SetBriefingConfig(f.ctx, f.db, b))
	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener?cause=passed-over").Body.String())
	require.Contains(t, ledgerRow(lg, causePassed), `<span class="lg-n">1</span>`)
	require.Empty(t, ledgerRow(lg, causeWaiting))
	require.Contains(t, lg[strings.Index(lg, `id="lg-rows"`):], rule.ID, "the rows are the ones counted")
	require.Contains(t, lg, "<strong>Reach 0%:</strong> 0 of the 1 memory a session")
	overview := getPage(t, f.mux, "/console/projects/example-suite?tab=overview")
	require.NotContains(t, overview, idleBand)
	require.Contains(t, overview, `<a href="/console/gardener#ledger">See what was passed over</a>`,
		"the ledger itself: a cause at zero has no row to land on")
	var data projectsData
	getJSON(t, f.mux, "/console/projects?format=json", &data)
	require.Equal(t, 1, data.Reachable)

	b.IncludeParentMemories = false
	require.NoError(t, store.SetBriefingConfig(f.ctx, f.db, b))
	lg = ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	require.Empty(t, ledgerRow(lg, causePassed))
	require.Contains(t, ledgerRow(lg, causeWaiting), ">1<")
	require.Contains(t, getPage(t, f.mux, "/console/projects/example-suite?tab=overview"), idleBand)
	getJSON(t, f.mux, "/console/projects?format=json", &data)
	require.Zero(t, data.Reachable)
}

// The board's JSON keeps what its reach fields meant, over every active
// memory shown; the reach the page draws, over the memories a session could
// have received, has names of its own.
func TestProjects_JSONKeepsTheOldReachBesideTheNew(t *testing.T) {
	f := gtConsole(t)
	now := time.Now().UTC()
	seen := gtMemory(t, f, "example-ops", "seen", "body", "", now.Add(-time.Hour))
	gtMemory(t, f, "example-ops", "unseen", "body", "", now.Add(-time.Hour))
	gtMemory(t, f, "example-idle", "nobody-came", "body", "", now.Add(-time.Hour))
	gtMemory(t, f, "example-idle", "nobody-either", "body", "", now.Add(-time.Hour))
	ledgerSessionAt(t, f.db, "S1", "example-ops", now.Add(-time.Minute))
	_, err := events.NewRecorder(f.db).Record(f.ctx, core.Event{Kind: core.EventInjected, SessionID: "S1", Payload: map[string]any{"item_ids": []any{seen.ID}}})
	require.NoError(t, err)

	var data projectsData
	getJSON(t, f.mux, "/console/projects?format=json&group=family", &data)
	require.Equal(t, []int{1, 4, 25}, []int{data.Surfaced, data.Active, data.ReachRate})
	require.True(t, data.HasReach)
	require.Equal(t, []int{1, 2, 50}, []int{data.ReachableSurfaced, data.Reachable, data.ReachOfReachable})
	require.NotEmpty(t, data.Groups)
	page := getPage(t, f.mux, "/console/projects?sort=coverage")
	require.Contains(t, page, "1 of 2 reached an agent")
	require.Contains(t, page, "of the memories a session in 24h could have received")
}

// Asked for and missing is a list the owner can act on. The words of a search
// are data: bounded, and with what looks like a secret blanked, on the page
// and in the prompt it offers to copy.
func TestLedger_AskedForAndMissingIsAListWithAPrompt(t *testing.T) {
	f := gtConsole(t)
	rec := events.NewRecorder(f.db)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	long := strings.Repeat("deploy ", 60)
	record := func() {
		for _, q := range []string{"how do we rotate the signing key", "how do we rotate the signing key", "token " + secret, long, `<b>bold</b> "quoted"`} {
			_, err := rec.Record(f.ctx, core.Event{Kind: core.EventRecallMiss, SessionID: "S1", ProjectSlug: "example-ops", Payload: map[string]any{"query": q}})
			require.NoError(t, err)
		}
	}

	// A prompt that matched nothing is a number: it is no search, and
	// Interactions shows it with its words.
	lone := ledgerRow(ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String()), causeAsked)
	require.Empty(t, lone, "nothing asked yet")
	_, err := rec.Record(f.ctx, core.Event{Kind: core.EventHookPrompt, SessionID: "S1", ProjectSlug: "example-ops"})
	require.NoError(t, err)
	lone = ledgerRow(ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String()), causeAsked)
	require.Contains(t, lone, `<span class="lg-n">1</span>`)
	require.Contains(t, lone, "prompt matched no memory in the last 14 days. They are not listed here: Interactions shows each one.")
	require.NotContains(t, lone, "<a ", "nothing to open and nothing to decide")

	record()
	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	row := ledgerRow(lg, causeAsked)
	require.Contains(t, row, `<span class="lg-n">4</span>`)
	require.Contains(t, row, `<a class="lg-do" href="/console/gardener?cause=asked#lg-rows" aria-label="List them: 4 Asked for and missing">List them<`)
	require.Contains(t, row, "searches by agents found nothing in the last 14 days (5 calls); 1 prompt matched no memory.")
	require.NotContains(t, lg, "signing key", "the words are read when the row opens")

	page := getPeek(t, f.mux, "/console/gardener?cause=asked").Body.String()
	rows := page[strings.Index(page, `id="lg-rows"`):]
	require.Contains(t, rows, `<q class="lg-query">how do we rotate the signing key</q>`)
	require.Contains(t, rows, "2 times, 1 session")
	require.Contains(t, rows, "example-ops")
	require.Equal(t, 4, strings.Count(rows, `aria-label="Copy for your agent"`))
	require.Contains(t, rows, `Copy for your agent</span>`)
	require.Contains(t, rows, "memory_write in project example-ops")
	require.Contains(t, rows, "searched Seamless for &#34;how do we rotate the signing key&#34; 2 times")
	require.NotContains(t, page, secret, "a secret in a search is blanked, in the row and in the prompt")
	require.NotContains(t, page, strings.Repeat("deploy ", 30), "a long search is cut")
	require.NotContains(t, rows, "<b>bold</b>", "the words are escaped")
	require.Contains(t, rows, "&lt;b&gt;bold&lt;/b&gt;")

	require.LessOrEqual(t, len([]rune(ledgerQuery(long))), ledgerQueryRunes+1)
	require.NotContains(t, ledgerQuery("key "+secret), secret)
}

func TestLedger_NamedInMishapsListsTheMemories(t *testing.T) {
	f := gtConsole(t)
	rec := events.NewRecorder(f.db)
	m := gtMemory(t, f, "example-ops", "check-the-port", "body", "", time.Now().UTC().Add(-time.Hour))
	for range 2 {
		_, err := rec.Record(f.ctx, core.Event{Kind: core.EventAgentMishap, SessionID: "S1", ProjectSlug: "example-ops",
			Payload: map[string]any{"description": "ran it anyway", "item_ids": []any{m.ID}}})
		require.NoError(t, err)
	}
	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	row := ledgerRow(lg, causeMishaps)
	require.Contains(t, row, `<span class="lg-n">1</span>`)
	require.Contains(t, row, "memory named by mishap reports in the last 30 days")

	page := getPeek(t, f.mux, "/console/gardener?cause=mishaps").Body.String()
	rows := page[strings.Index(page, `id="lg-rows"`):]
	require.Contains(t, rows, `href="/console/memories/`+m.ID+`" data-peek>check-the-port</a>`)
	require.Contains(t, rows, "2 reports")
}

// Retrieval as a screen is gone: a browser's request for its address opens
// the fold under the ledger on the same window, and its JSON keeps every
// field for one release.
func TestRetrievalAddress_OpensTheFoldAndKeepsItsJSON(t *testing.T) {
	f := gtConsole(t)
	m := gtMemory(t, f, "example-ops", "watcher-race", "body", "", time.Now().UTC().Add(-time.Hour))
	rec := events.NewRecorder(f.db)
	_, err := rec.Record(f.ctx, core.Event{Kind: core.EventInjected, SessionID: "sessA", Payload: map[string]any{"item_ids": []any{m.ID}}})
	require.NoError(t, err)

	res := getPeek(t, f.mux, "/console/retrieval?w=30d")
	require.Equal(t, http.StatusSeeOther, res.Code)
	require.Equal(t, "/console/gardener?charts=1&w=30d#rv-retrieval", res.Header().Get("Location"))
	require.Equal(t, "/console/gardener?charts=1#rv-retrieval", getPeek(t, f.mux, "/console/retrieval").Header().Get("Location"))

	closed := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.NotContains(t, closed, `id="rv-retrieval"`, "the charts are read when the fold opens")
	require.NotContains(t, closed, "screen-retrieval.css")
	require.Contains(t, closed, `<a id="lg-fold" href="/console/gardener?charts=1#rv-retrieval">Retrieval charts</a>`)

	open := getPeek(t, f.mux, "/console/gardener?charts=1&w=30d").Body.String()
	require.Contains(t, open, `<section class="lg-charts" id="rv-retrieval"`)
	require.Contains(t, open, "screen-retrieval.css")
	require.Contains(t, open, `aria-current="true" href="/console/gardener?charts=1&amp;w=30d#rv-retrieval"`)
	require.Contains(t, open, "How context moved")
	require.NotContains(t, open, `id="lg-fold"`)
	require.NotContains(t, open, "% target", "reach has no fixed target")

	// The address the client pins for the open proposal, and each row's
	// link, keep the fold and its window open: a live refresh of the pinned
	// address draws the same page.
	p, err := store.CreateProposal(f.ctx, f.db, store.ProposalArchive, map[string]any{
		"key": "archive:" + m.ID, "id": m.ID, "name": m.Name, "project": m.Project, "kind": string(m.Kind), "reason": "no activity in 90d"})
	require.NoError(t, err)
	open = getPeek(t, f.mux, "/console/gardener?charts=1&w=30d").Body.String()
	require.Contains(t, open, `data-auto-url="/console/gardener/`+p.ID+`?charts=1&amp;w=30d"`)
	pinned := getPeek(t, f.mux, "/console/gardener/"+p.ID+"?charts=1&w=30d").Body.String()
	require.Contains(t, pinned, `<section class="lg-charts" id="rv-retrieval"`)
	rowsOpen := getPeek(t, f.mux, "/console/gardener?cause=asked&group=cleanup").Body.String()
	require.Contains(t, rowsOpen, `data-auto-url="/console/gardener/`+p.ID+`?cause=asked&amp;group=cleanup"`)
	require.Contains(t, getPeek(t, f.mux, "/console/gardener/"+p.ID+"?cause=asked").Body.String(), `id="lg-rows"`)
	// A value it does not know is refused with the ones it does, as the
	// queue's filters are.
	for path, want := range map[string]string{
		"/console/gardener?cause=nonsense":           `invalid cause &#34;nonsense&#34;: valid values are passed-over, asked, mishaps (or omit)`,
		"/console/gardener?charts=2":                 `invalid charts &#34;2&#34;: valid values are 1 (or omit)`,
		"/console/gardener/" + p.ID + "?cause=quiet": `invalid cause &#34;quiet&#34;`,
	} {
		res := getPeek(t, f.mux, path)
		require.Equal(t, http.StatusBadRequest, res.Code, path)
		require.Contains(t, res.Body.String(), want, path)
	}

	// Below Advanced the fold is not offered; the address still answers.
	setLevel(t, f.db, "standard")
	require.NotContains(t, getPeek(t, f.mux, "/console/gardener").Body.String(), `id="lg-fold"`)
	require.Contains(t, getPeek(t, f.mux, "/console/gardener?charts=1").Body.String(), `id="rv-retrieval"`)

	var data map[string]any
	getJSON(t, f.mux, "/console/retrieval?format=json", &data)
	for _, key := range []string{"injections", "injectedTokens", "memoriesSurfaced", "activeMemories", "reachRate", "sessionsReached",
		"createdInWindow", "retiredInWindow", "window", "windowLabel", "byKind", "byProject", "trend", "trendMax", "topInjected",
		"stale", "staleDays", "briefingSurfaced", "demandedOfSurfaced", "demandRate", "wasteShare", "promptMatches", "recallMisses",
		"missRate", "toolMisses", "deadWeight", "funnelBySurface", "funnelFollowHours"} {
		require.Contains(t, data, key, "the JSON keeps %s for one release", key)
	}
	require.Contains(t, data, "reachable")
	require.EqualValues(t, 100, data["reachRate"], "the old reach keeps its meaning: over every active memory")
	require.EqualValues(t, 0, data["reachable"], "no session in the window: nothing could have reached an agent")

	// Retrieval is no screen and no key: the map lost it.
	for _, sc := range screenRegistry() {
		require.NotEqual(t, "retrieval", sc.ID)
		require.NotEqual(t, "r", sc.Key, "g r went with the screen")
	}
	for _, p := range places {
		require.NotContains(t, p.Screens, "retrieval")
	}
}

// Reach is judged over the memories that could have reached an agent, and
// against no target: its vital says how many did, and points at the ledger.
func TestReach_NoFixedTargetAndADenominatorThatMoves(t *testing.T) {
	win := store.RetrievalWindow{Key: "7d", Label: "7d"}
	none := reachVital(0, 0, store.RetrievalReport{}, win)
	require.Empty(t, none.Value)
	require.Contains(t, none.Sub, "no session in this window")
	require.False(t, none.Band.Show)

	some := reachVital(3, 12, store.RetrievalReport{}, win)
	require.Equal(t, "25%", some.Value)
	require.Equal(t, "3 of 12 memories that could have reached an agent did", some.Sub)
	require.Empty(t, some.Band.Tone, "no verdict: there is no target to be under")
	require.Equal(t, "of the memories a session in 7d could have received", some.Band.Text)
	require.False(t, some.Delta.Show, "the prior window was over other projects")
	require.Equal(t, ledgerHref, some.Href, "its next step is the cause that can be decided")

	f := gtConsole(t)
	gtMemory(t, f, "example-ops", "a-memory", "body", "", time.Now().UTC().Add(-time.Hour))
	for _, path := range []string{"/console/sky", "/console/projects", "/console/projects/example-ops", "/console/gardener?charts=1"} {
		body := getPeek(t, f.mux, path).Body.String()
		require.NotContains(t, body, "55%", path)
		require.NotContains(t, body, "% target</span>", path+": no reach band judges against a target here")
	}
}

// TestLedgerScale measures the ledger alone on a copy of a seeded data dir
// (REVIEW_SCALE_DATA, the review harness's instance A: the owner's scale):
// its statements and its time. A measurement, run by hand.
//
//	REVIEW_SCALE_DATA=/abs/copy/of/.seamless go test -run TestLedgerScale -v ./internal/console/
func TestLedgerScale(t *testing.T) {
	dir := os.Getenv("REVIEW_SCALE_DATA")
	if dir == "" {
		t.Skip("REVIEW_SCALE_DATA names no data dir")
	}
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(filepath.Join(dir, "seam.db")) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	counted := sql.OpenDB(pgConnector{Connector: inner, log: log})
	counted.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = counted.Close() })
	mgr, err := files.NewManager(dir, counted, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	rec := events.NewRecorder(counted)
	svc, err := New(Config{DB: counted, Files: mgr, Events: rec, DataDir: dir, APIKey: testKey, Level: "advanced",
		Gardener: gardener.New(counted, mgr, nil, rec, gardener.FromConfig(config.Gardener{}), slog.Default())})
	require.NoError(t, err)

	ctx := context.Background()
	pending, err := store.PendingProposals(ctx, counted, "")
	require.NoError(t, err)
	all := make([]proposalCard, 0, len(pending))
	for _, p := range pending {
		all = append(all, svc.toProposalCard(ctx, p))
	}
	_, _, groups := buildQueue(all, "")
	for _, path := range []string{"/console/gardener", "/console/gardener?cause=passed-over", "/console/gardener?cause=asked"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		svc.ledgerFor(req, all, groups) // warm
		log.take()
		best := time.Hour
		var v *ledgerView
		for range 20 {
			began := time.Now()
			v = svc.ledgerFor(req, all, groups)
			best = min(best, time.Since(began))
		}
		ran := log.take()
		t.Logf("%s: %d statements a call, best of 20 %s; %s", path, len(ran)/20, best.Round(10*time.Microsecond), v.Lead)
		for _, c := range v.Causes {
			t.Logf("  %-22s %5d  %s", c.Label, c.Count, c.Decision)
		}
		t.Logf("  %s reach %d of %d", v.Unchecked, v.Reached, v.Could)
	}
}

// The ledger reads through the request's handle: a locked project's memories,
// sessions, searches and mishap reports are in no count and no row.
func TestLedger_LockedProjectIsAbsent(t *testing.T) {
	const locked = "example-finance"
	f := gtConsole(t, locked)
	now := time.Now().UTC()
	hidden := ledgerKindMemory(t, f, core.KindConstraint, locked, "ledger-close-rule", now.Add(-48*time.Hour))
	shown := ledgerKindMemory(t, f, core.KindConstraint, "example-ops", "ops-rule", now.Add(-48*time.Hour))
	ledgerSessionAt(t, f.db, "S1", locked, now.Add(-time.Hour))
	ledgerSessionAt(t, f.db, "S2", "example-ops", now.Add(-time.Hour))
	rec := events.NewRecorder(f.db)
	for _, project := range []string{locked, "example-ops"} {
		_, err := rec.Record(f.ctx, core.Event{Kind: core.EventRecallMiss, SessionID: "S-" + project, ProjectSlug: project,
			Payload: map[string]any{"query": "the words asked in " + project}})
		require.NoError(t, err)
		id := shown.ID
		if project == locked {
			id = hidden.ID
		}
		_, err = rec.Record(f.ctx, core.Event{Kind: core.EventAgentMishap, SessionID: "S-" + project, ProjectSlug: project,
			Payload: map[string]any{"description": "a mishap", "item_ids": []any{id}}})
		require.NoError(t, err)
	}

	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	require.Contains(t, lg, `id="ledger-lead">1 memory. `, "the locked project's memory is not counted")
	require.Contains(t, lg, "<strong>Reach 0%:</strong> 0 of the 1 memory a session", "nor is it in what a session could have received")
	require.Contains(t, ledgerRow(lg, causePassed), `<span class="lg-n">1</span>`)
	require.Contains(t, ledgerRow(lg, causeAsked), `<span class="lg-n">1</span>`)
	require.Contains(t, ledgerRow(lg, causeMishaps), `<span class="lg-n">1</span>`)
	for _, cause := range []string{causePassed, causeAsked, causeMishaps} {
		page := getPeek(t, f.mux, "/console/gardener?cause="+cause).Body.String()
		require.Contains(t, page, `id="lg-rows"`, cause)
		for _, absent := range []string{hidden.ID, hidden.Name, "the words asked in " + locked} {
			require.NotContains(t, page, absent, "%s names the locked project's %s", cause, absent)
		}
	}
	require.Contains(t, getPeek(t, f.mux, "/console/gardener?cause=passed-over").Body.String(), shown.Name)
	require.Contains(t, getPeek(t, f.mux, "/console/gardener?cause=asked").Body.String(), "the words asked in example-ops")
}
