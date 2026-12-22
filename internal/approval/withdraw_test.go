package approval

// Withdrawing a request (withdraw.go): only the agent that filed one takes it
// back, only while it waits, and it leaves the owner's queue as withdrawn --
// not denied, and never hiding a denial before it.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// as is ctx speaking for the owner's agent whose kernel chain is chain.
func (f *reqFixture) as(t *testing.T, chain ...access.ProcessToken) context.Context {
	t.Helper()
	return access.WithView(context.Background(), f.view(t, chain...))
}

func (f *reqFixture) pendingIDs(t *testing.T) []string {
	t.Helper()
	facts, err := f.svc.Pending(context.Background())
	require.NoError(t, err)
	ids := []string{}
	for _, p := range facts {
		ids = append(ids, p.ID)
	}
	return ids
}

func TestWithdraw_TheFilerTakesItsRequestBack(t *testing.T) {
	f := newReqFixture(t)
	ctx := context.Background()
	sess := f.session(t, "cc/ops", "/work/ops", agent)
	refusal := RequestInput{Project: lockFin, View: f.view(t, bridge, agent, shell), SessionID: sess, Via: ViaRefusal}
	a, err := f.svc.Request(ctx, refusal)
	require.NoError(t, err)
	kept := f.request(t, lockLeg, sess, bridge, agent, shell)
	require.Len(t, f.pendingIDs(t), 2)

	// The short id in any case, from the agent's shell, which names its agent
	// process and no session.
	f.now = f.now.Add(time.Minute)
	got, err := f.svc.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: " " + strings.ToLower(ShortID(a.ID)) + " ", AgentProcess: agent.AgentID()})
	require.NoError(t, err)
	require.Equal(t, a.ID, got.ID)
	require.Equal(t, store.ApprovalWithdrawn, got.Status)
	require.NotNil(t, got.DecidedAt)
	require.True(t, f.now.Equal(*got.DecidedAt), "%s", got.DecidedAt)
	require.Empty(t, got.DecidedBy, "nobody decided it")
	require.Equal(t, []string{kept.ID}, f.pendingIDs(t), "it left the owner's queue, and only it")

	evs := f.eventsOf(t, core.EventAccessWithdrawn)
	require.Len(t, evs, 1)
	require.Equal(t, a.ID, evs[0].ItemID)
	require.Equal(t, sess, evs[0].SessionID)
	require.Equal(t, lockFin, evs[0].ProjectSlug)
	require.Equal(t, map[string]any{"kind": store.AccessKindRequest}, evs[0].Payload)
	require.Empty(t, f.eventsOf(t, core.EventAccessDenied))

	// The owner decides nothing about it any more, and its short id still says
	// what became of it.
	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	_, err = f.svc.Approve(ctx, Decision{ID: a.ID, Duration: ForSession, Digest: facts.Digest, Proof: Proof{Kind: ProofDaemon}})
	require.ErrorIs(t, err, store.ErrApprovalNotPending)
	require.ErrorIs(t, f.svc.Deny(ctx, a.ID, "owner"), store.ErrApprovalNotPending)
	named, err := f.svc.Resolve(ctx, ShortID(a.ID))
	require.NoError(t, err)
	require.Equal(t, store.ApprovalWithdrawn, named.Status)

	// What files a request is unchanged: the next refused call files a new one.
	again, err := f.svc.Request(ctx, refusal)
	require.NoError(t, err)
	require.NotEqual(t, a.ID, again.ID)
	require.Equal(t, store.ApprovalPending, again.Status)
}

