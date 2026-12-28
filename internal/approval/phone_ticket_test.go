package approval

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

// The ticket of a phone's decision (phone_ticket.go) and the proof a phone
// gives inside a ceremony that is not a request's own.

var decideT0 = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

const (
	decideDevice     = "01PHONE0000000000000000000"
	decideCredential = "01CRED00000000000000000000"
)

// decideClock is a clock a test moves.
type decideClock struct{ at time.Time }

func (c *decideClock) now() time.Time { return c.at }

func decideTickets(t *testing.T) (*PhoneTickets, *decideClock) {
	t.Helper()
	clock := &decideClock{at: decideT0}
	tickets, err := NewPhoneTickets(clock.now)
	require.NoError(t, err)
	return tickets, clock
}

func decideHash(of string) string { return phonemsg.Hash([]byte(of)) }

// decideAsk is a decision as a phone asks it: a gate cleared with a note.
func decideAsk() (PhoneAsk, phonemsg.Values) {
	return PhoneAsk{Items: []phonemsg.Item{{ID: needs.ItemID(needs.Gates, "01TASK"), Hash: decideHash("the gate")}},
			Decision: needs.Clear, Params: phonemsg.Values{needs.ParamNote: "renew it"}},
		phonemsg.Values{needs.BindMark: "mark-1"}
}

