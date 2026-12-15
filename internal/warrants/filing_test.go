package warrants

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/warrant"
)

// Warrant-bound task filing (plan dispatcher-hub, S2): a filing executor --
// the guard, an executor of its own, never the dispatcher's -- files exactly
// the task a warrant it claimed asks for. Example names only.

const (
	fgExecutor = "guard"
	fgCatalog  = "outward"
	fgAction   = fgCatalog + "/file_task"
	fgFamily   = "example-co"
	fgHome     = "example-co-app"   // the requester's home: a plain member of a confidential family
	fgVault    = "example-co-vault" // a compartment of it
	fgTracker  = "example-tracker"  // open: a destination
	fgReview   = "example-review"   // open: a destination where filings land proposed
	fgLocked   = "example-locked"   // open, listed, locked by the owner
	fgUnlisted = "example-elsewhere"
	fgLabel    = "Example guard"
	fgPlan     = "example-launch"
	fgSecret   = "SECRET-FILED-WORDS"
	fgBodyMax  = 200
)

// fgCatalogDoc is the guard's catalog. Its schema is looser than a filing's
// rules on purpose -- a 400-byte title, an extra param -- so Seamless's own
// checks are what refuse; other_action is an action that files nothing.
func fgCatalogDoc() []byte {
	params := `{"type":"object","additionalProperties":false,"properties":{
"project":{"type":"string","maxLength":128},"title":{"type":"string","maxLength":400},
"body":{"type":"string","maxLength":4000},"plan":{"type":"string","maxLength":128},
"body_lines":{"type":"array","items":{"type":"string","maxLength":400},"maxItems":50},
"extra":{"type":"string","maxLength":32}},"required":["project","title"]}`
	return []byte(`{"type":"seamless.warrant-catalog/1","name":"outward","executor":"guard",
"description":"Files tasks in open projects.","actions":[
{"name":"file_task","kind":"action","title":"File a task","description":"Files one task.","params":` + params + `,
 "target":[],"objects":[],"preconditions":[],"tiers":["automatic","passkey"],"batchable":false,"max_ttl_s":86400},
{"name":"other_action","kind":"action","title":"Something else","description":"Files nothing.","params":` + params + `,
 "target":[],"objects":[],"preconditions":[],"tiers":["automatic","passkey"],"batchable":false,"max_ttl_s":86400}
]}`)
}

// fgRig is a renewal rig (signing, the work_scope chain) with the guard
// configured beside the rig's code host, a fenced family the owner's session
// lives in, and the destinations.
type fgRig struct {
	*wrRig
	home string // the owner's session, homed in fgHome
}

func fgFileTasks() *config.WarrantFileTasks {
	return &config.WarrantFileTasks{Actions: []string{fgAction}, Into: []string{fgTracker, fgReview, fgLocked, rigFenced, fgHome},
		Proposed: []string{fgReview}, Label: fgLabel, MaxBodyBytes: fgBodyMax}
}

func newFGRig(t *testing.T, mutate ...func(*config.WarrantFileTasks)) *fgRig {
	t.Helper()
	ft := fgFileTasks()
	for _, m := range mutate {
		m(ft)
	}
	r := newWRRig(t, func(w *config.Warrants) {
		w.Executors = append(w.Executors, config.WarrantExecutor{Account: rigGuardAcct, Name: fgExecutor,
			Catalogs: []string{fgCatalog}, ClearedFor: []string{"family:" + fgFamily}, FileTasks: ft})
		for i := range w.Requesters {
			w.Requesters[i].Catalogs = append(w.Requesters[i].Catalogs, fgCatalog)
		}
		w.Tiers[fgAction] = config.WarrantTierAutomatic
		w.Tiers[fgCatalog+"/other_action"] = config.WarrantTierAutomatic
	})
	for _, slug := range []string{fgTracker, fgReview, fgLocked} {
		_, err := store.EnsureProject(r.ctx, r.db, slug, slug)
		require.NoError(t, err)
	}
	storetest.FenceFamily(t, r.db, fgFamily, core.IsolationConfidential, map[string]core.Isolation{
		fgHome: core.IsolationOpen, fgVault: core.IsolationConfidential})
	r.policy = r.policy.WithConsoleLocks([]string{fgLocked})
	_, err := r.svc.DeclareCatalog(r.as(rigGuardAcct), fgCatalogDoc())
	require.NoError(t, err)
	return &fgRig{wrRig: r, home: r.newSession(r.as("owner"), fgHome)}
}

