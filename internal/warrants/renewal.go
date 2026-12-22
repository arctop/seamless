package warrants

// Scope warrants and their renewal (WR5; design note WR1 section 6, and the
// owner's G1 answers in memory family-fences-board-warrants-decisions).
//
// A scope warrant grants a scope -- accounts, projects, plans, a session
// budget, an urgent flag and a renewal period -- that an outside program (a
// "broker": any executor or requester that checks for a valid scope warrant
// before starting new work) enforces. It lives its renewal period plus its
// catalog action's renewal_grace_s, and is kept in force by renewal: a new
// warrant of the same catalog, action and audience, with a scope equal or
// narrower (a widening is flagged, not refused), a fresh nonce, renews naming
// the previous warrant and the same chain. The owner signs a renewal alone
// (never in a batch), and signing it supersedes the previous warrant, which
// still verifies offline until its own expiry.
//
// Who starts one: a requester configured for the action (warrant_request
// renews=<id>, optionally attaching a digest note), or the owner from the
// console (RenewByOwner). A requester's renewal is a requested warrant like
// any other, so the requesters of its action may change it until the owner
// signs or declines it; the owner's renewal from the console no requester
// changes.
//
// The validity read (Validity, warrant_list chain=<id>) answers the chain's
// newest signed warrant with its bytes and proof, its valid_until and a
// status: valid, expired, revoked or none. The broker verifies the proof
// itself; Seamless's "valid" is advisory, but its "revoked" is honored on its
// word alone, since a revocation can only stop work. Asked with pending
// (warrant_list chain=<id> pending=true), it also answers what became of the
// chain's newest request the owner never signed, by its state alone, so a
// broker holding a "waiting on the owner" message learns the request was
// declined, withdrawn or expired without anyone reporting it.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
	"github.com/arctop/seamless/warrant"
)

// RenewalFresh is how old a renewal's bytes may be when the owner goes to sign
// it from the renewal page: older, PrepareRenewal makes them again, so the
// renewal's expiry runs from its signature (signing time + renewal period +
// grace) rather than from when it was requested.
const RenewalFresh = 5 * time.Minute

// ConsoleSession is a renewal's requester.session when the owner started it
// from the console, which is no agent session.
const ConsoleSession = "console"

// The validity read's statuses.
const (
	ValidityValid   = "valid"
	ValidityExpired = "expired"
	ValidityRevoked = "revoked"
	ValidityNone    = "none"
)

// ErrNoteChanged is a renewal's digest note whose body changed while the
// owner read it: the page is read again, so the signature records the body
// the owner saw.
var ErrNoteChanged = errors.New("warrants: the attached note changed while you read it")

// scopeLife is how long a scope warrant of action a lives: its scope's
// renewal period plus the action's renewal_grace_s, within the action's
// max_ttl_s and Seamless's hard cap. Each bound refuses rather than cuts: a
// scope warrant that expired before its period would stop a broker early.
func scopeLife(sc *warrant.Scope, a *warrant.Action) (time.Duration, error) {
	maxS := min(a.MaxTTLSeconds, int64(config.MaxWarrantTTL/time.Second))
	switch {
	case sc.RenewalPeriodS < 1:
		return 0, fmt.Errorf("%w: scope.renewal_period_s must be at least 1: a scope warrant lives its renewal period "+
			"plus the catalog's renewal_grace_s", ErrInvalid)
	case sc.RenewalPeriodS > maxS-a.RenewalGraceSeconds:
		return 0, fmt.Errorf("%w: scope.renewal_period_s %d plus %s's renewal_grace_s %d is over %d seconds, the most a "+
			"warrant of it may live (its max_ttl_s, and at most 7 days)", ErrInvalid, sc.RenewalPeriodS, a.Name,
			a.RenewalGraceSeconds, maxS)
	}
	return time.Duration(sc.RenewalPeriodS+a.RenewalGraceSeconds) * time.Second, nil
}

// requestActor is who files a warrant: a configured requester from its own
// session, or the owner from the console.
type requestActor struct {
	name    string       // the principal: a requester's account, or "owner"
	session core.Session // the requester's session; zero for the console
	label   string       // the warrant's requester.session
	project string       // where the warrant is stored
	console bool         // the owner on the console: no requester entry, caps or fences
}

func (a requestActor) by() store.WarrantActor {
	if a.console {
		return Owner(ConsoleSession)
	}
	return store.WarrantActor{Kind: store.WarrantByRequester, ID: a.name}
}