// Everyone but the filer is refused in the words an id nobody holds gets, and
// the request keeps waiting.
func TestWithdraw_RefusedToEveryoneElse(t *testing.T) {
	f := newReqFixture(t)
	sess := f.session(t, "cc/ops", "/work/ops", agent)
	f.session(t, "cc/b", "/work/ops", other)
	a := f.request(t, lockFin, sess, bridge, agent, shell)
	unknown := func(ref string) string {
		msg, ok := WithdrawRefusal(ref, ErrNotAsker)
		require.True(t, ok)
		return msg
	}

	for name, tc := range map[string]struct {
		ctx  context.Context
		in   WithdrawInput
		want error
	}{
		"another agent": {f.as(t, otherBr, other, shell), WithdrawInput{AgentProcess: other.AgentID()}, ErrNotAsker},
		"an agent the filer started": {f.as(t, otherBr, other, agent, shell),
			WithdrawInput{AgentProcess: other.AgentID()}, ErrNotAsker},
		"another agent naming the filer's session": {f.as(t, otherBr, other, shell),
			WithdrawInput{SessionID: sess, AgentProcess: other.AgentID()}, ErrAnchorNotInChain},
		"another agent claiming the filer's process": {f.as(t, otherBr, other, shell),
			WithdrawInput{AgentProcess: agent.AgentID()}, ErrAnchorNotInChain},
		"no agent named":        {f.as(t, bridge, shell), WithdrawInput{}, ErrNoAnchor},
		"no verified process":   {context.Background(), WithdrawInput{AgentProcess: agent.AgentID()}, ErrNoProcess},
		"a chain of no process": {f.as(t), WithdrawInput{AgentProcess: agent.AgentID()}, ErrNoProcess},
	} {
		t.Run(name, func(t *testing.T) {
			tc.in.Ref = a.ID
			_, err := f.svc.Withdraw(tc.ctx, tc.in)
			require.ErrorIs(t, err, tc.want)
			msg, ok := WithdrawRefusal(a.ID, err)
			require.True(t, ok, "%v", err)
			require.Contains(t, msg, "only the agent that filed a request can withdraw it")
			require.NotContains(t, msg, lockFin, "it names nothing of the request")
			if errors.Is(tc.want, ErrNotAsker) {
				require.Equal(t, unknown(a.ID), msg, "the same words as an id nobody holds")
			}
		})
	}
	require.Equal(t, []string{a.ID}, f.pendingIDs(t))
	require.Empty(t, f.eventsOf(t, core.EventAccessWithdrawn))

	_, err := f.svc.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: "R-0000", AgentProcess: agent.AgentID()})
	require.ErrorIs(t, err, ErrNotAsker)
}

// Once the owner answered, or the wait ran out, there is nothing to take back,
// and the refusal says what became of the request.
func TestWithdraw_RefusedOnceAnswered(t *testing.T) {
	for name, tc := range map[string]struct {
		settle func(t *testing.T, f *reqFixture, id string)
		want   string
	}{
		store.ApprovalApproved: {func(t *testing.T, f *reqFixture, id string) { f.approveDaemon(t, id, For1h) }, "was already approved"},
		store.ApprovalDenied: {func(t *testing.T, f *reqFixture, id string) {
			require.NoError(t, f.svc.Deny(context.Background(), id, "owner"))
		}, "was already denied"},
		store.ApprovalExpired: {func(_ *testing.T, f *reqFixture, _ string) { f.now = f.now.Add(RequestTTL) }, "already expired"},
		store.ApprovalWithdrawn: {func(t *testing.T, f *reqFixture, id string) {
			_, err := f.svc.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: id, AgentProcess: agent.AgentID()})
			require.NoError(t, err)
		}, "was already withdrawn"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReqFixture(t)
			sess := f.session(t, "cc/ops", "/work/ops", agent)
			a := f.request(t, lockFin, sess, bridge, agent, shell)
			tc.settle(t, f, a.ID)
			before, err := store.AccessApprovalByID(context.Background(), f.db, a.ID)
			require.NoError(t, err)
			events := len(f.eventsOf(t, core.EventAccessWithdrawn))

			_, err = f.svc.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: ShortID(a.ID), AgentProcess: agent.AgentID()})
			require.ErrorIs(t, err, store.ErrApprovalNotPending)
			var settled *SettledError
			require.ErrorAs(t, err, &settled)
			require.Equal(t, name, settled.Status)
			msg, ok := WithdrawRefusal(ShortID(a.ID), err)
			require.True(t, ok)
			require.Equal(t, ShortID(a.ID)+" "+tc.want+": only a request still waiting for the owner can be withdrawn", msg)

			after, err := store.AccessApprovalByID(context.Background(), f.db, a.ID)
			require.NoError(t, err)
			require.Equal(t, before, after, "the answer stands")
			require.Len(t, f.eventsOf(t, core.EventAccessWithdrawn), events)
		})
	}
}

