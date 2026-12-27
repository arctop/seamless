package approval

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/passkey/passkeytest"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// A paired phone's proof in the approve core (plan:phone-app, step A5; design
// sections 5, 6 and 14): what it approves, what it binds, where it is
// accepted, and what refuses it. The message is built here the way the
// phone's decisions build it (internal/console), from the server's own state.

// proofOn turns the phones feature on for the fixture's service, and lets a
// test say which phone's session a request is in (proofIn): the mark the
// owner API's edge makes, which nothing outside internal/devices can.
func proofOn(f *reqFixture) {
	f.svc.cfg.Phones = true
	f.svc.cfg.PhoneSession = proofSessionOf
}

type proofSessionKey struct{}

// proofIn is ctx as a request in a session of phone p.
func proofIn(ctx context.Context, p proofPhone) context.Context {
	return context.WithValue(ctx, proofSessionKey{}, p.phone.ID)
}

// proofSessionOf reads proofIn's mark.
func proofSessionOf(ctx context.Context) (string, bool) {
	device, ok := ctx.Value(proofSessionKey{}).(string)
	return device, ok
}

// proofMessage is the message a phone signs to approve request a over facts,
// with the access and the duration chosen.
func proofMessage(t *testing.T, a store.AccessApproval, facts Facts, p proofPhone, accessWord, duration string) phonemsg.Decision {
	t.Helper()
	canonical, err := CanonicalFacts(facts)
	require.NoError(t, err)
	return phonemsg.Decision{
		Bind:       phonemsg.Values{needs.BindChallenge: phonemsg.Bytes(a.Challenge), needs.BindFacts: phonemsg.Hash(canonical)},
		Challenge:  []byte("a ticket's challenge, 32 bytes.."),
		Credential: p.cred.ID,
		Decision:   needs.Approve,
		Device:     p.phone.ID,
		Items:      []phonemsg.Item{{ID: needs.ItemID(needs.Access, a.ID), Hash: phonemsg.Hash([]byte("the item as the phone drew it"))}},
		Params:     phonemsg.Values{needs.ParamAccess: accessWord, needs.ParamDuration: duration},
		Ticket:     "v1.1798300000.dGlja2V0LW5vbmNl",
	}
}

// proofSigned is the decision that carries m, signed by key, as the phone's
// decisions hand it to the approve core.
func proofSigned(t *testing.T, a store.AccessApproval, facts Facts, device string, m phonemsg.Decision, key *ecdsa.PrivateKey,
	accessWord, duration string) Decision {
	t.Helper()
	msg, err := m.Message()
	require.NoError(t, err)
	return Decision{ID: a.ID, Duration: duration, Digest: facts.Digest, Access: accessWord,
		Proof: Proof{Kind: ProofPhone, Phone: &PhoneProof{Device: device, Decision: m, Signature: proofSign(t, key, msg)}}}
}

// proofDecision is p's signed approval of request a with the access and the
// duration chosen, over the facts as they stand.
func proofDecision(t *testing.T, svc *Service, a store.AccessApproval, p proofPhone, accessWord, duration string) Decision {
	t.Helper()
	facts, err := svc.Facts(context.Background(), a.ID)
	require.NoError(t, err)
	return proofSigned(t, a, facts, p.phone.ID, proofMessage(t, a, facts, p, accessWord, duration), p.key, accessWord, duration)
}

// proofStatus is request id's status and who decided it.
func proofStatus(t *testing.T, f *reqFixture, id string) (string, string) {
	t.Helper()
	row, err := store.AccessApprovalByID(context.Background(), f.db, id)
	require.NoError(t, err)
	return row.Status, row.DecidedBy
}

// proofPeerWorld is the peer tier with confidential projects beside the
// locked ones, the read grants riding the approval service.
func proofPeerWorld(t *testing.T) (*reqFixture, *Grants) {
	t.Helper()
	f := newReqFixture(t)
	ctx := context.Background()
	for _, slug := range []string{confHR, confPayroll} {
		_, err := store.EnsureProject(ctx, f.db, slug, slug)
		require.NoError(t, err)
		require.NoError(t, store.SetProjectIsolation(ctx, f.db, slug, core.IsolationConfidential))
	}
	f.svc.cfg.ForceLocked = []string{lockFin, lockLeg}
	return f, NewGrants(GrantsConfig{Approvals: f.svc})
}

// A phone's key approves what a passkey approves: a lock's lease and its
// refresh, a read grant read-only and read and write, a move, and a move that
// also opens a lock. Each names proof phone, the credential and the phone.
func TestProvePhone_ApprovesALeaseARefreshAGrantAndAMove(t *testing.T) {
	f, g := proofPeerWorld(t)
	proofOn(f)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)

	// A lock's request, then its refresh.
	sess := f.session(t, "cc/fin", "/work/ops", agent)
	lock := f.request(t, lockFin, sess, bridge, agent, shell)
	lease, err := f.svc.Approve(ctx, proofDecision(t, f.svc, lock, p, "read-write", For1h))
	require.NoError(t, err)
	require.Equal(t, f.now.Add(time.Hour), lease.ExpiresAt)
	status, by := proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalApproved, status)
	require.Equal(t, p.cred.ID, by, "the approval names the phone's credential")
	approved := f.eventsOf(t, core.EventAccessApproved)
	require.Len(t, approved, 1)
	require.Equal(t, ProofPhone, approved[0].Payload["proof"])
	require.Equal(t, p.cred.ID, approved[0].Payload["credential"])
	require.Equal(t, p.phone.ID, approved[0].Payload["device"])
	require.NotNil(t, proofLastUsed(t, f.db, p.cred.ID), "the key's use is recorded")

	f.now = lease.ExpiresAt.Add(-access.ExpiryWarning)
	refresh, err := f.svc.Request(ctx, RequestInput{Project: lockFin, View: f.view(t, bridge, agent, shell), SessionID: sess})
	require.NoError(t, err)
	require.Equal(t, store.AccessKindRefresh, refresh.Kind)
	_, err = f.svc.Approve(ctx, proofDecision(t, f.svc, refresh, p, "read-write", For4h))
	require.NoError(t, err)

	// A move into a confidential project, and one that also opens a lock.
	mover := f.session(t, "cc/ops", "/work/ops", other)
	mctx := access.WithView(ctx, f.view(t, otherBr, other, shell))
	move, err := g.Ask(mctx, AskInput{GrantInput: GrantInput{Project: lockLeg, SessionID: mover}})
	require.NoError(t, err)
	require.Equal(t, store.AccessKindMove, move.Kind)
	mf, err := g.Facts(ctx, move.ID)
	require.NoError(t, err)
	require.True(t, mf.Locked)
	done, err := g.ApproveMove(ctx, proofDecision(t, f.svc, move, p, mf.Access, For1h))
	require.NoError(t, err)
	require.NotNil(t, done.Lease, "the move's lease opens the lock")
	require.Equal(t, p.cred.ID, advMoveDecided(t, f, move.ID).DecidedBy)
	moved := f.eventsOf(t, core.EventAccessApproved)
	require.Equal(t, ProofPhone, moved[0].Payload["proof"])
	require.Equal(t, p.cred.ID, moved[0].Payload["credential"])

	// A read grant between confidential projects: read-only, then, for a
	// second asker, read and write. The access is the one the message names.
	for i, word := range []string{"read-only", "read-write"} {
		proc := access.ProcessToken{PID: int32(700 + i), Version: uint64(7000 + i), Boot: boot}
		home := f.session(t, "cc/hr"+word, "/work/hr", proc)
		_, err = f.db.ExecContext(ctx, `UPDATE sessions SET project_slug = ? WHERE id = ?`, confHR, home)
		require.NoError(t, err)
		grant, err := g.Ask(access.WithView(ctx, f.view(t, proc, shell)), AskInput{GrantInput: GrantInput{Project: confPayroll, SessionID: home},
			Write: true})
		require.NoError(t, err)
		require.Equal(t, store.AccessKindGrant, grant.Kind)
		gf, err := g.Facts(ctx, grant.ID)
		require.NoError(t, err)
		require.Equal(t, []string{"read-only", "read-write"}, gf.AccessChoices)

		// Signed for one access, offered for the other: refused, either way
		// round, and nothing is granted.
		otherWord := map[string]string{"read-only": "read-write", "read-write": "read-only"}[word]
		lifted := proofDecision(t, f.svc, grant, p, word, For1h)
		lifted.Access = otherWord
		_, err = g.Approve(ctx, lifted)
		require.ErrorIs(t, err, ErrPhoneParams, "a signature for %s approves no %s", word, otherWord)
		// The access left to the default where the facts offer a choice.
		unnamed := proofDecision(t, f.svc, grant, p, "read-only", For1h)
		unnamed.Access = ""
		_, err = g.Approve(ctx, unnamed)
		require.ErrorIs(t, err, ErrPhoneParams, "the decision names the access the message names")

		granted, err := g.Approve(ctx, proofDecision(t, f.svc, grant, p, word, For1h))
		require.NoError(t, err)
		require.Equal(t, p.cred.ID, granted.DecidedBy)
		want := store.GrantAccessRead
		if word == "read-write" {
			want = store.GrantAccessWrite
		}
		require.Equal(t, want, granted.Access)
	}
	events := f.eventsOf(t, core.EventAccessGranted)
	require.Len(t, events, 2)
	for _, e := range events {
		require.Equal(t, ProofPhone, e.Payload["proof"])
		require.Equal(t, p.cred.ID, e.Payload["credential"])
		require.Equal(t, p.phone.ID, e.Payload["device"])
	}
}

