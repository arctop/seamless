package approval

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The kind of a request follows the level each side presents to the other
// (store.Fence.Facing; FF1 section 7, D4): inside one fenced family a plain
// sibling is no request at all, a confidential compartment is a grant from a
// plain member (whose home is fenced), and a sealed compartment is a move;
// from outside, a plain member presents its family's level, so an open home
// moves and a confidential one asks for a grant; a plain member of a sealed
// family still asks for its own confidential compartment.
func TestKindFor_FollowsFacingInsideAFamily(t *testing.T) {
	f := newKindFixture(t)
	g := f.advisory()
	ctx := context.Background()
	const (
		app, web, vault, safe = "example-co-app", "example-co-web", "example-co-vault", "example-co-safe"
		labA, labVault        = "example-lab-a", "example-lab-vault"
	)
	storetest.FenceFamily(t, f.db, "example-co", core.IsolationConfidential, map[string]core.Isolation{
		app: core.IsolationOpen, web: core.IsolationOpen, vault: core.IsolationConfidential, safe: core.IsolationSealed,
	})
	storetest.FenceFamily(t, f.db, "example-lab", core.IsolationSealed, map[string]core.Isolation{
		labA: core.IsolationOpen, labVault: core.IsolationConfidential,
	})
	for _, tc := range []struct {
		home, target, want string
		err                error
	}{
		{app, web, "", ErrNotConfidential},
		{vault, app, "", ErrNotConfidential},
		{app, vault, store.AccessKindGrant, nil},
		{app, safe, store.AccessKindMove, nil},
		{vault, safe, store.AccessKindMove, nil},
		{safe, vault, "", ErrSealed},
		{labA, labVault, store.AccessKindGrant, nil},
		{labA, confDataroom, "", ErrSealed},
		{openOps, app, store.AccessKindMove, nil},
		{"", app, store.AccessKindMove, nil},
		{confDataroom, app, store.AccessKindGrant, nil},
		{confDataroom, labA, store.AccessKindMove, nil},
		{app, confDataroom, store.AccessKindGrant, nil},
	} {
		got, err := g.KindFor(ctx, tc.home, tc.target)
		if tc.err != nil {
			require.ErrorIs(t, err, tc.err, "%s -> %s", tc.home, tc.target)
			continue
		}
		require.NoError(t, err, "%s -> %s", tc.home, tc.target)
		require.Equal(t, tc.want, got, "%s -> %s", tc.home, tc.target)
	}

	// An ask for read and write differs for one pair: a confidential
	// compartment and a plain member of its own family, which the guide says is
	// written "only through a write grant you approve".
	_, err := g.KindFor(ctx, vault, app)
	require.ErrorIs(t, err, ErrReadsAlready, "without write there is nothing to ask: the compartment reads it")
	for _, tc := range []struct {
		home, target, want string
		err                error
	}{
		{vault, app, store.AccessKindGrant, nil},
		{labVault, labA, store.AccessKindGrant, nil}, // the compartment's own level faces its siblings, not the family's
		{safe, app, "", ErrNotConfidential},          // a sealed compartment writes nowhere else
		{app, web, "", ErrNotConfidential},           // plain siblings write each other freely
		{vault, openOps, "", ErrNotConfidential},     // an open project outside the family stays closed for good
		{vault, labA, store.AccessKindMove, nil},     // another family's member presents its family's level
		{confDataroom, app, store.AccessKindGrant, nil},
		{app, vault, store.AccessKindGrant, nil},
		{openOps, app, store.AccessKindMove, nil},
	} {
		got, err := g.KindForWrite(ctx, tc.home, tc.target)
		if tc.err != nil {
			require.ErrorIs(t, err, tc.err, "write: %s -> %s", tc.home, tc.target)
			require.NotErrorIs(t, err, ErrReadsAlready, "write: %s -> %s", tc.home, tc.target)
			continue
		}
		require.NoError(t, err, "write: %s -> %s", tc.home, tc.target)
		require.Equal(t, tc.want, got, "write: %s -> %s", tc.home, tc.target)
	}

	for _, tc := range []struct {
		target, from string
		write        bool
		err          error
	}{
		{vault, app, false, nil},
		{labVault, labA, false, nil},
		{web, app, false, ErrNotConfidential},
		{web, app, true, ErrNotConfidential},
		{vault, safe, false, ErrSealed},
		{app, vault, true, nil},
		{app, vault, false, ErrReadsAlready},
		{app, safe, true, ErrSealed},
	} {
		err := g.eligible(ctx, tc.target, tc.from, tc.write)
		if tc.err == nil {
			require.NoError(t, err, "%s from %s, write %v", tc.target, tc.from, tc.write)
		} else {
			require.ErrorIs(t, err, tc.err, "%s from %s, write %v", tc.target, tc.from, tc.write)
		}
	}
}

