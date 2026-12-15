package store

// The message board's edge policy (plan family-fences-board-warrants, MB3;
// design note MB1 section 2, as G1 and R2 settled it): what a session working
// in one project may send to a session working in another. It is the one
// function beside the matrix every board surface asks (internal/mcp
// tools_board_edge.go): none of them judges a project or a fence itself.
//
// A message is a write of the sender's words into the recipient's context, so
// two tests decide it, and the stricter wins:
//
//   - instruction integrity, from the relation of the two homes
//     (FenceRelation): free text crosses no compartment's edge and enters no
//     fence from outside, even where the matrix would allow the write;
//   - confidentiality, from the sender's clearance: free text needs the
//     recipient's home to be cleared for everything the sender's conversation
//     holds (access.Grants.ClearedKind, kind board), the clearance rule
//     store.CanWrite applies to every other write.
//
// Typed messages (package internal/board) are the metadata class (R3): they
// carry no content, so the clearance never narrows them, and they cross a
// compartment's edge in one direction each, control in and status out.
//
// There is no owner edge (G1, M2 and M5): an agent in the owner's account is
// judged by its home's fence like any other, and the account never decides an
// edge.

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// BoardClass is what one board edge lets through.
type BoardClass string

// Board classes, from the widest to nothing.
const (
	// BoardClassFree lets text through, and both typed kinds.
	BoardClassFree BoardClass = "free"
	// BoardClassTyped lets both typed kinds through, and no text.
	BoardClassTyped BoardClass = "typed"
	// BoardClassControl lets control messages through, nothing else.
	BoardClassControl BoardClass = "control"
	// BoardClassStatus lets status messages through, nothing else.
	BoardClassStatus BoardClass = "status"
	// BoardClassNone lets nothing through.
	BoardClassNone BoardClass = "none"
)

// Allows reports whether c lets a message of type t through.
func (c BoardClass) Allows(t BoardMessageType) bool {
	switch c {
	case BoardClassFree:
		return t == BoardText || t == BoardControl || t == BoardStatus
	case BoardClassTyped:
		return t == BoardControl || t == BoardStatus
	case BoardClassControl:
		return t == BoardControl
	case BoardClassStatus:
		return t == BoardStatus
	}
	return false
}

// Meet is what both c and d let through: a channel post's class is the meet
// of its sender's edges to every member.
func (c BoardClass) Meet(d BoardClass) BoardClass {
	var out []BoardMessageType
	for _, t := range []BoardMessageType{BoardText, BoardControl, BoardStatus} {
		if c.Allows(t) && d.Allows(t) {
			out = append(out, t)
		}
	}
	switch {
	case len(out) == 3:
		return BoardClassFree
	case len(out) == 2 && out[0] == BoardControl:
		return BoardClassTyped
	case len(out) == 1 && out[0] == BoardControl:
		return BoardClassControl
	case len(out) == 1 && out[0] == BoardStatus:
		return BoardClassStatus
	}
	// Text alone, or text with one typed kind, is no class: no edge gives it,
	// and a meet of two classes cannot make it.
	return BoardClassNone
}

// BoardWhy says why an edge lets through less than free text.
type BoardWhy string

// Reasons.
const (
	// BoardWhyFree: nothing narrowed the edge.
	BoardWhyFree BoardWhy = ""
	// BoardWhyFence: the two work on opposite sides of a fence, and nothing
	// goes between them.
	BoardWhyFence BoardWhy = "fence"
	// BoardWhyCompartment: the edge is a compartment's, which takes control
	// messages in and lets status messages out.
	BoardWhyCompartment BoardWhy = "compartment"
	// BoardWhySealed: a side is sealed against the other, so text does not
	// cross.
	BoardWhySealed BoardWhy = "sealed"
	// BoardWhyHeld: the sender's conversation holds content the recipient's
	// home is not cleared for, so its text stays home.
	BoardWhyHeld BoardWhy = "held"
	// BoardWhyConversationEnded: the message names a board conversation that
	// does not carry it now -- ended, expired, not open, a session that is
	// not active or no longer works where the conversation was opened, or a
	// pair that is not its two sessions -- so nothing goes.
	BoardWhyConversationEnded BoardWhy = "conversation_ended"
	// BoardWhyConverse: the sender's conversation heard a converse
	// conversation (access.Grants.ConverseHeard), and nothing it sends goes
	// anywhere but that conversation's project -- not another session, not
	// a channel, not another conversation.
	BoardWhyConverse BoardWhy = "converse"
)

// BoardLeg names a message's leg inside a board conversation (plan
// dispatcher-hub, DA-T4; board_conversations.go): the conversation, the
// sender and recipient sessions, and the instant the leg is judged at. The
// zero BoardLeg is no conversation: the edge is the matrix's.
type BoardLeg struct {
	Conversation string
	From, To     string
	At           time.Time
}

