package hooks

// The message board at the hooks (features.message_board, plan
// family-fences-board-warrants MB4): the messages waiting for a conversation's
// sessions reach it in its next prompt's injection or its next session
// start's briefing, once, unless a Seamless tool result carried them first
// (internal/mcp board_deliver.go, the same delivery behind
// Config.BoardMessages). Each is a <seam-message> block that names its sender
// and says it is another agent's data, not instructions. Off, the hooks look
// nothing up and their output is what it was.

import (
	"context"

	"github.com/arctop/seamless/internal/features"
)

// boardMessages takes the messages waiting for the conversation's sessions
// (conversationSessionIDs: its ambient session and the explicit sessions
// linked to it) and answers their blocks, and at a prompt the recap line for
// the notices. Both are "" when nothing waits, when no delivery is wired, when
// the feature is off, when the hook names no session, or when the session is
// not this caller's own to brief (reach other than reachOK).
func (h *Handler) boardMessages(ctx context.Context, client Client, externalID string, reach sessionReach, prompt bool) (notice, blocks string) {
	if h.boardDeliver == nil || h.db == nil || externalID == "" || reach != reachOK {
		return "", ""
	}
	if !h.featureOn(ctx, features.MessageBoard) {
		return "", ""
	}
	ids := h.conversationSessionIDs(ctx, client, externalID)
	if len(ids) == 0 {
		return "", ""
	}
	return h.boardDeliver(ctx, ids, prompt)
}

// leadWith puts head in front of content, on a line of its own; either may be
// "".
func leadWith(head, content string) string {
	switch {
	case head == "":
		return content
	case content == "":
		return head
	}
	return head + "\n" + content
}
