package warrants

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

// wrGrace is the rig catalog's work_scope grace in the version these tests
// declare.
const wrGrace = 3600

// wrCatalogDoc is the rig's catalog with work_scope's renewal_grace_s.
func wrCatalogDoc() []byte {
	return bytes.Replace(rigCatalogDoc("v1"), []byte(`"max_ttl_s":172800}`),
		[]byte(`"max_ttl_s":172800,"renewal_grace_s":3600}`), 1)
}

// wrRig is a rig whose catalog grants work_scope its grace, with a files
// layer for digest notes.
type wrRig struct {
	*rig
	mgr  *files.Manager
	key  *passkeytest.Key
	cred []byte
}

func newWRRig(t *testing.T, mutate ...func(*config.Warrants)) *wrRig {
	t.Helper()
	r := newRig(t, mutate...)
	_, err := r.svc.DeclareCatalog(r.as(rigExecAcct), wrCatalogDoc())
	require.NoError(t, err)
	mgr, err := files.NewManager(t.TempDir(), r.db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	r.svc.SetNotes(FilesNotes(r.db, mgr.Store()))
	key, err := passkeytest.ES256Key(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	return &wrRig{rig: r, mgr: mgr, key: key, cred: []byte("credential-wr")}
}

// scope is a work_scope request from the dispatcher's session.
func (r *wrRig) scope(sc warrant.Scope) Request {
	return Request{SessionID: r.session, Catalog: rigCatalog, Action: "work_scope", Params: map[string]any{}, Scope: &sc,
		Justification: "a night's work"}
}

func wrBaseScope() warrant.Scope {
	return warrant.Scope{Accounts: []string{rigDispatcher}, Projects: []string{rigProject}, Plans: []string{"example-plan"},
		SessionBudget: 4, RenewalPeriodS: 86400}
}

// sign signs warrant id with the rig's passkey, as WR3's ceremony does.
func (r *wrRig) sign(id string) ([]store.Warrant, error) {
	r.t.Helper()
	target := Target{Warrant: id}
	challenge, err := r.svc.Challenge(r.ctx, target)
	if err != nil {
		return nil, err
	}
	ad := passkeytest.AuthenticatorData("localhost", 0x05, 0)
	cd := passkeytest.ClientDataJSON("webauthn.get", challenge[:], "https://localhost:8081")
	sig, err := r.key.Sign(ad, cd)
	require.NoError(r.t, err)
	return r.svc.AttachPasskeyProof(r.ctx, target, "approver-wr", PasskeyAssertion{CredentialID: r.cred,
		AuthenticatorData: ad, ClientDataJSON: cd, Signature: sig})
}

func (r *wrRig) mustSign(id string) {
	r.t.Helper()
	_, err := r.sign(id)
	require.NoError(r.t, err)
}

// verify verifies stored warrant id with its latest proof at now, as a
// broker pinning the rig's passkey and the grace catalog does.
func (r *wrRig) verify(id string, now time.Time) error {
	r.t.Helper()
	w := r.warrant(id)
	proofs, err := store.WarrantProofsOf(r.ctx, r.db, w)
	require.NoError(r.t, err)
	require.NotEmpty(r.t, proofs)
	return r.verifyBytes(w.Canonical, proofs[len(proofs)-1].Proof, now)
}

func (r *wrRig) verifyBytes(canonical, proof []byte, now time.Time) error {
	r.t.Helper()
	cat, err := warrant.ParseCatalog(wrCatalogDoc())
	require.NoError(r.t, err)
	cose, err := r.key.COSEKey()
	require.NoError(r.t, err)
	keys := warrant.NewKeys("localhost", []string{"https://localhost:8081"}, now)
	require.NoError(r.t, keys.AddPasskey("owner laptop", r.cred, cose))
	v := &warrant.Verifier{Audience: rigExecutor, Catalogs: []*warrant.Catalog{cat}, Keys: keys, Nonces: &warrant.MemoryNonces{}}
	_, err = v.Verify(r.ctx, warrant.Request{Canonical: canonical, Proof: proof, Now: now})
	return err
}

// note writes a digest note in project and answers it as the service reads
// it.
func (r *wrRig) note(project, title, body string) core.Note {
	r.t.Helper()
	id, err := core.NewID()
	require.NoError(r.t, err)
	now := r.clock.Now()
	_, err = r.mgr.WriteNote(r.ctx, core.Note{ID: id, Slug: "digest-" + id[20:], Title: title, Project: project, Body: body,
		Created: now, Updated: now})
	require.NoError(r.t, err)
	n, ok, err := FilesNotes(r.db, r.mgr.Store())(r.ctx, id)
	require.NoError(r.t, err)
	require.True(r.t, ok)
	return n
}

func (r *wrRig) parsed(id string) *warrant.Warrant {
	r.t.Helper()
	w, err := warrant.ParseWarrant(r.warrant(id).Canonical)
	require.NoError(r.t, err)
	return w
}

// A renewal chain: the first scope warrant lives its renewal period plus the
// grace; a renewal (renews alone) keeps catalog, action, audience and scope,
// takes a fresh nonce, names the warrant it renews and the same chain, and
// binds its digest note's body; signing it supersedes the first, which still
// verifies offline until its own expiry; and a renewal of the renewal keeps
// the chain going.
func TestRenewal_Chain(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	fw := r.parsed(first.ID)
	require.Equal(t, first.ID, fw.Chain)
	require.Equal(t, fw.IssuedAt.Add((86400+wrGrace)*time.Second), fw.ExpiresAt)
	require.Equal(t, warrant.TierSigned, fw.Tier)

	// Nothing to renew until the owner signs: a requested scope warrant is
	// changed, not renewed.
	_, err := r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Renews: first.ID})
	require.ErrorIs(t, err, ErrInvalid)
	r.mustSign(first.ID)

	digest := r.note(rigProject, "Yesterday", "## Yesterday\n\nTwo sessions, both within budget.\n")
	r.clock.advance(20 * time.Hour)
	ren, err := r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Renews: first.ID, Attach: digest.ID})
	require.NoError(t, err)
	require.Equal(t, first.ID, ren.Renews)
	require.Equal(t, first.ID, ren.Chain)
	require.Empty(t, ren.Widens)
	require.Equal(t, "https://localhost:8081/console/warrants/"+ren.ID+"/renewal", ren.RenewalURL)
	rw := r.parsed(ren.ID)
	require.Equal(t, fw.Catalog, rw.Catalog)
	require.Equal(t, fw.Action, rw.Action)
	require.Equal(t, fw.Audience, rw.Audience)
	require.Equal(t, fw.Scope, rw.Scope)
	require.Equal(t, first.ID, rw.Renews)
	require.Equal(t, first.ID, rw.Chain)
	require.NotEqual(t, fw.Nonce, rw.Nonce)
	require.Equal(t, []warrant.Attachment{{Note: digest.ID, SHA256: NoteBodyHash(digest.Body)}}, rw.Attachments)
	require.Equal(t, rw.IssuedAt.Add((86400+wrGrace)*time.Second), rw.ExpiresAt)

	// One renewal waits at a time, and only the newest signed warrant renews.
	_, err = r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Renews: first.ID})
	require.ErrorIs(t, err, ErrInvalid)
	require.Contains(t, err.Error(), "replaces="+ren.ID)
	// A renewal is signed alone, never in a batch.
	_, err = r.svc.CreateBatch(r.ctx, []string{ren.ID})
	require.ErrorIs(t, err, ErrInvalid)

	signed, err := r.sign(ren.ID)
	require.NoError(t, err)
	require.Len(t, signed, 1)
	require.Equal(t, store.WarrantSigned, r.warrant(ren.ID).State)
	require.Equal(t, store.WarrantSuperseded, r.warrant(first.ID).State)
	// The requester is told the renewal is signed and the first superseded
	// by it.
	require.Equal(t, []string{store.WarrantSigned, store.WarrantSigned, store.WarrantSuperseded}, r.notices(r.session))
	// The superseded first still verifies offline until its own expiry;
	// brokers use the newest.
	require.NoError(t, r.verify(first.ID, r.clock.Now()))
	require.Equal(t, warrant.CodeExpired, warrant.CodeOf(r.verify(first.ID, fw.ExpiresAt.Add(3*time.Minute))))
	require.NoError(t, r.verify(ren.ID, fw.ExpiresAt.Add(3*time.Minute)))

	// Renewing the superseded first is refused; the renewal renews on.
	_, err = r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Renews: first.ID})
	require.ErrorIs(t, err, ErrInvalid)
	again := r.request(Request{SessionID: r.session, Renews: ren.ID})
	require.Equal(t, first.ID, again.Chain)
	r.mustSign(again.ID)
	require.Equal(t, store.WarrantSuperseded, r.warrant(ren.ID).State)
	links, err := store.WarrantChain(r.ctx, r.db, first.ID)
	require.NoError(t, err)
	require.Len(t, links, 3)

	// A renewal keeps its catalog and action.
	_, err = r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Catalog: rigCatalog, Action: "merge_change",
		Renews: again.ID})
	require.ErrorIs(t, err, ErrInvalid)
	// attach goes with a renewal only.
	plain := r.scope(wrBaseScope())
	plain.Attach = digest.ID
	_, err = r.svc.Request(r.as(rigDispatcher), plain)
	require.ErrorIs(t, err, ErrInvalid)
}

