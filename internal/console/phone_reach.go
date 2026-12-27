package console

// A paired phone's reach under locked projects, and its unlocks of them
// (plan:phone-app, step A12; the phones feature).
//
// A phone reads as a browser with no unlock does: through the base handle,
// on which every locked project is absent. It opens a locked project for
// itself with a console unlock of its own: a store.ConsoleUnlock row under
// the phone's token hash (store.HashPhoneUnlock of its device id and the hash
// of its transport key), begun by the phone and made live by a signature of
// its approver key over a challenge that names the project and this phone
// (internal/approval/phone_unlock.go). WithPhone gives each request of the
// phone the handle that leaves in exactly the projects its live rows open,
// as withReach does for a browser's cookie and key (reach.go).
//
// What holds for it:
//
//   - It is read from the phone's live rows on every request, and from
//     nothing else: no lease (an unlock is never one, so no agent's process
//     reads through it), no cookie, no browser key. A row is found by its
//     token hash alone, and no browser's hash is a phone's.
//   - It is for a request that is the phone's and nothing more: one that also
//     carries a paired computer's credential, came over the socket, speaks
//     for a restricted account, or is the session of another phone than the
//     one named is refused.
//   - It fails closed: whatever cannot be read leaves the request on the
//     base handle, with the error.
//   - On a server whose file keeps phones away from locked projects
//     (approval.Config.PhonesKeptOut) it opens nothing, whatever rows exist.
//
// Before an unlock a phone gets of a locked project what a browser without
// one gets: its name (lockedProjects), and the owner's own queues that no
// handle hides. An unlock ends at its time, when the phone locks it again
// (PhoneUnlockEnd), when the owner locks it again on the access page
// (unlockEnd), with its phone (store.RevokeDeviceEndingAccess), at an
// approver reset and with its project's lock.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/store"
)

// errNotAPhone is a reach or an unlock asked for something that is not a
// paired phone's own request: no device, a key hash that is none, or a
// request that carries another credential.
var errNotAPhone = errors.New("console: this is for a paired phone's own request")

// unlockRefusedPaused is the reason access.phone_refused records for an
// unlock asked by a phone whose signatures failed too often (the pause). A
// bad signature and a dead ticket record devices.RefusedSignature and
// devices.RefusedTicket.
const unlockRefusedPaused = "paused"

// phoneApprovals is what a phone's unlocks need of the approval service
// (*approval.Service; internal/approval/phone_unlock.go).
type phoneApprovals interface {
	PhoneUnlocksKeptOut() bool
	BeginPhoneUnlock(ctx context.Context, device, keyHash, project string) (approval.PhoneUnlockTicket, error)
	FinishPhoneUnlock(ctx context.Context, device, keyHash, project, unlock string, signature []byte) (store.ConsoleUnlock, error)
	EndPhoneUnlock(ctx context.Context, device, keyHash, project string) (int64, error)
	PhoneUnlocks(ctx context.Context, device, keyHash string) ([]approval.PhoneUnlocked, error)
}

var _ phoneApprovals = (*approval.Service)(nil)

// phoneApprovalsOf returns the approval service as a phone's unlocks use it,
// false when this console has none (nothing can be locked) or it is not one
// that knows phones.
func (s *Service) phoneApprovalsOf() (phoneApprovals, bool) {
	if s.cfg.Approvals == nil {
		return nil, false
	}
	a, ok := s.cfg.Approvals.(phoneApprovals)
	return a, ok
}

// phoneToken is the token hash p's console unlocks are stored under, or
// errNotAPhone: ctx must be a request that is p's and nothing else.
func phoneToken(ctx context.Context, p devices.Phone) (string, error) {
	if _, device := devices.CredentialOf(ctx); device {
		return "", fmt.Errorf("%w: this one came with a paired computer's credential", errNotAPhone)
	}
	if access.PeerAuthenticated(ctx) || access.AccountOf(ctx) != "" {
		return "", fmt.Errorf("%w: this one came over the socket", errNotAPhone)
	}
	// The phone the edge named on this request, when it named one, is the
	// only phone the request may be read for.
	if q, named := devices.PhoneOf(ctx); named && (q.DeviceID != p.DeviceID || q.KeyHash != p.KeyHash) {
		return "", fmt.Errorf("%w: this one is another phone's session", errNotAPhone)
	}
	token := store.HashPhoneUnlock(p.DeviceID, p.KeyHash)
	if token == "" {
		return "", errNotAPhone
	}
	return token, nil
}

