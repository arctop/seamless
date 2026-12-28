package approval

// The ticket of a paired phone's decision (plan:phone-app, design section 5).
//
// A decision has two requests. Begin checks what the phone asks against the
// server's own state and answers a ticket, a challenge and what the kind
// binds; finish carries the ask again with the ticket and the signature.
// Nothing is stored between the two: the ticket carries a deadline, a nonce
// and two keyed hashes under a secret only this process holds, and finish
// computes both again from the ask as it was sent and the server's state as
// it stands.
//
//   - The seal covers the phone, its credential and what was asked (the
//     decision, the items with their hashes, the params). A ticket of another
//     process, another phone or another ask fails it: ErrPhoneTicket.
//   - The challenge is the design's: the same parts, and what the kind binds.
//     With the seal good and the challenge not, the ask is the one begun and
//     the server's state moved under it (a request's facts, a conversation's
//     other side): a *PhoneChangedError, and never a bad signature.
//
// So a signature is only ever verified over a message this process handed
// out for exactly this decision, and a failure there is the phone's own
// (ErrPhoneSignature, which the pause counts).
//
// A ticket is good for one decision: its nonce is claimed once, after the
// signature verified (Claim). Claimed nonces, the secret and the count of
// begins per session are gone at a restart, and so is every ticket.
//
// This file also holds what the three ceremonies outside a request's own
// (a board conversation, a batch of proposed tasks, a device's pairing) share
// when a phone proves them: verifyPhoneDecision.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

const (
	// PhoneTicketTTL is how long a decision's ticket waits for its signature.
	PhoneTicketTTL = ConsoleUnlockTTL
	// PhoneBeginsMax is how many decisions one session of a phone begins
	// (devices.Phone.Session). A session lasts fifteen minutes and is never
	// renewed, so this is eight a minute for its whole life: more than a
	// person presses, and a bound on what a faulty app asks the server to
	// read.
	PhoneBeginsMax = 120
	// phoneNonceBytes is a ticket's nonce.
	phoneNonceBytes = 16
	// phoneSealTag starts what a ticket's seal covers. It is no message tag
	// (phonemsg): nothing signs it.
	phoneSealTag = "seamless phone decision ticket v1"
	// maxPhoneSessionsCounted bounds the table of begins per session: past
	// it the sessions that ended go, then the oldest.
	maxPhoneSessionsCounted = 4096
)

// ErrPhoneLimit is a session that began more decisions than PhoneBeginsMax:
// it begins no more. The phone opens another session.
var ErrPhoneLimit = errors.New("this session began too many decisions: open a new session")

// PhoneCannotError is a decision a phone may make and signed well, which the
// server will not carry out as things stand: Reason is a fixed word (the
// PhoneCannot constants), never content. Nothing was written. The item still
// waits, and the console's page says what stands in the way.
type PhoneCannotError struct{ Reason string }

func (e *PhoneCannotError) Error() string {
	return "that decision cannot be made as things stand (" + e.Reason + "): read it on the console"
}

// The reasons of a PhoneCannotError.
const (
	// PhoneCannotHeld is a gate a live claim holds: the claim is released
	// first.
	PhoneCannotHeld = "held"
	// PhoneCannotStale is a held write whose target changed after it was
	// held: releasing it would undo that change, so it is discarded instead.
	PhoneCannotStale = "stale"
	// PhoneCannotNever is a request no proof approves (a sealed project, a
	// process that is no agent, a move that no longer fits): it is denied.
	PhoneCannotNever = "never"
	// PhoneCannotOff is a decision whose service this server does not run.
	PhoneCannotOff = "off"
	// PhoneCannotFailed is a review's entries none of which could be
	// carried out.
	PhoneCannotFailed = "failed"
)

// PhoneTickets issues and checks the tickets of phones' decisions. It is safe
// for concurrent use.
type PhoneTickets struct {
	secret []byte
	now    func() time.Time

	mu sync.Mutex
	// used are the nonces of the tickets a decision was made with, each
	// until its deadline.
	used map[string]int64
	// begun counts the decisions each session began, until the session ends.
	begun map[string]phoneBegun
}

type phoneBegun struct {
	n     int
	until time.Time
}

// NewPhoneTickets returns the tickets of one process; now nil means time.Now.
func NewPhoneTickets(now func() time.Time) (*PhoneTickets, error) {
	secret := make([]byte, sha256.Size)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("approval.NewPhoneTickets: %w", err)
	}
	if now == nil {
		now = time.Now
	}
	return &PhoneTickets{secret: secret, now: now, used: map[string]int64{}, begun: map[string]phoneBegun{}}, nil
}