// A renewal may widen the scope -- an account, a bigger budget, urgent on, a
// longer period -- and each widening is flagged, to the requester and on
// the owner's page; narrowing is not.
func TestRenewal_WideningFlagged(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)

	narrower := wrBaseScope()
	narrower.Plans, narrower.SessionBudget = nil, 2
	n := r.request(Request{SessionID: r.session, Renews: first.ID, Scope: &narrower})
	require.Empty(t, n.Widens)
	info, err := r.svc.Renewal(r.ctx, n.ID)
	require.NoError(t, err)
	require.False(t, Widening(info.Changes))
	require.Equal(t, []ScopeChange{
		{Field: "plans", Removed: []string{"example-plan"}},
		{Field: "session_budget", From: "4", To: "2"},
	}, info.Changes)
	require.Equal(t, rigDispatcher, info.AttachedBy)
	require.False(t, info.ByConsole)

	wider := wrBaseScope()
	wider.Accounts = append(wider.Accounts, rigOther)
	wider.SessionBudget, wider.Urgent, wider.RenewalPeriodS = 9, true, 90000
	changed := Request{SessionID: r.session, Catalog: rigCatalog, Action: "work_scope", Replaces: n.ID, Scope: &wider}
	w, err := r.svc.Request(r.as(rigDispatcher), changed)
	require.NoError(t, err)
	require.Equal(t, n.ID, w.Replaces)
	require.Equal(t, first.ID, w.Renews, "a change of a renewal renews the same warrant")
	require.Equal(t, []string{"accounts", "session_budget", "urgent", "renewal_period_s"}, w.Widens)
	info, err = r.svc.Renewal(r.ctx, w.ID)
	require.NoError(t, err)
	require.True(t, Widening(info.Changes))
	require.Equal(t, ScopeChange{Field: "accounts", Added: []string{rigOther}, Widens: true}, info.Changes[0])

	// Changed params are flagged too: Seamless cannot rank the action's own.
	prev := r.parsed(first.ID)
	next := r.parsed(w.ID)
	next.Params = map[string]any{"x": "y"}
	require.Contains(t, ScopeChanges(prev, next), ScopeChange{Field: "params", From: "{}", To: `{"x":"y"}`, Widens: true})
}

