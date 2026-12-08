package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// blPost posts a text message under lim and returns what the store answered.
func blPost(t *testing.T, db *sql.DB, sender, account string, kind BoardRecipientKind, to string, at time.Time,
	lim BoardLimits) (BoardMessage, []string, error) {
	t.Helper()
	m := BoardMessage{CreatedAt: at, Sender: BoardSender{Session: sender, Account: account, Project: "example-ops"},
		ToKind: kind, Type: BoardText, Body: "hello"}
	if kind == BoardToSession {
		m.ToSession = to
	} else {
		m.ToChannel = to
	}
	return PostBoardMessageLimited(context.Background(), db, m, lim)
}

// blCount runs a COUNT(*) query.
func blCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(q, args...).Scan(&n))
	return n
}

// The rate counts a sender session's posts, and a principal's across its
// sessions, within the window: a post past either is refused and writes
// nothing, and one after the window has moved on goes.
func TestBoardLimits_RatePerSessionAndAccount(t *testing.T) {
	db := openTestDB(t)
	lim := BoardLimits{RatePerSession: 2, RatePerAccount: 3, Window: 10 * time.Minute}
	for i := range 2 {
		_, _, err := blPost(t, db, "s-a", "_example_agent", BoardToSession, "s-r", bdClock.Add(time.Duration(i)*time.Minute), lim)
		require.NoError(t, err)
	}
	_, _, err := blPost(t, db, "s-a", "_example_agent", BoardToSession, "s-r", bdClock.Add(3*time.Minute), lim)
	var le *BoardLimitError
	require.ErrorAs(t, err, &le)
	require.ErrorIs(t, err, ErrBoardLimit)
	require.Equal(t, BoardLimitError{Reason: BoardLimitRate, Scope: BoardRateSession, Limit: 2, Count: 2,
		Window: 10 * time.Minute}, *le)
	require.Equal(t, 2, blCount(t, db, `SELECT COUNT(*) FROM board_messages`), "a refused post writes nothing")

	// The account's third post, from another of its sessions, goes; its
	// fourth is refused for the account whatever the session.
	_, _, err = blPost(t, db, "s-b", "_example_agent", BoardToSession, "s-r", bdClock.Add(4*time.Minute), lim)
	require.NoError(t, err)
	_, _, err = blPost(t, db, "s-c", "_example_agent", BoardToSession, "s-r", bdClock.Add(5*time.Minute), lim)
	require.ErrorAs(t, err, &le)
	require.Equal(t, BoardRateAccount, le.Scope)
	require.Equal(t, 3, le.Count)
	// Another principal -- the owner's account -- counts on its own.
	_, _, err = blPost(t, db, "s-o", "", BoardToSession, "s-r", bdClock.Add(5*time.Minute), lim)
	require.NoError(t, err)

	// Past the window the first posts no longer count.
	_, _, err = blPost(t, db, "s-a", "_example_agent", BoardToSession, "s-r", bdClock.Add(11*time.Minute), lim)
	require.NoError(t, err)
	// No limits at all: PostBoardMessage takes anything well formed.
	for range 5 {
		bdText(t, db, "s-a", BoardToSession, "s-r", "x", bdClock.Add(12*time.Minute))
	}
}

