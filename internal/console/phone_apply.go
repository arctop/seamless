package console

// What applies a decision a paired phone signed (plan:phone-app, step A7;
// design section 6), beside needPost, which maps the same decisions to the
// console's routes.
//
// phoneApply has one function for every decision a phone signs
// (needs.PhoneRows), and a test holds its keys equal to those rows in every
// tier. Each function runs the body its console route runs: the same store
// or service call, with the store's own compare-and-set wherever one exists,
// and the same event. None is a second implementation of a decision, and
// none is reached before PhoneDecide verified the phone's signature over the
// message the server rebuilt and claimed the ticket (phone_decide.go).
//
// A decision's own event names how it was proven. Where the console records
// the event, decidedBy adds the phone's proof to it (proof "phone", the
// credential, the device) and leaves by as the route records it: by says
// whose decision it was, the owner's ("console" on every owner surface, which
// is how the task history, the plan ledger, Home's recent decisions and the
// metadata feed tell the owner from an agent's session), and a decision a
// phone signed is the owner's. Where a service records the event, the service
// is told what it takes: the proof (an access request, a conversation, a
// device's pairing, a batch of tasks) or a word for who decided (a denial, a
// warrant, a pairing denied). access.phone_decision is recorded beside every
// one of them, and names the phone, the credential, the items and the
// signature.

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"strconv"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
)

// phoneDecider is the paired phone whose signed decision a console body is
// applying, and the approver credential that signed it.
type phoneDecider struct{ device, credential string }

type phoneDeciderKey struct{}

// withPhoneDecider returns ctx carrying the phone that decides. Only
// PhoneDecide sets it, after the signature verified.
func withPhoneDecider(ctx context.Context, device, credential string) context.Context {
	return context.WithValue(ctx, phoneDeciderKey{}, phoneDecider{device: device, credential: credential})
}

// decidedBy is the payload of a decision's event as it names how the
// decision was proven: payload itself for the console's own requests; for a
// decision a paired phone signed, a copy that says proof "phone" and names
// the credential and the device. by stays what the route records.
func decidedBy(ctx context.Context, payload map[string]any) map[string]any {
	d, ok := ctx.Value(phoneDeciderKey{}).(phoneDecider)
	if !ok {
		return payload
	}
	out := maps.Clone(payload)
	if out == nil {
		out = map[string]any{}
	}
	out["proof"], out["credential"], out["device"] = approval.ProofPhone, d.credential, d.device
	return out
}

// phoneApplier applies one signed decision and answers what came of it, in
// fixed names: ids, times and counts, never content.
type phoneApplier func(s *Service, ctx context.Context, d *phoneDecision) (map[string]string, error)

// phoneApply is the map from a decision a phone signs to what applies it:
// "<kind> <decision>", as needs.PhoneRows names them.
var phoneApply = map[string]phoneApplier{
	needs.Access + " " + needs.Approve:       (*Service).phoneAccessApprove,
	needs.Access + " " + needs.Deny:          (*Service).phoneAccessDeny,
	needs.Held + " " + needs.Release:         (*Service).phoneHeldRelease,
	needs.Held + " " + needs.Discard:         (*Service).phoneHeldDiscard,
	needs.Locks + " " + needs.Approve:        (*Service).phoneLockApprove,
	needs.Locks + " " + needs.Discard:        (*Service).phoneLockDiscard,
	needs.Gates + " " + needs.Clear:          (*Service).phoneGateClear,
	needs.Proposed + " " + needs.Approve:     (*Service).phoneTasksApprove,
	needs.Warrants + " " + needs.Decline:     (*Service).phoneWarrantDecline,
	needs.Plans + " " + needs.Approve:        (*Service).phonePlanApprove,
	needs.Lapsed + " " + needs.Release:       (*Service).phoneClaimRelease,
	needs.Unclaimed + " " + needs.Release:    (*Service).phoneClaimRelease,
	needs.Conversation + " " + needs.Open:    (*Service).phoneConversationOpen,
	needs.Conversation + " " + needs.Deny:    (*Service).phoneConversationDeny,
	needs.Device + " " + needs.Approve:       (*Service).phoneDeviceApprove,
	needs.Device + " " + needs.Deny:          (*Service).phoneDeviceDeny,
	needs.Mishaps + " " + needs.MarkReviewed: (*Service).phoneMishapsReviewed,
	needs.Proposals + " " + needs.Apply:      (*Service).phoneProposalsApply,
	needs.Proposals + " " + needs.Dismiss:    (*Service).phoneProposalsDismiss,
}

