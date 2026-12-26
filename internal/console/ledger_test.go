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

// ledgerRow is one cause's row of the ledger, "" when the cause has no row.
func ledgerRow(lg, key string) string {
	start := strings.Index(lg, `<tr id="lg-`+key+`"`)
	if start == -1 {
		return ""
	}
	return lg[start : start+strings.Index(lg[start:], "</tr>")]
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

// A cause a pass computes is counted from what that pass proposes: the
// ledger's count is its group's length, its decision is the group's own form,
// and a cause at zero is one line at the foot, never a row.
func TestLedger_CountsWhatTheGroupsHold(t *testing.T) {
	f := gtConsole(t)
	rvArchive(t, f, "example-ops", "stage-a", "stage with status done")
	rvArchive(t, f, "example-ops", "stage-b", "stage with status done")
	rvArchive(t, f, "example-ops", "old-note", "no activity in 90d")

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	lg := ledgerSection(t, page)
	require.Contains(t, lg, `3 memories. 0 have reached an agent. 3 can go.`)

	fin := ledgerRow(lg, causeFinished)
	require.Contains(t, fin, `>2</a>`)
	require.Contains(t, fin, `href="/console/gardener#rg-finished-stage"`, "the count opens the rows it counts")
	require.Contains(t, fin, `form="rd-finished-stage"`, "the decision posts the group's own form")
	require.Contains(t, fin, `>Archive all 2</button>`)
	require.Contains(t, fin, `data-confirm=`, "a decision over several asks first")
	group := rvGroup(t, page, "finished-stage")
	require.Contains(t, group, `id="rd-finished-stage"`)
	require.Equal(t, 2, strings.Count(group, `name="id"`), "the form the ledger posts names the two rows it counts")

	quiet := ledgerRow(lg, causeQuiet)
	require.Contains(t, quiet, `>1</a>`)
	require.Contains(t, quiet, `form="rd-quiet"`)
	require.NotContains(t, quiet, `data-confirm=`, "one row is decided at one press, as its group is")

	// Nothing looks for duplicates here: not checked, which is not zero.
	dup := ledgerRow(lg, causeDup)
	require.Contains(t, dup, `<td class="lg-n">not checked</td>`)
	require.Contains(t, dup, f.svc.dedupNotChecked())
	require.NotEmpty(t, f.svc.dedupNotChecked())
	require.NotContains(t, dup, "<button")
	require.NotContains(t, lg, "duplicates and", "a cause not checked is never listed at zero")

	// Nothing asked, nothing named: one quiet line, no rows.
	require.Empty(t, ledgerRow(lg, causeAsked))
	require.Empty(t, ledgerRow(lg, causeMishaps))
	require.Contains(t, lg, `<span id="lg-zero">At zero: passed over, asked for and missing and named in mishaps.</span>`)

	// A filter that hides the group leaves the count and turns the decision
	// into a link: nothing is decided through a form that is not on the page.
	filtered := ledgerSection(t, getPeek(t, f.mux, "/console/gardener?group=plans").Body.String())
	fin = ledgerRow(filtered, causeFinished)
	require.Contains(t, fin, `>2</a>`)
	require.NotContains(t, fin, "<button")
	require.Contains(t, fin, `<a class="btn small" href="/console/gardener#rg-finished-stage">Review</a>`)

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
	require.Contains(t, row, `class="is-promised"`)
	require.Contains(t, row, `>2</a>`)
	require.Contains(t, row, "1 is a constraint or stage, which briefings promise")
	require.Contains(t, row, `href="/console/gardener?cause=passed-over#lg-rows"`)
	require.Less(t, strings.Index(lg, `id="lg-passed-over"`), strings.Index(lg, `id="lg-waiting"`))
	require.Equal(t, strings.Index(lg, "<tr "), strings.Index(lg, `<tr id="lg-passed-over"`), "a promised memory passed over is the first row")
	waiting := ledgerRow(lg, causeWaiting)
	require.Contains(t, waiting, ">2<", "written after the last start, and a project nobody opened")
	require.Contains(t, waiting, "Nothing to do")
	require.NotContains(t, waiting, "<a ", "waiting has no decision and nothing to open")
	require.NotContains(t, lg, `id="lg-rows"`, "the rows are read when the count is opened")

	open := ledgerSection(t, getPeek(t, f.mux, "/console/gardener?cause=passed-over").Body.String())
	rows := open[strings.Index(open, `id="lg-rows"`):]
	require.Contains(t, rows, `href="/console/memories/`+rule.ID+`" data-peek`)
	require.Contains(t, rows, `href="/console/memories/`+tip.ID+`"`)
	require.NotContains(t, rows, late.ID)
	require.NotContains(t, rows, idle.ID)
	require.Less(t, strings.Index(rows, rule.ID), strings.Index(rows, tip.ID), "the constraint leads")
	require.Equal(t, 2, strings.Count(rows, "<li "), "as many rows as the count")
	require.Contains(t, rows, "1 session started in its project")

	// Once it reaches an agent it is no longer passed over.
	_, err := f.db.Exec(`INSERT INTO retrieval_stats (item_id, inject_count) VALUES (?, 1)`, rule.ID)
	require.NoError(t, err)
	lg = ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	row = ledgerRow(lg, causePassed)
	require.Contains(t, row, `>1</a>`)
	require.NotContains(t, row, "is-promised")
	require.Contains(t, lg, "1 has reached an agent")
	require.Contains(t, lg, `Reach: 1 of the 3 memories in projects with a session in the last 90 days have reached an agent (33%).`,
		"reach is over the memories that could have reached one: example-idle's is not among them")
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

	// A prompt that matched nothing is a number: its words are not kept.
	lone := ledgerRow(ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String()), causeAsked)
	require.Empty(t, lone, "nothing asked yet")
	_, err := rec.Record(f.ctx, core.Event{Kind: core.EventHookPrompt, SessionID: "S1", ProjectSlug: "example-ops"})
	require.NoError(t, err)
	lone = ledgerRow(ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String()), causeAsked)
	require.Contains(t, lone, `<td class="lg-n">1</td>`)
	require.Contains(t, lone, "prompt matched no memory in the last 14 days. A prompt&#39;s words are not kept")
	require.NotContains(t, lone, "<a ", "nothing to open and nothing to decide")

	record()
	lg := ledgerSection(t, getPeek(t, f.mux, "/console/gardener").Body.String())
	row := ledgerRow(lg, causeAsked)
	require.Contains(t, row, `>4</a>`)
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
	require.Contains(t, row, `>1</a>`)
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
	require.NotContains(t, getPeek(t, f.mux, "/console/gardener?cause=nonsense").Body.String(), "nonsense")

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
	require.Equal(t, "of memories in projects with a session in 7d", some.Band.Text)
	require.False(t, some.Delta.Show, "the prior window was over other projects")
	require.Equal(t, ledgerPassedHref, some.Href, "its next step is the cause that can be decided")

	require.False(t, reachBand(true).Show, "Projects' reach over every active memory carries no judgment")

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
			t.Logf("  %-22s %5d  %s %s", c.Label, c.Count, c.NotChecked, c.Decision)
		}
		t.Logf("  %s reach %d of %d", v.Zero, v.Reached, v.Could)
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
	require.Contains(t, lg, "1 memory. 0 have reached an agent.")
	require.Contains(t, ledgerRow(lg, causePassed), `>1</a>`)
	require.Contains(t, ledgerRow(lg, causeAsked), `>1</a>`)
	require.Contains(t, ledgerRow(lg, causeMishaps), `>1</a>`)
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
