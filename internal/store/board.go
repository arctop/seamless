package store

// The message board (features.message_board): short messages between agents'
// sessions, to one session or to a channel, read through a cursor per reader.
// The tables are migration 065's; this file is their only writer.
//
// The store keeps the rules a row decides: a message is append-only (the
// table's triggers refuse an UPDATE, a DELETE and a replacing INSERT, and no
// function here tries one), a channel post comes from a member of a channel
// that still takes posts, and a cursor only moves forward. Who may post to
// whom, and what a message may say, the surface judges before it calls here
// (internal/mcp tools_board.go, its boardEdge). The sender is whatever the
// surface established from the transport and the session the call acts as:
// nothing here reads a request.
//
// Waiting messages. A session's streams are its inbox (the messages addressed
// to it, cursor channel_id '') and each channel it is a member of (cursor
// channel_id = the channel; set to the channel's newest message when it
// joins, so a member is not handed the history it joined after). A message
// waits for a session when its seq is past the session's cursor for its
// stream; a session's own channel posts never wait for it. Taking the waiting
// messages (TakeBoardMessages) moves each stream's cursor past what it took,
// in the same transaction, so of two concurrent takers one gets each message.
//
// The owner. The owner does not post in this version and is no recipient:
// the console reads the board (board_inbox.go) and writes nothing to it. A
// status marked needs_owner (only a typed status carries it) says its work
// waits on the owner, who answers on the task's gate. A database whose
// console once kept the owner's read mark holds it in board_cursors, as the
// row for session ''; nothing reads it now.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// BoardRecipientKind says what a message is addressed to.
type BoardRecipientKind string

const (
	// BoardToSession is a message to one session.
	BoardToSession BoardRecipientKind = "session"
	// BoardToChannel is a message to a channel: every member reads it.
	BoardToChannel BoardRecipientKind = "channel"
)

// BoardMessageType is a message's type. The board posts text today; the table
// also takes the typed kinds the edge policy brings (control and status, with
// their schema versions in Schema), so they need no migration.
type BoardMessageType string

const (
	// BoardText is a free-text message.
	BoardText BoardMessageType = "text"
	// BoardControl is a typed control message (its schema names the version).
	BoardControl BoardMessageType = "control"
	// BoardStatus is a typed status message; only a status may ask for the
	// owner (BoardMessage.NeedsOwner).
	BoardStatus BoardMessageType = "status"
)

// BoardAddedBy says how a session became a channel member.
type BoardAddedBy string

const (
	// BoardAddedSelf is a session that joined on its own.
	BoardAddedSelf BoardAddedBy = "self"
	// BoardAddedOwner is a session the owner added from the console.
	BoardAddedOwner BoardAddedBy = "owner"
)

const (
	// BoardMaxRefs is the most task and note ids one message points at.
	BoardMaxRefs = 16
	// BoardBodyCeiling is the most bytes a message body holds whatever a
	// surface allows: the ceiling under every configured size limit.
	BoardBodyCeiling = 16 << 10
	// BoardReadMax is the most messages one read returns.
	BoardReadMax = 100
)

var (
	// ErrBoardInvalid is a message, channel or membership a write refuses
	// as malformed: a missing sender, recipient, body or time, a body past
	// the ceiling, too many references, an unknown type.
	ErrBoardInvalid = errors.New("store: invalid board record")
	// ErrBoardChannelNotFound is a channel id that names no channel.
	ErrBoardChannelNotFound = errors.New("store: no such board channel")
	// ErrBoardChannelTaken is a channel name its home already has.
	ErrBoardChannelTaken = errors.New("store: the channel's home already has a channel by that name")
	// ErrBoardChannelClosed is a post to, or a join of, a closed channel.
	ErrBoardChannelClosed = errors.New("store: the board channel is closed")
	// ErrBoardNotMember is a channel post or a leave by a session that is
	// not a member.
	ErrBoardNotMember = errors.New("store: not a member of the board channel")
)