// WithPhone returns ctx reading what p reads now: every read through the
// console's handle (Service.db, eventLog) and every question a read asks of
// its reach (lockedHere, lockedProjects) answers for the phone, which reads
// the locked projects its own live unlocks open and no other. The reach it
// returns holds that handle, what is open and what is locked.
//
// It fails closed: with an error the context and the reach it returns are
// the ones of a phone that opened nothing. Whatever reach ctx carried before
// is replaced, never widened. On a server where nothing is locked every
// request reads the one handle, and the reach names nothing.
func (s *Service) WithPhone(ctx context.Context, p devices.Phone) (context.Context, approval.PhoneReach, error) {
	token, err := phoneToken(ctx, p)
	if s.cfg.Views == nil {
		// Nothing is locked: one handle, nothing to open and nothing hidden.
		return ctx, approval.PhoneReach{DB: s.cfg.DB}, err
	}
	rc := &reach{db: s.cfg.DB, lockable: s.cfg.Views.Lockable()}
	shut := func(err error) (context.Context, approval.PhoneReach, error) {
		none := &reach{db: s.cfg.DB, lockable: rc.lockable}
		return context.WithValue(ctx, reachKey{}, none), approval.PhoneReach{DB: s.cfg.DB, Locked: slices.Clone(rc.lockable)}, err
	}
	if err != nil {
		return shut(err)
	}
	if a, ok := s.phoneApprovalsOf(); !ok || a.PhoneUnlocksKeptOut() {
		// This server keeps phones away from its locked projects, or has
		// nothing that verifies a phone's unlock: none is open.
		return shut(nil)
	}
	rows, err := store.LiveConsoleUnlocks(ctx, s.writeDB(), token, time.Now())
	if err != nil {
		s.logger.Warn("console: a phone's unlocks unavailable; locked projects stay locked", "device", p.DeviceID, "error", err)
		return shut(fmt.Errorf("console: read the phone's unlocks: %w", err))
	}
	for _, u := range rows {
		if u.ExpiresAt == nil || !slices.Contains(rc.lockable, u.Project) {
			continue
		}
		if !slices.Contains(rc.open, u.Project) {
			rc.open = append(rc.open, u.Project)
		}
		if rc.until.IsZero() || u.ExpiresAt.Before(rc.until) {
			rc.until = *u.ExpiresAt
		}
	}
	if len(rc.open) == 0 {
		return shut(nil)
	}
	slices.Sort(rc.open)
	db, err := s.cfg.Views.For(rc.open)
	if err != nil {
		s.logger.Warn("console: filtered handle unavailable; locked projects stay locked", "device", p.DeviceID, "error", err)
		return shut(fmt.Errorf("console: open the phone's handle: %w", err))
	}
	// The unlocks are the phone's own, as a browser's are its own: a running
	// read asks after them again by this token (unlockStillLive).
	rc.db, rc.unlocked, rc.token = db, slices.Clone(rc.open), token
	return context.WithValue(ctx, reachKey{}, rc), approval.PhoneReach{
		DB: db, Open: slices.Clone(rc.open), Locked: s.cfg.Views.Hidden(rc.open), Until: rc.until,
	}, nil
}

// phoneUnlockOf answers what every step of a phone's unlock checks first, in
// this order: the request is p's own (errNotAPhone), project is one this
// server locks (approval.ErrPhoneNotLocked, the same answer for a project
// that is not locked and for one that does not exist), and the server does
// not keep phones out (approval.ErrPhoneKeptOut). Nothing was stored or read
// of the unlocks before it answers.
func (s *Service) phoneUnlockOf(ctx context.Context, p devices.Phone, project string) (phoneApprovals, error) {
	if _, err := phoneToken(ctx, p); err != nil {
		return nil, err
	}
	a, ok := s.phoneApprovalsOf()
	if !ok || s.cfg.Views == nil || !slices.Contains(s.cfg.Views.Lockable(), project) {
		return nil, approval.ErrPhoneNotLocked
	}
	if a.PhoneUnlocksKeptOut() {
		return nil, approval.ErrPhoneKeptOut
	}
	return a, nil
}

// phonePaused answers the pause of p (approval.PhonePausedError) while its
// signatures failed too often, and records the refusal.
func (s *Service) phonePaused(ctx context.Context, p devices.Phone) error {
	err := s.phonePause.Check(p.DeviceID)
	if err != nil {
		s.notePhoneRefusal(ctx, p, unlockRefusedPaused)
	}
	return err
}

