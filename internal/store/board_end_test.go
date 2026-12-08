package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A session that ends leaves its channels, and what waited for it expires:
// nothing is handed out if it comes back, joining again starts at the newest
// message, and another member's stream is untouched. A session with no place
// on the board writes nothing at all.
func TestEndBoardSession_ExpiresWaitingAndLeavesChannels(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-a", CreatedAt: bdClock})
	require.NoError(t, err)
	for _, s := range []string{"s-b", "s-c"} {
		_, err = JoinBoardChannel(ctx, db, ch.ID, s, BoardAddedSelf, bdClock)
		require.NoError(t, err)
	}
	at := bdClock
	next := func() time.Time { at = at.Add(time.Second); return at }
	bdText(t, db, "s-a", BoardToSession, "s-b", "direct", next())
	bdText(t, db, "s-a", BoardToChannel, ch.ID, "to the channel", next())
	n, err := PendingBoardCount(ctx, db, "s-b")
	require.NoError(t, err)
	require.Equal(t, 2, n)

	expired, left, err := EndBoardSession(ctx, db, "s-b", next())
	require.NoError(t, err)
	require.Equal(t, 2, expired)
	require.Equal(t, 1, left)
	n, err = PendingBoardCount(ctx, db, "s-b")
	require.NoError(t, err)
	require.Zero(t, n, "nothing waits for an ended session")
	member, err := IsBoardMember(ctx, db, ch.ID, "s-b")
	require.NoError(t, err)
	require.False(t, member)
	n, err = PendingBoardCount(ctx, db, "s-c")
	require.NoError(t, err)
	require.Equal(t, 1, n, "another member's stream is its own")

	// It comes back (a resumed conversation), joins again: only what is
	// posted from then on reaches it.
	_, err = JoinBoardChannel(ctx, db, ch.ID, "s-b", BoardAddedSelf, next())
	require.NoError(t, err)
	bdText(t, db, "s-a", BoardToSession, "s-b", "after it came back", next())
	msgs, _, err := TakeBoardMessages(ctx, db, "s-b", 0, next())
	require.NoError(t, err)
	require.Equal(t, []string{"after it came back"}, bdBodies(msgs))

	// Ending again, with nothing waiting and no channel, writes nothing.
	_, _, err = EndBoardSession(ctx, db, "s-b", next())
	require.NoError(t, err)
	before := bdCursorRows(t, db)
	expired, left, err = EndBoardSession(ctx, db, "s-b", next())
	require.NoError(t, err)
	require.Zero(t, expired)
	require.Zero(t, left)
	expired, left, err = EndBoardSession(ctx, db, "s-nobody", next())
	require.NoError(t, err)
	require.Zero(t, expired+left)
	require.Equal(t, before, bdCursorRows(t, db), "a session with no place on the board writes no cursor")
}

// bdCursorRows lists every cursor row as session/stream=seq@updated.
func bdCursorRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT session_id, channel_id, last_seq, updated_at FROM board_cursors
		ORDER BY session_id, channel_id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var session, stream, updated string
		var seq int64
		require.NoError(t, rows.Scan(&session, &stream, &seq, &updated))
		out = append(out, fmt.Sprintf("%s/%s=%d@%s", session, stream, seq, updated))
	}
	require.NoError(t, rows.Err())
	return out
}
