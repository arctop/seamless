package approval

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
)

// Board conversations (plan dispatcher-hub, DA-T4): only the owner's own
// proof opens one -- a passkey enrolled here, asserting over the hash of
// exactly the choices made, or the daemon's account (the owner's terminal,
// through sudo) -- and it opens once. A restricted account, a passkey that is
// not enrolled, Touch ID, the in-session dialog's absence of any proof, a
// hash for other choices and a second approval are all refused. Generic
// names only.

const (
	cvHome  = "example-co-app"
	cvVault = "example-co-vault"
)

// cvRequest records a requester working in cvHome, a counterpart working in
// cvVault and the requester's waiting conversation request.
func cvRequest(t *testing.T, f *fixture) (store.BoardConversation, core.Session) {
	t.Helper()
	ctx := context.Background()
	for _, slug := range []string{cvHome, cvVault} {
		_, err := store.EnsureProject(ctx, f.db, slug, slug)
		require.NoError(t, err)
	}
	session := func(name, home string) core.Session {
		id, err := core.NewID()
		require.NoError(t, err)
		s := core.Session{ID: id, Name: name, ProjectSlug: home, Status: core.SessionActive, CreatedAt: f.now,
			UpdatedAt: f.now}
		require.NoError(t, store.CreateSession(ctx, f.db, s))
		return s
	}
	req := session("cc/hub-a", cvHome)
	vault := session("cc/vault-a", cvVault)
	c, _, err := store.RequestBoardConversation(ctx, f.db, store.BoardConversationRequest{Project: cvVault,
		Reason: "compare notes", Duration: ForSession, Requester: store.BoardConversationParty{Session: req.ID, Home: cvHome},
		TTL: RequestTTL}, f.now)
	require.NoError(t, err)
	return c, vault
}

func TestConversationApproval_OnlyTheOwnersProofOpensItOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.cfg.BoardConversationLimits = store.BoardConversationLimits{MaxMessages: 200, MaxBytes: 262144, MaxTextBytes: 4096}
	key, err := passkeytest.New(true)
	require.NoError(t, err)
	cred := f.enrollWithCode(t, key, "security key")
	c, vault := cvRequest(t, f)

	hash, err := f.svc.ConversationOpenHash(ctx, c.ID, vault.ID, ForSession, false)
	require.NoError(t, err)
	decide := func(ctx context.Context, d ConversationDecision) error {
		_, err := f.svc.ApproveConversation(ctx, d)
		return err
	}

	// A restricted account never decides one, whatever it presents.
	pol, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: "_example_hub", Only: []string{cvHome}}}}, func(name string) (access.Account, error) {
		return access.Account{UID: map[string]uint32{"owner": 501, "_example_hub": 550}[name], Name: name}, nil
	})
	require.NoError(t, err)
	hub, ok := pol.PeerView(550)
	require.True(t, ok)
	require.ErrorIs(t, decide(access.WithView(ctx, hub), ConversationDecision{ID: c.ID, Counterpart: vault.ID,
		Duration: ForSession, Hash: hash, Proof: ProofDaemon}), ErrRestricted)

	// No proof, the dialog's or Touch ID's, opens nothing.
	for _, proof := range []string{"", ProofTouchID, "dialog"} {
		require.ErrorIs(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID, Duration: ForSession,
			Hash: hash, Proof: proof}), ErrConversationProof, proof)
	}

	// A passkey that is not enrolled here, and the enrolled one asserting
	// for another origin: the ceremony refuses each assertion.
	forger, err := passkeytest.New(true)
	require.NoError(t, err)
	begun, err := f.svc.BeginHashApproval(ctx, HashConversationOpen, hash)
	require.NoError(t, err)
	forged, err := forger.Get(cvAllowing(t, begun.Options, forger.CredentialID()), origin)
	require.NoError(t, err)
	require.Error(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID, Duration: ForSession, Hash: hash,
		Proof: ProofPasskey, Ceremony: begun.ID, Assertion: forged}))
	begun, err = f.svc.BeginHashApproval(ctx, HashConversationOpen, hash)
	require.NoError(t, err)
	elsewhere, err := key.Get(begun.Options, "https://elsewhere.example")
	require.NoError(t, err)
	require.Error(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID, Duration: ForSession, Hash: hash,
		Proof: ProofPasskey, Ceremony: begun.ID, Assertion: elsewhere}))

	// The enrolled key over the hash of other choices (no release) cannot
	// open it with the release.
	begun, err = f.svc.BeginHashApproval(ctx, HashConversationOpen, hash)
	require.NoError(t, err)
	resp, err := key.Get(begun.Options, origin)
	require.NoError(t, err)
	require.ErrorIs(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID, Duration: ForSession,
		Release: true, Hash: hash, Proof: ProofPasskey, Ceremony: begun.ID, Assertion: resp}), store.ErrBoardConversationChanged)
	got, err := store.BoardConversationByID(ctx, f.db, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationRequested, got.State, "nothing above opened it")

	// The owner's passkey over exactly the choices opens it.
	begun, err = f.svc.BeginHashApproval(ctx, HashConversationOpen, hash)
	require.NoError(t, err)
	resp, err = key.Get(begun.Options, origin)
	require.NoError(t, err)
	open, err := f.svc.ApproveConversation(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID,
		Duration: ForSession, Hash: hash, Proof: ProofPasskey, Ceremony: begun.ID, Assertion: resp})
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationOpen, open.State)
	require.Equal(t, ProofPasskey, open.ApprovedProof)
	require.Equal(t, cred.ID, open.ApprovedBy)
	require.False(t, open.Release, "the release is off unless the owner chose it")
	length, err := f.svc.LeaseLength(ForSession)
	require.NoError(t, err)
	require.Equal(t, f.now.Add(length), open.ExpiresAt, "capped at max_lease")

	// No second approval of the same id: nothing extends it.
	require.ErrorIs(t, decide(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID, Duration: ForSession,
		Hash: hash, Proof: ProofDaemon}), store.ErrBoardConversationNotPending)

	// The owner closes it with a passkey over its close hash.
	closeHash, err := ConversationCloseHash(open)
	require.NoError(t, err)
	begun, err = f.svc.BeginHashApproval(ctx, HashConversationClose, closeHash)
	require.NoError(t, err)
	resp, err = key.Get(begun.Options, origin)
	require.NoError(t, err)
	_, err = f.svc.CloseConversation(access.WithView(ctx, hub), c.ID, ProofPasskey, begun.ID, resp)
	require.ErrorIs(t, err, ErrRestricted)
	closed, err := f.svc.CloseConversation(ctx, c.ID, ProofPasskey, begun.ID, resp)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationEndOwner, closed.EndReason)
}