// Expiry and grace: a scope warrant lives its period plus the catalog's
// grace, never cut to fit; it takes no expires_in. A renewal's expiry runs
// from its signature: readying a stale one makes its bytes again, at now +
// period + grace.
func TestRenewal_ExpiryAndGrace(t *testing.T) {
	r := newWRRig(t)
	for name, mut := range map[string]func(*Request){
		"no period":         func(q *Request) { q.Scope.RenewalPeriodS = 0 },
		"over max_ttl_s":    func(q *Request) { q.Scope.RenewalPeriodS = 172800 - wrGrace + 1 },
		"expires_in":        func(q *Request) { q.ExpiresIn = time.Hour },
		"scope on a renews": func(q *Request) { q.Renews = "01M99AG755W5MAGJSTJA26GZT6" },
	} {
		q := r.scope(wrBaseScope())
		mut(&q)
		_, err := r.svc.Request(r.as(rigDispatcher), q)
		require.Error(t, err, name)
	}
	longest := wrBaseScope()
	longest.RenewalPeriodS = 172800 - wrGrace
	l := r.request(r.scope(longest))
	require.Equal(t, 172800*time.Second, r.parsed(l.ID).ExpiresAt.Sub(r.parsed(l.ID).IssuedAt))

	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	digest := r.note(rigProject, "Digest", "one session\n")
	ren := r.request(Request{SessionID: r.session, Renews: first.ID, Attach: digest.ID})
	saw := map[string]string{digest.ID: NoteBodyHash(digest.Body)}

	// Fresh: readying changes nothing.
	got, err := r.svc.PrepareRenewal(r.ctx, ren.ID, saw)
	require.NoError(t, err)
	require.Equal(t, ren.ID, got.ID)
	// The page must say which body it showed, and that body must be the
	// note's now.
	_, err = r.svc.PrepareRenewal(r.ctx, ren.ID, nil)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = r.svc.PrepareRenewal(r.ctx, ren.ID, map[string]string{digest.ID: NoteBodyHash("another body")})
	require.ErrorIs(t, err, ErrNoteChanged)

	// Stale: made again from now, superseding the old record.
	r.clock.advance(RenewalFresh + time.Minute)
	got, err = r.svc.PrepareRenewal(r.ctx, ren.ID, saw)
	require.NoError(t, err)
	require.NotEqual(t, ren.ID, got.ID)
	require.Equal(t, ren.ID, got.ReissueOf)
	gw := r.parsed(got.ID)
	now := r.clock.Now().Truncate(time.Second)
	require.Equal(t, now, gw.IssuedAt)
	require.Equal(t, now.Add((86400+wrGrace)*time.Second), gw.ExpiresAt)
	require.Equal(t, first.ID, gw.Renews)
	require.Equal(t, first.ID, gw.Chain)
	require.NotEqual(t, r.parsed(ren.ID).Nonce, gw.Nonce)
	require.Equal(t, store.WarrantSuperseded, r.warrant(ren.ID).State)
	require.Contains(t, r.notices(r.session), store.WarrantSuperseded)
	r.mustSign(got.ID)
	require.NoError(t, r.verify(got.ID, gw.ExpiresAt.Add(-time.Minute)))
	require.Equal(t, warrant.CodeExpired, warrant.CodeOf(r.verify(got.ID, gw.ExpiresAt.Add(3*time.Minute))))

	// A note edited after the renewal was filed is bound as the owner read
	// it.
	second := r.request(Request{SessionID: r.session, Renews: got.ID, Attach: digest.ID})
	_, err = r.mgr.MutateNote(r.ctx, digest.FilePath, func(_ context.Context, n core.Note) (core.Note, error) {
		n.Body = "two sessions\n"
		return n, nil
	})
	require.NoError(t, err)
	edited, ok, err := FilesNotes(r.db, r.mgr.Store())(r.ctx, digest.ID)
	require.NoError(t, err)
	require.True(t, ok)
	prepared, err := r.svc.PrepareRenewal(r.ctx, second.ID, map[string]string{digest.ID: NoteBodyHash(edited.Body)})
	require.NoError(t, err)
	require.NotEqual(t, second.ID, prepared.ID)
	require.Equal(t, NoteBodyHash(edited.Body), r.parsed(prepared.ID).Attachments[0].SHA256)
}

