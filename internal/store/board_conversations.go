package store

// Board conversations (plan dispatcher-hub, DA-T4; migration 076): the
// owner opens, by one act of their own, a conversation between exactly two
// named sessions. It carries free text both ways across the fence between
// their two homes (BoardEdge's conversation leg), and nothing else crosses:
// every other edge of either session is the matrix's.
//
// The life of one row:
//
//   - requested: a session asked (RequestBoardConversation), naming the
//     project it wants to talk into and, at most, a session there it
//     suggests. One waiting request per asking session and project.
//   - open: the owner picked the counterpart, a live session working in that
//     project, chose the duration and whether to release what the requester
//     hears into its home's unit, and proved it (OpenBoardConversation, under
//     the hash of exactly those choices: BoardConversationOpenHash).
//   - ended: at expires_at, when either session ends (EndBoardSession), when
//     one of its sessions closes it, or by the owner. Nothing reopens or
//     extends a row: a new conversation is a new request and a new approval.
//   - denied or lapsed: the owner said no, or nobody decided in time (or the
//     requester ended first).
//
// Each end is recorded once as an event (BoardConversationEndEvent), by
// whichever comes first of its own path and the upkeep's sweep
// (SettleBoardConversations): end_recorded_at is the marker, taken in the
// transaction that ends or settles the row, and given back when the event
// could not be recorded (RecordBoardConversationEnd), so the next settle
// records it.
//
// The store keeps the rules a row decides: who the two sessions are, whether
// it is live at an instant, and its limits, judged in the post's own
// transaction (boardConversationAdmits). Who may ask, and the proof that
// opens one, are internal/approval's; what a message may be is BoardEdge's.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/jcs"
)

// A conversation's states.
const (
	BoardConversationRequested = "requested"
	BoardConversationOpen      = "open"
	BoardConversationEnded     = "ended"
	BoardConversationDenied    = "denied"
	BoardConversationLapsed    = "lapsed"
)

// BoardConversationStates is the canonical state set.
var BoardConversationStates = []string{BoardConversationRequested, BoardConversationOpen, BoardConversationEnded,
	BoardConversationDenied, BoardConversationLapsed}

// Why a conversation ended (end_reason).
const (
	// BoardConversationEndExpired: its expires_at passed.
	BoardConversationEndExpired = "expired"
	// BoardConversationEndSessionEnded: one of its two sessions ended.
	BoardConversationEndSessionEnded = "session_ended"
	// BoardConversationEndClosed: one of its two sessions closed it.
	BoardConversationEndClosed = "closed"
	// BoardConversationEndOwner: the owner closed it.
	BoardConversationEndOwner = "owner"
	// BoardConversationEndReset: a restore ended it (ResetRestoredAccess).
	BoardConversationEndReset = "reset"
	// BoardConversationEndDenied: the owner denied the request.
	BoardConversationEndDenied = "denied"
	// BoardConversationEndLapsed: nobody decided the request in time, or its
	// requester ended first.
	BoardConversationEndLapsed = "lapsed"
)

// BoardLimitConversation is a post a conversation's own limits refuse: its
// message count or its byte count (a *BoardLimitError).
const BoardLimitConversation = "conversation_limit"

// HeldViaConversation is the via of a label entry or a flow a conversation's
// delivery recorded (held_labels, held_flows).
const HeldViaConversation = "conversation"

// boardConversationShortPrefix opens a conversation's short id.
const boardConversationShortPrefix = "C-"

// boardConversationMaxRows bounds one list.
const boardConversationMaxRows = 500

// BoardConversationReachConverse is the reach of a conversation a restricted
// account asked for through its entry's converse list alone (migration 078):
// a conversation into that project and nothing else of it. Its conditions are
// fixed on the row and judged here as well as in the approval core: the open
// hash binds the reach, the conversation lasts at most
// BoardConverseMaxLength, it carries no release, and every event about it is
// filed in its project, never in the requester's home
// (BoardConversation.EventProject).
const BoardConversationReachConverse = "converse"

// BoardConverseMaxLength is the longest a converse conversation lasts,
// whatever duration was chosen ("session" included) and before
// peer_auth.max_lease, which may cut it shorter.
const BoardConverseMaxLength = 2 * time.Hour

// boardConverseDurations are the durations a converse request may ask for:
// none longer than BoardConverseMaxLength.
var boardConverseDurations = []string{"session", "1h", "2h"}

// boardConverseWords is BoardConverseMaxLength in a refusal.
const boardConverseWords = "two hours"

var (
	// ErrBoardConversationNotFound is an id that names no conversation.
	ErrBoardConversationNotFound = errors.New("store: board conversation not found")
	// ErrBoardConversationInvalid is a request or a decision a rule refuses.
	ErrBoardConversationInvalid = errors.New("store: invalid board conversation")
	// ErrBoardConversationNotPending is a decision on a request that is not
	// waiting for one: already opened, denied, lapsed or ended. A second
	// approval of the same id is one.
	ErrBoardConversationNotPending = errors.New("store: the conversation request is not waiting for a decision")
	// ErrBoardConversationNotOpen is a close of a conversation that is not
	// open.
	ErrBoardConversationNotOpen = errors.New("store: the conversation is not open")
	// ErrBoardConversationChanged is a decision whose hash is not the one the
	// row and the choices make now: the facts moved after they were shown.
	ErrBoardConversationChanged = errors.New("store: the conversation's facts changed since they were shown")
	// ErrBoardConversationEnded is a post into a conversation that is not
	// live: ended, expired, not yet open, or with a session that is no longer
	// active.
	ErrBoardConversationEnded = errors.New("store: the conversation has ended")
)

// BoardConversationParty is one of a conversation's two sessions, as it stood
// when the row named it.
type BoardConversationParty struct {
	// Session is its id.
	Session string `json:"session"`
	// Account is its restricted account, "" the owner's.
	Account string `json:"account"`
	// Home is the project it worked in.
	Home string `json:"home"`
}

// BoardConversationLimits are a conversation's own limits, fixed when it
// opens. A zero field applies no limit.
type BoardConversationLimits struct {
	MaxMessages  int `json:"max_messages"`
	MaxBytes     int `json:"max_bytes"`
	MaxTextBytes int `json:"max_text_bytes"`
}

