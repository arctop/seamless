package approval

// Hash-bound approvals (plan family-fences-board-warrants, FF6): the owner
// approves, with a passkey on the console, something the console showed as
// a content hash -- a family change's preview hash (store.PreviewFamilyChange)
// or an approval batch's hash over proposed tasks
// (store.TaskApprovalBatchHash). The assertion's challenge is exactly the
// hash's 32 bytes: the SHA-256 of the canonical form (RFC 8785) of what the
// page showed, so the signature covers what the owner saw and nothing else.
//
// The ceremony is single use, as every console ceremony is: begin keeps one
// pending entry, naming its purpose and its hash, and finish takes it whether
// or not the assertion verifies. A finish for another purpose or another hash
// finds no ceremony. What the hash covers is judged again by the store inside
// the write it guards (ApplyFamilyChange and ApproveTasks recompute it), so a
// world that moved between the page and the passkey writes nothing.
//
// The ceremony only proves the owner asked. It applies nothing: the caller
// applies the change or the approval with the credential FinishHashApproval
// returns, and records the event.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
)

// HashPurpose names what a hash-bound approval approves. A ceremony begun for
// one purpose never finishes for another.
type HashPurpose string

const (
	// HashFamilyChange approves a family change at its preview hash.
	HashFamilyChange HashPurpose = "family_change"
	// HashTaskApprovals approves a batch of proposed tasks at its batch hash.
	HashTaskApprovals HashPurpose = "task_approvals"
)

// hashApprovalTTL is how long a begun ceremony waits for its assertion.
const hashApprovalTTL = ConsoleUnlockTTL

// maxPendingPerHash caps the ceremonies waiting at once for one purpose and
// hash (makeRoom): past it a begin displaces the oldest of its own, and past
// maxPending in all the oldest of the purpose and hash holding the most.
const maxPendingPerHash = 4

var (
	// ErrNoHashApproval is a finish that names no ceremony in progress for
	// this purpose and hash: expired, already used, or never begun.
	ErrNoHashApproval = errors.New("no approval is in progress for this hash")
	// ErrInvalidHash is a hash that is not "sha256:" and 64 lowercase hex
	// digits, or a purpose this build does not know.
	ErrInvalidHash = errors.New("invalid approval hash: want sha256: and 64 lowercase hex digits")
)

// pendingHash is one hash-bound ceremony between its two requests.
type pendingHash struct {
	purpose   HashPurpose
	hash      string
	challenge []byte
	expires   time.Time
}

// hashScope is what maxPendingPerHash counts a ceremony under.
type hashScope struct {
	purpose HashPurpose
	hash    string
}

func (p *pendingHash) scope() hashScope    { return hashScope{p.purpose, p.hash} }
func (p *pendingHash) deadline() time.Time { return p.expires }

// HashChallenge is the challenge a passkey signs to approve hash: its 32
// bytes. It refuses anything but "sha256:" and 64 lowercase hex digits.
func HashChallenge(hash string) ([]byte, error) {
	digest, ok := strings.CutPrefix(hash, "sha256:")
	if !ok || !validDigest(digest) {
		return nil, ErrInvalidHash
	}
	b, err := hex.DecodeString(digest)
	if err != nil || len(b) != sha256.Size {
		return nil, ErrInvalidHash
	}
	return b, nil
}

func checkPurpose(p HashPurpose) error {
	switch p {
	case HashFamilyChange, HashTaskApprovals, HashConversationOpen, HashConversationClose:
		return nil
	}
	return fmt.Errorf("%w: purpose %q", ErrInvalidHash, p)
}

// gcHashes drops the expired hash ceremonies; the caller holds mu.
func (s *Service) gcHashes(now time.Time) {
	for id, p := range s.hashes {
		if !now.Before(p.expires) {
			delete(s.hashes, id)
		}
	}
}