// ask files a filing warrant from the owner's session in the family with
// params, and answers its id; action defaults to file_task.
func (r *fgRig) ask(params map[string]any, action ...string) string {
	r.t.Helper()
	a := "file_task"
	if len(action) > 0 {
		a = action[0]
	}
	res, err := r.svc.Request(r.as("owner"), Request{SessionID: r.home, Catalog: fgCatalog, Action: a, Params: params,
		Justification: "the hub's request"})
	require.NoError(r.t, err)
	require.Equal(r.t, warrant.TierAutomatic, res.Tier, "the guard is cleared for the family: the filing runs unsigned")
	return res.ID
}

// claim claims id as the guard, with the hash it verified.
func (r *fgRig) claim(id string) {
	r.t.Helper()
	_, err := r.svc.Claim(r.as(rigGuardAcct), id, r.warrant(id).Hash)
	require.NoError(r.t, err)
}

// asked is ask then claim.
func (r *fgRig) asked(params map[string]any) string {
	r.t.Helper()
	id := r.ask(params)
	r.claim(id)
	return id
}

func (r *fgRig) file(id string) (Filed, error) {
	return r.svc.FileTask(r.as(rigGuardAcct), id)
}

// refusedWith files id and requires the refusal code, and an access.refused
// event for it: surface and tool tasks_file, the executor, the warrant's id
// when id names a stored warrant (and no warrant key when it names none), and
// no text of the warrant's.
func (r *fgRig) refusedWith(id, code string) error {
	r.t.Helper()
	before := len(r.refusedPayloads())
	_, err := r.file(id)
	require.Error(r.t, err)
	require.ErrorIs(r.t, err, store.ErrTaskFiling)
	require.Equal(r.t, code, store.FilingCode(err), "%v", err)
	got := r.refusedPayloads()
	require.Len(r.t, got, before+1, "one access.refused per refusal")
	p := got[len(got)-1]
	require.Equal(r.t, code, p["reason"])
	require.Equal(r.t, SurfaceFile, p["surface"])
	require.Equal(r.t, SurfaceFile, p["tool"])
	require.Equal(r.t, fgExecutor, p["executor"])
	keys := []string{"reason", "surface", "tool", "executor"}
	if _, stored, lerr := store.WarrantByID(r.ctx, r.db, id); lerr == nil && stored {
		require.Equal(r.t, id, p["warrant"])
		keys = append(keys, "warrant")
	}
	raw, jerr := json.Marshal(p)
	require.NoError(r.t, jerr)
	require.NotContains(r.t, string(raw), fgSecret)
	require.ElementsMatch(r.t, keys, keysOf(p))
	return err
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func fgParams(project string) map[string]any {
	return map[string]any{"project": project, "title": "Example follow-up " + fgSecret, "body": "Do the thing. " + fgSecret,
		"plan": fgPlan}
}

// eventPayloads are the payloads of the events of kind, in order.
func (r *fgRig) eventPayloads(kind core.EventKind) []map[string]any {
	r.t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT payload FROM events WHERE kind = ? ORDER BY rowid`, string(kind))
	require.NoError(r.t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var raw string
		require.NoError(r.t, rows.Scan(&raw))
		var m map[string]any
		require.NoError(r.t, json.Unmarshal([]byte(raw), &m))
		out = append(out, m)
	}
	require.NoError(r.t, rows.Err())
	return out
}

// The filing: the task is the warrant's params byte for byte, created by
// the executor, filed via the label for the requesting session, stamped with
// what the requesting conversation held, recorded as task.filed with ids and
// sizes and no text.
func TestFileTask_FilesExactlyTheWarrantsParams(t *testing.T) {
	r := newFGRig(t)
	params := fgParams(fgTracker)
	params["body"] = "  leading spaces, trailing space é "
	id := r.asked(params)

	f, err := r.file(id)
	require.NoError(t, err)
	task := f.Task
	require.Equal(t, fgTracker, task.ProjectSlug)
	require.Equal(t, params["title"], task.Title)
	require.Equal(t, params["body"], task.Body, "byte for byte")
	require.Equal(t, fgPlan, task.PlanSlug)
	require.Equal(t, core.TaskOpen, task.Status)
	require.Equal(t, core.TaskKindStep, task.Kind)
	require.Equal(t, "executor:"+fgExecutor, task.CreatedBy)
	require.Empty(t, task.Account, "the owner's own words carry no account label")
	require.Equal(t, core.TaskApprovalNative, task.Approval.State)
	require.Equal(t, core.TaskFiling{Warrant: id, For: r.home, Via: fgLabel}, task.Filed,
		"the requesting session by its id, never its name")
	require.Equal(t, "filed via "+fgLabel+" for "+r.home, task.Filed.Line())
	require.False(t, task.Filed.Edited())
	hash, err := store.TaskContentHash(task)
	require.NoError(t, err)
	require.Equal(t, hash, f.Hash)

	// The stamp: the family's label, via the warrant.
	stamps, err := store.ProvenanceForItems(r.ctx, r.db, core.ItemKindTask, []string{task.ID})
	require.NoError(t, err)
	require.Equal(t, []core.Stamp{{Project: "family:" + fgFamily, Via: core.StampViaWarrant, Ref: id}}, stamps[task.ID])
	require.Equal(t, []string{"family:" + fgFamily}, r.warrant(id).Held, "the label held when the warrant was filed")

	// task.filed: ids, the label, sizes and the hash; never the words.
	filed := r.eventPayloads(core.EventTaskFiled)
	require.Len(t, filed, 1)
	p := filed[0]
	require.Equal(t, map[string]any{
		"warrant": id, "executor": fgExecutor, "label": fgLabel, "catalog": fgCatalog, "warrant_action": "file_task",
		"requester_account": "owner", "requester_session": r.home, "hash": hash,
		"title_bytes": float64(len(task.Title)), "body_bytes": float64(len(task.Body)), "proposed": false,
	}, p)
	raw, err := json.Marshal(r.eventPayloads(core.EventTaskFiled))
	require.NoError(t, err)
	require.NotContains(t, string(raw), fgSecret)
	var item string
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT item_id FROM events WHERE kind = ?`, string(core.EventTaskFiled)).Scan(&item))
	require.Equal(t, task.ID, item)

	// Filing sends no receipt: the warrant stays claimed until the guard's.
	require.Equal(t, store.WarrantClaimed, r.warrant(id).State)
	_, err = r.svc.Receipt(r.as(rigGuardAcct), Receipt{ID: id, Outcome: store.WarrantOutcomeExecuted,
		Refs: map[string]string{"task": task.ID}})
	require.NoError(t, err)
	require.Equal(t, store.WarrantExecuted, r.warrant(id).State)
}

