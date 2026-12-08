package mcp

// The board's typed messages at the tool surface (plan
// family-fences-board-warrants, MB3): board_post's type and fields, validated
// strictly by package internal/board, and the ids a typed message names
// checked against what the sender may see.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/board"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// boardTypes are board_post's types, text the default.
var boardTypes = []string{string(store.BoardText), string(store.BoardControl), string(store.BoardStatus)}

// boardContent is what a post says: its type, its schema and its body (the
// text, or a typed message's canonical form), and a typed message as parsed.
type boardContent struct {
	typ        store.BoardMessageType
	schema     string
	body       string
	needsOwner bool
	typed      *board.Message
}

// boardContentOf reads board_post's type, text and fields: text for a text
// message (the default), fields for a typed one, never both. Its size is the
// board's limits' to judge (boardSizeRefusal), once the sender is known.
func boardContentOf(req mcp.CallToolRequest) (boardContent, error) {
	typ, text, fields := argString(req, "type"), argRaw(req, "text"), argObject(req, "fields")
	hasFields := argPresent(req, "fields")
	switch typ {
	case "", string(store.BoardText):
		switch {
		case hasFields:
			return boardContent{}, errors.New("fields are a typed message's: pass type=control or type=status with " +
				"them, or send text alone")
		case strings.TrimSpace(text) == "":
			return boardContent{}, errors.New("text is required: the message (or type=control or type=status with fields)")
		}
		return boardContent{typ: store.BoardText, body: text}, nil
	case string(store.BoardControl), string(store.BoardStatus):
		kind := board.Kind(typ)
		switch {
		case text != "":
			return boardContent{}, fmt.Errorf("a %s message carries no text, only its fields: put words in a note "+
				"and point at it in refs", typ)
		case !hasFields:
			return boardContent{}, fmt.Errorf("type=%s takes fields: %s", typ, boardFieldsExample(kind))
		}
		m, err := board.Parse(kind, fields)
		if err != nil {
			return boardContent{}, errors.New(strings.TrimPrefix(err.Error(), board.ErrInvalid.Error()+": "))
		}
		return boardContent{typ: store.BoardMessageType(typ), schema: m.Schema, body: m.Body, needsOwner: m.NeedsOwner,
			typed: &m}, nil
	}
	return boardContent{}, fmt.Errorf("unknown type %q: one of %s", typ, strings.Join(boardTypes, ", "))
}

// boardFieldsExample is one valid fields object of kind, for a refusal.
func boardFieldsExample(kind board.Kind) string {
	if kind == board.KindControl {
		return `{"verb":"pause","reason":"owner_request"} (` + board.SchemaControl + " verbs: " +
			strings.Join(board.ControlVerbs, ", ") + ")"
	}
	return `{"state":"blocked","reason":"needs_decision","needs_owner":true} (` + board.SchemaStatus +
		": state, reason, task, ids, needs_owner)"
}

// boardTypedIDs checks the ids a typed message names: each names an item that
// exists and whose metadata the sender may read (store.CanReadMeta, the
// metadata class: a plain member names its compartments' tasks). One it may
// not see answers exactly as one that does not exist.
func (s *Server) boardTypedIDs(ctx context.Context, sender core.Session, c boardContent) error {
	m := c.typed
	if m == nil {
		return nil
	}
	if m.Task != "" {
		ok, err := s.boardMetaVisible(ctx, sender, m.Task, true)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s's task (%s) names no task this session can see", boardSchemaName(m), m.Task)
		}
	}
	if m.Warrant != "" {
		ok, err := s.boardWarrantVisible(ctx, sender, m.Warrant)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s's warrant (%s) names no warrant this session can see", boardSchemaName(m), m.Warrant)
		}
	}
	for i, id := range m.IDs {
		ok, err := s.boardMetaVisible(ctx, sender, id, false)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s's ids[%d] (%s) names no task, note, memory or message this session can see",
				boardSchemaName(m), i, id)
		}
	}
	return nil
}

func boardSchemaName(m *board.Message) string {
	if m.Verb != "" {
		return m.Schema + " " + m.Verb
	}
	return m.Schema
}

// boardMetaVisible reports whether id names a task (or, unless taskOnly, a
// note, a memory or a message) whose metadata sender may read: an item in a
// project store.CanReadMeta lets it read, or a message it sent or received.
func (s *Server) boardMetaVisible(ctx context.Context, sender core.Session, id string, taskOnly bool) (bool, error) {
	project, found, err := s.boardItemProject(ctx, id, taskOnly)
	if err != nil {
		return false, err
	}
	if !found {
		if taskOnly {
			return false, nil
		}
		_, err := s.boardVisibleMessage(ctx, sender.ID, id)
		return err == nil, nil
	}
	if hiddenByID(ctx, project) {
		return false, nil
	}
	return store.CanReadMeta(ctx, s.cfg.DB, sender.ProjectSlug, project)
}

// boardWarrantVisible reports whether id names a warrant sender may see, as
// warrant_list shows one to a requester: filed by this call's own principal
// (access.RequesterName: a restricted account, or the owner's account for
// the owner's agents), from a project whose metadata sender may read and
// this connection is not kept from. Any other warrant, and one that does not
// exist, answer alike. Warrants exist only under peer_auth with the warrants
// feature on; without them no id names one.
func (s *Server) boardWarrantVisible(ctx context.Context, sender core.Session, id string) (bool, error) {
	w, found, err := store.WarrantByID(ctx, s.cfg.DB, id)
	if err != nil || !found {
		return false, err
	}
	if who := access.RequesterName(ctx); who == "" || w.RequesterAccount != who {
		return false, nil
	}
	if hiddenByID(ctx, w.Project) || access.Locked(ctx, w.Project) {
		return false, nil
	}
	return store.CanReadMeta(ctx, s.cfg.DB, sender.ProjectSlug, w.Project)
}

// boardItemProject is the project of the task (or, unless taskOnly, the note
// or memory) with id.
func (s *Server) boardItemProject(ctx context.Context, id string, taskOnly bool) (string, bool, error) {
	if taskOnly {
		task, err := store.TaskByID(ctx, s.cfg.DB, id)
		switch {
		case err == nil:
			return task.ProjectSlug, true, nil
		case errors.Is(err, store.ErrTaskNotFound):
			return "", false, nil
		}
		return "", false, err
	}
	project, found, err := s.boardRefProject(ctx, id)
	if err != nil || found {
		return project, found, err
	}
	mem, found, err := store.MemoryByID(ctx, s.cfg.DB, id)
	if err != nil || !found {
		return "", false, err
	}
	return mem.Project, true, nil
}
