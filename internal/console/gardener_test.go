package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/llm"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// newConsoleWithGardener wires a real gardener (no embedder) so apply/dismiss
// round-trip through the proposal store and files.
func newConsoleWithGardener(t *testing.T) (context.Context, *sql.DB, *files.Manager, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dataDir := filepath.Join(dir, "data")
	mgr, err := files.NewManager(dataDir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	rec := events.NewRecorder(db)
	garden := gardener.New(db, mgr, nil, rec, gardener.FromConfig(config.Gardener{}), slog.Default())

	svc, err := New(Config{DB: db, Files: mgr, Gardener: garden, Events: rec, DataDir: dataDir, APIKey: testKey, Level: "advanced"})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return context.Background(), db, mgr, mux
}

func post(mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	return do(mux, req)
}

func TestProposalPresentation_CoversCanonicalKinds(t *testing.T) {
	for _, kind := range store.ProposalKinds {
		t.Run(kind, func(t *testing.T) {
			label, eyebrow, iconName, tone := proposalPresentation(kind)
			require.NotEqual(t, "Review a knowledge change", label, "a canonical kind must not fall through to generic review copy")
			require.NotEmpty(t, eyebrow)
			require.NotEmpty(t, iconName)
			require.NotEmpty(t, tone)
		})
	}
}

func TestGardenerPage_PolishContracts(t *testing.T) {
	source, err := templateFS.ReadFile("templates/gardener.html")
	require.NoError(t, err)
	require.Contains(t, string(source), `{{hintFor "who may apply a proposal" .Contract.Copy}}`,
		"the contract's sentence is one hover away, on the head's own line")

	_, mux := newConsole(t)
	css := getPeek(t, mux, "/console/static/console.css").Body.String()
	require.NotContains(t, css, "--lib-accent", "no page has an accent of its own")
	require.Contains(t, css, ".gardener-row.selected .gr-icon { color: var(--brand); background: var(--brand-soft); }",
		"the chosen proposal wears the accent every page's choice wears")
	require.Contains(t, css, "grid-template-columns: minmax(0, min(100%, var(--content-max)));",
		"the centered content track must shrink inside the usable viewport")
	require.Contains(t, css, ".mv2-sort .seg { max-width: 100%; overflow-x: auto; }",
		"the compact bar's filters must not force the page wider than the viewport")
}

func TestGardenerPage_CardsDismissApply(t *testing.T) {
	ctx, db, _, mux := newConsoleWithGardener(t)

	archiveP, err := store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{
		"key": "archive:MISSING", "id": "MISSINGMEM", "name": "old-note",
		"project": "seamless", "kind": "reference", "description": "went stale", "reason": "no activity in 90d",
	})
	require.NoError(t, err)
	mergeP, err := store.CreateProposal(ctx, db, store.ProposalMerge, map[string]any{
		"key": "merge:a|b", "score": 0.91,
		"keep": map[string]any{"id": "K", "name": "keep-me", "project": "seamless", "kind": "gotcha", "description": "newer"},
		"drop": map[string]any{"id": "D", "name": "drop-me", "project": "seamless", "kind": "gotcha", "description": "older"},
	})
	require.NoError(t, err)
	digestP, err := store.CreateProposal(ctx, db, store.ProposalDigest, map[string]any{
		"key": "digest:seamless:2026-07", "project": "seamless", "month": "2026-07",
		"session_count": 4.0, "title": "seamless digest 2026-07", "body": "## Findings\n- did the thing",
	})
	require.NoError(t, err)
	wantedP, err := store.CreateProposal(ctx, db, store.ProposalMemoryWanted, map[string]any{
		"key": "memory_wanted:seamless:boot-chroma-race", "project": "seamless",
		"signature":  "boot-chroma-race",
		"queries":    []string{"chroma boot race", "race during chroma boot"},
		"miss_count": 3.0, "session_count": 2.0,
		"suggested_title": "chroma boot race",
		"reason":          "knowledge gap: recall found nothing 3x across 2 sessions in 14d",
	})
	require.NoError(t, err)
	toolErrP, err := store.CreateProposal(ctx, db, store.ProposalToolError, map[string]any{
		"key": "tool_error:seamless:abcd1234abcd1234", "project": "seamless",
		"surface": "tool", "name": "tasks_add", "signature": "unknown parameter <v>",
		"examples":    []string{`tasks_add: unknown parameter "titel"`},
		"error_count": 3.0, "session_count": 2.0,
		"suggested_title": "tasks_add: unknown parameter <v>",
		"reason":          "recurring tool error: tasks_add returned this error 3x across 2 sessions in 14d",
	})
	require.NoError(t, err)

	// Cards render, one per kind.
	var data gardenerData
	getJSON(t, mux, "/console/gardener?format=json", &data)
	require.Len(t, data.Cards, 5)
	require.Equal(t, 5, data.PendingCount)
	require.Zero(t, data.RequestedCount)
	require.Equal(t, 5, data.BackgroundCount)
	byKind := map[string]proposalCard{}
	for _, c := range data.Cards {
		byKind[c.Kind] = c
	}
	require.Equal(t, "keep-me", byKind["merge"].Keep.Name)
	require.InDelta(t, 0.91, byKind["merge"].Score, 0.001)
	require.Equal(t, 91, byKind["merge"].ScorePercent)
	require.Equal(t, "Merge duplicate memories", byKind["merge"].Label)
	require.Equal(t, "git-merge", byKind["merge"].Icon)
	require.Equal(t, 4, byKind["digest"].SessionCount)
	require.Equal(t, "old-note", byKind["archive"].Archive.Name)
	require.Equal(t, "Write a missing memory", byKind["memory_wanted"].Label)
	require.Equal(t, "search", byKind["memory_wanted"].Icon)
	require.Equal(t, []string{"chroma boot race", "race during chroma boot"}, byKind["memory_wanted"].MemoryWanted.Queries)
	require.Equal(t, 3, byKind["memory_wanted"].MemoryWanted.MissCount)
	require.Equal(t, 2, byKind["memory_wanted"].MemoryWanted.SessionCount)
	require.Equal(t, "chroma boot race", byKind["memory_wanted"].MemoryWanted.SuggestedTitle)
	require.Equal(t, "Fix a recurring error", byKind["tool_error"].Label)
	require.Equal(t, "triangle-alert", byKind["tool_error"].Icon)
	require.Equal(t, "danger", byKind["tool_error"].Tone)
	require.Equal(t, "tool", byKind["tool_error"].ToolError.Surface)
	require.Equal(t, "tasks_add", byKind["tool_error"].ToolError.Key)
	require.Equal(t, "unknown parameter <v>", byKind["tool_error"].ToolError.Signature)
	require.Equal(t, []string{`tasks_add: unknown parameter "titel"`}, byKind["tool_error"].ToolError.Examples)
	require.Equal(t, 3, byKind["tool_error"].ToolError.ErrorCount)
	require.Equal(t, 2, byKind["tool_error"].ToolError.SessionCount)
	require.Equal(t, "tasks_add: unknown parameter <v>", byKind["tool_error"].ToolError.SuggestedTitle)

	// The HTML is a two-stage trust surface: the contract is explicit under
	// the head, and the selected proposal exposes its effects before the
	// Apply gate. No ask box sits under the head, and no line about one.
	req := httptest.NewRequest(http.MethodGet, "/console/gardener", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	body := do(mux, req).Body.String()
	require.Contains(t, body, "A proposal changes nothing until it is applied.")
	require.Contains(t, body, "Settings &rsaquo; Gardener</a>")
	require.NotContains(t, body, "gardener-ask")
	require.NotContains(t, body, "chat model")
	require.Contains(t, body, `id="gardener-review-title"`)
	require.Contains(t, body, "Dismiss suggestion")
	require.Contains(t, body, "Apply change")
	require.Contains(t, body, `data-base="/console/gardener"`, "the queue uses the shared library reader")
	require.Contains(t, body, `id="ri-`+archiveP.ID+`"`, "every pending proposal has a rail row")

	// Dismiss the merge -> gone from pending.
	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+mergeP.ID+"/dismiss").Code)
	p, ok, err := store.ProposalByID(ctx, db, mergeP.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, store.ProposalDismissed, p.Status)

	// Apply the digest -> a note is written and the proposal is applied.
	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+digestP.ID+"/apply").Code)
	p, _, err = store.ProposalByID(ctx, db, digestP.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, p.Status)

	// Apply the memory-wanted -> an open task appears and the proposal is applied.
	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+wantedP.ID+"/apply").Code)
	p, _, err = store.ProposalByID(ctx, db, wantedP.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, p.Status)
	tasks, err := store.ListTasks(ctx, db, "seamless", core.TaskOpen)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, "Write a memory: chroma boot race", tasks[0].Title)
	require.Equal(t, "gardener", tasks[0].CreatedBy)

	// Apply the tool-error -> a fix task appears and the proposal is applied.
	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+toolErrP.ID+"/apply").Code)
	p, _, err = store.ProposalByID(ctx, db, toolErrP.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, p.Status)
	tasks, err = store.ListTasks(ctx, db, "seamless", core.TaskOpen)
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	titles := []string{tasks[0].Title, tasks[1].Title}
	require.Contains(t, titles, "Fix recurring error: tasks_add: unknown parameter <v>")

	// Apply the archive whose memory is missing -> flash error, proposal stays
	// pending and stays selected (the owner still has to deal with it).
	rr := post(mux, "/console/gardener/"+archiveP.ID+"/apply")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener/"+archiveP.ID+"?error="),
		"a failed apply keeps the proposal selected, got %q", rr.Header().Get("Location"))
	p, _, err = store.ProposalByID(ctx, db, archiveP.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, p.Status)
}

