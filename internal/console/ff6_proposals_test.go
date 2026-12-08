package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
)

// FF6: proposed tasks in the plan view, the task rails and the Overview. A
// proposed step shows on its plan's page and its own page, marked proposed,
// with its project, title, body, dependencies and content hash; a batch is
// approved with one passkey over its batch hash under peer_auth, or a confirm
// otherwise, through ApproveTasks as the owner's console, recording each
// task's hash and a task.approved event per task.

const (
	fpProject = "example-ops"
	fpPlan    = "ops-plan"
)

// fpFixture is the proposals fixture's tasks.
type fpFixture struct {
	native, one, two, loose string
}

// fpSeed makes, in project, a native plan step, two proposed steps of its
// plan (the first after the native one) and a proposed task outside a plan,
// filed by a restricted account.
func fpSeed(t *testing.T, db *sql.DB, project string) fpFixture {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, project, project)
	require.NoError(t, err)
	base := time.Now().UTC().Add(-2 * time.Hour)
	mk := func(title, plan string, at time.Duration, proposed bool, deps ...string) string {
		task := core.Task{ID: mustID(t), ProjectSlug: project, PlanSlug: plan, Title: title, Body: title + ": the whole body",
			Status: core.TaskOpen, DependsOn: deps, CreatedAt: base.Add(at), UpdatedAt: base.Add(at)}
		if proposed {
			task.Approval = core.TaskApproval{State: core.TaskApprovalProposed}
			task.Account = "_example_dispatch"
		}
		require.NoError(t, store.CreateTask(ctx, db, task))
		return task.ID
	}
	var f fpFixture
	f.native = mk("native step", fpPlan, time.Minute, false)
	f.one = mk("proposed one", fpPlan, 2*time.Minute, true, f.native)
	f.two = mk("proposed two", fpPlan, 3*time.Minute, true)
	f.loose = mk("proposed loose", "", 4*time.Minute, true)
	return f
}

// fpHash is a task's content hash as it stands.
func fpHash(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	task, err := store.TaskByID(context.Background(), db, id)
	require.NoError(t, err)
	h, err := store.TaskContentHash(task)
	require.NoError(t, err)
	return h
}

// fpForm is an approval's form over ids at the hashes they stand at.
func fpForm(t *testing.T, db *sql.DB, ids ...string) url.Values {
	t.Helper()
	form := url.Values{"confirm": {"1"}, "next": {planHref(fpProject, fpPlan) + "#proposals"}}
	for _, id := range ids {
		form.Add("approve", id)
		form.Set("hash."+id, fpHash(t, db, id))
	}
	return form
}

// fpEvents is every task.approved event, newest first.
func fpEvents(t *testing.T, db *sql.DB) []core.Event {
	t.Helper()
	evs, err := events.NewRecorder(db).ByKinds(context.Background(), []core.EventKind{core.EventTaskApproved}, "", "", 50)
	require.NoError(t, err)
	return evs
}

// fpNeed is the Overview's step-approval item, nil without one.
func fpNeed(t *testing.T, get func(path string, v any)) *attnCard {
	t.Helper()
	var ov struct{ Attention []attnCard }
	get("/console/?format=json", &ov)
	for _, c := range ov.Attention {
		if c.Kind == needStepApproval {
			return &c
		}
	}
	return nil
}

