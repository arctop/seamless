package approval

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// A restricted entry's converse list at the approval layer: a conversation
// into a listed project and nothing else of it. The request is filed with
// converse's reach, offers session, 1h and 2h with 1h preselected, caps at
// two hours, offers no release, is opened only with a session of the owner's
// own account and only by the owner's own proof each time, and a tab that
// heard one asks for no conversation into any other project. Generic names
// only, over the tab grants fixture (tab_test.go).

// newConverseFixture is the tab fixture with the account's entry listing
// tabAudit (a sealed compartment), tabLedger (a standalone confidential
// project) and tabOpen (an open one) under converse, and tabVault under
// control.
func newConverseFixture(t *testing.T) *tabFixture {
	t.Helper()
	f := newTabFixture(t)
	tp, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", ForceLocked: []string{lockFin, lockLeg, tabLegal},
		Restricted: []config.RestrictedAccount{{Account: tabAcct, Family: tabFamily, Control: []string{tabVault},
			Converse: []string{tabAudit, tabLedger, tabOpen}}},
	}, func(n string) (access.Account, error) {
		switch n {
		case "owner":
			return access.Account{UID: 501, Name: "owner"}, nil
		case tabAcct:
			return access.Account{UID: tabUID, Name: tabAcct}, nil
		}
		return access.Account{}, fmt.Errorf("no %s", n)
	})
	require.NoError(t, err)
	f.tp = tp
	f.svc.cfg.BoardConversationLimits = store.BoardConversationLimits{MaxMessages: 200, MaxBytes: 262144, MaxTextBytes: 4096}
	return f
}

// converse asks, as the tab of chain, for a conversation into project.
func (f *tabFixture) converse(t *testing.T, ctx context.Context, project, sessionID, duration string,
	chain ...access.ProcessToken) (store.BoardConversation, error) {
	t.Helper()
	c, _, err := f.svc.RequestConversation(access.WithView(ctx, f.tabView(t, chain...)), ConversationInput{
		SessionID: sessionID, Project: project, Duration: duration, Reason: "ask how the audit notes read"})
	return c, err
}

// cvSession records a live session of account working in home ("" the owner's).
func (f *tabFixture) cvSession(t *testing.T, name, home, account string) core.Session {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	s := core.Session{ID: id, Name: name, ProjectSlug: home, Status: core.SessionActive, Account: account,
		CreatedAt: f.now, UpdatedAt: f.now}
	require.NoError(t, store.CreateSession(context.Background(), f.db, s))
	return s
}

func TestConverse_RequestIsHeldToItsConditions(t *testing.T) {
	f := newConverseFixture(t)
	ctx := context.Background()
	sess := f.tab(t, "tab1", tabAgent)

	// Durations: session, 1h and 2h; four hours is refused.
	_, err := f.converse(t, ctx, tabAudit, sess, For4h, tabBridge, tabAgent, shell)
	require.ErrorIs(t, err, ErrDuration)
	require.ErrorContains(t, err, "valid values are session, 1h, 2h")

	// An open project has no fence to cross.
	_, err = f.converse(t, ctx, tabOpen, sess, "", tabBridge, tabAgent, shell)
	require.ErrorIs(t, err, ErrConverseOpen)

	// A sealed compartment is accepted under converse; the default is 1h.
	c, err := f.converse(t, ctx, tabAudit, sess, "", tabBridge, tabAgent, shell)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationReachConverse, c.Reach)
	require.Equal(t, For1h, c.Duration, "1h when the agent names none")

	// A project under control is asked for with a conversation's ordinary
	// conditions.
	plain, err := f.converse(t, ctx, tabVault, sess, "", tabBridge, tabAgent, shell)
	require.NoError(t, err)
	require.Empty(t, plain.Reach)
	require.Equal(t, ConversationDefault, plain.Duration)

	// What the owner is shown: the choices up to two hours, 1h preselected
	// even when the agent asked for two, no release, and the owner's own
	// sessions alone to pick from.
	owners := f.cvSession(t, "cc/audit-a", tabAudit, "")
	f.cvSession(t, tabAcct+":cc/audit-b", tabAudit, tabAcct)
	f.cvSession(t, "_example_helper:cc/audit-c", tabAudit, "_example_helper")
	sess2 := f.tab(t, "tab2", tabOther)
	asked2h, err := f.converse(t, ctx, tabAudit, sess2, For2h, tabOthBr, tabOther, shell)
	require.NoError(t, err)
	facts, err := f.svc.ConversationFacts(ctx, asked2h.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationReachConverse, facts.Reach)
	require.Equal(t, ConverseDurations, facts.Durations)
	require.Equal(t, []string{ForSession, For1h, For2h}, facts.Durations)
	require.Equal(t, For2h, facts.Duration, "what the agent asked for")
	require.Equal(t, For1h, facts.Default, "the owner's choice starts at one hour")
	require.Equal(t, (2 * time.Hour).String(), facts.MaxLease, "capped at two hours before max_lease")
	require.True(t, facts.NoRelease)
	require.Equal(t, ConverseNoReleaseLine(tabAudit), facts.ReleaseLine)
	require.Len(t, facts.Candidates, 1, "a session of the owner's own account alone")
	require.Equal(t, owners.ID, facts.Candidates[0].Session)

	plainFacts, err := f.svc.ConversationFacts(ctx, plain.ID)
	require.NoError(t, err)
	require.False(t, plainFacts.NoRelease)
	require.Equal(t, ConversationDurations, plainFacts.Durations)
}