// TestGardenerPage_RekindCardAndApply round-trips a rekind proposal: the card
// projects the from/to kinds, and applying it reclassifies the memory in place.
func TestGardenerPage_RekindCardAndApply(t *testing.T) {
	ctx, db, mgr, mux := newConsoleWithGardener(t)

	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	_, err = mgr.WriteMemory(ctx, core.Memory{
		ID: id, Kind: core.KindConstraint, Name: "wordmark-rule", Description: "branding fact",
		Project: "seamless", Body: "body", Created: now, Updated: now, ValidFrom: now,
	})
	require.NoError(t, err)

	p, err := store.CreateProposal(ctx, db, store.ProposalRekind, map[string]any{
		"key": "rekind:" + id + ":convention", "id": id, "name": "wordmark-rule",
		"project": "seamless", "from": "constraint", "to": "convention",
		"rationale": "project-local branding, not a systemic rule",
	})
	require.NoError(t, err)

	var data gardenerData
	getJSON(t, mux, "/console/gardener?format=json", &data)
	require.Len(t, data.Cards, 1)
	card := data.Cards[0]
	require.Equal(t, "Reclassify a memory", card.Label)
	require.Equal(t, "arrow-up-down", card.Icon)
	require.NotNil(t, card.Rekind)
	require.Equal(t, "wordmark-rule", card.Rekind.Name)
	require.Equal(t, "constraint", card.Rekind.From)
	require.Equal(t, "convention", card.Rekind.To)

	req := httptest.NewRequest(http.MethodGet, "/console/gardener", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	body := do(mux, req).Body.String()
	require.Contains(t, body, "From kind")
	require.Contains(t, body, "To kind")
	require.Contains(t, body, "only its kind classification changes")

	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+p.ID+"/apply").Code)
	got, _, err := store.ProposalByID(ctx, db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, got.Status)
	mem, found, err := store.MemoryByName(ctx, db, "seamless", "wordmark-rule")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, core.KindConvention, mem.Kind, "apply reclassified the memory in place")
}