// A ticket carries what finish needs and no more; the message rebuilt from it
// is the one the phone builds from the ticket's own members.
func TestPhoneTicket_IssuedOpenedAndRebuilt(t *testing.T) {
	tickets, _ := decideTickets(t)
	ask, bind := decideAsk()
	tk, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
	require.Equal(t, decideDevice, tk.Device)
	require.Equal(t, decideCredential, tk.Credential)
	require.Equal(t, bind, tk.Bind)
	require.Len(t, tk.Challenge, sha256.Size)
	require.Equal(t, decideT0.Add(PhoneTicketTTL), tk.ExpiresAt)
	parts := strings.Split(tk.Ticket, ".")
	require.Len(t, parts, 5)
	require.Equal(t, "v1", parts[0])
	require.Equal(t, strconv.FormatInt(tk.ExpiresAt.Unix(), 10), parts[1])
	require.Equal(t, base64.RawURLEncoding.EncodeToString(tk.Challenge), parts[4])

	opened, err := tickets.Open(tk.Ticket)
	require.NoError(t, err)
	decision, err := tickets.Rebuild(opened, decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
	rebuilt, err := decision.Message()
	require.NoError(t, err)
	signed, err := phonemsg.Decision{Bind: tk.Bind, Challenge: tk.Challenge, Credential: tk.Credential, Decision: ask.Decision,
		Device: tk.Device, Items: ask.Items, Params: ask.Params, Ticket: tk.Ticket}.Message()
	require.NoError(t, err)
	require.Equal(t, signed, rebuilt)

	// Two tickets of one ask are two: a nonce each.
	again, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
	require.NotEqual(t, tk.Ticket, again.Ticket)
	require.NotEqual(t, tk.Challenge, again.Challenge)

	// A ticket names its phone and its credential.
	_, err = tickets.Issue("", decideCredential, ask, bind)
	require.ErrorIs(t, err, ErrPhoneParams)
	_, err = tickets.Issue(decideDevice, "", ask, bind)
	require.ErrorIs(t, err, ErrPhoneParams)
}

// What is no ticket of this form, in its one spelling and before its
// deadline, is refused before anything is computed from it.
func TestPhoneTicket_OpenRefusesWhatIsNoTicket(t *testing.T) {
	tickets, clock := decideTickets(t)
	ask, bind := decideAsk()
	tk, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
	parts := strings.Split(tk.Ticket, ".")
	with := func(i int, part string) string {
		p := append([]string{}, parts...)
		p[i] = part
		return strings.Join(p, ".")
	}
	enc := base64.RawURLEncoding
	deadline := tk.ExpiresAt.Unix()
	for why, ticket := range map[string]string{
		"nothing":                         "",
		"another version":                 with(0, "v2"),
		"a part missing":                  strings.Join(parts[:4], "."),
		"a part too many":                 tk.Ticket + ".x",
		"a deadline that is no number":    with(1, "soon"),
		"a deadline with a sign":          with(1, "+"+parts[1]),
		"a deadline with a zero before":   with(1, "0"+parts[1]),
		"a deadline past":                 with(1, strconv.FormatInt(decideT0.Unix()-1, 10)),
		"a deadline no ticket of now has": with(1, strconv.FormatInt(deadline+1, 10)),
		"a nonce that is no base64":       with(2, "!!!!"),
		"a padded nonce":                  with(2, parts[2]+"=="),
		"a short nonce":                   with(2, enc.EncodeToString([]byte("short"))),
		"a long seal":                     with(3, enc.EncodeToString(make([]byte, 33))),
		"a short challenge":               with(4, enc.EncodeToString(make([]byte, 31))),
		"a seal in the other alphabet":    with(3, base64.StdEncoding.EncodeToString(make([]byte, 32))+"+/"),
	} {
		_, err := tickets.Open(ticket)
		require.ErrorIs(t, err, ErrPhoneTicket, why)
	}

	// Before its deadline, and not at it.
	clock.at = decideT0.Add(PhoneTicketTTL - time.Second)
	_, err = tickets.Open(tk.Ticket)
	require.NoError(t, err)
	clock.at = decideT0.Add(PhoneTicketTTL)
	_, err = tickets.Open(tk.Ticket)
	require.ErrorIs(t, err, ErrPhoneTicket)
}

// A ticket is for one ask by one phone with one credential, from one process:
// anything else is no ticket. With the ask the one begun and what the kind
// binds another, the server's state moved: that is a change, never a ticket's
// or a signature's failure.
func TestPhoneTicket_RebuildHoldsTheAskAndTellsAMovedBindApart(t *testing.T) {
	tickets, _ := decideTickets(t)
	ask, bind := decideAsk()
	tk, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
	opened, err := tickets.Open(tk.Ticket)
	require.NoError(t, err)

	other := func(change func(*PhoneAsk)) PhoneAsk {
		a := PhoneAsk{Items: append([]phonemsg.Item{}, ask.Items...), Decision: ask.Decision, Params: phonemsg.Values{}}
		for k, v := range ask.Params {
			a.Params[k] = v
		}
		change(&a)
		return a
	}
	for why, c := range map[string]struct {
		device, credential string
		ask                PhoneAsk
	}{
		"another phone":      {"01PHONE0000000000000000002", decideCredential, ask},
		"another credential": {decideDevice, "01CRED00000000000000000002", ask},
		"another decision":   {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Decision = needs.Approve })},
		"another item":       {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Items[0].ID = needs.ItemID(needs.Gates, "01OTHER") })},
		"another hash":       {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Items[0].Hash = decideHash("another gate") })},
		"an item more": {decideDevice, decideCredential, other(func(a *PhoneAsk) {
			a.Items = append(a.Items, phonemsg.Item{ID: needs.ItemID(needs.Gates, "01TASK2"), Hash: decideHash("two")})
		})},
		"another param":  {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Params[needs.ParamNote] = "do not renew it" })},
		"a param more":   {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Params["extra"] = "x" })},
		"a param fewer":  {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Params = phonemsg.Values{} })},
		"a param's form": {decideDevice, decideCredential, other(func(a *PhoneAsk) { a.Params[needs.ParamNote] = []string{"renew it"} })},
	} {
		_, err := tickets.Rebuild(opened, c.device, c.credential, c.ask, bind)
		require.ErrorIs(t, err, ErrPhoneTicket, why)
		require.False(t, errors.As(err, new(*PhoneChangedError)), why)
	}

	// What the kind binds moved, the ask did not.
	for why, moved := range map[string]phonemsg.Values{
		"another value": {needs.BindMark: "mark-2"},
		"a member more": {needs.BindMark: "mark-1", needs.BindBatch: decideHash("b")},
		"no member":     {},
	} {
		_, err := tickets.Rebuild(opened, decideDevice, decideCredential, ask, moved)
		var changed *PhoneChangedError
		require.ErrorAs(t, err, &changed, why)
		require.Equal(t, []string{ask.Items[0].ID}, changed.Items)
		require.NotErrorIs(t, err, ErrPhoneTicket)
		require.NotErrorIs(t, err, ErrPhoneSignature)
	}

	// A ticket whose parts were put together from two: the seal fails where
	// it covers them, and a challenge from another ticket is a change at
	// most, never a message to verify a signature over.
	second, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
	a, b := strings.Split(tk.Ticket, "."), strings.Split(second.Ticket, ".")
	mixed, err := tickets.Open(strings.Join([]string{a[0], a[1], b[2], a[3], a[4]}, "."))
	require.NoError(t, err)
	_, err = tickets.Rebuild(mixed, decideDevice, decideCredential, ask, bind)
	require.ErrorIs(t, err, ErrPhoneTicket, "another ticket's nonce")
	mixed, err = tickets.Open(strings.Join([]string{a[0], a[1], a[2], a[3], b[4]}, "."))
	require.NoError(t, err)
	_, err = tickets.Rebuild(mixed, decideDevice, decideCredential, ask, bind)
	require.ErrorAs(t, err, new(*PhoneChangedError), "another ticket's challenge")

	// Another process holds another secret: its tickets are none here, and
	// this one's none there.
	restarted, err := NewPhoneTickets(func() time.Time { return decideT0 })
	require.NoError(t, err)
	theirs, err := restarted.Open(tk.Ticket)
	require.NoError(t, err, "the form is a ticket's")
	_, err = restarted.Rebuild(theirs, decideDevice, decideCredential, ask, bind)
	require.ErrorIs(t, err, ErrPhoneTicket)

	// The control: the ask as it was begun.
	_, err = tickets.Rebuild(opened, decideDevice, decideCredential, ask, bind)
	require.NoError(t, err)
}