// The plan's page lists its proposed steps -- each with its project, title,
// body, dependencies and content hash, marked proposed, with an Approve -- and
// its counts say how many; a proposed task's own page shows the same panel,
// and a native task's does not.
func TestFF6Proposals_PlanPageAndTaskPage(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	f := fpSeed(t, db, fpProject)

	page := getHTMLBody(t, mux, planHref(fpProject, fpPlan))
	require.Contains(t, page, `id="proposals"`)
	require.Contains(t, page, `data-proposals="2"`)
	for _, id := range []string{f.one, f.two} {
		require.Contains(t, page, `data-proposal="`+id+`"`)
		require.Contains(t, page, `data-content-hash="`+fpHash(t, db, id)+`"`)
		require.Contains(t, page, `name="only" value="`+id+`"`)
		require.Contains(t, page, `name="hash.`+id+`" value="`+fpHash(t, db, id)+`"`)
	}
	require.NotContains(t, page, `data-proposal="`+f.loose+`"`, "a task outside the plan is not its")
	require.Contains(t, page, "proposed one: the whole body")
	require.Contains(t, page, `data-deps>After <a href="/console/tasks/`+f.native+`">native step</a>`)
	require.Contains(t, page, "proposed by account _example_dispatch")
	require.Contains(t, page, `data-word="proposed"`)
	require.Contains(t, page, "Approve selected")
	require.Contains(t, page, `id="proposals-form"`)
	require.Contains(t, page, "2 proposed", "the plan's counts say how many wait")
	require.Contains(t, page, `class="step proposed`, "the steps are marked proposed in the plan's timeline")

	taskPage := getHTMLBody(t, mux, "/console/tasks/"+f.loose)
	require.Contains(t, taskPage, `id="proposals"`)
	require.Contains(t, taskPage, `data-proposal="`+f.loose+`"`)
	require.NotContains(t, taskPage, "Approve selected", "one step: its own Approve")
	require.NotContains(t, getHTMLBody(t, mux, "/console/tasks/"+f.native), `id="proposals"`)
}

// The Tasks list holds the proposed tasks in their own group right after
// Needs you, plan steps included whatever the steps toggle says, and its
// counts count them; each row's place agrees with the list.
func TestFF6Proposals_TasksListGroup(t *testing.T) {
	db, _, svc, mux := itFixture(t, "advanced")
	f := fpSeed(t, db, fpProject)
	ctx := context.Background()

	data := bkPage(t, mux, "/console/tasks?format=json")
	require.Equal(t, []string{"proposed one", "proposed two", "proposed loose"}, bkTitles(data.Proposed))
	require.Equal(t, 3, data.Counts.Proposed)
	for _, r := range data.Ready {
		require.NotEqual(t, f.native, r.ID, "the native plan step stays out of the default list")
	}
	page := getHTMLBody(t, mux, "/console/tasks")
	require.Contains(t, page, `id="tl-g-proposed"`)
	require.Contains(t, page, "Waiting for your approval")
	require.Contains(t, page, `id="tl-`+f.one+`" data-href="/console/tasks/`+f.one+`" data-mark="proposed"`)
	require.Contains(t, page, `<a href="/console/tasks/`+f.one+`#proposals" data-approve-link>waits for your approval</a>`)

	for _, q := range []taskQuery{
		{Sort: taskSortOldest}, {Sort: taskSortNewest}, {Sort: taskSortOldest, Steps: true},
		{Sort: taskSortOldest, Plan: fpPlan}, {Sort: taskSortOldest, Q: "loose"},
	} {
		order := itTaskOrder(t, svc, q)
		now := time.Now().UTC()
		itAgree(t, fmt.Sprintf("tasks %+v", q), order, func(id string) (store.ItemPlace, bool, error) {
			return store.TaskPlace(ctx, svc.db(ctx), q.placeList(now, nil), now, id)
		})
	}
}

