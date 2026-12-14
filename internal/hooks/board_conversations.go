package hooks

import (
	"context"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/store"
)

// recordBoardConversationEnds settles the board conversations (plan
// dispatcher-hub, DA-T4; store.SettleBoardConversations) once a session's end
// has ended its own (store.EndBoardSession), and records each end it takes,
// once. Each end is the conversation's, not this hook's: no principal of the
// request stamps it. With no recorder nothing is settled, so the ends stay
// for the upkeep's sweep.
func (h *Handler) recordBoardConversationEnds(ctx context.Context, client Client, now time.Time) {
	if h.events == nil {
		return
	}
	ended, err := store.SettleBoardConversations(ctx, h.db, now)
	if err != nil {
		h.recordHookError(ctx, "session-end-board-conversations", client, err)
	}
	quiet := access.WithView(context.WithoutCancel(ctx), access.View{})
	for _, c := range ended {
		if _, rerr := h.events.Record(quiet, store.BoardConversationEndEvent(c)); rerr != nil {
			h.recordHookError(ctx, "session-end-board-conversations", client, rerr, "conversation", c.ID)
		}
	}
}