// BoardEdgeResult is one edge's judgment.
type BoardEdgeResult struct {
	Class BoardClass
	// Why says why Class is narrower than free (BoardWhyFree when it is not).
	Why BoardWhy
	// Relation is how the two homes stand to each other (FenceRelation).
	Relation Relation
}

// BoardEdge judges what a session working in from may send to a session
// working in to (or into a channel homed in to), the sender's conversation
// holding what held says (store.SessionClearance; the request's own clearance
// too, when the post acts for another conversation's session). It reads the
// two homes' relation (FenceRelation's: it reads the same two fences, and
// their levels only to tell an open standalone project and a sealed side)
// and the open standing flows of kind board (StandingFlowCovers); of the
// request's View, which decided long before whether the recipient may be
// named at all, only whether to is a project the requesting account reads
// and never writes (access.ReadOnly, a restricted entry's open_read list):
// nothing of its goes there, whatever flow covers the pair. At a post the
// View is the sender's; at a delivery it is the recipient's, whose own home
// is never one it reads only, so that judgment is the matrix's alone.
//
//   - One unit (the same project, or plain members of one fenced family):
//     free text when the recipient's home is cleared for everything held,
//     else typed (a sender that holds a compartment's content, or any other
//     content the recipient's home is not cleared for, falls back to typed
//     messages).
//   - Into a compartment of the sender's family: control only. Out of one:
//     status only. Between two compartments: nothing.
//   - Two standalone open projects (the global scope among them): as one
//     unit.
//   - Anything else (a fenced family and anything outside it, two families,
//     a standalone fenced project and anything but itself): nothing, unless
//     an open standing flow of kind board covers the pair -- the family side
//     a plain member, the other side the flow's destination. Such a flow
//     opens the edge both ways: control into a compartment, status out of
//     one, both typed kinds otherwise, and free text only when neither side
//     is a compartment or sealed and the recipient's home is cleared for
//     everything held.
//
// A sender whose conversation heard a converse conversation
// (access.Grants.ConverseHeard: a restricted account's tab that talked with
// a project through its entry's converse list alone) sends nothing to any
// project but that one, whatever the relation or a conversation's leg says:
// not a session, not a channel, not another conversation.
//
// A message inside a board conversation (leg, the owner's opening of exactly
// two sessions) is judged by the conversation instead: free text both ways
// while it is live at leg.At -- open, before its end, leg's two sessions its
// two, both active, each still working in the home it was opened for (from
// and to) -- and nothing otherwise. The override is this pair's alone: every
// other edge of either session, a channel's included, takes the zero leg and
// is judged as above.
func BoardEdge(ctx context.Context, db *sql.DB, from, to string, leg BoardLeg, held ...access.Grants) (BoardEdgeResult, error) {
	f, t, err := fencePair(ctx, db, from, to)
	if err != nil {
		return BoardEdgeResult{}, fmt.Errorf("store.BoardEdge: %w", err)
	}
	rel := relationOf(f, t)
	out := BoardEdgeResult{Relation: rel}
	if access.ReadOnly(ctx, to) {
		// A project the sender's account reads only takes no message of its,
		// as it takes no write: a standing flow of kind board never opens it.
		out.Class, out.Why = BoardClassNone, BoardWhyFence
		return out, nil
	}
	for _, g := range held {
		if g.ConverseConfines(to) {
			out.Class, out.Why = BoardClassNone, BoardWhyConverse
			return out, nil
		}
	}
	if leg.Conversation != "" {
		open, err := boardLegOpen(ctx, db, leg, from, to)
		if err != nil {
			return BoardEdgeResult{}, fmt.Errorf("store.BoardEdge: %w", err)
		}
		out.Class, out.Why = BoardClassNone, BoardWhyConversationEnded
		if open {
			out.Class, out.Why = BoardClassFree, BoardWhyFree
		}
		return out, nil
	}
	switch rel {
	case RelationIntoCompartment:
		out.Class, out.Why = BoardClassControl, BoardWhyCompartment
		return out, nil
	case RelationOutOfCompartment:
		out.Class, out.Why = BoardClassStatus, BoardWhyCompartment
		return out, nil
	case RelationCompartmentToCompartment:
		out.Class, out.Why = BoardClassNone, BoardWhyFence
		return out, nil
	case RelationOutside:
		if f.Outer == core.IsolationOpen && t.Outer == core.IsolationOpen {
			break // two open standalone projects: as one unit
		}
		covered, err := boardFlowCovers(ctx, db, f, t)
		if err != nil {
			return BoardEdgeResult{}, fmt.Errorf("store.BoardEdge: %w", err)
		}
		if !covered {
			out.Class, out.Why = BoardClassNone, BoardWhyFence
			return out, nil
		}
		switch {
		case t.Compartment:
			out.Class, out.Why = BoardClassControl, BoardWhyCompartment
			return out, nil
		case f.Compartment:
			out.Class, out.Why = BoardClassStatus, BoardWhyCompartment
			return out, nil
		case f.Facing(t) == core.IsolationSealed || t.Facing(f) == core.IsolationSealed:
			out.Class, out.Why = BoardClassTyped, BoardWhySealed
			return out, nil
		}
	}
	for _, g := range held {
		if !g.ClearedKind(to, access.FlowKindBoard) {
			out.Class, out.Why = BoardClassTyped, BoardWhyHeld
			return out, nil
		}
	}
	out.Class = BoardClassFree
	return out, nil
}