// mayRead reports whether the actor may read target's content: the console
// always (the owner's surface), a requester when its session's home may
// (store.CanRead, the one fence matrix).
func (s *Service) mayRead(ctx context.Context, a requestActor, target string) (bool, error) {
	if a.console {
		return true, nil
	}
	return store.CanRead(ctx, s.cfg.DB, a.project, target)
}

// fillFromRenewed reads the warrant r renews and fills r's catalog and action
// from it when r leaves them out (warrant_request renews=<id> alone is a
// renewal), refusing a request that names others: a renewal keeps them.
func (s *Service) fillFromRenewed(ctx context.Context, r *Request) error {
	prev, ok, err := store.WarrantByID(ctx, s.cfg.DB, r.Renews)
	if err != nil {
		return err
	}
	if !ok || prev.Kind != warrant.KindScope {
		return fmt.Errorf("%w: no scope warrant %s to renew", ErrNotFound, r.Renews)
	}
	if r.Catalog == "" && r.Action == "" {
		r.Catalog, r.Action = prev.Catalog, prev.Action
	}
	if r.Catalog != prev.Catalog || r.Action != prev.Action {
		return fmt.Errorf("%w: a renewal keeps the catalog and action of the warrant it renews (%s/%s)", ErrInvalid,
			prev.Catalog, prev.Action)
	}
	return nil
}

// renewal is a renewal being filed: the warrant it renews and what the new
// one carries beyond the request.
type renewal struct {
	prev        store.Warrant
	prevW       *warrant.Warrant
	attachments []warrant.Attachment
}

// renewalFor resolves the renewal r files, nil when r is no renewal: the
// warrant it renews (r.Renews, or the renews of old, the waiting renewal it
// changes), which the actor may read; the scope, params, target and objects
// left out of r, taken from old or else from the renewed warrant; and the
// digest notes, each bound by its body's SHA-256 (r.Attach, else the ones old
// carried).
func (s *Service) renewalFor(ctx context.Context, r *Request, old store.Warrant, a requestActor) (*renewal, error) {
	var oldW *warrant.Warrant
	if old.ID != "" {
		switch {
		case old.Renews == "" && r.Renews != "":
			return nil, fmt.Errorf("%w: warrant %s renews nothing: a change keeps what it changes (renew a signed warrant with "+
				"renews alone)", ErrInvalid, old.ID)
		case old.Renews != "" && r.Renews != "" && r.Renews != old.Renews:
			return nil, fmt.Errorf("%w: warrant %s renews %s: a change of it renews the same warrant", ErrInvalid, old.ID, old.Renews)
		}
		r.Renews = old.Renews
		if old.Renews != "" {
			var err error
			if oldW, err = warrant.ParseWarrant(old.Canonical); err != nil {
				return nil, fmt.Errorf("warrants: stored warrant %s: %w", old.ID, err)
			}
		}
	}
	if r.Renews == "" {
		if r.Attach != "" {
			return nil, fmt.Errorf("%w: attach goes with a renewal (renews): it is the digest the owner reads before re-signing "+
				"a scope warrant", ErrInvalid)
		}
		return nil, nil
	}
	prev, ok, err := store.WarrantByID(ctx, s.cfg.DB, r.Renews)
	if err != nil {
		return nil, err
	}
	if !ok || prev.Kind != warrant.KindScope {
		return nil, fmt.Errorf("%w: no scope warrant %s to renew", ErrNotFound, r.Renews)
	}
	if okRead, err := s.mayRead(ctx, a, prev.Project); err != nil {
		return nil, err
	} else if !okRead {
		return nil, fmt.Errorf("%w: no scope warrant %s you may read to renew", ErrNotFound, r.Renews)
	}
	if r.Catalog != prev.Catalog || r.Action != prev.Action {
		return nil, fmt.Errorf("%w: a renewal keeps the catalog and action of the warrant it renews (%s/%s)", ErrInvalid,
			prev.Catalog, prev.Action)
	}
	prevW, err := warrant.ParseWarrant(prev.Canonical)
	if err != nil {
		return nil, fmt.Errorf("warrants: stored warrant %s: %w", prev.ID, err)
	}
	base := prevW
	if oldW != nil {
		base = oldW
	}
	if r.Scope == nil && base.Scope != nil {
		sc := *base.Scope
		sc.Accounts, sc.Projects, sc.Plans = slices.Clone(sc.Accounts), slices.Clone(sc.Projects), slices.Clone(sc.Plans)
		r.Scope = &sc
	}
	if r.Params == nil {
		r.Params = maps.Clone(base.Params)
	}
	if r.Target == nil {
		r.Target = maps.Clone(base.Target)
	}
	if r.Objects == nil {
		r.Objects = maps.Clone(base.Objects)
	}
	notes := []string{}
	switch {
	case r.Attach != "":
		notes = append(notes, r.Attach)
	case oldW != nil:
		for _, at := range oldW.Attachments {
			notes = append(notes, at.Note)
		}
	}
	ren := &renewal{prev: prev, prevW: prevW}
	for _, id := range notes {
		at, err := s.attachment(ctx, a, id)
		if err != nil {
			return nil, err
		}
		ren.attachments = append(ren.attachments, at)
	}
	return ren, nil
}

