package approval

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
)

// Tab grants (plan dispatcher-hub, DA-T3) at the approval layer: what a
// family-shaped restricted account's agent tab may ask for, what the owner is
// shown, which proofs decide, and what an approval writes. Generic names only.

const (
	tabFamily = "example-co"
	tabApp    = "example-co-app"   // plain member: where the tab works
	tabVault  = "example-co-vault" // confidential compartment
	tabAudit  = "example-co-audit" // sealed compartment
	tabLegal  = "example-co-legal" // confidential compartment, locked
	tabLedger = "example-ledger"   // standalone confidential
	tabOpen   = "example-tracker"  // open, outside the family
	tabAcct   = "_example_dispatch"
	tabUID    = 541
)

var (
	tabAgent  = access.ProcessToken{PID: 600, Version: 6000, Boot: boot}
	tabBridge = access.ProcessToken{PID: 610, Version: 6100, Boot: boot}
	tabOther  = access.ProcessToken{PID: 620, Version: 6200, Boot: boot} // another tab of the account
	tabOthBr  = access.ProcessToken{PID: 630, Version: 6300, Boot: boot}
)

type tabFixture struct {
	*reqFixture
	grants *Grants
	tp     *access.Policy
}

func newTabFixture(t *testing.T) *tabFixture {
	t.Helper()
	f := newReqFixture(t)
	ctx := context.Background()
	for slug, iso := range map[string]core.Isolation{tabApp: core.IsolationOpen, tabVault: core.IsolationConfidential,
		tabAudit: core.IsolationSealed, tabLegal: core.IsolationConfidential, tabLedger: core.IsolationConfidential,
		tabOpen: core.IsolationOpen} {
		_, err := store.EnsureProject(ctx, f.db, slug, slug)
		require.NoError(t, err)
		if iso != core.IsolationOpen {
			require.NoError(t, store.SetProjectIsolation(ctx, f.db, slug, iso))
		}
	}
	fence := store.FamilyChange{Kind: store.FamilyChangeFence, Family: tabFamily, Level: core.IsolationConfidential,
		Members: []string{tabApp, tabVault, tabAudit, tabLegal}}
	p, err := store.PreviewFamilyChange(ctx, f.db, fence, f.now)
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, f.db, fence, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, f.now)
	require.NoError(t, err)
	f.svc.cfg.ForceLocked = []string{lockFin, lockLeg, tabLegal}
	tp, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", ForceLocked: []string{lockFin, lockLeg, tabLegal},
		Restricted: []config.RestrictedAccount{{Account: tabAcct, Family: tabFamily, Control: []string{tabVault},
			Grantable: []string{tabVault, tabAudit, tabLegal, tabLedger, tabApp, tabOpen, "example-nowhere"}}},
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
	return &tabFixture{reqFixture: f, grants: NewGrants(GrantsConfig{Approvals: f.svc}), tp: tp}
}

// tabView is the account's socket view for chain, its reach and its live tab
// grants filled the way the transport fills them.
func (f *tabFixture) tabView(t *testing.T, chain ...access.ProcessToken) access.View {
	t.Helper()
	ctx := context.Background()
	v, ok := f.tp.PeerChainView(tabUID, chain)
	require.True(t, ok)
	states, err := store.ReachProjects(ctx, f.db)
	require.NoError(t, err)
	rows, err := store.TabGrantsFor(ctx, f.db, v.Principal().ChainKeys())
	require.NoError(t, err)
	return v.WithTabGrants(f.now, store.AccessGrants(rows)).WithReachStates(states.States(true))
}

// tab records the tab's own (ambient) session in tabApp, stamped with proc.
func (f *tabFixture) tab(t *testing.T, ext string, proc access.ProcessToken) string {
	t.Helper()
	ctx := context.Background()
	id, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateSession(ctx, f.db, core.Session{
		ID: id, Name: tabAcct + ":cc/" + ext, ProjectSlug: tabApp, Status: core.SessionActive, Ambient: true,
		ExternalSessionID: tabAcct + ":" + ext, ExternalClient: "claude-code", CWD: "/work/app", Model: "example-model",
		Account: tabAcct, CreatedAt: f.now, UpdatedAt: f.now,
	}))
	require.NoError(t, store.SetSessionAgentProcess(ctx, f.db, id, proc.AgentID()))
	return id
}