// Count counts one more decision begun by session, which ends at until (the
// zero time means a session's full length from now), and answers
// ErrPhoneLimit past PhoneBeginsMax. A begin counts whether or not it is
// answered a ticket.
func (t *PhoneTickets) Count(session string, until time.Time) error {
	now := t.now()
	if until.IsZero() {
		until = now.Add(devices.SessionTTL)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	b, ok := t.begun[session]
	if !ok || !now.Before(b.until) {
		if !ok && len(t.begun) >= maxPhoneSessionsCounted {
			t.trimBegun(now)
		}
		b = phoneBegun{until: until}
	}
	b.n++
	t.begun[session] = b
	if b.n > PhoneBeginsMax {
		return ErrPhoneLimit
	}
	return nil
}

// trimBegun makes room in the table: the sessions that ended go, and when
// none has, the quarter that ends first. The caller holds mu.
func (t *PhoneTickets) trimBegun(now time.Time) {
	for k, b := range t.begun {
		if !now.Before(b.until) {
			delete(t.begun, k)
		}
	}
	if len(t.begun) < maxPhoneSessionsCounted {
		return
	}
	keys := make([]string, 0, len(t.begun))
	for k := range t.begun {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int { return t.begun[a].until.Compare(t.begun[b].until) })
	for _, k := range keys[:len(keys)/4] {
		delete(t.begun, k)
	}
}

// mac is a keyed hash of parts under this process's secret, each part
// followed by a zero byte.
func (t *PhoneTickets) mac(parts ...[]byte) []byte {
	m := hmac.New(sha256.New, t.secret)
	for _, part := range parts {
		m.Write(part)
		m.Write([]byte{0})
	}
	return m.Sum(nil)
}

// seal covers a ticket's own parts and what was asked, without what the kind
// binds.
func (t *PhoneTickets) seal(deadline int64, nonce []byte, device, credential string, ask PhoneAsk) ([]byte, error) {
	terms, err := phonemsg.Terms(ask.Decision, ask.Items, ask.Params, phonemsg.Values{})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(terms)
	return t.mac([]byte(phoneSealTag), []byte(strconv.FormatInt(deadline, 10)), nonce, []byte(device), []byte(credential), sum[:]), nil
}

// challenge is the design's: a keyed hash of the decision's tag, the ticket's
// deadline and nonce, the phone, its credential and the SHA-256 of the
// decision's terms (phonemsg.Terms), each followed by a zero byte.
func (t *PhoneTickets) challenge(deadline int64, nonce []byte, device, credential string, ask PhoneAsk, bind phonemsg.Values) ([]byte, error) {
	terms, err := phonemsg.Terms(ask.Decision, ask.Items, ask.Params, bind)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(terms)
	return t.mac([]byte(phonemsg.TagDecision), []byte(strconv.FormatInt(deadline, 10)), nonce, []byte(device), []byte(credential), sum[:]), nil
}

// Issue answers the ticket of the decision ask, begun by the phone device
// whose approver credential is credential, binding bind: the caller checked
// the ask against the server's state and computed bind from it. Nothing is
// stored.
func (t *PhoneTickets) Issue(device, credential string, ask PhoneAsk, bind phonemsg.Values) (PhoneTicket, error) {
	const op = "approval.PhoneTickets.Issue"
	if device == "" || credential == "" {
		return PhoneTicket{}, fmt.Errorf("%s: %w: a ticket names its phone and its credential", op, ErrPhoneParams)
	}
	nonce := make([]byte, phoneNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return PhoneTicket{}, fmt.Errorf("%s: %w", op, err)
	}
	expires := t.now().Add(PhoneTicketTTL)
	deadline := expires.Unix()
	seal, err := t.seal(deadline, nonce, device, credential, ask)
	if err != nil {
		return PhoneTicket{}, fmt.Errorf("%s: %w: %w", op, ErrPhoneParams, err)
	}
	challenge, err := t.challenge(deadline, nonce, device, credential, ask, bind)
	if err != nil {
		return PhoneTicket{}, fmt.Errorf("%s: %w: %w", op, ErrPhoneParams, err)
	}
	enc := base64.RawURLEncoding
	ticket := "v1." + strconv.FormatInt(deadline, 10) + "." + enc.EncodeToString(nonce) + "." + enc.EncodeToString(seal) + "." +
		enc.EncodeToString(challenge)
	return PhoneTicket{Ticket: ticket, Challenge: challenge, Bind: bind, Credential: credential, Device: device,
		ExpiresAt: time.Unix(deadline, 0).UTC()}, nil
}

// PhoneOpened is a ticket that has its form and is before its deadline. It
// proves nothing yet: Rebuild checks it against the ask.
type PhoneOpened struct {
	ticket    string
	deadline  int64
	nonce     []byte
	seal      []byte
	challenge []byte
}

// Open reads ticket: "v1", a deadline, a nonce, a seal and a challenge,
// joined by dots, in one spelling. A ticket of another form, past its
// deadline or with a deadline no ticket of now could have is ErrPhoneTicket.
func (t *PhoneTickets) Open(ticket string) (PhoneOpened, error) {
	parts := strings.Split(ticket, ".")
	if len(parts) != 5 || parts[0] != "v1" {
		return PhoneOpened{}, ErrPhoneTicket
	}
	deadline, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || parts[1] != strconv.FormatInt(deadline, 10) {
		return PhoneOpened{}, ErrPhoneTicket
	}
	enc := base64.RawURLEncoding.Strict()
	nonce, err := enc.DecodeString(parts[2])
	if err != nil || len(nonce) != phoneNonceBytes {
		return PhoneOpened{}, ErrPhoneTicket
	}
	seal, err := enc.DecodeString(parts[3])
	if err != nil || len(seal) != sha256.Size {
		return PhoneOpened{}, ErrPhoneTicket
	}
	challenge, err := enc.DecodeString(parts[4])
	if err != nil || len(challenge) != sha256.Size {
		return PhoneOpened{}, ErrPhoneTicket
	}
	now := t.now()
	if now.Unix() >= deadline || deadline > now.Add(PhoneTicketTTL).Unix() {
		return PhoneOpened{}, ErrPhoneTicket
	}
	return PhoneOpened{ticket: ticket, deadline: deadline, nonce: nonce, seal: seal, challenge: challenge}, nil
}

// Rebuild answers the message the phone device signed with credential for
// the decision ask on ticket o, from what the server computed now: bind is
// the kind's, computed again from the server's own state. The ask must be the
// one the ticket was issued for, by this process, to this phone and
// credential (ErrPhoneTicket otherwise), and bind what it was then (a
// *PhoneChangedError naming the ask's items otherwise).
func (t *PhoneTickets) Rebuild(o PhoneOpened, device, credential string, ask PhoneAsk, bind phonemsg.Values) (phonemsg.Decision, error) {
	seal, err := t.seal(o.deadline, o.nonce, device, credential, ask)
	if err != nil || !hmac.Equal(seal, o.seal) {
		return phonemsg.Decision{}, ErrPhoneTicket
	}
	challenge, err := t.challenge(o.deadline, o.nonce, device, credential, ask, bind)
	if err != nil {
		return phonemsg.Decision{}, fmt.Errorf("approval.PhoneTickets.Rebuild: %w: %w", ErrPhoneParams, err)
	}
	if !hmac.Equal(challenge, o.challenge) {
		ids := make([]string, 0, len(ask.Items))
		for _, it := range ask.Items {
			ids = append(ids, it.ID)
		}
		return phonemsg.Decision{}, &PhoneChangedError{Items: ids}
	}
	return phonemsg.Decision{Bind: bind, Challenge: challenge, Credential: credential, Decision: ask.Decision, Device: device,
		Items: ask.Items, Params: ask.Params, Ticket: o.ticket}, nil
}

// Claim marks o's nonce used, refusing one used already (ErrPhoneTicket): of
// two decisions on one ticket exactly one goes on. The caller verified the
// signature first, so a ticket is never spent by a request that could not
// have made the decision.
func (t *PhoneTickets) Claim(o PhoneOpened) error {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, d := range t.used {
		if now.Unix() >= d {
			delete(t.used, k)
		}
	}
	key := string(o.nonce)
	if _, ok := t.used[key]; ok {
		return ErrPhoneTicket
	}
	t.used[key] = o.deadline
	return nil
}

// verifyPhoneDecision is the proof of a paired phone inside a ceremony that
// is not a request's own (a board conversation, a batch of proposed tasks, a
// device's pairing). The proof is offered where a phone's comes from, with
// the feature on (phoneHere), as for a request. Its message must decide
// exactly this, decision on the things of kind, in any order and no other,
// and bind each member of bind to its value; then its signature must verify
// with the key of the phone it names (VerifyPhone, the one verifying
// function). It returns that phone's credential. A proof that is about
// something else is refused as a signature that does not verify: a signature
// over another decision is none over this one.
func (s *Service) verifyPhoneDecision(ctx context.Context, proof *PhoneProof, kind, decision string, things []string,
	bind map[string]string) (store.ApproverCredential, error) {
	if proof == nil || proof.Device == "" || len(proof.Signature) == 0 {
		return store.ApproverCredential{}, fmt.Errorf("%w: no phone's proof", ErrPhoneSignature)
	}
	if err := s.phoneHere(ctx, proof.Device); err != nil {
		return store.ApproverCredential{}, err
	}
	d := proof.Decision
	other := fmt.Errorf("%w: the signed decision is another one", ErrPhoneSignature)
	if d.Decision != decision || d.Device != proof.Device || len(d.Items) != len(things) || len(things) == 0 {
		return store.ApproverCredential{}, other
	}
	want := make([]string, 0, len(things))
	for _, thing := range things {
		want = append(want, needs.ItemID(kind, thing))
	}
	got := make([]string, 0, len(d.Items))
	for _, it := range d.Items {
		got = append(got, it.ID)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) || len(slices.Compact(got)) != len(want) {
		return store.ApproverCredential{}, other
	}
	if len(d.Bind) != len(bind) {
		return store.ApproverCredential{}, other
	}
	for name, value := range bind {
		if signed, ok := d.Bind[name].(string); !ok || signed != value {
			return store.ApproverCredential{}, other
		}
	}
	message, err := d.Message()
	if err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%w: %w", ErrPhoneSignature, err)
	}
	cred, err := VerifyPhone(ctx, s.cfg.DB, proof.Device, message, proof.Signature, s.cfg.Now())
	if err != nil {
		return store.ApproverCredential{}, err
	}
	if cred.ID != d.Credential {
		return store.ApproverCredential{}, other
	}
	return cred, nil
}