// The validity read returns the chain's newest signed warrant: its bytes and
// proof, which verify, and its expiry as valid_until; an executor and a
// configured requester may read it; anyone else is refused.
func TestValidity_LatestValidExpiry(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	v, err := r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityNone, v.Status, "nothing signed yet")
	r.mustSign(first.ID)
	r.clock.advance(time.Hour)
	ren := r.request(Request{SessionID: r.session, Renews: first.ID})
	v, err = r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityValid, v.Status)
	require.Equal(t, first.ID, v.Warrant.ID, "a renewal waiting for the owner is not in force")
	r.mustSign(ren.ID)

	v, err = r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityValid, v.Status)
	require.Equal(t, ren.ID, v.Warrant.ID)
	require.Equal(t, r.warrant(ren.ID).ExpiresAt, *v.ValidUntil)
	require.True(t, v.ValidUntil.After(r.warrant(first.ID).ExpiresAt))
	require.NotNil(t, v.Proof)
	require.NoError(t, r.verifyBytes(v.Warrant.Canonical, v.Proof.Proof, r.clock.Now()))

	// The dispatcher and the owner's agents read it too.
	for _, who := range []struct {
		ctx     context.Context
		session string
	}{{r.as(rigDispatcher), r.session}, {r.as("owner"), r.owner}} {
		got, err := r.svc.Validity(who.ctx, ValidityRequest{SessionID: who.session, Chain: first.ID})
		require.NoError(t, err)
		require.Equal(t, ValidityValid, got.Status)
		require.Equal(t, ren.ID, got.Warrant.ID)
	}
	// An unlisted account is refused and recorded; an unknown chain reads
	// none.
	_, err = r.svc.Validity(r.as(rigOther), ValidityRequest{Chain: first.ID})
	require.ErrorIs(t, err, ErrNotRequester)
	v, err = r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: "01M99AG755W5MAGJSTJA26GZT6"})
	require.NoError(t, err)
	require.Equal(t, ValidityNone, v.Status)
	require.Nil(t, v.Warrant)

	// A chain filed from a confidential project reads none to a session that
	// may not read it, and valid to one working in it.
	ownerFenced := r.newSession(r.as("owner"), rigFenced)
	fenced := r.scope(wrBaseScope())
	fenced.SessionID = ownerFenced
	f, err := r.svc.Request(r.as("owner"), fenced)
	require.NoError(t, err)
	r.mustSign(f.ID)
	got, err := r.svc.Validity(r.as("owner"), ValidityRequest{SessionID: r.owner, Chain: f.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityNone, got.Status)
	require.Nil(t, got.Warrant)
	got, err = r.svc.Validity(r.as(rigDispatcher), ValidityRequest{SessionID: r.session, Chain: f.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityNone, got.Status)
	got, err = r.svc.Validity(r.as("owner"), ValidityRequest{SessionID: ownerFenced, Chain: f.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityValid, got.Status)
	got, err = r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: f.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityValid, got.Status, "its executor reads it")
}

// An expired chain reads expired, with its last expiry as valid_until; a
// renewal still renews it, and is valid again once signed.
func TestValidity_ExpiredChain(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	until := r.warrant(first.ID).ExpiresAt
	r.clock.advance(until.Sub(r.clock.Now()) + time.Second)
	v, err := r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityExpired, v.Status)
	require.Equal(t, until, *v.ValidUntil)
	require.Equal(t, store.WarrantExpired, r.warrant(first.ID).State)

	ren := r.request(Request{SessionID: r.session, Renews: first.ID})
	r.mustSign(ren.ID)
	require.Equal(t, store.WarrantExpired, r.warrant(first.ID).State, "an expired warrant stays expired")
	v, err = r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityValid, v.Status)
	require.Equal(t, ren.ID, v.Warrant.ID)
}