// An agent cannot lift the owner's denial by asking again and taking that
// back: the denial before a withdrawn request still holds a refusal back.
func TestWithdraw_HidesNoDenialBeforeIt(t *testing.T) {
	t.Run("a lock's request", func(t *testing.T) {
		f := newReqFixture(t)
		ctx := context.Background()
		sess := f.session(t, "cc/ops", "/work/ops", agent)
		refusal := RequestInput{Project: lockFin, View: f.view(t, bridge, agent, shell), SessionID: sess, Via: ViaRefusal}
		denied := f.request(t, lockFin, sess, bridge, agent, shell)
		require.NoError(t, f.svc.Deny(ctx, denied.ID, "owner"))
		f.now = f.now.Add(time.Minute)
		asked := f.request(t, lockFin, sess, bridge, agent, shell)
		require.NotEqual(t, denied.ID, asked.ID)
		_, err := f.svc.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: asked.ID, SessionID: sess})
		require.NoError(t, err)

		_, err = f.svc.Request(ctx, refusal)
		var de *DeniedError
		require.ErrorAs(t, err, &de)
		require.Equal(t, denied.ID, de.Request.ID)
		require.Empty(t, f.pendingIDs(t))
	})
	t.Run("a grant or move request", func(t *testing.T) {
		f := newGrantFixture(t)
		g := f.advisory()
		ctx := context.Background()
		ops := f.sessionIn(t, openOps, "cc/ops")
		denied, err := g.RequestGrant(ctx, GrantInput{Project: confHR, SessionID: ops, Via: ViaRefusal})
		require.NoError(t, err)
		require.NoError(t, g.Deny(ctx, denied.ID, "owner"))
		f.now = f.now.Add(time.Minute)
		asked, err := g.RequestGrant(ctx, GrantInput{Project: confHR, SessionID: ops, Via: ViaRequest})
		require.NoError(t, err)
		_, err = g.Withdraw(ctx, WithdrawInput{Ref: asked.ID, SessionID: ops})
		require.NoError(t, err)
		_, err = g.RequestGrant(ctx, GrantInput{Project: confHR, SessionID: ops, Via: ViaRefusal})
		var de *DeniedError
		require.ErrorAs(t, err, &de)
		require.Equal(t, denied.ID, de.Request.ID)
	})
}

// The filing session is still the filer once it runs in a new process: its
// hook stamped it there, and the kernel names that process.
func TestWithdraw_ASessionResumedInANewProcess(t *testing.T) {
	f := newReqFixture(t)
	sess := f.session(t, "cc/ops", "/work/ops", agent)
	a := f.request(t, lockFin, sess, bridge, agent, shell)
	require.NoError(t, store.SetSessionAgentProcess(context.Background(), f.db, sess, other.AgentID()))
	got, err := f.svc.Withdraw(f.as(t, otherBr, other, shell), WithdrawInput{Ref: a.ID, AgentProcess: other.AgentID()})
	require.NoError(t, err)
	require.Equal(t, store.ApprovalWithdrawn, got.Status)
}

