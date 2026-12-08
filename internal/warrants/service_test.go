package warrants

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/sshsig/sshsigtest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

// The automatic tier (WR1 section 2.4): an action the owner's tier and the
// catalog both let run unsigned, filed from a conversation the executor is
// cleared for, is claimable at once, verifies offline with no proof, and its
// receipt tells the requester.
func TestRequest_AutomaticTierRunsUnsigned(t *testing.T) {
	r := newRig(t)
	res := r.request(r.createChange("add the search page"))
	require.Equal(t, warrant.TierAutomatic, res.Tier)
	require.Equal(t, store.WarrantRequested, res.State)
	require.Equal(t, "https://localhost:8081/console/warrants/"+res.ID, res.URL)
	w := r.warrant(res.ID)
	require.True(t, w.Cleared)
	require.Equal(t, rigProject, w.Project)
	require.Equal(t, rigDispatcher, w.RequesterAccount)

	// The executor sees it, verifies it offline with no proof, and claims it.
	views, err := r.svc.List(r.as(rigExecAcct), ListRequest{})
	require.NoError(t, err)
	require.Len(t, views, 1)
	got, err := r.verifier(nil, nil).Verify(r.ctx, warrant.Request{Canonical: views[0].Warrant.Canonical, Now: r.clock.Now()})
	require.NoError(t, err)
	require.Equal(t, res.Hash, got.HashHex())
	claimed, err := r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.NoError(t, err)
	require.Equal(t, store.WarrantClaimed, claimed.State)

	done, err := r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: res.ID, Outcome: store.WarrantOutcomeExecuted,
		Refs: map[string]string{"change": "43"}})
	require.NoError(t, err)
	require.Equal(t, store.WarrantExecuted, done.State)
	require.Equal(t, []string{store.WarrantExecuted}, r.notices(r.session))
	require.Equal(t, []string{"warrant.catalog", "warrant.requested", "warrant.claimed", "warrant.executed"}, r.eventKinds("warrant."))

	// A second receipt, and a change after the claim, are refused.
	_, err = r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: res.ID, Outcome: store.WarrantOutcomeExecuted})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = r.svc.Withdraw(r.as(rigDispatcher), r.session, res.ID)
	require.ErrorIs(t, err, ErrInvalid)
}

// A conversation holding fenced content the executor is not cleared for:
// the warrant waits for a signature, the executor does not see it before
// one, and an unsigned claim is refused.
func TestRequest_UnclearedConversationWaitsForSignature(t *testing.T) {
	r := newRig(t)
	req := r.createChange("from the fenced project")
	req.SessionID = r.fenced
	res := r.request(req)
	require.Equal(t, warrant.TierSigned, res.Tier)
	require.False(t, r.warrant(res.ID).Cleared)

	views, err := r.svc.List(r.as(rigExecAcct), ListRequest{})
	require.NoError(t, err)
	require.Empty(t, views)
	_, err = r.svc.List(r.as(rigExecAcct), ListRequest{ID: res.ID})
	require.ErrorIs(t, err, ErrNotFound)
	_, err = r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.ErrorIs(t, err, store.ErrWarrantState)
	_, err = r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: res.ID, Precheck: true, Flags: []string{"large_diff"}})
	require.ErrorIs(t, err, ErrInvalid, "no prechecks on a request the executor may not see")
}

// A signed-tier action is never claimable before its signature.
func TestClaim_SignedTierRefusedUnsigned(t *testing.T) {
	r := newRig(t)
	res := r.request(r.mergeChange())
	require.Equal(t, warrant.TierSigned, res.Tier)
	_, err := r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.ErrorIs(t, err, store.ErrWarrantState)
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)
}