// A direct post to a session with MaxPending messages waiting is refused; a
// channel post lands for the members with room and writes a drop record for a
// full one, whose waiting messages leave it out and whose next delivery is
// told once, per channel. The post stays in the channel's record.
func TestBoardLimits_PendingRefusesDirectAndDropsAFullChannelMember(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	lim := BoardLimits{MaxPending: 2}
	for range 2 {
		_, _, err := blPost(t, db, "s-a", "", BoardToSession, "s-full", bdClock, lim)
		require.NoError(t, err)
	}
	_, _, err := blPost(t, db, "s-a", "", BoardToSession, "s-full", bdClock, lim)
	var le *BoardLimitError
	require.ErrorAs(t, err, &le)
	require.Equal(t, BoardLimitError{Reason: BoardLimitPending, Limit: 2, Count: 2}, *le)

	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-a", CreatedAt: bdClock})
	require.NoError(t, err)
	for _, s := range []string{"s-full", "s-room"} {
		_, err := JoinBoardChannel(ctx, db, ch.ID, s, BoardAddedSelf, bdClock)
		require.NoError(t, err)
	}
	posted, dropped, err := blPost(t, db, "s-a", "", BoardToChannel, ch.ID, bdClock.Add(time.Minute), lim)
	require.NoError(t, err)
	require.Equal(t, []string{"s-full"}, dropped)
	require.Equal(t, 1, blCount(t, db, `SELECT COUNT(*) FROM board_drops WHERE message_id = ? AND session_id = 's-full'
		AND channel_id = ? AND told_at IS NULL`, posted.ID, ch.ID))

	full, err := PendingBoardCount(ctx, db, "s-full")
	require.NoError(t, err)
	require.Equal(t, 2, full, "the dropped post does not wait for the full member")
	room, err := PendingBoardCount(ctx, db, "s-room")
	require.NoError(t, err)
	require.Equal(t, 1, room, "a member with room is handed it")
	drops, err := BoardDropsOf(ctx, db, []string{posted.ID, "01NOSUCHMESSAGEAAAAAAAAAAA"})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{posted.ID: {"s-full"}}, drops)

	n, err := PendingBoardDropCount(ctx, db, "s-full")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	notices, err := TakeBoardDropNotices(ctx, db, "s-full", bdClock.Add(2*time.Minute))
	require.NoError(t, err)
	require.Equal(t, []BoardDropNotice{{ChannelID: ch.ID, Count: 1}}, notices)
	again, err := TakeBoardDropNotices(ctx, db, "s-full", bdClock.Add(3*time.Minute))
	require.NoError(t, err)
	require.Empty(t, again, "told once")

	history, _, err := BoardHistory(ctx, db, BoardHistoryQuery{Channel: ch.ID})
	require.NoError(t, err)
	require.Len(t, history, 1, "the post stays in the channel's record")

	// Once the full member reads its queue it has room again.
	_, _, err = TakeBoardMessages(ctx, db, "s-full", 10, bdClock.Add(4*time.Minute))
	require.NoError(t, err)
	_, dropped, err = blPost(t, db, "s-a", "", BoardToChannel, ch.ID, bdClock.Add(5*time.Minute), lim)
	require.NoError(t, err)
	require.Empty(t, dropped)
}

// The owner's inbox counts the statuses that ask for the owner past the
// owner's read mark; the mark moves forward only, never past the newest
// status there is.
func TestBoardInbox_UnreadAndMarkRead(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	status := func(needsOwner bool) BoardMessage {
		m, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: "s-a"},
			ToKind: BoardToSession, ToSession: "s-r", Type: BoardStatus, Schema: "status/1",
			Body: `{"reason":"needs_decision","schema":"status/1","state":"blocked"}`, NeedsOwner: needsOwner})
		require.NoError(t, err)
		return m
	}
	unread := func() int {
		n, err := BoardInboxUnread(ctx, db)
		require.NoError(t, err)
		return n
	}
	require.Zero(t, unread())
	first := status(true)
	status(false)
	second := status(true)
	require.Equal(t, 2, unread())

	moved, err := MarkBoardInboxRead(ctx, db, first.Seq, bdClock)
	require.NoError(t, err)
	require.True(t, moved)
	require.Equal(t, 1, unread())
	moved, err = MarkBoardInboxRead(ctx, db, first.Seq, bdClock)
	require.NoError(t, err)
	require.False(t, moved, "the same mark again moves nothing")
	moved, err = MarkBoardInboxRead(ctx, db, second.Seq+100, bdClock)
	require.NoError(t, err)
	require.True(t, moved)
	read, err := BoardInboxRead(ctx, db)
	require.NoError(t, err)
	require.Equal(t, second.Seq, read, "never past the newest status")
	moved, err = MarkBoardInboxRead(ctx, db, first.Seq, bdClock)
	require.NoError(t, err)
	require.False(t, moved, "never back")
	require.Zero(t, unread())
	require.Zero(t, blCount(t, db, `SELECT COUNT(*) FROM board_messages WHERE needs_owner = 0 AND type = 'status'`)-1)
}

