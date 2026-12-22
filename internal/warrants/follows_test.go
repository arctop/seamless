package warrants

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

// followRig is a rig with the owner's agents at work in both projects: one
// session at home in the confidential project and one in the open one, both
// the requester "owner", as every agent of the owner's account is.
type followRig struct {
	*rig
	ownerFenced string
}

func newFollowRig(t *testing.T) *followRig {
	t.Helper()
	r := newRig(t, func(w *config.Warrants) { w.Executors[0].ClearedFor = []string{rigProject, rigFenced} })
	return &followRig{rig: r, ownerFenced: r.newSession(r.as("owner"), rigFenced)}
}

// file files req from session as account and returns the stored warrant.
func (r *followRig) file(account, session string, req Request) store.Warrant {
	r.t.Helper()
	req.SessionID = session
	res, err := r.svc.Request(r.as(account), req)
	require.NoError(r.t, err)
	return r.warrant(res.ID)
}

// listed is the ids account's list answers from session.
func (r *followRig) listed(account, session string) []string {
	r.t.Helper()
	views, err := r.svc.List(r.as(account), ListRequest{SessionID: session})
	require.NoError(r.t, err)
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.Warrant.ID)
	}
	return ids
}

func (r *followRig) count() int {
	r.t.Helper()
	var n int
	require.NoError(r.t, r.db.QueryRowContext(r.ctx, `SELECT COUNT(*) FROM warrants`).Scan(&n))
	return n
}

// A warrant filed from a session in a confidential project is the account's
// sessions' there, and of those that may read it: the account's session in
// an open project neither lists it, nor reads it by id, nor withdraws it,
// nor changes it, and nothing is written by the attempt. The session that
// filed it keeps all four.
func TestFollows_AWarrantStaysInItsProject(t *testing.T) {
	r := newFollowRig(t)
	const account = "owner"
	outside, inside := r.owner, r.ownerFenced
	req := r.mergeChange()
	req.Justification = "words written in the fenced project"
	w := r.file(account, inside, req)
	require.Equal(t, rigFenced, w.Project)
	require.Equal(t, store.WarrantRequested, w.State)
	require.Contains(t, string(w.Canonical), "words written in the fenced project")
	events := len(r.eventKinds("warrant."))
	rows := r.count()

	// The account's session in the open project, and a call from no
	// session at all: not listed, not read by id.
	for _, session := range []string{outside, ""} {
		require.NotContains(t, r.listed(account, session), w.ID, "session %q", session)
		_, err := r.svc.List(r.as(account), ListRequest{SessionID: session, ID: w.ID})
		require.ErrorIs(t, err, ErrNotFound, "session %q", session)

		// Withdraw answers as for a warrant that does not exist.
		_, err = r.svc.Withdraw(r.as(account), session, w.ID)
		require.ErrorIs(t, err, ErrNotFound, "session %q", session)
		_, none := r.svc.Withdraw(r.as(account), session, "01M99AG755W5MAGJSTJA26GZT6")
		require.Equal(t, strings.ReplaceAll(none.Error(), "01M99AG755W5MAGJSTJA26GZT6", w.ID), err.Error())
	}

	// A change of it from the open project is refused, and files nothing.
	change := r.mergeChange()
	change.SessionID, change.Replaces = outside, w.ID
	_, err := r.svc.Request(r.as(account), change)
	require.ErrorIs(t, err, ErrNotFound)

	got := r.warrant(w.ID)
	require.Equal(t, store.WarrantRequested, got.State, "nothing was withdrawn or superseded")
	require.Equal(t, w.UpdatedAt, got.UpdatedAt)
	require.Equal(t, rows, r.count(), "no warrant was filed")
	require.Len(t, r.eventKinds("warrant."), events, "no warrant event was recorded")
	transitions, err := store.WarrantTransitionsOf(r.ctx, r.db, w.ID)
	require.NoError(t, err)
	require.Len(t, transitions, 1, "only its filing")

	// The session that filed it follows it: listed, read by id with its
	// text, changed, and withdrawn.
	require.Contains(t, r.listed(account, inside), w.ID)
	views, err := r.svc.List(r.as(account), ListRequest{SessionID: inside, ID: w.ID})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Contains(t, string(views[0].Warrant.Canonical), "words written in the fenced project")

	change.SessionID = inside
	next, err := r.svc.Request(r.as(account), change)
	require.NoError(t, err)
	require.Equal(t, w.ID, next.Replaces)
	require.Equal(t, store.WarrantSuperseded, r.warrant(w.ID).State)
	out, err := r.svc.Withdraw(r.as(account), inside, next.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantWithdrawn, out.State)
}

