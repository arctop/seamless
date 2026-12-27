package approval

// A paired phone's unlock of a locked project (plan:phone-app, step A12; the
// phones feature): the phone's version of a browser's console unlock
// (console_unlock.go). The owner opens one locked project on one phone, for
// ConsoleLeaseLength.
//
//   - The phone begins its own unlock, in a session of its own
//     (BeginPhoneUnlock). The row is bound to that phone from the start: its
//     token hash is taken over the phone's device id and transport key
//     (store.HashPhoneUnlock), and its challenge names the row, the project
//     and that token hash over a fresh nonce.
//   - The phone's approver key signs phonemsg.Unlock, one biometric, one
//     signature. FinishPhoneUnlock builds the message again from the pending
//     row and the phone's own credential, never from bytes the phone sent,
//     and verifies the signature with the one verifying function
//     (VerifyPhone). A signature made for another project, another phone,
//     another unlock or a decision is over other bytes and fails.
//   - The grant is the store's compare-and-set on the pending row, which
//     clears the challenge: an unlock goes live once, and its signature opens
//     nothing a second time.
//
// The result is a store.ConsoleUnlock row. It is never a lease: nothing an
// agent's process asks reads it, the owner's included. On a server whose
// file keeps phones away from locked projects (Config.PhonesKeptOut) nothing
// begins and nothing goes live.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
)

var (
	// ErrPhoneNotLocked is an unlock asked of a project that is not locked:
	// there is nothing to unlock, and no row is made for it.
	ErrPhoneNotLocked = errors.New("that project is not locked: there is nothing to unlock")
	// ErrPhoneNotPaired is an unlock asked for a device that is not an
	// active phone with the transport key its session was opened with, or
	// asked of a server whose phones feature is off.
	ErrPhoneNotPaired = errors.New("this phone is not paired here")
)

// PhoneUnlocksKeptOut reports whether no paired phone opens a locked project
// on this server: its file keeps phones away from them
// (Config.PhonesKeptOut), or the phones feature is off. Then no phone begins
// an unlock, none goes live, and one that was live opens nothing.
func (s *Service) PhoneUnlocksKeptOut() bool { return s.cfg.PhonesKeptOut || !s.phoneUnlocksOn() }

// phoneUnlocksOn reports whether the phones feature is on for this service.
// The switch is step A5's (Config.Phones, read through Service.PhonesOn); a
// service built without that step has no switch, and the owner API that
// calls these methods exists only with the feature on.
func (s *Service) phoneUnlocksOn() bool {
	if sw, ok := any(s).(interface{ PhonesOn() bool }); ok {
		return sw.PhonesOn()
	}
	return true
}

// pairedPhone returns the phone device while it is active and its transport
// key hashes to keyHash, ErrPhoneNotPaired otherwise.
func (s *Service) pairedPhone(ctx context.Context, device, keyHash string) (store.Phone, error) {
	p, err := store.PhoneByID(ctx, s.cfg.DB, device)
	switch {
	case errors.Is(err, store.ErrDeviceNotFound), errors.Is(err, store.ErrNotPhone):
		return store.Phone{}, ErrPhoneNotPaired
	case err != nil:
		return store.Phone{}, err
	}
	sum := sha256.Sum256(p.PublicKey)
	if p.Kind != store.DevicePhoneKind || p.Status != store.DeviceActive || len(p.PublicKey) == 0 || hex.EncodeToString(sum[:]) != keyHash {
		return store.Phone{}, ErrPhoneNotPaired
	}
	return p, nil
}

// BeginPhoneUnlock starts an unlock of project for the paired phone device,
// whose session was opened with the transport key that hashes to keyHash. It
// answers what the phone signs: the unlock's id, its challenge and the
// phone's approver credential. The row waits ConsoleUnlockTTL. The caller
// has checked that project is locked, and that the request is that phone's
// own session.
func (s *Service) BeginPhoneUnlock(ctx context.Context, device, keyHash, project string) (PhoneUnlockTicket, error) {
	const op = "approval.BeginPhoneUnlock"
	if err := refuseRestricted(ctx); err != nil {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, err)
	}
	if !s.phoneUnlocksOn() {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, ErrPhoneNotPaired)
	}
	if s.cfg.PhonesKeptOut {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, ErrPhoneKeptOut)
	}
	if _, err := s.pairedPhone(ctx, device, keyHash); err != nil {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, err)
	}
	cred, err := store.PhoneApprover(ctx, s.cfg.DB, device)
	if errors.Is(err, store.ErrApproverNotFound) {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, ErrPhoneNotPaired)
	}
	if err != nil {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, err)
	}
	u, err := store.BeginPhoneUnlock(ctx, s.cfg.DB, project, device, keyHash, s.ConsoleLeaseLength(), ConsoleUnlockTTL, s.cfg.Now())
	if err != nil {
		return PhoneUnlockTicket{}, fmt.Errorf("%s: %w", op, err)
	}
	return PhoneUnlockTicket{Unlock: u.ID, Project: u.Project, Challenge: u.Challenge, Credential: cred.ID, Device: device,
		ExpiresAt: u.PendingUntil}, nil
}