// Only the owner's own proof opens a converse conversation, each time: a
// restricted account (the requester's own included) never decides one, and
// Touch ID, the dialog, a warrant or a standing approval is no proof. The
// owner's proof opens it with a session of the owner's own account, never a
// restricted account's, without the release, for at most two hours. A second
// request is a request again: nothing approves it by itself.
func TestConverse_OnlyTheOwnersProofOpensEach(t *testing.T) {
	f := newConverseFixture(t)
	ctx := context.Background()
	sess := f.tab(t, "tab1", tabAgent)
	owners := f.cvSession(t, "cc/audit-a", tabAudit, "")
	agents := f.cvSession(t, tabAcct+":cc/audit-b", tabAudit, tabAcct)
	c, err := f.converse(t, ctx, tabAudit, sess, ForSession, tabBridge, tabAgent, shell)
	require.NoError(t, err)

	hash, err := f.svc.ConversationOpenHash(ctx, c.ID, owners.ID, ForSession, false)
	require.NoError(t, err)
	decide := func(ctx context.Context, d ConversationDecision) error {
		_, err := f.svc.ApproveConversation(ctx, d)
		return err
	}
	tab := access.WithView(ctx, f.tabView(t, tabBridge, tabAgent, shell))
	require.ErrorIs(t, decide(tab, ConversationDecision{ID: c.ID, Counterpart: owners.ID, Duration: ForSession,
		Hash: hash, Proof: ProofDaemon}), ErrRestricted, "the requesting tab")
	for _, proof := range []string{"", ProofTouchID, "dialog", "warrant", "standing", "auto"} {
		require.ErrorIs(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: owners.ID, Duration: ForSession,
			Hash: hash, Proof: proof}), ErrConversationProof, "proof %q", proof)
	}

	_, err = f.svc.ConversationOpenHash(ctx, c.ID, agents.ID, ForSession, false)
	require.ErrorIs(t, err, store.ErrBoardConversationInvalid, "a restricted account's session is never the other side")
	_, err = f.svc.ConversationOpenHash(ctx, c.ID, owners.ID, ForSession, true)
	require.ErrorIs(t, err, ErrConverseRelease)
	require.ErrorIs(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: owners.ID, Duration: ForSession,
		Release: true, Hash: hash, Proof: ProofDaemon}), ErrConverseRelease)
	_, err = f.svc.ConversationOpenHash(ctx, c.ID, owners.ID, For4h, false)
	require.ErrorIs(t, err, ErrDuration)

	got, err := store.BoardConversationByID(ctx, f.db, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationRequested, got.State, "nothing above opened it")

	open, err := f.svc.ApproveConversation(ctx, ConversationDecision{ID: c.ID, Counterpart: owners.ID,
		Duration: ForSession, Hash: hash, Proof: ProofDaemon})
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationOpen, open.State)
	require.False(t, open.Release)
	require.Equal(t, f.now.Add(2*time.Hour), open.ExpiresAt, "session is two hours at most, under an 8h max_lease")
	require.Equal(t, owners.ID, open.Counterpart.Session)

	// The same tab asks again: a new request, waiting for the owner.
	again, err := f.converse(t, ctx, tabAudit, sess, For1h, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	require.NotEqual(t, c.ID, again.ID)
	require.Equal(t, store.BoardConversationRequested, again.StateAt(f.now))
}

// A tab that heard a converse conversation asks for no conversation into any
// other project -- judged on the request's own clearance and on the asking
// session's as the store recorded it -- while it may ask into the same
// project again; another tab of the account is untouched.
func TestConverse_HeardTabAsksIntoNoOtherProject(t *testing.T) {
	f := newConverseFixture(t)
	ctx := context.Background()
	sess := f.tab(t, "tab1", tabAgent)
	owners := f.cvSession(t, "cc/audit-a", tabAudit, "")
	c, err := f.converse(t, ctx, tabAudit, sess, For1h, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	hash, err := f.svc.ConversationOpenHash(ctx, c.ID, owners.ID, For1h, false)
	require.NoError(t, err)
	_, err = f.svc.ApproveConversation(ctx, ConversationDecision{ID: c.ID, Counterpart: owners.ID, Duration: For1h,
		Hash: hash, Proof: ProofDaemon})
	require.NoError(t, err)
	h, err := store.HolderOfSession(sess)
	require.NoError(t, err)
	require.NoError(t, store.RecordHeldDelivery(ctx, f.db, store.HeldDelivery{Holders: []store.Holder{h},
		Entries: []string{tabAudit}, Via: store.HeldViaConversation, Ref: c.ID, SessionID: sess}, f.now))

	for _, project := range []string{tabLedger, tabVault} {
		_, err := f.converse(t, ctx, project, sess, "", tabBridge, tabAgent, shell)
		require.ErrorIs(t, err, ErrConverseConfined, project)
	}
	g, err := store.SessionClearance(ctx, f.db, sess, f.now)
	require.NoError(t, err)
	_, err = f.converse(t, access.WithGrants(ctx, g), tabLedger, f.tab(t, "tab2", tabOther), "", tabOthBr, tabOther, shell)
	require.ErrorIs(t, err, ErrConverseConfined, "the request's own clearance, whichever session it names")

	_, err = f.converse(t, ctx, tabAudit, sess, For1h, tabBridge, tabAgent, shell)
	require.NoError(t, err, "the same project again")
	other := f.tab(t, "tab3", tabOther)
	_, err = f.converse(t, ctx, tabLedger, other, "", tabOthBr, tabOther, shell)
	require.NoError(t, err, "another tab heard nothing")
}