// A revoked chain reads revoked, on Seamless's word alone (no bytes, no
// proof), even though the warrant it superseded would still verify offline;
// it renews no more, and a renewal signed after a revocation is refused.
func TestValidity_RevokedChain(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	ren := r.request(Request{SessionID: r.session, Renews: first.ID})
	// The owner revokes the warrant the waiting renewal renews: the renewal
	// can no longer be signed.
	_, err := r.svc.Revoke(r.ctx, first.ID, "console")
	require.NoError(t, err)
	_, err = r.sign(ren.ID)
	require.ErrorIs(t, err, store.ErrWarrantState)
	require.Equal(t, store.WarrantRequested, r.warrant(ren.ID).State, "nothing is signed")

	v, err := r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityRevoked, v.Status)
	require.Nil(t, v.ValidUntil)
	require.Nil(t, v.Proof)
	require.Equal(t, first.ID, v.Warrant.ID)
	_, err = r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Renews: first.ID})
	require.ErrorIs(t, err, ErrInvalid)
	require.Contains(t, err.Error(), "revoked")

	// Revoking the newest of a renewed chain: revoked, while the older one
	// it superseded still verifies offline.
	r2 := newWRRig(t)
	a := r2.request(r2.scope(wrBaseScope()))
	r2.mustSign(a.ID)
	b := r2.request(Request{SessionID: r2.session, Renews: a.ID})
	r2.mustSign(b.ID)
	_, err = r2.svc.Revoke(r2.ctx, b.ID, "console")
	require.NoError(t, err)
	v, err = r2.svc.Validity(r2.as(rigExecAcct), ValidityRequest{Chain: a.ID})
	require.NoError(t, err)
	require.Equal(t, ValidityRevoked, v.Status)
	require.NoError(t, r2.verify(a.ID, r2.clock.Now()), "the offline bytes still verify: the broker honors the revocation")
	info, err := r2.svc.Chain(r2.ctx, a.ID)
	require.NoError(t, err)
	require.Nil(t, info.Renewable)
}