// phoneCannot is a decision the server will not carry out as things stand.
func phoneCannot(reason string) error { return &approval.PhoneCannotError{Reason: reason} }

// phoneApplyError puts what a store or a service refused into the answers a
// phone knows. Something that moved between the checks and the write is the
// store's own refusal, from inside its transaction: what changed under the
// decision is a *approval.PhoneChangedError, what stopped waiting
// approval.ErrPhoneGone, and nothing was written either way. Anything else
// is returned as it came.
func phoneApplyError(err error, ids []string) error {
	var cannot *approval.PhoneCannotError
	var changed *approval.PhoneChangedError
	switch {
	case err == nil, errors.As(err, &cannot), errors.As(err, &changed),
		errors.Is(err, approval.ErrPhoneGone), errors.Is(err, approval.ErrPhoneRow), errors.Is(err, approval.ErrPhoneParams),
		errors.Is(err, approval.ErrPhoneSignature), errors.Is(err, approval.ErrPhoneTicket), errors.Is(err, approval.ErrPhoneKeptOut):
		return err
	case errors.Is(err, approval.ErrFactsChanged), errors.Is(err, store.ErrTaskGateChanged), errors.Is(err, store.ErrTaskApproval),
		errors.Is(err, store.ErrBoardConversationChanged), errors.Is(err, store.ErrRepoLockChanged):
		return &approval.PhoneChangedError{Items: ids}
	case errors.Is(err, store.ErrApprovalNotPending), errors.Is(err, store.ErrApprovalExpired), errors.Is(err, store.ErrApprovalNotFound),
		errors.Is(err, store.ErrHoldNotPending), errors.Is(err, store.ErrRepoLockNotRequested), errors.Is(err, store.ErrRepoLockNotFound),
		errors.Is(err, store.ErrTaskClaimConflict), errors.Is(err, store.ErrTaskClaimLive), errors.Is(err, store.ErrTaskNotFound),
		errors.Is(err, store.ErrTaskGate),
		errors.Is(err, store.ErrBoardConversationNotPending), errors.Is(err, store.ErrBoardConversationNotFound),
		errors.Is(err, approval.ErrDeviceNotWaiting), errors.Is(err, store.ErrDeviceNotFound), errors.Is(err, store.ErrDeviceEnded),
		errors.Is(err, warrants.ErrNotFound), errors.Is(err, warrants.ErrInvalid):
		return approval.ErrPhoneGone
	case errors.Is(err, approval.ErrDuration), errors.Is(err, approval.ErrAccess), errors.Is(err, approval.ErrConverseRelease),
		errors.Is(err, store.ErrBoardConversationInvalid):
		return approval.ErrPhoneParams
	case errors.Is(err, approval.ErrSealed), errors.Is(err, approval.ErrNotConfidential), errors.Is(err, approval.ErrBroadAnchor),
		errors.Is(err, approval.ErrNotAMove):
		return phoneCannot(approval.PhoneCannotNever)
	case errors.Is(err, screening.ErrStale):
		return phoneCannot(approval.PhoneCannotStale)
	}
	return err
}