func (f *tabFixture) ask(t *testing.T, project, sessionID, via string, chain ...access.ProcessToken) (store.AccessApproval, error) {
	t.Helper()
	ctx := access.WithView(context.Background(), f.tabView(t, chain...))
	return f.grants.RequestTab(ctx, TabInput{Project: project, SessionID: sessionID, Reason: "reconcile the vault notes", Via: via})
}

func TestRequestTab_FilesOnlyForAGrantableCompartmentOrStandalone(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	sess := f.tab(t, "tab1", tabAgent)

	// Refused without filing, in the neutral words: not grantable, a plain
	// member, an open project, a slug nobody registered.
	for _, slug := range []string{"example-elsewhere", tabApp, tabOpen, "example-nowhere"} {
		_, err := f.ask(t, slug, sess, ViaRequest, tabBridge, tabAgent, shell)
		require.ErrorIs(t, err, access.ErrNotReachable, slug)
		require.ErrorContains(t, err, "files no access request for project "+slug, slug)
		require.ErrorContains(t, err, "project_list", slug)
	}
	// A sealed compartment: refused without filing, and it says why.
	_, err := f.ask(t, tabAudit, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.ErrorIs(t, err, access.ErrNotReachable)
	require.ErrorContains(t, err, "sealed project is reached only by its own sessions")
	require.Zero(t, f.approvals(t), "nothing was filed")

	// A grantable compartment: one request, the tab's own facts.
	a, err := f.ask(t, tabVault, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	require.Equal(t, store.AccessKindGrant, a.Kind)
	require.Equal(t, tabAcct, a.Account)
	require.Equal(t, tabAgent.Key(), a.ProcessKey, "keyed on the tab's agent process, not the bridge that asked")
	require.Equal(t, sess, a.SessionID, "the tab's own session, whose end is the grant's")
	require.Equal(t, tabApp, a.FromProject)
	require.Equal(t, store.GrantAccessWrite, a.RequestedAccess)
	require.Equal(t, uint32(tabUID), a.PeerUID)
	require.Equal(t, []string{tabVault}, a.Carry.WriteTo, "it writes only into the project")
	require.Contains(t, a.Carry.Holds, tabVault)
	require.Contains(t, a.Carry.Holds, access.FamilyLabel(tabFamily), "the tab's family label is stated")
	require.Equal(t, f.now.Add(f.svc.leaseCap()), a.RequestedAt.Add(a.Lease), "the cap")

	// Asked again: the waiting request, nothing new.
	again, err := f.ask(t, tabVault, sess, ViaRefusal, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	require.Equal(t, a.ID, again.ID)
	require.Equal(t, 1, f.approvals(t))
	requested := f.eventsOf(t, core.EventAccessRequested)
	require.Len(t, requested, 1)
	require.Equal(t, tabAcct, requested[0].Payload["account"])

	// A locked compartment and a standalone fenced project are grantable too.
	for _, slug := range []string{tabLegal, tabLedger} {
		r, err := f.ask(t, slug, sess, ViaRequest, tabBridge, tabAgent, shell)
		require.NoError(t, err, slug)
		require.Equal(t, slug, r.Project)
	}

	// Only a family-shaped account's chained tab asks: the owner, and the
	// account with no verified chain, are no tab.
	_, err = f.grants.RequestTab(access.WithView(ctx, f.view(t, bridge, agent, shell)), TabInput{Project: tabVault})
	require.ErrorIs(t, err, ErrNotATab)
	unchained, ok := f.tp.PeerView(tabUID)
	require.True(t, ok)
	_, err = f.grants.RequestTab(access.WithView(ctx, unchained), TabInput{Project: tabVault, SessionID: sess})
	require.ErrorIs(t, err, ErrNotATab)
	_, err = f.advisory().RequestTab(ctx, TabInput{Project: tabVault, SessionID: sess})
	require.ErrorIs(t, err, ErrNoProcess, "the advisory tier has no process to key a tab on")
}

func TestRequestTab_FactsAndWays(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	f.enrollTouchIDKey(t)
	sess := f.tab(t, "tab1", tabAgent)
	a, err := f.ask(t, tabLegal, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)

	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, tabAcct, facts.Account)
	require.Equal(t, accessReadWrite, facts.Access, "read and write inside the project")
	require.Empty(t, facts.AccessChoices, "nothing else to choose")
	require.True(t, facts.Locked, "the approval opens the lock too")
	require.Equal(t, tabApp, facts.From)
	require.Equal(t, []string{tabLegal}, facts.Carry.WriteTo)
	require.NotEmpty(t, facts.Warnings)
	require.Equal(t, WarnTab, facts.Warnings[0].Code)
	require.Contains(t, facts.Warnings[0].Text, "restricted account "+tabAcct)
	require.Contains(t, facts.Warnings[0].Text, "Touch ID dialog is not offered")

	require.False(t, f.svc.Ways(ctx, a.ID).TouchID, "never offered for a tab request")
	require.False(t, f.svc.Ways(access.WithView(ctx, f.tabView(t, tabBridge, tabAgent)), "").TouchID,
		"nor to a restricted account's tab before it asks")
	owners := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	require.True(t, f.svc.Ways(ctx, owners.ID).TouchID, "the owner's own requests keep it")
}

func TestApproveTab_TheOwnersProofOnly(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	key, err := passkeytest.New(true)
	require.NoError(t, err)
	f.enrollWithCode(t, key, "security key")
	f.enrollTouchIDKey(t)
	sess := f.tab(t, "tab1", tabAgent)
	a, err := f.ask(t, tabLegal, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	b, err := f.ask(t, tabLedger, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	decide := func(c context.Context, p Proof) error {
		_, err := f.grants.Approve(c, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: p})
		return err
	}

	// The asking account itself, on the approve path: refused.
	require.ErrorIs(t, decide(access.WithView(ctx, f.tabView(t, tabBridge, tabAgent)), Proof{Kind: ProofDaemon}), ErrRestricted)
	// The bearer key and the dialog's Approve: never under peer_auth.
	require.ErrorIs(t, decide(ctx, Proof{Kind: ProofKey}), ErrPeerProof)
	require.ErrorIs(t, decide(ctx, Proof{Kind: ProofDialog}), ErrDialogPeerAuth)
	// A Touch ID proof, however well signed: refused for a tab.
	require.ErrorIs(t, decide(ctx, Proof{Kind: ProofTouchID, CredentialID: "any", Signature: []byte{1}}), ErrTouchIDTab)
	// A forged passkey assertion (another request's): the passkey's refusal.
	bf, err := f.svc.Facts(ctx, b.ID)
	require.NoError(t, err)
	opts, err := f.svc.AssertionOptionsForAccess(ctx, b.ID, For1h, "", bf.Digest)
	require.NoError(t, err)
	forged, err := key.Get(opts, origin)
	require.NoError(t, err)
	require.ErrorIs(t, decide(ctx, Proof{Kind: ProofPasskey, Assertion: forged}), passkey.ErrVerification)
	require.Empty(t, f.eventsOf(t, core.EventAccessGranted), "nothing was granted")

	// The owner's passkey over this request's facts approves it.
	opts, err = f.svc.AssertionOptionsForAccess(ctx, a.ID, For1h, "", facts.Digest)
	require.NoError(t, err)
	assertion, err := key.Get(opts, origin)
	require.NoError(t, err)
	grant, err := f.grants.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofPasskey, Assertion: assertion}})
	require.NoError(t, err)
	require.Equal(t, tabAcct, grant.Account)
	require.Equal(t, store.GrantAccessWrite, grant.Access)
	require.Equal(t, tabAgent.Key(), grant.ProcessKey)
	require.Equal(t, sess, grant.SessionID)
	require.Equal(t, f.now.Add(time.Hour), grant.ExpiresAt)
	leases, err := store.ActiveAccessLeasesFor(ctx, f.db, []string{tabAgent.Key()}, f.now)
	require.NoError(t, err)
	require.Empty(t, leases, "a tab grant writes no lease: it is the lock's lease for the tab")
	granted := f.eventsOf(t, core.EventAccessGranted)
	require.Len(t, granted, 1)
	require.Equal(t, tabAcct, granted[0].Payload["account"])
	require.Empty(t, f.eventsOf(t, core.EventAccessConfined), "a tab grant confines no project")

	// seam approve's path (the daemon's account) approves the other, over its
	// facts as they stand now (the first no longer waits beside it).
	bf, err = f.svc.Facts(ctx, b.ID)
	require.NoError(t, err)
	_, err = f.grants.Approve(ctx, Decision{ID: b.ID, Duration: ForSession, Digest: bf.Digest, Proof: Proof{Kind: ProofDaemon}})
	require.NoError(t, err)

	// The tab reaches both now, its other tab neither.
	v := f.tabView(t, tabBridge, tabAgent, shell)
	require.True(t, v.Writable(tabLegal), "the locked compartment, by the grant alone")
	require.True(t, v.Writable(tabLedger))
	o := f.tabView(t, tabOthBr, tabOther, shell)
	require.False(t, o.Visible(tabLegal))
	require.False(t, o.Visible(tabLedger))

	// Asked again while it lives: the live grant answers, nothing is filed.
	_, err = f.ask(t, tabLegal, sess, ViaRequest, tabBridge, tabAgent, shell)
	var live *AccessLiveError
	require.True(t, errors.As(err, &live))
	require.Equal(t, a.ID, live.ApprovalID)
}