// A ticket is claimed once, however many ask at once; another ticket is its
// own.
func TestPhoneTicket_ClaimedOnce(t *testing.T) {
	tickets, clock := decideTickets(t)
	ask, bind := decideAsk()
	issue := func() PhoneOpened {
		tk, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
		require.NoError(t, err)
		o, err := tickets.Open(tk.Ticket)
		require.NoError(t, err)
		return o
	}
	one, two := issue(), issue()
	const racers = 16
	var wg sync.WaitGroup
	errs := make([]error, racers)
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = tickets.Claim(one)
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		if err == nil {
			won++
		} else {
			require.ErrorIs(t, err, ErrPhoneTicket)
		}
	}
	require.Equal(t, 1, won)
	require.NoError(t, tickets.Claim(two))
	require.ErrorIs(t, tickets.Claim(two), ErrPhoneTicket)

	// Past the deadline the nonce is forgotten, and the ticket is dead by
	// its deadline anyway: the table does not grow with the days.
	clock.at = decideT0.Add(PhoneTicketTTL + time.Second)
	three := func() PhoneOpened {
		tk, err := tickets.Issue(decideDevice, decideCredential, ask, bind)
		require.NoError(t, err)
		o, err := tickets.Open(tk.Ticket)
		require.NoError(t, err)
		return o
	}()
	require.NoError(t, tickets.Claim(three))
	tickets.mu.Lock()
	require.Len(t, tickets.used, 1, "the two spent tickets are gone")
	tickets.mu.Unlock()
}

