package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// bdClock is the board tests' fixed start.
var bdClock = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// bdText posts a text message from sender to a session (to) or, with the
// channel: prefix stripped by the caller, to a channel.
func bdText(t *testing.T, db *sql.DB, sender string, kind BoardRecipientKind, to, body string, at time.Time) BoardMessage {
	t.Helper()
	m := BoardMessage{CreatedAt: at, Sender: BoardSender{Session: sender, Project: "example-ops"}, ToKind: kind,
		Type: BoardText, Body: body}
	if kind == BoardToSession {
		m.ToSession = to
	} else {
		m.ToChannel = to
	}
	got, err := PostBoardMessage(context.Background(), db, m)
	require.NoError(t, err)
	return got
}

// bdBodies lists the messages' bodies, in order.
func bdBodies(msgs []BoardMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Body)
	}
	return out
}

// Nothing edits or deletes a message once it is written: an UPDATE, a DELETE,
// and an INSERT that would replace or skip over the row by its id or seq are
// all refused by the table itself, whoever runs them, and the row is as it was.
func TestBoard_AppendOnlyTriggerRefusesUpdate(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	m := bdText(t, db, "s-sender", BoardToSession, "s-recipient", "the build is green", bdClock)
	require.NotZero(t, m.Seq)
	require.NotEmpty(t, m.ID)

	for _, q := range []struct {
		name string
		sql  string
		args []any
	}{
		{"update the body", `UPDATE board_messages SET body = 'the build is red' WHERE id = ?`, []any{m.ID}},
		{"update the sender", `UPDATE board_messages SET sender_session = 's-forger' WHERE id = ?`, []any{m.ID}},
		{"delete", `DELETE FROM board_messages WHERE id = ?`, []any{m.ID}},
		{"delete everything", `DELETE FROM board_messages`, nil},
		{"replace by id", `INSERT OR REPLACE INTO board_messages (id, created_at, sender_session, to_kind, to_session, type, body, size)
			VALUES (?, 'x', 's-forger', 'session', 's-recipient', 'text', 'forged', 6)`, []any{m.ID}},
		{"replace by seq", `INSERT OR REPLACE INTO board_messages (seq, id, created_at, sender_session, to_kind, to_session, type, body, size)
			VALUES (?, '01FORGEDAAAAAAAAAAAAAAAAAA', 'x', 's-forger', 'session', 's-recipient', 'text', 'forged', 6)`, []any{m.Seq}},
		{"upsert", `INSERT INTO board_messages (id, created_at, sender_session, to_kind, to_session, type, body, size)
			VALUES (?, 'x', 's-forger', 'session', 's-recipient', 'text', 'forged', 6)
			ON CONFLICT (id) DO UPDATE SET body = excluded.body`, []any{m.ID}},
	} {
		t.Run(q.name, func(t *testing.T) {
			_, err := db.ExecContext(ctx, q.sql, q.args...)
			require.Error(t, err)
			require.Contains(t, err.Error(), "append-only")
		})
	}
	got, ok, err := BoardMessageByID(ctx, db, m.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, m, got, "the message is exactly as it was posted")
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_messages`).Scan(&n))
	require.Equal(t, 1, n)

	// A correction is a new message that names the old one.
	fix, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: bdClock.Add(time.Minute),
		Sender: BoardSender{Session: "s-sender"}, ToKind: BoardToSession, ToSession: "s-recipient", Type: BoardText,
		Body: "correction: the build is red", ReplyTo: m.ID})
	require.NoError(t, err)
	require.Greater(t, fix.Seq, m.Seq)
	require.Equal(t, m.ID, fix.ReplyTo)
}

// A malformed message is refused whole, before anything is written.
func TestBoard_PostRefusesMalformedMessages(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ok := BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: "s-a"}, ToKind: BoardToSession, ToSession: "s-b",
		Type: BoardText, Body: "hello"}
	tooMany := make([]string, BoardMaxRefs+1)
	for i := range tooMany {
		tooMany[i] = "01REF"
	}
	big := make([]byte, BoardBodyCeiling+1)
	for i := range big {
		big[i] = 'a'
	}
	for _, c := range []struct {
		name string
		edit func(*BoardMessage)
	}{
		{"no sender", func(m *BoardMessage) { m.Sender.Session = "" }},
		{"no time", func(m *BoardMessage) { m.CreatedAt = time.Time{} }},
		{"no body", func(m *BoardMessage) { m.Body = "" }},
		{"past the ceiling", func(m *BoardMessage) { m.Body = string(big) }},
		{"too many refs", func(m *BoardMessage) { m.Refs = tooMany }},
		{"an empty ref", func(m *BoardMessage) { m.Refs = []string{""} }},
		{"no recipient", func(m *BoardMessage) { m.ToSession = "" }},
		{"both recipients", func(m *BoardMessage) { m.ToChannel = "01CHANNEL" }},
		{"unknown recipient kind", func(m *BoardMessage) { m.ToKind = "owner" }},
		{"unknown type", func(m *BoardMessage) { m.Type = "poem" }},
		{"text with a schema", func(m *BoardMessage) { m.Schema = "control/1" }},
		{"typed without a schema", func(m *BoardMessage) { m.Type = BoardControl }},
		{"needs_owner on text", func(m *BoardMessage) { m.NeedsOwner = true }},
		{"board_direct to a channel", func(m *BoardMessage) {
			m.ToKind, m.ToSession, m.ToChannel, m.Direct = BoardToChannel, "", "01CHANNEL", true
		}},
		{"board_direct into a conversation", func(m *BoardMessage) { m.Conversation, m.Direct = "01CONVERSATION", true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := ok
			c.edit(&m)
			_, err := PostBoardMessage(ctx, db, m)
			require.ErrorIs(t, err, ErrBoardInvalid)
		})
	}
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_messages`).Scan(&n))
	require.Zero(t, n)
	plain, err := PostBoardMessage(ctx, db, ok)
	require.NoError(t, err, "the well-formed message posts")
	direct := ok
	direct.Direct = true
	direct, err = PostBoardMessage(ctx, db, direct)
	require.NoError(t, err, "a board_direct message to one session posts")
	for id, want := range map[string]bool{plain.ID: false, direct.ID: true} {
		m, found, err := BoardMessageByID(ctx, db, id)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, want, m.Direct, "the mark reads back as it was written")
	}
}