// A session nothing stamped is only a claim: naming it is no way to another
// agent's request.
func TestWithdraw_AnUnstampedSessionIsNoProof(t *testing.T) {
	f := newReqFixture(t)
	ctx := context.Background()
	sess := f.sessionIn(t, openOps, "cc/unstamped")
	a, err := f.svc.Request(ctx, RequestInput{Project: lockFin, View: f.view(t, bridge, agent, shell), SessionID: sess,
		AgentProcess: agent.AgentID()})
	require.NoError(t, err)
	require.Equal(t, sess, a.SessionID)
	_, err = f.svc.Withdraw(f.as(t, otherBr, other, shell), WithdrawInput{Ref: a.ID, SessionID: sess, AgentProcess: other.AgentID()})
	require.ErrorIs(t, err, ErrNotAsker)
	_, err = f.svc.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: a.ID, SessionID: sess, AgentProcess: agent.AgentID()})
	require.NoError(t, err)
}

// A short id is looked up among the caller's own requests alone: one another
// agent's request shares neither blocks it nor is told of, and one two of its
// own share asks for the full id.
func TestWithdraw_AShortIDNamesOnlyTheCallersOwn(t *testing.T) {
	f := newReqFixture(t)
	mine := f.session(t, "cc/ops", "/work/ops", agent)
	theirs := f.session(t, "cc/b", "/work/ops", other)
	rename := func(id, to string) {
		t.Helper()
		_, err := f.db.Exec(`UPDATE access_approvals SET id = ? WHERE id = ?`, to, id)
		require.NoError(t, err)
	}
	const fin, leg, foreign = "01M9EFN1MSZZGV2BKP5H4B0KP0", "01M9EFN1MSZZGV2BKP5H4C0KP0", "01M9EFN1MSZZGV2BKP5H4D0KP0"
	rename(f.request(t, lockFin, mine, bridge, agent, shell).ID, fin)
	rename(f.request(t, lockLeg, mine, bridge, agent, shell).ID, leg)
	rename(f.request(t, lockFin, theirs, otherBr, other, shell).ID, foreign)
	in := func(ref string) WithdrawInput { return WithdrawInput{Ref: ref, AgentProcess: agent.AgentID()} }

	_, err := f.svc.Withdraw(f.as(t, bridge, agent, shell), in("R-0KP0"))
	require.ErrorIs(t, err, store.ErrInvalidAccessRequest)
	msg, ok := WithdrawRefusal("R-0KP0", err)
	require.True(t, ok)
	require.Equal(t, `nothing was withdrawn: "R-0KP0" names 2 of this agent's requests: use the full id`, msg)

	_, err = f.svc.Withdraw(f.as(t, bridge, agent, shell), in(leg))
	require.NoError(t, err)
	got, err := f.svc.Withdraw(f.as(t, bridge, agent, shell), in("R-0KP0"))
	require.NoError(t, err, "one of its own still waits, whatever else carries the short id")
	require.Equal(t, fin, got.ID)
	require.Equal(t, []string{foreign}, f.pendingIDs(t))
}

// Grants and moves under peer_auth are withdrawn the same way, through either
// service.
func TestWithdraw_AGrantOrMoveUnderPeerAuth(t *testing.T) {
	f := newGrantFixture(t)
	g := NewGrants(GrantsConfig{Approvals: f.svc})
	sess := f.session(t, "cc/ops", "/work/ops", agent)
	ctx := f.as(t, bridge, agent, shell)
	move, err := g.RequestGrant(ctx, GrantInput{Project: confHR, SessionID: sess, Via: ViaRefusal})
	require.NoError(t, err)
	require.Equal(t, store.AccessKindMove, move.Kind)
	_, err = g.Withdraw(f.as(t, otherBr, other, shell), WithdrawInput{Ref: move.ID, AgentProcess: other.AgentID()})
	require.ErrorIs(t, err, ErrNotAsker)
	got, err := g.Withdraw(ctx, WithdrawInput{Ref: move.ID, AgentProcess: agent.AgentID()})
	require.NoError(t, err)
	require.Equal(t, store.ApprovalWithdrawn, got.Status)
	require.Equal(t, map[string]any{"kind": store.AccessKindMove}, f.eventsOf(t, core.EventAccessWithdrawn)[0].Payload)
}