// NoteReader reads a note by id with its body: its index row and its
// markdown file, the note's source of truth (the index carries no body).
// found is false for no such note.
type NoteReader func(ctx context.Context, id string) (note core.Note, found bool, err error)

// FilesNotes is the NoteReader over db's note index and the files layer's
// store, as serve wires it.
func FilesNotes(db *sql.DB, st *files.Store) NoteReader {
	return func(ctx context.Context, id string) (core.Note, bool, error) {
		idx, ok, err := store.NoteByID(ctx, db, id)
		if err != nil || !ok {
			return core.Note{}, false, err
		}
		n, err := st.ReadNote(idx.FilePath)
		if err != nil {
			return core.Note{}, false, fmt.Errorf("warrants: note %s: %w", id, err)
		}
		n.ID, n.Project, n.FilePath = idx.ID, idx.Project, idx.FilePath
		return n, true, nil
	}
}

// SetNotes gives the service the reader of a renewal's digest notes. serve
// calls it once, before serving; without one, attach is refused.
func (s *Service) SetNotes(r NoteReader) { s.notes = r }

// note reads note id through the service's NoteReader.
func (s *Service) note(ctx context.Context, id string) (core.Note, bool, error) {
	if s.notes == nil {
		return core.Note{}, false, fmt.Errorf("%w: this daemon reads no notes for warrants: a renewal cannot attach one", ErrInvalid)
	}
	return s.notes(ctx, id)
}

// attachment binds note id, which the actor may read, by its body's SHA-256.
func (s *Service) attachment(ctx context.Context, a requestActor, id string) (warrant.Attachment, error) {
	id = strings.ToUpper(strings.TrimSpace(id))
	note, ok, err := s.note(ctx, id)
	if err != nil {
		return warrant.Attachment{}, err
	}
	readable := false
	if ok {
		if readable, err = s.mayRead(ctx, a, note.Project); err != nil {
			return warrant.Attachment{}, err
		}
	}
	if !readable {
		return warrant.Attachment{}, fmt.Errorf("%w: attach names note %s, which is no note you may read", ErrInvalid, id)
	}
	return warrant.Attachment{Note: note.ID, SHA256: NoteBodyHash(note.Body)}, nil
}

// NoteBodyHash is a note body's SHA-256 in lowercase hex: what a warrant's
// attachments bind, and what the renewal page carries for the body it showed.
func NoteBodyHash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// apply makes w the renewal: the chain of the warrant it renews, renews
// naming it, and the digest notes.
func (ren *renewal) apply(w *warrant.Warrant) {
	w.Chain, w.Renews, w.Attachments = ren.prev.Chain, ren.prev.ID, ren.attachments
}

// ScopeChange is one difference between a renewal and the warrant it renews.
type ScopeChange struct {
	// Field is a scope field (accounts, projects, plans, session_budget,
	// urgent, renewal_period_s), or params, target or objects.
	Field string `json:"field"`
	// Added and Removed are a list field's values the renewal adds and drops.
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
	// From and To are any other field's values, as text.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Widens says the renewal grants more than the warrant it renews: a list
	// value added, a larger budget or renewal period, urgent turned on, or
	// changed params, target or objects (the scope action's own, which
	// Seamless cannot rank).
	Widens bool `json:"widens"`
}