// A restricted account's sessions share its requester name as the owner's
// agents share theirs: its session in the open project does not list,
// withdraw or change a warrant of its own stored in a confidential one.
func TestFollows_ARestrictedAccountsSessionsAreHeldApart(t *testing.T) {
	r := newFollowRig(t)
	w := r.file(rigDispatcher, r.fenced, r.mergeChange())
	require.Equal(t, rigFenced, w.Project)
	require.NotContains(t, r.listed(rigDispatcher, r.session), w.ID)
	_, err := r.svc.List(r.as(rigDispatcher), ListRequest{SessionID: r.session, ID: w.ID})
	require.ErrorIs(t, err, ErrNotFound)
	_, err = r.svc.Withdraw(r.as(rigDispatcher), r.session, w.ID)
	require.ErrorIs(t, err, ErrNotFound)
	change := r.mergeChange()
	change.Replaces = w.ID
	_, err = r.svc.Request(r.as(rigDispatcher), change)
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, store.WarrantRequested, r.warrant(w.ID).State)

	// The account's reach has the first word (store.CanRead): this rig's
	// account is a bare one, which reaches no fenced project, so the read
	// is refused to its session there as well. An account whose reach holds
	// the project follows from it as the owner's agents do
	// (TestFollows_AWarrantStaysInItsProject).
	require.NotContains(t, r.listed(rigDispatcher, r.fenced), w.ID)
	v, err := r.svc.Get(r.as("owner"), w.ID)
	require.NoError(t, err, "it still waits for the owner")
	require.Equal(t, store.WarrantRequested, v.Warrant.State)
}