// The approval clears each of the tab's label entries into the project and
// nothing out of it: the tab writes only inside the project while the grant
// lives, and nowhere once it ends.
func TestApproveTab_FlowsIntoTheProjectOnly(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	sess := f.tab(t, "tab1", tabAgent)
	a, err := f.ask(t, tabLedger, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	_, err = f.grants.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofDaemon}})
	require.NoError(t, err)

	holder, err := store.HolderOfProcess(tabAgent.Key())
	require.NoError(t, err)
	flows, err := store.HolderFlows(ctx, f.db, []store.Holder{holder})
	require.NoError(t, err)
	for _, fl := range flows {
		require.Equal(t, tabLedger, fl.To, "every flow runs into the granted project: %+v", fl)
	}
	require.Contains(t, flows, store.HolderFlow{From: access.FamilyLabel(tabFamily), To: tabLedger, ApprovalID: a.ID,
		ApprovalKind: store.AccessKindGrant, Via: flows[0].Via, At: flows[0].At})

	judge := func(chain ...access.ProcessToken) access.Grants {
		g, err := store.ConversationClearance(access.WithView(ctx, f.tabView(t, chain...)), f.db, store.ConversationRef{}, f.now)
		require.NoError(t, err)
		return g
	}
	g := judge(tabBridge, tabAgent, shell)
	require.Contains(t, g.Label(), tabLedger, "the label holds the project from the approval on")
	require.True(t, g.ClearedKind(tabLedger, access.FlowKindTask), "into the project")
	for _, dest := range []string{tabApp, tabOpen, ""} {
		require.False(t, g.Cleared(dest), "never out of it: %q", dest)
	}
	require.Len(t, g.Live(), 1)

	// Past its end: no longer live, still in the label (the tab is spent).
	f.now = f.now.Add(2 * time.Hour)
	spent := judge(tabBridge, tabAgent, shell)
	require.Empty(t, spent.Live())
	require.Contains(t, spent.Label(), tabLedger)
	require.False(t, f.tabView(t, tabBridge, tabAgent, shell).Visible(tabLedger))

	// Another tab: none of it.
	require.NotContains(t, judge(tabOthBr, tabOther, shell).Label(), tabLedger)
}