// A tab request is approved by a phone's key, as by a passkey: the refusal
// of a Touch ID proof stays Touch ID's.
func TestProvePhone_ApprovesATabRequest(t *testing.T) {
	f := newTabFixture(t)
	proofOn(f.reqFixture)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	sess := f.tab(t, "tab1", tabAgent)
	a, err := f.ask(t, tabVault, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, tabAcct, facts.Account)

	_, err = f.grants.Approve(ctx, Decision{ID: a.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofTouchID, CredentialID: "any", Signature: []byte{1}}})
	require.ErrorIs(t, err, ErrTouchIDTab, "Touch ID gains nothing")

	grant, err := f.grants.Approve(ctx, proofDecision(t, f.svc, a, p, facts.Access, For1h))
	require.NoError(t, err)
	require.Equal(t, p.cred.ID, grant.DecidedBy)
	require.Equal(t, store.GrantAccessWrite, grant.Access)
}

// With the phones feature off a phone's proof is no proof: the answer an
// unknown proof kind always had, and no key's use is recorded.
func TestProvePhone_WithTheFeatureOffItIsNoProof(t *testing.T) {
	f, _ := proofPeerWorld(t)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	sess := f.session(t, "cc/fin", "/work/ops", agent)
	lock := f.request(t, lockFin, sess, bridge, agent, shell)

	_, err := f.svc.Approve(ctx, proofDecision(t, f.svc, lock, p, "read-write", For1h))
	require.ErrorIs(t, err, ErrNoProof)
	status, _ := proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalPending, status)
	require.Nil(t, proofLastUsed(t, f.db, p.cred.ID))

	// On, with no proof inside it: still none.
	proofOn(f)
	facts, err := f.svc.Facts(ctx, lock.ID)
	require.NoError(t, err)
	for _, proof := range []Proof{{Kind: ProofPhone}, {Kind: ProofPhone, Phone: &PhoneProof{}},
		{Kind: ProofPhone, CredentialID: p.cred.ID, Signature: []byte{1}}} {
		_, err = f.svc.Approve(ctx, Decision{ID: lock.ID, Duration: For1h, Digest: facts.Digest, Proof: proof})
		require.ErrorIs(t, err, ErrNoProof)
	}
}

// Every member of the signed message, changed after the phone signed it, is
// refused: by the approve core's own reading of the message where the member
// is the decision's, and by the signature for the rest.
func TestProvePhone_EveryMemberChangedAfterSigningIsRefused(t *testing.T) {
	// One request for all of them: each change is refused, so it still waits.
	f, _ := proofPeerWorld(t)
	proofOn(f)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	lock := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	for _, tc := range []struct {
		member string
		change func(m *phonemsg.Decision)
	}{
		{"bind.challenge", func(m *phonemsg.Decision) {
			m.Bind[needs.BindChallenge] = phonemsg.Bytes([]byte("another request's challenge...."))
		}},
		{"bind.facts", func(m *phonemsg.Decision) { m.Bind[needs.BindFacts] = phonemsg.Hash([]byte("other facts")) }},
		{"bind, a member more", func(m *phonemsg.Decision) { m.Bind[needs.BindMark] = "x" }},
		{"bind, a member less", func(m *phonemsg.Decision) { delete(m.Bind, needs.BindFacts) }},
		{"challenge", func(m *phonemsg.Decision) { m.Challenge = []byte("another ticket's challenge.......") }},
		{"credential", func(m *phonemsg.Decision) { m.Credential = "01JANOTHERCREDENTIAL" }},
		{"decision", func(m *phonemsg.Decision) { m.Decision = needs.Deny }},
		{"device", func(m *phonemsg.Decision) { m.Device = "01JANOTHERPHONE" }},
		{"items, another id", func(m *phonemsg.Decision) { m.Items[0].ID = needs.ItemID(needs.Access, "01JANOTHERREQUEST") }},
		{"items, another kind", func(m *phonemsg.Decision) { m.Items[0].ID = needs.ItemID(needs.Gates, m.Items[0].ID) }},
		{"items, another hash", func(m *phonemsg.Decision) { m.Items[0].Hash = phonemsg.Hash([]byte("another drawing")) }},
		{"items, one more", func(m *phonemsg.Decision) { m.Items = append(m.Items, m.Items[0]) }},
		{"items, none", func(m *phonemsg.Decision) { m.Items = nil }},
		{"params.access", func(m *phonemsg.Decision) { m.Params[needs.ParamAccess] = "read-only" }},
		{"params.duration", func(m *phonemsg.Decision) { m.Params[needs.ParamDuration] = For4h }},
		{"params, a member more", func(m *phonemsg.Decision) { m.Params[needs.ParamNote] = "" }},
		{"params, a member less", func(m *phonemsg.Decision) { delete(m.Params, needs.ParamAccess) }},
		{"ticket", func(m *phonemsg.Decision) { m.Ticket = "v1.1798300001.dGlja2V0LW5vbmNl" }},
	} {
		t.Run(tc.member, func(t *testing.T) {
			d := proofDecision(t, f.svc, lock, p, "read-write", For1h)
			before, err := d.Proof.Phone.Decision.Message()
			require.NoError(t, err)
			tc.change(&d.Proof.Phone.Decision)
			after, err := d.Proof.Phone.Decision.Message()
			require.NoError(t, err)
			require.NotEqual(t, before, after, "the change is one of the signed bytes")

			_, err = f.svc.Approve(ctx, d)
			require.Error(t, err)
			require.True(t, isAnyOf(err, ErrPhoneSignature, ErrPhoneParams, ErrFactsChanged), "refused as %v", err)
			status, by := proofStatus(t, f, lock.ID)
			require.Equal(t, store.ApprovalPending, status, "nothing was approved")
			require.Empty(t, by)
			require.Empty(t, f.eventsOf(t, core.EventAccessApproved))
		})
	}
}

