package console

// Tests of what needs the owner as Home says it: every kind the fixture
// seeds, the lines nothing counts (needs.go), the links a level offers, what
// surrounds the queue (home_frame.go), where a decision returns, and Mark
// reviewed on the Mishaps screen (plan:console-ux-pass UX 12,
// plan:console-next I5).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/backup"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/update"
)

// ndConsole is a console with a files layer, at a chosen level and feature
// state, with test views of the backup service and the update check.
type ndConsole struct {
	db      *sql.DB
	mgr     *files.Manager
	mux     *http.ServeMux
	backups *fakeBackups
	updates *fakeUpdates
}

func ndNew(t *testing.T, lvl string, feats config.Features) *ndConsole {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dataDir := filepath.Join(dir, "data")
	mgr, err := files.NewManager(dataDir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	c := &ndConsole{db: db, mgr: mgr,
		backups: &fakeBackups{db: db, status: backup.Status{LastBackup: &backup.Record{At: time.Now().Add(-time.Hour)}}},
		updates: &fakeUpdates{db: db, status: update.Status{Settings: update.Settings{Check: true}}}}
	svc, err := New(Config{DB: db, Files: mgr, Events: events.NewRecorder(db), APIKey: testKey, DataDir: dataDir,
		Level: lvl, Features: feats, Backups: c.backups, Updates: c.updates})
	require.NoError(t, err)
	c.mux = http.NewServeMux()
	svc.Register(c.mux)
	return c
}

// ndSession creates a session; live sessions heartbeat now.
func ndSession(t *testing.T, db *sql.DB, name, project string, live bool) string {
	t.Helper()
	id := mustID(t)
	at := time.Now().UTC()
	status := core.SessionActive
	if !live {
		at, status = at.Add(-48*time.Hour), core.SessionCompleted
	}
	require.NoError(t, store.CreateSession(context.Background(), db, core.Session{
		ID: id, Name: name, ProjectSlug: project, Status: status, CreatedAt: at.Add(-time.Hour), UpdatedAt: at,
	}))
	return id
}

// ndTask creates a task, filling its id, creator and times.
func ndTask(t *testing.T, db *sql.DB, task core.Task) string {
	t.Helper()
	if task.ID == "" {
		task.ID = mustID(t)
	}
	if task.CreatedAt.IsZero() {
		task.CreatedAt = time.Now().UTC().Add(-2 * time.Hour)
	}
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = task.CreatedAt
	}
	if task.Status == "" {
		task.Status = core.TaskOpen
	}
	task.CreatedBy = "test"
	require.NoError(t, store.CreateTask(context.Background(), db, task))
	return task.ID
}

// ndCapture writes a captured Claude Code plan in a status.
func ndCapture(t *testing.T, mgr *files.Manager, project, slug, status string) core.Note {
	t.Helper()
	now := time.Now().UTC().Add(-time.Hour)
	n, err := mgr.WriteNote(context.Background(), core.Note{
		ID: mustID(t), Slug: "cc-plan-" + slug, Title: "Plan " + slug, Project: project, Description: "captured " + slug,
		Body: "# " + slug, Tags: plans.SetStatusTag([]string{plans.TagPlan, plans.SlugTag(slug)}, status),
		Created: now, Updated: now,
	})
	require.NoError(t, err)
	return n
}

// ndMishap records one agent.mishap report at ts.
func ndMishap(t *testing.T, db *sql.DB, project, desc string, ts time.Time) string {
	t.Helper()
	p := map[string]any{"description": desc}
	if typ, _ := core.ParseMishap(desc); typ != "" {
		p["type"] = string(typ)
	}
	id, err := events.NewRecorder(db).Record(context.Background(), core.Event{
		Kind: core.EventAgentMishap, ProjectSlug: project, TS: ts, Payload: p,
	})
	require.NoError(t, err)
	return id
}

// ndHeld holds one write for the owner.
func ndHeld(t *testing.T, db *sql.DB, project string) {
	t.Helper()
	require.NoError(t, store.InsertHeldWrite(context.Background(), db, store.HeldWrite{
		ID: mustID(t), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mustID(t),
		Project: project, Name: "held-rule", MemoryKind: core.KindConstraint, Reasons: []string{"outside-text"},
		Content: "a held body",
	}))
}

// ndRead is Home's JSON answer.
func ndRead(t *testing.T, mux *http.ServeMux) homeData {
	t.Helper()
	var d homeData
	getJSON(t, mux, homePath+"?format=json", &d)
	return d
}

// ndRows is every row Home lists, lane by lane.
func ndRows(d homeData) []homeRow {
	var out []homeRow
	for _, lane := range d.Lanes {
		out = append(out, lane.Rows...)
	}
	return out
}

// ndLane is the rows of one lane.
func ndLane(t *testing.T, d homeData, key string) []homeRow {
	t.Helper()
	for _, lane := range d.Lanes {
		if lane.Key == key {
			return lane.Rows
		}
	}
	t.Fatalf("no lane %s", key)
	return nil
}

