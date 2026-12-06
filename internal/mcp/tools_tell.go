package mcp

// session_tell (the tell optional feature, features.Tell): one session points
// another live session at a note it left there. The note carries the message
// and, in time, the answer; the tell is only the pointer, recorded as a claim
// notice (store.RecordTell) that the recipient's next prompt or Seamless tool
// call carries once (claimNoticeMiddleware here, the hooks there). The notice
// names the note, its project and when, and the sender only where the
// recipient may see it -- never a word of the note.
//
// Each rule refuses in a sentence of its own, and none quotes the note:
//
//  1. the sender reads the note, as a notes_read by id would (a restricted
//     account's unreachable note is no note at all, hiddenByID);
//  2. the recipient resolves as a session= handle does (sessionByRef): a
//     session belongs to the account that started it, so a restricted
//     account tells only its own sessions and the owner none of a restricted
//     account's (access.SessionAccountRefusal); and it is active;
//  3. a tell writes into the recipient's project -- the pointer and the
//     sender's name land in its next context -- so the sender passes the
//     write fence into that project, and a fenced conversation cannot signal
//     out through tells;
//  4. the recipient's project may read the note's (store.CanRead);
//  5. at most store.TellCap tells wait for one recipient.
//
// A tell files no access request: it reads nothing for the sender, and a
// pointer is no reason to ask the owner for a project.

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// sessionTellToolName is the tool's name, the one features.Tell owns.
const sessionTellToolName = "session_tell"

func sessionTellTool() mcp.Tool {
	return mcp.NewTool(sessionTellToolName, hintAdd(),
		mcp.WithDescription("Tell another live session about a note you left for it. Use it when the message should stay "+
			"on record, or the session runs in another client or on another computer; a session your own client can "+
			"message directly, and that needs the message now, is reached sooner that way. Write the message in a note first "+
			"(notes_create, or a note you both can read), then name the session (to) and the note (note). The session is "+
			"told once, at its next prompt or Seamless tool call -- an idle session at its next prompt, and one waiting with "+
			"`seam task wait` when its wait wakes on the notice -- with the note's id "+
			"and project and, where it may see it, your session's name; never the note's text, which it reads with "+
			"notes_read and answers in. Refused, each in its own words: a note you cannot read; a session that is not "+
			"found, not active, or another account's; a session whose project you may not write into, or whose project "+
			fmt.Sprintf("may not read the note's; and a session with %d tells already waiting.", store.TellCap)),
		mcp.WithString("to", mcp.Required(), mcp.Description("the session to tell: its name -- the cc/<id> or cx/<id> "+
			"on its briefing's 'Seam session' line, or a sess/... name -- or its session ULID")),
		mcp.WithString("note", mcp.Required(), mcp.Description("the id (ULID) of the note your message is in")),
	)
}