func isAnyOf(err error, targets ...error) bool {
	for _, target := range targets {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// A message built wrongly elsewhere is refused here even when the phone
// signed exactly that message: the approve core reads the message against
// the request, the facts and the decision before it looks at the signature.
func TestProvePhone_AWellSignedMessageThatSaysSomethingElseIsRefused(t *testing.T) {
	// Two requests for all of them: each message is refused, so both wait.
	f, _ := proofPeerWorld(t)
	proofOn(f)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	lock := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	second := f.request(t, lockLeg, f.session(t, "cc/leg", "/work/ops", other), otherBr, other, shell)
	for _, tc := range []struct {
		name   string
		change func(m *phonemsg.Decision, d *Decision, other store.AccessApproval)
		want   error
	}{
		{"another request's item", func(m *phonemsg.Decision, _ *Decision, other store.AccessApproval) {
			m.Items[0].ID = needs.ItemID(needs.Access, other.ID)
		}, ErrPhoneParams},
		{"an item of another kind with this id", func(m *phonemsg.Decision, d *Decision, _ store.AccessApproval) {
			m.Items[0].ID = needs.ItemID(needs.Device, d.ID)
		}, ErrPhoneParams},
		{"two items", func(m *phonemsg.Decision, _ *Decision, other store.AccessApproval) {
			m.Items = append(m.Items, phonemsg.Item{ID: needs.ItemID(needs.Access, other.ID), Hash: m.Items[0].Hash})
		}, ErrPhoneParams},
		{"an item with no hash", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) { m.Items[0].Hash = "" }, ErrPhoneParams},
		{"the decision deny", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) { m.Decision = needs.Deny }, ErrPhoneParams},
		{"another duration than the decision's", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			m.Params[needs.ParamDuration] = For4h
		}, ErrPhoneParams},
		{"another access than the decision's", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			m.Params[needs.ParamAccess] = "read-only"
		}, ErrPhoneParams},
		{"no access named", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			delete(m.Params, needs.ParamAccess)
		}, ErrPhoneParams},
		{"an empty access", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) { m.Params[needs.ParamAccess] = "" }, ErrPhoneParams},
		{"a parameter more", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) { m.Params[needs.ParamNote] = "x" }, ErrPhoneParams},
		{"an access that is a list", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			m.Params[needs.ParamAccess] = []string{"read-write"}
		}, ErrPhoneParams},
		{"another request's challenge", func(m *phonemsg.Decision, _ *Decision, other store.AccessApproval) {
			m.Bind[needs.BindChallenge] = phonemsg.Bytes(other.Challenge)
		}, ErrPhoneParams},
		{"no challenge bound", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			delete(m.Bind, needs.BindChallenge)
		}, ErrPhoneParams},
		{"a bind member more", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) { m.Bind[needs.BindMark] = "x" }, ErrPhoneParams},
		{"other facts", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			m.Bind[needs.BindFacts] = phonemsg.Hash([]byte("facts the phone drew before a warning was added"))
		}, ErrFactsChanged},
		{"another phone named", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) { m.Device = "01JANOTHERPHONE" }, ErrPhoneParams},
		{"another credential named", func(m *phonemsg.Decision, _ *Decision, _ store.AccessApproval) {
			m.Credential = "01JANOTHERCREDENTIAL"
		}, ErrPhoneSignature},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts, err := f.svc.Facts(ctx, lock.ID)
			require.NoError(t, err)

			m := proofMessage(t, lock, facts, p, "read-write", For1h)
			d := Decision{ID: lock.ID}
			tc.change(&m, &d, second)
			signed := proofSigned(t, lock, facts, p.phone.ID, m, p.key, "read-write", For1h)
			_, err = f.svc.Approve(ctx, signed)
			require.ErrorIs(t, err, tc.want)
			for _, id := range []string{lock.ID, second.ID} {
				status, _ := proofStatus(t, f, id)
				require.Equal(t, store.ApprovalPending, status)
			}
		})
	}
}

// The facts as they stand are what the message binds: a warning that
// appeared after the phone drew the request refuses the approval, by the
// digest for a decision that still carries the old one, and by the canonical
// facts for one that does not.
func TestProvePhone_FactsThatChangedSinceThePhoneDrewThem(t *testing.T) {
	f, _ := proofPeerWorld(t)
	proofOn(f)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	sess := f.session(t, "cc/fin", "/work/ops", agent)
	lock := f.request(t, lockFin, sess, bridge, agent, shell)
	d := proofDecision(t, f.svc, lock, p, "read-write", For1h)

	// The same agent asks for another project too: other_pending appears.
	f.request(t, lockLeg, sess, bridge, agent, shell)
	fresh, err := f.svc.Facts(ctx, lock.ID)
	require.NoError(t, err)
	require.NotEqual(t, d.Digest, fresh.Digest)

	_, err = f.svc.Approve(ctx, d)
	require.ErrorIs(t, err, ErrFactsChanged)
	d.Digest = fresh.Digest
	_, err = f.svc.Approve(ctx, d)
	require.ErrorIs(t, err, ErrFactsChanged, "the message binds the facts the phone drew, not the digest posted beside it")
	status, _ := proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalPending, status)
}

