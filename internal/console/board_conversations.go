package console

// Board conversations on the console (plan dispatcher-hub, DA-T4): the Board
// screen lists them (bdFences), and each has a page of its own,
// /console/board/conversations/{id}, where the owner decides a request and
// closes an open one. Nothing here posts a message: the board stays the
// agents' channel, read-only to the owner but for these decisions.
//
// Every decision is the owner's own: opening and closing take a passkey over
// the exact choices (the approval service's hash-bound ceremony,
// approval.HashConversationOpen and HashConversationClose), from the browser
// the owner signs in to the console with; a denial only ever closes, and
// takes the owner's hands (ownerHands: no agent's process, no paired
// device). The owner's terminal opens one too (seam approve C-XXXX, which
// reads this page's JSON). No agent, restricted account or in-session dialog
// decides one.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// boardConversationsPath is where a conversation's page lives.
const boardConversationsPath = "/console/board/conversations/"

// conversationApprover is the approval service's board conversation half,
// which *approval.Service provides.
type conversationApprover interface {
	hashApprover
	ResolveConversation(ctx context.Context, ref string) (store.BoardConversation, error)
	ConversationFacts(ctx context.Context, id string) (approval.ConversationFacts, error)
	ConversationOpenHash(ctx context.Context, id, counterpart, duration string, release bool) (string, error)
	ApproveConversation(ctx context.Context, d approval.ConversationDecision) (store.BoardConversation, error)
	DenyConversation(ctx context.Context, id, by string) (store.BoardConversation, error)
	CloseConversation(ctx context.Context, id, proof, ceremony string, assertion []byte) (store.BoardConversation, error)
}

// conversations is the conversation approver this console has, false
// without one (peer_auth off).
func (s *Service) conversations() (conversationApprover, bool) {
	if s.cfg.Approvals == nil {
		return nil, false
	}
	c, ok := s.cfg.Approvals.(conversationApprover)
	return c, ok
}

// bdFence is one board conversation as the Board screen lists it.
type bdFence struct {
	ID      string `json:"id"`
	Short   string `json:"short_id"`
	State   string `json:"state"`
	Project string `json:"project"`
	// Requester and Counterpart name each side, Account its restricted
	// account ("" for the owner's), Home where it works.
	Requester          string    `json:"requester"`
	RequesterAccount   string    `json:"requester_account,omitempty"`
	RequesterHome      string    `json:"requester_home"`
	Counterpart        string    `json:"counterpart,omitempty"`
	CounterpartAccount string    `json:"counterpart_account,omitempty"`
	At                 time.Time `json:"at"`
	Until              time.Time `json:"until,omitzero"`
	EndReason          string    `json:"end_reason,omitempty"`
	Messages           int       `json:"messages"`
	Bytes              int       `json:"bytes"`
	Release            bool      `json:"release,omitempty"`
	Href               string    `json:"href"`
}

// bdFencesShown is how many conversations the Board screen lists.
const bdFencesShown = 50

// bdFencesOf lists the board conversations for the Board screen, the live
// ones (waiting or open) first, then newest first, through the request's
// handle (a conversation touching a project locked to this browser is absent
// from the read itself).
func (s *Service) bdFencesOf(ctx context.Context, names *bdNames, now time.Time) ([]bdFence, error) {
	return s.bdFencesWhere(ctx, names, now, bdFencesShown, "")
}

// bdFencesWhere is bdFencesOf for at most limit conversations in state at
// now ("" for any): with a state, every conversation the store keeps is
// read and judged at now, since a waiting request past its deadline reads
// as lapsed and an open one past its end as ended.
func (s *Service) bdFencesWhere(ctx context.Context, names *bdNames, now time.Time, limit int, state string) ([]bdFence, error) {
	if _, ok := s.conversations(); !ok {
		return nil, nil
	}
	read := limit
	if state != "" {
		read = 0 // the store's own cap
	}
	rows, err := store.ListBoardConversations(ctx, s.db(ctx), read)
	if err != nil {
		return nil, err
	}
	out := make([]bdFence, 0, min(len(rows), limit))
	for _, c := range rows {
		if len(out) == limit {
			break
		}
		if state != "" && c.StateAt(now) != state {
			continue
		}
		f := bdFence{ID: c.ID, Short: c.Short(), State: c.StateAt(now), Project: c.Project,
			Requester: sessionLabel(names.session(c.Requester.Session)), RequesterAccount: c.Requester.Account,
			RequesterHome: c.Requester.Home, At: c.RequestedAt, Until: c.RequestExpiresAt, EndReason: c.EndReason,
			Messages: c.Messages, Bytes: c.Bytes, Release: c.Release, Href: boardConversationsPath + c.ID}
		if c.Counterpart.Session != "" {
			f.Counterpart = sessionLabel(names.session(c.Counterpart.Session))
			f.CounterpartAccount = c.Counterpart.Account
		}
		if !c.OpenedAt.IsZero() {
			f.At, f.Until = c.OpenedAt, c.ExpiresAt
		}
		if !c.EndedAt.IsZero() {
			f.Until = c.EndedAt
		}
		out = append(out, f)
	}
	return out, nil
}