// Who else still sees what they saw: the executor its cleared and addressed
// warrants whatever their project, the owner's console any warrant, and
// another account none.
func TestFollows_ExecutorAndConsoleSeeAsBefore(t *testing.T) {
	r := newFollowRig(t)
	auto := r.file("owner", r.ownerFenced, r.createChange("opened from the fenced project"))
	signed := r.file("owner", r.ownerFenced, r.mergeChange())
	require.True(t, auto.Cleared)

	views, err := r.svc.List(r.as(rigExecAcct), ListRequest{})
	require.NoError(t, err)
	ids := []string{}
	for _, v := range views {
		ids = append(ids, v.Warrant.ID)
	}
	require.ElementsMatch(t, []string{auto.ID, signed.ID}, ids, "the executor's list does not ask the project")
	one, err := r.svc.List(r.as(rigExecAcct), ListRequest{ID: auto.ID})
	require.NoError(t, err)
	require.Len(t, one, 1)
	_, err = r.svc.Claim(r.as(rigExecAcct), auto.ID, auto.Hash)
	require.NoError(t, err)

	for _, id := range []string{auto.ID, signed.ID} {
		v, err := r.svc.Get(r.as("owner"), id)
		require.NoError(t, err, "the console reads any warrant")
		require.Equal(t, rigFenced, v.Warrant.Project)
	}

	// Another account's requester sees neither, from either project.
	require.Empty(t, r.listed(rigDispatcher, r.session))
	require.Empty(t, r.listed(rigDispatcher, r.fenced))
	_, err = r.svc.Withdraw(r.as(rigDispatcher), r.fenced, signed.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

// A requester follows its warrant from wherever it may read the warrant's
// project. A warrant filed in an open project is still the account's
// everywhere a session may read that project: from the open project itself,
// from a call with no session, and from a session in a confidential project
// (which reads open ones). A second session of the account in the fenced
// project follows what the first filed there.
func TestFollows_FromWhereTheProjectIsRead(t *testing.T) {
	r := newFollowRig(t)
	open := r.file("owner", r.owner, r.mergeChange())
	require.Equal(t, rigProject, open.Project)
	for _, session := range []string{r.owner, "", r.ownerFenced} {
		require.Contains(t, r.listed("owner", session), open.ID, "session %q", session)
	}
	out, err := r.svc.Withdraw(r.as("owner"), r.ownerFenced, open.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantWithdrawn, out.State)

	// No session named, as a client that binds to nothing: an open
	// project's warrant is withdrawn as before.
	again := r.file("owner", r.owner, r.mergeChange())
	out, err = r.svc.Withdraw(r.as("owner"), "", again.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantWithdrawn, out.State)

	fenced := r.file("owner", r.ownerFenced, r.mergeChange())
	peer := r.newSession(r.as("owner"), rigFenced)
	require.Contains(t, r.listed("owner", peer), fenced.ID)
	out, err = r.svc.Withdraw(r.as("owner"), peer, fenced.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantWithdrawn, out.State)

	// A sealed project reads nothing outside itself, so a session there
	// follows only what was filed there.
	const sealed = "example-sealed"
	_, err = store.EnsureProject(r.ctx, r.db, sealed, sealed)
	require.NoError(t, err)
	require.NoError(t, store.SetProjectIsolation(r.ctx, r.db, sealed, core.IsolationSealed))
	inSealed := r.newSession(r.as("owner"), sealed)
	third := r.file("owner", r.owner, r.mergeChange())
	require.NotContains(t, r.listed("owner", inSealed), third.ID)
	_, err = r.svc.Withdraw(r.as("owner"), inSealed, third.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

// A session that filed a warrant in a fenced project and then moved to an
// open one no longer follows it from there: its warrant stays where it was
// filed, waits for the owner as before, and is the session's again once it
// works in a project that may read it.
func TestFollows_ASessionThatMovedOn(t *testing.T) {
	r := newFollowRig(t)
	w := r.file("owner", r.ownerFenced, r.mergeChange())
	move := func(project string) {
		_, err := r.db.ExecContext(r.ctx, `UPDATE sessions SET project_slug = ? WHERE id = ?`, project, r.ownerFenced)
		require.NoError(t, err)
	}
	move(rigProject)
	require.NotContains(t, r.listed("owner", r.ownerFenced), w.ID)
	_, err := r.svc.Withdraw(r.as("owner"), r.ownerFenced, w.ID)
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, store.WarrantRequested, r.warrant(w.ID).State)
	v, err := r.svc.Get(r.as("owner"), w.ID)
	require.NoError(t, err, "the owner still reads and decides it")
	require.Equal(t, store.WarrantRequested, v.Warrant.State)

	move(rigFenced)
	require.Contains(t, r.listed("owner", r.ownerFenced), w.ID)
	out, err := r.svc.Withdraw(r.as("owner"), r.ownerFenced, w.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantWithdrawn, out.State)
}

// A scope warrant is shared by the requesters of its action, and by one
// account's sessions, only where the session may read its project.
func TestFollows_ScopeWarrantSharedWhereRead(t *testing.T) {
	r := newFollowRig(t)
	scope := Request{Catalog: rigCatalog, Action: "work_scope", Params: map[string]any{},
		Scope: &warrant.Scope{Accounts: []string{rigDispatcher}, Projects: []string{rigProject}, SessionBudget: 3,
			RenewalPeriodS: 3600}, Justification: "a night's work"}
	w := r.file("owner", r.ownerFenced, scope)
	require.Equal(t, warrant.KindScope, w.Kind)
	require.Contains(t, r.listed("owner", r.ownerFenced), w.ID)
	require.NotContains(t, r.listed("owner", r.owner), w.ID, "the same account, from the open project")
	require.NotContains(t, r.listed(rigDispatcher, r.session), w.ID, "another requester of the action, from the open project")

	for _, who := range []struct{ account, session string }{{"owner", r.owner}, {rigDispatcher, r.session}} {
		change := scope
		change.SessionID, change.Replaces = who.session, w.ID
		_, err := r.svc.Request(r.as(who.account), change)
		require.ErrorIs(t, err, ErrNotFound, who.account)
	}
	require.Equal(t, store.WarrantRequested, r.warrant(w.ID).State)

	// In an open project it is shared as before.
	shared := r.file(rigDispatcher, r.session, scope)
	require.Contains(t, r.listed("owner", r.owner), shared.ID)
	require.Contains(t, r.listed(rigDispatcher, r.session), shared.ID)
}
