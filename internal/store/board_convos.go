package store

// The console Board's conversations (task 01M9HHFDB3SZ3CFZ4AKGG3K76G): the
// board read as chats rather than one list. A conversation is a channel, or
// the direct messages between two sessions, either way round. Like the rest
// of the owner's board reads (board_inbox.go), each takes the handle it is
// given: under peer_auth the console passes the request's view, so a message
// the browser may not see is absent from every count here as well.

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// BoardConvo is one conversation: a channel (Channel set), or the direct
// messages between the sessions A and B (A < B).
type BoardConvo struct {
	Channel  string
	A, B     string
	Messages int
	// FirstSeq and LastSeq bound its messages; LastAt is when the newest was
	// posted.
	FirstSeq, LastSeq int64
	LastAt            time.Time
	// Senders are the sessions that posted in it, in the order of their
	// first post, each with its first and last post here: what the console
	// places every sender's one identity on the page from.
	Senders []BoardConvoSender
}

// Key is the conversation's key: "c:<channel>" or "d:<a>.<b>".
func (c BoardConvo) Key() string {
	if c.Channel != "" {
		return "c:" + c.Channel
	}
	return "d:" + c.A + "." + c.B
}

// BoardConvoSender is one sender of a conversation.
type BoardConvoSender struct {
	Session, Account  string
	Posts             int
	FirstSeq, LastSeq int64
}

// BoardDirectPair is the key of the direct conversation between two
// sessions, in either order: the lesser id first.
func BoardDirectPair(a, b string) (string, string) {
	if b < a {
		return b, a
	}
	return a, b
}

// BoardConversations returns every conversation the handle shows, newest
// activity first, each with its senders.
func BoardConversations(ctx context.Context, db *sql.DB) ([]BoardConvo, error) {
	const op = "store.BoardConversations"
	rows, err := db.QueryContext(ctx, `SELECT
		CASE WHEN m.to_kind = 'channel' THEN m.to_channel ELSE '' END AS ch,
		CASE WHEN m.to_kind = 'channel' THEN '' ELSE MIN(m.sender_session, m.to_session) END AS a,
		CASE WHEN m.to_kind = 'channel' THEN '' ELSE MAX(m.sender_session, m.to_session) END AS b,
		m.sender_session, m.sender_account, COUNT(*), MIN(m.seq), MAX(m.seq)
		FROM board_messages m GROUP BY ch, a, b, m.sender_session, m.sender_account`)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	byKey := map[string]*BoardConvo{}
	func() {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c BoardConvo
			var s BoardConvoSender
			if err = rows.Scan(&c.Channel, &c.A, &c.B, &s.Session, &s.Account, &s.Posts, &s.FirstSeq, &s.LastSeq); err != nil {
				return
			}
			cv, ok := byKey[c.Key()]
			if !ok {
				cv = &c
				byKey[c.Key()] = cv
			}
			cv.Messages += s.Posts
			if cv.FirstSeq == 0 || s.FirstSeq < cv.FirstSeq {
				cv.FirstSeq = s.FirstSeq
			}
			cv.LastSeq = max(cv.LastSeq, s.LastSeq)
			cv.Senders = append(cv.Senders, s)
		}
		err = rows.Err()
	}()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	out := make([]BoardConvo, 0, len(byKey))
	lasts := make([]int64, 0, len(byKey))
	for _, c := range byKey {
		// One session under two accounts is two rows above; it is one sender.
		slices.SortFunc(c.Senders, func(x, y BoardConvoSender) int { return cmpInt64(x.FirstSeq, y.FirstSeq) })
		c.Senders = mergeConvoSenders(c.Senders)
		out = append(out, *c)
		lasts = append(lasts, c.LastSeq)
	}
	at, err := boardTimesOf(ctx, db, lasts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	for i := range out {
		out[i].LastAt = at[out[i].LastSeq]
	}
	slices.SortFunc(out, func(x, y BoardConvo) int { return cmpInt64(y.LastSeq, x.LastSeq) })
	return out, nil
}