// ndKinds lists the kinds of the rows, each once, in the order drawn.
func ndKinds(rows []homeRow) []string {
	var out []string
	for _, r := range rows {
		if !slices.Contains(out, r.Kind) {
			out = append(out, r.Kind)
		}
	}
	return out
}

// ndOf is Home's rows of one kind.
func ndOf(d homeData, kind string) []homeRow {
	var out []homeRow
	for _, r := range ndRows(d) {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

// ndLine is the one row of a kind that has one.
func ndLine(t *testing.T, d homeData, kind string) homeRow {
	t.Helper()
	rows := ndOf(d, kind)
	require.Len(t, rows, 1, "%s in %v", kind, ndKinds(ndRows(d)))
	return rows[0]
}

// ndPane is an open item as JSON, by its row.
func ndPane(t *testing.T, mux *http.ServeMux, row homeRow) homePane {
	t.Helper()
	var d homeData
	getJSON(t, mux, row.Href+"?format=json", &d)
	require.NotNil(t, d.Selected, row.ID)
	require.False(t, d.Selected.Gone, row.ID)
	return *d.Selected
}

// ndPost posts a form as the owner's browser does: the cookie, the
// same-origin fetch header, and X-Seam-Follow when follow (navigation.js).
func ndPost(mux *http.ServeMux, path string, form url.Values, follow bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8081"+path, strings.NewReader(form.Encode()))
	req.AddCookie(consoleCookie())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if follow {
		req.Header.Set("X-Seam-Follow", "1")
	}
	return do(mux, req)
}

// ndAct takes the decision an open item posts to action, as its form in the
// pane posts it, with fields set over the form's own.
func ndAct(t *testing.T, mux *http.ServeMux, row homeRow, action string, fields url.Values) *httptest.ResponseRecorder {
	t.Helper()
	f := hmFormTo(t, sbPage(t, mux, row.Href), action)
	for k, v := range fields {
		f.Fields[k] = v
	}
	return ndPost(mux, f.Action, f.Fields, true)
}

// ndMain is the page's <main> element: what the page itself links, apart
// from the sidebar.
func ndMain(t *testing.T, body string) string {
	t.Helper()
	start, end := strings.Index(body, "<main"), strings.Index(body, "</main>")
	require.True(t, start >= 0 && end > start)
	return body[start:end]
}

// ndFixture seeds one of every item Home has while every feature it
// reads is on: a held write, a lock declaration, gates on the owner and on a
// reviewer, a presented plan, a lapsed and a claimless claim, mishaps, a
// proposal and a near-done plan; with a live agent holding a plan step.
type ndSeeded struct {
	gateID, otherGateID, lapsedID, claimlessID, heldStepID, readyID, liveID string
	lock                                                                    core.RepoLock
}

func ndFixture(t *testing.T, c *ndConsole) ndSeeded {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	var s ndSeeded
	ndHeld(t, c.db, "example-ops")
	s.lock = lkSeedLock(t, c.db, "main", "/work/app", core.RepoLockRequested, "example-ops")
	s.gateID = ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Sign the vendor renewal", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "sign the renewal"}})
	s.otherGateID = ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Review the firewall change", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "reviewer:dana", What: "read the change"}})
	ndCapture(t, c.mgr, "example-ops", "rate-limits", plans.StatusPresented)
	gone := ndSession(t, c.db, "cc/nd-gone", "example-ops", false)
	expired := now.Add(-20 * time.Minute)
	s.lapsedID = ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Move the exporter", Status: core.TaskInProgress,
		ClaimedBy: gone, LeaseExpiresAt: &expired})
	s.claimlessID = ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Tidy the routing table", Status: core.TaskInProgress})
	ndMishap(t, c.db, "example-ops", "shell-trap: a bare == died", now.Add(-time.Hour))
	_, err := store.CreateProposal(ctx, c.db, store.ProposalArchive, map[string]any{"key": "nd-k1"})
	require.NoError(t, err)
	s.liveID = ndSession(t, c.db, "cc/nd-live", "example-ops", true)
	lease := now.Add(time.Hour)
	s.heldStepID = ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Write the migration", PlanSlug: "storage",
		Status: core.TaskInProgress, ClaimedBy: s.liveID, LeaseExpiresAt: &lease, UpdatedAt: now})
	s.readyID = ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Run the dry run", PlanSlug: "storage"})
	for i := range 4 {
		ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "closed step", PlanSlug: "nearly", Status: core.TaskDone,
			CreatedAt: now.Add(-time.Duration(10+i) * time.Hour)})
	}
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "write the docs", PlanSlug: "nearly"})
	return s
}

// ndAllOn is every feature Home's queue reads.
var ndAllOn = config.Features{Screening: true, RepoLocks: true}