// A session begins PhoneBeginsMax decisions; another session counts for
// itself; a session that ended counts from nothing; the table is bounded.
func TestPhoneTickets_CountsBeginsPerSession(t *testing.T) {
	tickets, clock := decideTickets(t)
	until := decideT0.Add(devices.SessionTTL)
	for i := range PhoneBeginsMax {
		require.NoError(t, tickets.Count("s-one", until), "begin %d", i)
	}
	require.ErrorIs(t, tickets.Count("s-one", until), ErrPhoneLimit)
	require.ErrorIs(t, tickets.Count("s-one", until), ErrPhoneLimit)
	require.NoError(t, tickets.Count("s-two", until))

	// The session ended: whatever comes under its name counts anew.
	clock.at = until
	require.NoError(t, tickets.Count("s-one", until.Add(devices.SessionTTL)))

	// No end given: a session's full length from now.
	require.NoError(t, tickets.Count("s-three", time.Time{}))
	tickets.mu.Lock()
	require.Equal(t, clock.at.Add(devices.SessionTTL), tickets.begun["s-three"].until)
	tickets.mu.Unlock()

	// Many sessions: the table keeps to its bound, and the ended ones go
	// first.
	for i := range maxPhoneSessionsCounted + 50 {
		require.NoError(t, tickets.Count(fmt.Sprintf("many-%d", i), clock.at.Add(time.Duration(i+1)*time.Second)))
	}
	tickets.mu.Lock()
	require.LessOrEqual(t, len(tickets.begun), maxPhoneSessionsCounted)
	tickets.mu.Unlock()
}

// decidePhone is a paired phone with the private half of its approver key.
type decidePhone struct {
	id   string
	cred store.ApproverCredential
	key  *ecdsa.PrivateKey
}

// decidePairPhone pairs a phone named name, as the terminal step does.
func decidePairPhone(t *testing.T, db *sql.DB, name string, now time.Time) decidePhone {
	t.Helper()
	waiting, code, approver := decideBeginPhone(t, db, name, now)
	active, cred, err := store.ActivatePhone(context.Background(), db, code, waiting, now)
	require.NoError(t, err)
	return decidePhone{id: active.ID, cred: cred, key: approver}
}

// decideBeginPhone records a phone named name as waiting, with two fresh
// keys, and returns it, its code and its approver key.
func decideBeginPhone(t *testing.T, db *sql.DB, name string, now time.Time) (store.Phone, string, *ecdsa.PrivateKey) {
	t.Helper()
	gen := func() (*ecdsa.PrivateKey, []byte, []byte) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		spki, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
		require.NoError(t, err)
		point, err := k.PublicKey.Bytes()
		require.NoError(t, err)
		return k, spki, point
	}
	_, transportSPKI, transportPoint := gen()
	approver, approverSPKI, approverPoint := gen()
	waiting, code, err := store.BeginPhonePairing(context.Background(), db, store.NewPhone{Name: name, TransportKey: transportSPKI,
		TransportPoint: transportPoint, ApproverKey: approverPoint, ApproverSPKI: approverSPKI, From: "203.0.113.7",
		AppID: "com.example.owner", AppVersion: "1.0.0", AppSecurity: store.PhoneSecurityTEE}, now)
	require.NoError(t, err)
	return waiting, code, approver
}

// decideProof is p's signature over decision, as its keystore makes one.
func decideProof(t *testing.T, p decidePhone, decision phonemsg.Decision) *PhoneProof {
	t.Helper()
	msg, err := decision.Message()
	require.NoError(t, err)
	digest := sha256.Sum256(msg)
	sig, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	require.NoError(t, err)
	return &PhoneProof{Device: p.id, Decision: decision, Signature: sig}
}