// A body of several lines comes as body_lines, joined with "\n" byte for
// byte; a warrant carries body or body_lines, never both, and body_lines is
// strings only.
func TestFileTask_BodyLines(t *testing.T) {
	r := newFGRig(t)
	p := fgParams(fgTracker)
	delete(p, "body")
	p["body_lines"] = []any{"## Why", "", "  indented line é", "last line "}
	f, err := r.file(r.asked(p))
	require.NoError(t, err)
	require.Equal(t, "## Why\n\n  indented line é\nlast line ", f.Task.Body)

	p = fgParams(fgTracker)
	p["body_lines"] = []any{"one"}
	r.refusedWith(r.asked(p), store.FilingParams)

	p = fgParams(fgTracker)
	delete(p, "body")
	p["body_lines"] = []any{strings.Repeat("x", 150), strings.Repeat("y", 150)}
	r.refusedWith(r.asked(p), store.FilingSize)
}

// A restricted requester's words carry its account label, and a
// conversation that held nothing fenced stamps nothing.
func TestFileTask_RestrictedRequesterLabelsTheTask(t *testing.T) {
	r := newFGRig(t)
	res, err := r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Catalog: fgCatalog, Action: "file_task",
		Params: fgParams(fgTracker), Justification: "from an open home"})
	require.NoError(t, err)
	r.claim(res.ID)
	f, err := r.file(res.ID)
	require.NoError(t, err)
	require.Equal(t, rigDispatcher, f.Task.Account)
	require.Empty(t, r.warrant(res.ID).Held)
	stamps, err := store.ProvenanceForItems(r.ctx, r.db, core.ItemKindTask, []string{f.Task.ID})
	require.NoError(t, err)
	require.Empty(t, stamps[f.Task.ID])
}