func postForm(mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return do(mux, req)
}

// newConsoleForSplit wires a console, seeds two active memories in project
// "example-app" (ios-thing, shared-thing) and files the split an agent files
// through gardener_propose: the setup, and one move per memory. So the plan
// group has a batch to draw and to decide.
func newConsoleForSplit(t *testing.T) (context.Context, *sql.DB, *http.ServeMux) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dataDir := filepath.Join(dir, "data")
	mgr, err := files.NewManager(dataDir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })

	now := time.Now().UTC()
	ios := writeProjectMem(t, mgr, "ios-thing", "example-app", now)
	shared := writeProjectMem(t, mgr, "shared-thing", "example-app", now.Add(-time.Hour))
	_, err = store.EnsureProject(ctx, db, "example-app", "Example App")
	require.NoError(t, err)

	rec := events.NewRecorder(db)
	garden := gardener.New(db, mgr, nil, rec, gardener.FromConfig(config.Gardener{}), slog.Default())
	filed, err := garden.ProposeOps(ctx, gardener.OpsInput{Request: "split into ios and android", Ops: []gardener.Op{{
		Op: store.ProposalSplit, Source: "example-app",
		Children: []gardener.OpProject{{Slug: "example-ios", Label: "Example iOS"}, {Slug: "example-android", Label: "Example Android"}},
		Shared:   gardener.OpProject{Slug: "example-mobile-apps", Label: "Example Mobile"},
		Assignments: []gardener.OpMove{
			{Memory: ios, To: "example-ios"}, {Memory: shared, To: "example-mobile-apps"},
		},
	}}})
	require.NoError(t, err)
	require.Equal(t, 3, filed.Total)
	svc, err := New(Config{DB: db, Files: mgr, Gardener: garden, Events: rec, DataDir: dataDir, APIKey: testKey, Level: "advanced"})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return ctx, db, mux
}