// The pending read (warrant_list chain=<id> pending=true): what became of the
// chain's newest request that was never signed and is newer than its newest
// signed warrant -- requested, declined, withdrawn, expired, superseded or
// none -- with its id, read by the executor whatever its cleared_for (here
// empty) and by a requester as the fence allows; without pending the answer
// carries none of it.
func TestValidity_Pending(t *testing.T) {
	r := newWRRig(t, func(c *config.Warrants) { c.Executors[0].ClearedFor = nil })
	read := func(ctx context.Context, session, chain string) Validity {
		t.Helper()
		v, err := r.svc.Validity(ctx, ValidityRequest{SessionID: session, Chain: chain, Pending: true})
		require.NoError(t, err)
		return v
	}
	exec := func(chain string) Validity { t.Helper(); return read(r.as(rigExecAcct), "", chain) }
	requireRequest := func(v Validity, status, request, id string) {
		t.Helper()
		require.Equal(t, status, v.Status)
		require.Equal(t, request, v.Request)
		require.Equal(t, id, v.RequestID)
	}

	// Waiting for the owner: requested, to the executor and the requester.
	require.Empty(t, r.cfg.Executors[0].ClearedFor)
	first := r.request(r.scope(wrBaseScope()))
	requireRequest(exec(first.ID), ValidityNone, store.WarrantRequested, first.ID)
	requireRequest(read(r.as(rigDispatcher), r.session, first.ID), ValidityNone, store.WarrantRequested, first.ID)
	plain, err := r.svc.Validity(r.as(rigExecAcct), ValidityRequest{Chain: first.ID})
	require.NoError(t, err)
	require.Equal(t, Validity{Chain: first.ID, Status: ValidityNone}, plain, "without pending, nothing is added")

	// The owner declines it, and nothing else reports it.
	_, err = r.svc.Decline(r.ctx, first.ID, "console")
	require.NoError(t, err)
	requireRequest(exec(first.ID), ValidityNone, store.WarrantDeclined, first.ID)

	// The requester withdraws one.
	second := r.request(r.scope(wrBaseScope()))
	_, err = r.svc.Withdraw(r.as(rigDispatcher), r.session, second.ID)
	require.NoError(t, err)
	requireRequest(exec(second.ID), ValidityNone, store.WarrantWithdrawn, second.ID)

	// A changed first request starts a chain of its own: the old chain's
	// request reads superseded, the new chain's requested.
	third := r.request(r.scope(wrBaseScope()))
	narrower := wrBaseScope()
	narrower.SessionBudget = 3
	change := r.scope(narrower)
	change.Replaces = third.ID
	changed := r.request(change)
	require.Equal(t, changed.ID, r.warrant(changed.ID).Chain)
	requireRequest(exec(third.ID), ValidityNone, store.WarrantSuperseded, third.ID)
	requireRequest(exec(changed.ID), ValidityNone, store.WarrantRequested, changed.ID)

	// Signed: no request newer than the warrant in force. A renewal waits
	// beside the valid warrant, and reads none again once signed.
	r.mustSign(changed.ID)
	requireRequest(exec(changed.ID), ValidityValid, ValidityNone, "")
	ren := r.request(Request{SessionID: r.session, Renews: changed.ID})
	v := exec(changed.ID)
	requireRequest(v, ValidityValid, store.WarrantRequested, ren.ID)
	require.Equal(t, changed.ID, v.Warrant.ID)
	r.mustSign(ren.ID)
	requireRequest(exec(changed.ID), ValidityValid, ValidityNone, "")

	// A renewal the owner never acts on expires.
	late := r.request(Request{SessionID: r.session, Renews: ren.ID})
	r.clock.advance(r.warrant(late.ID).ExpiresAt.Sub(r.clock.Now()) + time.Second)
	requireRequest(exec(changed.ID), ValidityExpired, store.WarrantExpired, late.ID)

	// An unknown chain reads none.
	requireRequest(exec("01M99AG755W5MAGJSTJA26GZT6"), ValidityNone, ValidityNone, "")

	// A request filed from a confidential project reads none to a requester
	// whose session may not read it, and requested to one working in it and
	// to the executor; once signed, its renewal from there is fenced the same
	// way, as is the whole chain.
	ownerFenced := r.newSession(r.as("owner"), rigFenced)
	fenced := r.scope(wrBaseScope())
	fenced.SessionID = ownerFenced
	f, err := r.svc.Request(r.as("owner"), fenced)
	require.NoError(t, err)
	requireRequest(read(r.as(rigDispatcher), r.session, f.ID), ValidityNone, ValidityNone, "")
	requireRequest(read(r.as("owner"), r.owner, f.ID), ValidityNone, ValidityNone, "")
	requireRequest(read(r.as(rigDispatcher), "", f.ID), ValidityNone, ValidityNone, "")
	requireRequest(read(r.as("owner"), ownerFenced, f.ID), ValidityNone, store.WarrantRequested, f.ID)
	requireRequest(exec(f.ID), ValidityNone, store.WarrantRequested, f.ID)
	r.mustSign(f.ID)
	fr, err := r.svc.Request(r.as("owner"), Request{SessionID: ownerFenced, Renews: f.ID})
	require.NoError(t, err)
	v = read(r.as(rigDispatcher), r.session, f.ID)
	requireRequest(v, ValidityNone, ValidityNone, "")
	require.Nil(t, v.Warrant)
	requireRequest(read(r.as("owner"), ownerFenced, f.ID), ValidityValid, store.WarrantRequested, fr.ID)
	requireRequest(exec(f.ID), ValidityValid, store.WarrantRequested, fr.ID)

	// An unlisted account is still refused.
	_, err = r.svc.Validity(r.as(rigOther), ValidityRequest{Chain: first.ID, Pending: true})
	require.ErrorIs(t, err, ErrNotRequester)
}