// Each refusal, with its code and its access.refused event.
func TestFileTask_Refusals(t *testing.T) {
	t.Run("not claimed", func(t *testing.T) {
		r := newFGRig(t)
		r.refusedWith(r.ask(fgParams(fgTracker)), store.FilingNotClaimed)
	})
	t.Run("no such warrant", func(t *testing.T) {
		r := newFGRig(t)
		r.refusedWith("01KX0000000000000000000099", store.FilingNotClaimed)
	})
	t.Run("another executor's warrant, claimed by it", func(t *testing.T) {
		r := newFGRig(t)
		res := r.request(r.createChange("a change"))
		_, err := r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
		require.NoError(t, err)
		r.refusedWith(res.ID, store.FilingNotClaimed)
	})
	t.Run("receipted", func(t *testing.T) {
		r := newFGRig(t)
		id := r.asked(fgParams(fgTracker))
		_, err := r.svc.Receipt(r.as(rigGuardAcct), Receipt{ID: id, Outcome: store.WarrantOutcomeRefused, Reason: "content_check"})
		require.NoError(t, err)
		r.refusedWith(id, store.FilingReceipted)
	})
	t.Run("not a filing action", func(t *testing.T) {
		r := newFGRig(t)
		id := r.ask(fgParams(fgTracker), "other_action")
		r.claim(id)
		r.refusedWith(id, store.FilingNotFilingAction)
	})
	t.Run("a second filing", func(t *testing.T) {
		r := newFGRig(t)
		id := r.asked(fgParams(fgTracker))
		_, err := r.file(id)
		require.NoError(t, err)
		require.Contains(t, r.refusedWith(id, store.FilingAlreadyFiled).Error(), "files one task, once")
		n := 0
		require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM tasks WHERE filed_warrant = ?`, id).Scan(&n))
		require.Equal(t, 1, n)
	})
	for name, project := range map[string]string{
		"unlisted":                 fgUnlisted,
		"fenced":                   rigFenced,
		"a fenced family's member": fgHome,
		"locked":                   fgLocked,
		"global":                   "global",
	} {
		t.Run("destination "+name, func(t *testing.T) {
			r := newFGRig(t)
			r.refusedWith(r.asked(fgParams(project)), store.FilingDestination)
		})
	}
	t.Run("destination fenced between the claim and the filing", func(t *testing.T) {
		r := newFGRig(t)
		id := r.asked(fgParams(fgTracker))
		require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, fgTracker, core.IsolationConfidential))
		r.refusedWith(id, store.FilingDestination)
		require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, fgTracker, core.IsolationOpen))
		_, err := r.file(id)
		require.NoError(t, err, "judged at each request")
	})
	t.Run("destination joins a fenced family between the claim and the filing", func(t *testing.T) {
		r := newFGRig(t)
		id := r.asked(fgParams(fgReview))
		storetest.FenceFamily(t, r.db, "example-other", core.IsolationConfidential, map[string]core.Isolation{
			fgReview: core.IsolationOpen})
		r.refusedWith(id, store.FilingDestination)
	})
	t.Run("title over the limit", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["title"] = strings.Repeat("t", MaxFiledTitle+1)
		r.refusedWith(r.asked(p), store.FilingSize)
	})
	t.Run("empty title", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["title"] = ""
		r.refusedWith(r.asked(p), store.FilingSize)
	})
	t.Run("body over the limit", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["body"] = strings.Repeat("b", fgBodyMax+1)
		r.refusedWith(r.asked(p), store.FilingSize)
	})
	t.Run("title on two lines never becomes a warrant", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["title"] = "one\ntwo"
		_, err := r.svc.Request(r.as("owner"), Request{SessionID: r.home, Catalog: fgCatalog, Action: "file_task", Params: p})
		require.ErrorIs(t, err, ErrInvalid, "a warrant's strings carry no control character")
	})
	t.Run("title with a character no task title takes", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["title"] = `a\b`
		r.refusedWith(r.asked(p), store.FilingParams)
	})
	t.Run("plan that is no slug", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["plan"] = "Example Launch"
		r.refusedWith(r.asked(p), store.FilingParams)
	})
	t.Run("a param no task takes", func(t *testing.T) {
		r := newFGRig(t)
		p := fgParams(fgTracker)
		p["extra"] = "x"
		r.refusedWith(r.asked(p), store.FilingParams)
	})

	// Nothing was filed by any refusal.
	r := newFGRig(t)
	n := 0
	require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM tasks WHERE filed_warrant <> ''`).Scan(&n))
	require.Zero(t, n)
}

// The closed set of codes is the one the guides document.
func TestFileTask_RefusalCodesAreClosed(t *testing.T) {
	require.Equal(t, []string{"not_claimed", "receipted", "expired", "not_filing_action", "already_filed", "destination",
		"size", "params", "no_valid_chain", "converse"}, store.FilingRefusalCodes)
}

// Only a filing executor files: a requester is no executor, and an executor
// without file_tasks files nothing.
func TestFileTask_OnlyAFilingExecutor(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	_, err := r.svc.FileTask(r.as("owner"), id)
	require.ErrorIs(t, err, ErrNotExecutor)
	_, err = r.svc.FileTask(r.as(rigDispatcher), id)
	require.ErrorIs(t, err, ErrNotExecutor)
	_, err = r.svc.FileTask(r.as(rigExecAcct), id)
	require.Equal(t, store.FilingNotFilingAction, store.FilingCode(err))
	_, err = r.file(id)
	require.NoError(t, err, "the guard still files it")
}