// FinishPhoneUnlock makes unlock live: the one the phone device began for
// project and that still waits. It builds phonemsg.Unlock from the pending
// row and the phone's credential, verifies signature over it with that
// phone's approver key (VerifyPhone), and grants the row for its lease. An
// unlock that is not this phone's, not this project's, live already, ended or
// past its deadline is ErrPhoneTicket, and no signature is looked at for it;
// a signature that does not verify is ErrPhoneSignature, and the row waits
// on.
func (s *Service) FinishPhoneUnlock(ctx context.Context, device, keyHash, project, unlock string, signature []byte) (store.ConsoleUnlock, error) {
	const op = "approval.FinishPhoneUnlock"
	if err := refuseRestricted(ctx); err != nil {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	if !s.phoneUnlocksOn() {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrPhoneNotPaired)
	}
	if s.cfg.PhonesKeptOut {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrPhoneKeptOut)
	}
	now := s.cfg.Now()
	pending, err := store.PendingPhoneUnlock(ctx, s.cfg.DB, unlock, project, device, keyHash, now)
	if errors.Is(err, store.ErrConsoleUnlockNotFound) {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrPhoneTicket)
	}
	if err != nil {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	cred, err := store.PhoneApprover(ctx, s.cfg.DB, device)
	if errors.Is(err, store.ErrApproverNotFound) {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrPhoneSignature)
	}
	if err != nil {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	// The message is the server's own: the row's challenge, id and project,
	// this session's phone and that phone's credential.
	msg, err := phonemsg.Unlock{Challenge: pending.Challenge, Credential: cred.ID, Device: device, Project: pending.Project,
		Unlock: pending.ID}.Message()
	if err != nil {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	used, err := VerifyPhone(ctx, s.cfg.DB, device, msg, signature, now)
	if err != nil {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	if used.ID != cred.ID || used.Kind != store.ApproverPhone || used.DeviceID != device {
		// The key that verified is not the one the message names.
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrPhoneSignature)
	}
	granted, err := store.GrantConsoleUnlock(ctx, s.cfg.DB, pending.ID, pending.TokenHash, cred.ID, now)
	if errors.Is(err, store.ErrConsoleUnlockNotFound) {
		// Granted by a request that raced this one, or its deadline passed.
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, ErrPhoneTicket)
	}
	if err != nil {
		return store.ConsoleUnlock{}, fmt.Errorf("%s: %w", op, err)
	}
	s.record(ctx, core.Event{Kind: EventConsoleUnlocked, ItemID: granted.ID, ProjectSlug: granted.Project,
		Payload: map[string]any{"proof": ProofPhone, "device": device, "credential": cred.ID, "seconds": int64(granted.Lease / time.Second)}})
	return granted, nil
}

// EndPhoneUnlock locks project again for the phone device: its live unlock
// of project ends now, and so does one it began and has not signed. It needs
// no signature, since it only takes away the phone's own access, and it is
// not held back where phones are kept out. It returns how many live unlocks
// ended; none is no error.
func (s *Service) EndPhoneUnlock(ctx context.Context, device, keyHash, project string) (int64, error) {
	const op = "approval.EndPhoneUnlock"
	if err := refuseRestricted(ctx); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n, err := store.EndPhoneUnlocks(ctx, s.cfg.DB, store.HashPhoneUnlock(device, keyHash), project, s.cfg.Now())
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return n, nil
}

// PhoneUnlocks returns what the phone device has open now, what ends first
// first: its live unlocks, one a project (the one that lasts longest). A
// server that keeps phones out has none to show.
func (s *Service) PhoneUnlocks(ctx context.Context, device, keyHash string) ([]PhoneUnlocked, error) {
	const op = "approval.PhoneUnlocks"
	if s.PhoneUnlocksKeptOut() {
		return nil, nil
	}
	rows, err := store.LiveConsoleUnlocks(ctx, s.cfg.DB, store.HashPhoneUnlock(device, keyHash), s.cfg.Now())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	var out []PhoneUnlocked
	for _, u := range rows {
		if u.ExpiresAt == nil {
			continue
		}
		if i := slices.IndexFunc(out, func(o PhoneUnlocked) bool { return o.Project == u.Project }); i >= 0 {
			if u.ExpiresAt.After(out[i].ExpiresAt) {
				out[i] = PhoneUnlocked{Unlock: u.ID, Project: u.Project, ExpiresAt: *u.ExpiresAt}
			}
			continue
		}
		out = append(out, PhoneUnlocked{Unlock: u.ID, Project: u.Project, ExpiresAt: *u.ExpiresAt})
	}
	slices.SortFunc(out, func(a, b PhoneUnlocked) int {
		if c := a.ExpiresAt.Compare(b.ExpiresAt); c != 0 {
			return c
		}
		return strings.Compare(a.Project, b.Project)
	})
	return out, nil
}