// Without peer_auth a batch is approved with a confirm: each task's hash is
// recorded, through the console's owner path, and each records task.approved
// with the batch's id and hash; a row's own Approve approves one. An agent's
// process is refused, and a task no longer proposed refuses the batch.
func TestFF6Proposals_ApproveABatchWithAConfirm(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	f := fpSeed(t, db, fpProject)
	ctx := context.Background()

	agent := ffAgentSocket(t, consolePolicy(t))
	rr := ffPost(t, mux, approveAction, fpForm(t, db, f.one, f.two), func(req *http.Request) *http.Request { return agent(authedReq(req)) })
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Empty(t, fpEvents(t, db))

	noConfirm := fpForm(t, db, f.one)
	noConfirm.Del("confirm")
	require.Equal(t, http.StatusBadRequest, ffPost(t, mux, approveAction, noConfirm, nil).Code)
	noHash := fpForm(t, db, f.one)
	noHash.Del("hash." + f.one)
	require.Equal(t, http.StatusBadRequest, ffPost(t, mux, approveAction, noHash, nil).Code)

	previews, err := store.PreviewTaskApprovals(ctx, db, []string{f.one, f.two})
	require.NoError(t, err)
	batchHash, err := store.TaskApprovalBatchHash(previews)
	require.NoError(t, err)
	rr = ffPost(t, mux, approveAction, fpForm(t, db, f.one, f.two), nil)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var got approveAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.Len(t, got.Approved, 2)
	require.Equal(t, batchHash, got.BatchHash)
	require.Equal(t, proofConfirm, got.Proof)
	for _, p := range previews {
		task, err := store.TaskByID(ctx, db, p.Task.ID)
		require.NoError(t, err)
		require.Equal(t, core.TaskApprovalApproved, task.Approval.State)
		require.Equal(t, p.Hash, task.Approval.ApprovedHash(), "each task's hash is recorded")
		require.Equal(t, store.TaskApprovedByOwner, task.Approval.By)
	}
	evs := fpEvents(t, db)
	require.Len(t, evs, 2)
	hashes := map[string]string{}
	for _, e := range evs {
		require.Equal(t, fpProject, e.ProjectSlug)
		require.Equal(t, got.Batch, e.Payload["batch"])
		require.Equal(t, batchHash, e.Payload["batch_hash"])
		require.Equal(t, proofConfirm, e.Payload["proof"])
		require.Equal(t, "console", e.Payload["by"])
		require.NotContains(t, e.Payload, "credential")
		hashes[e.ItemID], _ = e.Payload["hash"].(string)
	}
	require.Equal(t, map[string]string{previews[0].Task.ID: previews[0].Hash, previews[1].Task.ID: previews[1].Hash}, hashes)

	// Approved, the steps leave the panel and join the queue.
	page := getHTMLBody(t, mux, planHref(fpProject, fpPlan))
	require.NotContains(t, page, `id="proposals"`)

	// Again: no longer proposed, so nothing is approved.
	rr = ffPost(t, mux, approveAction, fpForm(t, db, f.one, f.loose), nil)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "not waiting for your approval")
	loose, err := store.TaskByID(ctx, db, f.loose)
	require.NoError(t, err)
	require.True(t, loose.Approval.Proposed(), "a batch is approved whole or not at all")

	// A row's own Approve approves its step alone; a browser lands back.
	one := url.Values{"only": {f.loose}, "hash." + f.loose: {fpHash(t, db, f.loose)}, "confirm": {"1"},
		"next": {"/console/tasks/" + f.loose + "#proposals"}}
	req := httptest.NewRequest(http.MethodPost, approveAction, strings.NewReader(one.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = do(mux, authedReq(req))
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/tasks/"+f.loose+"?notice="), rr.Header().Get("Location"))
	require.True(t, strings.HasSuffix(rr.Header().Get("Location"), "#proposals"))
	require.Len(t, fpEvents(t, db), 3)
}

// A hash that moved since the page was read refuses the whole batch, with
// the content as it stands now; nothing is approved.
func TestFF6Proposals_AMovedHashRefusesTheBatch(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	f := fpSeed(t, db, fpProject)
	ctx := context.Background()
	form := fpForm(t, db, f.one, f.two)
	title := "proposed two, rewritten"
	_, err := store.UpdateTask(ctx, db, f.two, store.TaskPatch{Title: &title}, "", time.Now().UTC())
	require.NoError(t, err)

	rr := ffPost(t, mux, approveAction, form, nil)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	var refused struct {
		Moved    bool                  `json:"moved"`
		Previews []approvalPreviewJSON `json:"previews"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &refused))
	require.True(t, refused.Moved)
	fresh := map[string]string{}
	for _, p := range refused.Previews {
		fresh[p.ID] = p.Hash
	}
	require.Equal(t, fpHash(t, db, f.two), fresh[f.two], "the content as it stands now")
	for _, id := range []string{f.one, f.two} {
		task, err := store.TaskByID(ctx, db, id)
		require.NoError(t, err)
		require.True(t, task.Approval.Proposed(), id)
	}
	require.Empty(t, fpEvents(t, db))

	req := httptest.NewRequest(http.MethodPost, approveAction, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = do(mux, authedReq(req))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")
	require.True(t, strings.HasSuffix(rr.Header().Get("Location"), "#proposals"))
}

// While family fences are on, the Overview's step-approval item counts every
// proposed task, and the Tasks badge counts what the needs items it sums
// count; one plan's proposals link to its panel, several to the Tasks list.
func TestFF6Proposals_NeedsItemAndBadge(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	f := fpSeed(t, db, fpProject)
	get := func(path string, v any) { getJSON(t, mux, path, v) }

	card := fpNeed(t, get)
	require.NotNil(t, card)
	require.Equal(t, 3, card.Count)
	require.Equal(t, "/console/tasks#tl-g-proposed", card.Href)
	require.True(t, card.Blocking)
	ov := ndRead(t, mux)
	need := func(kind string) int {
		for _, c := range ov.Attention {
			if c.Kind == kind {
				return c.Count
			}
		}
		return 0
	}
	badges := sbBadges(t, sbPage(t, mux, "/console/"))
	require.Equal(t, need(needGates)+need(needLapsed)+need(needUnclaimed)+need(needStepApproval), badges["/console/tasks"].Count)
	require.Equal(t, 3, badges["/console/tasks"].Count)

	// One plan's alone: the item links to its panel.
	_, err := db.Exec(`UPDATE tasks SET approval_state = '' WHERE id = ?`, f.loose)
	require.NoError(t, err)
	card = fpNeed(t, get)
	require.NotNil(t, card)
	require.Equal(t, 2, card.Count)
	require.Equal(t, planHref(fpProject, fpPlan)+"#proposals", card.Href)
}

// Switched off, the proposed steps still show, marked proposed, with nothing
// to press; no needs item and no badge count them, and the approval routes
// answer the switched-off page.
func TestFF6Proposals_OffShowsThemReadOnly(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{})
	f := fpSeed(t, db, fpProject)

	page := getHTMLBody(t, mux, planHref(fpProject, fpPlan))
	require.Contains(t, page, `data-proposal="`+f.one+`"`)
	require.Contains(t, page, "data-approval-off")
	require.NotContains(t, page, `id="proposals-form"`)
	require.NotContains(t, page, `name="only"`)
	require.Nil(t, fpNeed(t, func(path string, v any) { getJSON(t, mux, path, v) }))
	require.Zero(t, sbBadges(t, sbPage(t, mux, "/console/"))["/console/tasks"].Count)

	for _, path := range []string{approveAction, approveAction + "/begin", approveAction + "/finish"} {
		rr := ffPost(t, mux, path, fpForm(t, db, f.one), nil)
		require.Equal(t, http.StatusForbidden, rr.Code, "%s: %s", path, rr.Body.String())
		require.Contains(t, rr.Body.String(), "disabled", path)
	}
	require.Empty(t, fpEvents(t, db))
}

// Under peer_auth a batch takes one passkey over its batch hash, from the
// browser the owner signed in: the confirm route refuses, the bearer key and
// an agent's process never begin a ceremony, and a proposed task in a locked
// project this browser has not unlocked is neither counted nor approved.
func TestFF6Proposals_UnderPeerAuthABatchTakesOnePasskey(t *testing.T) {
	lc := signinNewLockedConsole(t, func(c *Config) { c.Features = config.Features{FamilyFences: true} })
	f := fpSeed(t, lc.db, fpProject)
	ctx := context.Background()
	locked := mustID(t)
	now := time.Now().UTC()
	require.NoError(t, store.CreateTask(ctx, lc.db, core.Task{ID: locked, ProjectSlug: lockedSlug, Title: "proposed " + lockedSecret,
		Status: core.TaskOpen, Approval: core.TaskApproval{State: core.TaskApprovalProposed}, CreatedAt: now, UpdatedAt: now}))
	browser := func(req *http.Request) *http.Request {
		b := lc.browser(req.Method, strings.TrimPrefix(req.URL.String(), "http://localhost:8081"), "", nil)
		b.Body, b.ContentLength = req.Body, req.ContentLength
		b.Header.Set("Accept", "application/json")
		return b
	}
	getBrowser := func(path string, v any) {
		req := lc.browser(http.MethodGet, path, "", nil)
		req.Header.Set("Accept", "application/json")
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), v))
	}

	card := fpNeed(t, getBrowser)
	require.NotNil(t, card)
	require.Equal(t, 3, card.Count, "the locked project's proposal is not counted on this browser")
	form := fpForm(t, lc.db, f.one, f.two)
	rr := ffPost(t, lc.mux, approveAction, form, browser)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "takes your passkey")

	_, page := lc.get(t, planHref(fpProject, fpPlan), "")
	require.Contains(t, page, "data-approval-passkey-needed")
	require.NotContains(t, page, `id="proposals-form"`)
	key, err := passkeytest.New(true)
	require.NoError(t, err)
	cred := enrollPasskeyByCode(t, lc.db, lc.svc, key, "key")
	_, page = lc.get(t, planHref(fpProject, fpPlan), "")
	require.Contains(t, page, `data-passkey-begin="`+approveAction+`/begin"`)

	rr = ffPost(t, lc.mux, approveAction+"/begin", form, nil)
	require.Equal(t, http.StatusForbidden, rr.Code, "the bearer key: %s", rr.Body.String())
	rr = ffPost(t, lc.mux, approveAction+"/begin", form, ffAgentSocket(t, lc.policy))
	require.Equal(t, http.StatusForbidden, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "a process an agent started")
	lockedForm := url.Values{"approve": {locked}, "hash." + locked: {"sha256:" + strings.Repeat("0", 64)}}
	rr = ffPost(t, lc.mux, approveAction+"/begin", lockedForm, browser)
	require.Equal(t, http.StatusNotFound, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), lockedSecret)

	previews, err := store.PreviewTaskApprovals(ctx, lc.db, []string{f.one, f.two})
	require.NoError(t, err)
	batchHash, err := store.TaskApprovalBatchHash(previews)
	require.NoError(t, err)
	rr = ffPost(t, lc.mux, approveAction+"/begin", form, browser)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var begun struct {
		ID        string          `json:"id"`
		Options   json.RawMessage `json:"options"`
		BatchHash string          `json:"batch_hash"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &begun))
	require.Equal(t, batchHash, begun.BatchHash, "one passkey over the batch's hash")
	assertion, err := key.Get(begun.Options, approverOrigin)
	require.NoError(t, err)
	finish := url.Values{"id": {begun.ID}, "response": {string(assertion)}}
	for k, v := range form {
		finish[k] = v
	}
	rr = ffPost(t, lc.mux, approveAction+"/finish", finish, browser)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var got approveAnswer
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.Len(t, got.Approved, 2)
	require.Equal(t, "passkey", got.Proof)
	evs := fpEvents(t, lc.db)
	require.Len(t, evs, 2)
	for _, e := range evs {
		require.Equal(t, cred.ID, e.Payload["credential"])
		require.Equal(t, "passkey", e.Payload["proof"])
		require.Equal(t, batchHash, e.Payload["batch_hash"])
	}
	for _, p := range previews {
		task, err := store.TaskByID(ctx, lc.db, p.Task.ID)
		require.NoError(t, err)
		require.Equal(t, p.Hash, task.Approval.ApprovedHash())
	}
	lockedTask, err := store.TaskByID(ctx, lc.db, locked)
	require.NoError(t, err)
	require.True(t, lockedTask.Approval.Proposed())
}