// ScopeChanges lists how next differs from prev, field by field, in the
// scope's order; nil when they are equal. The lists are sets of grants: a
// value added widens, a value dropped narrows.
func ScopeChanges(prev, next *warrant.Warrant) []ScopeChange {
	var out []ScopeChange
	ps, ns := prev.Scope, next.Scope
	if ps == nil || ns == nil {
		return nil
	}
	for _, f := range []struct {
		name      string
		old, next []string
	}{{"accounts", ps.Accounts, ns.Accounts}, {"projects", ps.Projects, ns.Projects}, {"plans", ps.Plans, ns.Plans}} {
		added, removed := setDiff(f.old, f.next), setDiff(f.next, f.old)
		if len(added) > 0 || len(removed) > 0 {
			out = append(out, ScopeChange{Field: f.name, Added: added, Removed: removed, Widens: len(added) > 0})
		}
	}
	if ps.SessionBudget != ns.SessionBudget {
		out = append(out, ScopeChange{Field: "session_budget", From: strconv.FormatInt(ps.SessionBudget, 10),
			To: strconv.FormatInt(ns.SessionBudget, 10), Widens: ns.SessionBudget > ps.SessionBudget})
	}
	if ps.Urgent != ns.Urgent {
		out = append(out, ScopeChange{Field: "urgent", From: strconv.FormatBool(ps.Urgent), To: strconv.FormatBool(ns.Urgent),
			Widens: ns.Urgent})
	}
	if ps.RenewalPeriodS != ns.RenewalPeriodS {
		out = append(out, ScopeChange{Field: "renewal_period_s", From: strconv.FormatInt(ps.RenewalPeriodS, 10),
			To: strconv.FormatInt(ns.RenewalPeriodS, 10), Widens: ns.RenewalPeriodS > ps.RenewalPeriodS})
	}
	for _, f := range []struct {
		name      string
		old, next any
	}{{"params", prev.Params, next.Params}, {"target", prev.Target, next.Target}, {"objects", prev.Objects, next.Objects}} {
		a, b := canonicalText(f.old), canonicalText(f.next)
		if a != b {
			out = append(out, ScopeChange{Field: f.name, From: a, To: b, Widens: true})
		}
	}
	return out
}

// Widening reports whether any change widens.
func Widening(changes []ScopeChange) bool {
	return slices.ContainsFunc(changes, func(c ScopeChange) bool { return c.Widens })
}

// widenedFields names the fields the changes widen, for a requester's answer.
func widenedFields(changes []ScopeChange) []string {
	var out []string
	for _, c := range changes {
		if c.Widens {
			out = append(out, c.Field)
		}
	}
	return out
}