// decideBatch is the decision a phone signs to approve the proposed tasks ids
// as the batch hash.
func decideBatch(p decidePhone, hash string, ids ...string) phonemsg.Decision {
	d := phonemsg.Decision{Bind: phonemsg.Values{needs.BindBatch: hash}, Challenge: []byte("0123456789abcdef0123456789abcdef"),
		Credential: p.cred.ID, Decision: needs.Approve, Device: p.id, Params: phonemsg.Values{}, Ticket: "v1.1.a.b.c"}
	for _, id := range ids {
		d.Items = append(d.Items, phonemsg.Item{ID: needs.ItemID(needs.Proposed, id), Hash: decideHash(id)})
	}
	return d
}

// A phone's proof inside another ceremony is a signature over exactly that
// decision: the kind, the decision, the things and what is bound, by the
// phone the proof names with its own credential. A well-signed message about
// anything else is no proof of this.
func TestVerifyPhoneHash_TheSignedDecisionIsThisOne(t *testing.T) {
	f := newFixture(t)
	decidePhonesOn(f)
	one := decidePairPhone(t, f.db, "phone-one", f.now)
	ctx := decideIn(context.Background(), one.id)
	two := decidePairPhone(t, f.db, "phone-two", f.now)
	hash := decideHash("the batch")
	things := []string{"01TASKA", "01TASKB"}

	cred, err := f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, hash, things, decideProof(t, one, decideBatch(one, hash, things...)))
	require.NoError(t, err)
	require.Equal(t, one.cred.ID, cred.ID)
	// The things in another order are the same things.
	_, err = f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, hash, things, decideProof(t, one, decideBatch(one, hash, "01TASKB", "01TASKA")))
	require.NoError(t, err)

	change := func(change func(*phonemsg.Decision)) *PhoneProof {
		d := decideBatch(one, hash, things...)
		change(&d)
		return decideProof(t, one, d)
	}
	otherPhone := decideProof(t, two, decideBatch(two, hash, things...))
	otherPhone.Device = one.id
	namesAnother := decideProof(t, one, decideBatch(one, hash, things...))
	namesAnother.Device = two.id
	unsigned := decideProof(t, one, decideBatch(one, hash, things...))
	unsigned.Signature = nil
	resigned := decideProof(t, two, decideBatch(one, hash, things...))
	resigned.Device = one.id
	for why, proof := range map[string]*PhoneProof{
		"no proof":                     nil,
		"no signature":                 unsigned,
		"another decision":             change(func(d *phonemsg.Decision) { d.Decision = needs.Deny }),
		"another batch":                change(func(d *phonemsg.Decision) { d.Bind[needs.BindBatch] = decideHash("another batch") }),
		"a member bound beside it":     change(func(d *phonemsg.Decision) { d.Bind[needs.BindMark] = "mark" }),
		"nothing bound":                change(func(d *phonemsg.Decision) { d.Bind = phonemsg.Values{} }),
		"the batch bound as a list":    change(func(d *phonemsg.Decision) { d.Bind[needs.BindBatch] = []string{hash} }),
		"the batch under another name": change(func(d *phonemsg.Decision) { d.Bind = phonemsg.Values{needs.BindOpen: hash} }),
		"a task fewer":                 change(func(d *phonemsg.Decision) { d.Items = d.Items[:1] }),
		"a task more": change(func(d *phonemsg.Decision) {
			d.Items = append(d.Items, phonemsg.Item{ID: needs.ItemID(needs.Proposed, "01TASKC"), Hash: decideHash("c")})
		}),
		"another task":   change(func(d *phonemsg.Decision) { d.Items[1].ID = needs.ItemID(needs.Proposed, "01TASKC") }),
		"one task twice": change(func(d *phonemsg.Decision) { d.Items[1] = d.Items[0] }),
		"things of another kind": change(func(d *phonemsg.Decision) {
			for i, thing := range things {
				d.Items[i].ID = needs.ItemID(needs.Gates, thing)
			}
		}),
		"another credential named":                  change(func(d *phonemsg.Decision) { d.Credential = two.cred.ID }),
		"another phone named in the message":        change(func(d *phonemsg.Decision) { d.Device = two.id }),
		"another phone's signature":                 otherPhone,
		"a proof that names another phone":          namesAnother,
		"the message signed by another phone's key": resigned,
	} {
		in := ctx
		if proof != nil {
			// In the session of the phone it names: refused for what is signed.
			in = decideIn(ctx, proof.Device)
		}
		_, err := f.svc.VerifyPhoneHash(in, HashTaskApprovals, hash, things, proof)
		require.ErrorIs(t, err, ErrPhoneSignature, why)
	}
	// Signed for the batch, and asked of another hash or other things.
	good := decideProof(t, one, decideBatch(one, hash, things...))
	_, err = f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, decideHash("another batch"), things, good)
	require.ErrorIs(t, err, ErrPhoneSignature)
	_, err = f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, hash, []string{"01TASKA"}, good)
	require.ErrorIs(t, err, ErrPhoneSignature)
	_, err = f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, hash, nil, good)
	require.ErrorIs(t, err, ErrPhoneSignature)
	// For a conversation it is no proof: another kind, decision and member.
	_, err = f.svc.VerifyPhoneHash(ctx, HashConversationOpen, hash, things, good)
	require.ErrorIs(t, err, ErrPhoneSignature)

	// A purpose no phone proves, a hash that is none, a restricted caller.
	_, err = f.svc.VerifyPhoneHash(ctx, HashFamilyChange, hash, things, good)
	require.ErrorIs(t, err, ErrPhoneRow)
	_, err = f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, "the batch", things, good)
	require.Error(t, err)
	g := newGrantFixture(t)
	rctx := access.WithView(ctx, restrictedView(t, g, bridge, agent, shell))
	_, err = f.svc.VerifyPhoneHash(rctx, HashTaskApprovals, hash, things, good)
	require.ErrorIs(t, err, ErrRestricted)

	// The control, after every refusal: the proof is still one.
	_, err = f.svc.VerifyPhoneHash(ctx, HashTaskApprovals, hash, things, good)
	require.NoError(t, err)
}