// The console's list filters by sender, account, channel (or direct) and
// type, newest first, and pages back.
func TestListBoardMessages_Filters(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "ops", HomeProject: "example-ops", CreatedSession: "s-a",
		CreatedAt: bdClock})
	require.NoError(t, err)
	_, err = PostBoardMessage(ctx, db, BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: "s-a",
		Account: "_example_agent"}, ToKind: BoardToChannel, ToChannel: ch.ID, Type: BoardText, Body: "one"})
	require.NoError(t, err)
	bdText(t, db, "s-b", BoardToSession, "s-a", "two", bdClock)
	_, err = PostBoardMessage(ctx, db, BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: "s-b"},
		ToKind: BoardToSession, ToSession: "s-a", Type: BoardControl, Schema: "control/1",
		Body: `{"reason":"budget","schema":"control/1","verb":"pause"}`})
	require.NoError(t, err)
	list := func(q BoardListQuery) []string {
		msgs, _, err := ListBoardMessages(ctx, db, q)
		require.NoError(t, err)
		out := make([]string, 0, len(msgs))
		for _, m := range msgs {
			out = append(out, m.Body)
		}
		return out
	}
	pause := `{"reason":"budget","schema":"control/1","verb":"pause"}`
	require.Equal(t, []string{pause, "two", "one"}, list(BoardListQuery{}), "newest first")
	require.Equal(t, []string{pause, "two"}, list(BoardListQuery{Sender: "s-b"}))
	require.Equal(t, []string{"one"}, list(BoardListQuery{Account: "_example_agent"}))
	require.Equal(t, []string{pause, "two"}, list(BoardListQuery{Account: BoardOwnerAccountFilter}))
	require.Equal(t, []string{"one"}, list(BoardListQuery{Channel: ch.ID}))
	require.Equal(t, []string{pause, "two"}, list(BoardListQuery{Channel: BoardDirectFilter}))
	require.Equal(t, []string{pause}, list(BoardListQuery{Type: BoardControl}))
	require.Equal(t, []string{"two"}, list(BoardListQuery{Sender: "s-b", Type: BoardText}))
	msgs, more, err := ListBoardMessages(ctx, db, BoardListQuery{Limit: 1})
	require.NoError(t, err)
	require.True(t, more)
	require.Equal(t, []string{"two", "one"}, list(BoardListQuery{Before: msgs[0].Seq}))

	tallies, err := BoardChannelTallies(ctx, db)
	require.NoError(t, err)
	require.Len(t, tallies, 1)
	require.Equal(t, 1, tallies[0].Messages)
	require.Equal(t, []string{"s-a"}, tallies[0].MemberIDs)
	senders, err := BoardSenderTallies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []BoardSenderTally{{Session: "s-b", Posts: 2}, {Session: "s-a", Account: "_example_agent", Posts: 1}},
		senders)
}