// A phone's proof is accepted only as that phone's: in a session of that
// phone and no other request (the console's, the socket's, another phone's),
// not signed by another phone, not offered for another phone, and not through
// a relay, a key device, the socket or a restricted account.
func TestProvePhone_OnlyAsThatPhonesOwn(t *testing.T) {
	f, _ := proofPeerWorld(t)
	proofOn(f)
	plain := context.Background()
	one := proofPairPhone(t, f.db, "phone-one", f.now)
	two := proofPairPhone(t, f.db, "phone-two", f.now)
	ctx := proofIn(plain, one)
	lock := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	facts, err := f.svc.Facts(plain, lock.ID)
	require.NoError(t, err)
	good := proofDecision(t, f.svc, lock, one, "read-write", For1h)

	// In no phone's session at all: what a request of the console, of the
	// socket or of a script with the key is. The proof is the real one.
	_, err = f.svc.Approve(plain, good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere, "a request no phone's session carries offers no phone's proof")
	// In another phone's session, the proof still naming this one.
	_, err = f.svc.Approve(proofIn(plain, two), good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere, "another phone's session offers this phone's proof")
	require.Nil(t, proofLastUsed(t, f.db, one.cred.ID), "refused before the signature is looked at")

	// Another phone's key over this phone's message.
	m := proofMessage(t, lock, facts, one, "read-write", For1h)
	_, err = f.svc.Approve(ctx, proofSigned(t, lock, facts, one.phone.ID, m, two.key, "read-write", For1h))
	require.ErrorIs(t, err, ErrPhoneSignature)
	// This phone's signed message offered by the other phone as its own.
	_, err = f.svc.Approve(proofIn(plain, two), proofSigned(t, lock, facts, two.phone.ID, m, one.key, "read-write", For1h))
	require.ErrorIs(t, err, ErrPhoneParams, "the message names the phone whose session offers it")
	// A message that names the other phone, signed by this one's key.
	swapped := proofMessage(t, lock, facts, two, "read-write", For1h)
	_, err = f.svc.Approve(proofIn(plain, two), proofSigned(t, lock, facts, two.phone.ID, swapped, one.key, "read-write", For1h))
	require.ErrorIs(t, err, ErrPhoneSignature)

	// Through a relay or a key device: the request carries that device's
	// credential, and a phone's proof is not taken from it, whatever else
	// the request says of itself.
	for _, kind := range []string{store.DeviceRelayKind, store.DeviceKeyKind} {
		dctx := devices.WithCredential(ctx, devices.Credential{DeviceID: "01JDEVICE", Kind: kind, Name: "example-host"})
		_, err = f.svc.Approve(dctx, good)
		require.ErrorIs(t, err, ErrPhoneProofElsewhere, kind)
		_, err = f.svc.Approve(devices.WithCredential(plain, devices.Credential{DeviceID: one.phone.ID, Kind: kind, Name: "example-host"}), good)
		require.ErrorIs(t, err, ErrPhoneProofElsewhere, kind)
	}
	// On the socket, as an agent of the owner's would offer it.
	_, err = f.svc.Approve(access.WithView(ctx, f.view(t, bridge, agent, shell)), good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere)
	_, err = f.svc.Approve(access.WithView(plain, f.view(t, bridge, agent, shell)), good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere)

	status, _ := proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalPending, status, "none of them approved it")
	require.Nil(t, proofLastUsed(t, f.db, two.cred.ID))

	// The console's own proofs carry no phone's: a passkey proof with a
	// phone's signature beside it is judged as a passkey's, and fails as one.
	_, err = f.svc.Approve(plain, Decision{ID: lock.ID, Duration: For1h, Digest: facts.Digest, Access: "read-write",
		Proof: Proof{Kind: ProofPasskey, Assertion: good.Proof.Phone.Signature, Phone: good.Proof.Phone}})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrPhoneSignature)
	status, _ = proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalPending, status)

	// And the real thing still approves.
	_, err = f.svc.Approve(ctx, good)
	require.NoError(t, err)
}

// The daemon's own reading of the session is the owner API's edge: a service
// made without a reading of its own asks devices.PhoneOf, which nothing
// outside the edge can answer for, so a ctx this package makes is in no
// phone's session.
func TestProvePhone_TheSessionIsTheEdgesMark(t *testing.T) {
	f, _ := proofPeerWorld(t)
	f.svc.cfg.Phones = true
	plain := context.Background()
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	lock := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	good := proofDecision(t, f.svc, lock, p, "read-write", For1h)

	device, ok := f.svc.cfg.PhoneSession(plain)
	require.False(t, ok)
	require.Empty(t, device)
	_, err := f.svc.Approve(plain, good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere)
	_, err = f.svc.Approve(proofIn(plain, p), good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere, "the test's mark is nothing to a service that reads the edge's")
	status, _ := proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalPending, status)

	// New and NewGrants leave the reading to the edge unless one is passed.
	require.NotNil(t, New(Config{DB: f.db}).cfg.PhoneSession)
	_, ok = NewGrants(GrantsConfig{DB: f.db, Phones: true}).svc.cfg.PhoneSession(proofIn(plain, p))
	require.False(t, ok)
	_, ok = NewGrants(GrantsConfig{DB: f.db, Phones: true, PhoneSession: proofSessionOf}).svc.cfg.PhoneSession(proofIn(plain, p))
	require.True(t, ok)
}

// A restricted account offers no proof at all, a phone's included.
func TestProvePhone_ARestrictedAccountOffersNone(t *testing.T) {
	f := newTabFixture(t)
	proofOn(f.reqFixture)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	sess := f.tab(t, "tab1", tabAgent)
	a, err := f.ask(t, tabVault, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	facts, err := f.svc.Facts(ctx, a.ID)
	require.NoError(t, err)
	_, err = f.grants.Approve(access.WithView(ctx, f.tabView(t, tabBridge, tabAgent)), proofDecision(t, f.svc, a, p, facts.Access, For1h))
	require.ErrorIs(t, err, ErrRestricted)
}

// A Touch ID row with a phone's proof, and a phone's row with a Touch ID
// proof, are both refused: each kind of key signs its own message and is
// looked up as its own kind.
func TestProvePhone_ATouchIDRowWithAPhoneProofAndTheReverse(t *testing.T) {
	f, _ := proofPeerWorld(t)
	proofOn(f)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	touch := proofKey(t)
	point, err := touch.PublicKey.Bytes()
	require.NoError(t, err)
	code := f.code(t, store.ApproverTouchID, point)
	touchRow, err := f.svc.EnrollTouchID(ctx, "Touch ID on Mac one", code, point, proofSign(t, touch, TouchIDEnrollMessage(code, point)))
	require.NoError(t, err)
	lock := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	facts, err := f.svc.Facts(ctx, lock.ID)
	require.NoError(t, err)

	// The Touch ID key signs the phone's message, for the phone and under its
	// own row's id as the device.
	m := proofMessage(t, lock, facts, p, "read-write", For1h)
	_, err = f.svc.Approve(ctx, proofSigned(t, lock, facts, p.phone.ID, m, touch, "read-write", For1h))
	require.ErrorIs(t, err, ErrPhoneSignature)
	asTouch := m
	asTouch.Device, asTouch.Credential = touchRow.ID, touchRow.ID
	_, err = f.svc.Approve(ctx, proofSigned(t, lock, facts, touchRow.ID, asTouch, touch, "read-write", For1h))
	require.ErrorIs(t, err, ErrPhoneProofElsewhere, "the phone's session offers no other device's proof")
	// Even in a session named by the Touch ID row's id, which no edge makes.
	touchSession := context.WithValue(context.Background(), proofSessionKey{}, touchRow.ID)
	_, err = f.svc.Approve(touchSession, proofSigned(t, lock, facts, touchRow.ID, asTouch, touch, "read-write", For1h))
	require.ErrorIs(t, err, ErrPhoneSignature, "a Touch ID row is no phone")

	// The phone's key signs the Touch ID message, and is named as the Touch
	// ID credential: no such Touch ID key.
	touchMsg := TouchIDApproveMessage(lock.ID, lock.Challenge, facts.Digest, "read-write", For1h)
	_, err = f.svc.Approve(ctx, Decision{ID: lock.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofTouchID, CredentialID: p.cred.ID, Signature: proofSign(t, p.key, touchMsg)}})
	require.ErrorIs(t, err, ErrTouchIDKey)
	// The phone's own signed message offered as a Touch ID proof.
	msg, err := m.Message()
	require.NoError(t, err)
	_, err = f.svc.Approve(ctx, Decision{ID: lock.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofTouchID, CredentialID: p.cred.ID, Signature: proofSign(t, p.key, msg)}})
	require.ErrorIs(t, err, ErrTouchIDKey)
	// The phone's key signs the Touch ID message under the real Touch ID row.
	_, err = f.svc.Approve(ctx, Decision{ID: lock.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofTouchID, CredentialID: touchRow.ID, Signature: proofSign(t, p.key, touchMsg)}})
	require.ErrorIs(t, err, ErrTouchIDKey)

	status, _ := proofStatus(t, f, lock.ID)
	require.Equal(t, store.ApprovalPending, status)

	// Touch ID itself is what it was: it approves the lock's request.
	_, err = f.svc.Approve(ctx, Decision{ID: lock.ID, Duration: For1h, Digest: facts.Digest,
		Proof: Proof{Kind: ProofTouchID, CredentialID: touchRow.ID, Signature: proofSign(t, touch, touchMsg)}})
	require.NoError(t, err)
}