const (
	relApp, relVault, relLedger = "example-co-app", "example-co-vault", "example-co-ledger"
	relFamily                   = "example-co"
)

// releaseFixture is a confidential family with a plain member and two
// confidential compartments, and a pending ask of the vault's conversation
// (ext) to write into the plain member.
func releaseFixture(t *testing.T, ext string) (*reqFixture, *Grants, string, store.AccessApproval) {
	t.Helper()
	f := newKindFixture(t)
	storetest.FenceFamily(t, f.db, relFamily, core.IsolationConfidential, map[string]core.Isolation{
		relApp: core.IsolationOpen, relVault: core.IsolationConfidential, relLedger: core.IsolationConfidential,
	})
	g := f.advisory()
	home := f.conversation(t, relVault, ext, agent)
	a, err := g.Ask(context.Background(), AskInput{GrantInput: GrantInput{Project: relApp, SessionID: home}, Write: true})
	require.NoError(t, err)
	return f, g, home, a
}

// A compartment asks to write into a plain member of its own family: the
// grant is of read and write alone, the facts name the family it lets the
// compartment's content into, and approving it clears the compartment into
// that member and nowhere else.
func TestAsk_ACompartmentWritesIntoItsFamily(t *testing.T) {
	ctx := context.Background()
	f, g, home, a := releaseFixture(t, "ext-release")
	require.Equal(t, store.AccessKindGrant, a.Kind)
	require.Equal(t, store.GrantAccessWrite, a.RequestedAccess)
	require.Equal(t, relVault, a.FromProject)

	facts, err := g.Facts(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, "read-write", facts.Access, "a compartment reads the member already: read-only would open nothing")
	require.Empty(t, facts.AccessChoices)
	require.Empty(t, facts.AskedAccess)
	require.Equal(t, relFamily, facts.ReleasesIn)
	require.Contains(t, facts.Carry.WriteTo, relApp)
	require.Contains(t, facts.Warnings, Warning{Code: WarnCopyInto, Text: "it may change example-co-app's tasks, memories and " +
		"notes; content from example-co-vault may be copied into example-co-app, where every plain member and confidential " +
		"compartment of family example-co reads it"})

	_, err = g.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofKey}, Access: "read-only"})
	require.ErrorIs(t, err, ErrAccess, "read-only is not offered")
	grant, err := g.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofKey}})
	require.NoError(t, err)
	require.Equal(t, store.GrantAccessWrite, grant.Access)

	judged, err := store.ConversationClearance(ctx, f.db, store.ConversationRef{Client: "claude-code", ExternalID: "ext-release"}, f.now)
	require.NoError(t, err)
	held := access.WithGrants(ctx, judged)
	for target, want := range map[string]bool{relApp: true, relVault: true, relLedger: false, openOps: false, confHR: false} {
		ok, err := store.CanWrite(held, f.db, relVault, target)
		require.NoError(t, err)
		require.Equal(t, want, ok, "the vault's conversation writes into %s", target)
	}
	require.Equal(t, []access.Stamp{{Project: relVault, Via: core.StampViaGrant, Ref: a.ID}}, judged.Stamps(relApp),
		"what it writes there is stamped with the compartment")

	// Asked again while it lasts: answered with it.
	_, err = g.Ask(ctx, AskInput{GrantInput: GrantInput{Project: relApp, SessionID: home}, Write: true})
	var live *AccessLiveError
	require.ErrorAs(t, err, &live)

	// The grant's end closes the member again, whatever flow it recorded.
	later, err := store.ConversationClearance(ctx, f.db, store.ConversationRef{Client: "claude-code", ExternalID: "ext-release"},
		f.now.Add(2*time.Hour))
	require.NoError(t, err)
	ok, err := store.CanWrite(access.WithGrants(ctx, later), f.db, relVault, relApp)
	require.NoError(t, err)
	require.False(t, ok, "an expired grant writes nothing")
}