// The change rule: while a scope warrant waits for the owner, any requester
// listed for its action may change it (and list it); once the owner signs or
// declines it, nobody can. A renewal is a new requested warrant, changeable
// again until the owner decides.
func TestScopeChange_BeforeAndAfterTheOwnersDecision(t *testing.T) {
	r := newWRRig(t)
	s1 := r.request(r.scope(wrBaseScope()))

	// The owner's agent sees the dispatcher's scope warrant, and changes it.
	views, err := r.svc.List(r.as("owner"), ListRequest{SessionID: r.owner})
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.Equal(t, s1.ID, views[0].Warrant.ID)
	narrower := wrBaseScope()
	narrower.SessionBudget = 3
	change := r.scope(narrower)
	change.SessionID, change.Replaces = r.owner, s1.ID
	s2, err := r.svc.Request(r.as("owner"), change)
	require.NoError(t, err)
	require.Equal(t, store.WarrantSuperseded, r.warrant(s1.ID).State)
	// And the dispatcher changes it back.
	back := r.scope(wrBaseScope())
	back.Replaces = s2.ID
	s3 := r.request(back)

	// Signed: nobody changes it.
	r.mustSign(s3.ID)
	for _, who := range []struct {
		ctx     context.Context
		session string
	}{{r.as(rigDispatcher), r.session}, {r.as("owner"), r.owner}} {
		q := r.scope(narrower)
		q.SessionID, q.Replaces = who.session, s3.ID
		_, err := r.svc.Request(who.ctx, q)
		require.ErrorIs(t, err, ErrInvalid)
		require.Contains(t, err.Error(), "signed")
	}

	// Its renewal is requested, so changeable again -- by the owner's agent
	// too -- until the owner declines it.
	ren := r.request(Request{SessionID: r.session, Renews: s3.ID})
	q := Request{SessionID: r.owner, Renews: s3.ID, Replaces: ren.ID, Scope: &narrower}
	ren2, err := r.svc.Request(r.as("owner"), q)
	require.NoError(t, err)
	require.Equal(t, s3.ID, ren2.Renews)
	_, err = r.svc.Decline(r.ctx, ren2.ID, "console")
	require.NoError(t, err)
	_, err = r.svc.Request(r.as(rigDispatcher), Request{SessionID: r.session, Catalog: rigCatalog, Action: "work_scope",
		Replaces: ren2.ID})
	require.ErrorIs(t, err, ErrInvalid)
	require.Contains(t, err.Error(), "declined")

	// A scope warrant filed from a confidential project: the owner's agent,
	// in a project that may not read it, neither lists nor changes it.
	fenced := r.scope(wrBaseScope())
	fenced.SessionID = r.fenced
	f := r.request(fenced)
	views, err = r.svc.List(r.as("owner"), ListRequest{SessionID: r.owner})
	require.NoError(t, err)
	for _, v := range views {
		require.NotEqual(t, f.ID, v.Warrant.ID)
	}
	q = r.scope(narrower)
	q.SessionID, q.Replaces = r.owner, f.ID
	_, err = r.svc.Request(r.as("owner"), q)
	require.ErrorIs(t, err, ErrNotFound)
	// An action warrant stays its requester's alone.
	m := r.request(r.mergeChange())
	views, err = r.svc.List(r.as("owner"), ListRequest{SessionID: r.owner, ID: m.ID})
	require.ErrorIs(t, err, ErrNotFound)
	require.Empty(t, views)
}

// The owner renews from the console: the owner is the requester (session
// console), the renewal sits in the renewed warrant's project, no requester
// entry or cap applies, and the digest note is labeled the owner's.
func TestRenewByOwner(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	digest := r.note(rigFenced, "Owner's digest", "read before renewing\n")
	narrower := wrBaseScope()
	narrower.Accounts = nil
	res, err := r.svc.RenewByOwner(r.ctx, first.ID, OwnerRenewal{Scope: &narrower, Attach: digest.ID, Justification: "daily"})
	require.NoError(t, err)
	w := r.warrant(res.ID)
	require.Equal(t, "owner", w.RequesterAccount)
	require.Empty(t, w.RequesterSession)
	require.Equal(t, rigProject, w.Project)
	pw := r.parsed(res.ID)
	require.Equal(t, ConsoleSession, pw.Requester.Session)
	require.Equal(t, digest.ID, pw.Attachments[0].Note)
	info, err := r.svc.Renewal(r.ctx, res.ID)
	require.NoError(t, err)
	require.True(t, info.ByConsole)
	require.Equal(t, "owner", info.AttachedBy)
	trs, err := store.WarrantTransitionsOf(r.ctx, r.db, res.ID)
	require.NoError(t, err)
	require.Equal(t, store.WarrantActor{Kind: store.WarrantByOwner, ID: ConsoleSession}, trs[0].By)

	// The owner changes no requester's warrant from here: a second renewal
	// waits on the first.
	_, err = r.svc.RenewByOwner(r.ctx, first.ID, OwnerRenewal{})
	require.ErrorIs(t, err, ErrInvalid)
	_, err = r.svc.RenewByOwner(r.ctx, r.request(r.mergeChange()).ID, OwnerRenewal{})
	require.ErrorIs(t, err, ErrNotFound)
}