// Home lists every kind: what an agent or a plan waits on the owner for,
// the loose ends, the gates on someone else as one line, and the owner's
// upkeep, one line a group with the danger lines first. A line names its
// size, says who it is left to and opens the screen that answers it.
func TestNdHome_ListsWhatNeedsYou(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	// An update that rolled back, and no backup at all.
	c.updates.status = update.Status{Settings: update.Settings{Check: true, Auto: true},
		Paused: &update.Pause{At: time.Now().Add(-time.Hour), Reason: update.PauseBroken}}
	c.backups.status = backup.Status{}

	d := ndRead(t, c.mux)
	require.ElementsMatch(t, []string{needHeld, needLocks, needGates, needPlans}, ndKinds(ndLane(t, d, homeLaneWaiting)))
	require.ElementsMatch(t, []string{needLapsed, needUnclaimed}, ndKinds(ndLane(t, d, homeLaneLoose)))
	require.Equal(t, []string{needGatesOthers}, ndKinds(ndLane(t, d, homeLaneOthers)))
	require.Equal(t, []string{needMishaps, needUpdates, needBackups, needProposals}, ndKinds(ndLane(t, d, homeLaneTend)))
	require.Equal(t, 6, d.Count, "the gate on someone else, the mishap, the update, the backup and the proposal are not counted")

	gate := ndLine(t, d, needGates)
	require.Equal(t, "Sign the vendor renewal", gate.Title)
	require.True(t, gate.Blocking)
	require.Equal(t, "/console/tasks/"+s.gateID, ndPane(t, c.mux, gate).Screen)
	plan := ndPane(t, c.mux, ndLine(t, d, needPlans))
	require.Equal(t, "/console/plans/rate-limits?project=example-ops", plan.Screen)
	lapsed := ndPane(t, c.mux, ndLine(t, d, needLapsed))
	require.Equal(t, "Move the exporter", lapsed.Row.Title)
	require.Equal(t, "/console/tasks/"+s.lapsedID, lapsed.Screen)
	require.Contains(t, lapsed.Asked, "cc/nd-gone")

	for _, line := range []struct{ kind, sev, title, opens string }{
		{needGatesOthers, "info", "1 gate waits on reviewer:dana", "/console/tasks/" + s.otherGateID},
		{needMishaps, "danger", "1 mishap to review", mishapsPath},
		{needUpdates, "danger", "Automatic updates paused themselves", updatesSectionHref},
		{needBackups, "warn", "No backup yet", backupsSectionHref},
		{needProposals, "warn", "1 gardener proposal waiting", "/console/gardener"},
	} {
		row := ndLine(t, d, line.kind)
		require.Equal(t, line.title, row.Title)
		require.Equal(t, line.sev, row.Sev, line.kind)
		require.False(t, row.Blocking, "%s is never counted", line.kind)
		require.Equal(t, homeTendPrefix+line.kind, row.ID)
		pane := ndPane(t, c.mux, row)
		require.Equal(t, line.opens, pane.Screen, line.kind)
		require.Empty(t, pane.Decisions, "%s is answered on its screen", line.kind)
		page := sbPage(t, c.mux, row.Href)
		require.Contains(t, page, `<span class="badge">not counted</span>`, line.kind)
		require.Contains(t, page, `href="`+strings.ReplaceAll(line.opens, "&", "&amp;")+`"`, line.kind)
	}
	require.Contains(t, sbPage(t, c.mux, ndLine(t, d, needGatesOthers).Href), "Not waiting on you.")
	require.Contains(t, sbPage(t, c.mux, ndLine(t, d, needMishaps).Href), "No agent waits on this: tend it when there is time.")
}

// An item whose optional feature is off does not exist, and a queue with
// nothing in it says so.
func TestNdHome_FeatureOffItemsDoNotExist(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	ndFixture(t, c)
	kinds := ndKinds(ndRows(ndRead(t, c.mux)))
	for _, off := range []string{needHeld, needLocks} {
		require.NotContains(t, kinds, off, "its feature is off")
	}
	require.Contains(t, kinds, needGates)

	empty := ndNew(t, "advanced", ndAllOn)
	require.Empty(t, ndRows(ndRead(t, empty.mux)))
	require.Contains(t, getHTMLBody(t, empty.mux, homePath), "Nothing waits on you.")
}