// A channel's name is unique within its home only, and a name the channel
// grammar refuses opens nothing.
func TestBoard_ChannelNamesAreUniquePerHome(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-a", CreatedAt: bdClock})
	require.NoError(t, err)
	require.NotEmpty(t, ch.ID)
	require.Equal(t, 1, ch.Members, "the opener is its first member")

	_, err = OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-b", CreatedAt: bdClock})
	require.ErrorIs(t, err, ErrBoardChannelTaken)
	other, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-docs",
		CreatedSession: "s-c", CreatedAt: bdClock})
	require.NoError(t, err, "another home may use the name")

	named, err := BoardChannelsNamed(ctx, db, "mission-42")
	require.NoError(t, err)
	require.Len(t, named, 2)
	require.Equal(t, other.ID, named[0].ID, "ordered by home")

	for _, bad := range []string{"", "Mission", "-x", "a b", "01ABCDEFGHJKMNPQRSTVWXYZ00", string(make([]byte, 65))} {
		_, err := OpenBoardChannel(ctx, db, BoardChannel{Name: bad, HomeProject: "example-ops", CreatedSession: "s-a",
			CreatedAt: bdClock})
		require.ErrorIs(t, err, ErrBoardInvalid, "%q", bad)
	}
	_, err = OpenBoardChannel(ctx, db, BoardChannel{Name: "no-home", CreatedSession: "s-a", CreatedAt: bdClock})
	require.ErrorIs(t, err, ErrBoardInvalid, "a channel needs a home")
}

