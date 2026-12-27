package approval

// Board conversations (plan dispatcher-hub, DA-T4; store
// board_conversations.go): an agent's session asks the owner to open a
// conversation with a session working in another project, across the fence
// between them; only the owner's own proof opens one.
//
// Who may ask, judged before anything is filed (RequestConversation):
//
//   - a socket view with a kernel-verified chain (peer_auth): the owner's
//     account for any registered project, a restricted account for a project
//     its entry lists under control or grantable (access.View.ConversationAsks);
//     anything else is refused in the same words whether the project exists
//     or not;
//   - not the asker's own unit: inside one unit the board's own edges already
//     carry text (board_post, and board_direct across accounts);
//   - the asking session is the board's actor, live and the caller's own, and
//     its agent process is a hop of the chain under the anchor rule a
//     lease's follows (anchorIn): the conversation's requester_process.
//
// A sealed project may be asked for: the owner's approval is the release
// into it, and the conversation is the way in N3 leaves (the owner's Q3).
//
// A restricted account asking through its entry's converse list alone
// (access.View.ConverseOnly) files a converse conversation
// (store.BoardConversationReachConverse), held to converse's conditions on
// every path: a confidential or sealed project only; at most two hours
// (ConverseDurations, ConverseMaxLength; 1h the default the owner starts
// at); no release; the other side a session of the owner's own account; and
// every event about it filed in its project alone. A tab that heard one
// (access.Grants.ConverseHeard) asks for no conversation into any other
// project.
//
// What the owner is shown (ConversationFacts) is the daemon's: the request,
// the requester's session, account and home, the project, the live sessions
// working there to pick from, the duration choices capped by
// peer_auth.max_lease, the limits, and the release choice, unchecked by
// default. The proof covers the hash of exactly the choices made
// (store.BoardConversationOpenHash): a passkey over it, by the console's
// hash-bound ceremony (HashConversationOpen), or the owner's terminal, seam
// approve through sudo to the daemon's account (ProofDaemon). The in-session
// dialog and Touch ID never open one; no agent, and no restricted account,
// decides one.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

// HashConversationOpen approves opening a board conversation at its open
// hash (store.BoardConversationOpenHash); HashConversationClose approves the
// owner's close of an open one at its close hash (ConversationCloseHash).
const (
	HashConversationOpen  HashPurpose = "conversation_open"
	HashConversationClose HashPurpose = "conversation_close"
)

var (
	// ErrConverseConfined is a conversation request from a tab that heard a
	// converse conversation into another project: it asks for none elsewhere.
	ErrConverseConfined = errors.New("this agent tab talked with a project through its converse list, and asks for " +
		"no conversation into any other project: start a new agent tab for other work")
	// ErrConverseOpen is a converse request into a project that is not
	// confidential or sealed: there is no fence for a conversation to cross.
	ErrConverseOpen = errors.New("converse reaches a confidential or sealed project, and this one is open: nothing " +
		"fences it, so there is no conversation to ask for")
	// ErrConverseRelease is a converse conversation opened with the release:
	// it carries none.
	ErrConverseRelease = errors.New("a conversation asked for through converse carries no release: what the " +
		"requester hears stays with its tab")
	// ErrConversationOwnUnit is a request for the asker's own unit, which
	// the board's own edges already carry text in.
	ErrConversationOwnUnit = errors.New("that project is this session's own unit: post to a session there with " +
		"board_post (with board_direct set, a session of another account there too), with no conversation")
	// ErrConversationProof is a proof that does not open a conversation:
	// Touch ID, or none.
	ErrConversationProof = errors.New("a conversation is opened with a passkey on the console's Board screen, or " +
		"with seam approve in a terminal of the owner's own " + access.NotBang)
)

// ConversationLine is what opening a conversation lets happen.
func ConversationLine(requester, counterpart, project string) string {
	return "this lets " + requester + " and " + counterpart + " send each other free text across the fence between " +
		"their projects, and nothing else, until either session ends or the time chosen, whichever comes first; what " +
		"each hears joins what its conversation holds, so the requester's session then writes only where " +
		project + "'s content may go (a release covers only its own conversation, and only while it lasts)"
}