// Several of a kind are a row each with its own decision: what can be done
// about one does not depend on how many wait beside it.
func TestNdHome_SeveralOfAKindKeepTheirOwnActions(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	now := time.Now().UTC()
	var gateIDs []string
	for i, title := range []string{"first gate", "second gate"} {
		gateIDs = append(gateIDs, ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: title, Kind: core.TaskKindGate,
			Gate: core.TaskGate{Who: "owner", What: "x"}, CreatedAt: now.Add(-time.Duration(10-i) * time.Hour)}))
	}
	// A step whose own gate waits on the owner counts; one that waits only
	// on a gate it depends on is counted through that gate.
	step := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "gated step", Gate: core.TaskGate{Who: "owner", What: "pick a night"}})
	gate := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "blocking gate", Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "hardware", What: "disks"}})
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "waits on the gate", DependsOn: []string{gate}})
	ndCapture(t, c.mgr, "example-ops", "one", plans.StatusPresented)
	ndCapture(t, c.mgr, "example-ops", "two", plans.StatusPresented)
	ndCapture(t, c.mgr, "example-ops", "draft-only", plans.StatusDraft)

	d := ndRead(t, c.mux)
	var want []string
	for _, id := range append(gateIDs, step) {
		want = append(want, needs.ItemID(needs.Gates, id))
	}
	var ids []string
	for i, row := range ndOf(d, needGates) {
		ids = append(ids, row.ID)
		id := append(gateIDs, step)[i]
		require.NotEmpty(t, hmFormTo(t, sbPage(t, c.mux, row.Href), "/console/tasks/"+id+"/gate/clear").Body, "%s is marked as handled in its own pane", row.Title)
	}
	require.Equal(t, want, ids, "the one that has waited longest first")
	require.Equal(t, "1 gate waits on hardware", ndLine(t, d, needGatesOthers).Title, "the step behind it is not counted again")
	require.Len(t, ndOf(d, needPlans), 2, "a draft is not awaiting approval")
	for _, row := range ndOf(d, needPlans) {
		pane := ndPane(t, c.mux, row)
		require.True(t, slices.ContainsFunc(pane.Decisions, func(x homeDecision) bool { return x.Name == needs.Approve && x.Post != "" }), row.Title)
	}
	require.Equal(t, 5, d.Count)
}

// A decision settles its item: it posts to the item's own route, the in-place
// client is told to follow to Home (no reload), and the item is gone from
// the page it lands on.
func TestNdDecisions_SettleTheirItem(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	task := func(id string) core.Task {
		got, err := store.TaskByID(context.Background(), c.db, id)
		require.NoError(t, err)
		return got
	}
	for _, tc := range []struct {
		kind, action, notice string
		settled              func() bool
	}{
		{needGates, "/console/tasks/" + s.gateID + "/gate/clear", "Marked as handled", func() bool { return task(s.gateID).Status == core.TaskDone }},
		{needLapsed, "/console/tasks/" + s.lapsedID + "/release", "Released the claim", func() bool { return task(s.lapsedID).Status == core.TaskOpen }},
		{needUnclaimed, "/console/tasks/" + s.claimlessID + "/release", "Released the claim", func() bool { return task(s.claimlessID).Status == core.TaskOpen }},
		{needPlans, "/console/plans/rate-limits/approve?project=example-ops", "Approved plan:rate-limits", func() bool { return true }},
		{needLocks, "/console/locks/" + s.lock.ID + "/approve", "Approved LOCK", func() bool {
			l, ok, err := store.RepoLockByID(context.Background(), c.db, s.lock.ID)
			require.NoError(t, err)
			require.True(t, ok)
			return l.State == core.RepoLockActive
		}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			row := ndLine(t, ndRead(t, c.mux), tc.kind)
			path, notice, errMsg := hmLanded(t, ndAct(t, c.mux, row, tc.action, nil))
			require.Empty(t, errMsg)
			require.True(t, path == homePath || strings.HasPrefix(path, homeItemsPath+"/"), "it lands on Home: %s", path)
			require.Contains(t, notice, tc.notice)
			require.True(t, tc.settled())
			require.NotContains(t, ndKinds(ndRows(ndRead(t, c.mux))), tc.kind, "the item is settled")
			for _, r := range hmRows(t, getHTMLBody(t, c.mux, path)) {
				require.NotEqual(t, row.ID, r.ID, "the page it lands on lists it no more")
			}
		})
	}
}