// Membership: a join reports whether it changed anything, a leave ends it,
// and a session that joins again gets its row back. Only a member posts, only
// while the channel takes posts.
func TestBoard_ChannelMembership(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-a", CreatedAt: bdClock})
	require.NoError(t, err)

	post := func(sender string) error {
		_, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: sender},
			ToKind: BoardToChannel, ToChannel: ch.ID, Type: BoardText, Body: "hello"})
		return err
	}
	require.ErrorIs(t, post("s-b"), ErrBoardNotMember, "a non-member does not post")

	joined, err := JoinBoardChannel(ctx, db, ch.ID, "s-b", BoardAddedSelf, bdClock)
	require.NoError(t, err)
	require.True(t, joined)
	joined, err = JoinBoardChannel(ctx, db, ch.ID, "s-b", BoardAddedSelf, bdClock.Add(time.Minute))
	require.NoError(t, err)
	require.False(t, joined, "already a member: nothing changes")
	require.NoError(t, post("s-b"))

	members, err := BoardChannelMembers(ctx, db, ch.ID)
	require.NoError(t, err)
	require.Len(t, members, 2)
	require.Equal(t, "s-a", members[0].SessionID)
	require.Equal(t, BoardAddedSelf, members[1].AddedBy)
	require.True(t, members[1].JoinedAt.Equal(bdClock), "a second join does not move joined_at")
	mine, err := BoardMemberChannels(ctx, db, "s-b")
	require.NoError(t, err)
	require.Len(t, mine, 1)
	require.Equal(t, 2, mine[0].Members)

	require.NoError(t, LeaveBoardChannel(ctx, db, ch.ID, "s-b", bdClock.Add(2*time.Minute)))
	require.ErrorIs(t, LeaveBoardChannel(ctx, db, ch.ID, "s-b", bdClock), ErrBoardNotMember)
	require.ErrorIs(t, post("s-b"), ErrBoardNotMember, "a session that left does not post")
	member, err := IsBoardMember(ctx, db, ch.ID, "s-b")
	require.NoError(t, err)
	require.False(t, member)

	joined, err = JoinBoardChannel(ctx, db, ch.ID, "s-b", BoardAddedOwner, bdClock.Add(3*time.Minute))
	require.NoError(t, err)
	require.True(t, joined, "joining again restores the membership")
	members, err = BoardChannelMembers(ctx, db, ch.ID)
	require.NoError(t, err)
	require.Len(t, members, 2)
	require.Equal(t, BoardAddedOwner, members[1].AddedBy)

	_, err = JoinBoardChannel(ctx, db, "01NOSUCHCHANNELAAAAAAAAAAA", "s-b", BoardAddedSelf, bdClock)
	require.ErrorIs(t, err, ErrBoardChannelNotFound)
	_, err = PostBoardMessage(ctx, db, BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: "s-a"},
		ToKind: BoardToChannel, ToChannel: "01NOSUCHCHANNELAAAAAAAAAAA", Type: BoardText, Body: "x"})
	require.ErrorIs(t, err, ErrBoardChannelNotFound)

	// A closed channel takes no post and no member (closing is the owner's,
	// from the console; here it is the row).
	_, err = db.ExecContext(ctx, `UPDATE board_channels SET closed_at = ? WHERE id = ?`, core.FormatTime(bdClock), ch.ID)
	require.NoError(t, err)
	require.ErrorIs(t, post("s-a"), ErrBoardChannelClosed)
	_, err = JoinBoardChannel(ctx, db, ch.ID, "s-c", BoardAddedSelf, bdClock)
	require.ErrorIs(t, err, ErrBoardChannelClosed)
	open, err := ListBoardChannels(ctx, db)
	require.NoError(t, err)
	require.Empty(t, open, "a closed channel leaves the list")
}