// A principal warrants.requesters does not list is refused and recorded as
// access.refused, rate-limited; so is a listed one asking outside its
// actions.
func TestRequest_UnlistedRequesterRefused(t *testing.T) {
	r := newRig(t)
	req := r.createChange("x")
	_, err := r.svc.Request(r.as(rigOther), req)
	require.ErrorIs(t, err, ErrNotRequester)
	_, err = r.svc.Request(r.as(rigOther), req)
	require.ErrorIs(t, err, ErrNotRequester)
	_, err = r.svc.List(r.as(rigOther), ListRequest{})
	require.ErrorIs(t, err, ErrNotRequester)

	refused := r.refusedPayloads()
	require.Len(t, refused, 2, "the repeat inside the window is suppressed; warrant_list is its own key")
	require.Equal(t, RefusedRequester, refused[0]["reason"])
	require.Equal(t, SurfaceRequest, refused[0]["surface"])
	require.Equal(t, "warrant_request", refused[0]["tool"])
	require.Equal(t, "warrant_list", refused[1]["tool"])
	require.NotContains(t, refused[0], "args")

	narrow := newRig(t, func(w *config.Warrants) {
		w.Requesters[0].Actions = []string{rigCatalog + "/merge_change"}
	})
	_, err = narrow.svc.Request(narrow.as(rigDispatcher), narrow.createChange("x"))
	require.ErrorIs(t, err, ErrNotRequester)
	_, err = narrow.svc.Request(narrow.as(rigDispatcher), narrow.mergeChange())
	require.NoError(t, err)
	_, err = narrow.svc.Request(narrow.as(rigExecAcct), narrow.mergeChange())
	require.ErrorIs(t, err, ErrNotRequester, "an executor is no requester")

	// The owner's agents file from their own sessions, never the dispatcher's.
	theirs := r.mergeChange()
	_, err = r.svc.Request(r.as("owner"), theirs)
	require.ErrorIs(t, err, ErrNotRequester)
}

// Only a configured executor claims, receipts or declares a catalog.
func TestExecutorTools_RefuseEveryoneElse(t *testing.T) {
	r := newRig(t)
	res := r.request(r.createChange("x"))
	for _, who := range []string{rigDispatcher, "owner", rigOther} {
		_, err := r.svc.Claim(r.as(who), res.ID, res.Hash)
		require.ErrorIs(t, err, ErrNotExecutor, who)
		_, err = r.svc.Receipt(r.as(who), Receipt{ID: res.ID, Outcome: store.WarrantOutcomeExecuted})
		require.ErrorIs(t, err, ErrNotExecutor, who)
		_, err = r.svc.DeclareCatalog(r.as(who), rigCatalogDoc("v2"))
		require.ErrorIs(t, err, ErrNotExecutor, who)
	}
	refused := r.refusedPayloads()
	require.NotEmpty(t, refused)
	require.Equal(t, RefusedExecutor, refused[0]["reason"])
	require.Equal(t, SurfaceExecutor, refused[0]["surface"])
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)
}

// The claim is single and final, and names the hash the executor verified.
func TestClaim_SecondAndWrongHashRefused(t *testing.T) {
	r := newRig(t)
	res := r.request(r.createChange("x"))
	_, err := r.svc.Claim(r.as(rigExecAcct), res.ID, "00"+res.Hash[2:])
	require.ErrorIs(t, err, store.ErrWarrantHash)
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)

	_, err = r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.NoError(t, err)
	_, err = r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.ErrorIs(t, err, store.ErrWarrantClaimed)
}