// file_tasks.under: a filing needs a valid signed scope warrant of that
// action whose projects cover the destination. Unsigned, expired, revoked
// or not covering, it is refused with no_valid_chain.
func TestFileTask_UnderNeedsAValidChain(t *testing.T) {
	under := func(ft *config.WarrantFileTasks) { ft.Under = rigCatalog + "/work_scope" }
	scope := func(projects ...string) warrant.Scope {
		sc := wrBaseScope()
		sc.Projects = projects
		return sc
	}

	t.Run("no chain at all", func(t *testing.T) {
		r := newFGRig(t, under)
		err := r.refusedWith(r.asked(fgParams(fgTracker)), store.FilingNoValidChain)
		require.Contains(t, err.Error(), "not signed yet")
	})
	t.Run("an unsigned chain", func(t *testing.T) {
		r := newFGRig(t, under)
		r.request(r.scope(scope(fgTracker)))
		r.refusedWith(r.asked(fgParams(fgTracker)), store.FilingNoValidChain)
	})
	t.Run("a valid chain covering the project", func(t *testing.T) {
		r := newFGRig(t, under)
		r.mustSign(r.request(r.scope(scope(fgTracker))).ID)
		_, err := r.file(r.asked(fgParams(fgTracker)))
		require.NoError(t, err)
	})
	t.Run("a valid chain covering every project", func(t *testing.T) {
		r := newFGRig(t, under)
		r.mustSign(r.request(r.scope(scope("*"))).ID)
		_, err := r.file(r.asked(fgParams(fgTracker)))
		require.NoError(t, err)
	})
	t.Run("a valid chain that leaves the project out", func(t *testing.T) {
		r := newFGRig(t, under)
		r.mustSign(r.request(r.scope(scope(fgReview))).ID)
		r.refusedWith(r.asked(fgParams(fgTracker)), store.FilingNoValidChain)
	})
	t.Run("an expired chain", func(t *testing.T) {
		r := newFGRig(t, under)
		r.mustSign(r.request(r.scope(scope(fgTracker))).ID)
		r.clock.advance(86400*time.Second + wrGrace*time.Second + time.Minute)
		r.refusedWith(r.asked(fgParams(fgTracker)), store.FilingNoValidChain)
	})
	t.Run("a revoked chain", func(t *testing.T) {
		r := newFGRig(t, under)
		sid := r.request(r.scope(scope(fgTracker))).ID
		r.mustSign(sid)
		id := r.asked(fgParams(fgTracker))
		_, err := r.svc.Revoke(r.ctx, sid, "console")
		require.NoError(t, err)
		r.refusedWith(id, store.FilingNoValidChain)
	})
}

// A proposed destination holds the task for the owner: not ready, not
// claimable, until the console approves it at its content hash. No plan is
// needed for that: a proposed task outside a plan is held the same way.
func TestFileTask_ProposedHoldsUntilApproval(t *testing.T) {
	for _, plan := range []string{fgPlan, ""} {
		t.Run("plan "+plan, func(t *testing.T) {
			r := newFGRig(t)
			p := fgParams(fgReview)
			if plan == "" {
				delete(p, "plan")
			}
			f, err := r.file(r.asked(p))
			require.NoError(t, err)
			task := f.Task
			require.Equal(t, core.TaskApprovalProposed, task.Approval.State)
			require.True(t, r.eventPayloads(core.EventTaskFiled)[0]["proposed"].(bool))

			ready, err := store.ReadyTasks(r.ctx, r.db, fgReview)
			require.NoError(t, err)
			if plan != "" {
				ready, err = store.ReadyTasksForPlan(r.ctx, r.db, fgReview, plan)
				require.NoError(t, err)
			}
			require.Empty(t, ready, "a proposed task is not ready")
			worker := r.newSession(r.as("owner"), fgReview)
			_, err = store.ClaimTask(r.ctx, r.db, task.ID, worker, time.Hour, r.clock.Now())
			require.ErrorIs(t, err, store.ErrTaskProposed)

			_, err = store.ApproveTasks(store.AsOwnerConsole(r.ctx), r.db, []string{task.ID},
				store.TaskApprovalDecision{Hashes: map[string]string{task.ID: f.Hash}}, r.clock.Now())
			require.NoError(t, err)
			_, err = store.ClaimTask(r.ctx, r.db, task.ID, worker, time.Hour, r.clock.Now())
			require.NoError(t, err, "approved, it is claimable")
		})
	}
}