// bdFencesListed bounds the list route's answer (?limit=).
const bdFencesListed = 500

// boardConversationsList is the list route's JSON: the Board screen's
// conversations, as it lists them.
type boardConversationsList struct {
	Conversations []bdFence `json:"conversations"`
}

// boardConversationList is GET /console/board/conversations: the Board
// screen's conversations as JSON, the live ones (waiting or open) first, then
// newest first -- what seam board conversations prints and seam approve
// --watch polls. ?state= keeps one state as it reads now (requested, open,
// ended, denied or lapsed), and ?limit= takes up to bdFencesListed (default
// the Board screen's bdFencesShown). Read-only, through the request's handle
// as the Board screen reads, so any caller gets the answer the console would
// give it. A browser is sent to the Board screen, which lists them.
func (s *Service) boardConversationList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.conversations(); !ok {
		s.notFound(w, r, "board conversations need peer_auth")
		return
	}
	if !wantsJSON(r) {
		http.Redirect(w, r, "/console/board", http.StatusSeeOther)
		return
	}
	q := r.URL.Query()
	state := strings.TrimSpace(q.Get("state"))
	if state != "" && !slices.Contains(store.BoardConversationStates, state) {
		s.badRequest(w, r, "state must be one of "+strings.Join(store.BoardConversationStates, ", "))
		return
	}
	limit := bdFencesShown
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > bdFencesListed {
			s.badRequest(w, r, fmt.Sprintf("limit must be a number from 1 to %d", bdFencesListed))
			return
		}
		limit = n
	}
	ctx := r.Context()
	names := &bdNames{ctx: ctx, db: s.db(ctx), sessions: map[string]core.Session{}, channels: map[string]store.BoardChannel{}}
	list, err := s.bdFencesWhere(ctx, names, time.Now(), limit, state)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, boardConversationsList{Conversations: list})
}

// bcPageData is a conversation's page.
type bcPageData struct {
	F approval.ConversationFacts
	// Requested and Open say what the owner may do: decide it, or close it.
	Requested, Open bool
	Ready           passkeyReady
	Choices         []durationChoice
	Selected        string
	CapNote         string
	Action          string
	// Terminal is the owner's terminal command for it.
	Terminal string
	// PhoneReady says a paired phone can open it (approval.Service.Ways).
	PhoneReady bool
}

// boardConversationOne is the JSON seam approve reads: the facts, the
// passkey page and how to reach the terminal commit.
type boardConversationOne struct {
	Conversation approval.ConversationFacts `json:"conversation"`
	Page         string                     `json:"page,omitempty"`
	Terminal     *TerminalApprover          `json:"terminal,omitempty"`
}

// boardConversationOf resolves the {id} of a conversation route, answering
// 404 for one that does not exist or that this browser may not see.
func (s *Service) boardConversationOf(w http.ResponseWriter, r *http.Request) (conversationApprover, store.BoardConversation, bool) {
	conv, ok := s.conversations()
	if !ok {
		s.notFound(w, r, "board conversations need peer_auth")
		return nil, store.BoardConversation{}, false
	}
	c, err := conv.ResolveConversation(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrBoardConversationNotFound) || errors.Is(err, store.ErrBoardConversationInvalid) {
		s.notFound(w, r, "no such board conversation")
		return nil, store.BoardConversation{}, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, store.BoardConversation{}, false
	}
	// Through the request's handle: a conversation touching a project locked
	// to this browser is absent, as on the Board screen.
	if _, err := store.BoardConversationByID(r.Context(), s.db(r.Context()), c.ID); err != nil {
		s.notFound(w, r, "no such board conversation")
		return nil, store.BoardConversation{}, false
	}
	return conv, c, true
}