// phoneStamp is a time in a decision's result.
func phoneStamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// phoneAccessApprove approves an access request: accessApprove's body, with
// the phone's proof where the page sends a passkey's. The request's kind
// picks the approve core's entry, as the route does: a lock's lease, a read
// grant, a move. Each verifies the proof again over the facts as they stand
// and writes through the request's own challenge, single use.
func (s *Service) phoneAccessApprove(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	dec := approval.Decision{ID: d.request.ID, Duration: d.param(needs.ParamDuration), Digest: d.facts.Digest,
		Proof: approval.Proof{Kind: approval.ProofPhone, Phone: d.proof}, Access: d.param(needs.ParamAccess)}
	if s.cfg.Approvals == nil && s.cfg.Grants == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	switch d.request.Kind {
	case store.AccessKindGrant:
		if !s.grantsOn(ctx) {
			return nil, phoneCannot(approval.PhoneCannotOff)
		}
		g, err := s.cfg.Grants.Approve(ctx, dec)
		if err != nil {
			return nil, err
		}
		return map[string]string{"grant": g.ID, "access": g.Access, "expires_at": phoneStamp(g.ExpiresAt)}, nil
	case store.AccessKindMove:
		if !s.grantsOn(ctx) {
			return nil, phoneCannot(approval.PhoneCannotOff)
		}
		done, err := s.cfg.Grants.ApproveMove(ctx, dec)
		if err != nil {
			return nil, err
		}
		out := map[string]string{"session": done.Child.ID}
		if done.Lease != nil {
			out["lease"], out["expires_at"] = done.Lease.ID, phoneStamp(done.Lease.ExpiresAt)
		}
		return out, nil
	case store.AccessKindRequest, store.AccessKindRefresh:
		if s.cfg.Approvals == nil {
			return nil, phoneCannot(approval.PhoneCannotOff)
		}
		lease, err := s.cfg.Approvals.Approve(ctx, dec)
		if err != nil {
			return nil, err
		}
		return map[string]string{"lease": lease.ID, "expires_at": phoneStamp(lease.ExpiresAt)}, nil
	}
	// A request of a kind this code has no entry for is nobody's to approve
	// here: it is never taken for a lock's.
	return nil, approval.ErrPhoneRow
}

// phoneAccessKind reports whether kind is an access request a phone decides:
// one of the four the approve core has an entry for (a lock's first request
// and its refresh, a read grant, a move). The model lists a request of any
// other kind as a lock's; a phone refuses it.
func phoneAccessKind(kind string) bool {
	switch kind {
	case store.AccessKindRequest, store.AccessKindRefresh, store.AccessKindGrant, store.AccessKindMove:
		return true
	}
	return false
}

// phoneDevice reads the device id for a decision on its pairing, and refuses
// one that is no relay and no key device by itself, whatever the table or the
// item said: the pairing of a phone enrolls an approver key, which no phone
// decides.
func phoneDevice(ctx context.Context, db *sql.DB, id string) (store.Device, error) {
	dev, err := store.DeviceByID(ctx, db, id)
	if err != nil {
		return store.Device{}, approval.ErrPhoneGone
	}
	if dev.Kind != store.DeviceRelayKind && dev.Kind != store.DeviceKeyKind {
		return store.Device{}, approval.ErrPhoneRow
	}
	return dev, nil
}

// phoneAccessDeny denies an access request: accessDeny's body. The denial
// names the phone's proof as who decided.
func (s *Service) phoneAccessDeny(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	if !phoneAccessKind(d.request.Kind) {
		return nil, approval.ErrPhoneRow
	}
	if err := s.core().Deny(ctx, d.request.ID, approval.ProofPhone); err != nil {
		return nil, err
	}
	return map[string]string{"denied": d.request.ID}, nil
}

// phoneHeldRelease releases a held write: heldRelease's body.
func (s *Service) phoneHeldRelease(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	if s.cfg.Screening == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	rel, err := s.cfg.Screening.Release(ctx, d.thing())
	if err != nil {
		return nil, err
	}
	return map[string]string{"status": store.HeldStatusReleased, "item": rel.ItemID}, nil
}

