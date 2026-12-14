package gardener

import (
	"context"

	"github.com/arctop/seamless/internal/store"
)

// recordTabExpiries records access.expired once for each tab grant (plan
// dispatcher-hub, DA-T3) whose end passed with no revocation and no judgment
// since: the sweep half of "whichever comes first" -- the transport records
// it at the first judgment after the end (store.MarkTabGrantExpired). The
// marker is set before the event, so a grant is never recorded twice; with no
// recorder there is nothing to record, and the marker stays unset for the
// transport. Best-effort: a failure is logged, not returned.
func (s *Service) recordTabExpiries(ctx context.Context) {
	if s.db == nil || s.events == nil {
		return
	}
	due, err := store.ExpireTabGrants(ctx, s.db, s.now().UTC())
	for _, g := range due {
		if _, rerr := s.events.Record(ctx, store.TabExpiredEvent(g)); rerr != nil {
			s.logger.Warn("gardener: record access.expired", "grant", g.ID, "error", rerr)
		}
	}
	if err != nil {
		s.logger.Warn("gardener: tab grant expiries", "error", err)
	}
}
