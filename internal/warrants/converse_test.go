package warrants

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A tab that heard a converse conversation (access.Grants.ConverseHeard: a
// restricted entry's converse list let it talk with a project and nothing
// else) requests no warrant, in any catalog, and has nothing filed for a
// warrant it asked before: the filing judges the requesting session's label
// at filing time. Example names only, over the filing rig.

// hearConverse makes session, working in home, hear a converse conversation
// into project, opened with a session of the owner's there.
func (r *fgRig) hearConverse(session, home, project string) {
	r.t.Helper()
	now := r.clock.Now()
	counterpart := r.newSession(r.as("owner"), project)
	limits := store.BoardConversationLimits{MaxMessages: 20, MaxBytes: 4096, MaxTextBytes: 512}
	c, filed, err := store.RequestBoardConversation(r.ctx, r.db, store.BoardConversationRequest{Project: project,
		Duration: "1h", Requester: store.BoardConversationParty{Session: session, Home: home}, TTL: time.Minute,
		Reach: store.BoardConversationReachConverse}, now)
	require.NoError(r.t, err)
	require.True(r.t, filed)
	party, err := store.BoardConversationCounterpart(r.ctx, r.db, c, counterpart)
	require.NoError(r.t, err)
	hash, err := store.BoardConversationOpenHash(c, party, "1h", false, limits)
	require.NoError(r.t, err)
	_, err = store.OpenBoardConversation(r.ctx, r.db, c.ID, store.BoardConversationDecision{Counterpart: counterpart,
		Duration: "1h", Length: time.Hour, Limits: limits, Proof: "daemon", By: "daemon-account", Hash: hash}, now)
	require.NoError(r.t, err)
	h, err := store.HolderOfSession(session)
	require.NoError(r.t, err)
	require.NoError(r.t, store.RecordHeldDelivery(r.ctx, r.db, store.HeldDelivery{Holders: []store.Holder{h},
		Entries: []string{project}, Via: store.HeldViaConversation, Ref: c.ID, SessionID: session}, now))
}

func TestRequest_ConverseHeardTabRequestsNoWarrant(t *testing.T) {
	r := newFGRig(t)
	r.ask(fgParams(fgTracker)) // before it heard anything
	r.hearConverse(r.home, fgHome, fgVault)

	before := len(r.refusedPayloads())
	for _, action := range []string{"file_task", "other_action"} {
		_, err := r.svc.Request(r.as("owner"), Request{SessionID: r.home, Catalog: fgCatalog, Action: action,
			Params: fgParams(fgTracker), Justification: "after the conversation"})
		require.ErrorIs(t, err, ErrConverseConfined, action)
	}
	got := r.refusedPayloads()
	require.Len(t, got, before+1, "an access.refused, coalesced per session and reason")
	require.Equal(t, RefusedConverse, got[len(got)-1]["reason"], "a code of its own, not an unlisted requester's")

	// The request's own clearance confines too, whichever session it names.
	g, err := store.SessionClearance(r.ctx, r.db, r.home, r.clock.Now())
	require.NoError(t, err)
	other := r.newSession(r.as("owner"), fgHome)
	_, err = r.svc.Request(access.WithGrants(r.as("owner"), g), Request{SessionID: other, Catalog: fgCatalog,
		Action: "file_task", Params: fgParams(fgTracker), Justification: "from another session"})
	require.ErrorIs(t, err, ErrConverseConfined)

	// Another session, which heard nothing, still asks.
	res, err := r.svc.Request(r.as("owner"), Request{SessionID: other, Catalog: fgCatalog, Action: "file_task",
		Params: fgParams(fgTracker), Justification: "a new tab"})
	require.NoError(t, err)
	require.NotEmpty(t, res.ID)
}

// A warrant asked and claimed before its requesting session heard a converse
// conversation is refused at filing, with the converse code, and files no
// task.
func TestFileTask_ConverseHeardSinceTheRequestFilesNothing(t *testing.T) {
	r := newFGRig(t)
	id := r.asked(fgParams(fgTracker))
	r.hearConverse(r.home, fgHome, fgVault)
	r.refusedWith(id, store.FilingConverse)
	require.Empty(t, r.eventPayloads(core.EventTaskFiled))
	tasks, err := store.ListTasksForPlan(r.ctx, r.db, fgTracker, "", fgPlan)
	require.NoError(t, err)
	require.Empty(t, tasks)
}