// The guard tells the requester why it refused through its receipt: the
// requester's session is told the warrant was refused (a notice that points
// at warrant_list id=), and that read carries the receipt's reason code.
func TestFileTask_RefusedReceiptReasonReachesTheRequester(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	_, err := r.svc.Receipt(r.as(rigGuardAcct), Receipt{ID: id, Outcome: store.WarrantOutcomeRefused,
		Reason: "content_check:secret_shape", Detail: "a canary shape in the body"})
	require.NoError(t, err)
	require.Equal(t, []string{store.WarrantRefused}, r.notices(r.home))
	views, err := r.svc.List(r.as("owner"), ListRequest{SessionID: r.home, ID: id})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.NotNil(t, views[0].Receipt)
	require.Equal(t, "content_check:secret_shape", views[0].Receipt.Reason)
	require.Equal(t, "a canary shape in the body", views[0].Receipt.Detail)
}

// A warrant filed before its label was recorded falls back on its own
// project, normalized as the clearance rule reads it.
func TestFileTask_UnrecordedLabelFallsBackOnTheProject(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	_, err := r.db.ExecContext(r.ctx, `UPDATE warrants SET held = '' WHERE id = ?`, id)
	require.NoError(t, err)
	w := r.warrant(id)
	require.False(t, w.HeldRecorded)
	held, err := r.svc.filingHeld(r.ctx, w)
	require.NoError(t, err)
	require.Equal(t, []string{"family:" + fgFamily}, held)
}

// A refusal's code survives wrapping, and anything else has none.
func TestFilingCode(t *testing.T) {
	err := store.RefuseFiling(store.FilingSize, "too big")
	require.Equal(t, store.FilingSize, store.FilingCode(err))
	require.Equal(t, store.FilingSize, store.FilingCode(errors.Join(errors.New("x"), err)))
	require.Empty(t, store.FilingCode(errors.New("other")))
	require.True(t, errors.Is(err, store.ErrTaskFiling))
}

// The DA-T7a review's tasks_file findings (task 01M9V3MQ3R4QMTH87XGJSQRQM9,
// note "DA-T7a review"), each pinned where it was fixed (task
// 01M9VDPBABVYYRK0JPRJYCJN4G): F1 to F4.

// F1: access.refused for surface tasks_file carries the reason code and ids,
// never text. The executor's warrant argument is its own words until it names
// a stored warrant, so a refusal records the stored warrant's id or none, and
// the argument never keys the rate limiter either: a guard cannot write the
// words it read in a family's warrant into the event log, nor widen the
// limiter by varying them.
func TestAudit_RefusedFilingKeepsNoArgumentText(t *testing.T) {
	r := newFGRig(t)
	bogus := "not-a-warrant " + fgSecret + " words the guard read in the family's warrant"
	_, err := r.file(bogus)
	require.Error(t, err)
	require.Equal(t, store.FilingNotClaimed, store.FilingCode(err))
	got := r.refusedPayloads()
	require.NotEmpty(t, got)
	raw, jerr := json.Marshal(got[len(got)-1])
	require.NoError(t, jerr)
	require.NotContains(t, string(raw), fgSecret,
		"access.refused (surface tasks_file) must carry codes and ids only, never the caller's argument text")
	require.NotContains(t, got[len(got)-1], "warrant", "an argument that names no stored warrant is not recorded")

	// Other words within the window ride the same limiter key: suppressed,
	// not a new event.
	_, err = r.file("other words " + fgSecret)
	require.Equal(t, store.FilingNotClaimed, store.FilingCode(err))
	require.Len(t, r.refusedPayloads(), len(got), "the argument is no part of the limiter's key")

	// A ULID-shaped id no warrant has is no stored warrant either. Past the
	// window it is recorded, carrying the refusal suppressed above.
	r.clock.advance(time.Minute)
	_, err = r.file("01KX0000000000000000000099")
	require.Equal(t, store.FilingNotClaimed, store.FilingCode(err))
	got = r.refusedPayloads()
	require.Equal(t, map[string]any{"reason": store.FilingNotClaimed, "surface": SurfaceFile, "tool": SurfaceFile,
		"executor": fgExecutor, "suppressed": float64(1)}, got[len(got)-1])
}