// Cursors: a session's messages wait until it takes them, once; a take moves
// each stream's cursor past what it took and never back; its own channel posts
// and what a channel held before it joined never wait for it, while history
// still shows them.
func TestBoard_CursorsTakeOnceAndMoveForward(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-a", CreatedAt: bdClock})
	require.NoError(t, err)
	at := bdClock
	next := func() time.Time { at = at.Add(time.Second); return at }

	bdText(t, db, "s-a", BoardToChannel, ch.ID, "before b joined", next())
	_, err = JoinBoardChannel(ctx, db, ch.ID, "s-b", BoardAddedSelf, next())
	require.NoError(t, err)
	bdText(t, db, "s-a", BoardToSession, "s-b", "direct one", next())
	bdText(t, db, "s-a", BoardToChannel, ch.ID, "channel one", next())
	bdText(t, db, "s-b", BoardToChannel, ch.ID, "b's own post", next())
	bdText(t, db, "s-a", BoardToSession, "s-b", "direct two", next())
	bdText(t, db, "s-a", BoardToSession, "s-c", "for someone else", next())

	n, err := PendingBoardCount(ctx, db, "s-b")
	require.NoError(t, err)
	require.Equal(t, 3, n, "two direct, one channel; not b's own post, not what came before it joined")
	peek, total, err := PendingBoardMessages(ctx, db, "s-b", 10)
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, []string{"direct one", "channel one", "direct two"}, bdBodies(peek), "in the order they were posted")
	n, err = PendingBoardCount(ctx, db, "s-b")
	require.NoError(t, err)
	require.Equal(t, 3, n, "peeking takes nothing")

	got, left, err := TakeBoardMessages(ctx, db, "s-b", 2, next())
	require.NoError(t, err)
	require.Equal(t, []string{"direct one", "channel one"}, bdBodies(got))
	require.Equal(t, 1, left)
	inbox, err := BoardCursor(ctx, db, "s-b", "")
	require.NoError(t, err)
	require.Equal(t, got[0].Seq, inbox)
	chanCur, err := BoardCursor(ctx, db, "s-b", ch.ID)
	require.NoError(t, err)
	require.Equal(t, got[1].Seq, chanCur)

	got, left, err = TakeBoardMessages(ctx, db, "s-b", 10, next())
	require.NoError(t, err)
	require.Equal(t, []string{"direct two"}, bdBodies(got))
	require.Zero(t, left)
	got, left, err = TakeBoardMessages(ctx, db, "s-b", 10, next())
	require.NoError(t, err)
	require.Empty(t, got, "taken once")
	require.Zero(t, left)

	// A message posted after the take waits; the cursor never moves back.
	late := bdText(t, db, "s-a", BoardToChannel, ch.ID, "channel two", next())
	got, _, err = TakeBoardMessages(ctx, db, "s-b", 10, next())
	require.NoError(t, err)
	require.Equal(t, []string{"channel two"}, bdBodies(got))
	_, err = db.ExecContext(ctx, `INSERT INTO board_cursors (session_id, channel_id, last_seq, updated_at) VALUES (?, ?, 1, 'x')
		ON CONFLICT (session_id, channel_id) DO UPDATE SET last_seq = MAX(board_cursors.last_seq, excluded.last_seq)`, "s-b", ch.ID)
	require.NoError(t, err)
	chanCur, err = BoardCursor(ctx, db, "s-b", ch.ID)
	require.NoError(t, err)
	require.Equal(t, late.Seq, chanCur)

	// A session that left a channel is not handed its messages; joining again
	// starts at the newest one.
	require.NoError(t, LeaveBoardChannel(ctx, db, ch.ID, "s-b", next()))
	bdText(t, db, "s-a", BoardToChannel, ch.ID, "while b was away", next())
	n, err = PendingBoardCount(ctx, db, "s-b")
	require.NoError(t, err)
	require.Zero(t, n)
	_, err = JoinBoardChannel(ctx, db, ch.ID, "s-b", BoardAddedSelf, next())
	require.NoError(t, err)
	n, err = PendingBoardCount(ctx, db, "s-b")
	require.NoError(t, err)
	require.Zero(t, n, "what was posted while it was away does not wait for it")

	// History shows the whole channel, cursors untouched.
	hist, more, err := BoardHistory(ctx, db, BoardHistoryQuery{Channel: ch.ID})
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, []string{"before b joined", "channel one", "b's own post", "channel two", "while b was away"}, bdBodies(hist))
	sent, _, err := BoardHistory(ctx, db, BoardHistoryQuery{Sender: "s-b"})
	require.NoError(t, err)
	require.Equal(t, []string{"b's own post"}, bdBodies(sent))
	sentHere, _, err := BoardHistory(ctx, db, BoardHistoryQuery{Sender: "s-a", Channel: ch.ID})
	require.NoError(t, err)
	require.Len(t, sentHere, 4, "one sender in one channel")
}