func writeProjectMem(t *testing.T, mgr *files.Manager, name, project string, updated time.Time) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	_, err = mgr.WriteMemory(context.Background(), core.Memory{
		ID: id, Kind: core.KindGotcha, Name: name, Description: name + " description",
		Project: project, Body: "body", Created: updated, Updated: updated, ValidFrom: updated,
	})
	require.NoError(t, err)
	return id
}

func TestGardenerSplit_DrawsAPlanGroup(t *testing.T) {
	ctx, db, mux := newConsoleForSplit(t)

	splits, err := store.PendingProposals(ctx, db, store.ProposalSplit)
	require.NoError(t, err)
	require.Len(t, splits, 1)
	reps, err := store.PendingProposals(ctx, db, store.ProposalReproject)
	require.NoError(t, err)
	require.Len(t, reps, 2)

	// The page groups the batch under the plan, setup card first, with retarget targets.
	var data gardenerData
	getJSON(t, mux, "/console/gardener?format=json", &data)
	require.Len(t, data.Groups, 1)
	require.Equal(t, "split-example-app", data.Groups[0].Slug)
	require.Len(t, data.Groups[0].Cards, 3)
	require.Equal(t, "split", data.Groups[0].Cards[0].Kind, "the setup card sorts first")
	require.Equal(t, 2, data.Groups[0].MoveCount)
	require.Equal(t, "split into ios and android", data.Groups[0].Request)
	require.NotEmpty(t, data.Groups[0].Targets, "reproject cards have retarget options")
	require.Empty(t, data.Cards, "plan proposals do not pollute the loose grid")

	req := httptest.NewRequest(http.MethodGet, "/console/gardener", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	body := do(mux, req).Body.String()
	require.Contains(t, body, "Split plan:")
	require.Contains(t, body, "Setup is applied first")
	require.Contains(t, body, "Apply whole plan")

	// The retarget correction rides with the reproject in the reader, so open
	// one rather than expecting it on the setup card the queue selects first.
	rep := httptest.NewRequest(http.MethodGet, "/console/gardener/"+reps[0].ID, nil)
	rep.Header.Set("Authorization", "Bearer "+testKey)
	require.Contains(t, do(mux, rep).Body.String(), `class="gardener-retarget"`)
}

func TestGardenerRetarget_ChangesTarget(t *testing.T) {
	ctx, db, mux := newConsoleForSplit(t)

	reps, err := store.PendingProposals(ctx, db, store.ProposalReproject)
	require.NoError(t, err)
	require.NotEmpty(t, reps)
	id := reps[0].ID

	rr := postForm(mux, "/console/gardener/"+id+"/retarget", "to=example-android")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener?notice="))

	p, _, err := store.ProposalByID(ctx, db, id)
	require.NoError(t, err)
	require.Equal(t, "example-android", p.Payload["to"], "retarget rewrote the destination project")
	require.Equal(t, gardener.ReprojectKey(payloadStr(p.Payload, "id"), "example-android"), p.Payload["key"], "its key names the new destination")
}

func TestGardenerApplyPlan_AppliesSetupThenMoves(t *testing.T) {
	ctx, db, mux := newConsoleForSplit(t)

	rr := postForm(mux, "/console/gardener/plan/split-example-app/apply", "")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener?notice="),
		"applying the whole plan succeeds, got %q", rr.Header().Get("Location"))

	// The child + shared projects exist and the memories moved out of the source.
	for _, slug := range []string{"example-ios", "example-mobile-apps"} {
		_, found, err := store.ProjectBySlug(ctx, db, slug)
		require.NoError(t, err)
		require.True(t, found, slug+" created by the setup proposal")
	}
	_, found, err := store.MemoryByName(ctx, db, "example-ios", "ios-thing")
	require.NoError(t, err)
	require.True(t, found, "ios-thing moved to example-ios")
	_, found, err = store.MemoryByName(ctx, db, "example-app", "ios-thing")
	require.NoError(t, err)
	require.False(t, found, "ios-thing left the source project")

	// Everything in the plan is resolved -> the page is tidy.
	pending, err := store.PendingProposals(ctx, db, "")
	require.NoError(t, err)
	require.Empty(t, pending)
}