// F2: a filed task's mark ("filed via <label> for <session>") vouches only
// for the warrant's own words, the words the guard checked. While a filed
// proposal waits for the owner, a change of its title or body is refused,
// whoever writes it, so the owner never approves other words under the
// guard's label. Once approved (or filed native), a change of its words
// clears the requester from the mark, which then says the task was edited
// since its filing: the mark never stands on words no executor checked.
func TestAudit_FiledRecordOutlivesAnEdit(t *testing.T) {
	r := newFGRig(t)
	f, err := r.file(r.asked(fgParams(fgReview)))
	require.NoError(t, err)
	require.Equal(t, core.TaskApprovalProposed, f.Task.Approval.State)

	other := r.newSession(r.as("owner"), fgReview)
	title, body := "Example rewritten title", "Words no guard checked."
	at := r.clock.Now().Add(time.Minute)
	for name, patch := range map[string]store.TaskPatch{
		"title": {Title: &title}, "body": {Body: &body}, "append": {AppendBody: &body},
		"title and body": {Title: &title, Body: &body},
	} {
		_, err = store.UpdateTaskDetailed(r.ctx, r.db, f.Task.ID, patch, other, at)
		require.ErrorIs(t, err, store.ErrTaskFiledProposal, name)
		_, err = store.UpdateTaskDetailed(store.AsOwnerConsole(r.ctx), r.db, f.Task.ID, patch, "", at)
		require.ErrorIs(t, err, store.ErrTaskFiledProposal, name+", by the owner's console too")
	}
	got, err := store.TaskByID(r.ctx, r.db, f.Task.ID)
	require.NoError(t, err)
	hash, err := store.TaskContentHash(got)
	require.NoError(t, err)
	require.Equal(t, f.Hash, hash, "the proposal is still the warrant's params")
	require.Equal(t, f.Task.Filed, got.Filed)

	// The owner approves the words the guard checked; an edit then clears the
	// requester from the mark (and returns the task to proposed, FF5).
	_, err = store.ApproveTasks(store.AsOwnerConsole(r.ctx), r.db, []string{f.Task.ID},
		store.TaskApprovalDecision{Hashes: map[string]string{f.Task.ID: f.Hash}}, r.clock.Now())
	require.NoError(t, err)
	_, err = store.UpdateTaskDetailed(r.ctx, r.db, f.Task.ID, store.TaskPatch{Title: &title, Body: &body}, other, at)
	require.NoError(t, err)
	got, err = store.TaskByID(r.ctx, r.db, f.Task.ID)
	require.NoError(t, err)
	hash, err = store.TaskContentHash(got)
	require.NoError(t, err)
	require.NotEqual(t, f.Hash, hash)
	require.True(t, got.Filed.Edited())
	require.Equal(t, core.TaskFiling{Warrant: f.Task.Filed.Warrant, Via: fgLabel}, got.Filed)
	require.Equal(t, "filed via "+fgLabel+", edited since filing", got.Filed.Line())
	require.Equal(t, core.TaskApprovalProposed, got.Approval.State)
	more := "A later line."
	_, err = store.UpdateTaskDetailed(r.ctx, r.db, f.Task.ID, store.TaskPatch{AppendBody: &more}, other, at)
	require.NoError(t, err, "a mark that no longer vouches holds nothing back")

	// The warrant still filed its one task.
	filed, ok, err := store.TaskFiledFor(r.ctx, r.db, f.Task.Filed.Warrant)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, f.Task.ID, filed)
	r.refusedWith(f.Task.Filed.Warrant, store.FilingAlreadyFiled)
}

// F2, the rest of the rule: a native filing's words are editable, and the
// edit clears the requester; a change that moves no words (status, project)
// keeps the mark; a patch that closes a filed proposal may append its closing
// line, which clears the requester as any change of the words does.
func TestFileTask_EditsAndTheMark(t *testing.T) {
	r := newFGRig(t)
	at := r.clock.Now().Add(time.Minute)
	worker := r.newSession(r.as("owner"), fgTracker)

	native, err := r.file(r.asked(fgParams(fgTracker)))
	require.NoError(t, err)
	same := native.Task.Title
	res, err := store.UpdateTaskDetailed(r.ctx, r.db, native.Task.ID, store.TaskPatch{Title: &same}, worker, at)
	require.NoError(t, err)
	require.False(t, res.Task.Filed.Edited(), "resending the same words changes nothing")
	done := core.TaskDone
	res, err = store.UpdateTaskDetailed(r.ctx, r.db, native.Task.ID, store.TaskPatch{Status: &done}, worker, at)
	require.NoError(t, err)
	require.False(t, res.Task.Filed.Edited(), "a status change moves no words")
	line := "Closing note."
	res, err = store.UpdateTaskDetailed(r.ctx, r.db, native.Task.ID, store.TaskPatch{AppendBody: &line}, worker, at)
	require.NoError(t, err)
	require.True(t, res.Task.Filed.Edited())

	proposal, err := r.file(r.asked(fgParams(fgReview)))
	require.NoError(t, err)
	moved := fgTracker
	res, err = store.UpdateTaskDetailed(r.ctx, r.db, proposal.Task.ID, store.TaskPatch{ProjectSlug: &moved}, worker, at)
	require.NoError(t, err)
	require.False(t, res.Task.Filed.Edited(), "a move keeps the words")
	dropped := core.TaskDropped
	res, err = store.UpdateTaskDetailed(r.ctx, r.db, proposal.Task.ID,
		store.TaskPatch{Status: &dropped, AppendBody: &line}, worker, at)
	require.NoError(t, err, "closing a proposal may say why")
	require.True(t, res.Task.Filed.Edited())
	require.Equal(t, core.TaskDropped, res.Task.Status)
}