// The proof is one only with the phones feature on and in a session of the
// phone it names (phoneHere), as a request's is: whoever calls it, and on a
// server without peer_auth too.
func TestVerifyPhoneHash_OnlyInThatPhonesSession(t *testing.T) {
	f := newFixture(t)
	decidePhonesOn(f)
	plain := context.Background()
	one := decidePairPhone(t, f.db, "phone-one", f.now)
	two := decidePairPhone(t, f.db, "phone-two", f.now)
	hash := decideHash("the batch")
	things := []string{"01TASKA"}
	good := decideProof(t, one, decideBatch(one, hash, things...))
	advisory := NewGrants(GrantsConfig{DB: f.db, Phones: true, PhoneSession: proofSessionOf, Now: func() time.Time { return f.now }})
	require.True(t, advisory.Advisory())
	for name, verify := range map[string]func(context.Context, HashPurpose, string, []string, *PhoneProof) (store.ApproverCredential, error){
		"with peer_auth": f.svc.VerifyPhoneHash, "without it": advisory.VerifyPhoneHash,
	} {
		for why, ctx := range decideElsewhere(plain, one.id, two.id) {
			_, err := verify(ctx, HashTaskApprovals, hash, things, good)
			require.ErrorIs(t, err, ErrPhoneProofElsewhere, "%s: %s", name, why)
		}
	}
	require.Nil(t, proofLastUsed(t, f.db, one.cred.ID), "refused before the signature is looked at")

	in := decideIn(plain, one.id)
	for why, off := range map[string]func(context.Context, HashPurpose, string, []string, *PhoneProof) (store.ApproverCredential, error){
		"the service": New(Config{DB: f.db, PhoneSession: proofSessionOf}).VerifyPhoneHash,
		"the grants":  NewGrants(GrantsConfig{DB: f.db, PhoneSession: proofSessionOf}).VerifyPhoneHash,
	} {
		_, err := off(in, HashTaskApprovals, hash, things, good)
		require.ErrorIs(t, err, ErrNoProof, "%s with the phones feature off", why)
	}
	// The daemon's own reading is the edge's mark, which this test cannot make.
	_, err := New(Config{DB: f.db, Phones: true}).VerifyPhoneHash(in, HashTaskApprovals, hash, things, good)
	require.ErrorIs(t, err, ErrPhoneProofElsewhere)
	require.Nil(t, proofLastUsed(t, f.db, one.cred.ID))

	// The control: that phone's own session.
	for _, verify := range []func(context.Context, HashPurpose, string, []string, *PhoneProof) (store.ApproverCredential, error){
		f.svc.VerifyPhoneHash, advisory.VerifyPhoneHash,
	} {
		cred, err := verify(in, HashTaskApprovals, hash, things, good)
		require.NoError(t, err)
		require.Equal(t, one.cred.ID, cred.ID)
	}
}