// setDiff is the values of b not in a, in b's order, each once.
func setDiff(a, b []string) []string {
	var out []string
	for _, v := range b {
		if !slices.Contains(a, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// canonicalText is v's canonical JSON, empty maps and nil alike as {}.
func canonicalText(v any) string {
	switch m := v.(type) {
	case map[string]any:
		if len(m) == 0 {
			return "{}"
		}
	case map[string]string:
		if len(m) == 0 {
			return "{}"
		}
	}
	b, err := jcs.Encode(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// OwnerRenewal is the owner's renewal from the console: a scope (nil keeps
// the renewed warrant's), a digest note to attach, and the owner's words.
type OwnerRenewal struct {
	Scope         *warrant.Scope
	Attach        string
	Justification string
}

// RenewByOwner files the owner's renewal of scope warrant prevID from the
// console: a requested warrant the owner then signs through the warrant
// page's ceremony. Its requester is the owner (session "console"), it is
// stored in the renewed warrant's project, and no requester entry, cap or
// fence applies: the console is the owner's.
func (s *Service) RenewByOwner(ctx context.Context, prevID string, o OwnerRenewal) (Result, error) {
	prev, ok, err := store.WarrantByID(ctx, s.cfg.DB, prevID)
	if err != nil {
		return Result{}, err
	}
	if !ok || prev.Kind != warrant.KindScope {
		return Result{}, fmt.Errorf("%w: no scope warrant %s to renew", ErrNotFound, prevID)
	}
	r := Request{Catalog: prev.Catalog, Action: prev.Action, Renews: prev.ID, Attach: o.Attach, Scope: o.Scope,
		Justification: o.Justification}
	return s.file(ctx, r, requestActor{name: config.WarrantOwnerRequester, label: ConsoleSession, project: prev.Project,
		console: true})
}

// PrepareRenewal readies requested renewal id for the owner's signature, from
// the renewal page: saw maps each attached note to the SHA-256 of the body
// the page showed. A note whose body has changed since is ErrNoteChanged (the
// page is read again). When the renewal's bytes are older than RenewalFresh,
// or bind a note body other than the one the owner read, they are made again
// -- a new id, nonce, issue time and expiry (now + renewal period + grace),
// and the bodies read -- superseding the old record (reason
// renewal_refreshed; its requester is told). It answers the warrant to sign.
func (s *Service) PrepareRenewal(ctx context.Context, id string, saw map[string]string) (store.Warrant, error) {
	w, ok, err := store.WarrantByID(ctx, s.cfg.DB, id)
	if err != nil {
		return store.Warrant{}, err
	}
	if !ok || w.Renews == "" {
		return store.Warrant{}, fmt.Errorf("%w: no renewal %s", ErrNotFound, id)
	}
	if w.State != store.WarrantRequested {
		return store.Warrant{}, fmt.Errorf("%w: renewal %s is %s: only a requested renewal is signed", ErrInvalid, id, w.State)
	}
	cur, err := warrant.ParseWarrant(w.Canonical)
	if err != nil {
		return store.Warrant{}, fmt.Errorf("warrants: stored warrant %s: %w", id, err)
	}
	now := s.now()
	stale := now.Sub(w.CreatedAt) > RenewalFresh
	atts := make([]warrant.Attachment, 0, len(cur.Attachments))
	for _, at := range cur.Attachments {
		note, ok, err := s.note(ctx, at.Note)
		if err != nil {
			return store.Warrant{}, err
		}
		if !ok {
			return store.Warrant{}, fmt.Errorf("%w: renewal %s's digest note %s no longer exists: its requester may change the "+
				"renewal, or decline it", ErrInvalid, id, at.Note)
		}
		h := NoteBodyHash(note.Body)
		seen, given := saw[at.Note]
		switch {
		case !given:
			return store.Warrant{}, fmt.Errorf("%w: the renewal page did not say which body of note %s it showed", ErrInvalid, at.Note)
		case seen != h:
			return store.Warrant{}, fmt.Errorf("%w: note %s", ErrNoteChanged, at.Note)
		}
		stale = stale || h != at.SHA256
		atts = append(atts, warrant.Attachment{Note: at.Note, SHA256: h})
	}
	if !stale {
		return w, nil
	}
	a, err := s.actionOf(ctx, w)
	if err != nil {
		return store.Warrant{}, err
	}
	life, err := scopeLife(cur.Scope, a)
	if err != nil {
		return store.Warrant{}, err
	}
	newID, err := core.NewID()
	if err != nil {
		return store.Warrant{}, err
	}
	nonce, err := newNonce()
	if err != nil {
		return store.Warrant{}, err
	}
	issued := now.Truncate(time.Second)
	cur.ID, cur.Nonce, cur.IssuedAt, cur.ExpiresAt, cur.Attachments = newID, nonce, issued, issued.Add(life), atts
	canonical, err := cur.Canonical()
	if err != nil {
		return store.Warrant{}, fmt.Errorf("warrants: refresh %s: %w", id, err)
	}
	rec := w
	rec.ID, rec.Hash, rec.Canonical, rec.CreatedAt, rec.ExpiresAt, rec.UpdatedAt = newID, warrant.HashHex(canonical), canonical,
		issued, cur.ExpiresAt, issued
	if _, err := store.ReplaceRenewal(ctx, s.cfg.DB, w.ID, rec, Owner(ConsoleSession), store.WarrantReasonRefreshed); err != nil {
		return store.Warrant{}, s.renewalWords(err)
	}
	s.record(ctx, core.EventWarrantSuperseded, w, map[string]any{"warrant_reason": store.WarrantReasonRefreshed,
		"superseded_by": rec.ID, "chain": w.Chain})
	s.record(ctx, core.EventWarrantRequested, rec, map[string]any{"tier": rec.Tier, "executor": rec.Executor,
		"state": rec.State, "warrant_reason": store.WarrantReasonRefreshed, "chain": rec.Chain, "renews": rec.Renews})
	rec.ReissueOf = w.ID
	return rec, nil
}

// renewalWords is a store refusal of a renewal in the surface's terms.
func (s *Service) renewalWords(err error) error {
	switch {
	case errors.Is(err, store.ErrWarrantRenewal), errors.Is(err, store.ErrWarrantState):
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	case errors.Is(err, store.ErrWarrantNotFound):
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return err
}

// recordRenewals records, for each signed warrant that is a renewal,
// warrant.renewed and the renewed warrant's warrant.superseded (when it was
// still signed; an expired one stays expired).
func (s *Service) recordRenewals(ctx context.Context, signed []store.Warrant) {
	for _, w := range signed {
		if w.Renews == "" {
			continue
		}
		s.record(ctx, core.EventWarrantRenewed, w, map[string]any{"renews": w.Renews, "chain": w.Chain, "executor": w.Executor})
		if prev, ok, err := store.WarrantByID(ctx, s.cfg.DB, w.Renews); err == nil && ok && prev.State == store.WarrantSuperseded {
			s.record(ctx, core.EventWarrantSuperseded, prev, map[string]any{"warrant_reason": store.WarrantReasonRenewed,
				"superseded_by": w.ID, "chain": prev.Chain})
		}
	}
}

// chainPayload is the chain field a scope warrant's events carry.
func chainPayload(w store.Warrant, extra map[string]any) map[string]any {
	if w.Chain == "" {
		return extra
	}
	if extra == nil {
		extra = map[string]any{}
	}
	extra["chain"] = w.Chain
	return extra
}

// Validity is the validity read's answer for one chain.
type Validity struct {
	Chain string `json:"chain"`
	// Status is valid, expired, revoked or none.
	Status string `json:"status"`
	// ValidUntil is the newest signed warrant's expiry (valid or expired).
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	// Warrant is the chain's newest signed warrant: unrevoked for valid and
	// expired, the revoked one for revoked, nil for none.
	Warrant *store.Warrant `json:"-"`
	// Proof is the proof that signed it (its batch's for a batch), for the
	// broker to verify; nil for revoked and none.
	Proof *store.WarrantProof `json:"-"`
	// Request is set only when the read asked for it (ValidityRequest.Pending):
	// the state of the chain's newest request that was never signed and is
	// newer than its newest signed warrant -- requested, declined, withdrawn,
	// expired or superseded -- or none when there is none the caller may see.
	Request string `json:"request,omitempty"`
	// RequestID is that request's id, "" when Request is none.
	RequestID string `json:"request_id,omitempty"`
}

// pendingRequest is the chain's newest request that was never signed and is
// newer than its newest signed warrant -- its newest link, unless that one was
// signed -- false when there is none. The states it answers are the ones a
// request leaves the owner's queue by without a signature; a scope warrant is
// never claimed, so no other state is one.
func pendingRequest(links []store.WarrantChainLink) (store.Warrant, bool) {
	if len(links) == 0 || links[len(links)-1].Signed {
		return store.Warrant{}, false
	}
	switch w := links[len(links)-1].Warrant; w.State {
	case store.WarrantRequested, store.WarrantDeclined, store.WarrantWithdrawn, store.WarrantExpired,
		store.WarrantSuperseded:
		return w, true
	}
	return store.Warrant{}, false
}

// validityOf reads a chain's links at now.
func validityOf(chain string, links []store.WarrantChainLink, now time.Time) Validity {
	v := Validity{Chain: chain, Status: ValidityNone}
	newest, ok := store.NewestSigned(links)
	if !ok {
		return v
	}
	w := newest.Warrant
	v.Warrant = &w
	if w.State == store.WarrantRevoked {
		v.Status = ValidityRevoked
		return v
	}
	until := w.ExpiresAt
	v.ValidUntil = &until
	v.Status = ValidityExpired
	if w.State == store.WarrantSigned && now.Before(w.ExpiresAt) {
		v.Status = ValidityValid
	}
	return v
}

// withProof adds the newest signed warrant's latest proof to v (valid and
// expired only).
func (s *Service) withProof(ctx context.Context, v Validity) (Validity, error) {
	if v.Warrant == nil || v.Status == ValidityRevoked {
		return v, nil
	}
	proofs, err := store.WarrantProofsOf(ctx, s.cfg.DB, *v.Warrant)
	if err != nil {
		return Validity{}, err
	}
	if len(proofs) > 0 {
		p := proofs[len(proofs)-1]
		v.Proof = &p
	}
	return v, nil
}

// ValidityRequest is one validity read: warrant_list chain=<id>.
type ValidityRequest struct {
	SessionID string
	Chain     string
	// Pending adds Validity.Request and RequestID (pending=true); without it
	// the answer is the plain read.
	Pending bool
}

// Validity is the validity read (WR1 section 6, as G1 answered it): for a
// configured executor, a chain addressed to it; for a configured requester, a
// chain of an action it is listed for, whose newest signed warrant's project
// its session may read. Anything the caller may not see -- an unknown chain,
// another executor's, a fenced one -- reads exactly as a chain with no signed
// warrant: status none. Anyone else is refused (access.refused).
//
// With r.Pending it adds the chain's unsigned request (pendingRequest), by
// state and id alone, to whoever may read the chain: the executor whatever
// its cleared_for, a requester only when its session may read the request's
// project, as for the signed warrant. A request the caller may not see, and
// every chain that reads none for being unseen, reads request none.
func (s *Service) Validity(ctx context.Context, r ValidityRequest) (Validity, error) {
	exec, isExec := s.executor(ctx)
	var entry config.WarrantRequester
	var name string
	if !isExec {
		var ok bool
		entry, name, ok = s.requester(ctx)
		if !ok {
			s.recordRefused(ctx, RefusedRequester, SurfaceRequest, "warrant_list", r.SessionID)
			return Validity{}, fmt.Errorf("%w: this connection is %s, which is neither a configured requester nor an executor",
				ErrNotRequester, principalWords(name))
		}
	}
	s.Sweep(ctx)
	none := Validity{Chain: r.Chain, Status: ValidityNone}
	if r.Pending {
		none.Request = ValidityNone
	}
	links, err := store.WarrantChain(ctx, s.cfg.DB, r.Chain)
	if err != nil {
		return Validity{}, err
	}
	if len(links) == 0 {
		return none, nil
	}
	first := links[0].Warrant
	if first.Kind != warrant.KindScope {
		return none, nil
	}
	v := validityOf(r.Chain, links, s.now())
	// sees says whether the caller may see a warrant of this chain: the
	// executor it is addressed to, any; a requester, one of a project its
	// session may read.
	sees := func(store.Warrant) (bool, error) { return true, nil }
	switch {
	case isExec:
		if first.Executor != exec.Name {
			return none, nil
		}
	default:
		if !entry.Allows(first.Catalog, first.Action) {
			return none, nil
		}
		reads := s.readerOf(ctx, r.SessionID)
		sees = func(w store.Warrant) (bool, error) { return reads(w.Project) }
		if v.Warrant != nil {
			ok, err := sees(*v.Warrant)
			if err != nil {
				return Validity{}, err
			}
			if !ok {
				return none, nil
			}
		}
	}
	if r.Pending {
		v.Request = ValidityNone
		if p, ok := pendingRequest(links); ok {
			seen, err := sees(p)
			if err != nil {
				return Validity{}, err
			}
			if seen {
				v.Request, v.RequestID = p.State, p.ID
			}
		}
	}
	return s.withProof(ctx, v)
}

// readerOf answers whether session sessionID may read a project: store.CanRead
// from its home project, or from none when there is no such session. It looks
// the session up once, at the first question.
func (s *Service) readerOf(ctx context.Context, sessionID string) func(project string) (bool, error) {
	caller, looked := "", false
	return func(project string) (bool, error) {
		if !looked && sessionID != "" {
			sess, found, err := store.SessionByID(ctx, s.cfg.DB, sessionID)
			if err != nil {
				return false, err
			}
			if found {
				caller = sess.ProjectSlug
			}
		}
		looked = true
		return store.CanRead(ctx, s.cfg.DB, caller, project)
	}
}

// ChainInfo is a scope warrant's chain as the owner's console shows it.
type ChainInfo struct {
	Chain string
	// Links are the chain's warrants, oldest first.
	Links []store.WarrantChainLink
	// Validity is the validity read's answer, as a broker would get it.
	Validity Validity
	// Pending is the renewal waiting for the owner, if any.
	Pending *store.Warrant
	// Renewable is the warrant a new renewal would renew -- the newest signed
	// one, signed or expired -- when none waits and the chain is not
	// revoked.
	Renewable *store.Warrant
}

// Chain is chain's warrants and state, for the owner's surfaces. It checks
// no principal: the console is the owner's.
func (s *Service) Chain(ctx context.Context, chain string) (ChainInfo, error) {
	links, err := store.WarrantChain(ctx, s.cfg.DB, chain)
	if err != nil {
		return ChainInfo{}, err
	}
	info := ChainInfo{Chain: chain, Links: links, Validity: validityOf(chain, links, s.now())}
	if p, ok := store.PendingRenewal(links); ok {
		info.Pending = &p
	}
	if newest, ok := store.NewestSigned(links); ok && info.Pending == nil &&
		(newest.State == store.WarrantSigned || newest.State == store.WarrantExpired) {
		w := newest.Warrant
		info.Renewable = &w
	}
	return info, nil
}

// RenewalInfo is a renewal as its page shows it.
type RenewalInfo struct {
	View View
	// Warrant and Previous are the renewal's and the renewed warrant's
	// objects, read from their canonical bytes.
	Warrant, Previous *warrant.Warrant
	PreviousRecord    store.Warrant
	// Changes are how the renewal differs from the warrant it renews.
	Changes []ScopeChange
	// AttachedBy is the principal that filed this renewal, and so attached
	// its notes: a requester's account, or "owner".
	AttachedBy string
	// ByConsole says the owner filed it from the console.
	ByConsole bool
	// Stale says its bytes are older than RenewalFresh: readying it for the
	// signature makes them again (PrepareRenewal).
	Stale bool
	Chain ChainInfo
}

// Renewal is renewal id with the warrant it renews and how it differs, for
// the renewal page. It checks no principal: the console is the owner's.
func (s *Service) Renewal(ctx context.Context, id string) (RenewalInfo, error) {
	v, err := s.Get(ctx, id)
	if err != nil {
		return RenewalInfo{}, err
	}
	if v.Warrant.Renews == "" {
		return RenewalInfo{}, fmt.Errorf("%w: warrant %s renews nothing", ErrNotFound, id)
	}
	prev, ok, err := store.WarrantByID(ctx, s.cfg.DB, v.Warrant.Renews)
	if err != nil {
		return RenewalInfo{}, err
	}
	if !ok {
		return RenewalInfo{}, fmt.Errorf("warrants: renewal %s renews %s, which is not recorded", id, v.Warrant.Renews)
	}
	next, err := warrant.ParseWarrant(v.Warrant.Canonical)
	if err != nil {
		return RenewalInfo{}, fmt.Errorf("warrants: stored warrant %s: %w", id, err)
	}
	prevW, err := warrant.ParseWarrant(prev.Canonical)
	if err != nil {
		return RenewalInfo{}, fmt.Errorf("warrants: stored warrant %s: %w", prev.ID, err)
	}
	chain, err := s.Chain(ctx, v.Warrant.Chain)
	if err != nil {
		return RenewalInfo{}, err
	}
	return RenewalInfo{View: v, Warrant: next, Previous: prevW, PreviousRecord: prev, Changes: ScopeChanges(prevW, next),
		AttachedBy: v.Warrant.RequesterAccount, ByConsole: next.Requester.Session == ConsoleSession && v.Warrant.FiledByConsole(),
		Stale: s.now().Sub(v.Warrant.CreatedAt) > RenewalFresh, Chain: chain}, nil
}

// follows is the one rule for which warrants a requester sees and changes
// (List, Withdraw, replaceable): one its own account filed -- or, where
// scope says the caller shares scope warrants (its entry allows the action),
// another requester's scope warrant -- and in every case only one whose
// project the caller's session may read (reads: readerOf, or a filing
// actor's mayRead; store.CanRead either way).
//
// An account is not a project: an account's agents share one requester name
// (the owner's agents "owner", a restricted account's its own), so the
// account alone would show a warrant filed in a fenced project, title and
// justification included, to the account's sessions everywhere, and let
// them withdraw or change it. A requester follows its warrant from the
// project it filed it in, and from any project that may read that one.
//
// Not a requester's path, so untouched by this: an executor's list (its
// name and cleared_for decide), and the owner's console (Get, RenewByOwner).
func follows(name string, w store.Warrant, scope bool, reads func(project string) (bool, error)) (bool, error) {
	if w.RequesterAccount != name && (!scope || w.Kind != warrant.KindScope) {
		return false, nil
	}
	return reads(w.Project)
}

// sharedScope is List's filter for a requester (follows): its own warrants,
// and another requester's scope warrant of an action its entry allows, each
// only where its session may read the warrant's project.
func (s *Service) sharedScope(ctx context.Context, entry config.WarrantRequester, name, sessionID string) func(store.Warrant) (bool, error) {
	reads := s.readerOf(ctx, sessionID)
	return func(w store.Warrant) (bool, error) {
		return follows(name, w, entry.Allows(w.Catalog, w.Action), reads)
	}
}