// The facts the owner is shown: the request's own, the live sessions to pick
// from, the capped durations, the limits, the release line, and a digest that
// moves with the request's facts.
func TestConversationFacts_ShowWhatTheOwnerDecides(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.cfg.BoardConversationLimits = store.BoardConversationLimits{MaxMessages: 20, MaxBytes: 2048, MaxTextBytes: 512}
	c, vault := cvRequest(t, f)

	facts, err := f.svc.ConversationFacts(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, store.BoardConversationRequested, facts.State)
	require.Equal(t, "compare notes", facts.Reason)
	require.Equal(t, cvVault, facts.Project)
	require.Equal(t, cvHome, facts.Requester.Home)
	require.Len(t, facts.Candidates, 1)
	require.Equal(t, vault.ID, facts.Candidates[0].Session)
	require.Equal(t, ConversationDurations, facts.Durations)
	require.Equal(t, f.svc.ConversationLimits(), facts.Limits)
	require.Equal(t, ConversationReleaseLine(cvVault), facts.ReleaseLine)
	require.Contains(t, facts.Line, "nothing else")
	digest, err := ConversationDigest(c)
	require.NoError(t, err)
	require.Equal(t, digest, facts.Digest)

	_, _, err = store.RequestBoardConversation(ctx, f.db, store.BoardConversationRequest{Project: cvVault,
		Reason: "a later reason", Duration: ForSession, Requester: c.Requester, TTL: time.Minute}, f.now)
	require.NoError(t, err)
	again, err := f.svc.ConversationFacts(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, facts.Digest, again.Digest, "a reason already given is kept, and so is the digest")
}

// cvAllowing is assertion options that allow only the credential id: a
// forger's own key answering a ceremony begun for the enrolled one.
func cvAllowing(t *testing.T, options []byte, id []byte) []byte {
	t.Helper()
	var o map[string]any
	require.NoError(t, json.Unmarshal(options, &o))
	pk, ok := o["publicKey"].(map[string]any)
	require.True(t, ok)
	pk["allowCredentials"] = []any{map[string]any{"type": "public-key", "id": base64.RawURLEncoding.EncodeToString(id)}}
	b, err := json.Marshal(o)
	require.NoError(t, err)
	return b
}

// A conversation's durations are its own: two hours among them, the default
// a request that names none asks for. An access request keeps its three, and
// refuses two hours.
func TestConversationDurations_TwoHoursForAConversationAlone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	require.Equal(t, []string{ForSession, For1h, For2h, For4h}, ConversationDurations)
	require.Equal(t, For2h, ConversationDefault)
	require.Equal(t, []string{ForSession, For1h, For4h}, Durations, "an access request's choices are unchanged")

	_, err := f.svc.LeaseLength(For2h)
	require.ErrorIs(t, err, ErrDuration, "no two hours for an access request")
	require.ErrorContains(t, err, "valid values are session, 1h, 4h")
	for choice, want := range map[string]time.Duration{For1h: time.Hour, For2h: 2 * time.Hour, For4h: 4 * time.Hour} {
		got, err := f.svc.ConversationLength(choice)
		require.NoError(t, err, choice)
		require.Equal(t, min(want, f.svc.leaseCap()), got, choice)
	}
	got, err := f.svc.ConversationLength(ForSession)
	require.NoError(t, err)
	require.Equal(t, f.svc.leaseCap(), got, "session is the cap")
	_, err = f.svc.ConversationLength("3h")
	require.ErrorIs(t, err, ErrDuration)
	require.ErrorContains(t, err, "valid values are session, 1h, 2h, 4h")

	// Capped by max_lease like every other choice.
	f.svc.cfg.LeaseCap = 90 * time.Minute
	got, err = f.svc.ConversationLength(For2h)
	require.NoError(t, err)
	require.Equal(t, 90*time.Minute, got)
	f.svc.cfg.LeaseCap = 0

	// The owner opens one for two hours: it ends two hours on.
	c, vault := cvRequest(t, f)
	hash, err := f.svc.ConversationOpenHash(ctx, c.ID, vault.ID, For2h, false)
	require.NoError(t, err)
	open, err := f.svc.ApproveConversation(ctx, ConversationDecision{ID: c.ID, Counterpart: vault.ID,
		Duration: For2h, Hash: hash, Proof: ProofDaemon})
	require.NoError(t, err)
	length, err := f.svc.ConversationLength(For2h)
	require.NoError(t, err)
	require.Equal(t, f.now.Add(length), open.ExpiresAt)
}