// ConversationReleaseLine is what the release choice adds to a conversation
// into project: what the requester hears of that project alone may go into
// its home's unit (store.BoardConversationRelease), and only while the
// conversation lasts (store.HolderHeldFlows).
func ConversationReleaseLine(project string) string {
	return "the requester's session may also write what it hears of " + project + " into its own home's unit " +
		"while this conversation lasts (each write there is stamped with this conversation); anything else the other " +
		"side holds still confines it, and once the conversation ends, or without the release, what it heard confines " +
		"it: it writes only where that side's content may go"
}

// ConverseNoReleaseLine is what a converse conversation into project says
// in place of the release: there is none, and what the requester hears
// confines its tab after the conversation too.
func ConverseNoReleaseLine(project string) string {
	return "no release: a conversation asked for through converse carries none, so what the requester's agent tab " +
		"hears of " + project + " stays with that tab (it writes nowhere " + project + "'s content may not go, sends " +
		"nothing on the board but into " + project + ", asks for no other conversation and requests no warrant), " +
		"during the conversation and after it ends; other work takes a new agent tab"
}

// conversationLengthOf is the length the owner's choice of duration opens c
// for, with or without the release: ConversationLength for an ordinary
// conversation; for a converse one, a choice among ConverseDurations, capped
// at ConverseMaxLength as well, and never with the release.
func (s *Service) conversationLengthOf(c store.BoardConversation, duration string, release bool) (time.Duration, error) {
	if !c.Converse() {
		return s.ConversationLength(duration)
	}
	if release {
		return 0, ErrConverseRelease
	}
	d, err := s.lengthOf(duration, ConverseDurations)
	if err != nil {
		return 0, err
	}
	return min(d, ConverseMaxLength), nil
}

// ConversationInput is one session's ask.
type ConversationInput struct {
	// SessionID is the asking session: the board actor, live and the
	// caller's own.
	SessionID string
	// Project is the project asked to talk into.
	Project string
	// Counterpart is a session the asker suggests, by name or id, "" for
	// none: kept only when it names a live session working in Project, and
	// the answer is the same either way.
	Counterpart string
	// Duration is one of ConversationDurations, "" for the default
	// (ConversationDefault).
	Duration string
	// Reason is the asker's own words, at most store.MaxAccessReasonRunes.
	Reason string
}

// RequestConversation files (or finds) the conversation request in asks for
// (see the file comment), and records board.conversation_requested when it
// files one. filed is false when the asker already had one waiting for the
// same project: that one is returned, its missing reason filled in.
func (s *Service) RequestConversation(ctx context.Context, in ConversationInput) (c store.BoardConversation, filed bool, err error) {
	c, filed, err = s.requestConversation(ctx, in)
	if err != nil {
		return store.BoardConversation{}, false, fmt.Errorf("approval.RequestConversation: %w", err)
	}
	return c, filed, nil
}