// boardChannelName is a channel name: lower case, digits and . _ : -, first a
// letter or digit, at most 64 characters. It cannot hold a ULID's upper-case
// letters, so a channel's id and its name never look alike.
var boardChannelName = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{0,63}$`)

// ValidBoardChannelName reports whether name may name a channel.
func ValidBoardChannelName(name string) bool { return boardChannelName.MatchString(name) }

// BoardSender is who posted a message, as the surface established it: the
// session the call acted as, and the principal the transport named.
type BoardSender struct {
	// Session is the sender session's id (never "").
	Session string
	// Account is its restricted account, "" the owner's account (and every
	// install without peer_auth).
	Account string
	// UID is the kernel uid the transport named, when HasUID.
	UID    uint32
	HasUID bool
	// Relay is the paired relay that forwarded the post, "" for none.
	Relay string
	// Project is the project the sender worked in when it posted.
	Project string
	// Position is the sender's place in the fences when it posted, for the
	// record; "" until the edge policy fills it.
	Position string
}

// BoardMessage is one message.
type BoardMessage struct {
	// Seq is the order messages were posted in, never reused.
	Seq int64
	// ID is the message's ULID.
	ID        string
	CreatedAt time.Time
	Sender    BoardSender
	ToKind    BoardRecipientKind
	// ToSession is the recipient session (ToKind session), ToChannel the
	// recipient channel (ToKind channel).
	ToSession, ToChannel string
	Type                 BoardMessageType
	// Schema is a typed message's schema version, "" for text.
	Schema string
	// Body is the text, or a typed message's canonical JSON.
	Body string
	// Refs are the task and note ids the message points at.
	Refs []string
	// ReplyTo is the earlier message this one answers or corrects, "".
	ReplyTo string
	// NeedsOwner is a status whose work waits on the owner. Only a status
	// carries it.
	NeedsOwner bool
	// Size is the body's length in bytes.
	Size int
	// Conversation is the board conversation the message was posted into
	// (board_conversations.go), "" for every other message. Such a message
	// goes to one session, the conversation's other one.
	Conversation string
	// Held is, for a message into a conversation, the label entries the
	// sender's conversation held when it posted: delivering it adds them to
	// the recipient's label. Nil for every other message.
	Held []string
	// Direct marks a message board_direct addressed (BoardDirectUnit: a
	// session naming another account's session inside one fenced family's
	// plain members) and every reply or correction in its thread: a reply in
	// it, and its delivery, judge the unit again. It goes to one session, and
	// never into a conversation.
	Direct bool
}

// BoardChannel is one channel.
type BoardChannel struct {
	ID, Name    string
	HomeProject string
	// CreatedSession and CreatedAccount are the session that opened it ("" the
	// owner) and its restricted account ("" the owner's).
	CreatedSession, CreatedAccount string
	CreatedAt                      time.Time
	// ClosedAt is when it was closed, nil while it takes posts.
	ClosedAt *time.Time
	// Members counts its current members (on reads that say so).
	Members int
}

// BoardMember is one session's current membership of a channel.
type BoardMember struct {
	ChannelID, SessionID string
	AddedBy              BoardAddedBy
	JoinedAt             time.Time
}

// validate checks m before it is written, filling Size.
func (m *BoardMessage) validate() error {
	switch {
	case m.ID == "" || m.CreatedAt.IsZero():
		return fmt.Errorf("%w: a message needs an id and a time", ErrBoardInvalid)
	case m.Sender.Session == "":
		return fmt.Errorf("%w: a message needs a sender session", ErrBoardInvalid)
	case m.Body == "":
		return fmt.Errorf("%w: a message needs a body", ErrBoardInvalid)
	case len(m.Body) > BoardBodyCeiling:
		return fmt.Errorf("%w: the body is %d bytes, past the %d-byte ceiling", ErrBoardInvalid, len(m.Body), BoardBodyCeiling)
	case len(m.Refs) > BoardMaxRefs:
		return fmt.Errorf("%w: %d references, at most %d", ErrBoardInvalid, len(m.Refs), BoardMaxRefs)
	case slices.Contains(m.Refs, ""):
		return fmt.Errorf("%w: an empty reference", ErrBoardInvalid)
	}
	switch m.ToKind {
	case BoardToSession:
		if m.ToSession == "" || m.ToChannel != "" {
			return fmt.Errorf("%w: a message to a session names the session and no channel", ErrBoardInvalid)
		}
	case BoardToChannel:
		if m.ToChannel == "" || m.ToSession != "" {
			return fmt.Errorf("%w: a message to a channel names the channel and no session", ErrBoardInvalid)
		}
	default:
		return fmt.Errorf("%w: recipient kind %q", ErrBoardInvalid, m.ToKind)
	}
	switch m.Type {
	case BoardText:
		if m.Schema != "" {
			return fmt.Errorf("%w: a text message has no schema", ErrBoardInvalid)
		}
	case BoardControl, BoardStatus:
		if m.Schema == "" {
			return fmt.Errorf("%w: a typed message names its schema", ErrBoardInvalid)
		}
	default:
		return fmt.Errorf("%w: message type %q", ErrBoardInvalid, m.Type)
	}
	if m.NeedsOwner && m.Type != BoardStatus {
		return fmt.Errorf("%w: only a status asks for the owner", ErrBoardInvalid)
	}
	if m.Conversation != "" && m.ToKind != BoardToSession {
		return fmt.Errorf("%w: a message into a conversation goes to its other session", ErrBoardInvalid)
	}
	if m.Conversation == "" && len(m.Held) > 0 {
		return fmt.Errorf("%w: only a message into a conversation records what its sender held", ErrBoardInvalid)
	}
	if m.Direct && (m.ToKind != BoardToSession || m.Conversation != "") {
		return fmt.Errorf("%w: a board_direct message goes to one session, outside any conversation", ErrBoardInvalid)
	}
	m.Size = len(m.Body)
	return nil
}

// PostBoardMessage appends m and answers it as stored, its Seq, ID and Size
// filled (an empty ID gets a new ULID; m.CreatedAt is the caller's clock). A
// channel post is written only while the channel takes posts
// (ErrBoardChannelClosed, ErrBoardChannelNotFound) and m's sender is one of
// its members (ErrBoardNotMember), judged in the insert's own transaction. A
// malformed message is ErrBoardInvalid and writes nothing. It applies no
// limit: PostBoardMessageLimited (board_limits.go) is the surfaces' post.
func PostBoardMessage(ctx context.Context, db *sql.DB, m BoardMessage) (BoardMessage, error) {
	posted, _, err := postBoardMessage(ctx, db, m, BoardLimits{})
	if err != nil {
		return BoardMessage{}, fmt.Errorf("store.PostBoardMessage: %w", err)
	}
	return posted, nil
}

// postBoardMessage is PostBoardMessage under lim, judged in the insert's own
// transaction: it answers the message as stored and the members its full
// queue dropped the post for. Its errors carry no operation name.
func postBoardMessage(ctx context.Context, db *sql.DB, m BoardMessage, lim BoardLimits) (BoardMessage, []string, error) {
	if m.ID == "" {
		id, err := core.NewID()
		if err != nil {
			return BoardMessage{}, nil, err
		}
		m.ID = id
	}
	m.CreatedAt = m.CreatedAt.UTC()
	if err := m.validate(); err != nil {
		return BoardMessage{}, nil, err
	}
	refs := m.Refs
	if refs == nil {
		refs = []string{}
	}
	rawRefs, err := json.Marshal(refs)
	if err != nil {
		return BoardMessage{}, nil, fmt.Errorf("refs: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return BoardMessage{}, nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if m.ToKind == BoardToChannel {
		if err := boardPostable(ctx, tx, m.ToChannel, m.Sender.Session); err != nil {
			return BoardMessage{}, nil, err
		}
	}
	full, err := lim.judge(ctx, tx, m)
	if err != nil {
		return BoardMessage{}, nil, err
	}
	if m.Conversation != "" {
		if err := boardConversationAdmits(ctx, tx, m); err != nil {
			return BoardMessage{}, nil, err
		}
	}
	held, err := heldJSON(m.Held)
	if err != nil {
		return BoardMessage{}, nil, err
	}
	var uid sql.NullInt64
	if m.Sender.HasUID {
		uid = sql.NullInt64{Int64: int64(m.Sender.UID), Valid: true}
	}
	needsOwner, direct := 0, 0
	if m.NeedsOwner {
		needsOwner = 1
	}
	if m.Direct {
		direct = 1
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO board_messages (id, created_at, sender_session, sender_account, sender_uid,
		sender_relay, sender_project, sender_position, to_kind, to_session, to_channel, type, schema, body, refs, reply_to,
		needs_owner, size, conversation, held, direct) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING seq`,
		m.ID, core.FormatTime(m.CreatedAt), m.Sender.Session, m.Sender.Account, uid, m.Sender.Relay, m.Sender.Project,
		m.Sender.Position, string(m.ToKind), m.ToSession, m.ToChannel, string(m.Type), m.Schema, m.Body, string(rawRefs),
		m.ReplyTo, needsOwner, m.Size, m.Conversation, held, direct).Scan(&m.Seq)
	if err != nil {
		return BoardMessage{}, nil, err
	}
	for _, member := range full {
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_drops (message_id, session_id, channel_id, dropped_at)
			VALUES (?, ?, ?, ?)`, m.ID, member, m.ToChannel, core.FormatTime(m.CreatedAt)); err != nil {
			return BoardMessage{}, nil, fmt.Errorf("drop record: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return BoardMessage{}, nil, fmt.Errorf("commit: %w", err)
	}
	m.Refs = refs
	return m, full, nil
}

// boardPostable is nil when channelID takes posts from sessionID: the channel
// exists, is not closed, and sessionID is one of its members.
func boardPostable(ctx context.Context, q boardQuerier, channelID, sessionID string) error {
	ch, ok, err := boardChannelByID(ctx, q, channelID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBoardChannelNotFound
	}
	if ch.ClosedAt != nil {
		return ErrBoardChannelClosed
	}
	member, err := boardIsMember(ctx, q, channelID, sessionID)
	if err != nil {
		return err
	}
	if !member {
		return ErrBoardNotMember
	}
	return nil
}

// OpenBoardChannel opens a channel homed in ch.HomeProject, named ch.Name,
// with ch.CreatedSession as its first member (its cursor at the start: the
// channel has no message yet), and answers it as stored. An empty ch.ID gets
// a new ULID. A name its home already has is ErrBoardChannelTaken; a name
// ValidBoardChannelName refuses, an empty home or creator, or a zero time is
// ErrBoardInvalid.
func OpenBoardChannel(ctx context.Context, db *sql.DB, ch BoardChannel) (BoardChannel, error) {
	const op = "store.OpenBoardChannel"
	switch {
	case !ValidBoardChannelName(ch.Name):
		return BoardChannel{}, fmt.Errorf("%s: %w: channel name %q", op, ErrBoardInvalid, ch.Name)
	case ch.HomeProject == "" || ch.CreatedSession == "" || ch.CreatedAt.IsZero():
		return BoardChannel{}, fmt.Errorf("%s: %w: a channel needs a home, an opening session and a time", op, ErrBoardInvalid)
	}
	if ch.ID == "" {
		id, err := core.NewID()
		if err != nil {
			return BoardChannel{}, fmt.Errorf("%s: %w", op, err)
		}
		ch.ID = id
	}
	ch.CreatedAt = ch.CreatedAt.UTC()
	ch.ClosedAt = nil
	at := core.FormatTime(ch.CreatedAt)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return BoardChannel{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO board_channels (id, name, home_project, created_session, created_account,
		created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (home_project, name) DO NOTHING`,
		ch.ID, ch.Name, ch.HomeProject, ch.CreatedSession, ch.CreatedAccount, at)
	if err != nil {
		return BoardChannel{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return BoardChannel{}, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	if n == 0 {
		return BoardChannel{}, fmt.Errorf("%s: %w", op, ErrBoardChannelTaken)
	}
	if _, err := boardJoin(ctx, tx, ch.ID, ch.CreatedSession, BoardAddedSelf, at); err != nil {
		return BoardChannel{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return BoardChannel{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	ch.Members = 1
	return ch, nil
}

// JoinBoardChannel makes sessionID a member of channelID, and reports whether
// it joined now (false: it already was one, and nothing changed). A session
// that left and joins again gets its membership back. Its cursor for the
// channel moves to the channel's newest message, so what was posted before it
// joined does not wait for it; channel history (BoardHistory) still shows it.
// A missing channel is ErrBoardChannelNotFound, a closed one
// ErrBoardChannelClosed.
func JoinBoardChannel(ctx context.Context, db *sql.DB, channelID, sessionID string, by BoardAddedBy, now time.Time) (bool, error) {
	const op = "store.JoinBoardChannel"
	if sessionID == "" || (by != BoardAddedSelf && by != BoardAddedOwner) {
		return false, fmt.Errorf("%s: %w: a member needs a session and how it was added", op, ErrBoardInvalid)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	ch, ok, err := boardChannelByID(ctx, tx, channelID)
	if err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return false, fmt.Errorf("%s: %w", op, ErrBoardChannelNotFound)
	}
	if ch.ClosedAt != nil {
		return false, fmt.Errorf("%s: %w", op, ErrBoardChannelClosed)
	}
	joined, err := boardJoin(ctx, tx, channelID, sessionID, by, core.FormatTime(now))
	if err != nil {
		return false, fmt.Errorf("%s: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("%s: commit: %w", op, err)
	}
	return joined, nil
}

// boardJoin writes sessionID's membership of channelID inside tx and, when it
// joined now, its cursor at the channel's newest message (never back).
func boardJoin(ctx context.Context, tx *sql.Tx, channelID, sessionID string, by BoardAddedBy, at string) (bool, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO board_members (channel_id, session_id, added_by, joined_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (channel_id, session_id) DO UPDATE SET left_at = NULL, joined_at = excluded.joined_at,
			added_by = excluded.added_by
		WHERE board_members.left_at IS NOT NULL`, channelID, sessionID, string(by), at)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO board_cursors (session_id, channel_id, last_seq, updated_at)
		VALUES (?, ?, (SELECT COALESCE(MAX(seq), 0) FROM board_messages WHERE to_channel = ?), ?)
		ON CONFLICT (session_id, channel_id) DO UPDATE SET last_seq = MAX(board_cursors.last_seq, excluded.last_seq),
			updated_at = excluded.updated_at`, sessionID, channelID, channelID, at)
	if err != nil {
		return false, fmt.Errorf("cursor: %w", err)
	}
	return true, nil
}

// LeaveBoardChannel ends sessionID's membership of channelID. A session that
// is not a member is ErrBoardNotMember. Its cursor stays: a session that joins
// again starts at the channel's newest message anyway.
func LeaveBoardChannel(ctx context.Context, db *sql.DB, channelID, sessionID string, now time.Time) error {
	const op = "store.LeaveBoardChannel"
	res, err := db.ExecContext(ctx, `UPDATE board_members SET left_at = ?
		WHERE channel_id = ? AND session_id = ? AND left_at IS NULL`, core.FormatTime(now), channelID, sessionID)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: rows affected: %w", op, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", op, ErrBoardNotMember)
	}
	return nil
}

// boardChannelCols are a channel's columns plus its current member count.
const boardChannelCols = `c.id, c.name, c.home_project, c.created_session, c.created_account, c.created_at, c.closed_at,
	(SELECT COUNT(*) FROM board_members b WHERE b.channel_id = c.id AND b.left_at IS NULL)`

func scanBoardChannels(rows *sql.Rows) ([]BoardChannel, error) {
	defer func() { _ = rows.Close() }()
	var out []BoardChannel
	for rows.Next() {
		ch, err := scanBoardChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// rowScanner is a *sql.Row or *sql.Rows.
type rowScanner interface{ Scan(dest ...any) error }

// boardQuerier is the read subset of *sql.DB and *sql.Tx the board's reads
// share, so a check runs alike inside a write's transaction and outside one.
type boardQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func scanBoardChannel(r rowScanner) (BoardChannel, error) {
	var ch BoardChannel
	var created string
	var closed sql.NullString
	if err := r.Scan(&ch.ID, &ch.Name, &ch.HomeProject, &ch.CreatedSession, &ch.CreatedAccount, &created, &closed,
		&ch.Members); err != nil {
		return BoardChannel{}, err
	}
	var err error
	if ch.CreatedAt, err = core.ParseTime(created); err != nil {
		return BoardChannel{}, fmt.Errorf("channel %s created_at: %w", ch.ID, err)
	}
	if closed.Valid {
		t, err := core.ParseTime(closed.String)
		if err != nil {
			return BoardChannel{}, fmt.Errorf("channel %s closed_at: %w", ch.ID, err)
		}
		ch.ClosedAt = &t
	}
	return ch, nil
}

func boardChannelByID(ctx context.Context, q boardQuerier, id string) (BoardChannel, bool, error) {
	ch, err := scanBoardChannel(q.QueryRowContext(ctx, `SELECT `+boardChannelCols+` FROM board_channels c WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return BoardChannel{}, false, nil
	}
	if err != nil {
		return BoardChannel{}, false, err
	}
	return ch, true, nil
}

// BoardChannelByID returns the channel with id, open or closed.
func BoardChannelByID(ctx context.Context, db *sql.DB, id string) (BoardChannel, bool, error) {
	ch, ok, err := boardChannelByID(ctx, db, id)
	if err != nil {
		return BoardChannel{}, false, fmt.Errorf("store.BoardChannelByID: %w", err)
	}
	return ch, ok, nil
}

// BoardChannelsNamed returns every channel named name, open or closed, one per
// home at most, ordered by home.
func BoardChannelsNamed(ctx context.Context, db *sql.DB, name string) ([]BoardChannel, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+boardChannelCols+` FROM board_channels c WHERE c.name = ?
		ORDER BY c.home_project, c.id`, name)
	if err != nil {
		return nil, fmt.Errorf("store.BoardChannelsNamed: %w", err)
	}
	out, err := scanBoardChannels(rows)
	if err != nil {
		return nil, fmt.Errorf("store.BoardChannelsNamed: %w", err)
	}
	return out, nil
}

// ListBoardChannels returns the channels that take posts, by home and name,
// each with its member count.
func ListBoardChannels(ctx context.Context, db *sql.DB) ([]BoardChannel, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+boardChannelCols+` FROM board_channels c WHERE c.closed_at IS NULL
		ORDER BY c.home_project, c.name`)
	if err != nil {
		return nil, fmt.Errorf("store.ListBoardChannels: %w", err)
	}
	out, err := scanBoardChannels(rows)
	if err != nil {
		return nil, fmt.Errorf("store.ListBoardChannels: %w", err)
	}
	return out, nil
}

// BoardMemberChannels returns the channels sessionID is a member of now, open
// or closed, by home and name.
func BoardMemberChannels(ctx context.Context, db *sql.DB, sessionID string) ([]BoardChannel, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+boardChannelCols+` FROM board_channels c
		JOIN board_members m ON m.channel_id = c.id AND m.session_id = ? AND m.left_at IS NULL
		ORDER BY c.home_project, c.name`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("store.BoardMemberChannels: %w", err)
	}
	out, err := scanBoardChannels(rows)
	if err != nil {
		return nil, fmt.Errorf("store.BoardMemberChannels: %w", err)
	}
	return out, nil
}

// BoardChannelMembers returns channelID's current members, in the order they
// joined.
func BoardChannelMembers(ctx context.Context, db *sql.DB, channelID string) ([]BoardMember, error) {
	const op = "store.BoardChannelMembers"
	rows, err := db.QueryContext(ctx, `SELECT channel_id, session_id, added_by, joined_at FROM board_members
		WHERE channel_id = ? AND left_at IS NULL ORDER BY joined_at, session_id`, channelID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var out []BoardMember
	for rows.Next() {
		var m BoardMember
		var by, joined string
		if err := rows.Scan(&m.ChannelID, &m.SessionID, &by, &joined); err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		m.AddedBy = BoardAddedBy(by)
		if m.JoinedAt, err = core.ParseTime(joined); err != nil {
			return nil, fmt.Errorf("%s: joined_at: %w", op, err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

func boardIsMember(ctx context.Context, q boardQuerier, channelID, sessionID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM board_members
		WHERE channel_id = ? AND session_id = ? AND left_at IS NULL`, channelID, sessionID).Scan(&n)
	return n > 0, err
}

// IsBoardMember reports whether sessionID is a member of channelID now.
func IsBoardMember(ctx context.Context, db *sql.DB, channelID, sessionID string) (bool, error) {
	ok, err := boardIsMember(ctx, db, channelID, sessionID)
	if err != nil {
		return false, fmt.Errorf("store.IsBoardMember: %w", err)
	}
	return ok, nil
}

// boardMessageCols are a message's columns, read as m.
const boardMessageCols = `m.seq, m.id, m.created_at, m.sender_session, m.sender_account, m.sender_uid, m.sender_relay,
	m.sender_project, m.sender_position, m.to_kind, m.to_session, m.to_channel, m.type, m.schema, m.body, m.refs,
	m.reply_to, m.needs_owner, m.size, m.conversation, m.held, m.direct`

func scanBoardMessage(r rowScanner) (BoardMessage, error) {
	var m BoardMessage
	var created, toKind, typ, refs, held string
	var uid sql.NullInt64
	var needsOwner, direct int
	if err := r.Scan(&m.Seq, &m.ID, &created, &m.Sender.Session, &m.Sender.Account, &uid, &m.Sender.Relay,
		&m.Sender.Project, &m.Sender.Position, &toKind, &m.ToSession, &m.ToChannel, &typ, &m.Schema, &m.Body, &refs,
		&m.ReplyTo, &needsOwner, &m.Size, &m.Conversation, &held, &direct); err != nil {
		return BoardMessage{}, err
	}
	var err error
	if m.Held, err = heldFromJSON(held); err != nil {
		return BoardMessage{}, fmt.Errorf("message %s: %w", m.ID, err)
	}
	if m.CreatedAt, err = core.ParseTime(created); err != nil {
		return BoardMessage{}, fmt.Errorf("message %s created_at: %w", m.ID, err)
	}
	if err := json.Unmarshal([]byte(refs), &m.Refs); err != nil {
		return BoardMessage{}, fmt.Errorf("message %s refs: %w", m.ID, err)
	}
	if m.Refs == nil {
		m.Refs = []string{}
	}
	if uid.Valid {
		m.Sender.UID, m.Sender.HasUID = uint32(uid.Int64), true //nolint:gosec // written from a uint32 (PostBoardMessage)
	}
	m.ToKind, m.Type, m.NeedsOwner, m.Direct = BoardRecipientKind(toKind), BoardMessageType(typ), needsOwner == 1, direct == 1
	return m, nil
}

func scanBoardMessages(rows *sql.Rows) ([]BoardMessage, error) {
	defer func() { _ = rows.Close() }()
	var out []BoardMessage
	for rows.Next() {
		m, err := scanBoardMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// BoardMessageByID returns the message with id.
func BoardMessageByID(ctx context.Context, db *sql.DB, id string) (BoardMessage, bool, error) {
	m, err := scanBoardMessage(db.QueryRowContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return BoardMessage{}, false, nil
	}
	if err != nil {
		return BoardMessage{}, false, fmt.Errorf("store.BoardMessageByID: %w", err)
	}
	return m, true, nil
}

// boardWaitingSQL selects the messages waiting for one session (bound six
// times, all the session's id): its inbox past its inbox cursor, and each
// channel it is a member of past its cursor there, its own posts and the
// posts its full queue dropped (board_drops, board_limits.go) left out.
const boardWaitingSQL = `SELECT ` + boardMessageCols + ` FROM board_messages m
	WHERE m.to_kind = 'session' AND m.to_session = ?
	  AND m.seq > COALESCE((SELECT c.last_seq FROM board_cursors c WHERE c.session_id = ? AND c.channel_id = ''), 0)
	UNION ALL
	SELECT ` + boardMessageCols + ` FROM board_messages m
	  JOIN board_members b ON b.channel_id = m.to_channel AND b.session_id = ? AND b.left_at IS NULL
	WHERE m.to_kind = 'channel' AND m.sender_session <> ?
	  AND m.seq > COALESCE((SELECT c.last_seq FROM board_cursors c WHERE c.session_id = ? AND c.channel_id = m.to_channel), 0)
	  AND NOT EXISTS (SELECT 1 FROM board_drops d WHERE d.message_id = m.id AND d.session_id = ?)`

func boardWaitingArgs(sessionID string) []any {
	return []any{sessionID, sessionID, sessionID, sessionID, sessionID, sessionID}
}

// boardReadLimit is limit, clamped to 1..BoardReadMax (0 or less: the max).
func boardReadLimit(limit int) int {
	if limit <= 0 || limit > BoardReadMax {
		return BoardReadMax
	}
	return limit
}

// PendingBoardCount returns how many messages wait for sessionID, without
// taking them: the count a waiting session is woken by.
func PendingBoardCount(ctx context.Context, db *sql.DB, sessionID string) (int, error) {
	if sessionID == "" {
		return 0, nil
	}
	var n int
	err := readHandle(db).QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+boardWaitingSQL+`)`, boardWaitingArgs(sessionID)...).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store.PendingBoardCount: %w", err)
	}
	return n, nil
}

// PendingBoardMessages returns the oldest limit messages waiting for
// sessionID (in the order they were posted), and how many wait in all,
// without taking them.
func PendingBoardMessages(ctx context.Context, db *sql.DB, sessionID string, limit int) ([]BoardMessage, int, error) {
	const op = "store.PendingBoardMessages"
	if sessionID == "" {
		return nil, 0, nil
	}
	msgs, total, err := boardWaiting(ctx, db, sessionID, boardReadLimit(limit))
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", op, err)
	}
	return msgs, total, nil
}

func boardWaiting(ctx context.Context, q boardQuerier, sessionID string, limit int) ([]BoardMessage, int, error) {
	var total int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+boardWaitingSQL+`)`,
		boardWaitingArgs(sessionID)...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	rows, err := q.QueryContext(ctx, boardWaitingSQL+` ORDER BY seq LIMIT ?`, append(boardWaitingArgs(sessionID), limit)...)
	if err != nil {
		return nil, 0, err
	}
	msgs, err := scanBoardMessages(rows)
	if err != nil {
		return nil, 0, err
	}
	return msgs, total, nil
}

// TakeBoardMessages takes the oldest limit messages waiting for sessionID:
// it returns them in the order they were posted, with how many still wait,
// and moves each stream's cursor past the newest message it took, in one
// transaction, so of two concurrent takers one gets each message and a
// restart does not hand one out twice. Messages are taken in seq order, so a
// stream's messages up to its newest taken one are all taken.
func TakeBoardMessages(ctx context.Context, db *sql.DB, sessionID string, limit int, now time.Time) ([]BoardMessage, int, error) {
	return TakeBoardMessagesAs(ctx, db, sessionID, limit, BoardTaker{}, now)
}

// BoardTaker is who takes a session's waiting messages, as far as its board
// conversations go (DA-T7b C2): with Judged set, a conversation's message is
// taken only when its conversation is one of Conversations -- the ones the
// caller judged this taker may read as that session (the conversation's
// party's process tree). The first message of any other conversation stays
// waiting, and so does every later message of its stream (the session's
// inbox), since a cursor never moves past a message nobody took. The zero
// BoardTaker takes everything.
type BoardTaker struct {
	Judged        bool
	Conversations []string
}

// Takes reports whether t takes m, on its own: a message of a stream an
// earlier message holds is not taken either (TakeBoardMessagesAs).
func (t BoardTaker) Takes(m BoardMessage) bool {
	return !t.Judged || m.Conversation == "" || slices.Contains(t.Conversations, m.Conversation)
}

// TakeBoardMessagesAs is TakeBoardMessages for taker: it takes the oldest
// limit messages waiting that taker takes, each stream's only up to the first
// one it does not, and answers how many still wait.
func TakeBoardMessagesAs(ctx context.Context, db *sql.DB, sessionID string, limit int, taker BoardTaker,
	now time.Time) ([]BoardMessage, int, error) {
	const op = "store.TakeBoardMessages"
	if sessionID == "" {
		return nil, 0, nil
	}
	if n, err := PendingBoardCount(ctx, db, sessionID); err != nil || n == 0 {
		return nil, 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	limit = boardReadLimit(limit)
	scan := limit
	if taker.Judged {
		scan = BoardReadMax // past the messages it holds
	}
	waiting, total, err := boardWaiting(ctx, tx, sessionID, scan)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", op, err)
	}
	msgs := make([]BoardMessage, 0, min(len(waiting), limit))
	held := map[string]bool{} // streams a message this taker does not take holds
	newest := map[string]int64{}
	for _, m := range waiting {
		if len(msgs) == limit {
			break
		}
		if held[m.ToChannel] || !taker.Takes(m) {
			held[m.ToChannel] = true
			continue
		}
		msgs = append(msgs, m)
		newest[m.ToChannel] = max(newest[m.ToChannel], m.Seq)
	}
	at := core.FormatTime(now)
	for stream, seq := range newest {
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_cursors (session_id, channel_id, last_seq, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (session_id, channel_id) DO UPDATE SET last_seq = MAX(board_cursors.last_seq, excluded.last_seq),
				updated_at = excluded.updated_at`, sessionID, stream, seq, at); err != nil {
			return nil, 0, fmt.Errorf("%s: cursor: %w", op, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, fmt.Errorf("%s: commit: %w", op, err)
	}
	return msgs, total - len(msgs), nil
}

// BoardCursor returns how far sessionID has read stream ("" its inbox, else a
// channel id): the seq of the newest message it took there, 0 for none.
func BoardCursor(ctx context.Context, db *sql.DB, sessionID, stream string) (int64, error) {
	var seq int64
	err := db.QueryRowContext(ctx, `SELECT last_seq FROM board_cursors WHERE session_id = ? AND channel_id = ?`,
		sessionID, stream).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store.BoardCursor: %w", err)
	}
	return seq, nil
}

// BoardHistoryQuery picks messages from the record. Channel and Sender filter
// (both together: one sender's posts in one channel), and at least one is
// set.
type BoardHistoryQuery struct {
	// Channel is a channel id: the messages posted to it.
	Channel string
	// Sender is a session id: the messages it posted.
	Sender string
	// Since, when set, starts the window at the first message posted at or
	// after it; unset, the window is the newest Limit messages.
	Since time.Time
	// Limit is the window's size, clamped to 1..BoardReadMax.
	Limit int
}

// BoardHistory returns a window of the record in the order the messages were
// posted, and whether more lie past it (older ones without Since, newer ones
// with it). It moves no cursor.
func BoardHistory(ctx context.Context, db *sql.DB, q BoardHistoryQuery) ([]BoardMessage, bool, error) {
	const op = "store.BoardHistory"
	var where []string
	var args []any
	if q.Channel != "" {
		where, args = append(where, `m.to_kind = 'channel' AND m.to_channel = ?`), append(args, q.Channel)
	}
	if q.Sender != "" {
		where, args = append(where, `m.sender_session = ?`), append(args, q.Sender)
	}
	if len(where) == 0 {
		return nil, false, fmt.Errorf("%s: %w: history needs a channel or a sender", op, ErrBoardInvalid)
	}
	order := "DESC"
	if !q.Since.IsZero() {
		where, args = append(where, `m.created_at >= ?`), append(args, core.FormatTime(q.Since))
		order = "ASC"
	}
	limit := boardReadLimit(q.Limit)
	cond := where[0]
	for _, w := range where[1:] {
		cond += " AND " + w
	}
	rows, err := db.QueryContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m WHERE `+cond+
		` ORDER BY m.seq `+order+` LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", op, err)
	}
	msgs, err := scanBoardMessages(rows)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", op, err)
	}
	more := len(msgs) > limit
	if more {
		msgs = msgs[:limit]
	}
	if order == "DESC" {
		slices.Reverse(msgs)
	}
	return msgs, more, nil
}