// phoneHeldDiscard discards a held write: heldDiscard's body.
func (s *Service) phoneHeldDiscard(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	if s.cfg.Screening == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	if _, err := s.cfg.Screening.Discard(ctx, d.thing()); err != nil {
		return nil, err
	}
	return map[string]string{"status": store.HeldStatusDiscarded}, nil
}

// phoneLockApprove approves a lock's declaration: lockApprove's body.
func (s *Service) phoneLockApprove(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	sum := d.items[0].Value("sum")
	got, err := store.ApproveRepoLockAs(ctx, s.writeDB(), d.thing(), time.Now().UTC(), func(l core.RepoLock) bool {
		return sum != "" && needs.LockSum(l) == sum
	})
	if err != nil {
		return nil, err
	}
	s.lkRecord(ctx, got, core.RepoLockActionApproved, "")
	return map[string]string{"lock": got.ID, "state": string(got.State)}, nil
}

// phoneLockDiscard discards a lock's declaration: lockDiscard's body.
func (s *Service) phoneLockDiscard(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	got, err := store.DiscardRepoLock(ctx, s.writeDB(), d.thing())
	if err != nil {
		return nil, err
	}
	s.lkRecord(ctx, got, core.RepoLockActionDiscarded, "")
	return map[string]string{"lock": got.ID, "state": "discarded"}, nil
}

// phoneGateClear marks a gate as handled: taskGateClear's body, with the
// mark the item carries, which the store compares with the gate it would
// clear inside its transaction. A gate-kind task a live claim holds is
// refused as on the console: the claim is released first.
func (s *Service) phoneGateClear(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	t, err := store.TaskByID(ctx, s.db(ctx), d.thing())
	if err != nil {
		return nil, err
	}
	if t.IsGate() && t.ClaimLive(time.Now().UTC()) {
		return nil, phoneCannot(approval.PhoneCannotHeld)
	}
	mark, _ := d.bind[needs.BindMark].(string)
	res, err := s.clearGate(ctx, t.ID, d.param(needs.ParamNote), mark)
	if err != nil {
		return nil, err
	}
	return map[string]string{"task": res.Task.ID, "status": string(res.Task.Status)}, nil
}

// phoneHashVerifier is what takes a phone's proof of a hash-bound approval:
// the approval service, or the read grants on a server without peer_auth.
type phoneHashVerifier interface {
	VerifyPhoneHash(ctx context.Context, purpose approval.HashPurpose, hash string, things []string, proof *approval.PhoneProof) (store.ApproverCredential, error)
}

var (
	_ phoneHashVerifier = (*approval.Service)(nil)
	_ phoneHashVerifier = (*approval.Grants)(nil)
)