func (s *Service) requestConversation(ctx context.Context, in ConversationInput) (store.BoardConversation, bool, error) {
	v, hasView := access.FromContext(ctx)
	if !hasView {
		return store.BoardConversation{}, false, ErrNoProcess
	}
	db, now := s.cfg.DB, s.cfg.Now()
	account := v.Account()
	target := strings.TrimSpace(in.Project)
	if !v.ConversationAsks(target) {
		return store.BoardConversation{}, false, access.ConversationNotAskable(account, target)
	}
	if _, registered, err := store.ProjectBySlug(ctx, db, target); err != nil {
		return store.BoardConversation{}, false, err
	} else if !registered {
		return store.BoardConversation{}, false, access.ConversationNotAskable(account, target)
	}
	converse := v.ConverseOnly(target)
	choices, duration := ConversationDurations, in.Duration
	if converse {
		choices = ConverseDurations
		if duration == "" {
			duration = ConverseDefault
		}
	} else if duration == "" {
		duration = ConversationDefault
	}
	if !slices.Contains(choices, duration) {
		if converse {
			return store.BoardConversation{}, false, fmt.Errorf("%w %q: a conversation into %s through converse lasts "+
				"at most two hours: valid values are %s", ErrDuration, duration, target, strings.Join(choices, ", "))
		}
		return store.BoardConversation{}, false, fmt.Errorf("%w %q: valid values are %s", ErrDuration, duration,
			strings.Join(choices, ", "))
	}
	reason := strings.TrimSpace(in.Reason)
	if utf8.RuneCountInString(reason) > store.MaxAccessReasonRunes {
		return store.BoardConversation{}, false, fmt.Errorf("%w: the reason is limited to %d characters",
			store.ErrInvalidAccessRequest, store.MaxAccessReasonRunes)
	}
	sess, ok, err := store.SessionByID(ctx, db, in.SessionID)
	if err != nil {
		return store.BoardConversation{}, false, err
	}
	if !ok || sess.Status != core.SessionActive || !access.SessionAccountOK(ctx, sess.Account) {
		return store.BoardConversation{}, false, ErrNoSession
	}
	home := sess.ProjectSlug
	if home == "" {
		return store.BoardConversation{}, false, ErrNoProject
	}
	from, err := store.FenceOf(ctx, db, home)
	if err != nil {
		return store.BoardConversation{}, false, err
	}
	to, err := store.FenceOf(ctx, db, target)
	if err != nil {
		return store.BoardConversation{}, false, err
	}
	if from.SameUnit(to) {
		return store.BoardConversation{}, false, ErrConversationOwnUnit
	}
	if converse && !to.Outer.FencesOutbound() && !to.Inner.FencesOutbound() {
		return store.BoardConversation{}, false, ErrConverseOpen
	}
	// A tab that heard a converse conversation asks for none into another
	// project: the request's own clearance, and the asking session's as the
	// store recorded it.
	if g, ok := access.GrantsFrom(ctx); ok && g.ConverseConfines(target) {
		return store.BoardConversation{}, false, ErrConverseConfined
	}
	if g, err := store.SessionClearance(ctx, db, sess.ID, now); err != nil {
		return store.BoardConversation{}, false, err
	} else if g.ConverseConfines(target) {
		return store.BoardConversation{}, false, ErrConverseConfined
	}
	reach := ""
	if converse {
		reach = store.BoardConversationReachConverse
	}
	// The requester's agent process: the hop of the chain its conversation's
	// own row is stamped with, under the anchor rule.
	anchorSession := sess.ID
	if sess.ExternalClient != "" && sess.ExternalSessionID != "" {
		amb, found, err := store.AmbientSessionByExternalIdentity(ctx, db, sess.ExternalClient, sess.ExternalSessionID)
		if err != nil {
			return store.BoardConversation{}, false, err
		}
		if found && access.SessionAccountOK(ctx, amb.Account) {
			anchorSession = amb.ID
		}
	}
	p := v.Principal()
	got, err := s.anchorIn(ctx, p, p.Chain, anchorSession, "", "")
	if err != nil {
		return store.BoardConversation{}, false, err
	}
	suggested := ""
	if ref := strings.TrimSpace(in.Counterpart); ref != "" {
		suggested = s.suggestedCounterpart(ctx, ref, target, sess.ID)
	}
	c, filed, err := store.RequestBoardConversation(ctx, db, store.BoardConversationRequest{
		Project: target, Reason: reason, Duration: duration, Suggested: suggested,
		Requester:        store.BoardConversationParty{Session: sess.ID, Account: account, Home: home},
		RequesterProcess: got.token.Key(), TTL: RequestTTL, Reach: reach,
	}, now)
	if err != nil {
		return store.BoardConversation{}, false, err
	}
	if filed {
		s.record(ctx, store.BoardConversationEvent(core.EventBoardConversationRequested, c))
	}
	return c, filed, nil
}