// The owner's switch (phones.keep_out_of_locked_projects): no phone approves
// anything whose target is locked, and the refusal comes before any
// signature is looked at. What opens no lock is a phone's as before.
func TestProvePhone_KeptOutOfLockedProjects(t *testing.T) {
	f, g := proofPeerWorld(t)
	proofOn(f)
	f.svc.cfg.PhonesKeptOut = true
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	sess := f.session(t, "cc/fin", "/work/ops", agent)

	// A lock's request, with a good signature and with none.
	lock := f.request(t, lockFin, sess, bridge, agent, shell)
	good := proofDecision(t, f.svc, lock, p, "read-write", For1h)
	_, err := f.svc.Approve(ctx, good)
	require.ErrorIs(t, err, ErrPhoneKeptOut)
	unsigned := good
	unsigned.Proof.Phone = &PhoneProof{Device: p.phone.ID, Decision: good.Proof.Phone.Decision}
	_, err = f.svc.Approve(ctx, unsigned)
	require.ErrorIs(t, err, ErrPhoneKeptOut, "answered before the signature is looked at")
	require.Nil(t, proofLastUsed(t, f.db, p.cred.ID), "no signature was verified")

	// A move that also opens a lock.
	mover := f.session(t, "cc/ops", "/work/ops", other)
	mctx := access.WithView(ctx, f.view(t, otherBr, other, shell))
	locked, err := g.Ask(mctx, AskInput{GrantInput: GrantInput{Project: lockLeg, SessionID: mover}})
	require.NoError(t, err)
	lf, err := g.Facts(ctx, locked.ID)
	require.NoError(t, err)
	require.True(t, lf.Locked)
	_, err = g.ApproveMove(ctx, proofDecision(t, f.svc, locked, p, lf.Access, For1h))
	require.ErrorIs(t, err, ErrPhoneKeptOut)
	for _, id := range []string{lock.ID, locked.ID} {
		status, _ := proofStatus(t, f, id)
		require.Equal(t, store.ApprovalPending, status)
	}
	require.Empty(t, f.eventsOf(t, core.EventAccessApproved))

	// The terminal still approves both: the switch is about phones.
	f.approveDaemon(t, lock.ID, For1h)

	// A move into a project no lock covers is a phone's as before.
	third := access.ProcessToken{PID: 720, Version: 7200, Boot: boot}
	free := f.session(t, "cc/free", "/work/ops", third)
	open, err := g.Ask(access.WithView(ctx, f.view(t, third, shell)), AskInput{GrantInput: GrantInput{Project: confHR, SessionID: free}})
	require.NoError(t, err)
	of, err := g.Facts(ctx, open.ID)
	require.NoError(t, err)
	require.False(t, of.Locked)
	_, err = g.ApproveMove(ctx, proofDecision(t, f.svc, open, p, of.Access, ForSession))
	require.NoError(t, err)
}