// notePhoneRefusal records access.phone_refused for p with reason, a fixed
// word, through the devices service, which coalesces them
// (devices.Service.NotePhoneRefusal). A console without one records nothing.
func (s *Service) notePhoneRefusal(ctx context.Context, p devices.Phone, reason string) {
	if n, ok := s.cfg.Devices.(interface {
		NotePhoneRefusal(ctx context.Context, device, reason string)
	}); ok {
		n.NotePhoneRefusal(ctx, p.DeviceID, reason)
	}
}

// PhoneUnlockBegin starts an unlock of the locked project for p: the phone
// begins its own unlock, and the row is bound to it before the owner signs.
// A project that is not locked is approval.ErrPhoneNotLocked and a server
// that keeps phones out approval.ErrPhoneKeptOut, each before anything is
// stored; a phone whose signatures failed too often begins none
// (approval.PhonePausedError). The ticket is what the phone signs
// (phonemsg.Unlock), within approval.ConsoleUnlockTTL.
func (s *Service) PhoneUnlockBegin(ctx context.Context, p devices.Phone, project string) (approval.PhoneUnlockTicket, error) {
	a, err := s.phoneUnlockOf(ctx, p, project)
	if err != nil {
		return approval.PhoneUnlockTicket{}, err
	}
	if err := s.phonePaused(ctx, p); err != nil {
		return approval.PhoneUnlockTicket{}, err
	}
	return a.BeginPhoneUnlock(ctx, p.DeviceID, p.KeyHash, project)
}

// PhoneUnlockFinish verifies p's signature over the unlock and opens project
// for p alone, until the time it answers. The pause is asked before the
// signature is looked at, and a signature that does not verify counts
// towards it. An unlock that is not p's own, not project's, used, ended or
// past its deadline is approval.ErrPhoneTicket.
func (s *Service) PhoneUnlockFinish(ctx context.Context, p devices.Phone, project, unlock string, signature []byte) (approval.PhoneUnlocked, error) {
	a, err := s.phoneUnlockOf(ctx, p, project)
	if err != nil {
		return approval.PhoneUnlocked{}, err
	}
	if err := s.phonePaused(ctx, p); err != nil {
		return approval.PhoneUnlocked{}, err
	}
	u, err := a.FinishPhoneUnlock(ctx, p.DeviceID, p.KeyHash, project, unlock, signature)
	switch {
	case errors.Is(err, approval.ErrPhoneSignature):
		s.phonePause.Failed(p.DeviceID)
		s.notePhoneRefusal(ctx, p, devices.RefusedSignature)
		return approval.PhoneUnlocked{}, err
	case errors.Is(err, approval.ErrPhoneTicket):
		s.notePhoneRefusal(ctx, p, devices.RefusedTicket)
		return approval.PhoneUnlocked{}, err
	case err != nil:
		return approval.PhoneUnlocked{}, err
	case u.ExpiresAt == nil:
		return approval.PhoneUnlocked{}, fmt.Errorf("console: unlock %s went live without an end", u.ID)
	}
	return approval.PhoneUnlocked{Unlock: u.ID, Project: u.Project, ExpiresAt: *u.ExpiresAt}, nil
}

// PhoneUnlockEnd locks project again for p: its own unlock of it ends now,
// and so does one it began and has not signed. It takes away only the
// phone's own access, so it asks for no signature and is held back by
// neither the pause nor a server that keeps phones out. A project p holds
// nothing open of is no error: it is locked for p either way.
func (s *Service) PhoneUnlockEnd(ctx context.Context, p devices.Phone, project string) error {
	if _, err := phoneToken(ctx, p); err != nil {
		return err
	}
	a, ok := s.phoneApprovalsOf()
	if !ok {
		return nil
	}
	_, err := a.EndPhoneUnlock(ctx, p.DeviceID, p.KeyHash, project)
	return err
}

// PhoneUnlocks lists what p has open, what ends first first: the locked
// projects WithPhone reads for it now.
func (s *Service) PhoneUnlocks(ctx context.Context, p devices.Phone) ([]approval.PhoneUnlocked, error) {
	if _, err := phoneToken(ctx, p); err != nil {
		return nil, err
	}
	a, ok := s.phoneApprovalsOf()
	if !ok || s.cfg.Views == nil {
		return nil, nil
	}
	rows, err := a.PhoneUnlocks(ctx, p.DeviceID, p.KeyHash)
	if err != nil {
		return nil, err
	}
	lockable := s.cfg.Views.Lockable()
	return slices.DeleteFunc(rows, func(u approval.PhoneUnlocked) bool { return !slices.Contains(lockable, u.Project) }), nil
}