// suggestedCounterpart is the id of the session ref names, when it is a live
// session working in project other than the asker's; "" otherwise. The
// asker learns nothing from it: the answer is the same either way. A name is
// read as stored (any account's session, as board_direct reads one), then in
// the asker's own namespace: the suggestion is the owner's to see, never the
// asker's.
func (s *Service) suggestedCounterpart(ctx context.Context, ref, project, asker string) string {
	sess, found, err := store.SessionByID(ctx, s.cfg.DB, ref)
	if err == nil && !found {
		sess, found, err = store.SessionByStoredName(ctx, s.cfg.DB, ref)
	}
	if err == nil && !found {
		sess, found, err = store.SessionByName(ctx, s.cfg.DB, ref)
	}
	if err != nil || !found || sess.ID == asker || sess.Status != core.SessionActive || sess.ProjectSlug != project {
		return ""
	}
	return sess.ID
}

// ConversationParty is one session as the owner is shown it.
type ConversationParty struct {
	Session string `json:"session_id"`
	Name    string `json:"session"`
	// Account is its restricted account, "" the owner's.
	Account string `json:"account,omitempty"`
	Home    string `json:"home"`
	Model   string `json:"model,omitempty"`
	CWD     string `json:"cwd,omitempty"`
	// Started is when the session started.
	Started time.Time `json:"started"`
}