// boardConversationPage is GET /console/board/conversations/{id}.
func (s *Service) boardConversationPage(w http.ResponseWriter, r *http.Request) {
	conv, c, ok := s.boardConversationOf(w, r)
	if !ok {
		return
	}
	f, err := conv.ConversationFacts(r.Context(), c.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	page := ""
	if s.cfg.Approvals.PasskeysOn() {
		if origins := s.cfg.Approvals.Origins(); len(origins) > 0 {
			page = origins[0] + boardConversationsPath + c.ID
		}
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, boardConversationOne{Conversation: f, Page: page, Terminal: s.cfg.Terminal})
		return
	}
	ready, err := s.passkeyReadyFor(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := bcPageData{F: f, Requested: f.State == store.BoardConversationRequested,
		Open: f.State == store.BoardConversationOpen, Ready: ready, Choices: durationChoicesOf(f.Durations, f.MaxLease),
		CapNote: axCapNote(f.MaxLease), Action: boardConversationsPath + c.ID, Terminal: "seam approve " + f.Short}
	d.PhoneReady = d.Requested && s.cfg.Approvals.Ways(r.Context(), c.ID).Phone
	d.Selected = f.Default
	if d.Selected == "" {
		d.Selected = f.Duration
	}
	if offered := axOfferedDuration(d.Selected, d.Choices); offered.Value != "" {
		d.Selected = offered.Value
	}
	s.render(w, r, "board_conversation", pageData{Title: "Conversation " + f.Short, Active: "board", Data: d})
}

// bcChoice is the owner's choice on an open form: the session picked, the
// duration and the release.
type bcChoice struct {
	counterpart, duration string
	release               bool
}

// The release is the checkbox's own value: anything else, or nothing, is no
// release, and the hash the passkey signs binds whichever it was.
func bcChoiceOf(r *http.Request) bcChoice {
	return bcChoice{counterpart: strings.TrimSpace(r.PostForm.Get("session")),
		duration: strings.TrimSpace(r.PostForm.Get("for")), release: r.PostForm.Get("release") == "true"}
}

// bcCeremony reads what the passkey routes share: the conversation approver
// with its ceremony, a browser's request, and the conversation. It answers
// and reports false when the request cannot go on.
func (s *Service) bcCeremony(w http.ResponseWriter, r *http.Request) (conversationApprover, store.BoardConversation, bool) {
	// The ceremony routes answer JSON whatever the request accepts.
	r.Header.Set("Accept", "application/json")
	conv, c, ok := s.boardConversationOf(w, r)
	if !ok {
		return nil, store.BoardConversation{}, false
	}
	if !s.cfg.Approvals.PasskeysOn() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "passkeys are not configured on this daemon: open it with seam approve " + c.Short() + " in a terminal of your own"})
		return nil, store.BoardConversation{}, false
	}
	if s.classify(r) != credCookie {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "opening or closing a conversation needs your passkey: open its page in the browser you sign in to the console with"})
		return nil, store.BoardConversation{}, false
	}
	return conv, c, true
}

// bcFactsShown refuses, answering it, a decision whose page showed other
// facts than c's now: the page posts the digest it rendered
// (approval.ConversationFacts.Digest), and a request whose reason the
// requester filled in after the page rendered -- or any other fact the
// digest covers -- no longer matches it (DA-T7b C6), as the access-request
// pages' digest does not. The open hash the passkey signs is the row's at
// Begin, so this is the one check that ties it to what the owner read.
func (s *Service) bcFactsShown(w http.ResponseWriter, r *http.Request, c store.BoardConversation) bool {
	digest, err := approval.ConversationDigest(c)
	if err != nil {
		s.serverError(w, r, err)
		return false
	}
	if shown := r.PostForm.Get("digest"); shown == "" || shown != digest {
		s.bcError(w, r, store.ErrBoardConversationChanged)
		return false
	}
	return true
}

