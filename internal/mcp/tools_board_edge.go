package mcp

// The board's edge: what may go from one session to another, or into a
// channel. Every board surface asks boardEdge and shows its refusal; none of
// them judges a project or a fence itself, so the policy has one place to
// change.
//
// PLACEHOLDER, fail closed. The edge policy (plan
// family-fences-board-warrants, MB3) replaces boardEdge's body with the
// fence-derived table: store.FenceRelation plus the sender's clearance,
// judged against the recipient's home and label (a session's loaded by
// session), with the typed classes (control into a compartment, status out of
// one). Until then free text goes only between sessions whose home is the
// same project, the sender passing the write fence into it, and everything
// else is refused: the global scope, another project, any other account's
// project.

import (
	"context"
	"errors"
	"fmt"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// boardClass is what an edge lets through. The edge policy adds the typed
// classes (control, status) beside these two.
type boardClass string

const (
	// boardNone lets nothing through.
	boardNone boardClass = "none"
	// boardFree lets text through (and, once they exist, both typed kinds).
	boardFree boardClass = "free"
)

// boardParty is the receiving end of an edge: a session (its home is its
// project), or a channel's home (session zero).
type boardParty struct {
	session core.Session
	home    string
}

// errBoardOtherProject is the placeholder's refusal. It never says what the
// other side's project is or whether it is fenced, only that the board does
// not cross projects yet.
var errBoardOtherProject = errors.New("in this version the board carries messages only between sessions working in " +
	"the same project: leave the message in a note or a task the other side can read")

// boardEdge decides what may go from sender into to. When nothing may, the
// class is boardNone and refusal says why, in words the sender may read (it
// names no project the sender cannot see). The sender is the session the call
// acts as, so the write fence it is held to is this call's conversation's. It
// records nothing: a surface that refuses a call on it passes the refusal to
// noteRefusal, and a listing that only asks does not.
func (s *Server) boardEdge(ctx context.Context, sender core.Session, to boardParty) (class boardClass, refusal error) {
	if sender.ProjectSlug == "" || sender.ProjectSlug != to.home {
		return boardNone, errBoardOtherProject
	}
	// A message is a write of the sender's words into the recipient's
	// context: the conversation must be cleared to write there.
	if err := s.fenceWriteQuiet(ctx, to.home); err != nil {
		return boardNone, fmt.Errorf("this session may not write into %s: %w", projectWords(to.home), err)
	}
	return boardFree, nil
}

// boardChannelEdge is what sender may post to channel ch with members: the
// meet of its edges into the channel's home and to every other member who is
// a live session. A post goes to all of them or to none, so one refused edge
// refuses the channel whole (never a partial delivery, which would tell the
// sender which members sit behind a fence): the class is then boardNone and
// refusal the first edge's reason. It answers how many members would be
// handed the post; err is a failure to judge at all.
func (s *Server) boardChannelEdge(ctx context.Context, sender core.Session, ch store.BoardChannel,
	members []store.BoardMember) (class boardClass, recipients int, refusal, err error) {
	if _, refusal := s.boardEdge(ctx, sender, boardParty{home: ch.HomeProject}); refusal != nil {
		return boardNone, 0, refusal, nil
	}
	for _, m := range members {
		if m.SessionID == sender.ID {
			continue
		}
		sess, found, err := store.SessionByID(ctx, s.cfg.DB, m.SessionID)
		if err != nil {
			return boardNone, 0, nil, err
		}
		if !found || sess.Status != core.SessionActive {
			continue
		}
		if _, refusal := s.boardEdge(ctx, sender, boardParty{session: sess, home: sess.ProjectSlug}); refusal != nil {
			return boardNone, 0, refusal, nil
		}
		recipients++
	}
	return boardFree, recipients, nil, nil
}
