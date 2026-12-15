package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// SessionClearance judges the conversation the session sessionID belongs to,
// at now: its home, its label (normalized through the fence topology), its
// flows and its grants, as ConversationClearance judges a request's own
// conversation. It is the loader by session (plan family-fences-board-warrants
// R2): the board judges a recipient's position with it, a conversation that
// is not the request's. A session id that names no session is
// ErrSessionNotFound.
//
// Its holders come from its rows, never from the request's View:
//
//   - a session with an external identity is its conversation's: the
//     conversation's own sessions (its ambient row, the explicit sessions
//     linked to it, a move's children) and the conversation itself hold
//     what they were granted, and so does every agent process their access
//     requests and moves name (process_key, a process holder): under
//     peer_auth a grant is the process tree's. With a View in ctx (peer_auth
//     on), the projects of every session of the agent process tree its
//     ambient row is stamped with count too, as ConversationClearance counts
//     them;
//   - a session without one (a client that sends no identity) holds what
//     its own session holder holds.
//
// The account a session belongs to does not change how it is judged: its
// label is what its rows say it holds.
func SessionClearance(ctx context.Context, db *sql.DB, sessionID string, now time.Time) (access.Grants, error) {
	const op = "store.SessionClearance"
	sess, found, err := SessionByID(ctx, db, sessionID)
	if err != nil {
		return access.Grants{}, fmt.Errorf("%s: %w", op, err)
	}
	if !found {
		return access.Grants{}, fmt.Errorf("%s: %w: %q", op, ErrSessionNotFound, sessionID)
	}
	c, err := sessionClearanceHolders(ctx, db, sess)
	if err != nil {
		return access.Grants{}, fmt.Errorf("%s: %w", op, err)
	}
	conv, err := c.read(ctx, db, now)
	if err != nil {
		return access.Grants{}, fmt.Errorf("%s: %w", op, err)
	}
	conv.Processes = c.processes
	return access.JudgeRecorded(now, conv), nil
}

// sessionHolders is a session's conversation resolved for SessionClearance:
// the clearance holders, plus the process keys whose grants are its own.
type sessionHolders struct {
	clearanceHolders
	processes []string
}

// sessionClearanceHolders resolves the holders of sess's conversation from its
// rows (SessionClearance).
func sessionClearanceHolders(ctx context.Context, db *sql.DB, sess core.Session) (sessionHolders, error) {
	var c sessionHolders
	if sess.ExternalClient == "" || sess.ExternalSessionID == "" {
		h, err := HolderOfSession(sess.ID)
		if err != nil {
			return sessionHolders{}, err
		}
		c.holders, c.sessions = []Holder{h}, []string{sess.ID}
		c.home, c.own = sess.ProjectSlug, []core.Session{sess}
		return c, c.addProcesses(ctx, db)
	}
	ref := ConversationRef{Client: sess.ExternalClient, ExternalID: sess.ExternalSessionID}
	h, err := HolderOfConversation(ref.Client, ref.ExternalID)
	if err != nil {
		return sessionHolders{}, err
	}
	c.holders, c.key = []Holder{h}, conversationKey(ref.Client, ref.ExternalID)
	amb, found, err := AmbientSessionByExternalIdentity(ctx, db, ref.Client, ref.ExternalID)
	if err != nil {
		return sessionHolders{}, err
	}
	if found {
		c.home, c.homeKnown = amb.ProjectSlug, true
	}
	if c.own, err = conversationSessions(ctx, db, amb, ref); err != nil {
		return sessionHolders{}, err
	}
	if !slices.ContainsFunc(c.own, func(s core.Session) bool { return s.ID == sess.ID }) {
		c.own = append(c.own, sess)
	}
	for _, s := range c.own {
		sh, err := HolderOfSession(s.ID)
		if err != nil {
			return sessionHolders{}, err
		}
		c.holders = append(c.holders, sh)
		c.sessions = append(c.sessions, s.ID)
	}
	if found {
		if _, hasView := access.FromContext(ctx); hasView {
			procs, err := SessionAgentProcesses(ctx, db, []string{amb.ID})
			if err != nil {
				return sessionHolders{}, err
			}
			if stamp := procs[amb.ID].AgentProcess; stamp != "" {
				if c.tree, err = treeSessionProjects(ctx, db, amb.Host, stamp); err != nil {
					return sessionHolders{}, err
				}
			}
		}
	}
	return c, c.addProcesses(ctx, db)
}

// addProcesses adds the process holders the conversation's own sessions
// asked as: every process key an access request filed by one of them names,
// and every process holder of a move into or out of one of them.
func (c *sessionHolders) addProcesses(ctx context.Context, db *sql.DB) error {
	if len(c.sessions) == 0 {
		return nil
	}
	seen := map[string]bool{}
	add := func(key string) error {
		if key == "" || seen[key] {
			return nil
		}
		seen[key] = true
		h, err := HolderOfProcess(key)
		if err != nil {
			return err
		}
		c.holders = append(c.holders, h)
		c.processes = append(c.processes, key)
		return nil
	}
	for chunk := range slices.Chunk(c.sessions, holderMaxLookup) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		in := placeholders(len(chunk))
		var keys []string
		err := eachRow(ctx, db, `SELECT DISTINCT process_key FROM access_approvals
			WHERE process_key <> '' AND session_id IN (`+in+`) ORDER BY process_key`, args, func(rows *sql.Rows) error {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			keys = append(keys, k)
			return nil
		})
		if err != nil {
			return fmt.Errorf("process holders of the conversation: %w", err)
		}
		var holders []string
		err = eachRow(ctx, db, `SELECT DISTINCT holder FROM access_moves
			WHERE from_session_id IN (`+in+`) OR to_session_id IN (`+in+`) ORDER BY holder`, append(args, args...),
			func(rows *sql.Rows) error {
				var k string
				if err := rows.Scan(&k); err != nil {
					return err
				}
				holders = append(holders, k)
				return nil
			})
		if err != nil {
			return fmt.Errorf("move holders of the conversation: %w", err)
		}
		for _, k := range keys {
			if err := add(k); err != nil {
				return err
			}
		}
		for _, key := range holders {
			h, err := HolderFromKey(key)
			if err != nil {
				continue // a holder that does not parse holds nothing
			}
			if err := add(h.ProcessKey()); err != nil {
				return err
			}
		}
	}
	slices.Sort(c.processes)
	return nil
}