// BoardConversation is one row of board_conversations.
type BoardConversation struct {
	ID    string
	State string
	// Project is the project the requester asked to talk into.
	Project string
	// Reason is the requester's own words.
	Reason string
	// Duration is the duration the requester asked for: session, 1h, 2h or 4h.
	Duration string
	// Suggested is the session the requester named, "" for none.
	Suggested string
	Challenge []byte
	// RequestedAt and RequestExpiresAt bound the request.
	RequestedAt, RequestExpiresAt time.Time
	Requester                     BoardConversationParty
	// RequesterProcess is the process key of the requester's agent under
	// peer_auth, "" without it.
	RequesterProcess string
	// Counterpart is the session the owner picked, zero until it opens.
	Counterpart BoardConversationParty
	// Release is the owner's Q5 option: what the requester hears may flow
	// into its home's unit.
	Release bool
	// ApprovedProof and ApprovedBy are how it was opened.
	ApprovedProof, ApprovedBy string
	// DecidedAt, OpenedAt, ExpiresAt and EndedAt are zero until they happen.
	DecidedAt, OpenedAt, ExpiresAt, EndedAt time.Time
	// EndReason and EndedBy say why and by whom it ended, lapsed or was
	// denied.
	EndReason, EndedBy string
	// EndRecorded reports that its end event was recorded.
	EndRecorded bool
	Limits      BoardConversationLimits
	// Messages and Bytes are what was posted into it.
	Messages, Bytes int
	// Reach is how the requester was let to ask: "" for every conversation
	// but BoardConversationReachConverse.
	Reach string
}

// Converse reports a conversation asked for through a converse list alone,
// held to converse's conditions (BoardConversationReachConverse).
func (c BoardConversation) Converse() bool { return c.Reach == BoardConversationReachConverse }

// EventProject is the project every event about c is filed in: its project
// for a converse conversation, whose record stays in that project alone, and
// the requester's home for every other.
func (c BoardConversation) EventProject() string {
	if c.Converse() {
		return c.Project
	}
	return c.Requester.Home
}

// Short is the conversation's short id for a person: C- and the last four
// symbols of its id.
func (c BoardConversation) Short() string { return BoardConversationShort(c.ID) }

// BoardConversationShort is id's short form: C- and its last four symbols.
func BoardConversationShort(id string) string {
	if len(id) < 4 {
		return boardConversationShortPrefix + id
	}
	return boardConversationShortPrefix + id[len(id)-4:]
}

// LiveAt reports whether c takes messages at now as its row stands: open and
// not past its end. Whether both sessions are still active is the caller's
// to read (BoardConversationLive does both).
func (c BoardConversation) LiveAt(now time.Time) bool {
	return c.State == BoardConversationOpen && now.Before(c.ExpiresAt)
}

// Has reports whether session is one of c's two sessions: the requester, or
// the counterpart once one was picked.
func (c BoardConversation) Has(session string) bool {
	return session != "" && (session == c.Requester.Session || session == c.Counterpart.Session)
}

// Other returns the party of c that is not session, false when session is
// not one of its two.
func (c BoardConversation) Other(session string) (BoardConversationParty, bool) {
	switch {
	case session == "" || c.Counterpart.Session == "":
		return BoardConversationParty{}, false
	case session == c.Requester.Session:
		return c.Counterpart, true
	case session == c.Counterpart.Session:
		return c.Requester, true
	}
	return BoardConversationParty{}, false
}

// Pair reports whether from and to are c's two sessions, either way round.
func (c BoardConversation) Pair(from, to string) bool {
	other, ok := c.Other(from)
	return ok && other.Session == to
}

// BoardConversationRequest is one session's ask for a conversation.
type BoardConversationRequest struct {
	// Project is the project asked to talk into.
	Project string
	// Reason is the requester's own words, at most MaxAccessReasonRunes.
	Reason string
	// Duration is one of session, 1h, 2h and 4h.
	Duration string
	// Suggested is the id of a session the requester names, "" for none.
	Suggested string
	// Requester is the asking session, its account and home.
	Requester BoardConversationParty
	// RequesterProcess is its agent's process key under peer_auth.
	RequesterProcess string
	// TTL is how long the request waits for the owner.
	TTL time.Duration
	// Reach is "" or BoardConversationReachConverse: a converse request asks
	// for at most BoardConverseMaxLength.
	Reach string
}

// boardConversationDurations are the durations a request may ask for, the
// approval core's choices (approval.ConversationDurations): the store checks the word,
// never its length, which the approval core caps.
var boardConversationDurations = []string{"session", "1h", "2h", "4h"}