// A setup that cannot be applied stops the batch: its moves would land in
// projects nothing created, so they wait in the queue with it.
func TestGardenerApplyPlan_AFailedSetupMovesNothing(t *testing.T) {
	ctx, db, mux := newConsoleForSplit(t)
	_, err := store.EnsureProject(ctx, db, "example-ios", "Example iOS")
	require.NoError(t, err)
	require.NoError(t, store.RetireProject(ctx, db, "example-ios", time.Now().UTC()))

	rr := postForm(mux, "/console/gardener/plan/split-example-app/apply", "")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "nothing+was+moved")

	pending, err := store.PendingProposals(ctx, db, "")
	require.NoError(t, err)
	require.Len(t, pending, 3, "the setup and both moves still wait")
	_, found, err := store.MemoryByName(ctx, db, "example-app", "ios-thing")
	require.NoError(t, err)
	require.True(t, found, "the memory stays where it was")
	_, found, err = store.ProjectBySlug(ctx, db, "example-android")
	require.NoError(t, err)
	require.False(t, found, "a refused setup makes no project")
}

// gdBlockingEmbedder holds a pass open until released: the dedup pass, the
// first, asks which model's vectors to compare. entered says the pass reached
// it. The bound is for a test that fails before it releases.
type gdBlockingEmbedder struct {
	entered chan struct{}
	release chan struct{}
}

func (e *gdBlockingEmbedder) Model() string {
	select {
	case e.entered <- struct{}{}:
	default:
	}
	select {
	case <-e.release:
	case <-time.After(30 * time.Second):
	}
	return "gd-blocking-embedder"
}

func (e *gdBlockingEmbedder) Embed(context.Context, string) ([]float32, error) {
	return nil, errors.New("gdBlockingEmbedder embeds nothing")
}

// gdConsole wires a console over a gardener built with cfg and embedder; start
// runs the gardener's schedule (its first tick is 20 seconds out, past any
// test here) for the test's life.
func gdConsole(t *testing.T, cfg gardener.Config, embedder llm.Embedder, start bool) (context.Context, *sql.DB, *gardener.Service, *http.ServeMux) {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dataDir := filepath.Join(dir, "data")
	mgr, err := files.NewManager(dataDir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	rec := events.NewRecorder(db)
	garden := gardener.New(db, mgr, embedder, rec, cfg, slog.Default())
	if start {
		runCtx, cancel := context.WithCancel(context.Background())
		garden.Start(runCtx)
		t.Cleanup(func() { cancel(); garden.Wait() })
	}
	svc, err := New(Config{DB: db, Files: mgr, Gardener: garden, Events: rec, DataDir: dataDir, APIKey: testKey, Level: "advanced",
		GardenerCfg: config.Gardener{Enabled: cfg.Propose, IntervalMinutes: 60}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return context.Background(), db, garden, mux
}

// gdFlash is the message a redirect carries (?notice= or ?error=).
func gdFlash(t *testing.T, rr *httptest.ResponseRecorder) (param, msg string) {
	t.Helper()
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	if m := u.Query().Get("error"); m != "" {
		return "error", m
	}
	return "notice", u.Query().Get("notice")
}

// The status line says what the background passes do, as plain words, and
// the empty queue claims a tidy garden only once a pass ran every check.
func TestGdStatusView_Words(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	ago12 := time.Now().Add(-12 * time.Minute)
	skips := []gardener.SkippedPass{{Pass: "dedup", Reason: "no embeddings"}}
	texts := func(v *gardenerStatusView) []string {
		var out []string
		for _, p := range v.Line {
			out = append(out, p.Text)
		}
		return out
	}

	off := statusView(gardener.Status{Proposing: false, Interval: time.Hour, Scheduled: true, Housekept: ago12}, now)
	require.Equal(t, []string{"Suggestions are off", "upkeep ran 12m ago"}, texts(off))
	require.Contains(t, off.Note, "Upkeep still runs every 60 minutes: idle sessions are reaped")
	require.False(t, off.CanRun, "no pass is offered while suggestions are off")
	require.False(t, off.Tidy)

	first := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Scheduled: true,
		Next: now.Add(20 * time.Second), Skips: skips}, now)
	require.Equal(t, []string{"No pass yet since the daemon started", "first pass within a minute",
		"dedup skipped: no embeddings"}, texts(first))
	require.True(t, first.CanRun)
	require.False(t, first.Tidy)
	require.Contains(t, first.Empty, "no background pass has run")

	last := &gardener.Run{Trigger: gardener.TriggerSchedule, Finished: ago12, Result: gardener.PassResult{Skipped: skips}}
	ran := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Scheduled: true,
		Next: now.Add(48 * time.Minute), Last: last, Skips: skips}, now)
	require.Equal(t, []string{"Last pass 12m ago", "next in 48m",
		"dedup skipped: no embeddings"}, texts(ran))
	require.False(t, ran.Tidy, "a skipped check is no finding")
	require.Equal(t, "Nothing to review, though some checks did not run: dedup.", ran.Empty)

	failed := *last
	failed.Result = gardener.PassResult{Failed: []string{"staleness"}}
	f := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Last: &failed}, now)
	require.Equal(t, []string{"Last pass 12m ago", "staleness failed"}, texts(f))
	require.Equal(t, "warn", f.Line[1].Tone)
	require.Contains(t, f.Empty, "staleness failed")

	tidy := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Last: &gardener.Run{Finished: ago12}}, now)
	require.True(t, tidy.Tidy)
	require.Equal(t, "Nothing to review: the garden is tidy.", tidy.Empty)

	running := statusView(gardener.Status{Proposing: true, Interval: time.Hour,
		Running: &gardener.Run{Started: ago12}, Last: &gardener.Run{Finished: ago12}}, now)
	require.Equal(t, "A pass is running", running.Line[0].Text)
	require.False(t, running.CanRun, "one pass at a time")
}