// decidePhonesOn turns the phones feature on for f's service, whose phone's
// session is the one decideIn names.
func decidePhonesOn(f *fixture) {
	f.svc.cfg.Phones, f.svc.cfg.PhoneSession = true, proofSessionOf
}

// decideIn is ctx as a request in a session of the phone device.
func decideIn(ctx context.Context, device string) context.Context {
	return context.WithValue(ctx, proofSessionKey{}, device)
}

// decideElsewhere are requests in which a proof of the phone one is none.
func decideElsewhere(plain context.Context, one, two string) map[string]context.Context {
	in := decideIn(plain, one)
	return map[string]context.Context{
		"no phone's session":      plain,
		"another phone's session": decideIn(plain, two),
		"through a relay":         devices.WithCredential(in, devices.Credential{DeviceID: "01JDEVICE", Kind: store.DeviceRelayKind, Name: "example-host"}),
		"through a key device":    devices.WithCredential(in, devices.Credential{DeviceID: one, Kind: store.DeviceKeyKind, Name: "example-host"}),
	}
}

// decideDeviceProof is the decision a phone signs to approve d's pairing.
func decideDeviceProof(t *testing.T, p decidePhone, d store.Device, inPlace bool) *PhoneProof {
	t.Helper()
	bind := phonemsg.Values{}
	for name, value := range PhoneDeviceBind(d, inPlace) {
		bind[name] = value
	}
	return decideProof(t, p, phonemsg.Decision{Bind: bind, Challenge: []byte("0123456789abcdef0123456789abcdef"),
		Credential: p.cred.ID, Decision: needs.Approve, Device: p.id,
		Items:  []phonemsg.Item{{ID: needs.ItemID(needs.Device, d.ID), Hash: decideHash(d.ID)}},
		Params: phonemsg.Values{}, Ticket: "v1.1.a.b.c"})
}