// phoneTasksApprove approves a batch of proposed tasks: taskApproveFinish's
// body. The phone's proof stands where the passkey's assertion over the
// batch's hash does (approval.Service.VerifyPhoneHash), and the store judges every
// task's content hash again inside the approval.
func (s *Service) phoneTasksApprove(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	verifier, ok := s.core().(phoneHashVerifier)
	if !ok {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	cred, err := verifier.VerifyPhoneHash(ctx, approval.HashTaskApprovals, d.batch.BatchHash, d.batch.IDs, d.proof)
	if err != nil {
		return nil, err
	}
	approved, batch, err := s.approveTasks(ctx, d.batch, approval.ProofPhone, cred.ID)
	if err != nil {
		return nil, err
	}
	return map[string]string{"approved": strconv.Itoa(len(approved)), "batch": batch, "batch_hash": d.batch.BatchHash}, nil
}

// phoneWarrantDecline declines a warrant: warrantDecline's body. Who acted is
// the phone's credential, as a passkey's is for a signature.
func (s *Service) phoneWarrantDecline(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	if s.cfg.Warrants == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	got, err := s.cfg.Warrants.Decline(ctx, d.thing(), d.credential)
	if err != nil {
		return nil, err
	}
	return map[string]string{"warrant": got.ID, "state": got.State}, nil
}

// phonePlanApprove approves a captured plan: planApprove's body, for the
// capture the item stands for, in its project.
func (s *Service) phonePlanApprove(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	it := d.items[0]
	slug := it.Value("plan")
	if s.cfg.Files == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	planNote, _, ok, err := plans.CompositionIn(ctx, s.db(ctx), it.Project, slug)
	if err != nil {
		return nil, err
	}
	if !ok || planNote.ID != it.Thing {
		return nil, approval.ErrPhoneGone
	}
	approved, task, created, err := s.approvePlanNote(ctx, planNote, slug, it.Value("sum"))
	if errors.Is(err, errPlanMoved) {
		return nil, &approval.PhoneChangedError{Items: d.ids()}
	}
	if err != nil {
		return nil, err
	}
	if !approved {
		// Approved between the checks and the write: nothing was decided here.
		return nil, approval.ErrPhoneGone
	}
	out := map[string]string{"plan": slug, "status": plans.StatusApproved}
	if created {
		out["task"] = task.ID
	}
	return out, nil
}

// phoneClaimRelease releases a lapsed or claimless task: taskRelease's body.
// What Home shows there is never a live claim, so one that is live again by
// the write stays with its holder.
func (s *Service) phoneClaimRelease(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	released, err := s.releaseClaim(ctx, d.thing(), true)
	if err != nil {
		return nil, err
	}
	return map[string]string{"task": released.ID, "status": string(released.Status)}, nil
}

// phoneConversationOpen opens a board conversation: boardConversationOpenFinish's
// body, with the phone's proof where the passkey's assertion over the open
// hash is. The store judges the hash against the row and the choices inside
// its transaction.
func (s *Service) phoneConversationOpen(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	conv, ok := s.conversations()
	if !ok {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	opened, err := conv.ApproveConversation(ctx, approval.ConversationDecision{ID: d.thing(),
		Counterpart: d.param(needs.ParamCounterpart), Duration: d.param(needs.ParamDuration),
		Release: d.param(needs.ParamRelease) == approval.PhoneFlag(true), Hash: d.openHash,
		Proof: approval.ProofPhone, Phone: d.proof})
	if err != nil {
		return nil, err
	}
	return map[string]string{"conversation": opened.ID, "expires_at": phoneStamp(opened.ExpiresAt)}, nil
}

// phoneConversationDeny denies a conversation request: boardConversationDeny's
// body. The denial names the phone as who decided.
func (s *Service) phoneConversationDeny(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	conv, ok := s.conversations()
	if !ok {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	denied, err := conv.DenyConversation(ctx, d.thing(), approval.ProofPhone)
	if err != nil {
		return nil, err
	}
	return map[string]string{"conversation": denied.ID, "status": "denied"}, nil
}

// phoneDeviceApprover is what approves a device's pairing on a phone's proof
// (*approval.DeviceApprovals).
type phoneDeviceApprover interface {
	ApproveWithPhone(ctx context.Context, id string, inPlace bool, proof *approval.PhoneProof) (store.Device, error)
}

var _ phoneDeviceApprover = (*approval.DeviceApprovals)(nil)

// phoneDeviceApprove approves the pairing of a relay or a key device, or a
// relay in place: devicesApproveFinish's body, with the phone's proof where
// the passkey's assertion is. Whether it is the approval in place is what the
// pairing service says of the device (InPlace), and what the phone signed.
func (s *Service) phoneDeviceApprove(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	if s.cfg.Devices == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	approver, ok := s.cfg.Devices.Approvals().(phoneDeviceApprover)
	if !ok {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	dev, err := approver.ApproveWithPhone(ctx, d.device.ID, d.inPlace, d.proof)
	if err != nil {
		return nil, err
	}
	return map[string]string{"device": dev.ID, "status": dev.Status}, nil
}

// phoneDeniable reads the device id for a denial from a phone: a relay or a
// key device whose pairing is pending now. A phone denies a pairing; it ends
// no device that is paired. So a relay its code alone paired, which waits for
// approval where it stands, is not a phone's to deny: it is active, and
// ending it is a revocation, which stays the console's (ErrPhoneRow). Any
// other device no longer waits.
func (s *Service) phoneDeniable(ctx context.Context, db *sql.DB, id string) (store.Device, error) {
	dev, err := phoneDevice(ctx, db, id)
	if err != nil {
		return store.Device{}, err
	}
	switch dev.StatusAt(time.Now().UTC()) {
	case store.DevicePending:
		return dev, nil
	case store.DeviceActive:
		if s.cfg.Devices != nil && s.cfg.Devices.InPlace(dev) {
			return store.Device{}, approval.ErrPhoneRow
		}
	}
	return store.Device{}, approval.ErrPhoneGone
}

// phoneDeviceDeny denies a pending pairing: devicesRevoke's body, for a
// device that is pending. The denial says it came from a phone. The device is
// read again here, from the store itself, and the write names the status it
// ends: a pairing approved in between stays paired.
func (s *Service) phoneDeviceDeny(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	if s.cfg.Devices == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	pending, err := s.phoneDeniable(ctx, s.writeDB(), d.thing())
	if err != nil {
		return nil, err
	}
	dev, err := s.cfg.Devices.DenyPending(ctx, pending.ID, store.DeviceByPhone)
	if err != nil {
		return nil, err
	}
	return map[string]string{"device": dev.ID, "status": dev.Status}, nil
}

// phoneMishapsReviewed marks the mishap reports reviewed through the one the
// phone showed: mishapsReviewed's body. The stamp never moves back.
func (s *Service) phoneMishapsReviewed(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	through, err := core.ParseTime(d.param(needs.ParamThrough))
	if err != nil {
		return nil, approval.ErrPhoneParams
	}
	stamp, covered, after, moved, err := s.markMishapsReviewed(ctx, through)
	if err != nil {
		return nil, err
	}
	if !moved {
		// Marked through this report or a later one between the checks and
		// the write: nothing was decided here.
		return nil, approval.ErrPhoneGone
	}
	return map[string]string{"reviewed_at": approval.PhoneTime(stamp), "reviewed": strconv.Itoa(covered), "new": strconv.Itoa(after)}, nil
}

// phoneProposalsApply applies the review's entries the phone named:
// gardenerApply's body for each, as the owner.
func (s *Service) phoneProposalsApply(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	return s.phoneProposals(ctx, d, "applied", func(ctx context.Context, id string) error {
		_, err := s.cfg.Gardener.Apply(ctx, id)
		return err
	})
}

// phoneProposalsDismiss dismisses the review's entries the phone named:
// gardenerDismiss's body for each, as the owner.
func (s *Service) phoneProposalsDismiss(ctx context.Context, d *phoneDecision) (map[string]string, error) {
	return s.phoneProposals(ctx, d, "dismissed", func(ctx context.Context, id string) error {
		return s.cfg.Gardener.Dismiss(ctx, id)
	})
}

// phoneProposals decides each entry in turn, as the console's routes decide
// one: an entry that cannot be carried out stays pending, as it does there,
// and is counted. A decision that carried out none is refused.
func (s *Service) phoneProposals(ctx context.Context, d *phoneDecision, word string, decide func(context.Context, string) error) (map[string]string, error) {
	if s.cfg.Gardener == nil {
		return nil, phoneCannot(approval.PhoneCannotOff)
	}
	ctx = gardener.WithActor(ctx, gardener.ByOwner)
	ids, _ := d.ask.Params[needs.ParamEntries].([]string)
	done, failed := 0, 0
	for _, id := range ids {
		if err := decide(ctx, id); err != nil {
			s.logger.Warn("console: a phone's decision on a proposal", "id", id, "error", err)
			failed++
			continue
		}
		done++
	}
	if done == 0 {
		return nil, phoneCannot(approval.PhoneCannotFailed)
	}
	return map[string]string{word: strconv.Itoa(done), "failed": strconv.Itoa(failed)}, nil
}