// The Gardener page says what off means, and offers no pass while it is off;
// on, it says which check a pass will skip, once, and offers one.
func TestGdGardenerPage_StatusLine(t *testing.T) {
	_, _, _, offMux := gdConsole(t, gardener.Config{}, nil, false)
	off := getPeek(t, offMux, "/console/gardener").Body.String()
	require.Contains(t, off, `id="gardener-status"`)
	require.Contains(t, off, "Suggestions are off")
	require.Contains(t, off, "gardener.enabled is false in the config")
	require.Contains(t, off, "Upkeep still runs every 60 minutes")
	require.NotContains(t, off, `action="/console/gardener/run"`)
	require.Contains(t, off, "Nothing to review. Background suggestions are off.")

	_, _, _, onMux := gdConsole(t, gardener.Config{Propose: true, StalePlanDays: 14, StaleStageDays: 14}, nil, true)
	on := getPeek(t, onMux, "/console/gardener").Body.String()
	require.Contains(t, on, `<span id="lg-unchecked">Not checked: duplicates (no embeddings).</span>`)
	require.NotContains(t, on, "dedup skipped", "the ledger under the head says it: the head does not say it again")
	require.Contains(t, on, `action="/console/gardener/run"`)
	require.Contains(t, on, "Run a pass now")
	require.NotContains(t, on, "The garden is tidy.", "no pass has run yet")

	// The sentence the owner reads is true whoever applies (gardenerContract
	// says the rest from the switches).
	require.Contains(t, on, "A proposal changes nothing until it is applied.")
	require.NotContains(t, on, "only you can")

	var model struct {
		Status struct {
			Proposing bool `json:"proposing"`
			CanRun    bool `json:"canRun"`
			Tidy      bool `json:"tidy"`
		} `json:"status"`
	}
	require.NoError(t, json.Unmarshal(getPeek(t, onMux, "/console/gardener?format=json").Body.Bytes(), &model))
	require.True(t, model.Status.Proposing)
	require.True(t, model.Status.CanRun)
	require.False(t, model.Status.Tidy)
}

