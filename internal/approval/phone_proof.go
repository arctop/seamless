package approval

// A phone's signature, verified, and the pause that bad ones earn
// (plan:phone-app, design sections 5 and 13; the phones feature, off by
// default).
//
// VerifyPhone is the one place a signature by a phone's approver key is
// checked: a decision (prove, for an access request; the decisions of
// internal/console for the rest) and an unlock both end here. It never takes
// a credential id from its caller: the key is the one enrolled for the phone
// whose session made the request, so a signature by another phone's key, by a
// Touch ID key or by a passkey verifies nowhere.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// The pause of design section 13: PhonePauseFailures bad signatures within
// PhonePauseWindow pause that phone's decisions and unlocks for
// PhonePauseLength.
const (
	PhonePauseFailures = 5
	PhonePauseWindow   = 10 * time.Minute
	PhonePauseLength   = 15 * time.Minute
	// phonePauseMax bounds how many phones a PhonePause remembers at once.
	// Only a request that proved a session of a paired phone is counted, so
	// the table is as large as the phones that failed lately; the bound holds
	// whatever a caller does.
	phonePauseMax = 256
)

// phoneProofKeyLen is a raw uncompressed P-256 point: what a phone's approver
// key is stored as.
const phoneProofKeyLen = 65

// phoneProofDecoy verifies nothing: a signature offered for a phone that has
// no usable key is checked against it, so that answer takes the time a paired
// phone's takes.
var phoneProofDecoy = sync.OnceValue(func() *ecdsa.PublicKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil
	}
	return &k.PublicKey
})

// VerifyPhone is the one verifying function of a phone's signatures: it
// verifies signature over message with the approver key of the paired phone
// device, records the key's use at now, and returns the credential.
//
// device is the phone whose session made the request (devices.PhoneOf), never
// an id the request named. The phone must be active now. Its credential is
// read by the phone's id and must be of kind phone, that phone's own, and the
// key its device row holds; no caller passes a credential in. The signature
// is ASN.1 ECDSA P-256 over SHA-256 of message, as VerifyTouchID checks one.
// message is the bytes the server built again from its own state
// (phonemsg.Decision, phonemsg.Unlock), never bytes the phone sent.
//
// Every refusal is ErrPhoneSignature and nothing else: a phone that is not
// paired, one that is revoked, one without a key, a key of another kind and a
// signature that does not verify are not told apart, and each takes one
// verification. Any other error is a failed read or write of the store: it
// refuses too, and is no bad signature to count (PhonePause).
func VerifyPhone(ctx context.Context, db *sql.DB, device string, message, signature []byte, now time.Time) (store.ApproverCredential, error) {
	const op = "approval.VerifyPhone"
	refused := fmt.Errorf("%s: %w", op, ErrPhoneSignature)
	if db == nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: no store", op)
	}
	var (
		cred store.ApproverCredential
		key  *ecdsa.PublicKey
	)
	phone, err := store.PhoneByID(ctx, db, device)
	switch {
	case errors.Is(err, store.ErrDeviceNotFound), errors.Is(err, store.ErrNotPhone):
	case err != nil:
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	case phone.Kind == store.DevicePhoneKind && phone.ID == device && phone.StatusAt(now) == store.DeviceActive:
		c, cerr := store.PhoneApprover(ctx, db, device)
		switch {
		case errors.Is(cerr, store.ErrApproverNotFound):
		case cerr != nil:
			return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, cerr)
		default:
			// The kind before the key: a Touch ID key and a passkey are P-256
			// keys too, and neither signs for a phone.
			if c.Kind == store.ApproverPhone && c.DeviceID == device && len(c.PublicKey) == phoneProofKeyLen &&
				subtle.ConstantTimeCompare(c.PublicKey, phone.ApproverKey) == 1 {
				if pub, perr := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), c.PublicKey); perr == nil {
					cred, key = c, pub
				}
			}
		}
	}
	known := key != nil
	if !known {
		key = phoneProofDecoy()
	}
	digest := sha256.Sum256(message)
	ok := key != nil && ecdsa.VerifyASN1(key, digest[:], signature)
	if !ok || !known || device == "" || len(message) == 0 {
		return store.ApproverCredential{}, refused
	}
	// A phone's key has no counter: the use is the time. The write names the
	// row, so a phone revoked since the read above (its credential is deleted
	// with it) is refused here.
	if err := store.RecordApproverUse(ctx, db, cred.ID, cred.SignCount, cred.SignCount, cred.BackupState, now); err != nil {
		if errors.Is(err, store.ErrApproverNotFound) {
			return store.ApproverCredential{}, refused
		}
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	used := now
	cred.LastUsedAt = &used
	return cred, nil
}