// Concurrent takers share the waiting messages: each is handed out exactly
// once.
func TestBoard_ConcurrentTakesHandEachMessageOnce(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	const n = 40
	for i := range n {
		bdText(t, db, "s-a", BoardToSession, "s-b", "message", bdClock.Add(time.Duration(i)*time.Millisecond))
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				got, _, err := TakeBoardMessages(ctx, db, "s-b", 3, bdClock)
				if !assertNoError(t, err) || len(got) == 0 {
					return
				}
				mu.Lock()
				for _, m := range got {
					seen[m.ID]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	require.Len(t, seen, n)
	for id, count := range seen {
		require.Equal(t, 1, count, "message %s handed out %d times", id, count)
	}
}

// assertNoError reports err to t without stopping a goroutine that is not the
// test's own (require would call FailNow there).
func assertNoError(t *testing.T, err error) bool {
	t.Helper()
	if err != nil {
		t.Errorf("unexpected error: %v", err)
		return false
	}
	return true
}

// History windows: unset Since is the newest Limit, Since starts at the first
// message at or after it; both in the order posted, and more says whether the
// window was cut.
func TestBoard_HistoryWindows(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-a", CreatedAt: bdClock})
	require.NoError(t, err)
	for i, body := range []string{"one", "two", "three", "four", "five"} {
		bdText(t, db, "s-a", BoardToChannel, ch.ID, body, bdClock.Add(time.Duration(i)*time.Minute))
	}
	got, more, err := BoardHistory(ctx, db, BoardHistoryQuery{Channel: ch.ID, Limit: 2})
	require.NoError(t, err)
	require.True(t, more)
	require.Equal(t, []string{"four", "five"}, bdBodies(got), "the newest window, oldest first")
	got, more, err = BoardHistory(ctx, db, BoardHistoryQuery{Channel: ch.ID, Since: bdClock.Add(time.Minute), Limit: 2})
	require.NoError(t, err)
	require.True(t, more)
	require.Equal(t, []string{"two", "three"}, bdBodies(got), "from the first at or after since")
	got, more, err = BoardHistory(ctx, db, BoardHistoryQuery{Channel: ch.ID, Since: bdClock.Add(3 * time.Minute)})
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, []string{"four", "five"}, bdBodies(got))
	_, _, err = BoardHistory(ctx, db, BoardHistoryQuery{})
	require.ErrorIs(t, err, ErrBoardInvalid, "history names a channel or a sender")
}

// Migration 065 adds the board's tables to a database from before it, and a
// record cut back below it migrates forward again (IF NOT EXISTS).
func TestMigration065_MessageBoard(t *testing.T) {
	ctx := context.Background()
	db := openPartialDB(t, 65)
	v, err := SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, 64, v, "the fixture is the schema before the board")
	tables := func() int {
		t.Helper()
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'
			AND name IN ('board_channels','board_members','board_messages','board_cursors')`).Scan(&n))
		return n
	}
	require.Zero(t, tables())
	require.NoError(t, migrate(db, migrationList()))
	require.Equal(t, 4, tables())

	_, err = db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 65`)
	require.NoError(t, err)
	require.NoError(t, migrate(db, migrationList()), "a cut-back record migrates forward again")
	v, err = SchemaVersion(db)
	require.NoError(t, err)
	require.Equal(t, LatestSchemaVersion(), v)
}

// The console's filtered handle hides a locked project's board: its channels,
// their members, cursors and messages, and the messages its sessions sent or
// were sent.
func TestOpenView_HidesTheBoardOfAHiddenProject(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedViewFixture(t, db) // s-hidden works in example-finance, s-shown in example-ops

	hidden, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "fin", HomeProject: "example-finance",
		CreatedSession: "s-hidden", CreatedAt: bdClock})
	require.NoError(t, err)
	shown, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "ops", HomeProject: "example-ops",
		CreatedSession: "s-shown", CreatedAt: bdClock})
	require.NoError(t, err)
	post := func(sender, project string, kind BoardRecipientKind, to string) {
		m := BoardMessage{CreatedAt: bdClock, Sender: BoardSender{Session: sender, Project: project}, ToKind: kind,
			Type: BoardText, Body: "x"}
		if kind == BoardToSession {
			m.ToSession = to
		} else {
			m.ToChannel = to
		}
		_, err := PostBoardMessage(ctx, db, m)
		require.NoError(t, err)
	}
	post("s-hidden", "example-finance", BoardToChannel, hidden.ID)
	post("s-shown", "example-ops", BoardToChannel, shown.ID)
	post("s-shown", "example-ops", BoardToSession, "s-hidden") // to a hidden session
	post("s-shown", "example-ops", BoardToSession, "s-other")
	_, _, err = TakeBoardMessages(ctx, db, "s-shown", 10, bdClock)
	require.NoError(t, err)
	_, _, err = TakeBoardMessages(ctx, db, "s-hidden", 10, bdClock)
	require.NoError(t, err)

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM board_channels`: 1,
		`SELECT COUNT(*) FROM board_members`:  1,
		`SELECT COUNT(*) FROM board_messages`: 2, // the ops channel post and the post to s-other
		`SELECT COUNT(*) FROM board_cursors`:  1, // s-shown's in the ops channel
	} {
		var n int
		require.NoError(t, view.QueryRowContext(ctx, q).Scan(&n))
		require.Equal(t, want, n, q)
	}
	_, found, err := BoardChannelByID(ctx, view, hidden.ID)
	require.NoError(t, err)
	require.False(t, found, "through the store function the console would use")
}