// A tab request that opens a locked project is kept from a phone too, and
// one that opens no lock is not.
func TestProvePhone_KeptOutOfALockedTabRequest(t *testing.T) {
	f := newTabFixture(t)
	proofOn(f.reqFixture)
	f.svc.cfg.PhonesKeptOut = true
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	sess := f.tab(t, "tab1", tabAgent)
	locked, err := f.ask(t, tabLegal, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	lf, err := f.svc.Facts(ctx, locked.ID)
	require.NoError(t, err)
	require.True(t, lf.Locked)
	_, err = f.grants.Approve(ctx, proofDecision(t, f.svc, locked, p, lf.Access, For1h))
	require.ErrorIs(t, err, ErrPhoneKeptOut)

	sess2 := f.tab(t, "tab2", tabOther)
	free, err := f.ask(t, tabVault, sess2, ViaRequest, tabOthBr, tabOther, shell)
	require.NoError(t, err)
	ff, err := f.svc.Facts(ctx, free.ID)
	require.NoError(t, err)
	require.False(t, ff.Locked)
	_, err = f.grants.Approve(ctx, proofDecision(t, f.svc, free, p, ff.Access, For1h))
	require.NoError(t, err)
}

// Without peer_auth a phone's decision is signed all the same, and verified
// all the same: the advisory tier takes a phone's proof with the feature on,
// refuses a bad signature, and takes none with it off.
func TestProvePhone_TheAdvisoryTierVerifiesItAllTheSame(t *testing.T) {
	f := newKindFixture(t)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	ctx := proofIn(context.Background(), p)
	off := f.advisory()
	on := NewGrants(GrantsConfig{DB: f.db, Events: f.rec, LeaseCap: 8 * time.Hour, Phones: true, PhoneSession: proofSessionOf,
		Now: func() time.Time { return f.now }})
	require.True(t, on.Advisory())
	home := f.conversation(t, confHR, "ext-phone-1", agent)
	a, err := on.Ask(ctx, AskInput{GrantInput: GrantInput{Project: confPayroll, SessionID: home}, Write: true})
	require.NoError(t, err)
	require.Equal(t, store.AccessKindGrant, a.Kind)

	d := proofDecision(t, on.svc, a, p, "read-write", For1h)
	_, err = off.Approve(ctx, d)
	require.ErrorIs(t, err, ErrNoProof, "the feature is off: a phone's proof is none")

	forged := d
	other := proofKey(t)
	msg, err := d.Proof.Phone.Decision.Message()
	require.NoError(t, err)
	forged.Proof.Phone = &PhoneProof{Device: p.phone.ID, Decision: d.Proof.Phone.Decision, Signature: proofSign(t, other, msg)}
	_, err = on.Approve(ctx, forged)
	require.ErrorIs(t, err, ErrPhoneSignature, "no bearer key stands in for the phone's signature")

	grant, err := on.Approve(ctx, d)
	require.NoError(t, err)
	require.Equal(t, p.cred.ID, grant.DecidedBy)
	require.Equal(t, store.GrantAccessWrite, grant.Access)
	granted := f.eventsOf(t, core.EventAccessGranted)
	require.Len(t, granted, 1)
	require.Equal(t, ProofPhone, granted[0].Payload["proof"])
	require.Equal(t, p.cred.ID, granted[0].Payload["credential"])
}

// Ways names a paired phone where one is paired and may approve, and only
// then: an install without phones answers exactly what it always did.
func TestWays_NameAPhoneOnlyWhereOneIsPairedAndMayApprove(t *testing.T) {
	f, g := proofPeerWorld(t)
	ctx := context.Background()
	sess := f.session(t, "cc/fin", "/work/ops", agent)
	lock := f.request(t, lockFin, sess, bridge, agent, shell)
	mover := f.session(t, "cc/ops", "/work/ops", other)
	free, err := g.Ask(access.WithView(ctx, f.view(t, otherBr, other, shell)), AskInput{GrantInput: GrantInput{Project: confHR, SessionID: mover}})
	require.NoError(t, err)

	// Off: nothing, with a phone paired or not, and the store is not asked.
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, lock.ID))
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, lock.ID), "the feature is off: a paired phone is no way")
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, ""))
	require.Equal(t, access.Ways{}, f.advisory().Ways(ctx, free.ID))

	// On: the phone is a way, for a request and before one.
	proofOn(f)
	require.Equal(t, access.Ways{Phone: true}, f.svc.Ways(ctx, lock.ID))
	require.Equal(t, access.Ways{Phone: true}, f.svc.Ways(ctx, ""))
	require.Equal(t, access.Ways{Phone: true}, f.svc.Ways(ctx, free.ID))
	advisory := NewGrants(GrantsConfig{DB: f.db, Phones: true, Now: func() time.Time { return f.now }})
	require.Equal(t, access.Ways{Phone: true}, advisory.Ways(ctx, free.ID), "the advisory tier takes a phone's proof too")

	// The owner's switch: no way for what opens a lock, nor before a request
	// exists (nothing says what it would open), still one for what opens none.
	f.svc.cfg.PhonesKeptOut = true
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, lock.ID))
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, ""))
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, "01JNOSUCHREQUEST"))
	require.Equal(t, access.Ways{Phone: true}, f.svc.Ways(ctx, free.ID))
	f.svc.cfg.PhonesKeptOut = false

	// A phone that only waits for the terminal step is none, and a revoked
	// one is none any more.
	_, _, err = store.RevokeDeviceEndingAccess(ctx, f.db, p.phone.ID, "console", f.now)
	require.NoError(t, err)
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, lock.ID))
	proofBeginPhone(t, f.db, "phone-two", f.now)
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, lock.ID), "a phone that waits approves nothing")
}

// A phone whose device row is no longer active is no way, even while its
// credential row is still there: the remedy never names a phone whose proof
// VerifyPhone would refuse.
func TestWays_APhoneThatIsNotActiveIsNoWay(t *testing.T) {
	f, _ := proofPeerWorld(t)
	proofOn(f)
	ctx := context.Background()
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	require.Equal(t, access.Ways{Phone: true}, f.svc.Ways(ctx, ""))
	_, err := f.db.ExecContext(ctx, `UPDATE devices SET status = ? WHERE id = ?`, store.DeviceRevoked, p.phone.ID)
	require.NoError(t, err)
	require.Equal(t, access.Ways{}, f.svc.Ways(ctx, ""))
}

// The remedies' words: with no phone they are the words every install has,
// and with one the phone is named last.
func TestWays_TheWordsNameAPairedPhone(t *testing.T) {
	plain := access.Ways{TouchID: true, Passkey: true, Page: "https://seamless.example/console/access/01J"}
	phone := plain
	phone.Phone = true
	require.Equal(t, "the owner approves it with Touch ID in the approval dialog, in a terminal of their own with "+
		"`seam approve R-7F3K` "+access.NotBang+", or with a passkey at https://seamless.example/console/access/01J",
		plain.OwnerApproves("R-7F3K"))
	require.Equal(t, "the owner approves it with Touch ID in the approval dialog, in a terminal of their own with "+
		"`seam approve R-7F3K` "+access.NotBang+", with a passkey at https://seamless.example/console/access/01J, or on a paired phone",
		phone.OwnerApproves("R-7F3K"))
	require.Equal(t, "the owner approves it in a terminal of their own with `seam approve R-7F3K` "+access.NotBang+
		", or on a paired phone", access.Ways{Phone: true}.OwnerApproves("R-7F3K"))
	require.Equal(t, "`seam approve R-7F3K` in a terminal of their own "+access.NotBang+
		", a passkey at https://seamless.example/console/access/01J, Touch ID in the next approval dialog, or a paired phone",
		phone.StillPending("R-7F3K"))
	require.NotContains(t, plain.StillPending("R-7F3K"), "phone")
	require.NotContains(t, plain.OwnerApproves("R-7F3K"), "phone")
}

// tabLineToday is a tab request's line as every install had it before
// phones, letter for letter: it is inside the facts and their digest.
const tabLineToday = "this opens example-co-vault to one agent tab of restricted account _example_dispatch, reading and writing " +
	"inside example-co-vault, until that tab's session ends or the time chosen, whichever comes first; while it " +
	"lasts the tab writes only inside example-co-vault, and after it ends the tab writes nowhere. Only a passkey or " +
	"seam approve in a terminal of your own approves it: the in-session Touch ID dialog is not offered for it: the " +
	"approver key lives in the owner's account, not this one"

func proofTabLine(t *testing.T, f Facts) string {
	t.Helper()
	for _, w := range f.Warnings {
		if w.Code == WarnTab {
			return w.Text
		}
	}
	t.Fatal("the facts carry no tab line")
	return ""
}