// boardLegOpen reports whether leg's conversation carries a message from a
// session working in from to one working in to at leg.At: live
// (boardConversationLiveQ) and each side in the home the conversation was
// opened for.
func boardLegOpen(ctx context.Context, db *sql.DB, leg BoardLeg, from, to string) (bool, error) {
	c, live, err := BoardConversationLive(ctx, db, leg.Conversation, leg.From, leg.To, leg.At)
	if err != nil || !live {
		return false, err
	}
	sender, _ := c.Other(leg.To)
	recipient, _ := c.Other(leg.From)
	return sender.Home == from && recipient.Home == to, nil
}

// BoardDirectSide is one end of a board_direct pair: the project its session
// works in ("" the global scope, or a session that was not found) and the
// account that started it (core.Session.Account: "" the owner's, a restricted
// account's label otherwise).
type BoardDirectSide struct {
	Home, Account string
}

// BoardDirectUnit reports whether a session at from may address, on the
// board, a session of another account at to, under a family-shaped restricted
// entry's board_direct (plan dispatcher-hub, DA-T5, with the DA-T7a B2 fix),
// when all of these hold now:
//
//   - both homes are plain members of one fenced family;
//   - that family is the board_direct family of one of the two accounts'
//     entries (access.AccountBoardDirectFamily);
//   - each account's own rule reaches both homes
//     (access.AccountReachesPlainMembers): a restricted account's entry is
//     that family's and excludes neither, so neither side's entry is widened
//     by the other's board_direct.
//
// It decides addressing only: what the message may be is BoardEdge's, judged
// after it and again at delivery. The sender's View judges the recipient's
// home besides (the tool's access.Visible), as with any session it names. An
// empty home is no plain member, so the answer is false; the fences are read
// all the same, so a name that matches nothing costs what one outside the
// unit does.
func BoardDirectUnit(ctx context.Context, db *sql.DB, from, to BoardDirectSide) (bool, error) {
	f, t, err := fencePair(ctx, db, from.Home, to.Home)
	if err != nil {
		return false, fmt.Errorf("store.BoardDirectUnit: %w", err)
	}
	if !f.Plain() || !t.Plain() || f.Family != t.Family {
		return false, nil
	}
	family := f.Family
	opted := false
	for _, account := range []string{from.Account, to.Account} {
		if fam, ok := access.AccountBoardDirectFamily(ctx, account); ok && fam == family {
			opted = true
		}
	}
	return opted && access.AccountReachesPlainMembers(ctx, from.Account, family, from.Home, to.Home) &&
		access.AccountReachesPlainMembers(ctx, to.Account, family, from.Home, to.Home), nil
}

// boardFlowCovers reports whether an open standing flow of kind board covers
// the pair f, t: one side a plain member of a fenced family, the other the
// destination of that family's flow.
func boardFlowCovers(ctx context.Context, q rowQuerier, f, t Fence) (bool, error) {
	if f.Plain() {
		ok, err := standingFlowCovers(ctx, q, f.Family, t.Project, access.FlowKindBoard)
		if err != nil || ok {
			return ok, err
		}
	}
	if t.Plain() {
		return standingFlowCovers(ctx, q, t.Family, f.Project, access.FlowKindBoard)
	}
	return false, nil
}

// Board positions, as a message's record keeps its sender's (BoardPosition).
const (
	BoardPositionOpen        = "open"
	BoardPositionPlain       = "plain:"       // + the family
	BoardPositionCompartment = "compartment:" // + the project
	BoardPositionStandalone  = "standalone:"  // + the project
	BoardPositionMixed       = "mixed"
)

// BoardPosition is where a session working in home sits in the fences, its
// conversation holding what held says, for a message's record
// (BoardSender.Position): "open", "plain:<family>", "compartment:<project>",
// "standalone:<project>", or "mixed" when it holds content its own home is
// not cleared for (it then sends no text anywhere). It decides nothing:
// BoardEdge does.
func BoardPosition(ctx context.Context, db *sql.DB, home string, held ...access.Grants) (string, error) {
	f, err := fenceOfTx(ctx, db, home)
	if err != nil {
		return "", fmt.Errorf("store.BoardPosition: %w", err)
	}
	for _, g := range held {
		if !g.ClearedKind(home, access.FlowKindBoard) {
			return BoardPositionMixed, nil
		}
	}
	switch {
	case f.Plain():
		return BoardPositionPlain + f.Family, nil
	case f.Compartment:
		return BoardPositionCompartment + f.Project, nil
	case f.Outer.FencesOutbound():
		return BoardPositionStandalone + f.Project, nil
	}
	return BoardPositionOpen, nil
}
