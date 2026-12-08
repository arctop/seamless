package approval

// Warrant signatures (the warrants optional feature, design note WR1 section
// 2.1): the console's passkey ceremony over a warrant's, or a batch's, hash.
//
// Unlike every other ceremony here, the challenge is not a server nonce bound
// to facts: it IS the hash of the canonical bytes the owner approves
// (warrant.Hash), so the assertion is a signature an executor outside
// Seamless can check against the key it pinned. That leaves nothing to hold
// between the two requests -- the caller computes the same hash again at
// finish (warrants.Service.Challenge, which also checks that what it covers
// still waits for a signature) -- and a replayed assertion can only sign the
// bytes it was made over, once: a warrant leaves requested when it is signed.
//
// Only passkeys enrolled under this daemon's relying party are offered and
// accepted: an executor pins exactly those (the pinned-keys export), so an
// assertion by any other key would sign nothing it could verify. Touch ID keys
// and seam approve never sign a warrant (WR1 section 2.3): they prove the
// owner to Seamless, and leave nothing an executor can check.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
)

// warrantPasskeys are the enrolled passkeys under the current relying party,
// as rows and as internal/passkey verifies them.
func (s *Service) warrantPasskeys(ctx context.Context) ([]store.ApproverCredential, []passkey.Credential, error) {
	rows, err := store.ApproverCredentials(ctx, s.cfg.DB, store.ApproverPasskey)
	if err != nil {
		return nil, nil, err
	}
	rp := s.cfg.Passkeys.RPID()
	var keep []store.ApproverCredential
	var creds []passkey.Credential
	for _, r := range rows {
		if r.RPID != rp {
			continue
		}
		keep = append(keep, r)
		creds = append(creds, ToPasskey(r))
	}
	return keep, creds, nil
}

// WarrantOptions returns the navigator.credentials.get options for an
// assertion over challenge -- a warrant's or a batch's hash -- with user
// verification required, offering the passkeys enrolled under this daemon's
// relying party. ErrNoPasskey when there is none.
func (s *Service) WarrantOptions(ctx context.Context, challenge [32]byte) (json.RawMessage, error) {
	const op = "approval.WarrantOptions"
	if err := refuseRestricted(ctx); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if !s.PasskeysOn() {
		return nil, fmt.Errorf("%s: %w", op, ErrPasskeysOff)
	}
	_, creds, err := s.warrantPasskeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if len(creds) == 0 {
		return nil, fmt.Errorf("%s: %w", op, ErrNoPasskey)
	}
	opts, err := s.cfg.Passkeys.BeginAssertion(challenge[:], creds)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return opts, nil
}

// VerifyWarrantAssertion verifies the browser's assertion response (the JSON
// of PublicKeyCredential.toJSON()) over challenge: its signature by a passkey
// enrolled under this relying party, the origin, the rpIdHash, the user
// presence and verification flags, and the counter. It records the passkey's
// use and returns its row; the caller keeps the assertion as the warrant's
// proof (warrants.Service.AttachPasskeyProof), naming that row.
func (s *Service) VerifyWarrantAssertion(ctx context.Context, challenge [32]byte, response []byte) (store.ApproverCredential, error) {
	const op = "approval.VerifyWarrantAssertion"
	if err := refuseRestricted(ctx); err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	if !s.PasskeysOn() {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, ErrPasskeysOff)
	}
	rows, creds, err := s.warrantPasskeys(ctx)
	if err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	if len(creds) == 0 {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, ErrNoPasskey)
	}
	used, err := s.cfg.Passkeys.FinishAssertion(challenge[:], creds, response)
	if err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	row, ok := rowFor(rows, used.ID)
	if !ok {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, passkey.ErrUnknownCredential)
	}
	if err := store.RecordApproverUse(ctx, s.cfg.DB, row.ID, row.SignCount, used.SignCount, used.BackupState, s.cfg.Now()); err != nil {
		return store.ApproverCredential{}, fmt.Errorf("%s: %w", op, err)
	}
	return row, nil
}

// RelyingParty is the relying party passkeys are enrolled under and the
// origins an assertion may come from: what the pinned-keys export names.
func (s *Service) RelyingParty() (rpID string, origins []string) {
	if s.cfg.Passkeys != nil {
		rpID = s.cfg.Passkeys.RPID()
	}
	return rpID, s.Origins()
}