// mergeConvoSenders folds rows of one session (posted under two accounts)
// into one sender, keeping first-post order.
func mergeConvoSenders(in []BoardConvoSender) []BoardConvoSender {
	out := in[:0]
	seen := map[string]int{}
	for _, s := range in {
		if i, ok := seen[s.Session]; ok {
			out[i].Posts += s.Posts
			out[i].LastSeq = max(out[i].LastSeq, s.LastSeq)
			continue
		}
		seen[s.Session] = len(out)
		out = append(out, s)
	}
	return out
}

func cmpInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// boardTimesOf maps each seq to its message's time.
func boardTimesOf(ctx context.Context, db *sql.DB, seqs []int64) (map[int64]time.Time, error) {
	out := make(map[int64]time.Time, len(seqs))
	for chunk := range slices.Chunk(seqs, 400) {
		args := make([]any, 0, len(chunk))
		for _, s := range chunk {
			args = append(args, s)
		}
		err := func() error {
			rows, err := db.QueryContext(ctx, `SELECT m.seq, m.created_at FROM board_messages m WHERE m.seq IN (?`+
				strings.Repeat(",?", len(chunk)-1)+`)`, args...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var seq int64
				var created string
				if err := rows.Scan(&seq, &created); err != nil {
					return err
				}
				t, err := core.ParseTime(created)
				if err != nil {
					return err
				}
				out[seq] = t
			}
			return rows.Err()
		}()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BoardMessagesBySeq returns the messages with these seqs, as a map.
func BoardMessagesBySeq(ctx context.Context, db *sql.DB, seqs []int64) (map[int64]BoardMessage, error) {
	const op = "store.BoardMessagesBySeq"
	out := make(map[int64]BoardMessage, len(seqs))
	for chunk := range slices.Chunk(seqs, 400) {
		args := make([]any, 0, len(chunk))
		for _, s := range chunk {
			args = append(args, s)
		}
		rows, err := db.QueryContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m WHERE m.seq IN (?`+
			strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		msgs, err := scanBoardMessages(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		for _, m := range msgs {
			out[m.Seq] = m
		}
	}
	return out, nil
}

// BoardMessagesByID returns the messages with these ids, as a map: the
// earlier messages replies answer.
func BoardMessagesByID(ctx context.Context, db *sql.DB, ids []string) (map[string]BoardMessage, error) {
	const op = "store.BoardMessagesByID"
	out := make(map[string]BoardMessage, len(ids))
	for chunk := range slices.Chunk(ids, 400) {
		args := make([]any, 0, len(chunk))
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := db.QueryContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m WHERE m.id IN (?`+
			strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		msgs, err := scanBoardMessages(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		for _, m := range msgs {
			out[m.ID] = m
		}
	}
	return out, nil
}

// BoardLatestStatuses returns each sender's newest status, newest first, at
// most limit of them: who is doing what, as the agents last said.
func BoardLatestStatuses(ctx context.Context, db *sql.DB, limit int) ([]BoardMessage, error) {
	const op = "store.BoardLatestStatuses"
	rows, err := db.QueryContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m WHERE m.seq IN (
		SELECT MAX(s.seq) FROM board_messages s WHERE s.type = 'status' GROUP BY s.sender_session)
		ORDER BY m.seq DESC LIMIT ?`, max(limit, 1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	msgs, err := scanBoardMessages(rows)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return msgs, nil
}

// BoardSince returns the messages posted at or after since, newest first, at
// most limit, and whether more lie past it: the Board's glance counts the
// last day from them.
func BoardSince(ctx context.Context, db *sql.DB, since time.Time, limit int) ([]BoardMessage, bool, error) {
	const op = "store.BoardSince"
	limit = max(limit, 1)
	rows, err := db.QueryContext(ctx, `SELECT `+boardMessageCols+` FROM board_messages m WHERE m.created_at >= ?
		ORDER BY m.seq DESC LIMIT ?`, core.FormatTime(since), limit+1)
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
	return msgs, more, nil
}

// BoardSeqSince is the number of the first message the handle shows posted at
// or after since, 0 when none was: where "recently" begins, in seq.
func BoardSeqSince(ctx context.Context, db *sql.DB, since time.Time) (int64, error) {
	var seq sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MIN(m.seq) FROM board_messages m WHERE m.created_at >= ?`,
		core.FormatTime(since)).Scan(&seq); err != nil {
		return 0, fmt.Errorf("store.BoardSeqSince: %w", err)
	}
	return seq.Int64, nil
}