// The tab's session end revokes the grant (access.revoked, session_ended);
// an end the owner did not cut short is recorded once as access.expired.
func TestTabGrant_EndsAtSessionEndOrExpiresOnce(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	approve := func(project, sess string, proc, br access.ProcessToken, duration string) store.AccessGrant {
		t.Helper()
		a, err := f.ask(t, project, sess, ViaRequest, br, proc, shell)
		require.NoError(t, err)
		facts, err := f.svc.Facts(ctx, a.ID)
		require.NoError(t, err)
		g, err := f.grants.Approve(ctx, Decision{ID: a.ID, Duration: duration, Digest: facts.Digest, Proof: Proof{Kind: ProofDaemon}})
		require.NoError(t, err)
		return g
	}
	s1, s2 := f.tab(t, "tab1", tabAgent), f.tab(t, "tab2", tabOther)
	ended := approve(tabVault, s1, tabAgent, tabBridge, ForSession)
	lapses := approve(tabVault, s2, tabOther, tabOthBr, For1h)

	n, err := f.grants.RevokeSession(ctx, s1)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	row, err := store.AccessGrantByID(ctx, f.db, ended.ID)
	require.NoError(t, err)
	require.NotNil(t, row.RevokedAt)
	require.Equal(t, store.LeaseRevokedSessionEnded, row.RevokedReason)
	revoked := f.eventsOf(t, core.EventAccessRevoked)
	require.Len(t, revoked, 1)
	require.Equal(t, store.LeaseRevokedSessionEnded, revoked[0].Payload["reason"])
	require.False(t, f.tabView(t, tabBridge, tabAgent, shell).Visible(tabVault))
	require.True(t, f.tabView(t, tabOthBr, tabOther, shell).Visible(tabVault), "the other tab's grant lives on")

	// The cap: nothing is due before the end, the lapsed grant once after it,
	// and never the revoked one.
	due, err := store.ExpireTabGrants(ctx, f.db, f.now.Add(59*time.Minute))
	require.NoError(t, err)
	require.Empty(t, due)
	after := f.now.Add(61 * time.Minute)
	due, err = store.ExpireTabGrants(ctx, f.db, after)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, lapses.ID, due[0].ID)
	ev := store.TabExpiredEvent(due[0])
	require.Equal(t, core.EventAccessExpired, ev.Kind)
	require.Equal(t, lapses.ApprovalID, ev.ItemID)
	require.Equal(t, s2, ev.SessionID)
	require.Equal(t, tabVault, ev.ProjectSlug)
	require.Equal(t, map[string]any{"grant": lapses.ID, "account": tabAcct,
		"ended_at": core.FormatTime(lapses.ExpiresAt.UTC())}, ev.Payload)
	again, err := store.ExpireTabGrants(ctx, f.db, after.Add(time.Hour))
	require.NoError(t, err)
	require.Empty(t, again, "a second sweep records nothing")
	marked, err := store.MarkTabGrantExpired(ctx, f.db, lapses.ID, after.Add(time.Hour))
	require.NoError(t, err)
	require.False(t, marked, "nor a judgment after it")
	marked, err = store.MarkTabGrantExpired(ctx, f.db, ended.ID, after)
	require.NoError(t, err)
	require.False(t, marked, "a revoked grant never expires")
}

// An owner's Touch ID key signs nothing for a tab, even a valid signature.
func TestApproveTab_ATouchIDSignatureIsRefused(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	pub, err := key.PublicKey.Bytes()
	require.NoError(t, err)
	code := f.code(t, store.ApproverTouchID, pub)
	d := sha256.Sum256(TouchIDEnrollMessage(code, pub))
	sig, err := ecdsa.SignASN1(rand.Reader, key, d[:])
	require.NoError(t, err)
	row, err := f.svc.EnrollTouchID(ctx, "this Mac", code, pub, sig)
	require.NoError(t, err)

	a, err := f.ask(t, tabVault, f.tab(t, "tab1", tabAgent), ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	msg := sha256.Sum256(TouchIDApproveMessage(a.ID, a.Challenge, facts.Digest, accessReadWrite, For1h))
	signed, err := ecdsa.SignASN1(rand.Reader, key, msg[:])
	require.NoError(t, err)
	_, err = f.grants.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofTouchID, CredentialID: row.ID, Signature: signed}})
	require.ErrorIs(t, err, ErrTouchIDTab)
	pending, err := store.AccessApprovalByID(ctx, f.db, a.ID)
	require.NoError(t, err)
	require.Equal(t, store.ApprovalPending, pending.Status)
}