// A passkey proof (WR3's ceremony verifies it; AttachPasskeyProof stores
// it) signs the warrant, its requester is told, and the stored record
// verifies at an executor with the pinned key.
func TestPasskeyProof_SignsAndVerifiesOffline(t *testing.T) {
	r := newRig(t)
	res := r.request(r.mergeChange())
	target := Target{Warrant: res.ID}
	challenge, err := r.svc.Challenge(r.ctx, target)
	require.NoError(t, err)

	key, err := passkeytest.ES256Key(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	cose, err := key.COSEKey()
	require.NoError(t, err)
	credID := []byte("credential-1")
	ad := passkeytest.AuthenticatorData("localhost", 0x05, 3)
	cd := passkeytest.ClientDataJSON("webauthn.get", challenge[:], "https://localhost:8081")
	sig, err := key.Sign(ad, cd)
	require.NoError(t, err)

	// An assertion over another challenge is refused and stores nothing.
	other := passkeytest.ClientDataJSON("webauthn.get", bytes.Repeat([]byte{1}, 32), "https://localhost:8081")
	_, err = r.svc.AttachPasskeyProof(r.ctx, target, "approver-1", PasskeyAssertion{CredentialID: credID,
		AuthenticatorData: ad, ClientDataJSON: other, Signature: sig})
	require.ErrorIs(t, err, ErrBadProof)

	signed, err := r.svc.AttachPasskeyProof(r.ctx, target, "approver-1", PasskeyAssertion{CredentialID: credID,
		AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig})
	require.NoError(t, err)
	require.Len(t, signed, 1)
	require.Equal(t, store.WarrantSigned, signed[0].State)
	require.Equal(t, []string{store.WarrantSigned}, r.notices(r.session))

	views, err := r.svc.List(r.as(rigExecAcct), ListRequest{ID: res.ID})
	require.NoError(t, err)
	require.Len(t, views[0].Proofs, 1)
	require.Equal(t, store.WarrantProofVerified, views[0].Proofs[0].Checked)
	keys := warrant.NewKeys("localhost", []string{"https://localhost:8081"}, r.clock.Now())
	require.NoError(t, keys.AddPasskey("owner laptop", credID, cose))
	got, err := r.verifier(keys, nil).Verify(r.ctx, warrant.Request{Canonical: views[0].Warrant.Canonical,
		Proof: views[0].Proofs[0].Proof, Now: r.clock.Now()})
	require.NoError(t, err)
	require.Equal(t, res.Hash, got.HashHex())

	// Signed once: a second proof is refused, and so is a decline.
	_, err = r.svc.AttachPasskeyProof(r.ctx, target, "approver-1", PasskeyAssertion{CredentialID: credID,
		AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = r.svc.Decline(r.ctx, res.ID, "console")
	require.ErrorIs(t, err, ErrInvalid)

	_, err = r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.NoError(t, err)
	refused, err := r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: res.ID, Outcome: store.WarrantOutcomeRefused,
		Reason: "precondition:checks_green", Detail: "a check failed"})
	require.NoError(t, err)
	require.Equal(t, store.WarrantRefused, refused.State)
	require.Equal(t, []string{store.WarrantSigned, store.WarrantRefused}, r.notices(r.session))
}

// An external SSHSIG proof: checked for its namespace, its bytes and,
// with ssh_signers set, its key, before it is stored; what is stored
// verifies at an executor.
func TestSSHSigProof(t *testing.T) {
	r := newRig(t)
	res := r.request(Request{SessionID: r.session, Catalog: rigCatalog, Action: "publish_release",
		Params: map[string]any{"version": "v1.2.3"}, Target: map[string]string{"repo": "example/app"},
		Objects: map[string]string{"commit": rigHead}, Justification: "release"})
	w := r.warrant(res.ID)
	target := Target{Warrant: res.ID}

	// publish_release takes an SSHSIG only: a passkey proof is refused for
	// its kind before anything else.
	_, err := r.svc.Challenge(r.ctx, target)
	require.ErrorIs(t, err, ErrBadProof)

	key, err := sshsigtest.NewKey(sshsig.KeySKEd25519)
	require.NoError(t, err)
	wrongNS, err := key.Sign("file", w.Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, target, wrongNS)
	require.ErrorIs(t, err, ErrBadProof)
	otherBytes, err := key.Sign(warrant.Namespace, []byte("something else"), sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, target, otherBytes)
	require.ErrorIs(t, err, ErrBadProof)
	noUV, err := key.Sign(warrant.Namespace, w.Canonical, sshsigtest.Options{Flags: sshsigtest.Flags(0x01)})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, target, noUV)
	require.ErrorIs(t, err, ErrBadProof, "a security key's signature without user verification")
	require.Equal(t, store.WarrantRequested, r.warrant(res.ID).State)

	good, err := key.Sign(warrant.Namespace, w.Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	signed, err := r.svc.AttachSSHSig(r.ctx, target, good)
	require.NoError(t, err)
	require.Equal(t, store.WarrantSigned, signed[0].State)
	proofs, err := store.WarrantProofsOf(r.ctx, r.db, signed[0])
	require.NoError(t, err)
	require.Equal(t, store.WarrantProofFormat, proofs[0].Checked, "no ssh_signers: checked for form only")
	require.Equal(t, key.Fingerprint(), proofs[0].Credential)

	signers, err := warrant.ParseSSHSigners([]byte(key.SignersLine("owner", warrant.Namespace) + "\n"))
	require.NoError(t, err)
	_, err = r.verifier(nil, signers).Verify(r.ctx, warrant.Request{Canonical: w.Canonical, Proof: proofs[0].Proof, Now: r.clock.Now()})
	require.NoError(t, err)
}

// With warrants.ssh_signers, a key the file does not allow is refused, and
// one it allows is recorded verified.
func TestSSHSigProof_SignersFile(t *testing.T) {
	allowed, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	other, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "allowed_signers")
	require.NoError(t, os.WriteFile(path, []byte(allowed.SignersLine("owner", warrant.Namespace)+"\n"), 0o600))
	r := newRig(t, func(w *config.Warrants) { w.SSHSigners = path })
	res := r.request(r.mergeChange())
	w := r.warrant(res.ID)

	bad, err := other.Sign(warrant.Namespace, w.Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, Target{Warrant: res.ID}, bad)
	require.ErrorIs(t, err, ErrBadProof)

	good, err := allowed.Sign(warrant.Namespace, w.Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	signed, err := r.svc.AttachSSHSig(r.ctx, Target{Warrant: res.ID}, good)
	require.NoError(t, err)
	proofs, err := store.WarrantProofsOf(r.ctx, r.db, signed[0])
	require.NoError(t, err)
	require.Equal(t, store.WarrantProofVerified, proofs[0].Checked)

	// A file that allows no key for the namespace stops New.
	bare := filepath.Join(t.TempDir(), "other_signers")
	require.NoError(t, os.WriteFile(bare, []byte(allowed.SignersLine("owner", "file")+"\n"), 0o600))
	_, err = LoadSSHSigners(bare)
	require.Error(t, err)
}

// One signature over a batch signs every member, all or nothing; an
// unbatchable action is refused a batch.
func TestBatch_OneSignatureSignsEveryMember(t *testing.T) {
	r := newRig(t, func(w *config.Warrants) { w.Tiers = nil })
	a := r.request(r.createChange("one"))
	b := r.request(r.createChange("two"))
	require.Equal(t, warrant.TierSigned, a.Tier)

	m := r.request(r.mergeChange())
	_, err := r.svc.CreateBatch(r.ctx, []string{a.ID, m.ID})
	require.ErrorIs(t, err, ErrInvalid, "merge_change is not batchable")
	_, err = r.svc.CreateBatch(r.ctx, []string{a.ID, a.ID})
	require.ErrorIs(t, err, ErrInvalid)

	batch, err := r.svc.CreateBatch(r.ctx, []string{a.ID, b.ID})
	require.NoError(t, err)
	parsed, err := warrant.ParseBatch(batch.Canonical)
	require.NoError(t, err)
	require.Equal(t, []string{a.Hash, b.Hash}, parsed.Warrants)

	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, batch.Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	signed, err := r.svc.AttachSSHSig(r.ctx, Target{Batch: batch.ID}, sig)
	require.NoError(t, err)
	require.Len(t, signed, 2)

	signers, err := warrant.ParseSSHSigners([]byte(key.SignersLine("owner", warrant.Namespace) + "\n"))
	require.NoError(t, err)
	for _, id := range []string{a.ID, b.ID} {
		views, err := r.svc.List(r.as(rigExecAcct), ListRequest{ID: id})
		require.NoError(t, err)
		require.Equal(t, batch.ID, views[0].Warrant.Batch)
		require.Len(t, views[0].Proofs, 1)
		_, err = r.verifier(nil, signers).Verify(r.ctx, warrant.Request{Canonical: views[0].Warrant.Canonical,
			Proof: views[0].Proofs[0].Proof, Now: r.clock.Now()})
		require.NoError(t, err, id)
	}
}

// The owner's switch back to signed (WR1 Q1) reissues an unclaimed
// automatic warrant at the signed tier, superseding it; the old one is no
// longer claimable. Clearing the switch makes the next request automatic.
func TestSwitchToSigned_ReissuesAutomaticWarrants(t *testing.T) {
	r := newRig(t)
	res := r.request(r.createChange("x"))
	require.Equal(t, warrant.TierAutomatic, res.Tier)

	reissued, err := r.svc.SwitchToSigned(r.ctx, rigCatalog, "create_change")
	require.NoError(t, err)
	require.Len(t, reissued, 1)
	nw := reissued[0]
	require.Equal(t, warrant.TierSigned, nw.Tier)
	require.Equal(t, res.ID, nw.ReissueOf)
	require.Equal(t, store.WarrantSuperseded, r.warrant(res.ID).State)
	require.Equal(t, r.warrant(res.ID).ExpiresAt, nw.ExpiresAt, "a reissue keeps the expiry")
	require.Equal(t, []string{store.WarrantSuperseded}, r.notices(r.session))
	parsed, err := warrant.ParseWarrant(nw.Canonical)
	require.NoError(t, err)
	require.Equal(t, warrant.TierSigned, parsed.Tier)

	_, err = r.svc.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.ErrorIs(t, err, store.ErrWarrantState)
	_, err = r.svc.Claim(r.as(rigExecAcct), nw.ID, nw.Hash)
	require.ErrorIs(t, err, store.ErrWarrantState)

	require.Equal(t, warrant.TierSigned, r.request(r.createChange("y")).Tier, "the switch holds for new requests")
	require.NoError(t, r.svc.ClearSignedSwitch(r.ctx, rigCatalog, "create_change"))
	require.Equal(t, warrant.TierAutomatic, r.request(r.createChange("z")).Tier)
}

// A tier changed in the config since a warrant was filed holds at the
// claim, whether or not Reconcile has run: the warrant is reissued and the
// unsigned claim refused.
func TestClaim_TierChangedSinceFiling(t *testing.T) {
	r := newRig(t)
	res := r.request(r.createChange("x"))
	strict, err := New(Config{DB: r.db, Warrants: func() config.Warrants { w := r.cfg; w.Tiers = nil; return w }(),
		Now: r.clock.Now})
	require.NoError(t, err)
	_, err = strict.Claim(r.as(rigExecAcct), res.ID, res.Hash)
	require.Error(t, err)
	require.Contains(t, err.Error(), "reissued")
	require.Equal(t, store.WarrantSuperseded, r.warrant(res.ID).State)
}

// A change while requested is a new warrant superseding the old; after the
// owner acts, no one changes it. A requester changes only its own action
// warrants; scope warrants are shared by the requesters of that action.
func TestReplace(t *testing.T) {
	r := newRig(t)
	first := r.request(r.mergeChange())
	change := r.mergeChange()
	change.Params = map[string]any{"method": "merge"}
	change.Replaces = first.ID
	second := r.request(change)
	require.Equal(t, first.ID, second.Replaces)
	require.Equal(t, store.WarrantSuperseded, r.warrant(first.ID).State)
	require.Equal(t, first.ID, r.warrant(second.ID).ReissueOf)

	// The owner's agents may not change the dispatcher's action warrant.
	owners := r.mergeChange()
	owners.SessionID, owners.Replaces = r.owner, second.ID
	_, err := r.svc.Request(r.as("owner"), owners)
	require.ErrorIs(t, err, ErrNotFound)

	// Another catalog action is refused as a change.
	other := r.createChange("x")
	other.Replaces = second.ID
	_, err = r.svc.Request(r.as(rigDispatcher), other)
	require.ErrorIs(t, err, ErrInvalid)

	_, err = r.svc.Decline(r.ctx, second.ID, "console")
	require.NoError(t, err)
	again := r.mergeChange()
	again.Replaces = second.ID
	_, err = r.svc.Request(r.as(rigDispatcher), again)
	require.ErrorIs(t, err, ErrInvalid, "a declined warrant does not change")
	require.Equal(t, []string{store.WarrantSuperseded, store.WarrantDeclined}, r.notices(r.session))

	// A scope warrant the dispatcher filed, the owner's agents may change.
	scope := Request{SessionID: r.session, Catalog: rigCatalog, Action: "work_scope", Params: map[string]any{},
		Scope: &warrant.Scope{Accounts: []string{rigDispatcher}, Projects: []string{rigProject}, SessionBudget: 3,
			RenewalPeriodS: 3600}, Justification: "a night's work"}
	s1 := r.request(scope)
	require.Equal(t, s1.ID, r.warrant(s1.ID).Chain)
	scope.SessionID, scope.Replaces = r.owner, s1.ID
	scope.Scope = &warrant.Scope{Accounts: []string{rigDispatcher}, Projects: []string{rigProject}, SessionBudget: 2,
		RenewalPeriodS: 3600}
	s2, err := r.svc.Request(r.as("owner"), scope)
	require.NoError(t, err)
	require.Equal(t, store.WarrantSuperseded, r.warrant(s1.ID).State)
	require.Equal(t, s2.ID, r.warrant(s2.ID).Chain)

	// Withdraw: one's own, while requested.
	m := r.request(r.mergeChange())
	_, err = r.svc.Withdraw(r.as("owner"), r.owner, m.ID)
	require.ErrorIs(t, err, ErrNotFound)
	w, err := r.svc.Withdraw(r.as(rigDispatcher), r.session, m.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantWithdrawn, w.State)
}

// A request that does not fit its action is refused in its own words.
func TestRequest_ShapeRefusals(t *testing.T) {
	r := newRig(t)
	for name, mutate := range map[string]func(*Request){
		"unknown action":  func(q *Request) { q.Action = "delete_repo" },
		"unknown catalog": func(q *Request) { q.Catalog = "example-other" },
		"bad params":      func(q *Request) { q.Params = map[string]any{"title": 7} },
		"extra param":     func(q *Request) { q.Params = map[string]any{"title": "x", "force": true} },
		"missing target":  func(q *Request) { q.Target = nil },
		"extra object":    func(q *Request) { q.Objects["tree"] = rigHead },
		"bad object":      func(q *Request) { q.Objects["head"] = "main" },
		"scope on action": func(q *Request) { q.Scope = &warrant.Scope{} },
		"no session":      func(q *Request) { q.SessionID = "" },
		"renewal":         func(q *Request) { q.Renews = "01K0000000000000000000000" },
	} {
		q := r.createChange("x")
		mutate(&q)
		_, err := r.svc.Request(r.as(rigDispatcher), q)
		require.Error(t, err, name)
	}
	require.Empty(t, r.eventKinds("warrant.requested"))
}

// The per-requester caps.
func TestRequest_Limits(t *testing.T) {
	r := newRig(t, func(w *config.Warrants) { w.PendingPerRequester = 1 })
	first := r.request(r.mergeChange())
	_, err := r.svc.Request(r.as(rigDispatcher), r.mergeChange())
	require.ErrorIs(t, err, ErrLimit)
	change := r.mergeChange()
	change.Replaces = first.ID
	r.request(change) // a change leaves the number waiting as it was

	h := newRig(t, func(w *config.Warrants) { w.RequestsPerHour = 1 })
	m := h.request(h.mergeChange())
	_, err = h.svc.Withdraw(h.as(rigDispatcher), h.session, m.ID)
	require.NoError(t, err)
	_, err = h.svc.Request(h.as(rigDispatcher), h.mergeChange())
	require.ErrorIs(t, err, ErrLimit)
}

// A new catalog version supersedes the unsigned warrants made under an
// older one and leaves the signed ones alone; an executor declares only its
// own catalogs.
func TestDeclareCatalog_SupersedesUnsigned(t *testing.T) {
	r := newRig(t)
	unsigned := r.request(r.mergeChange())
	signedRes := r.request(r.mergeChange())
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, r.warrant(signedRes.ID).Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, Target{Warrant: signedRes.ID}, sig)
	require.NoError(t, err)

	same, err := r.svc.DeclareCatalog(r.as(rigExecAcct), rigCatalogDoc("v1"))
	require.NoError(t, err)
	require.False(t, same.Changed)
	require.Empty(t, same.Superseded)

	v2, err := r.svc.DeclareCatalog(r.as(rigExecAcct), rigCatalogDoc("v2"))
	require.NoError(t, err)
	require.True(t, v2.Changed)
	require.Equal(t, []string{unsigned.ID}, v2.Superseded)
	require.Equal(t, store.WarrantSuperseded, r.warrant(unsigned.ID).State)
	require.Equal(t, store.WarrantSigned, r.warrant(signedRes.ID).State)
	require.Contains(t, r.notices(r.session), store.WarrantSuperseded)

	// New requests are made under v2.
	res := r.request(r.mergeChange())
	cur, ok, err := store.CurrentWarrantCatalog(r.ctx, r.db, rigCatalog)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, cur.Hash, r.warrant(res.ID).CatalogHash)

	foreign := bytes.Replace(rigCatalogDoc("v3"), []byte(`"executor":"example-code-host"`), []byte(`"executor":"example-other"`), 1)
	_, err = r.svc.DeclareCatalog(r.as(rigExecAcct), foreign)
	require.ErrorIs(t, err, ErrInvalid)
	unlisted := bytes.Replace(rigCatalogDoc("v3"), []byte(`"name":"example-code-host"`), []byte(`"name":"example-chat"`), 1)
	_, err = r.svc.DeclareCatalog(r.as(rigExecAcct), unlisted)
	require.ErrorIs(t, err, ErrInvalid)
}