// ConversationFacts is everything the owner is shown about one conversation:
// the daemon's facts, with the requester's words quoted as its own.
type ConversationFacts struct {
	ID    string `json:"id"`
	Short string `json:"short_id"`
	State string `json:"state"`
	// Project is the project asked to talk into, and Isolation what it
	// presents to the requester's side.
	Project   string `json:"project"`
	Isolation string `json:"isolation"`
	// Reason is the requester's own words.
	Reason string `json:"reason"`
	// Reach is "converse" for a conversation asked for through a restricted
	// entry's converse list alone, held to converse's conditions; "" for
	// every other.
	Reach string `json:"reach,omitempty"`
	// Duration is what the requester asked; Default the choice the owner's
	// page and seam approve start at (what it asked, or ConverseDefault for a
	// converse conversation); Durations the choices (ConversationDurations,
	// or ConverseDurations); MaxLease the cap (a converse conversation's is
	// at most ConverseMaxLength).
	Duration  string            `json:"duration"`
	Default   string            `json:"default"`
	Durations []string          `json:"durations"`
	MaxLease  string            `json:"max_lease"`
	Requester ConversationParty `json:"requester"`
	// Suggested is the session the requester suggested, "" for none.
	Suggested string `json:"suggested,omitempty"`
	// Candidates are the live sessions working in Project the owner may pick
	// from, while the request waits.
	Candidates []ConversationParty `json:"candidates,omitempty"`
	// Counterpart is the session picked, once open.
	Counterpart *ConversationParty            `json:"counterpart,omitempty"`
	Limits      store.BoardConversationLimits `json:"limits"`
	// Release is whether the owner released what the requester hears (once
	// open); ReleaseLine what that lets happen; NoRelease that the release
	// is not offered (a converse conversation), ReleaseLine then saying so.
	Release     bool   `json:"release"`
	ReleaseLine string `json:"release_line"`
	NoRelease   bool   `json:"no_release,omitempty"`
	// Line is what opening it lets happen.
	Line string `json:"line"`
	// Proof is how it was opened.
	Proof       string    `json:"proof,omitempty"`
	RequestedAt time.Time `json:"requested_at"`
	// ExpiresAt is the request's deadline while it waits, the conversation's
	// end once open.
	ExpiresAt time.Time `json:"expires_at"`
	OpenedAt  time.Time `json:"opened_at,omitzero"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	EndReason string    `json:"end_reason,omitempty"`
	Messages  int       `json:"messages"`
	Bytes     int       `json:"bytes"`
	// Digest is the digest of the request's own facts (ConversationDigest):
	// a page shows it and sends it back, so a decision is made on the facts
	// the owner saw.
	Digest string `json:"digest"`
}

// ConversationDigest is the digest of c's own facts, what does not depend on
// the owner's choices: its id, challenge, project, words and requester.
func ConversationDigest(c store.BoardConversation) (string, error) {
	facts := map[string]any{"v": 1, "id": c.ID, "challenge": hex.EncodeToString(c.Challenge),
		"project": c.Project, "reason": c.Reason, "duration": c.Duration, "suggested": c.Suggested,
		"requester": map[string]any{"session": c.Requester.Session, "account": c.Requester.Account,
			"home": c.Requester.Home}}
	if c.Reach != "" {
		facts["reach"] = c.Reach
	}
	b, err := jcs.Encode(facts)
	if err != nil {
		return "", fmt.Errorf("approval.ConversationDigest: %w", err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// ResolveConversation finds a conversation by its id or short id (C-7F3K).
func (s *Service) ResolveConversation(ctx context.Context, ref string) (store.BoardConversation, error) {
	return store.ResolveBoardConversation(ctx, s.cfg.DB, ref)
}

// ConversationFacts returns what the owner is shown about conversation id,
// as it stands now.
func (s *Service) ConversationFacts(ctx context.Context, id string) (ConversationFacts, error) {
	const op = "approval.ConversationFacts"
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, id)
	if err != nil {
		return ConversationFacts{}, fmt.Errorf("%s: %w", op, err)
	}
	f, err := s.conversationFacts(ctx, c)
	if err != nil {
		return ConversationFacts{}, fmt.Errorf("%s: %w", op, err)
	}
	return f, nil
}

func (s *Service) conversationFacts(ctx context.Context, c store.BoardConversation) (ConversationFacts, error) {
	db, now := s.cfg.DB, s.cfg.Now()
	f := ConversationFacts{ID: c.ID, Short: c.Short(), State: c.StateAt(now), Project: c.Project, Reason: c.Reason,
		Reach: c.Reach, Duration: c.Duration, Default: c.Duration, Durations: slices.Clone(ConversationDurations),
		MaxLease: s.leaseCap().String(), Suggested: c.Suggested, Limits: s.ConversationLimits(), Release: c.Release,
		ReleaseLine: ConversationReleaseLine(c.Project), Proof: c.ApprovedProof, RequestedAt: c.RequestedAt,
		ExpiresAt: c.RequestExpiresAt, OpenedAt: c.OpenedAt,
		EndedAt: c.EndedAt, EndReason: c.EndReason, Messages: c.Messages, Bytes: c.Bytes}
	if c.Converse() {
		f.Default, f.Durations = ConverseDefault, slices.Clone(ConverseDurations)
		f.MaxLease = min(s.leaseCap(), ConverseMaxLength).String()
		f.NoRelease, f.ReleaseLine = true, ConverseNoReleaseLine(c.Project)
	}
	if !c.OpenedAt.IsZero() {
		f.ExpiresAt, f.Limits = c.ExpiresAt, c.Limits
	}
	if iso, err := store.IsolationOf(ctx, db, c.Project); err == nil {
		f.Isolation = string(iso)
	}
	party := func(p store.BoardConversationParty) ConversationParty {
		out := ConversationParty{Session: p.Session, Account: p.Account, Home: p.Home}
		if sess, found, err := store.SessionByID(ctx, db, p.Session); err == nil && found {
			out.Name, out.Model, out.CWD, out.Started = sess.Name, sess.Model, sess.CWD, sess.CreatedAt
		}
		return out
	}
	f.Requester = party(c.Requester)
	if c.Counterpart.Session != "" {
		cp := party(c.Counterpart)
		f.Counterpart = &cp
	}
	if f.State == store.BoardConversationRequested {
		cands, err := store.BoardConversationCandidates(ctx, db, c)
		if err != nil {
			return ConversationFacts{}, err
		}
		for _, sess := range cands {
			f.Candidates = append(f.Candidates, ConversationParty{Session: sess.ID, Name: sess.Name, Account: sess.Account,
				Home: sess.ProjectSlug, Model: sess.Model, CWD: sess.CWD, Started: sess.CreatedAt})
		}
	}
	requester, counterpart := sessionWord(f.Requester), "a session working in "+c.Project
	if f.Counterpart != nil {
		counterpart = sessionWord(*f.Counterpart)
	}
	f.Line = ConversationLine(requester, counterpart, c.Project)
	digest, err := ConversationDigest(c)
	if err != nil {
		return ConversationFacts{}, err
	}
	f.Digest = digest
	return f, nil
}

// sessionWord names a party for a line: its session name and account.
func sessionWord(p ConversationParty) string {
	name := p.Name
	if name == "" {
		name = p.Session
	}
	if p.Account != "" {
		return name + " (account " + p.Account + ")"
	}
	return name
}

// ConversationLimits are the limits a conversation opened now gets: the
// board's message size, and its per-conversation message and byte counts.
func (s *Service) ConversationLimits() store.BoardConversationLimits {
	return s.cfg.BoardConversationLimits
}

// ConversationOpenHash is the hash a proof covers to open conversation id
// with the session counterpart (an id), for duration, with or without the
// release, as everything stands now. A counterpart that is not a live
// session working in the project is store.ErrBoardConversationInvalid.
func (s *Service) ConversationOpenHash(ctx context.Context, id, counterpart, duration string, release bool) (string, error) {
	const op = "approval.ConversationOpenHash"
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, id)
	if err != nil {
		return "", fmt.Errorf("%s: %w", op, err)
	}
	if _, err := s.conversationLengthOf(c, duration, release); err != nil {
		return "", fmt.Errorf("%s: %w", op, err)
	}
	party, err := store.BoardConversationCounterpart(ctx, s.cfg.DB, c, counterpart)
	if err != nil {
		return "", fmt.Errorf("%s: %w", op, err)
	}
	hash, err := store.BoardConversationOpenHash(c, party, duration, release, s.ConversationLimits())
	if err != nil {
		return "", fmt.Errorf("%s: %w", op, err)
	}
	return hash, nil
}

// ConversationCloseHash is the hash the owner's passkey covers to close the
// open conversation c: its id and challenge, so an assertion closes that
// conversation and nothing else.
func ConversationCloseHash(c store.BoardConversation) (string, error) {
	b, err := jcs.Encode(map[string]any{"v": 1, "close": c.ID, "challenge": hex.EncodeToString(c.Challenge)})
	if err != nil {
		return "", fmt.Errorf("approval.ConversationCloseHash: %w", err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// ConversationDecision is the owner's decision to open a conversation.
type ConversationDecision struct {
	ID string
	// Counterpart is the picked session's id.
	Counterpart string
	Duration    string
	Release     bool
	// Hash is the open hash the owner's proof covers
	// (ConversationOpenHash of these choices).
	Hash string
	// Proof is ProofDaemon (the owner's terminal, through sudo to the
	// daemon's account), or ProofPasskey with Ceremony, the hash-bound
	// ceremony's id begun for Hash (BeginHashApproval with
	// HashConversationOpen), and Assertion, the passkey's response over it,
	// or ProofPhone with Phone, a paired phone's signed decision that binds
	// Hash (VerifyPhoneHash).
	Proof     string
	Ceremony  string
	Assertion []byte
	Phone     *PhoneProof
}

// ApproveConversation opens a conversation as the owner decided (d): it
// verifies the proof -- the daemon's own account, a passkey's assertion
// over d.Hash through the hash-bound ceremony, or a paired phone's signed
// decision that binds d.Hash -- and opens it
// (store.OpenBoardConversation, which judges the hash against the row and
// the choices in its own transaction), recording board.conversation_opened,
// which names the credential of a phone that opened it.
// A restricted account, the in-session dialog and Touch ID never open one.
func (s *Service) ApproveConversation(ctx context.Context, d ConversationDecision) (store.BoardConversation, error) {
	const op = "approval.ApproveConversation"
	if err := refuseRestricted(ctx); err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, d.ID)
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	length, err := s.conversationLengthOf(c, d.Duration, d.Release)
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	want, err := s.ConversationOpenHash(ctx, d.ID, d.Counterpart, d.Duration, d.Release)
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	if d.Hash == "" || d.Hash != want {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, store.ErrBoardConversationChanged)
	}
	var by string
	switch d.Proof {
	case ProofDaemon:
		by = decidedByDaemon
	case ProofPasskey:
		cred, err := s.FinishHashApproval(ctx, d.Ceremony, HashConversationOpen, d.Hash, d.Assertion)
		if err != nil {
			return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
		}
		by = cred.ID
	case ProofPhone:
		cred, err := VerifyPhoneHash(ctx, s.cfg.DB, HashConversationOpen, d.Hash, []string{d.ID}, d.Phone, s.cfg.Now())
		if err != nil {
			return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
		}
		by = cred.ID
	default:
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, ErrConversationProof)
	}
	c, err = store.OpenBoardConversation(ctx, s.cfg.DB, d.ID, store.BoardConversationDecision{
		Counterpart: d.Counterpart, Duration: d.Duration, Length: length, Release: d.Release,
		Limits: s.ConversationLimits(), Proof: d.Proof, By: by, Hash: d.Hash,
	}, s.cfg.Now())
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	opened := store.BoardConversationEvent(core.EventBoardConversationOpened, c)
	if d.Proof == ProofPhone {
		opened.Payload["credential"] = by
	}
	s.record(ctx, opened)
	return c, nil
}

// DenyConversation ends the waiting request id without opening it, and
// records board.conversation_closed (denied). A denial needs no
// cryptographic proof: it only ever closes. by names the surface.
func (s *Service) DenyConversation(ctx context.Context, id, by string) (store.BoardConversation, error) {
	const op = "approval.DenyConversation"
	if err := refuseRestricted(ctx); err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	c, err := store.DenyBoardConversation(ctx, s.cfg.DB, id, by, s.cfg.Now())
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	s.recordConversationEnd(ctx, c)
	return c, nil
}

// CloseConversation ends the open conversation id as the owner, with the
// proof of a passkey's assertion over its close hash (ConversationCloseHash)
// through the hash-bound ceremony (HashConversationClose), or the daemon's
// own account; it records board.conversation_closed (owner).
func (s *Service) CloseConversation(ctx context.Context, id, proof, ceremony string, assertion []byte) (store.BoardConversation, error) {
	const op = "approval.CloseConversation"
	if err := refuseRestricted(ctx); err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	c, err := store.BoardConversationByID(ctx, s.cfg.DB, id)
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	var by string
	switch proof {
	case ProofDaemon:
		by = decidedByDaemon
	case ProofPasskey:
		hash, err := ConversationCloseHash(c)
		if err != nil {
			return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
		}
		cred, err := s.FinishHashApproval(ctx, ceremony, HashConversationClose, hash, assertion)
		if err != nil {
			return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
		}
		by = cred.ID
	default:
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, ErrConversationProof)
	}
	c, err = store.CloseBoardConversation(ctx, s.cfg.DB, id, store.BoardConversationEndOwner, by, s.cfg.Now())
	if err != nil {
		return store.BoardConversation{}, fmt.Errorf("%s: %w", op, err)
	}
	s.recordConversationEnd(ctx, c)
	return c, nil
}

// recordConversationEnd records the end of c -- a denial or the owner's close,
// whose mark the store took -- exactly once (store.RecordBoardConversationEnd:
// an event that fails to record is left for the next settle).
func (s *Service) recordConversationEnd(ctx context.Context, c store.BoardConversation) {
	if err := store.RecordBoardConversationEnd(ctx, s.cfg.DB, c, func(e core.Event) error {
		if s.cfg.Events == nil {
			return nil
		}
		_, err := s.cfg.Events.Record(context.WithoutCancel(ctx), e)
		return err
	}); err != nil {
		s.cfg.Logger.Warn("approval: record board conversation end", "conversation", c.ID, "error", err)
	}
}