// The plan and lock decisions take an optional next on the task actions'
// terms: an accepted one returns there with a notice, a refused or absent
// one answers exactly as before, and a JSON caller's answer is unchanged.
func TestNdNext_PlanAndLockDecisions(t *testing.T) {
	plan := func(t *testing.T, form url.Values) *httptest.ResponseRecorder {
		c := ndNew(t, "advanced", ndAllOn)
		ndCapture(t, c.mgr, "example-ops", "rate-limits", plans.StatusPresented)
		return ndPost(c.mux, "/console/plans/rate-limits/approve", form, false)
	}
	rr := plan(t, url.Values{"next": {"/console/plans?q=rate#pg-needs"}})
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Equal(t, "/console/plans?q=rate&notice="+url.QueryEscape("Approved plan:rate-limits.")+"#pg-needs", rr.Header().Get("Location"))
	// Home's own address is a next like any other, not "none given".
	rr = plan(t, url.Values{"next": {homePath}})
	require.Equal(t, homePath+"?notice="+url.QueryEscape("Approved plan:rate-limits."), rr.Header().Get("Location"))
	// The project tab's Approve sends a project page with a query and an anchor.
	rr = plan(t, url.Values{"next": {"/console/projects/example-ops?tab=tasks#plan-rate-limits"}})
	require.Equal(t, "/console/projects/example-ops?tab=tasks&notice="+url.QueryEscape("Approved plan:rate-limits.")+"#plan-rate-limits",
		rr.Header().Get("Location"))
	for _, refused := range []url.Values{nil, {"next": {""}}, {"next": {"https://example.com/x"}}, {"next": {"//example.com"}}} {
		rr = plan(t, refused)
		require.Equal(t, http.StatusSeeOther, rr.Code)
		require.Equal(t, "/console/plans/rate-limits", rr.Header().Get("Location"), "next %v: the plan's page, as before", refused)
	}
	c := ndNew(t, "advanced", ndAllOn)
	ndCapture(t, c.mgr, "example-ops", "rate-limits", plans.StatusPresented)
	req := httptest.NewRequest(http.MethodPost, "/console/plans/rate-limits/approve", strings.NewReader("next=%2Fconsole%2F"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rr = do(c.mux, authedReq(req))
	require.Equal(t, http.StatusOK, rr.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	require.Equal(t, plans.StatusApproved, out["status"], "the JSON answer is unchanged")

	lock := func(t *testing.T, form url.Values) (*httptest.ResponseRecorder, core.RepoLock) {
		c := ndNew(t, "advanced", ndAllOn)
		l := lkSeedLock(t, c.db, "main", "/work/app", core.RepoLockRequested, "example-ops")
		return ndPost(c.mux, "/console/locks/"+l.ID+"/approve", form, false), l
	}
	rr, l := lock(t, url.Values{"next": {homePath}})
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Equal(t, homePath+"?notice="+url.QueryEscape("Approved LOCK "+l.Label()+": agents may hold it now."),
		rr.Header().Get("Location"))
	for _, refused := range []url.Values{nil, {"next": {"https://example.com/x"}}} {
		rr, l = lock(t, refused)
		require.Equal(t, "/console/locks?notice="+url.QueryEscape("Approved LOCK "+l.Label()+": agents may hold it now."),
			rr.Header().Get("Location"), "next %v: Locks, as before", refused)
	}
}

// Marking the mishaps reviewed stores a stamp; the item then counts only the
// reports after it, at their true count, and is gone at zero. A mark through
// an older report writes nothing; the stamp never moves back.
func TestNdMishaps_MarkReviewedClearsTheItem(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	now := time.Now().UTC()
	for i := range 8 {
		ndMishap(t, c.db, "example-ops", "other: report", now.Add(-time.Duration(10-i)*time.Minute))
	}
	require.Equal(t, "8 mishaps to review", ndLine(t, ndRead(t, c.mux), needMishaps).Title, "the true count, not the newest six")

	var page mishapsData
	getJSON(t, c.mux, "/console/mishaps?format=json", &page)
	require.NotNil(t, page.Review)
	require.Nil(t, page.Review.At)
	require.Equal(t, 8, page.Review.New)
	html := getHTMLBody(t, c.mux, "/console/mishaps")
	require.Contains(t, html, `<form method="post" action="/console/mishaps/reviewed">`)
	through := regexp.MustCompile(`name="through" value="([^"]+)"`).FindStringSubmatch(html)
	require.NotNil(t, through)

	rr := ndPost(c.mux, "/console/mishaps/reviewed", url.Values{"through": {through[1]}, "return": {"/console/mishaps?w=7d"}}, true)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	require.Equal(t, "/console/mishaps?notice="+url.QueryEscape("Marked 8 reports reviewed.")+"&w=7d", rr.Header().Get("X-Seam-Location"))
	require.Empty(t, ndOf(ndRead(t, c.mux), needMishaps), "nothing new since: no line")
	require.NotContains(t, getHTMLBody(t, c.mux, homePath), homeTendPrefix+needMishaps)
	evs, err := events.NewRecorder(c.db).ByKinds(context.Background(), []core.EventKind{store.EventMishapsReviewed}, "", "", 5)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	require.Equal(t, "console", evs[0].Payload["by"])
	require.EqualValues(t, 8, evs[0].Payload["reports"])
	require.Equal(t, "marked 8 mishap reports reviewed", eventSummary(evs[0]))
	// The stamp is the newest report's time (three minutes old here), not
	// the mark's, so the strip dates the report rather than claiming the
	// mark was made then.
	html = getHTMLBody(t, c.mux, "/console/mishaps")
	require.Contains(t, html, "Reviewed through the newest report, from ")
	require.Contains(t, html, "3m ago</time>: nothing new since.")
	require.NotContains(t, html, "Marked reviewed")

	// A new report brings the item back, counted since the stamp.
	newID := ndMishap(t, c.db, "example-ops", "live-state: wrote to the live table", time.Now().UTC())
	card := ndLine(t, ndRead(t, c.mux), needMishaps)
	require.Equal(t, "1 mishap to review", card.Title)
	require.Contains(t, card.Sub, "latest live-state ")
	require.Contains(t, card.Sub, "since you marked them reviewed")
	html = getHTMLBody(t, c.mux, "/console/mishaps?tab=reports")
	require.Contains(t, html, `<span class="ms-new">new</span>`, "the new report is marked")
	require.Equal(t, 1, strings.Count(html, `class="ms-new"`), "only the new one")
	require.Contains(t, html, "new report since the last one you marked reviewed, from ")
	_ = newID

	// A stale page's mark through an older report changes nothing.
	rr = ndPost(c.mux, "/console/mishaps/reviewed", url.Values{"through": {through[1]}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), url.QueryEscape("Already reviewed through that report."))
	require.Equal(t, "1 mishap to review", ndLine(t, ndRead(t, c.mux), needMishaps).Title)
	evs, err = events.NewRecorder(c.db).ByKinds(context.Background(), []core.EventKind{store.EventMishapsReviewed}, "", "", 5)
	require.NoError(t, err)
	require.Len(t, evs, 1, "a no-op records nothing")

	// A through the page could not have sent is refused, and a JSON caller
	// marking with no through marks everything up to now.
	rr = ndPost(c.mux, "/console/mishaps/reviewed", url.Values{"through": {"yesterday"}}, false)
	require.Equal(t, http.StatusBadRequest, rr.Code)
	req := httptest.NewRequest(http.MethodPost, "/console/mishaps/reviewed", nil)
	req.Header.Set("Accept", "application/json")
	rr = do(c.mux, authedReq(req))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct{ Reviewed, New int }
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	require.Equal(t, 1, out.Reviewed)
	require.Zero(t, out.New)
	require.Empty(t, ndOf(ndRead(t, c.mux), needMishaps))
}

// Marking the mishaps reviewed is the owner's acknowledgement: an agent's
// process and a paired device are refused, and nothing is stamped.
func TestNdMishaps_MarkReviewedIsTheOwnersHands(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	ndMishap(t, c.db, "example-ops", "other: report", time.Now().UTC().Add(-time.Minute))
	for _, caller := range uohCallers(t) {
		if caller.owner {
			continue
		}
		rr := uohPost(t, c.mux, caller, "/console/mishaps/reviewed", "")
		uohRequireRefused(t, rr, caller, caller.name)
		_, found, err := store.MishapsReviewedAt(context.Background(), c.db)
		require.NoError(t, err)
		require.False(t, found, caller.name)
	}
}

// ndHrefRe reads every link a page draws: href and data-href values.
var ndHrefRe = regexp.MustCompile(`(?:href|data-href)="([^"#?][^"]*|\?[^"]*)"`)

// At Basic, and at Standard, no link Home or the Knowledge sky draws leads to
// a screen the sidebar does not offer at that level, nor to a Settings section
// the menu hides: an open item, the health line, the vitals and the sky's
// scopes name such a screen without linking to it, and the since line offers
// only the counts its level shows.
func TestNdLinks_NoneLeadsAboveTheLevel(t *testing.T) {
	for _, lvl := range []level{levelBasic, levelStandard} {
		t.Run(lvl.String(), func(t *testing.T) {
			c := ndNew(t, lvl.String(), ndAllOn)
			s := ndFixture(t, c)
			writeMemory(t, c.mgr, core.KindGotcha, "example-ops", "nd-sky-star", "a star for the sky")
			ndMishap(t, c.db, "example-ops", "other: another", time.Now().UTC())
			c.backups.status = backup.Status{}
			paths := []string{homePath, skyPath, skyPath + "?chart=1"}
			for _, row := range ndRows(ndRead(t, c.mux)) {
				paths = append(paths, row.Href)
			}
			require.Greater(t, len(paths), 8)
			for _, path := range paths {
				page := getHTMLBody(t, c.mux, path)
				offered := sbBadges(t, page)
				_, locks := offered["/console/locks"]
				require.Equal(t, lvl >= levelStandard, locks, "a declaration that waits is on Home, and moves no row")
				links := ndHrefRe.FindAllStringSubmatch(ndMain(t, page), -1)
				require.NotEmpty(t, links)
				for _, m := range links {
					href := strings.ReplaceAll(m[1], "&amp;", "&")
					if strings.HasPrefix(href, "?") {
						continue // the window tabs: this page
					}
					u, err := url.Parse(href)
					require.NoError(t, err)
					if sc, ok := screenForPath(knownScreens(), u.Path); ok {
						_, inSidebar := offered[sc.Href]
						if strings.HasPrefix(href, "/console/locks/") && !inSidebar {
							// The page of a thing that waits is offered at every
							// level, and the link says which level has its screen.
							require.Contains(t, page, `<a href="`+href+`" data-no-panel>Open its page (Standard)</a>`)
							continue
						}
						require.True(t, inSidebar || sc.visibleAt(ndAllOn, lvl), "%s links %s, the %s screen the %s sidebar hides", path, href, sc.Label, lvl)
						if sc.ID == "settings" {
							sec, found := settingsSectionByID(u.Query().Get("s"))
							require.True(t, !found || lvl >= sec.Min, "%s links %s", path, href)
						}
					}
				}
			}
			// The items still say what waits and are decided here.
			gate := sbPage(t, c.mux, homeItemHref(needs.ItemID(needs.Gates, s.gateID)))
			require.Contains(t, gate, `action="/console/tasks/`+s.gateID+`/gate/clear"`, "the decision stays")
			if lvl == levelStandard {
				sky := getHTMLBody(t, c.mux, skyPath)
				require.Contains(t, sky, `<div class="ov2-vital">`, "Retrieval is Advanced: the vitals that open it are plain cards")
				require.Contains(t, sky, `<a class="ov2-vital" href="/console/sessions?w=24h&amp;retained=no"`)
			}
		})
	}
}

// Every read goes through the request's handle: a locked project's gate,
// claim, plan and mishap are absent from Home and its memories from the
// Knowledge sky, in HTML and JSON alike; its access request is named by its
// project only, as the Access page names it.
func TestNdLockedProjectIsAbsent(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	gate := ndTask(t, lc.db, core.Task{ProjectSlug: lockedSlug, Title: "sign " + lockedSecret, Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "sign " + lockedSecret}})
	expired := now.Add(-10 * time.Minute)
	lapsed := ndTask(t, lc.db, core.Task{ProjectSlug: lockedSlug, Title: "close " + lockedSecret, Status: core.TaskInProgress,
		ClaimedBy: lc.sessID, LeaseExpiresAt: &expired})
	ndCapture(t, lc.mgr, lockedSlug, "ledger-capture", plans.StatusPresented)
	ndMishap(t, lc.db, lockedSlug, "live-state: touched "+lockedSecret, now.Add(-time.Minute))
	openGate := ndTask(t, lc.db, core.Task{ProjectSlug: openSlug, Title: "open gate", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "approve"}})
	_, err := store.CreateAccessApproval(ctx, lc.db, store.AccessRequest{Project: lockedSlug, Kind: store.AccessKindRequest,
		Lease: time.Hour, TTL: 15 * time.Minute, PeerUID: 501, PeerPID: 4242, ProcessKey: "nd-proc"}, now)
	require.NoError(t, err)

	get := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		return rr.Body.String()
	}
	for _, path := range []string{homePath, homePath + "?format=json", homeItemsPath + "?format=json",
		skyPath, skyPath + "?format=json", skyPath + "?chart=1", skyPath + "?part=chart", "/console/mishaps", "/console/mishaps?format=json"} {
		body := get(path)
		for _, hidden := range []string{lockedSecret, gate, lapsed, lc.sessID, "cc/ledger", "ledger-capture"} {
			require.NotContains(t, body, hidden, "%s names %q", path, hidden)
		}
	}
	var d homeData
	require.NoError(t, json.Unmarshal([]byte(get(homePath+"?format=json")), &d))
	require.Equal(t, needs.ItemID(needs.Gates, openGate), ndLine(t, d, needGates).ID, "the open project's gate alone")
	for _, absent := range []string{needMishaps, needPlans, needLapsed} {
		require.Empty(t, ndOf(d, absent), "the only one is the locked project's")
	}
	require.Equal(t, "Access to "+lockedSlug, ndLine(t, d, needAccess).Title)
	require.Equal(t, 2, d.Count)
}