// Without peer_auth the filer is the conversation, whichever of its sessions
// asks, or the session of a client that names none.
func TestWithdraw_AdvisoryTierIsTheConversation(t *testing.T) {
	f := newKindFixture(t)
	g := f.advisory()
	ctx := context.Background()
	ops := f.conversation(t, openOps, "conv-1", agent)
	linked := f.link(t, openOps, "conv-1")
	stranger := f.conversation(t, openOps, "conv-2", other)
	plain := f.sessionIn(t, openOps, "cc/plain")
	plainOther := f.sessionIn(t, openOps, "cc/plain-other")

	a, err := g.RequestGrant(ctx, GrantInput{Project: lockFin, SessionID: ops, Via: ViaRefusal})
	require.NoError(t, err)
	b, err := g.RequestGrant(ctx, GrantInput{Project: lockFin, SessionID: plain, Via: ViaRefusal})
	require.NoError(t, err)

	for _, sessionID := range []string{stranger, plain, plainOther} {
		_, err = g.Withdraw(ctx, WithdrawInput{Ref: a.ID, SessionID: sessionID})
		require.ErrorIs(t, err, ErrNotAsker)
	}
	_, err = g.Withdraw(ctx, WithdrawInput{Ref: b.ID, SessionID: plainOther})
	require.ErrorIs(t, err, ErrNotAsker)
	_, err = g.Withdraw(ctx, WithdrawInput{Ref: a.ID})
	require.ErrorIs(t, err, ErrNoSession, "the bearer key alone names no agent")
	pending, err := g.Pending(ctx)
	require.NoError(t, err)
	require.Len(t, pending, 2)

	_, err = g.Withdraw(ctx, WithdrawInput{Ref: a.ID, SessionID: linked})
	require.NoError(t, err)
	_, err = g.Withdraw(ctx, WithdrawInput{Ref: ShortID(b.ID), SessionID: plain})
	require.NoError(t, err)
	pending, err = g.Pending(ctx)
	require.NoError(t, err)
	require.Empty(t, pending)
}

// An agent tab of a restricted account withdraws its own request, and nobody
// else's; another tab, and the owner's agents, do not withdraw the tab's.
func TestWithdraw_ATabWithdrawsItsOwn(t *testing.T) {
	f := newTabFixture(t)
	sess := f.tab(t, "tab1", tabAgent)
	f.tab(t, "tab2", tabOther)
	owner := f.session(t, "cc/ops", "/work/ops", agent)
	a, err := f.ask(t, tabVault, sess, ViaRefusal, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	owned := f.request(t, lockFin, owner, bridge, agent, shell)
	tabCtx := access.WithView(context.Background(), f.tabView(t, tabBridge, tabAgent, shell))

	_, err = f.grants.Withdraw(access.WithView(context.Background(), f.tabView(t, tabOthBr, tabOther, shell)),
		WithdrawInput{Ref: a.ID, AgentProcess: tabOther.AgentID()})
	require.ErrorIs(t, err, ErrNotAsker, "another tab of the account")
	_, err = f.grants.Withdraw(f.as(t, bridge, agent, shell), WithdrawInput{Ref: a.ID, AgentProcess: agent.AgentID()})
	require.ErrorIs(t, err, ErrNotAsker, "the owner's agent")
	_, err = f.grants.Withdraw(tabCtx, WithdrawInput{Ref: owned.ID, AgentProcess: tabAgent.AgentID()})
	require.ErrorIs(t, err, ErrNotAsker, "the tab, of the owner's agent's request")

	got, err := f.grants.Withdraw(tabCtx, WithdrawInput{Ref: a.ID, AgentProcess: tabAgent.AgentID()})
	require.NoError(t, err)
	require.Equal(t, store.ApprovalWithdrawn, got.Status)
	require.Equal(t, tabAcct, got.Account)
	require.Equal(t, []string{owned.ID}, f.pendingIDs(t))
}