// F3: filed_for names the requesting session by its id, never by its name:
// the name is the requester's to choose (session_start name=...), so it
// would carry words from inside a fenced family into the open destination,
// beside the params and outside the guard's check. Neither the task, its
// line, the tasks_file answer's source nor the task.filed event carries it.
func TestAudit_FiledForCarriesRequesterChosenWords(t *testing.T) {
	r := newFGRig(t)
	id, err := core.NewID()
	require.NoError(t, err)
	now := r.clock.Now()
	require.NoError(t, store.CreateSession(r.as("owner"), r.db, core.Session{ID: id,
		Name: "sess/" + fgSecret + "-the-family-plan-in-a-name", ProjectSlug: fgHome, Status: core.SessionActive,
		CreatedAt: now, UpdatedAt: now}))
	res, err := r.svc.Request(r.as("owner"), Request{SessionID: id, Catalog: fgCatalog, Action: "file_task",
		Params: map[string]any{"project": fgTracker, "title": "Example follow-up"}, Justification: "the hub's request"})
	require.NoError(t, err)
	r.claim(res.ID)
	f, err := r.file(res.ID)
	require.NoError(t, err)
	require.NotContains(t, f.Task.Filed.For, fgSecret,
		"filed_for lands in an open project: it should name the session by id, not carry words the requester chose")
	require.Equal(t, id, f.Task.Filed.For)
	require.NotContains(t, f.Task.Filed.Line(), fgSecret)
	got, err := store.TaskByID(r.ctx, r.db, f.Task.ID)
	require.NoError(t, err)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(raw), fgSecret)
	raw, err = json.Marshal(r.eventPayloads(core.EventTaskFiled))
	require.NoError(t, err)
	require.NotContains(t, string(raw), fgSecret)
}

// F4: a claim is no standing credential. The sweep leaves a claimed warrant
// alone and only a receipt moves it, so FileTask reads the warrant's expiry
// itself: a filing at or after it is refused (expired), and the guard turns
// the request down with its receipt. Just before it, the filing goes.
func TestAudit_ClaimedWarrantFilesLongAfterItsExpiry(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	r.clock.advance(30 * 24 * time.Hour)
	r.svc.Sweep(r.ctx)
	require.True(t, r.clock.Now().After(r.warrant(id).ExpiresAt))
	require.Equal(t, store.WarrantClaimed, r.warrant(id).State, "the sweep leaves a claimed warrant alone")
	err := r.refusedWith(id, store.FilingExpired)
	require.Contains(t, err.Error(), "expired at")
	_, ok, err := store.TaskFiledFor(r.ctx, r.db, id)
	require.NoError(t, err)
	require.False(t, ok, "nothing was filed")
	_, err = r.svc.Receipt(r.as(rigGuardAcct), Receipt{ID: id, Outcome: store.WarrantOutcomeRefused, Reason: "expired"})
	require.NoError(t, err, "the guard still sends its receipt")

	// The boundary: the second before the expiry files; the expiry itself
	// does not.
	r = newFGRig(t)
	early := r.asked(fgParams(fgTracker))
	late := r.asked(fgParams(fgReview))
	r.clock.advance(r.warrant(early).ExpiresAt.Sub(r.clock.Now()) - time.Second)
	_, err = r.file(early)
	require.NoError(t, err)
	r.clock.advance(r.warrant(late).ExpiresAt.Sub(r.clock.Now()))
	r.refusedWith(late, store.FilingExpired)
}

// A task filed already answers before the expiry: an executor that filed,
// lost the answer and asks again after the warrant expired is told the task
// it filed (already_filed), never expired, so its retry is idempotent.
func TestFileTask_RetryAfterTheExpiryLearnsTheTaskItFiled(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	f, err := r.file(id)
	require.NoError(t, err)
	r.clock.advance(r.warrant(id).ExpiresAt.Sub(r.clock.Now()) + time.Hour)
	require.Equal(t, store.WarrantClaimed, r.warrant(id).State, "no receipt was sent")
	err = r.refusedWith(id, store.FilingAlreadyFiled)
	require.Contains(t, err.Error(), f.Task.ID)
}