// Expiry settles a warrant (its requester told), warrant.expiring is
// recorded once, and a claimed warrant past its expiry without a receipt is
// flagged.
func TestExpiry(t *testing.T) {
	r := newRig(t)
	res := r.request(r.mergeChange())
	auto := r.request(r.createChange("x"))
	signedRes := r.request(r.mergeChange())
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, r.warrant(signedRes.ID).Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, Target{Warrant: signedRes.ID}, sig)
	require.NoError(t, err)
	_, err = r.svc.Claim(r.as(rigExecAcct), auto.ID, auto.Hash)
	require.NoError(t, err)

	r.clock.advance(19 * time.Hour) // within expiring_lead (6h) of the 24h default
	r.svc.Sweep(r.ctx)
	r.svc.Sweep(r.ctx)
	require.Equal(t, []string{string(core.EventWarrantExpiring)}, r.eventKinds("warrant.expiring"))

	r.clock.advance(6 * time.Hour)
	views, err := r.svc.List(r.as(rigDispatcher), ListRequest{})
	require.NoError(t, err)
	states := map[string]View{}
	for _, v := range views {
		states[v.Warrant.ID] = v
	}
	require.Equal(t, store.WarrantExpired, states[res.ID].Warrant.State)
	require.Equal(t, store.WarrantExpired, states[signedRes.ID].Warrant.State)
	require.Equal(t, store.WarrantClaimed, states[auto.ID].Warrant.State, "a claim is final: it never expires")
	require.True(t, states[auto.ID].NoReceipt)
	require.Contains(t, r.notices(r.session), store.WarrantExpired)

	// The executor still sees the expired signed one (it was signed), and
	// cannot claim it.
	ev, err := r.svc.List(r.as(rigExecAcct), ListRequest{ID: signedRes.ID})
	require.NoError(t, err)
	require.Len(t, ev, 1)
	_, err = r.svc.Claim(r.as(rigExecAcct), signedRes.ID, signedRes.Hash)
	require.Error(t, err)
}