// Retention 0 keeps everything, and nothing but the retention pass deletes a
// message. A set retention deletes the messages older than it that wait for
// nobody -- a message still waiting for a live recipient or a channel member,
// or a status the owner has not marked read, stays -- with their drop records.
func TestBoardRetention_PrunesOnlyOldMessagesWaitingForNobody(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	live := func(name string) string {
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: "example-ops",
			Status: core.SessionActive, CreatedAt: bdClock, UpdatedAt: bdClock}))
		return id
	}
	reader, waiter, sender := live("cc/reader"), live("cc/waiter"), live("cc/sender")
	old := bdClock.Add(-48 * time.Hour)
	read := bdText(t, db, sender, BoardToSession, reader, "read long ago", old)
	waiting := bdText(t, db, sender, BoardToSession, waiter, "still waiting", old)
	gone := bdText(t, db, sender, BoardToSession, "s-ended", "to a session that is gone", old)
	recent := bdText(t, db, sender, BoardToSession, reader, "recent", bdClock)
	ask, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: old, Sender: BoardSender{Session: sender},
		ToKind: BoardToSession, ToSession: reader, Type: BoardStatus, Schema: "status/1",
		Body: `{"reason":"needs_decision","schema":"status/1","state":"blocked"}`, NeedsOwner: true})
	require.NoError(t, err)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "ops", HomeProject: "example-ops", CreatedSession: sender,
		CreatedAt: old})
	require.NoError(t, err)
	_, err = JoinBoardChannel(ctx, db, ch.ID, waiter, BoardAddedSelf, old)
	require.NoError(t, err)
	_, err = JoinBoardChannel(ctx, db, ch.ID, reader, BoardAddedSelf, old)
	require.NoError(t, err)
	_, _, err = TakeBoardMessages(ctx, db, reader, 100, bdClock)
	require.NoError(t, err)
	// A channel post the waiter's full queue dropped, the reader read: it
	// waits for nobody.
	dropped, full, err := PostBoardMessageLimited(ctx, db, BoardMessage{CreatedAt: old, Sender: BoardSender{Session: sender},
		ToKind: BoardToChannel, ToChannel: ch.ID, Type: BoardText, Body: "dropped for the waiter"}, BoardLimits{MaxPending: 1})
	require.NoError(t, err)
	require.Equal(t, []string{waiter}, full)
	_, _, err = TakeBoardMessages(ctx, db, reader, 100, bdClock)
	require.NoError(t, err)
	// The reader read everything, the waiter nothing.

	n, err := PruneBoardMessages(ctx, db, time.Time{})
	require.NoError(t, err)
	require.Zero(t, n, "no retention keeps everything")
	_, err = db.ExecContext(ctx, `DELETE FROM board_messages WHERE id = ?`, read.ID)
	require.ErrorContains(t, err, "only the retention pass deletes one")

	n, err = PruneBoardMessages(ctx, db, bdClock.Add(-24*time.Hour))
	require.NoError(t, err)
	kept := func(id string) bool {
		_, ok, err := BoardMessageByID(ctx, db, id)
		require.NoError(t, err)
		return ok
	}
	require.False(t, kept(read.ID), "old and read")
	require.False(t, kept(gone.ID), "old, for a session that is not live")
	require.False(t, kept(dropped.ID), "old, read by one member and dropped for the other")
	require.True(t, kept(waiting.ID), "still waiting for a live recipient")
	require.True(t, kept(recent.ID), "newer than the retention")
	require.True(t, kept(ask.ID), "the owner has not marked it read")
	require.Equal(t, 3, n)
	require.Zero(t, blCount(t, db, `SELECT COUNT(*) FROM board_drops`), "the drop record goes with its message")
	require.Zero(t, blCount(t, db, `SELECT COUNT(*) FROM board_retention`), "the pass leaves no cutoff behind")

	_, err = MarkBoardInboxRead(ctx, db, ask.Seq, bdClock)
	require.NoError(t, err)
	n, err = PruneBoardMessages(ctx, db, bdClock.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.False(t, kept(ask.ID), "read by the owner, it goes")
	_, err = db.ExecContext(ctx, `DELETE FROM board_messages WHERE id = ?`, recent.ID)
	require.Error(t, err, "outside the pass every delete is still refused")
	require.False(t, errors.Is(err, sql.ErrNoRows))
}

// Migration 068 replaces the no-delete trigger and adds the drop and
// retention tables to a database from before it.
func TestMigration068_BoardLimits(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 68)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 67, v)
	require.NoError(t, migrate(db, migrationList()))
	require.Equal(t, 2, blCount(t, db, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'
		AND name IN ('board_drops','board_retention')`))
	var trigger string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'trigger'
		AND name = 'board_messages_no_delete'`).Scan(&trigger))
	require.Contains(t, trigger, "board_retention")
}