// Home says the backup once. While none was made, or the newest is older
// than a week, the upkeep line under For when there is time says it and
// leads to Settings > Backups, and the health line does not say it again.
// While backups are in trouble the health line says so, and the upkeep line
// does not. While they are current neither says anything. The queue's
// Housekeeping lane keeps its line throughout.
func TestNdHealth_SaysTheBackupOnce(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	health := regexp.MustCompile(`<a class="ov-health-fact" data-tone="warn" href="/console/settings\?s=backups"[^>]*>.*?<span>([^<]*)</span>`)
	upkeep := regexp.MustCompile(`<a class="home-tend-line" id="[^"]+" href="/console/settings\?s=backups"[^>]*>.*?<span>([^<]*)</span>`)
	said := func() (line, fact string) {
		body := getHTMLBody(t, c.mux, "/console/")
		if m := upkeep.FindStringSubmatch(body); m != nil {
			line = m[1]
		}
		if m := health.FindStringSubmatch(body); m != nil {
			fact = m[1]
		}
		return line, fact
	}
	line, fact := said()
	require.Empty(t, line+fact, "a backup an hour old is current")

	// While the getting-started path stands in for the page no upkeep line is
	// drawn, so the health line is the one place left to say it.
	c.backups.status = backup.Status{}
	line, fact = said()
	require.Empty(t, line)
	require.Equal(t, "no backup yet", fact)

	require.NoError(t, store.MarkConsoleWelcomed(context.Background(), c.db))
	line, fact = said()
	require.Equal(t, "No backup yet", line)
	require.Empty(t, fact, "said once")

	c.backups.status = backup.Status{LastBackup: &backup.Record{At: time.Now().Add(-9 * 24 * time.Hour)}}
	line, fact = said()
	require.Equal(t, "The newest backup is 9 days old", line)
	require.Empty(t, fact, "said once")
	card := ndLine(t, ndRead(t, c.mux), needBackups)
	require.Equal(t, "The newest backup is 9 days old", card.Title)

	c.backups.status = backup.Status{Settings: backup.Settings{Auto: true, Every: time.Hour}, Failures: 2,
		FailingSince: time.Now().Add(-3 * time.Hour), LastBackup: &backup.Record{At: time.Now().Add(-4 * time.Hour)}}
	line, fact = said()
	require.Equal(t, "backups are failing", fact, "trouble is the health line's to say")
	require.Empty(t, line, "and is not upkeep for when there is time")
	card = ndLine(t, ndRead(t, c.mux), needBackups)
	require.Equal(t, "Automatic backups are failing", card.Title)
	require.Equal(t, "danger", card.Sev)

	// The rule itself: with no upkeep line drawn the health line keeps its fact.
	due := []healthFact{{Text: "no backup yet", Part: "backups"}, {Text: "version 1"}}
	rows, facts := homeSaidOnce(nil, due)
	require.Empty(t, rows)
	require.Equal(t, due, facts)
	rows, facts = homeSaidOnce([]homeRow{{Kind: needBackups}, {Kind: needMishaps}}, due)
	require.Len(t, rows, 2)
	require.Equal(t, []healthFact{{Text: "version 1"}}, facts)
	rows, facts = homeSaidOnce([]homeRow{{Kind: needBackups}, {Kind: needMishaps}},
		[]healthFact{{Text: "backups stopped", Part: "backups", Trouble: true}, {Text: "newest backup 9d old", Part: "backups"}})
	require.Equal(t, []homeRow{{Kind: needMishaps}}, rows)
	require.Equal(t, []healthFact{{Text: "backups stopped", Part: "backups", Trouble: true}}, facts)
}