// Run a pass now starts the passes in the background and refuses a second
// one while the first runs; the page shows the pass running, then when it
// ran; the owner's run is recorded as a console write; and with suggestions
// off it is refused with why.
func TestGdRunNow_RunsAndRefusesAnOverlap(t *testing.T) {
	held := &gdBlockingEmbedder{entered: make(chan struct{}, 1), release: make(chan struct{})}
	ctx, db, garden, mux := gdConsole(t, gardener.Config{Propose: true}, held, true)

	param, msg := gdFlash(t, post(mux, "/console/gardener/run"))
	require.Equal(t, "notice", param)
	require.Equal(t, "A pass has started. Its proposals appear here when it finishes.", msg)
	select {
	case <-held.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass never started")
	}
	page := getPeek(t, mux, "/console/gardener").Body.String()
	require.Contains(t, page, "A pass is running")
	require.NotContains(t, page, `action="/console/gardener/run"`, "not offered while one runs")

	param, msg = gdFlash(t, post(mux, "/console/gardener/run"))
	require.Equal(t, "error", param, "the overlap is refused")
	require.Equal(t, "A pass is already running. Its proposals appear here when it finishes.", msg)

	close(held.release)
	require.Eventually(t, func() bool { return garden.Status().Last != nil }, 10*time.Second, 10*time.Millisecond)
	page = getPeek(t, mux, "/console/gardener").Body.String()
	require.Contains(t, page, "Last pass just now")
	last := garden.Status().Last
	require.True(t, last.OK(), "every check ran: %v %s", last.Result.Failed, last.Err)
	require.Equal(t, gardener.TriggerOwner, last.Trigger)
	var by string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT json_extract(payload, '$.by') FROM events
		WHERE kind = 'gardener.action' AND json_extract(payload, '$.action') = 'run_now'`).Scan(&by))
	require.Equal(t, "console", by)

	param, _ = gdFlash(t, post(mux, "/console/gardener/run"))
	require.Equal(t, "notice", param, "after the pass, another is accepted")

	_, _, _, offMux := gdConsole(t, gardener.Config{}, nil, true)
	param, msg = gdFlash(t, post(offMux, "/console/gardener/run"))
	require.Equal(t, "error", param)
	require.Contains(t, msg, "background suggestions are off (gardener.enabled is false in the config)")
}

// gdDecide resolves a fresh tool_error proposal as by (gardener's own
// decisions), at a minute apart from the last, and returns it.
func gdDecide(t *testing.T, ctx context.Context, g *gardener.Service, db *sql.DB, i int, by, action string) store.Proposal {
	t.Helper()
	p, err := store.CreateProposal(ctx, db, store.ProposalToolError, map[string]any{
		"key": fmt.Sprintf("tool_error:example-ops:%03d", i), "project": "example-ops", "surface": "tool",
		"name": "tasks_add", "error_count": 3.0, "suggested_title": fmt.Sprintf("tasks_add: error %03d", i),
	})
	require.NoError(t, err)
	actor := gardener.WithActor(ctx, by)
	switch action {
	case "apply":
		_, err = g.Apply(actor, p.ID)
	case "hide":
		err = g.Hide(actor, p.ID)
	default:
		err = g.Dismiss(actor, p.ID)
	}
	require.NoError(t, err)
	return p
}

// The decision history pages past the rail's ten, newest first; each row says
// who decided -- the owner, an agent's session (linked), an agent no session
// named, a session this console cannot show, or unknown -- and links the task
// an apply opened; Undo works from page 2; a page that cannot exist is refused.
func TestGdDecisionHistory_PagesWhoDecidedAndUndo(t *testing.T) {
	ctx, db, garden, mux := gdConsole(t, gardener.Config{}, nil, false)
	sessID, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: sessID, Name: "cc/gd-worker", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))

	// The oldest five land on page 2.
	var oldest []store.Proposal
	for i := range 25 {
		by, action := gardener.ByOwner, "dismiss"
		switch i {
		case 0:
			by = gardener.AgentActor("cc/gd-worker") // an MCP call, by its session
		case 1:
			by = gardener.AgentActor("cc/gd-gone") // a session this console cannot show
		case 2:
			by = gardener.AgentActor("") // an agent no session named
		case 3:
			by = "" // before the column
		case 24:
			action = "apply" // the newest: it opens a task
		}
		p := gdDecide(t, ctx, garden, db, i, by, action)
		if i < 5 {
			oldest = append(oldest, p)
		}
	}

	// The rail keeps ten, and links the history with the total.
	queue := getPeek(t, mux, "/console/gardener").Body.String()
	require.Contains(t, queue, `href="/console/gardener/decisions"`)
	require.Contains(t, queue, "All 25 decisions")
	require.Contains(t, queue, "applied</span> by <span", "a rail row says who decided")

	page1 := getPeek(t, mux, "/console/gardener/decisions").Body.String()
	require.Contains(t, page1, "Decision history")
	require.Equal(t, 20, strings.Count(page1, `class="gardener-decision tone-`))
	require.Contains(t, page1, `href="/console/gardener/decisions?page=2"`)
	task, err := store.ListTasks(ctx, db, "example-ops", core.TaskOpen)
	require.NoError(t, err)
	require.Len(t, task, 1, "the apply opened a task")
	require.Contains(t, page1, `href="/console/tasks/`+task[0].ID+`"`, "the row links what the apply produced")
	require.Contains(t, page1, "by <span")

	page2 := getPeek(t, mux, "/console/gardener/decisions?page=2").Body.String()
	require.Equal(t, 5, strings.Count(page2, `class="gardener-decision tone-`))
	require.Contains(t, page2, `href="/console/sessions/`+sessID+`"`, "the deciding session links its page")
	require.Contains(t, page2, ">cc/gd-worker</a>")
	require.Contains(t, page2, "an agent session")
	require.NotContains(t, page2, "cc/gd-gone", "a session this console cannot show is not named")
	require.Contains(t, page2, ">an agent</span>")
	require.Contains(t, page2, ">unknown</span>")
	require.Contains(t, page2, `href="/console/gardener/decisions"`, "Newer leads back to page 1")

	var model struct {
		Rows []struct {
			ID      string `json:"id"`
			By      string `json:"by"`
			ByHref  string `json:"byHref"`
			CanUndo bool   `json:"canUndo"`
		} `json:"rows"`
		Page, Pages, Total int
	}
	require.NoError(t, json.Unmarshal(getPeek(t, mux, "/console/gardener/decisions?page=2&format=json").Body.Bytes(), &model))
	require.Equal(t, 2, model.Page)
	require.Equal(t, 2, model.Pages)
	require.Equal(t, 25, model.Total)
	require.Len(t, model.Rows, 5)
	require.Equal(t, oldest[0].ID, model.Rows[4].ID, "newest first: the oldest decision is the last row")
	require.Equal(t, "cc/gd-worker", model.Rows[4].By)
	require.Equal(t, "/console/sessions/"+sessID, model.Rows[4].ByHref)

	// Undo from page 2: the proposal is back in the queue, selected.
	target := oldest[4]
	require.Contains(t, page2, `action="/console/gardener/`+target.ID+`/undo"`)
	rr := post(mux, "/console/gardener/"+target.ID+"/undo")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/gardener/"+target.ID+"?notice="))
	got, _, err := store.ProposalByID(ctx, db, target.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, got.Status)
	require.Empty(t, got.ResolvedBy)

	require.Equal(t, http.StatusBadRequest, getPeek(t, mux, "/console/gardener/decisions?page=0").Code)
	require.Equal(t, http.StatusBadRequest, getPeek(t, mux, "/console/gardener/decisions?page=two").Code)
	require.Equal(t, http.StatusNotFound, getPeek(t, mux, "/console/gardener/decisions?page=3").Code)
}

