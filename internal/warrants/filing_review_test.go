package warrants

// DA-T7a review (task 01M9V3MQ3R4QMTH87XGJSQRQM9) of tasks_file (plan
// dispatcher-hub, DA-T2). Each test states an invariant the feature's docs
// and comments claim, and FAILS where the code does not hold it, proving one
// finding of the note "DA-T7a review". Example names only.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// access.refused for surface tasks_file must carry the reason code and ids,
// "never text" (filing.go refuseFiling). The executor's warrant argument is
// recorded verbatim, unvalidated, so a guard can write any words it read in a
// family's warrant into the global event log.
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
}

// A task's filing record says "the warrant whose params the task is", set
// once (migration 074) and shown as "filed via <label> for <session>". After
// any writer in the destination edits a proposed filed task, the record and
// the line still stand on words the guard never checked, and the owner
// approves them under the guard's label.
func TestAudit_FiledRecordOutlivesAnEdit(t *testing.T) {
	r := newFGRig(t)
	f, err := r.file(r.asked(fgParams(fgReview)))
	require.NoError(t, err)
	require.Equal(t, core.TaskApprovalProposed, f.Task.Approval.State)

	other := r.newSession(r.as("owner"), fgReview)
	title, body := "Example rewritten title", "Words no guard checked."
	_, err = store.UpdateTaskDetailed(r.ctx, r.db, f.Task.ID, store.TaskPatch{Title: &title, Body: &body}, other,
		r.clock.Now().Add(time.Minute))
	require.NoError(t, err)

	got, err := store.TaskByID(r.ctx, r.db, f.Task.ID)
	require.NoError(t, err)
	hash, err := store.TaskContentHash(got)
	require.NoError(t, err)
	if got.Filed.Set() {
		require.Equal(t, f.Hash, hash,
			"a task still marked %q must still be its warrant's params (task.filed hash), or lose the mark", got.Filed.Line())
	}
}

// filed_for is "the requesting session, Seamless-verified, never an argument"
// (core.TaskFiling). It is the session's name, which the requester chooses
// freely (session_start name=...): words from inside a fenced family that
// land in the open destination beside the params, outside the params the
// guard is told to check.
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
}

// A claimed filing warrant never expires and the owner cannot revoke it (only
// a receipt moves a claimed warrant; ExpireWarrantsFrom skips claimed ones),
// and FileTask reads no expiry: without file_tasks.under, a claim is a
// credential to file that task at any later time.
func TestAudit_ClaimedWarrantFilesLongAfterItsExpiry(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	r.clock.advance(30 * 24 * time.Hour)
	r.svc.Sweep(r.ctx)
	require.True(t, r.clock.Now().After(r.warrant(id).ExpiresAt))
	_, err := r.file(id)
	require.Error(t, err, "a filing a month after the warrant's expiry should be refused")
}