// A tab request's line says truly which proofs approve it. With phones off
// it is today's words and today's digest; with phones on it names a paired
// phone; under the owner's switch it does so only for a target no lock
// covers. Pairing or revoking a phone while a request waits moves nothing.
func TestTabLine_SaysWhichProofsApproveAndKeepsItsDigest(t *testing.T) {
	f := newTabFixture(t)
	ctx := context.Background()
	sess := f.tab(t, "tab1", tabAgent)
	free, err := f.ask(t, tabVault, sess, ViaRequest, tabBridge, tabAgent, shell)
	require.NoError(t, err)
	sess2 := f.tab(t, "tab2", tabOther)
	locked, err := f.ask(t, tabLegal, sess2, ViaRequest, tabOthBr, tabOther, shell)
	require.NoError(t, err)
	factsOf := func(id string) Facts {
		facts, err := f.svc.Facts(ctx, id)
		require.NoError(t, err)
		return facts
	}

	// Off: the words every install has, and they do not move when a phone
	// is paired.
	off := factsOf(free.ID)
	require.Equal(t, tabLineToday, proofTabLine(t, off))
	require.Equal(t, tabLineToday, TabLine(tabAcct, tabVault))
	offLocked := factsOf(locked.ID)
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	require.Equal(t, off.Digest, factsOf(free.ID).Digest)

	// On: a paired phone is named, whether or not one is paired right now,
	// so the digest holds while a request waits.
	proofOn(f.reqFixture)
	on := factsOf(free.ID)
	require.Equal(t, "this opens example-co-vault to one agent tab of restricted account _example_dispatch, reading and writing "+
		"inside example-co-vault, until that tab's session ends or the time chosen, whichever comes first; while it "+
		"lasts the tab writes only inside example-co-vault, and after it ends the tab writes nowhere. Only a passkey, a paired "+
		"phone or seam approve in a terminal of your own approves it: the in-session Touch ID dialog is not offered for it: the "+
		"approver key lives in the owner's account, not this one", proofTabLine(t, on))
	require.NotEqual(t, off.Digest, on.Digest, "the words are inside the digest: it moves once, when the feature is turned on")
	_, _, err = store.RevokeDeviceEndingAccess(ctx, f.db, p.phone.ID, "console", f.now)
	require.NoError(t, err)
	require.Equal(t, on.Digest, factsOf(free.ID).Digest, "revoking the phone moves no waiting request's digest")
	proofPairPhone(t, f.db, "phone-two", f.now)
	require.Equal(t, on.Digest, factsOf(free.ID).Digest, "nor does pairing one")
	require.Contains(t, proofTabLine(t, factsOf(locked.ID)), "a paired phone")

	// The owner's switch: a tab request that opens a lock is no phone's, and
	// its line and digest are the ones it has with phones off.
	f.svc.cfg.PhonesKeptOut = true
	kept := factsOf(locked.ID)
	require.True(t, kept.Locked)
	require.Equal(t, TabLine(tabAcct, tabLegal), proofTabLine(t, kept))
	require.Equal(t, offLocked.Digest, kept.Digest)
	require.Equal(t, on.Digest, factsOf(free.ID).Digest, "a target no lock covers stays a phone's")

	// No other request's facts hold the line, so none moves with the feature.
	lock := f.request(t, lockFin, f.session(t, "cc/fin", "/work/ops", agent), bridge, agent, shell)
	withPhones := factsOf(lock.ID)
	f.svc.cfg.Phones, f.svc.cfg.PhonesKeptOut = false, false
	require.Equal(t, withPhones.Digest, factsOf(lock.ID).Digest)
}

// proofAssertion is a WebAuthn assertion over options, made by key under the
// credential id credID: what a phone's approver key would produce if it were
// made to speak WebAuthn. Well formed in every part.
func proofAssertion(t *testing.T, key *ecdsa.PrivateKey, credID, optionsJSON []byte, at string) []byte {
	t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
		} `json:"publicKey"`
	}
	require.NoError(t, json.Unmarshal(optionsJSON, &o))
	challenge, err := base64.RawURLEncoding.DecodeString(o.PublicKey.Challenge)
	require.NoError(t, err)
	scalar, err := key.Bytes()
	require.NoError(t, err)
	signer, err := passkeytest.ES256Key(scalar)
	require.NoError(t, err)
	authData := passkeytest.AuthenticatorData(o.PublicKey.RPID, passkeytest.FlagUserPresent|passkeytest.FlagUserVerified, 0)
	clientData := passkeytest.ClientDataJSON("webauthn.get", challenge, at)
	sig, err := signer.Sign(authData, clientData)
	require.NoError(t, err)
	b64 := base64.RawURLEncoding.EncodeToString
	out, err := json.Marshal(map[string]any{
		"id": b64(credID), "rawId": b64(credID), "type": "public-key", "authenticatorAttachment": "cross-platform",
		"response": map[string]any{
			"clientDataJSON": b64(clientData), "authenticatorData": b64(authData), "signature": b64(sig), "userHandle": "",
		},
		"clientExtensionResults": map[string]any{},
	})
	require.NoError(t, err)
	return out
}

// A lock change, a restore, a warrant and a console sign-in each refuse a
// phone's signature: over the phone's own message, and also when its key is
// made to sign the ceremony's own WebAuthn challenge under its own
// credential id. The control is the enrolled passkey, which each accepts.
func TestPhoneKey_SignsNoLockChangeRestoreWarrantOrSignIn(t *testing.T) {
	f, key := lockFixture(t)
	ctx := context.Background()
	passkeyRow := f.enrollWithCode(t, key, "security key")
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	raw := proofSign(t, p.key, proofUnlockMessage(t, p, "example-conf"))
	warrantHash := sha256.Sum256([]byte("a warrant's canonical bytes"))

	signIn, err := NewSignIn(SignInConfig{DB: f.db, Passkeys: f.svc.cfg.Passkeys, Origins: []string{origin},
		Now: func() time.Time { return f.now }})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		// run begins the ceremony and finishes it with the response that
		// answer makes of the options.
		run func(answer func(options []byte) []byte) (store.ApproverCredential, error)
	}{
		{"a lock change", func(answer func([]byte) []byte) (store.ApproverCredential, error) {
			begun, err := f.svc.BeginLockChange(ctx, "example-conf", LockActionAdd)
			require.NoError(t, err)
			row, err := f.svc.FinishLockChange(ctx, begun.ID, "example-conf", LockActionAdd, answer(begun.Options))
			if err == nil {
				// The control locked it: take the lock off again for the next round.
				off, berr := f.svc.BeginLockChange(ctx, "example-conf", LockActionRemove)
				require.NoError(t, berr)
				resp, gerr := key.Get(off.Options, origin)
				require.NoError(t, gerr)
				_, ferr := f.svc.FinishLockChange(ctx, off.ID, "example-conf", LockActionRemove, resp)
				require.NoError(t, ferr)
			}
			return row, err
		}},
		{"a restore", func(answer func([]byte) []byte) (store.ApproverCredential, error) {
			begun, err := f.svc.BeginRestore(ctx, digestA, RestoreReplace)
			require.NoError(t, err)
			return f.svc.FinishRestore(ctx, begun.ID, digestA, RestoreReplace, answer(begun.Options))
		}},
		{"a warrant", func(answer func([]byte) []byte) (store.ApproverCredential, error) {
			opts, err := f.svc.WarrantOptions(ctx, warrantHash)
			require.NoError(t, err)
			return f.svc.VerifyWarrantAssertion(ctx, warrantHash, answer(opts))
		}},
		{"a console sign-in", func(answer func([]byte) []byte) (store.ApproverCredential, error) {
			begun, err := signIn.BeginSignIn(ctx, "browser-key")
			require.NoError(t, err)
			signed, err := signIn.FinishSignIn(ctx, "browser-key", begun.Ticket, answer(begun.Options))
			if err != nil {
				return store.ApproverCredential{}, err
			}
			return signed.Credential, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.now = f.now.Add(time.Minute)
			// The phone's signature as it is, where the assertion goes.
			_, err := tc.run(func([]byte) []byte { return raw })
			require.Error(t, err, "a phone's signature is no assertion")
			// The phone's key speaking WebAuthn, under its own credential id
			// and under the passkey's.
			for _, credID := range [][]byte{p.cred.CredentialID, passkeyRow.CredentialID} {
				_, err = tc.run(func(options []byte) []byte { return proofAssertion(t, p.key, credID, options, origin) })
				require.Error(t, err, "the phone's key signs none of it")
			}
			require.Nil(t, proofLastUsed(t, f.db, p.cred.ID), "the phone's key was never used")
			// The control: the enrolled passkey is accepted.
			row, err := tc.run(func(options []byte) []byte {
				resp, gerr := key.Get(options, origin)
				require.NoError(t, gerr)
				return resp
			})
			require.NoError(t, err)
			require.Equal(t, passkeyRow.ID, row.ID)
		})
	}
	has, err := store.HasConsoleLock(ctx, f.db, "example-conf")
	require.NoError(t, err)
	require.False(t, has)
}