// A phone approves the pairing of a relay or a key device, over that device
// as the store holds it, and of nothing else: a phone's own pairing never,
// another device's proof never, a restricted caller never.
func TestApproveWithPhone_ARelaysPairingAndNoPhones(t *testing.T) {
	f := deviceNewFixture(t)
	decidePhonesOn(f.fixture)
	phone := decidePairPhone(t, f.db, "phone-one", f.now)
	ctx := decideIn(context.Background(), phone.id)
	relay := f.devicePending(t, "example-laptop")
	other := f.devicePending(t, "example-desktop")

	// What is bound is the device: its fingerprint, its key, where it stands.
	bound := PhoneDeviceBind(relay, false)
	require.Equal(t, map[string]string{needs.BindFingerprint: relay.Fingerprint, needs.BindKey: phonemsg.Hash(relay.PublicKey),
		needs.BindInPlace: PhoneFlag(false)}, bound)
	require.Equal(t, "", PhoneDeviceBind(store.Device{Fingerprint: "ab"}, true)[needs.BindKey], "a device without a key binds none")

	pending := func(id string) {
		t.Helper()
		d, err := store.DeviceByID(ctx, f.db, id)
		require.NoError(t, err)
		require.Equal(t, store.DevicePending, d.Status)
	}
	// A proof for another device.
	_, err := f.approvals.ApproveWithPhone(ctx, relay.ID, false, decideDeviceProof(t, phone, other, false))
	require.ErrorIs(t, err, ErrPhoneSignature)
	// For this device, said to be in place.
	_, err = f.approvals.ApproveWithPhone(ctx, relay.ID, false, decideDeviceProof(t, phone, relay, true))
	require.ErrorIs(t, err, ErrPhoneSignature)
	// For this device with another fingerprint.
	moved := relay
	moved.Fingerprint = other.Fingerprint
	_, err = f.approvals.ApproveWithPhone(ctx, relay.ID, false, decideDeviceProof(t, phone, moved, false))
	require.ErrorIs(t, err, ErrPhoneSignature)
	// In place, for a device that waits: it is not one a code alone paired.
	_, err = f.approvals.ApproveWithPhone(ctx, relay.ID, true, decideDeviceProof(t, phone, relay, true))
	require.Error(t, err)
	// No proof.
	_, err = f.approvals.ApproveWithPhone(ctx, relay.ID, false, nil)
	require.ErrorIs(t, err, ErrPhoneSignature)
	pending(relay.ID)

	// A phone's pairing: whatever is signed.
	waiting, _, _ := decideBeginPhone(t, f.db, "phone-two", f.now)
	asDevice, err := store.DeviceByID(ctx, f.db, waiting.ID)
	require.NoError(t, err)
	require.Equal(t, store.DevicePhoneKind, asDevice.Kind)
	_, err = f.approvals.ApproveWithPhone(ctx, waiting.ID, false, decideDeviceProof(t, phone, asDevice, false))
	require.ErrorIs(t, err, ErrPhoneRow)
	pending(waiting.ID)

	// A restricted caller.
	g := newGrantFixture(t)
	rctx := access.WithView(ctx, restrictedView(t, g, bridge, agent, shell))
	_, err = f.approvals.ApproveWithPhone(rctx, relay.ID, false, decideDeviceProof(t, phone, relay, false))
	require.ErrorIs(t, err, ErrRestricted)
	pending(relay.ID)

	// The phone's own proof of this device, offered anywhere but in its session,
	// and with the phones feature off.
	proof := decideDeviceProof(t, phone, relay, false)
	used := proofLastUsed(t, f.db, phone.cred.ID)
	for why, elsewhere := range decideElsewhere(context.Background(), phone.id, "01JOTHERPHONE") {
		_, err = f.approvals.ApproveWithPhone(elsewhere, relay.ID, false, proof)
		require.ErrorIs(t, err, ErrPhoneProofElsewhere, why)
	}
	f.svc.cfg.Phones = false
	_, err = f.approvals.ApproveWithPhone(ctx, relay.ID, false, proof)
	require.ErrorIs(t, err, ErrNoProof)
	f.svc.cfg.Phones = true
	require.Equal(t, used, proofLastUsed(t, f.db, phone.cred.ID), "refused before the signature is looked at")
	pending(relay.ID)

	// The control: the device's own proof pairs it, once.
	approved, err := f.approvals.ApproveWithPhone(ctx, relay.ID, false, proof)
	require.NoError(t, err)
	require.Equal(t, store.DeviceActive, approved.Status)
	require.Equal(t, phone.cred.ID, approved.ApprovedBy)
	require.Equal(t, phone.id, approved.ApprovedByPhone, "the phone is kept beside its key, which goes with it")
	_, err = f.approvals.ApproveWithPhone(ctx, relay.ID, false, proof)
	require.ErrorIs(t, err, ErrDeviceNotWaiting)
	pending(other.ID)
}
