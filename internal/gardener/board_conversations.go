package gardener

import (
	"context"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// recordBoardConversationEnds settles the board conversations (plan
// dispatcher-hub, DA-T4; store.SettleBoardConversations) and records each end
// it takes, once: board.conversation_expired for one past its end, and
// board.conversation_closed for a session's end or a request that lapsed.
// The sweep half of "whichever comes first": a tool call that judges a
// conversation, and every path that ends a session, settle too. With no
// recorder nothing is settled, so the ends stay for a path that records
// them, and an end whose event fails to record is given back for the next
// sweep. Best-effort: a failure is logged, not returned.
func (s *Service) recordBoardConversationEnds(ctx context.Context) {
	if s.db == nil || s.events == nil {
		return
	}
	ended, err := store.SettleBoardConversations(ctx, s.db, s.now().UTC())
	for _, c := range ended {
		// One whose event fails to record is given back for the next sweep
		// (store.RecordBoardConversationEnd).
		if rerr := store.RecordBoardConversationEnd(ctx, s.db, c, func(e core.Event) error {
			_, err := s.events.Record(ctx, e)
			return err
		}); rerr != nil {
			s.logger.Warn("gardener: record board conversation end", "conversation", c.ID, "error", rerr)
		}
	}
	if err != nil {
		s.logger.Warn("gardener: board conversation ends", "error", err)
	}
}