// RequestBoardConversation files in's request at now, or returns the one its
// requester already has waiting for the same project (filled is false then;
// its reason is filled in when it had none). A malformed request is
// ErrBoardConversationInvalid and files nothing.
func RequestBoardConversation(ctx context.Context, db *sql.DB, in BoardConversationRequest, now time.Time) (c BoardConversation, filed bool, err error) {
	const op = "store.RequestBoardConversation"
	in.Reason = strings.TrimSpace(in.Reason)
	switch {
	case strings.TrimSpace(in.Project) == "" || in.Project != strings.TrimSpace(in.Project):
		return BoardConversation{}, false, fmt.Errorf("%s: %w: project %q", op, ErrBoardConversationInvalid, in.Project)
	case in.Requester.Session == "":
		return BoardConversation{}, false, fmt.Errorf("%s: %w: no requesting session", op, ErrBoardConversationInvalid)
	case in.Requester.Home == in.Project:
		return BoardConversation{}, false, fmt.Errorf("%s: %w: the requester already works in %s", op,
			ErrBoardConversationInvalid, in.Project)
	case !slices.Contains(boardConversationDurations, in.Duration):
		return BoardConversation{}, false, fmt.Errorf("%s: %w: duration %q: valid values are %s", op,
			ErrBoardConversationInvalid, in.Duration, strings.Join(boardConversationDurations, ", "))
	case utf8.RuneCountInString(in.Reason) > MaxAccessReasonRunes || !utf8.ValidString(in.Reason):
		return BoardConversation{}, false, fmt.Errorf("%s: %w: the reason is limited to %d characters", op,
			ErrBoardConversationInvalid, MaxAccessReasonRunes)
	case in.Suggested == in.Requester.Session && in.Suggested != "":
		return BoardConversation{}, false, fmt.Errorf("%s: %w: a conversation is between two sessions", op,
			ErrBoardConversationInvalid)
	case in.TTL <= 0:
		return BoardConversation{}, false, fmt.Errorf("%s: %w: no request time to live", op, ErrBoardConversationInvalid)
	case in.Reach != "" && in.Reach != BoardConversationReachConverse:
		return BoardConversation{}, false, fmt.Errorf("%s: %w: reach %q", op, ErrBoardConversationInvalid, in.Reach)
	case in.Reach == BoardConversationReachConverse && !slices.Contains(boardConverseDurations, in.Duration):
		return BoardConversation{}, false, fmt.Errorf("%s: %w: a conversation asked for through converse lasts at most "+
			"%s: duration %q: valid values are %s", op, ErrBoardConversationInvalid, boardConverseWords, in.Duration,
			strings.Join(boardConverseDurations, ", "))
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return BoardConversation{}, false, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	at := core.FormatTime(now)
	pending, found, err := boardConversationOne(ctx, tx, `WHERE c.requester_session = ? AND c.project = ?
		AND c.state = 'requested' AND c.request_expires_at > ? ORDER BY c.requested_at DESC LIMIT 1`,
		in.Requester.Session, in.Project, at)
	if err != nil {
		return BoardConversation{}, false, fmt.Errorf("%s: %w", op, err)
	}
	if found {
		if pending.Reason == "" && in.Reason != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE board_conversations SET reason = ? WHERE id = ? AND reason = ''`,
				in.Reason, pending.ID); err != nil {
				return BoardConversation{}, false, fmt.Errorf("%s: reason: %w", op, err)
			}
			pending.Reason = in.Reason
		}
		if err := tx.Commit(); err != nil {
			return BoardConversation{}, false, fmt.Errorf("%s: commit: %w", op, err)
		}
		return pending, false, nil
	}
	id, err := core.NewID()
	if err != nil {
		return BoardConversation{}, false, fmt.Errorf("%s: %w", op, err)
	}
	challenge := make([]byte, 32)
	if _, err := rand.Read(challenge); err != nil {
		return BoardConversation{}, false, fmt.Errorf("%s: challenge: %w", op, err)
	}
	expires := now.Add(in.TTL)
	if _, err := tx.ExecContext(ctx, `INSERT INTO board_conversations (id, state, project, reason, duration,
		suggested_session, challenge, requested_at, request_expires_at, requester_session, requester_account,
		requester_home, requester_process, reach) VALUES (?, 'requested', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.Project, in.Reason, in.Duration, in.Suggested, challenge, at, core.FormatTime(expires),
		in.Requester.Session, in.Requester.Account, in.Requester.Home, in.RequesterProcess, in.Reach); err != nil {
		return BoardConversation{}, false, fmt.Errorf("%s: insert: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return BoardConversation{}, false, fmt.Errorf("%s: commit: %w", op, err)
	}
	c = BoardConversation{ID: id, State: BoardConversationRequested, Project: in.Project, Reason: in.Reason,
		Duration: in.Duration, Suggested: in.Suggested, Challenge: challenge, RequestedAt: now.UTC(),
		RequestExpiresAt: expires.UTC(), Requester: in.Requester, RequesterProcess: in.RequesterProcess, Reach: in.Reach}
	return c, true, nil
}

// BoardConversationDecision is the owner's decision to open a conversation:
// the counterpart picked, the duration chosen (Duration the word, Length its
// capped length), the release, the limits, the proof, and the hash the proof
// covered (BoardConversationOpenHash of exactly these choices).
type BoardConversationDecision struct {
	Counterpart string
	Duration    string
	Length      time.Duration
	Release     bool
	Limits      BoardConversationLimits
	// Proof is the proof's kind (daemon or passkey), By the credential.
	Proof, By string
	Hash      string
}

// BoardConversationOpenHash is the hash an owner's proof covers to open c
// with counterpart, for duration, with or without the release, under limits:
// the SHA-256 of the RFC 8785 form of everything the owner is shown -- the
// request (its id, challenge, project and the requester's words), both
// sessions with their accounts and homes, and the choices -- and a converse
// conversation's reach, so a proof over one is never a proof over the other.
// A proof over it cannot be lifted onto another counterpart, duration,
// release or request.
func BoardConversationOpenHash(c BoardConversation, counterpart BoardConversationParty, duration string, release bool,
	limits BoardConversationLimits) (string, error) {
	party := func(p BoardConversationParty) map[string]any {
		return map[string]any{"session": p.Session, "account": p.Account, "home": p.Home}
	}
	facts := map[string]any{
		"v": 1, "id": c.ID, "challenge": hex.EncodeToString(c.Challenge), "project": c.Project, "reason": c.Reason,
		"requester": party(c.Requester), "counterpart": party(counterpart), "duration": duration, "release": release,
		"limits": map[string]any{"max_messages": limits.MaxMessages, "max_bytes": limits.MaxBytes,
			"max_text_bytes": limits.MaxTextBytes},
	}
	if c.Reach != "" {
		facts["reach"] = c.Reach
	}
	b, err := jcs.Encode(facts)
	if err != nil {
		return "", fmt.Errorf("store.BoardConversationOpenHash: %w", err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// BoardConversationCounterpart returns the party session would be, picked
// for c at now: an active session other than the requester, working in c's
// project. Any other session is ErrBoardConversationInvalid.
func BoardConversationCounterpart(ctx context.Context, db *sql.DB, c BoardConversation, session string) (BoardConversationParty, error) {
	p, err := boardConversationCounterpartQ(ctx, db, c, session)
	if err != nil {
		return BoardConversationParty{}, fmt.Errorf("store.BoardConversationCounterpart: %w", err)
	}
	return p, nil
}

func boardConversationCounterpartQ(ctx context.Context, q rowQuerier, c BoardConversation, session string) (BoardConversationParty, error) {
	if session == "" || session == c.Requester.Session {
		return BoardConversationParty{}, fmt.Errorf("%w: pick a session other than the requester", ErrBoardConversationInvalid)
	}
	var p BoardConversationParty
	found := false
	err := eachRowArgs(ctx, q, `SELECT id, account, project_slug FROM sessions WHERE id = ? AND status = 'active'`,
		[]any{session}, func(rows *sql.Rows) error {
			found = true
			return rows.Scan(&p.Session, &p.Account, &p.Home)
		})
	if err != nil {
		return BoardConversationParty{}, err
	}
	if !found || p.Home != c.Project {
		return BoardConversationParty{}, fmt.Errorf("%w: session %s is not a live session working in %s",
			ErrBoardConversationInvalid, session, c.Project)
	}
	if c.Converse() && p.Account != "" {
		// A converse conversation's other side is a session the owner works
		// in: never a restricted account's agent.
		return BoardConversationParty{}, fmt.Errorf("%w: session %s is account %s's: a conversation asked for "+
			"through converse is opened only with a session of the owner's own account", ErrBoardConversationInvalid,
			session, p.Account)
	}
	return p, nil
}

// BoardConversationCandidates returns the live sessions working in c's
// project that the owner may pick, oldest first: every active session there
// but the requester -- of a converse conversation, only the owner's own
// account's (boardConversationCounterpartQ).
func BoardConversationCandidates(ctx context.Context, db *sql.DB, c BoardConversation) ([]core.Session, error) {
	var out []core.Session
	ownerOnly := ""
	if c.Converse() {
		ownerOnly = " AND account = ''"
	}
	err := eachRowArgs(ctx, db, `SELECT `+sessionCols+` FROM sessions WHERE project_slug = ? AND status = 'active'
		AND id <> ?`+ownerOnly+` ORDER BY created_at, id LIMIT ?`, []any{c.Project, c.Requester.Session, boardConversationMaxRows},
		func(rows *sql.Rows) error {
			sess, err := scanSession(rows)
			if err != nil {
				return err
			}
			out = append(out, sess)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store.BoardConversationCandidates: %w", err)
	}
	return out, nil
}

// OpenBoardConversation opens c, the request id, as the owner decided at now
// (d), in one transaction that judges the decision against the row as it
// stands: the request still waits and has not lapsed, the requester is still
// active, d's counterpart is a live session working in the project and not
// the requester, the length is positive, and d.Hash is
// BoardConversationOpenHash of the row and exactly d's choices. A request
// that is not waiting is ErrBoardConversationNotPending (a second approval
// of the same id is one), a hash that moved ErrBoardConversationChanged.
func OpenBoardConversation(ctx context.Context, db *sql.DB, id string, d BoardConversationDecision, now time.Time) (BoardConversation, error) {
	const op = "store.OpenBoardConversation"
	switch {
	case d.Length <= 0:
		return BoardConversation{}, fmt.Errorf("%s: %w: no duration", op, ErrBoardConversationInvalid)
	case d.Proof == "" || d.By == "":
		return BoardConversation{}, fmt.Errorf("%s: %w: an opening names its proof", op, ErrBoardConversationInvalid)
	case d.Limits.MaxMessages < 0 || d.Limits.MaxBytes < 0 || d.Limits.MaxTextBytes < 0:
		return BoardConversation{}, fmt.Errorf("%s: %w: negative limits", op, ErrBoardConversationInvalid)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	c, found, err := boardConversationOne(ctx, tx, `WHERE c.id = ?`, id)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	if !found {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, ErrBoardConversationNotFound)
	}
	if c.State != BoardConversationRequested || !now.Before(c.RequestExpiresAt) {
		return BoardConversation{}, fmt.Errorf("%s: %w: %s is %s", op, ErrBoardConversationNotPending, c.Short(),
			c.stateWord(now))
	}
	if c.Converse() {
		// Converse's conditions, judged against the row itself: no release,
		// and no length past the cap, whichever path decided.
		switch {
		case d.Release:
			return BoardConversation{}, fmt.Errorf("%s: %w: a conversation asked for through converse carries no "+
				"release", op, ErrBoardConversationInvalid)
		case d.Length > BoardConverseMaxLength || !slices.Contains(boardConverseDurations, d.Duration):
			return BoardConversation{}, fmt.Errorf("%s: %w: a conversation asked for through converse lasts at most %s",
				op, ErrBoardConversationInvalid, boardConverseWords)
		}
	}
	if ok, err := boardSessionsActive(ctx, tx, c.Requester.Session); err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	} else if !ok {
		return BoardConversation{}, fmt.Errorf("%s: %w: the requesting session is no longer active", op,
			ErrBoardConversationNotPending)
	}
	counterpart, err := boardConversationCounterpartQ(ctx, tx, c, d.Counterpart)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	want, err := BoardConversationOpenHash(c, counterpart, d.Duration, d.Release, d.Limits)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	if d.Hash == "" || d.Hash != want {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, ErrBoardConversationChanged)
	}
	at, expires := core.FormatTime(now), core.FormatTime(now.Add(d.Length))
	release := 0
	if d.Release {
		release = 1
	}
	res, err := tx.ExecContext(ctx, `UPDATE board_conversations SET state = 'open', counterpart_session = ?,
		counterpart_account = ?, counterpart_home = ?, release = ?, approved_proof = ?, approved_by = ?, decided_at = ?,
		opened_at = ?, expires_at = ?, max_messages = ?, max_bytes = ?, max_text_bytes = ?
		WHERE id = ? AND state = 'requested'`,
		counterpart.Session, counterpart.Account, counterpart.Home, release, d.Proof, d.By, at, at, expires,
		d.Limits.MaxMessages, d.Limits.MaxBytes, d.Limits.MaxTextBytes, c.ID)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return BoardConversation{}, fmt.Errorf("%s: rows affected: %w", op, err)
	} else if n != 1 {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, ErrBoardConversationNotPending)
	}
	if err := tx.Commit(); err != nil {
		return BoardConversation{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return BoardConversationByID(ctx, db, c.ID)
}

// DenyBoardConversation ends the waiting request id at now without opening
// it: the owner said no (by names the proof or the surface). A request that
// is not waiting is ErrBoardConversationNotPending. The denial's event is the
// caller's to record now, with RecordBoardConversationEnd (its row is marked
// recorded).
func DenyBoardConversation(ctx context.Context, db *sql.DB, id, by string, now time.Time) (BoardConversation, error) {
	const op = "store.DenyBoardConversation"
	at := core.FormatTime(now)
	res, err := db.ExecContext(ctx, `UPDATE board_conversations SET state = 'denied', decided_at = ?, ended_at = ?,
		end_reason = 'denied', ended_by = ?, end_recorded_at = ? WHERE id = ? AND state = 'requested' AND request_expires_at > ?`,
		at, at, by, at, id, at)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	c, err := BoardConversationByID(ctx, db, id)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return BoardConversation{}, fmt.Errorf("%s: %w: %s is %s", op, ErrBoardConversationNotPending, c.Short(),
			c.stateWord(now))
	}
	return c, nil
}

// CloseBoardConversation ends the open conversation id at now for reason
// (BoardConversationEndClosed for one of its sessions, BoardConversationEndOwner
// for the owner), by names who closed it. One that is not open (or is past
// its end) is ErrBoardConversationNotOpen. Its event is the caller's to
// record now, with RecordBoardConversationEnd (its row is marked recorded).
func CloseBoardConversation(ctx context.Context, db *sql.DB, id, reason, by string, now time.Time) (BoardConversation, error) {
	const op = "store.CloseBoardConversation"
	if reason != BoardConversationEndClosed && reason != BoardConversationEndOwner {
		return BoardConversation{}, fmt.Errorf("%s: %w: reason %q", op, ErrBoardConversationInvalid, reason)
	}
	at := core.FormatTime(now)
	res, err := db.ExecContext(ctx, `UPDATE board_conversations SET state = 'ended', ended_at = ?, end_reason = ?,
		ended_by = ?, end_recorded_at = ? WHERE id = ? AND state = 'open' AND expires_at > ?`, at, reason, by, at, id, at)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	if n != 1 {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, ErrBoardConversationNotOpen)
	}
	return BoardConversationByID(ctx, db, id)
}

// endBoardConversationsTx ends, inside a session's end (EndBoardSession), the
// open conversations sessionID is one of, and lapses the requests it filed
// that still wait: what waited in them is never shown, and their events are
// recorded by the next settle (SettleBoardConversations).
func endBoardConversationsTx(ctx context.Context, tx *sql.Tx, sessionID string, now time.Time) error {
	at := core.FormatTime(now)
	if _, err := tx.ExecContext(ctx, `UPDATE board_conversations SET state = 'ended', ended_at = ?,
		end_reason = 'session_ended', ended_by = ? WHERE state = 'open' AND (requester_session = ? OR counterpart_session = ?)`,
		at, sessionID, sessionID, sessionID); err != nil {
		return fmt.Errorf("end conversations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE board_conversations SET state = 'lapsed', ended_at = ?,
		end_reason = 'lapsed' WHERE state = 'requested' AND requester_session = ?`, at, sessionID); err != nil {
		return fmt.Errorf("lapse conversation requests: %w", err)
	}
	return nil
}

// SettleBoardConversations brings every row up to now and takes the ends
// that wait to be recorded, once: an open conversation past its end becomes
// ended (expired), a request past its deadline lapsed, and every ended,
// denied or lapsed row whose event was not recorded is marked recorded and
// returned, oldest end first. The caller records each one's event with
// RecordBoardConversationEnd, which gives the mark back when that fails. The
// upkeep's sweep calls it, and so does every path that ends a session or
// judges a conversation.
func SettleBoardConversations(ctx context.Context, db *sql.DB, now time.Time) ([]BoardConversation, error) {
	const op = "store.SettleBoardConversations"
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	at := core.FormatTime(now)
	if _, err := tx.ExecContext(ctx, `UPDATE board_conversations SET state = 'ended', ended_at = expires_at,
		end_reason = 'expired' WHERE state = 'open' AND expires_at <= ?`, at); err != nil {
		return nil, fmt.Errorf("%s: expire: %w", op, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE board_conversations SET state = 'lapsed', ended_at = request_expires_at,
		end_reason = 'lapsed' WHERE state = 'requested' AND request_expires_at <= ?`, at); err != nil {
		return nil, fmt.Errorf("%s: lapse: %w", op, err)
	}
	var due []BoardConversation
	err = eachRowArgs(ctx, tx, `SELECT `+boardConversationCols+` FROM board_conversations c
		WHERE c.end_recorded_at IS NULL AND c.state IN ('ended', 'denied', 'lapsed')
		ORDER BY c.ended_at, c.id LIMIT ?`, []any{boardConversationMaxRows}, func(rows *sql.Rows) error {
		c, err := scanBoardConversation(rows)
		if err != nil {
			return err
		}
		due = append(due, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	out := make([]BoardConversation, 0, len(due))
	for _, c := range due {
		res, err := tx.ExecContext(ctx, `UPDATE board_conversations SET end_recorded_at = ? WHERE id = ?
			AND end_recorded_at IS NULL`, at, c.ID)
		if err != nil {
			return nil, fmt.Errorf("%s: mark: %w", op, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("%s: rows affected: %w", op, err)
		}
		if n == 1 {
			c.EndRecorded = true
			out = append(out, c)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", op, err)
	}
	return out, nil
}

// EndAllBoardConversations ends every open conversation at now for reason,
// and lapses every request that waits: a restore's reset
// (ResetRestoredAccess), so a snapshot never reopens a conversation the owner
// closed after it was taken. It returns how many rows it changed.
func EndAllBoardConversations(ctx context.Context, db *sql.DB, reason string, now time.Time) (int64, error) {
	const op = "store.EndAllBoardConversations"
	at := core.FormatTime(now)
	res, err := db.ExecContext(ctx, `UPDATE board_conversations SET state = CASE state WHEN 'open' THEN 'ended' ELSE 'lapsed' END,
		ended_at = ?, end_reason = CASE state WHEN 'open' THEN ? ELSE 'lapsed' END
		WHERE state IN ('open', 'requested')`, at, reason)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s: rows affected: %w", op, err)
	}
	return n, nil
}

// BoardConversationLive reports whether c, read now, takes messages from
// from to to at now: open, before its end, from and to its two sessions, and
// both still active.
func BoardConversationLive(ctx context.Context, db *sql.DB, id, from, to string, now time.Time) (BoardConversation, bool, error) {
	c, found, err := boardConversationOne(ctx, db, `WHERE c.id = ?`, id)
	if err != nil {
		return BoardConversation{}, false, fmt.Errorf("store.BoardConversationLive: %w", err)
	}
	if !found {
		return BoardConversation{}, false, nil
	}
	live, err := boardConversationLiveQ(ctx, db, c, from, to, now)
	if err != nil {
		return BoardConversation{}, false, fmt.Errorf("store.BoardConversationLive: %w", err)
	}
	return c, live, nil
}

func boardConversationLiveQ(ctx context.Context, q rowQuerier, c BoardConversation, from, to string, now time.Time) (bool, error) {
	if !c.LiveAt(now) || !c.Pair(from, to) {
		return false, nil
	}
	return boardSessionsActive(ctx, q, c.Requester.Session, c.Counterpart.Session)
}

// boardSessionsActive reports whether every one of ids names an active
// session.
func boardSessionsActive(ctx context.Context, q rowQuerier, ids ...string) (bool, error) {
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	n := 0
	err := eachRowArgs(ctx, q, `SELECT COUNT(*) FROM sessions WHERE status = 'active' AND id IN (`+
		placeholders(len(ids))+`)`, anySlice(ids), func(rows *sql.Rows) error { return rows.Scan(&n) })
	if err != nil {
		return false, fmt.Errorf("sessions: %w", err)
	}
	return n == len(ids), nil
}

// boardConversationAdmits judges, in a post's own transaction, a message into
// a conversation (m.Conversation): the conversation is live at the post
// (open, before its end, m's sender and recipient its two sessions, both
// active), and its own limits take one more message of m's size. It then
// counts the message. A conversation that is not live is
// ErrBoardConversationEnded, one past a limit a *BoardLimitError of reason
// BoardLimitConversation.
func boardConversationAdmits(ctx context.Context, tx *sql.Tx, m BoardMessage) error {
	c, found, err := boardConversationOne(ctx, tx, `WHERE c.id = ?`, m.Conversation)
	if err != nil {
		return err
	}
	if !found || m.ToKind != BoardToSession {
		return ErrBoardConversationEnded
	}
	live, err := boardConversationLiveQ(ctx, tx, c, m.Sender.Session, m.ToSession, m.CreatedAt)
	if err != nil {
		return err
	}
	if !live {
		return ErrBoardConversationEnded
	}
	switch {
	case c.Limits.MaxMessages > 0 && c.Messages+1 > c.Limits.MaxMessages:
		return &BoardLimitError{Reason: BoardLimitConversation, Scope: "messages", Limit: c.Limits.MaxMessages,
			Count: c.Messages}
	case c.Limits.MaxBytes > 0 && c.Bytes+m.Size > c.Limits.MaxBytes:
		return &BoardLimitError{Reason: BoardLimitConversation, Scope: "bytes", Limit: c.Limits.MaxBytes, Count: c.Bytes}
	case m.Type == BoardText && c.Limits.MaxTextBytes > 0 && m.Size > c.Limits.MaxTextBytes:
		return &BoardLimitError{Reason: BoardLimitConversation, Scope: "text", Limit: c.Limits.MaxTextBytes, Count: m.Size}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE board_conversations SET messages = messages + 1, bytes = bytes + ?
		WHERE id = ?`, m.Size, c.ID); err != nil {
		return fmt.Errorf("count the message: %w", err)
	}
	return nil
}

// BoardConversationByID returns the conversation with id, or
// ErrBoardConversationNotFound.
func BoardConversationByID(ctx context.Context, db *sql.DB, id string) (BoardConversation, error) {
	c, found, err := boardConversationOne(ctx, db, `WHERE c.id = ?`, id)
	if err != nil {
		return BoardConversation{}, fmt.Errorf("store.BoardConversationByID: %w", err)
	}
	if !found {
		return BoardConversation{}, fmt.Errorf("store.BoardConversationByID: %w", ErrBoardConversationNotFound)
	}
	return c, nil
}

// ResolveBoardConversation finds a conversation by its id or its short id
// (C-7F3K, any case). A short id resolves among the rows that wait or are
// open, then the newest others, and must name exactly one.
func ResolveBoardConversation(ctx context.Context, db *sql.DB, ref string) (BoardConversation, error) {
	const op = "store.ResolveBoardConversation"
	ref = strings.TrimSpace(ref)
	if c, err := BoardConversationByID(ctx, db, ref); err == nil {
		return c, nil
	} else if !errors.Is(err, ErrBoardConversationNotFound) {
		return BoardConversation{}, err
	}
	tail, ok := strings.CutPrefix(strings.ToUpper(ref), boardConversationShortPrefix)
	if !ok || len(tail) != 4 {
		return BoardConversation{}, fmt.Errorf("%s: %w: %q", op, ErrBoardConversationNotFound, ref)
	}
	var hits []BoardConversation
	err := eachRowArgs(ctx, db, `SELECT `+boardConversationCols+` FROM board_conversations c
		WHERE substr(c.id, -4) = ? ORDER BY c.state IN ('requested', 'open') DESC, c.requested_at DESC LIMIT 2`,
		[]any{tail}, func(rows *sql.Rows) error {
			c, err := scanBoardConversation(rows)
			if err != nil {
				return err
			}
			hits = append(hits, c)
			return nil
		})
	if err != nil {
		return BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	switch {
	case len(hits) == 0:
		return BoardConversation{}, fmt.Errorf("%s: %w: %q", op, ErrBoardConversationNotFound, ref)
	case len(hits) > 1 && hits[0].State == hits[1].State:
		return BoardConversation{}, fmt.Errorf("%s: %w: %s names more than one conversation: use its full id", op,
			ErrBoardConversationInvalid, ref)
	}
	return hits[0], nil
}

// BoardConversationsOfSession returns the conversations sessionID is one of
// -- its requests, and the ones it was picked for -- newest first, at most
// limit (boardConversationMaxRows when it is not positive).
func BoardConversationsOfSession(ctx context.Context, db *sql.DB, sessionID string, limit int) ([]BoardConversation, error) {
	if limit <= 0 || limit > boardConversationMaxRows {
		limit = boardConversationMaxRows
	}
	out, err := boardConversationList(ctx, db, `WHERE c.requester_session = ? OR c.counterpart_session = ?
		ORDER BY c.requested_at DESC, c.id DESC LIMIT ?`, sessionID, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("store.BoardConversationsOfSession: %w", err)
	}
	return out, nil
}

// ListBoardConversations returns every conversation, the ones that wait or
// are open first, then newest first, at most limit (boardConversationMaxRows
// when it is not positive): the owner's view.
func ListBoardConversations(ctx context.Context, db *sql.DB, limit int) ([]BoardConversation, error) {
	if limit <= 0 || limit > boardConversationMaxRows {
		limit = boardConversationMaxRows
	}
	out, err := boardConversationList(ctx, db, `ORDER BY c.state IN ('requested', 'open') DESC, c.requested_at DESC,
		c.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store.ListBoardConversations: %w", err)
	}
	return out, nil
}

// PendingBoardConversations returns the requests that wait for the owner at
// now, oldest first.
func PendingBoardConversations(ctx context.Context, db *sql.DB, now time.Time) ([]BoardConversation, error) {
	out, err := boardConversationList(ctx, db, `WHERE c.state = 'requested' AND c.request_expires_at > ?
		ORDER BY c.requested_at, c.id LIMIT ?`, core.FormatTime(now), boardConversationMaxRows)
	if err != nil {
		return nil, fmt.Errorf("store.PendingBoardConversations: %w", err)
	}
	return out, nil
}

// stateWord is c's state at now as a person reads it: a waiting request past
// its deadline is lapsed, an open conversation past its end ended.
func (c BoardConversation) stateWord(now time.Time) string {
	switch {
	case c.State == BoardConversationRequested && !now.Before(c.RequestExpiresAt):
		return BoardConversationLapsed
	case c.State == BoardConversationOpen && !now.Before(c.ExpiresAt):
		return BoardConversationEnded
	}
	return c.State
}

// StateAt is c's state at now: StateWord with the deadlines applied, so a
// row the upkeep has not settled yet reads as it will.
func (c BoardConversation) StateAt(now time.Time) string { return c.stateWord(now) }

const boardConversationCols = `c.id, c.state, c.project, c.reason, c.duration, c.suggested_session, c.challenge,
	c.requested_at, c.request_expires_at, c.requester_session, c.requester_account, c.requester_home,
	c.requester_process, c.counterpart_session, c.counterpart_account, c.counterpart_home, c.release,
	c.approved_proof, c.approved_by, c.decided_at, c.opened_at, c.expires_at, c.ended_at, c.end_reason, c.ended_by,
	c.end_recorded_at, c.max_messages, c.max_bytes, c.max_text_bytes, c.messages, c.bytes, c.reach`

func scanBoardConversation(r rowScanner) (BoardConversation, error) {
	var (
		c                                         BoardConversation
		requested, requestExpires                 string
		decided, opened, expires, ended, recorded sql.NullString
		release                                   int
	)
	if err := r.Scan(&c.ID, &c.State, &c.Project, &c.Reason, &c.Duration, &c.Suggested, &c.Challenge, &requested,
		&requestExpires, &c.Requester.Session, &c.Requester.Account, &c.Requester.Home, &c.RequesterProcess,
		&c.Counterpart.Session, &c.Counterpart.Account, &c.Counterpart.Home, &release, &c.ApprovedProof,
		&c.ApprovedBy, &decided, &opened, &expires, &ended, &c.EndReason, &c.EndedBy, &recorded,
		&c.Limits.MaxMessages, &c.Limits.MaxBytes, &c.Limits.MaxTextBytes, &c.Messages, &c.Bytes, &c.Reach); err != nil {
		return BoardConversation{}, err
	}
	var err error
	if c.RequestedAt, err = core.ParseTime(requested); err != nil {
		return BoardConversation{}, fmt.Errorf("conversation %s requested_at: %w", c.ID, err)
	}
	if c.RequestExpiresAt, err = core.ParseTime(requestExpires); err != nil {
		return BoardConversation{}, fmt.Errorf("conversation %s request_expires_at: %w", c.ID, err)
	}
	for _, t := range []struct {
		name string
		in   sql.NullString
		out  *time.Time
	}{{"decided_at", decided, &c.DecidedAt}, {"opened_at", opened, &c.OpenedAt}, {"expires_at", expires, &c.ExpiresAt},
		{"ended_at", ended, &c.EndedAt}} {
		if !t.in.Valid {
			continue
		}
		if *t.out, err = core.ParseTime(t.in.String); err != nil {
			return BoardConversation{}, fmt.Errorf("conversation %s %s: %w", c.ID, t.name, err)
		}
	}
	c.Release, c.EndRecorded = release == 1, recorded.Valid
	return c, nil
}

func boardConversationOne(ctx context.Context, q rowQuerier, where string, args ...any) (BoardConversation, bool, error) {
	out, err := boardConversationList(ctx, q, where, args...)
	if err != nil || len(out) == 0 {
		return BoardConversation{}, false, err
	}
	return out[0], true, nil
}

func boardConversationList(ctx context.Context, q rowQuerier, where string, args ...any) ([]BoardConversation, error) {
	var out []BoardConversation
	err := eachRowArgs(ctx, q, `SELECT `+boardConversationCols+` FROM board_conversations c `+where, args,
		func(rows *sql.Rows) error {
			c, err := scanBoardConversation(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
			return nil
		})
	return out, err
}

// eachRowArgs runs query on q with args and calls fn for every row.
func eachRowArgs(ctx context.Context, q rowQuerier, query string, args []any, fn func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// BoardConversationEvent is the event that records c's state change: the
// request (board.conversation_requested), its opening
// (board.conversation_opened), its end at expires_at
// (board.conversation_expired), or any other end (board.conversation_closed,
// with the reason). It is filed under the requester's session, in the
// requester's home -- or, for a converse conversation, in its project alone
// (EventProject) -- and carries ids, both sessions and accounts, the
// project, times and counts, and a converse conversation's reach; never the
// requester's words or a message's.
func BoardConversationEvent(kind core.EventKind, c BoardConversation) core.Event {
	payload := map[string]any{
		"conversation": c.ID, "project": c.Project, "state": c.State,
		"requester_session": c.Requester.Session, "requester_account": c.Requester.Account,
		"requested_at": c.RequestedAt,
	}
	if c.Counterpart.Session != "" {
		payload["counterpart_session"] = c.Counterpart.Session
		payload["counterpart_account"] = c.Counterpart.Account
	}
	if !c.OpenedAt.IsZero() {
		payload["opened_at"], payload["expires_at"] = c.OpenedAt, c.ExpiresAt
		payload["release"] = c.Release
		payload["proof"] = c.ApprovedProof
		payload["messages"], payload["bytes"] = c.Messages, c.Bytes
	}
	if !c.EndedAt.IsZero() {
		payload["ended_at"] = c.EndedAt
		payload["end_reason"] = c.EndReason
	}
	if c.Reach != "" {
		payload["reach"] = c.Reach
	}
	return core.Event{Kind: kind, SessionID: c.Requester.Session, ProjectSlug: c.EventProject(), ItemID: c.ID,
		Payload: payload}
}

// RecordBoardConversationEnd records the end event of c (BoardConversationEndEvent)
// with record, for a row whose end the caller took the mark of
// (SettleBoardConversations, CloseBoardConversation, DenyBoardConversation).
// When record fails it gives the mark back, so the next settle takes the end
// and records it again: an end is recorded exactly once, unless the record
// that failed wrote it all the same (DA-T7b C7). It returns record's error,
// joined with the one clearing the mark, if any.
func RecordBoardConversationEnd(ctx context.Context, db *sql.DB, c BoardConversation, record func(core.Event) error) error {
	err := record(BoardConversationEndEvent(c))
	if err == nil {
		return nil
	}
	if _, uerr := db.ExecContext(context.WithoutCancel(ctx), `UPDATE board_conversations SET end_recorded_at = NULL
		WHERE id = ? AND state IN ('ended', 'denied', 'lapsed')`, c.ID); uerr != nil {
		return errors.Join(err, fmt.Errorf("store.RecordBoardConversationEnd: give the mark back: %w", uerr))
	}
	return err
}

// BoardConversationEndEvent is the event for c's end: expired at its
// expires_at, else closed with the reason.
func BoardConversationEndEvent(c BoardConversation) core.Event {
	if c.EndReason == BoardConversationEndExpired {
		return BoardConversationEvent(core.EventBoardConversationExpired, c)
	}
	return BoardConversationEvent(core.EventBoardConversationClosed, c)
}

// HeldLabel is one label entry a holder received by way of a conversation.
type HeldLabel struct {
	Holder          Holder
	Entry, Via, Ref string
	SessionID       string
	CreatedAt       time.Time
}

// HeldFlow is one flow a conversation's release cleared for a holder.
type HeldFlow struct {
	Holder    Holder
	From, To  string
	Via, Ref  string
	CreatedAt time.Time
}

// HeldDelivery is what one delivery adds to its recipient: entries, the
// label the sender's conversation held when it posted, to every one of
// holders (the recipient's agent process, conversation and session, as the
// caller resolved them); and, with the release (BoardConversationRelease), a
// flow from each entry that is also one of ReleaseFrom -- the conversation's
// project's own label entries -- to each project of ReleaseTo. Every other
// entry the sender held grows the label and clears nothing: the owner
// released the project the conversation was opened into, never whatever
// else its counterpart had heard. Via and Ref name the conversation.
type HeldDelivery struct {
	Holders     []Holder
	Entries     []string
	ReleaseFrom []string
	ReleaseTo   []string
	Via, Ref    string
	SessionID   string
}

// BoardConversationRelease is what c's release clears for its requester: from
// the label entries of the project it was opened into (as the fence topology
// gives them now, access.Topology.LabelEntries) into every project of the
// requester's home's unit (FenceUnitProjects). Both are empty without the
// release.
func BoardConversationRelease(ctx context.Context, db *sql.DB, c BoardConversation) (from, to []string, err error) {
	const op = "store.BoardConversationRelease"
	if !c.Release {
		return nil, nil, nil
	}
	topo, err := fenceTopologyTx(ctx, db)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", op, err)
	}
	if to, err = FenceUnitProjects(ctx, db, c.Requester.Home); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", op, err)
	}
	return topo.LabelEntries(c.Project), to, nil
}

// RecordHeldDelivery records d at now in one transaction: each entry for
// each holder (held_labels), and each released flow (held_flows) from an
// entry of ReleaseFrom alone. A pair it already holds stays as it was. It
// must succeed before the message is shown: a delivery that cannot grow the
// label shows nothing.
func RecordHeldDelivery(ctx context.Context, db *sql.DB, d HeldDelivery, now time.Time) error {
	const op = "store.RecordHeldDelivery"
	if d.Via != HeldViaConversation || d.Ref == "" {
		return fmt.Errorf("%s: %w: via %q ref %q", op, ErrBoardConversationInvalid, d.Via, d.Ref)
	}
	var holders []Holder
	for _, h := range d.Holders {
		if !h.IsZero() && !slices.Contains(holders, h) {
			holders = append(holders, h)
		}
	}
	if len(d.Entries) > 0 && len(holders) == 0 {
		return fmt.Errorf("%s: %w: no holder to record the label for", op, ErrBoardConversationInvalid)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	at := core.FormatTime(now)
	for _, h := range holders {
		for _, e := range d.Entries {
			if strings.TrimSpace(e) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO held_labels (holder, entry, via, ref, session_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, h.Key(), e, d.Via, d.Ref, d.SessionID, at); err != nil {
				return fmt.Errorf("%s: label: %w", op, err)
			}
			if !slices.Contains(d.ReleaseFrom, e) {
				continue
			}
			for _, to := range d.ReleaseTo {
				if to == "" || to == e {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO held_flows (holder, from_entry, to_project, via, ref, created_at)
					VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, h.Key(), e, to, d.Via, d.Ref, at); err != nil {
					return fmt.Errorf("%s: flow: %w", op, err)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", op, err)
	}
	return nil
}

// HolderHeldLabels returns the label entries any of holders received by way
// of a conversation, oldest first: what the clearance adds to the label
// HolderLabel reads (clearanceHolders.read). It judges nothing.
func HolderHeldLabels(ctx context.Context, db *sql.DB, holders []Holder) ([]HeldLabel, error) {
	const op = "store.HolderHeldLabels"
	clause, args, ok, err := holderKeyClause("holder", holders)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return nil, nil
	}
	var out []HeldLabel
	err = eachRowArgs(ctx, db, `SELECT holder, entry, via, ref, session_id, created_at FROM held_labels WHERE `+clause+`
		ORDER BY created_at, entry, ref LIMIT `+fmt.Sprint(flowMaxRows), args, func(rows *sql.Rows) error {
		var (
			l               HeldLabel
			holder, created string
		)
		if err := rows.Scan(&holder, &l.Entry, &l.Via, &l.Ref, &l.SessionID, &created); err != nil {
			return err
		}
		var err error
		if l.Holder, err = HolderFromKey(holder); err != nil {
			return fmt.Errorf("held label holder: %w", err)
		}
		if l.CreatedAt, err = core.ParseTime(created); err != nil {
			return fmt.Errorf("held label created_at: %w", err)
		}
		out = append(out, l)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// HolderHeldFlows returns the flows conversations' releases cleared for any
// of holders, oldest first, of the conversations live at now alone (DA-T7b
// C5): a release's flows end with its conversation -- ended, expired,
// closed, or reset -- while what it delivered stays in the label
// (HolderHeldLabels), so after the end the requester writes it only where it
// may go. It judges nothing else.
func HolderHeldFlows(ctx context.Context, db *sql.DB, holders []Holder, now time.Time) ([]HeldFlow, error) {
	const op = "store.HolderHeldFlows"
	clause, args, ok, err := holderKeyClause("f.holder", holders)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	if !ok {
		return nil, nil
	}
	var out []HeldFlow
	args = append(args, core.FormatTime(now))
	err = eachRowArgs(ctx, db, `SELECT f.holder, f.from_entry, f.to_project, f.via, f.ref, f.created_at FROM held_flows f
		WHERE `+clause+` AND EXISTS (SELECT 1 FROM board_conversations c WHERE c.id = f.ref AND c.state = 'open'
			AND c.expires_at > ?)
		ORDER BY f.created_at, f.from_entry, f.to_project LIMIT `+fmt.Sprint(flowMaxRows), args, func(rows *sql.Rows) error {
		var (
			f               HeldFlow
			holder, created string
		)
		if err := rows.Scan(&holder, &f.From, &f.To, &f.Via, &f.Ref, &created); err != nil {
			return err
		}
		var err error
		if f.Holder, err = HolderFromKey(holder); err != nil {
			return fmt.Errorf("held flow holder: %w", err)
		}
		if f.CreatedAt, err = core.ParseTime(created); err != nil {
			return fmt.Errorf("held flow created_at: %w", err)
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// heldJSON encodes a message's held label for its column: "" for none.
func heldJSON(held []string) (string, error) {
	if len(held) == 0 {
		return "", nil
	}
	b, err := json.Marshal(slices.Compact(slices.Sorted(slices.Values(held))))
	if err != nil {
		return "", fmt.Errorf("held: %w", err)
	}
	return string(b), nil
}

// heldFromJSON decodes the held column ("" is none).
func heldFromJSON(s string) ([]string, error) {
	if s == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, fmt.Errorf("held: %w", err)
	}
	return out, nil
}

// FenceUnitProjects returns the projects of slug's unit, sorted: every plain
// member of its fenced family when it is one, slug alone otherwise. A
// conversation's release clears what its requester heard into them.
func FenceUnitProjects(ctx context.Context, db *sql.DB, slug string) ([]string, error) {
	f, err := fenceOfTx(ctx, db, slug)
	if err != nil {
		return nil, fmt.Errorf("store.FenceUnitProjects: %w", err)
	}
	if !f.Plain() {
		return []string{f.Project}, nil
	}
	members, err := familyMembersTx(ctx, db, f.Family)
	if err != nil {
		return nil, fmt.Errorf("store.FenceUnitProjects: %w", err)
	}
	var out []string
	for _, m := range members {
		mf, err := fenceOfTx(ctx, db, m)
		if err != nil {
			return nil, fmt.Errorf("store.FenceUnitProjects: %w", err)
		}
		if mf.Plain() {
			out = append(out, m)
		}
	}
	return out, nil
}