// The request is judged by the fences as they stand when it is decided: a
// member made a compartment meanwhile is an ordinary grant between
// compartments, read-only by default, and the facts the owner saw no longer
// approve it.
func TestAsk_ACompartmentsReleaseFollowsTheFences(t *testing.T) {
	ctx := context.Background()
	f, g, home, a := releaseFixture(t, "ext-role")
	facts, err := g.Facts(ctx, a.ID)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `UPDATE projects SET isolation = 'confidential' WHERE slug = ?`, relApp)
	require.NoError(t, err)
	_, err = g.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofKey}})
	require.ErrorIs(t, err, ErrFactsChanged)
	now, err := g.Facts(ctx, a.ID)
	require.NoError(t, err)
	require.Empty(t, now.ReleasesIn)
	require.Equal(t, "read-only", now.Access)
	require.Equal(t, []string{"read-only", "read-write"}, now.AccessChoices)

	// The other way round: a read asked of a compartment that became a plain
	// member is nothing to grant.
	r, err := g.Ask(ctx, AskInput{GrantInput: GrantInput{Project: relLedger, SessionID: home}})
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `UPDATE projects SET isolation = 'open' WHERE slug = ?`, relLedger)
	require.NoError(t, err)
	rf, err := g.Facts(ctx, r.ID)
	require.NoError(t, err)
	_, err = g.Approve(ctx, Decision{ID: r.ID, Duration: For1h, Digest: rf.Digest, Proof: Proof{Kind: ProofKey}})
	require.ErrorIs(t, err, ErrReadsAlready)
}

// The other way a compartment's content reaches a plain member: a
// conversation homed in the member is granted a read of the compartment, and
// the approval's line says that content may be copied into its home.
func TestAsk_APlainMembersReadGrantClearsItsHome(t *testing.T) {
	ctx := context.Background()
	f, g, _, _ := releaseFixture(t, "ext-vault")
	home := f.conversation(t, relApp, "ext-app", other)
	a, err := g.Ask(ctx, AskInput{GrantInput: GrantInput{Project: relVault, SessionID: home}})
	require.NoError(t, err)
	facts, err := g.Facts(ctx, a.ID)
	require.NoError(t, err)
	require.Contains(t, facts.Warnings, Warning{Code: WarnCopyInto,
		Text: "content from example-co-vault may be copied into example-co-app"})
	_, err = g.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofKey}})
	require.NoError(t, err)
	judged, err := store.ConversationClearance(ctx, f.db, store.ConversationRef{Client: "claude-code", ExternalID: "ext-app"}, f.now)
	require.NoError(t, err)
	require.Contains(t, judged.Label(), relVault)
	ok, err := store.CanWrite(access.WithGrants(ctx, judged), f.db, relApp, relApp)
	require.NoError(t, err)
	require.True(t, ok, "its home stays its own to write")
}

// Under peer_auth no Touch ID prompt offers or approves a compartment's
// write into its family: the approver words it as access to a project, not as
// the compartment's content going out to the whole family.
func TestAsk_ACompartmentsReleaseTakesNoTouchID(t *testing.T) {
	ctx := context.Background()
	f := newKindFixture(t)
	storetest.FenceFamily(t, f.db, relFamily, core.IsolationConfidential, map[string]core.Isolation{
		relApp: core.IsolationOpen, relVault: core.IsolationConfidential,
	})
	g := NewGrants(GrantsConfig{Approvals: f.svc})
	sess := f.conversation(t, relVault, "ext-touch", agent)
	a, err := g.Ask(access.WithView(ctx, f.view(t, bridge, agent, shell)),
		AskInput{GrantInput: GrantInput{Project: relApp, SessionID: sess}, Write: true})
	require.NoError(t, err)
	facts, err := g.Facts(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, relFamily, facts.ReleasesIn)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	pub, err := key.PublicKey.Bytes()
	require.NoError(t, err)
	sign := func(msg []byte) []byte {
		d := sha256.Sum256(msg)
		sig, err := ecdsa.SignASN1(rand.Reader, key, d[:])
		require.NoError(t, err)
		return sig
	}
	code := f.code(t, store.ApproverTouchID, pub)
	cred, err := f.svc.EnrollTouchID(ctx, "this Mac", code, pub, sign(TouchIDEnrollMessage(code, pub)))
	require.NoError(t, err)
	require.True(t, f.svc.Ways(ctx, "").TouchID, "a Touch ID key is enrolled")
	require.False(t, f.svc.Ways(ctx, a.ID).TouchID, "and this request does not offer it")
	_, err = g.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofTouchID,
		CredentialID: cred.ID, Signature: sign(TouchIDApproveMessage(a.ID, a.Challenge, facts.Digest, facts.Access, For1h))}})
	require.ErrorIs(t, err, ErrTouchIDRelease)
	grant, err := g.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest, Proof: Proof{Kind: ProofDaemon}})
	require.NoError(t, err)
	require.Equal(t, store.GrantAccessWrite, grant.Access)
}