// proofTouchEnroll enrolls key as a Touch ID key with a code the owner minted
// for it, as `seam touchid enroll` does.
func proofTouchEnroll(t *testing.T, f *fixture, key *ecdsa.PrivateKey, name string) (store.ApproverCredential, error) {
	t.Helper()
	point, err := key.PublicKey.Bytes()
	require.NoError(t, err)
	code := f.code(t, store.ApproverTouchID, point)
	return f.svc.EnrollTouchID(context.Background(), name, code, point, proofSign(t, key, TouchIDEnrollMessage(code, point)))
}

// A phone's key is enrolled with its phone and as nothing else: even with a
// Touch ID code the owner minted for that very key, and the key's own valid
// signature, neither of a phone's two keys becomes a Touch ID key while the
// phone waits or is paired. A Touch ID key would sign from the socket what
// the phone's proof is refused, and would stay when the phone is revoked.
func TestEnrollTouchID_RefusesAKeyAPhoneHolds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// A paired phone's approver key.
	paired := proofPairPhone(t, f.db, "phone-one", f.now)
	_, err := proofTouchEnroll(t, f, paired.key, "phone as touch id")
	require.ErrorIs(t, err, store.ErrKeyOfAPhone)
	require.ErrorIs(t, err, store.ErrApproverExists)

	// A waiting phone's approver key, and its transport key.
	transport, approver := proofKey(t), proofKey(t)
	transportSPKI, err := x509.MarshalPKIXPublicKey(&transport.PublicKey)
	require.NoError(t, err)
	approverSPKI, err := x509.MarshalPKIXPublicKey(&approver.PublicKey)
	require.NoError(t, err)
	transportPoint, err := transport.PublicKey.Bytes()
	require.NoError(t, err)
	approverPoint, err := approver.PublicKey.Bytes()
	require.NoError(t, err)
	waiting, _, err := store.BeginPhonePairing(ctx, f.db, store.NewPhone{Name: "phone-two", TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, f.now)
	require.NoError(t, err)
	for name, key := range map[string]*ecdsa.PrivateKey{"approver": approver, "transport": transport} {
		_, err = proofTouchEnroll(t, f, key, "phone-two's "+name+" key")
		require.ErrorIs(t, err, store.ErrKeyOfAPhone, name)
	}
	require.Zero(t, f.approverCount(t), "no Touch ID key was enrolled")

	// A key no phone holds enrolls as it always did, and so does the key of
	// a phone that is gone: the owner minted that code.
	_, err = proofTouchEnroll(t, f, proofKey(t), "Touch ID on Mac one")
	require.NoError(t, err)
	_, err = store.RevokeDevice(ctx, f.db, waiting.ID, "console", f.now)
	require.NoError(t, err)
	_, err = proofTouchEnroll(t, f, approver, "a key no phone holds any more")
	require.NoError(t, err)
	require.Equal(t, 2, f.approverCount(t))
}

// Nothing but the terminal step enrolls a phone's key: the one store
// function that writes the row is called by the pairing's activation alone,
// that activation by the devices package's terminal function alone, and that
// by the `seamlessd devices phone` command alone. No route, no console POST
// and no ceremony of this package is among them. The call sites are read
// from the sources.
func TestPhoneKey_OnlyTheTerminalStepEnrollsOne(t *testing.T) {
	root := filepath.Join("..", "..")
	want := map[string][]string{
		"insertPhoneApproverTx(": {"internal/store/approvers_phone.go", "internal/store/devices_phone.go"},
		"ActivatePhone(":         {"internal/devices/phone.go", "internal/store/devices_phone.go"},
		"ApprovePhone(":          {"cmd/seamlessd/devices_phone.go", "internal/devices/phone.go"},
	}
	got := map[string][]string{}
	for _, dir := range []string{"internal", "cmd"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			for call := range want {
				// A call or the definition, not a mention in a comment.
				for _, line := range strings.Split(string(src), "\n") {
					if code, _, _ := strings.Cut(line, "//"); strings.Contains(code, call) {
						got[call] = append(got[call], filepath.ToSlash(rel))
						break
					}
				}
			}
			return nil
		}))
	}
	for call, files := range want {
		slices.Sort(got[call])
		require.Equal(t, files, got[call], "%s is defined and called here and nowhere else", strings.TrimSuffix(call, "("))
	}
	// And the kind takes no enrollment code: the code path cannot make one.
	_, _, err := store.MintEnrollCode(context.Background(), newFixture(t).db, store.ApproverPhone, "AAAA-BBBB-CCCC-DDDD", t0)
	require.Error(t, err)
	require.NotContains(t, store.ApproverKinds, store.ApproverPhone)
}

// An enrollment takes no phone's signature either: the one place an enrolled
// key signs for an enrollment is a Touch ID key retiring itself for its
// replacement, and a phone's credential is neither retired that way nor
// counted as the older key, however well its key signs the message.
func TestEnrollTouchIDReplacing_APhonesSignatureRetiresNothing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := proofPairPhone(t, f.db, "phone-one", f.now)
	fresh := proofKey(t)
	point, err := fresh.PublicKey.Bytes()
	require.NoError(t, err)
	code := f.code(t, store.ApproverTouchID, point)

	stored, retired, err := f.svc.EnrollTouchIDReplacing(ctx, "Touch ID on Mac one", code, point,
		proofSign(t, fresh, TouchIDEnrollMessage(code, point)),
		[]TouchIDReplacement{{ID: p.cred.ID, Signature: proofSign(t, p.key, TouchIDReplaceMessage(code, point, p.cred.ID))}})
	require.NoError(t, err)
	require.Equal(t, store.ApproverTouchID, stored.Kind)
	require.Empty(t, retired, "a phone's key is no Touch ID key to replace")
	still, err := store.ApproverByID(ctx, f.db, p.cred.ID)
	require.NoError(t, err)
	require.Equal(t, store.ApproverPhone, still.Kind, "the phone's credential stays, and stays a phone's")
	require.Nil(t, still.LastUsedAt)
}