// BeginHashApproval starts the passkey ceremony that approves hash for
// purpose, returning its id and the navigator.credentials.get options over
// the hash's 32 bytes, allowing every enrolled passkey. The caller computed
// hash from the world as it stands (a preview), never took it from a client
// alone.
func (s *Service) BeginHashApproval(ctx context.Context, purpose HashPurpose, hash string) (Begun, error) {
	const op = "approval.BeginHashApproval"
	if err := refuseRestricted(ctx); err != nil {
		return Begun{}, fmt.Errorf("%s: %w", op, err)
	}
	if !s.PasskeysOn() {
		return Begun{}, fmt.Errorf("%s: %w", op, ErrPasskeysOff)
	}
	if err := checkPurpose(purpose); err != nil {
		return Begun{}, fmt.Errorf("%s: %w", op, err)
	}
	challenge, err := HashChallenge(hash)
	if err != nil {
		return Begun{}, fmt.Errorf("%s: %w", op, err)
	}
	creds, err := s.passkeys(ctx)
	if err != nil {
		return Begun{}, fmt.Errorf("%s: %w", op, err)
	}
	if len(creds) == 0 {
		return Begun{}, fmt.Errorf("%s: %w", op, ErrNoPasskey)
	}
	id, err := core.NewID()
	if err != nil {
		return Begun{}, fmt.Errorf("%s: %w", op, err)
	}
	opts, err := s.cfg.Passkeys.BeginAssertion(challenge, creds)
	if err != nil {
		return Begun{}, fmt.Errorf("%s: %w", op, err)
	}
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hashes == nil {
		s.hashes = map[string]*pendingHash{}
	}
	s.gcHashes(now)
	makeRoom(s.hashes, hashScope{purpose, hash}, maxPendingPerHash)
	s.hashes[id] = &pendingHash{purpose: purpose, hash: hash, challenge: challenge, expires: now.Add(hashApprovalTTL)}
	return Begun{ID: id, Options: opts}, nil
}

// FinishHashApproval verifies the assertion for ceremony id, which must have
// been begun for this purpose and hash, and records the passkey's use (a
// compare-and-set on its counter), returning the passkey that approved it.
// hash is the one the caller computed again from the world as it stands, so a
// world that moved since the ceremony began finds no ceremony. A ceremony is
// single use: a failed assertion ends it too.
func (s *Service) FinishHashApproval(ctx context.Context, id string, purpose HashPurpose, hash string, response []byte) (store.ApproverCredential, error) {
	const op = "approval.FinishHashApproval"
	if err := refuseRestricted(ctx); err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	if !s.PasskeysOn() {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, ErrPasskeysOff)
	}
	now := s.cfg.Now()
	s.mu.Lock()
	s.gcHashes(now)
	p, ok := s.hashes[id]
	if ok {
		delete(s.hashes, id)
	}
	s.mu.Unlock()
	if !ok || p.purpose != purpose || p.hash != hash {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, ErrNoHashApproval)
	}
	rows, err := store.ApproverCredentials(ctx, s.cfg.DB, store.ApproverPasskey)
	if err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	allowed := make([]passkey.Credential, len(rows))
	for i, r := range rows {
		allowed[i] = ToPasskey(r)
	}
	used, err := s.cfg.Passkeys.FinishAssertion(p.challenge, allowed, response)
	if err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	row, ok := rowFor(rows, used.ID)
	if !ok {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, passkey.ErrUnknownCredential)
	}
	if err := store.RecordApproverUse(ctx, s.cfg.DB, row.ID, row.SignCount, used.SignCount, used.BackupState, now); err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	return row, nil
}

// VerifyPhoneHash is FinishHashApproval for a paired phone: its proof of a
// hash-bound approval of the things it names. The phone's message binds the
// hash under the member of its purpose (a batch of proposed tasks, a board
// conversation's opening) and names exactly those things as its items; no
// ceremony was begun and none is kept, because the message itself is single
// use (its ticket). A family change is never a phone's: ErrPhoneRow.
//
// It is taken with the phones feature on and in a session of that phone, and
// nowhere else (phoneHere).
//
// hash is the one the caller computed from the world as it stands; what it
// covers is judged again by the store inside the write it guards.
func (s *Service) VerifyPhoneHash(ctx context.Context, purpose HashPurpose, hash string, things []string, proof *PhoneProof) (store.ApproverCredential, error) {
	const op = "approval.VerifyPhoneHash"
	if err := refuseRestricted(ctx); err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	if _, err := HashChallenge(hash); err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	var kind, decision, member string
	switch purpose {
	case HashTaskApprovals:
		kind, decision, member = needs.Proposed, needs.Approve, needs.BindBatch
	case HashConversationOpen:
		kind, decision, member = needs.Conversation, needs.Open, needs.BindOpen
	default:
		return store.ApproverCredential{}, fmt.Errorf("%s: %w: purpose %q", op, ErrPhoneRow, purpose)
	}
	cred, err := s.verifyPhoneDecision(ctx, proof, kind, decision, things, map[string]string{member: hash})
	if err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	return cred, nil
}