// Decline and revoke, and the requester's notices.
func TestDeclineAndRevoke(t *testing.T) {
	r := newRig(t)
	d := r.request(r.mergeChange())
	declined, err := r.svc.Decline(r.ctx, d.ID, "console")
	require.NoError(t, err)
	require.Equal(t, store.WarrantDeclined, declined.State)

	s := r.request(r.mergeChange())
	key, err := sshsigtest.NewKey(sshsig.KeyEd25519)
	require.NoError(t, err)
	sig, err := key.Sign(warrant.Namespace, r.warrant(s.ID).Canonical, sshsigtest.Options{})
	require.NoError(t, err)
	_, err = r.svc.AttachSSHSig(r.ctx, Target{Warrant: s.ID}, sig)
	require.NoError(t, err)
	_, err = r.svc.Revoke(r.ctx, d.ID, "console")
	require.ErrorIs(t, err, ErrInvalid, "a declined warrant is final")
	revoked, err := r.svc.Revoke(r.ctx, s.ID, "console")
	require.NoError(t, err)
	require.Equal(t, store.WarrantRevoked, revoked.State)
	_, err = r.svc.Claim(r.as(rigExecAcct), s.ID, s.Hash)
	require.ErrorIs(t, err, store.ErrWarrantState)

	a := r.request(r.createChange("x"))
	_, err = r.svc.Claim(r.as(rigExecAcct), a.ID, a.Hash)
	require.NoError(t, err)
	_, err = r.svc.Revoke(r.ctx, a.ID, "console")
	require.ErrorIs(t, err, ErrInvalid, "a claimed warrant is not revoked")
	require.Equal(t, []string{store.WarrantDeclined, store.WarrantSigned, store.WarrantRevoked}, r.notices(r.session))
}