func (s *Server) handleSessionTell(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = sessionTellToolName
	to, noteID := argString(req, "to"), argString(req, "note")
	switch {
	case to == "":
		return errResult(tool, errors.New("to is required: the session to tell, by name (cc/<id>, cx/<id>, sess/...) or ULID"))
	case noteID == "":
		return errResult(tool, errors.New("note is required: the id of the note your message is in -- write it first with notes_create"))
	}
	// A tell reads nothing for its sender: no refusal below files a request.
	ctx = access.WithLockRequester(ctx, nil)
	// The sender is the session this call acts as. One that cannot be told
	// from another agent's (errAmbiguousActor) is no sender: the tell goes,
	// naming none, rather than naming a guess.
	sender, _, err := s.resolveActor(ctx, req)
	if err != nil && !errors.Is(err, errAmbiguousActor) {
		return errResult(tool, err)
	}
	note, err := s.tellNote(ctx, noteID)
	if err != nil {
		return errResult(tool, err)
	}
	recipient, err := s.tellRecipient(ctx, to)
	if err != nil {
		return errResult(tool, err)
	}
	readable, err := s.tellReadable(ctx, recipient.ProjectSlug, note.Project)
	if err != nil {
		return errResult(tool, err)
	}
	if !readable {
		return errResult(tool, fmt.Errorf("session %s works in %s, which may not read %s, where note %s is: "+
			"leave the message in a note it can read", to, projectWords(recipient.ProjectSlug), projectWords(note.Project), note.ID))
	}
	n, err := store.RecordTell(ctx, s.cfg.DB, store.Tell{To: recipient.ID, From: sender, NoteID: note.ID,
		Project: note.Project, At: s.now()})
	if errors.Is(err, store.ErrTellCap) {
		return errResult(tool, fmt.Errorf("session %s already has %d tells waiting: add to a note it was told about, "+
			"or tell it again once it has read them", to, store.TellCap))
	}
	if err != nil {
		return errResult(tool, err)
	}
	s.record(ctx, core.EventSessionTold, sender, note.Project, note.ID, map[string]any{"to_session": recipient.ID})
	return jsonResult(map[string]any{
		"status": "told", "to": cmp.Or(recipient.Name, recipient.ID), "to_session_id": recipient.ID, "note": note.ID,
		"told_at":  n.LostAt,
		"delivery": "once, at its next prompt or Seamless tool call; its answer goes in the note",
	})
}

// tellNote is the note a tell points at, when the sender may read it (rule
// 1): the index row only, since a tell reads no word of it. A restricted
// account's unreachable note answers as a missing one.
func (s *Server) tellNote(ctx context.Context, id string) (core.Note, error) {
	note, ok, err := store.NoteByID(ctx, s.cfg.DB, id)
	if err != nil {
		return core.Note{}, err
	}
	if !ok || hiddenByID(ctx, note.Project) {
		return core.Note{}, fmt.Errorf("no note with id %q: write the message in a note first (notes_create), then tell its id", id)
	}
	if err := s.fenceReadNoAsk(ctx, note.Project); err != nil {
		return core.Note{}, fmt.Errorf("a tell points only at a note you can read, and note %s is not one: %w", id, err)
	}
	return note, nil
}

// tellRecipient is the session a tell is for (rules 2 and 3): found as a
// session= handle finds one, active, and in a project the sender may write
// into.
func (s *Server) tellRecipient(ctx context.Context, ref string) (core.Session, error) {
	sess, ok, err := sessionByRef(ctx, s.cfg.DB, ref)
	if err != nil {
		var refusal *access.RefusalError
		if errors.As(err, &refusal) {
			return core.Session{}, fmt.Errorf("a tell stays inside the account that started both sessions: %w", err)
		}
		return core.Session{}, err
	}
	if !ok {
		return core.Session{}, fmt.Errorf("no session %q to tell: to takes a session's name (cc/<id>, cx/<id>, sess/...) "+
			"or its ULID", ref)
	}
	if sess.Status != core.SessionActive {
		return core.Session{}, fmt.Errorf("session %s is %s, not active: a tell reaches only a live session -- "+
			"leave the message in the note, where its next reader finds it", ref, sess.Status)
	}
	if err := s.fenceWriteQuiet(ctx, sess.ProjectSlug); err != nil {
		s.noteRefusal(ctx, err, sess.ProjectSlug)
		return core.Session{}, fmt.Errorf("a tell writes into the told session's project, and this session may not "+
			"write into %s: %w", projectWords(sess.ProjectSlug), err)
	}
	return sess, nil
}

// tellReadable is rule 4: whether a session working in recipient may read a
// note in project, judged project to project. The sender's read grants
// (isolation.requests) are its own conversation's, not the recipient's, so
// they are set aside: a grant holder cannot hand a pointer into the project
// it was granted to a session that holds no grant. Under the other rules this
// is defense in depth -- a sender that reads the note and may write into the
// recipient's project leaves no other way for it to fail.
func (s *Server) tellReadable(ctx context.Context, recipient, project string) (bool, error) {
	return store.CanRead(access.WithGrants(ctx, access.Grants{}), s.cfg.DB, recipient, project)
}