// PhonePause counts bad signatures, decisions and unlocks together:
// PhonePauseFailures within PhonePauseWindow pause that phone's decisions and
// unlocks for PhonePauseLength. Reads go on, and the desk decides as always.
//
// The caller asks Check before it looks at a signature, and calls Failed for
// each one VerifyPhone refused as ErrPhoneSignature (a failed read of the
// store is no bad signature). Only a request in a session of the phone is
// counted, so nobody without the phone's transport key can pause it.
//
// It is safe for concurrent use, forgets at a restart, and holds at most
// phonePauseMax phones.
type PhonePause struct {
	now func() time.Time

	mu     sync.Mutex
	phones map[string]*phonePauseState
}

// phonePauseState is what a PhonePause holds of one phone.
type phonePauseState struct {
	// failed are the bad signatures still inside the window, oldest first:
	// never more than PhonePauseFailures-1, since the next one pauses.
	failed []time.Time
	// until is when the pause ends; zero while the phone is not paused.
	until time.Time
}

// NewPhonePause returns an empty one; now nil means time.Now.
func NewPhonePause(now func() time.Time) *PhonePause {
	return &PhonePause{now: now, phones: map[string]*phonePauseState{}}
}

func (p *PhonePause) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// Failed counts one bad signature of device. The one that makes
// PhonePauseFailures within PhonePauseWindow starts the pause; while a phone
// is paused nothing more is counted, and its count starts again at the
// pause's end.
func (p *PhonePause) Failed(device string) {
	if device == "" {
		return
	}
	now := p.clock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.phones == nil {
		p.phones = map[string]*phonePauseState{}
	}
	st := p.phones[device]
	if st == nil {
		p.room(now)
		st = &phonePauseState{}
		p.phones[device] = st
	}
	if now.Before(st.until) {
		return
	}
	st.until = time.Time{}
	st.failed = append(phonePauseWindowed(st.failed, now), now)
	if len(st.failed) >= PhonePauseFailures {
		st.failed = nil
		st.until = now.Add(PhonePauseLength)
	}
}

// Check answers a *PhonePausedError while device is paused, else nil.
func (p *PhonePause) Check(device string) error {
	now := p.clock()
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.phones[device]
	if st == nil {
		return nil
	}
	if now.Before(st.until) {
		return &PhonePausedError{Until: st.until}
	}
	st.until = time.Time{}
	if st.failed = phonePauseWindowed(st.failed, now); len(st.failed) == 0 {
		delete(p.phones, device)
	}
	return nil
}

// phonePauseWindowed keeps the failures less than PhonePauseWindow old at now.
func phonePauseWindowed(failed []time.Time, now time.Time) []time.Time {
	keep := failed[:0]
	for _, at := range failed {
		if now.Sub(at) < PhonePauseWindow {
			keep = append(keep, at)
		}
	}
	return keep
}

// room makes room for one more phone. The caller holds mu. A phone that is
// neither paused nor has a failure inside the window is forgotten first. If
// the table is still full, the phone whose newest failure is the oldest goes;
// a paused phone goes only when every phone held is paused, and then the one
// whose pause ends first.
func (p *PhonePause) room(now time.Time) {
	if len(p.phones) < phonePauseMax {
		return
	}
	for id, st := range p.phones {
		if now.Before(st.until) {
			continue
		}
		if st.failed = phonePauseWindowed(st.failed, now); len(st.failed) == 0 {
			delete(p.phones, id)
		}
	}
	for len(p.phones) >= phonePauseMax {
		victim, victimPaused := "", true
		var victimMark time.Time
		for id, st := range p.phones {
			paused := now.Before(st.until)
			mark := st.until
			if !paused {
				mark = st.failed[len(st.failed)-1]
			}
			// An unpaused phone goes before any paused one; among equals the
			// older mark goes, and the id settles a tie.
			if victim == "" || (victimPaused && !paused) ||
				(victimPaused == paused && (mark.Before(victimMark) || (mark.Equal(victimMark) && id < victim))) {
				victim, victimPaused, victimMark = id, paused, mark
			}
		}
		delete(p.phones, victim)
	}
}