// Prechecks land on a requested warrant the executor may see.
func TestPrecheck(t *testing.T) {
	r := newRig(t)
	res := r.request(r.createChange("x"))
	_, err := r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: res.ID, Precheck: true, Flags: []string{"large_diff", "touches:ci"}})
	require.NoError(t, err)
	_, err = r.svc.Receipt(r.as(rigExecAcct), Receipt{ID: res.ID, Precheck: true, Flags: []string{"Not A Code"}})
	require.ErrorIs(t, err, ErrInvalid)
	views, err := r.svc.List(r.as(rigDispatcher), ListRequest{ID: res.ID})
	require.NoError(t, err)
	require.Len(t, views[0].Prechecks, 1)
	require.JSONEq(t, `["large_diff","touches:ci"]`, views[0].Prechecks[0].Flags)
	require.Len(t, views[0].Transitions, 1)
}

// What a requester's list answers: its own warrants only.
func TestList_RequesterSeesItsOwn(t *testing.T) {
	r := newRig(t)
	mine := r.request(r.mergeChange())
	owners := r.mergeChange()
	owners.SessionID = r.owner
	_, err := r.svc.Request(r.as("owner"), owners)
	require.NoError(t, err)
	views, err := r.svc.List(r.as(rigDispatcher), ListRequest{})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, mine.ID, views[0].Warrant.ID)
	_, err = r.svc.List(r.as(rigDispatcher), ListRequest{State: "bogus"})
	require.ErrorIs(t, err, ErrInvalid)
	require.Equal(t, base64.RawURLEncoding.EncodeToString(views[0].Warrant.Canonical) != "", true)
}