// boardConversationOpenBegin starts the passkey ceremony over the open hash
// of the choices posted, on the facts the page showed (bcFactsShown): POST
// /console/board/conversations/{id}/open/begin.
func (s *Service) boardConversationOpenBegin(w http.ResponseWriter, r *http.Request) {
	conv, c, ok := s.bcCeremony(w, r)
	if !ok || !s.bcFactsShown(w, r, c) {
		return
	}
	ch := bcChoiceOf(r)
	hash, err := conv.ConversationOpenHash(r.Context(), c.ID, ch.counterpart, ch.duration, ch.release)
	if err != nil {
		s.bcError(w, r, err)
		return
	}
	begun, err := conv.BeginHashApproval(r.Context(), approval.HashConversationOpen, hash)
	if err != nil {
		s.hashCeremonyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": begun.ID, "options": begun.Options, "hash": hash})
}

// boardConversationOpenFinish verifies the passkey's assertion over the open
// hash and opens the conversation, on the facts the page showed: POST
// .../open/finish.
func (s *Service) boardConversationOpenFinish(w http.ResponseWriter, r *http.Request) {
	conv, c, ok := s.bcCeremony(w, r)
	if !ok || !s.bcFactsShown(w, r, c) {
		return
	}
	ch := bcChoiceOf(r)
	hash, err := conv.ConversationOpenHash(r.Context(), c.ID, ch.counterpart, ch.duration, ch.release)
	if err != nil {
		s.bcError(w, r, err)
		return
	}
	opened, err := conv.ApproveConversation(r.Context(), approval.ConversationDecision{ID: c.ID,
		Counterpart: ch.counterpart, Duration: ch.duration, Release: ch.release, Hash: hash,
		Proof: approval.ProofPasskey, Ceremony: r.PostForm.Get("id"), Assertion: []byte(r.PostForm.Get("response"))})
	if err != nil {
		s.bcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "opened", "id": opened.ID,
		"message": "Opened " + opened.Short() + ": the two sessions may send each other free text until " +
			opened.ExpiresAt.Local().Format("15:04") + " at the latest."})
}

// boardConversationCloseBegin starts the passkey ceremony over the open
// conversation's close hash: POST .../close/begin.
func (s *Service) boardConversationCloseBegin(w http.ResponseWriter, r *http.Request) {
	conv, c, ok := s.bcCeremony(w, r)
	if !ok {
		return
	}
	if c.StateAt(time.Now()) != store.BoardConversationOpen {
		writeJSON(w, http.StatusConflict, map[string]string{"error": c.Short() + " is not open: nothing to close"})
		return
	}
	hash, err := approval.ConversationCloseHash(c)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	begun, err := conv.BeginHashApproval(r.Context(), approval.HashConversationClose, hash)
	if err != nil {
		s.hashCeremonyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": begun.ID, "options": begun.Options, "hash": hash})
}

// boardConversationCloseFinish verifies the assertion and closes the
// conversation as the owner: POST .../close/finish.
func (s *Service) boardConversationCloseFinish(w http.ResponseWriter, r *http.Request) {
	conv, c, ok := s.bcCeremony(w, r)
	if !ok {
		return
	}
	closed, err := conv.CloseConversation(r.Context(), c.ID, approval.ProofPasskey, r.PostForm.Get("id"),
		[]byte(r.PostForm.Get("response")))
	if err != nil {
		s.bcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "closed", "id": closed.ID,
		"message": "Closed " + closed.Short() + ": it carries no more messages."})
}

// boardConversationDeny denies a waiting request: POST .../deny. It only
// ever closes, so it takes the owner's hands rather than a passkey.
func (s *Service) boardConversationDeny(w http.ResponseWriter, r *http.Request) {
	r.Header.Set("Accept", "application/json")
	conv, c, ok := s.boardConversationOf(w, r)
	if !ok {
		return
	}
	denied, err := conv.DenyConversation(r.Context(), c.ID, "console")
	if err != nil {
		s.bcError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "denied", "id": denied.ID,
		"message": "Denied " + denied.Short() + ": nothing crosses."})
}

// bcError answers a conversation decision's refusal in the owner's words.
func (s *Service) bcError(w http.ResponseWriter, r *http.Request, err error) {
	msg, status := "", http.StatusConflict
	switch {
	case errors.Is(err, store.ErrBoardConversationChanged):
		msg = "the facts changed since this page showed them: reload it and look again"
	case errors.Is(err, store.ErrBoardConversationNotPending):
		msg = "this request is not waiting for a decision any more: reload the page"
	case errors.Is(err, store.ErrBoardConversationNotOpen):
		msg = "this conversation is not open: reload the page"
	case errors.Is(err, store.ErrBoardConversationInvalid):
		msg, status = "pick a live session working in the project", http.StatusBadRequest
	case errors.Is(err, approval.ErrDuration):
		msg, status = "pick one of the durations offered", http.StatusBadRequest
	case errors.Is(err, approval.ErrConverseRelease):
		msg, status = "a conversation asked for through converse carries no release: leave it unchecked", http.StatusBadRequest
	}
	if msg != "" {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	s.hashCeremonyError(w, r, err)
}