// ownerNext keeps a next on the console, carries the flash, drops a stale
// one and keeps the fragment last; Home's own address is one; anything else
// is the fallback, unchanged.
func TestNdOwnerNext(t *testing.T) {
	require.Equal(t, "/console/plans?w=7d&notice=Done.#pg-needs", ownerNext("/console/plans?w=7d&notice=old#pg-needs", "/x", "notice", "Done."))
	require.Equal(t, "/console/mishaps?error=No.", ownerNext(" /console/mishaps ", "/x", "error", "No."))
	require.Equal(t, "/console/?notice=b", ownerNext(homePath, "/fallback?notice=a", "notice", "b"))
	for _, raw := range []string{"", "   ", "/console", "https://example.com/", "//example.com/a", "/elsewhere", "/console//example.com"} {
		require.Equal(t, "/fallback?notice=a", ownerNext(raw, "/fallback?notice=a", "notice", "b"), raw)
	}
}

// The others line's title names at most three holders, most gates first,
// counts a name spelled two ways once, and counts the rest: a deployment with
// gates on fourteen holders once listed all of them.
func TestGateHolders_NamesAFewAndCountsTheRest(t *testing.T) {
	gate := func(who string) core.Task { return core.Task{Gate: core.TaskGate{Who: who}} }
	require.Equal(t, "dana", gateHolders([]core.Task{gate("dana")}))
	require.Equal(t, "people", gateHolders([]core.Task{gate("")}), "a gate with no holder waits on people")
	require.Equal(t, "dana and lee", gateHolders([]core.Task{gate("dana"), gate("lee"), gate("Dana")}),
		"a name spelled two ways is one holder, under its first spelling")
	require.Equal(t, "lee, dana and kim", gateHolders([]core.Task{gate("dana"), gate("lee"), gate("kim"), gate("lee")}),
		"the holder with the most gates comes first; ties keep their order")
	require.Equal(t, "lee, dana and 3 others", gateHolders([]core.Task{
		gate("dana"), gate("lee"), gate("kim"), gate("lee"), gate("ash"), gate("bo"),
	}))
}

// Up next sends what it has no room for to the Tasks list that holds every
// ready task.
func TestNdReadyMore_SendsTheRestToTasks(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	for i := range 14 {
		ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: fmt.Sprintf("Ready chore %02d", i)})
	}
	var now nowData
	getJSON(t, c.mux, "/console/now?format=json", &now)
	require.Equal(t, 14, now.ReadyTotal)
	require.Len(t, now.UpNext, 12)

	href := `/console/tasks?ready=all&amp;steps=1`
	nowBody := getHTMLBody(t, c.mux, "/console/now")
	require.Contains(t, nowBody, `+2 more ready &middot; <a href="`+href+`">every ready task on Tasks</a>`)
	scoped := getHTMLBody(t, c.mux, "/console/now?scope=example-ops")
	require.Contains(t, scoped, `<a href="/console/tasks?project=example-ops&amp;ready=all&amp;steps=1">`, "a scoped Now keeps its project")
}
