package gardener

import (
	"context"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The owner's confirmation of a memory's content (store.OwnerConfirmations)
// is stamped with its core.MemoryDigest, so an apply that rewrites what the
// digest covers -- add_trigger's trigger, a rekind's kind, a reproject's or a
// relocate's project, and the undo of each -- would let it lapse, and a
// refuse trigger on the memory would only warn from then on. rewriteMemory is
// the one path those applies and undos write a memory through, and it
// settles the confirmation (settleConfirmation):
//
//   - the owner's own decision (ByOwner) carries a confirmation the memory
//     read as over to what it wrote (store.ConfirmedViaGardener): the owner
//     approved exactly this change to content they had confirmed;
//   - the owner's release of an agent's apply that write screening held for a
//     refuse trigger (WithConfirmation) confirms what it wrote, as the release
//     of a held write does, while the memory still read as the hold judged it;
//   - any other decider's apply lets a confirmation lapse, as any change
//     does, and never gives one.
//
// The applies that retire a memory (archive, merge's dropped memory,
// consolidate's sources) leave no active memory whose triggers act, and the
// provenance stamps a merge or a consolidate gives the memory it keeps are
// outside the digest, so they have nothing to settle.

// What an apply's write did to the owner's confirmation of the memory.
const (
	confirmationNone    = ""        // the memory read as no confirmed content, and gained none
	confirmationCarried = "carried" // stamped anew for the written content
	confirmationLapsed  = "lapsed"  // left to lapse
	confirmationGiven   = "given"   // stamped for the written content by the owner's release
)

type confirmKey struct{}

// releaseConfirmation is what WithConfirmation asks of an apply.
type releaseConfirmation struct{ via, base string }

// WithConfirmation returns ctx asking the owner's apply to confirm the memory
// it rewrites, stamped via, when the memory read before the apply as base: the
// core.MemoryDigest write screening judged an agent's apply against when it
// held it for a refuse trigger (screening.DetailRefuseBase). The owner's
// release of that hold is the owner's confirmation of what the apply lands,
// as the release of a held write is. A memory that reads otherwise changed
// after the hold, so the release never judged it: it gains nothing from this
// (a confirmation it read as still carries over). Any decider but the owner
// is ignored.
func WithConfirmation(ctx context.Context, via, base string) context.Context {
	return context.WithValue(ctx, confirmKey{}, releaseConfirmation{via: via, base: base})
}

// releaseConfirms is the via ctx asks an apply to confirm mem with, as mem
// read under its file's lock before the write; "" for none.
func releaseConfirms(ctx context.Context, mem core.Memory) string {
	rc, ok := ctx.Value(confirmKey{}).(releaseConfirmation)
	if !ok || rc.via == "" || rc.base == "" || ActorOf(ctx) != ByOwner || !core.MemoryDigestMatches(mem, rc.base) {
		return ""
	}
	return rc.via
}

// rewriteMemory writes mem -- an active memory as read under its file's lock
// -- as write changes it, and settles the owner's confirmation of what was
// written. Every apply and undo that rewrites a memory in place or moves it
// calls it inside the same lock as its read, so the confirmation is judged
// against the content the write replaced.
func (s *Service) rewriteMemory(ctx context.Context, mem core.Memory, now time.Time,
	write func(core.Memory) (core.Memory, error)) (core.Memory, string, error) {
	confirmed, err := s.confirmedAsRead(ctx, mem)
	if err != nil {
		return core.Memory{}, "", err
	}
	via := releaseConfirms(ctx, mem)
	w, err := write(mem)
	if err != nil {
		return core.Memory{}, "", err
	}
	return w, s.settleConfirmation(ctx, w, confirmed, via, now), nil
}

// confirmedAsRead reports whether the owner's confirmation matches mem as
// read under its file's lock.
func (s *Service) confirmedAsRead(ctx context.Context, mem core.Memory) (bool, error) {
	conf, err := store.OwnerConfirmations(ctx, s.db, []string{mem.ID})
	if err != nil {
		return false, err
	}
	digest, ok := conf[mem.ID]
	return ok && core.MemoryDigestMatches(mem, digest), nil
}

// settleConfirmation settles the owner's confirmation of a memory an apply or
// undo just wrote as w. via, when set, is the owner's release confirming it
// (releaseConfirms). Otherwise only the owner's own decision carries a
// confirmation over, and only when the memory read as confirmed before the
// write. A failed stamp is logged, and a confirmation the memory had lapses.
func (s *Service) settleConfirmation(ctx context.Context, w core.Memory, confirmed bool, via string, now time.Time) string {
	switch {
	case via != "":
		if err := store.UpsertOwnerConfirmation(ctx, s.db, w.ID, core.MemoryDigest(w), via, now); err != nil {
			s.logger.Warn("gardener: the release's owner confirmation was not recorded", "id", w.ID, "error", err)
			if confirmed {
				return confirmationLapsed
			}
			return confirmationNone
		}
		return confirmationGiven
	case !confirmed:
		return confirmationNone
	case ActorOf(ctx) != ByOwner:
		return confirmationLapsed
	}
	if err := store.UpsertOwnerConfirmation(ctx, s.db, w.ID, core.MemoryDigest(w), store.ConfirmedViaGardener, now); err != nil {
		s.logger.Warn("gardener: owner confirmation not carried over; it lapses", "id", w.ID, "error", err)
		return confirmationLapsed
	}
	return confirmationCarried
}

// noteConfirmation adds to an apply's result what its write did to the
// owner's confirmation of the memory.
func noteConfirmation(out map[string]any, confirmation string) {
	switch confirmation {
	case confirmationCarried:
		out["confirmation_carried"] = true
	case confirmationLapsed:
		out["confirmation_lapsed"] = true
	case confirmationGiven:
		out["confirmation_given"] = true
	}
}