// No requester changes the owner's renewal from the console: neither the
// dispatcher listed for its action nor the owner's own agent, so no agent
// picks what the owner then signs. A requester's renewal of the chain waits
// until the owner decides the console's, and is not pointed at replaces.
func TestRenewByOwner_NoRequesterChangesIt(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	res, err := r.svc.RenewByOwner(r.ctx, first.ID, OwnerRenewal{Justification: "daily"})
	require.NoError(t, err)
	before := r.warrant(res.ID)

	wider := wrBaseScope()
	wider.SessionBudget++
	for _, who := range []struct {
		ctx     context.Context
		session string
	}{{r.as(rigDispatcher), r.session}, {r.as("owner"), r.owner}} {
		_, err := r.svc.Request(who.ctx, Request{SessionID: who.session, Renews: first.ID, Replaces: res.ID, Scope: &wider})
		require.ErrorIs(t, err, ErrInvalid, who.session)
		require.Contains(t, err.Error(), "the owner's renewal from the console, and no requester changes it", who.session)

		_, err = r.svc.Request(who.ctx, Request{SessionID: who.session, Renews: first.ID, Scope: &wider})
		require.ErrorIs(t, err, ErrInvalid, who.session)
		require.Contains(t, err.Error(), "the owner's renewal from the console", who.session)
		require.NotContains(t, err.Error(), "replaces=", who.session)
	}
	after := r.warrant(res.ID)
	require.Equal(t, store.WarrantRequested, after.State)
	require.Equal(t, before.Hash, after.Hash)

	// Declined, the chain is the requesters' to renew again.
	_, err = r.svc.Decline(r.ctx, res.ID, "console")
	require.NoError(t, err)
	ren := r.request(Request{SessionID: r.session, Renews: first.ID})
	require.Equal(t, first.ID, r.warrant(ren.ID).Renews)
}

// A scope warrant is never claimed: it is in force while valid, and an
// executor reads it with the validity read.
func TestClaim_ScopeWarrantRefused(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	_, err := r.svc.Claim(r.as(rigExecAcct), first.ID, first.Hash)
	require.ErrorIs(t, err, store.ErrWarrantState)
	require.Contains(t, err.Error(), "warrant_list chain="+first.ID)
}

// The renewal events: warrant.renewed (renews, chain), the renewed
// warrant's warrant.superseded, warrant.expiring once at expires_at minus
// warrants.expiring_lead, and warrant.expired with the state it left.
func TestRenewal_Events(t *testing.T) {
	r := newWRRig(t)
	first := r.request(r.scope(wrBaseScope()))
	r.mustSign(first.ID)
	ren := r.request(Request{SessionID: r.session, Renews: first.ID})
	r.mustSign(ren.ID)
	renewed := wrPayloads(t, r.rig, core.EventWarrantRenewed)
	require.Len(t, renewed, 1)
	require.Equal(t, map[string]any{"catalog": rigCatalog, "warrant_action": "work_scope", "renews": first.ID, "chain": first.ID,
		"executor": rigExecutor}, renewed[0])
	superseded := wrPayloads(t, r.rig, core.EventWarrantSuperseded)
	require.Len(t, superseded, 1)
	require.Equal(t, store.WarrantReasonRenewed, superseded[0]["warrant_reason"])
	require.Equal(t, ren.ID, superseded[0]["superseded_by"])

	// warrant.expiring: once, within the lead of the renewal's expiry, and
	// never for the superseded first.
	until := r.warrant(ren.ID).ExpiresAt
	r.clock.advance(until.Sub(r.clock.Now()) - time.Duration(r.cfg.ExpiringLead) + time.Minute)
	r.svc.Sweep(r.ctx)
	r.svc.Sweep(r.ctx)
	expiring := wrPayloads(t, r.rig, core.EventWarrantExpiring)
	require.Len(t, expiring, 1)
	require.Equal(t, first.ID, expiring[0]["chain"])
	require.Equal(t, ren.ID, wrItemIDs(t, r.rig, core.EventWarrantExpiring)[0])

	r.clock.advance(time.Duration(r.cfg.ExpiringLead))
	r.svc.Sweep(r.ctx)
	expired := wrPayloads(t, r.rig, core.EventWarrantExpired)
	require.Len(t, expired, 1)
	require.Equal(t, store.WarrantSigned, expired[0]["from"])
	require.Equal(t, first.ID, expired[0]["chain"])
}

func wrPayloads(t *testing.T, r *rig, kind core.EventKind) []map[string]any {
	t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT payload FROM events WHERE kind = ? ORDER BY rowid`, string(kind))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	for rows.Next() {
		var raw string
		require.NoError(t, rows.Scan(&raw))
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		out = append(out, m)
	}
	require.NoError(t, rows.Err())
	return out
}

func wrItemIDs(t *testing.T, r *rig, kind core.EventKind) []string {
	t.Helper()
	rows, err := r.db.QueryContext(r.ctx, `SELECT item_id FROM events WHERE kind = ? ORDER BY rowid`, string(kind))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		out = append(out, id)
	}
	require.NoError(t, rows.Err())
	return out
}