// A console decision is the owner's, on the proposal and on its event; the
// bulk-dismiss confirm points at the history, where each can be restored.
func TestGdConsoleDecisions_AreTheOwners(t *testing.T) {
	ctx, db, _, mux := newConsoleWithGardener(t)
	seeded := seedQueue(t, ctx, db)
	toolErr, archive := seeded[store.ProposalToolError], seeded[store.ProposalArchive]

	// (A group of one asks nothing, so the sentence is read from the template.)
	page := getPeek(t, mux, "/console/gardener").Body.String()
	source, err := templateFS.ReadFile("templates/gardener.html")
	require.NoError(t, err)
	require.Contains(t, string(source), "each can be restored from the decision history.")
	require.NotContains(t, page, "They can be restored from Recently decided.")

	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+toolErr.ID+"/apply").Code)
	require.Equal(t, http.StatusSeeOther, post(mux, "/console/gardener/"+archive.ID+"/hide").Code)
	for _, id := range []string{toolErr.ID, archive.ID} {
		p, _, err := store.ProposalByID(ctx, db, id)
		require.NoError(t, err)
		require.Equal(t, gardener.ByOwner, p.ResolvedBy, p.Kind)
		var by string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT json_extract(payload, '$.by') FROM events
			WHERE kind = 'gardener.action' AND item_id = ? AND json_extract(payload, '$.action') IN ('apply', 'hide')`, id).Scan(&by))
		require.Equal(t, "console", by, "a console write records by: console")
	}
	history := getPeek(t, mux, "/console/gardener/decisions").Body.String()
	require.Equal(t, 2, strings.Count(history, ">you</span>"))
	require.Contains(t, history, "hidden forever")
}
