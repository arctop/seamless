// Package warrants is the warrants optional feature's domain (plan
// family-fences-board-warrants, design note WR1): requesters file structured
// requests to run one action of an executor's catalog, the owner signs them
// (a passkey assertion or an external SSHSIG over the canonical bytes), and an
// executor outside Seamless verifies each offline, claims it once and reports
// a receipt. Seamless records and renders; it never executes an action and
// never holds an executor's credentials.
//
// The warrant object, its canonical form, the catalog document and the proof
// record are the public package github.com/arctop/seamless/warrant, the one
// definition an executor verifies against. This package builds warrants with
// it, judges who may do what (principal.go), runs the lifecycle over the store
// (internal/store warrants*.go), checks external signatures before storing
// them (proofs.go), and records the events. The surfaces -- the MCP tools,
// the console (WR3), seam warrant -- call it and nothing below it.
package warrants

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/sshsig"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
	"github.com/arctop/seamless/warrant"
)

// Config wires a Service.
type Config struct {
	DB     *sql.DB
	Events *events.Recorder
	// Warrants is the config file's warrants block.
	Warrants config.Warrants
	// Cleared is plan R5's hook (ClearedFunc); nil is DefaultCleared.
	Cleared ClearedFunc
	// ConsoleURL is the console's base URL, for the owner's page a
	// request's answer names; "" names the path alone.
	ConsoleURL string
	// Enabled reports whether the feature is on right now (the console's
	// switch over the file); Run sweeps only while it is. nil is always.
	Enabled func(context.Context) bool
	Now     func() time.Time
	Logger  *slog.Logger
}

// Service runs warrants. It is safe for concurrent use.
type Service struct {
	cfg     Config
	logger  *slog.Logger
	cleared ClearedFunc
	signers []sshsig.Signer
	refused refusals
}

// New builds a Service. A warrants.ssh_signers file that cannot be read or
// allows no key for namespace seamless-warrant is an error: serve refuses to
// start on it, as doctor reports it.
func New(cfg Config) (*Service, error) {
	if cfg.DB == nil {
		return nil, errors.New("warrants.New: no database")
	}
	s := &Service{cfg: cfg, logger: cfg.Logger, cleared: cfg.Cleared}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	if s.cleared == nil {
		s.cleared = DefaultCleared(cfg.DB)
	}
	if path := strings.TrimSpace(cfg.Warrants.SSHSigners); path != "" {
		signers, err := LoadSSHSigners(path)
		if err != nil {
			return nil, err
		}
		s.signers = signers
	}
	return s, nil
}

// LoadSSHSigners reads warrants.ssh_signers: an allowed_signers file that
// allows at least one key in namespace seamless-warrant.
func LoadSSHSigners(path string) ([]sshsig.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("warrants: ssh_signers: %w", err)
	}
	signers, err := sshsig.ParseAllowedSigners(data)
	if err != nil {
		return nil, fmt.Errorf("warrants: ssh_signers %s: %w", path, err)
	}
	if !slices.ContainsFunc(signers, func(sg sshsig.Signer) bool { return sg.AllowsNamespace(warrant.Namespace) }) {
		return nil, fmt.Errorf("warrants: ssh_signers %s allows no key in namespace %s", path, warrant.Namespace)
	}
	return signers, nil
}

func (s *Service) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now().UTC()
	}
	return time.Now().UTC()
}

// Errors the surfaces branch on. Every refusal also reads as a sentence.
var (
	// ErrNotRequester: the caller is no configured requester, or not for
	// that catalog or action.
	ErrNotRequester = errors.New("warrants: not a requester for this")
	// ErrNotExecutor: the caller is no configured executor.
	ErrNotExecutor = errors.New("warrants: not a warrant executor")
	// ErrInvalid: the request breaks a rule of the catalog or of the
	// warrant object; the message says which.
	ErrInvalid = errors.New("warrants: invalid request")
	// ErrNotFound: no such warrant, or none the caller may see.
	ErrNotFound = errors.New("warrants: no such warrant")
	// ErrLimit: a per-requester cap.
	ErrLimit = errors.New("warrants: limit reached")
)

// The owner's choice of tier (warrants.tiers) per action, and what it means
// for the proof kinds a warrant accepts.
func (s *Service) configTier(ctx context.Context, catalog, action string) (string, error) {
	t := s.cfg.Warrants.Tier(catalog, action)
	if t != config.WarrantTierAutomatic {
		return t, nil
	}
	pinned, err := store.WarrantSignedActions(ctx, s.cfg.DB)
	if err != nil {
		return "", err
	}
	if slices.Contains(pinned, catalog+"/"+action) {
		return config.WarrantTierSigned, nil
	}
	return t, nil
}

// proofKinds are the proof kinds a signed-tier warrant of action accepts:
// those its catalog lists, narrowed by the owner's tier (passkey or sshsig).
func proofKinds(a *warrant.Action, ownerTier string) []string {
	var out []string
	for _, k := range []string{warrant.ProofPasskey, warrant.ProofSSHSIG} {
		if !a.Accepts(k) {
			continue
		}
		if (ownerTier == config.WarrantTierPasskey || ownerTier == config.WarrantTierSSHSig) && ownerTier != k {
			continue
		}
		out = append(out, k)
	}
	return out
}

// Request is one warrant_request.
type Request struct {
	// SessionID is the session the call is bound to (the MCP layer resolves
	// it from the connection, never from an argument): the requester's
	// session and its home project.
	SessionID     string
	Catalog       string
	Action        string
	Params        map[string]any
	Target        map[string]string
	Objects       map[string]string
	ExpiresIn     time.Duration // 0 is warrants.default_ttl
	Justification string
	Mission       string
	Scope         *warrant.Scope
	// Replaces names a requested warrant this one changes (a new record
	// superseding it).
	Replaces string
	// Renews and Attach are WR5's: a scope warrant's renewal and the digest
	// note shown with it. Refused until WR5 lands.
	Renews string
	Attach string
}

// Result is a filed warrant, as the requester learns of it.
type Result struct {
	ID        string    `json:"id"`
	Hash      string    `json:"hash"`
	State     string    `json:"state"`
	Tier      string    `json:"tier"`
	Executor  string    `json:"executor"`
	ExpiresAt time.Time `json:"expires_at"`
	Replaces  string    `json:"replaces,omitempty"`
	// URL is the owner's page for it (WR3's console).
	URL string `json:"url"`
	// Wait is the command that waits for it to move.
	Wait string `json:"wait"`
}

// Request files a warrant for the requester ctx speaks for (WR1 sections 1,
// 2.4 and 4). The steps, each refusing in its own words: the caller is a
// configured requester allowed this catalog and action (else access.refused
// and ErrNotRequester); the catalog is declared and its executor configured;
// the request fits the action (kind, params, target and object keys, scope);
// the requester is under its caps; and the tier is the owner's -- automatic
// only where the config names it, the catalog accepts it, and the executor is
// cleared for the conversation, signed otherwise. With Replaces, the new
// warrant supersedes a requested one (a change), in one transaction.
func (s *Service) Request(ctx context.Context, r Request) (Result, error) {
	entry, name, ok := s.requester(ctx)
	if !ok {
		s.recordRefused(ctx, RefusedRequester, SurfaceRequest, "warrant_request", r.SessionID)
		return Result{}, fmt.Errorf("%w: this connection is %s, which warrants.requesters does not list: only a configured "+
			"requester may file warrants", ErrNotRequester, principalWords(name))
	}
	if !entry.Allows(r.Catalog, r.Action) {
		s.recordRefused(ctx, RefusedRequester, SurfaceRequest, "warrant_request", r.SessionID)
		return Result{}, fmt.Errorf("%w: requester %s may not request %s/%s (its catalogs are [%s]%s)", ErrNotRequester, name,
			r.Catalog, r.Action, strings.Join(entry.Catalogs, ", "), actionsWords(entry.Actions))
	}
	if r.Renews != "" || r.Attach != "" {
		return Result{}, fmt.Errorf("%w: renews and attach (scope renewals) are not served yet", ErrInvalid)
	}
	if r.SessionID == "" {
		return Result{}, fmt.Errorf("%w: a warrant is filed from a session: bind this connection to one first", ErrInvalid)
	}
	sess, found, err := store.SessionByID(ctx, s.cfg.DB, r.SessionID)
	if err != nil {
		return Result{}, err
	}
	if !found {
		return Result{}, fmt.Errorf("%w: the bound session %s is not found", ErrInvalid, r.SessionID)
	}
	if !access.SessionAccountOK(ctx, sess.Account) {
		// A session belongs to the principal that started it: a warrant is
		// filed from the caller's own session, never another's.
		return Result{}, fmt.Errorf("%w: session %s is another principal's", ErrNotRequester, r.SessionID)
	}
	var old store.Warrant
	if r.Replaces != "" {
		if old, err = s.replaceable(ctx, r, name); err != nil {
			return Result{}, err
		}
	}
	exec, ok := s.cfg.Warrants.ExecutorFor(r.Catalog)
	if !ok {
		return Result{}, fmt.Errorf("%w: catalog %s is no configured executor's", ErrInvalid, r.Catalog)
	}
	cat, action, err := s.currentAction(ctx, r.Catalog, r.Action)
	if err != nil {
		return Result{}, err
	}
	if cat.Executor != exec.Name {
		return Result{}, fmt.Errorf("%w: catalog %s was declared by executor %s, not %s", ErrInvalid, r.Catalog, cat.Executor, exec.Name)
	}
	if err := s.underCaps(ctx, name, r.Replaces != ""); err != nil {
		return Result{}, err
	}
	ownerTier, err := s.configTier(ctx, r.Catalog, r.Action)
	if err != nil {
		return Result{}, err
	}
	cleared, err := s.cleared(ctx, exec, sess.ProjectSlug)
	if err != nil {
		return Result{}, err
	}
	tier := warrant.TierSigned
	if ownerTier == config.WarrantTierAutomatic && action.Accepts(warrant.TierAutomatic) && cleared {
		tier = warrant.TierAutomatic
	}
	if tier == warrant.TierSigned && len(proofKinds(action, ownerTier)) == 0 {
		return Result{}, fmt.Errorf("%w: %s/%s accepts no proof the owner's tier (%s) allows: nothing could sign it", ErrInvalid,
			r.Catalog, r.Action, ownerTier)
	}
	w, err := s.build(r, name, sessionLabel(sess), cat.HashHex(), exec.Name, action, tier)
	if err != nil {
		return Result{}, err
	}
	canonical, err := w.Canonical()
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	rec := store.Warrant{
		ID: w.ID, Hash: warrant.HashHex(canonical), Canonical: canonical, Kind: w.Kind, Catalog: w.Catalog,
		Action: w.Action, Executor: w.Audience, CatalogHash: w.CatalogHash, Tier: w.Tier, State: store.WarrantRequested,
		Project: sess.ProjectSlug, RequesterAccount: name, RequesterSession: sess.ID, Mission: w.Requester.Mission,
		Chain: w.Chain, Renews: w.Renews, Cleared: cleared, CreatedAt: w.IssuedAt, ExpiresAt: w.ExpiresAt,
	}
	by := store.WarrantActor{Kind: store.WarrantByRequester, ID: name}
	reason := store.WarrantReasonRequested
	if r.Replaces != "" {
		reason = store.WarrantReasonChanged
		if _, err := store.ReplaceWarrant(ctx, s.cfg.DB, old.ID, []string{store.WarrantRequested}, rec, by, reason); err != nil {
			return Result{}, fmt.Errorf("warrant %s can no longer be changed: %w", old.ID, err)
		}
		s.record(ctx, core.EventWarrantSuperseded, old, map[string]any{"warrant_reason": reason, "superseded_by": rec.ID})
	} else if err := store.InsertWarrant(ctx, s.cfg.DB, rec, by); err != nil {
		return Result{}, err
	}
	s.record(ctx, core.EventWarrantRequested, rec, map[string]any{"tier": rec.Tier, "executor": rec.Executor,
		"state": rec.State, "warrant_reason": reason})
	return s.result(rec, old.ID), nil
}

// replaceable checks that the caller may change old: it is requested
// (neither signed nor declined yet), of the same catalog and action, and the
// caller filed it -- or, for a scope warrant, the caller is any requester
// configured for that action (the dispatcher and the owner's own agents
// share a scope warrant until the owner signs or declines it).
func (s *Service) replaceable(ctx context.Context, r Request, name string) (store.Warrant, error) {
	old, ok, err := store.WarrantByID(ctx, s.cfg.DB, r.Replaces)
	if err != nil {
		return store.Warrant{}, err
	}
	shared := ok && old.Kind == warrant.KindScope
	if !ok || (old.RequesterAccount != name && !shared) {
		return store.Warrant{}, fmt.Errorf("%w: no warrant %s of yours to change", ErrNotFound, r.Replaces)
	}
	switch {
	case old.State != store.WarrantRequested:
		return store.Warrant{}, fmt.Errorf("%w: warrant %s is %s: only a requested warrant changes, and none changes once the "+
			"owner has signed or declined it", ErrInvalid, old.ID, old.State)
	case old.Catalog != r.Catalog || old.Action != r.Action:
		return store.Warrant{}, fmt.Errorf("%w: a change keeps the catalog and action (%s/%s); file a new warrant for another",
			ErrInvalid, old.Catalog, old.Action)
	}
	return old, nil
}

// currentAction loads catalog's current version and its action.
func (s *Service) currentAction(ctx context.Context, catalog, action string) (*warrant.Catalog, *warrant.Action, error) {
	row, ok, err := store.CurrentWarrantCatalog(ctx, s.cfg.DB, catalog)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fmt.Errorf("%w: catalog %s has not been declared by its executor (warrant_catalog)", ErrInvalid, catalog)
	}
	cat, err := warrant.ParseCatalog(row.Canonical)
	if err != nil {
		return nil, nil, fmt.Errorf("warrants: stored catalog %s: %w", catalog, err)
	}
	a, ok := cat.Action(action)
	if !ok {
		names := make([]string, 0, len(cat.Actions))
		for _, x := range cat.Actions {
			names = append(names, x.Name)
		}
		return nil, nil, fmt.Errorf("%w: catalog %s declares no action %s (it declares %s)", ErrInvalid, catalog, action, strings.Join(names, ", "))
	}
	return cat, a, nil
}

// underCaps applies warrants.pending_per_requester and requests_per_hour. A
// change (replacing) leaves the number waiting as it was, so only the hourly
// cap applies to it.
func (s *Service) underCaps(ctx context.Context, name string, replacing bool) error {
	pending, err := store.CountPendingWarrants(ctx, s.cfg.DB, name)
	if err != nil {
		return err
	}
	if !replacing && pending >= s.cfg.Warrants.PendingPerRequester {
		return fmt.Errorf("%w: requester %s has %d warrants waiting (warrants.pending_per_requester): withdraw one, or wait "+
			"for the owner", ErrLimit, name, pending)
	}
	recent, err := store.CountWarrantsSince(ctx, s.cfg.DB, name, s.now().Add(-time.Hour))
	if err != nil {
		return err
	}
	if recent >= s.cfg.Warrants.RequestsPerHour {
		return fmt.Errorf("%w: requester %s filed %d warrants in the last hour (warrants.requests_per_hour)", ErrLimit, name, recent)
	}
	return nil
}

// build makes the warrant object: every field from the request checked
// against the action, the rest from Seamless (id, nonce, times, tier,
// requester).
func (s *Service) build(r Request, principal, session, catalogHash, audience string, a *warrant.Action, tier string) (*warrant.Warrant, error) {
	id, err := core.NewID()
	if err != nil {
		return nil, err
	}
	nonce, err := newNonce()
	if err != nil {
		return nil, err
	}
	issued := s.now().Truncate(time.Second)
	ttl := r.ExpiresIn
	if ttl <= 0 {
		ttl = time.Duration(s.cfg.Warrants.DefaultTTL)
	}
	ttl = ttl.Truncate(time.Second)
	if max := time.Duration(a.MaxTTLSeconds) * time.Second; ttl > max {
		ttl = max
	}
	if ttl > config.MaxWarrantTTL {
		ttl = config.MaxWarrantTTL
	}
	if ttl < time.Second {
		return nil, fmt.Errorf("%w: expires_in must be at least a second", ErrInvalid)
	}
	params := r.Params
	if params == nil {
		params = map[string]any{}
	}
	// The params go through the canonical encoder before anything judges
	// them, so a value no canonical form can carry is refused here.
	pb, err := jcs.Encode(params)
	if err != nil {
		return nil, fmt.Errorf("%w: params: %w", ErrInvalid, err)
	}
	pv, err := jcs.Parse(pb)
	if err != nil {
		return nil, fmt.Errorf("%w: params: %w", ErrInvalid, err)
	}
	params, _ = pv.(map[string]any)
	if err := a.ValidateParams(params); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	for _, f := range []struct {
		field string
		got   map[string]string
		want  []string
	}{{"target", r.Target, a.Target}, {"objects", r.Objects, a.Objects}} {
		got := slices.Sorted(maps.Keys(f.got))
		want := slices.Sorted(slices.Values(f.want))
		if !slices.Equal(got, want) {
			return nil, fmt.Errorf("%w: %s has keys [%s], and %s declares [%s]", ErrInvalid, f.field, strings.Join(got, ", "),
				a.Name, strings.Join(want, ", "))
		}
	}
	if utf8.RuneCountInString(r.Mission) > warrant.MaxMissionRunes {
		return nil, fmt.Errorf("%w: mission is at most %d characters", ErrInvalid, warrant.MaxMissionRunes)
	}
	if utf8.RuneCountInString(r.Justification) > warrant.MaxJustificationRunes {
		return nil, fmt.Errorf("%w: justification is at most %d characters", ErrInvalid, warrant.MaxJustificationRunes)
	}
	w := &warrant.Warrant{
		ID: id, Kind: a.Kind, Audience: audience, Catalog: r.Catalog, CatalogHash: catalogHash, Action: a.Name,
		Params: params, Target: r.Target, Objects: r.Objects, Preconditions: a.PreconditionIDs(), Tier: tier,
		IssuedAt: issued, ExpiresAt: issued.Add(ttl), Nonce: nonce,
		Requester:     warrant.Requester{Principal: principal, Session: session, Mission: r.Mission},
		Justification: r.Justification,
	}
	switch {
	case a.Kind == warrant.KindScope && r.Scope == nil:
		return nil, fmt.Errorf("%w: %s is a scope action: give its scope (accounts, projects, plans, session_budget, urgent, "+
			"renewal_period_s)", ErrInvalid, a.Name)
	case a.Kind == warrant.KindScope:
		w.Scope = r.Scope
		// The first warrant of a renewal chain is its own chain (WR5 renews).
		w.Chain = id
	case r.Scope != nil:
		return nil, fmt.Errorf("%w: %s is an action, not a scope action: it takes no scope", ErrInvalid, a.Name)
	}
	return w, nil
}

// newNonce is a warrant's nonce: 32 random bytes, base64url without
// padding.
func newNonce() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("warrants: nonce: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// sessionLabel is the session as a warrant names it: its name, else its id.
func sessionLabel(sess core.Session) string {
	if sess.Name != "" {
		return sess.Name
	}
	return sess.ID
}

func (s *Service) result(w store.Warrant, replaces string) Result {
	return Result{
		ID: w.ID, Hash: w.Hash, State: w.State, Tier: w.Tier, Executor: w.Executor, ExpiresAt: w.ExpiresAt,
		Replaces: replaces, URL: s.PageURL(w.ID), Wait: "seam warrant wait " + w.ID,
	}
}

// PageURL is the owner's console page for warrant id (WR3).
func (s *Service) PageURL(id string) string {
	return strings.TrimRight(s.cfg.ConsoleURL, "/") + "/console/warrants/" + id
}

// Withdraw withdraws a requested warrant the caller filed.
func (s *Service) Withdraw(ctx context.Context, sessionID, id string) (store.Warrant, error) {
	_, name, ok := s.requester(ctx)
	if !ok {
		s.recordRefused(ctx, RefusedRequester, SurfaceRequest, "warrant_withdraw", sessionID)
		return store.Warrant{}, fmt.Errorf("%w: this connection is %s, which warrants.requesters does not list", ErrNotRequester,
			principalWords(name))
	}
	w, found, err := store.WarrantByID(ctx, s.cfg.DB, id)
	if err != nil {
		return store.Warrant{}, err
	}
	if !found || w.RequesterAccount != name {
		return store.Warrant{}, fmt.Errorf("%w: no warrant %s of yours", ErrNotFound, id)
	}
	out, err := store.TransitionWarrant(ctx, s.cfg.DB, id, []string{store.WarrantRequested}, store.WarrantWithdrawn,
		store.WarrantActor{Kind: store.WarrantByRequester, ID: name}, "", s.now())
	if errors.Is(err, store.ErrWarrantState) {
		return out, fmt.Errorf("%w: warrant %s is %s: only a requested warrant can be withdrawn", ErrInvalid, id, out.State)
	}
	if err != nil {
		return store.Warrant{}, err
	}
	s.record(ctx, core.EventWarrantWithdrawn, out, nil)
	return out, nil
}

// View is one warrant as a surface shows it.
type View struct {
	Warrant      store.Warrant
	Proofs       []store.WarrantProof
	Batch        *store.WarrantBatch
	Receipt      *store.WarrantReceipt
	Prechecks    []store.WarrantPrecheck
	Transitions  []store.WarrantTransition
	NoReceipt    bool
	ProofKinds   []string
	ExecutorView bool
}

// ListRequest is one warrant_list.
type ListRequest struct {
	SessionID string
	ID        string
	State     string
	Limit     int
}

// List answers the warrants the caller may see (WR1 section 10): a requester
// its own; an executor those addressed to it that are claimable or later, and
// the requested ones its cleared_for covered, for prechecks. Anyone else is
// refused. Expired warrants are settled first.
func (s *Service) List(ctx context.Context, r ListRequest) ([]View, error) {
	s.Sweep(ctx)
	f := store.WarrantFilter{Limit: max(r.Limit, 0)}
	exec, isExec := s.executor(ctx)
	if isExec {
		f.Executor, f.ClearedOnly = exec.Name, true
	} else {
		_, name, ok := s.requester(ctx)
		if !ok {
			s.recordRefused(ctx, RefusedRequester, SurfaceRequest, "warrant_list", r.SessionID)
			return nil, fmt.Errorf("%w: this connection is %s, which is neither a configured requester nor an executor",
				ErrNotRequester, principalWords(name))
		}
		f.RequesterAccount = name
	}
	if r.State != "" {
		if !slices.Contains(store.WarrantStates, r.State) {
			return nil, fmt.Errorf("%w: state %q: valid values are %s", ErrInvalid, r.State, strings.Join(store.WarrantStates, ", "))
		}
		f.States = []string{r.State}
	}
	f.ID = r.ID
	rows, err := store.ListWarrants(ctx, s.cfg.DB, f)
	if err != nil {
		return nil, err
	}
	if r.ID != "" && len(rows) == 0 {
		return nil, fmt.Errorf("%w: no warrant %s you may see", ErrNotFound, r.ID)
	}
	out := make([]View, 0, len(rows))
	for _, w := range rows {
		v, err := s.view(ctx, w, r.ID != "", isExec)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Get is one warrant with everything recorded about it, for the owner's
// surfaces (WR3). It checks no principal: the console is the owner's.
func (s *Service) Get(ctx context.Context, id string) (View, error) {
	w, found, err := store.WarrantByID(ctx, s.cfg.DB, id)
	if err != nil {
		return View{}, err
	}
	if !found {
		return View{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return s.view(ctx, w, true, false)
}

// view gathers a warrant's proofs (and batch), receipt, prechecks and, with
// detail, its transitions.
func (s *Service) view(ctx context.Context, w store.Warrant, detail, executor bool) (View, error) {
	v := View{Warrant: w, NoReceipt: w.NoReceipt(s.now()), ExecutorView: executor}
	proofs, err := store.WarrantProofsOf(ctx, s.cfg.DB, w)
	if err != nil {
		return View{}, err
	}
	v.Proofs = proofs
	if w.Batch != "" {
		b, ok, err := store.WarrantBatchByID(ctx, s.cfg.DB, w.Batch)
		if err != nil {
			return View{}, err
		}
		if ok {
			v.Batch = &b
		}
	}
	if r, ok, err := store.WarrantReceiptOf(ctx, s.cfg.DB, w.ID); err != nil {
		return View{}, err
	} else if ok {
		v.Receipt = &r
	}
	if v.Prechecks, err = store.WarrantPrechecksOf(ctx, s.cfg.DB, w.ID); err != nil {
		return View{}, err
	}
	if detail {
		if v.Transitions, err = store.WarrantTransitionsOf(ctx, s.cfg.DB, w.ID); err != nil {
			return View{}, err
		}
	}
	return v, nil
}

// Claim is an executor's single, final claim on warrant id, naming the hash
// it verified (WR1 section 7, check 11).
func (s *Service) Claim(ctx context.Context, id, hash string) (store.Warrant, error) {
	exec, ok := s.executor(ctx)
	if !ok {
		s.recordRefused(ctx, RefusedExecutor, SurfaceExecutor, "warrant_claim", "")
		return store.Warrant{}, fmt.Errorf("%w: only a configured executor claims warrants", ErrNotExecutor)
	}
	s.Sweep(ctx)
	if err := s.stillAutomatic(ctx, id, exec.Name); err != nil {
		return store.Warrant{}, err
	}
	w, err := store.ClaimWarrant(ctx, s.cfg.DB, id, strings.ToLower(strings.TrimSpace(hash)), exec.Name, s.now())
	switch {
	case errors.Is(err, store.ErrWarrantNotFound), errors.Is(err, store.ErrWarrantAudience):
		return store.Warrant{}, fmt.Errorf("%w: no warrant %s addressed to %s", ErrNotFound, id, exec.Name)
	case errors.Is(err, store.ErrWarrantHash):
		return store.Warrant{}, fmt.Errorf("refused: the hash is not warrant %s's -- do not act on it: %w", id, err)
	case errors.Is(err, store.ErrWarrantClaimed):
		return store.Warrant{}, fmt.Errorf("refused: warrant %s was already claimed, and a claim is final -- do not act on it: %w", id, err)
	case errors.Is(err, store.ErrWarrantExpired):
		return store.Warrant{}, fmt.Errorf("refused: warrant %s has expired -- do not act on it: %w", id, err)
	case errors.Is(err, store.ErrWarrantState):
		return store.Warrant{}, fmt.Errorf("refused: warrant %s is not claimable (%s at the %s tier) -- do not act on it: %w",
			id, w.State, w.Tier, err)
	case err != nil:
		return store.Warrant{}, err
	}
	s.record(ctx, core.EventWarrantClaimed, w, map[string]any{"tier": w.Tier, "executor": w.Executor})
	return w, nil
}

// stillAutomatic refuses an unsigned claim of an automatic-tier warrant
// whose action the owner's tier no longer runs unsigned (the console's switch
// back to signed, or warrants.tiers changed), reissuing it at the signed tier
// first: the switch holds even for a warrant filed before it, whether or not
// Reconcile has run since.
func (s *Service) stillAutomatic(ctx context.Context, id, executor string) error {
	w, ok, err := store.WarrantByID(ctx, s.cfg.DB, id)
	if err != nil || !ok || w.Executor != executor || w.State != store.WarrantRequested || w.Tier != store.WarrantTierAutomatic {
		return err // ClaimWarrant judges every other case in its own words
	}
	tier, err := s.configTier(ctx, w.Catalog, w.Action)
	if err != nil || tier == config.WarrantTierAutomatic {
		return err
	}
	re, err := s.reissue(ctx, w, s.now())
	if err != nil && !errors.Is(err, store.ErrWarrantState) {
		return err
	}
	if re.ID == "" {
		return fmt.Errorf("refused: warrant %s no longer runs unsigned (the owner moved %s/%s to the signed tier) -- do not act on it",
			id, w.Catalog, w.Action)
	}
	return fmt.Errorf("refused: the owner moved %s/%s to the signed tier, so warrant %s was reissued as %s, which waits for "+
		"a signature -- do not act on %s", w.Catalog, w.Action, id, re.ID, id)
}

// MaxReceiptDetail bounds a receipt's detail.
const MaxReceiptDetail = 500

// Receipt is one warrant_receipt.
type Receipt struct {
	ID      string
	Outcome string // executed or refused
	Reason  string
	Detail  string
	Refs    map[string]string
	// Precheck posts Flags on a requested warrant instead.
	Precheck bool
	Flags    []string
}

// Receipt records an executor's receipt for a warrant it claimed, or, with
// Precheck, its flags on a requested warrant it may see.
func (s *Service) Receipt(ctx context.Context, r Receipt) (store.Warrant, error) {
	exec, ok := s.executor(ctx)
	if !ok {
		s.recordRefused(ctx, RefusedExecutor, SurfaceExecutor, "warrant_receipt", "")
		return store.Warrant{}, fmt.Errorf("%w: only a configured executor sends receipts", ErrNotExecutor)
	}
	w, found, err := store.WarrantByID(ctx, s.cfg.DB, r.ID)
	if err != nil {
		return store.Warrant{}, err
	}
	if !found || w.Executor != exec.Name {
		return store.Warrant{}, fmt.Errorf("%w: no warrant %s addressed to %s", ErrNotFound, r.ID, exec.Name)
	}
	if r.Precheck {
		return s.precheck(ctx, exec, w, r.Flags)
	}
	if r.Outcome == store.WarrantOutcomeRefused && !validCode(r.Reason) {
		return store.Warrant{}, fmt.Errorf("%w: a refused receipt names its reason code (e.g. precondition:head_unchanged, "+
			"object_mismatch, or a verification code)", ErrInvalid)
	}
	if r.Reason != "" && !validCode(r.Reason) {
		return store.Warrant{}, fmt.Errorf("%w: reason %q is not a code ([a-z][a-z0-9_]*, optionally :[a-z][a-z0-9_]*)", ErrInvalid, r.Reason)
	}
	if utf8.RuneCountInString(r.Detail) > MaxReceiptDetail {
		return store.Warrant{}, fmt.Errorf("%w: detail is at most %d characters", ErrInvalid, MaxReceiptDetail)
	}
	refs, err := jcs.Encode(orEmptyRefs(r.Refs))
	if err != nil {
		return store.Warrant{}, fmt.Errorf("%w: refs: %w", ErrInvalid, err)
	}
	out, err := store.RecordWarrantReceipt(ctx, s.cfg.DB, store.WarrantReceipt{Warrant: w.ID, Executor: exec.Name,
		Outcome: r.Outcome, Reason: r.Reason, Detail: r.Detail, Refs: string(refs), At: s.now()})
	if errors.Is(err, store.ErrWarrantReceipt) {
		return out, fmt.Errorf("%w: warrant %s is %s: a receipt follows your claim, once", ErrInvalid, w.ID, out.State)
	}
	if err != nil {
		return store.Warrant{}, err
	}
	kind, payload := core.EventWarrantExecuted, map[string]any{"executor": exec.Name}
	if out.State == store.WarrantRefused {
		kind, payload["warrant_reason"] = core.EventWarrantRefused, r.Reason
	}
	s.record(ctx, kind, out, payload)
	return out, nil
}

func (s *Service) precheck(ctx context.Context, exec config.WarrantExecutor, w store.Warrant, flags []string) (store.Warrant, error) {
	if w.State != store.WarrantRequested || !w.Cleared {
		return store.Warrant{}, fmt.Errorf("%w: prechecks go on a requested warrant you may see before its signature", ErrInvalid)
	}
	for _, f := range flags {
		if !validCode(f) {
			return store.Warrant{}, fmt.Errorf("%w: flag %q is not a code", ErrInvalid, f)
		}
	}
	if len(flags) > 32 {
		return store.Warrant{}, fmt.Errorf("%w: at most 32 flags", ErrInvalid)
	}
	raw, err := jcs.Encode(orNoFlags(flags))
	if err != nil {
		return store.Warrant{}, err
	}
	if err := store.AddWarrantPrecheck(ctx, s.cfg.DB, store.WarrantPrecheck{Warrant: w.ID, Executor: exec.Name,
		Flags: string(raw), At: s.now()}); err != nil {
		return store.Warrant{}, err
	}
	return w, nil
}

// CatalogResult is what declaring a catalog did.
type CatalogResult struct {
	Name       string   `json:"name"`
	Hash       string   `json:"hash"`
	Changed    bool     `json:"changed"`
	Superseded []string `json:"superseded,omitempty"`
}

// DeclareCatalog declares or replaces the caller's catalog (WR1 section 5):
// the document parses under the closed schema subset (warrant.ParseCatalog),
// names the caller as its executor, and is one of the catalogs its config
// entry lists. A new version supersedes the unsigned warrants made under an
// older one.
func (s *Service) DeclareCatalog(ctx context.Context, doc []byte) (CatalogResult, error) {
	exec, ok := s.executor(ctx)
	if !ok {
		s.recordRefused(ctx, RefusedExecutor, SurfaceExecutor, "warrant_catalog", "")
		return CatalogResult{}, fmt.Errorf("%w: only a configured executor declares catalogs", ErrNotExecutor)
	}
	cat, err := warrant.ParseCatalog(doc)
	if err != nil {
		return CatalogResult{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	switch {
	case cat.Executor != exec.Name:
		return CatalogResult{}, fmt.Errorf("%w: the catalog names executor %s, and this connection is %s", ErrInvalid, cat.Executor, exec.Name)
	case !slices.Contains(exec.Catalogs, cat.Name):
		return CatalogResult{}, fmt.Errorf("%w: catalog %s is not one warrants.executors lists for %s ([%s])", ErrInvalid, cat.Name,
			exec.Name, strings.Join(exec.Catalogs, ", "))
	}
	decl, err := store.DeclareWarrantCatalog(ctx, s.cfg.DB, store.WarrantCatalog{Hash: cat.HashHex(), Name: cat.Name,
		Executor: exec.Name, Canonical: cat.Canonical()}, s.now())
	if err != nil {
		return CatalogResult{}, err
	}
	res := CatalogResult{Name: cat.Name, Hash: cat.HashHex(), Changed: decl.Changed}
	for _, w := range decl.Superseded {
		res.Superseded = append(res.Superseded, w.ID)
		s.record(ctx, core.EventWarrantSuperseded, w, map[string]any{"warrant_reason": store.WarrantReasonCatalogChange})
	}
	if decl.Changed {
		s.recordEvent(ctx, core.Event{Kind: core.EventWarrantCatalog, Payload: map[string]any{"catalog": cat.Name,
			"executor": exec.Name, "superseded": len(decl.Superseded)}})
	}
	return res, nil
}

// record records a warrant event: the warrant as item, its project, and the
// allowlisted names (catalog, warrant_action) beside extra.
func (s *Service) record(ctx context.Context, kind core.EventKind, w store.Warrant, extra map[string]any) {
	payload := map[string]any{"catalog": w.Catalog, "warrant_action": w.Action}
	maps.Copy(payload, extra)
	s.recordEvent(ctx, core.Event{Kind: kind, ProjectSlug: w.Project, ItemID: w.ID, Payload: payload})
}

func (s *Service) recordEvent(ctx context.Context, e core.Event) {
	if s.cfg.Events == nil {
		return
	}
	if _, err := s.cfg.Events.Record(context.WithoutCancel(ctx), e); err != nil {
		s.logger.Warn("warrants: record event", "kind", e.Kind, "error", err)
	}
}

// Sweep settles warrants past their expiry (requested or signed become
// expired, each requester told) and records warrant.expiring once for each
// signed warrant within warrants.expiring_lead of its expiry. Every read of
// the queue runs it first, and serve runs it on a schedule (Run).
func (s *Service) Sweep(ctx context.Context) {
	now := s.now()
	expired, err := store.ExpireWarrants(ctx, s.cfg.DB, now)
	if err != nil {
		s.logger.Warn("warrants: expire", "error", err)
	}
	for _, w := range expired {
		s.record(ctx, core.EventWarrantExpired, w, nil)
	}
	lead := time.Duration(s.cfg.Warrants.ExpiringLead)
	if lead <= 0 || s.cfg.Events == nil {
		return
	}
	signed, err := store.ListWarrants(ctx, s.cfg.DB, store.WarrantFilter{States: []string{store.WarrantSigned}, Limit: -1})
	if err != nil {
		s.logger.Warn("warrants: expiring", "error", err)
		return
	}
	for _, w := range signed {
		if w.ExpiresAt.Sub(now) > lead {
			continue
		}
		if _, _, err := s.cfg.Events.RecordOnce(context.WithoutCancel(ctx), core.Event{Kind: core.EventWarrantExpiring,
			ProjectSlug: w.Project, ItemID: w.ID, Payload: map[string]any{"catalog": w.Catalog, "warrant_action": w.Action}}); err != nil {
			s.logger.Warn("warrants: record warrant.expiring", "error", err)
		}
	}
}

// Run sweeps every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.cfg.Enabled == nil || s.cfg.Enabled(ctx) {
				s.Sweep(ctx)
			}
		}
	}
}

func principalWords(name string) string {
	if name == "" {
		return "no requester principal"
	}
	return "principal " + name
}

func actionsWords(actions []string) string {
	if len(actions) == 0 {
		return ""
	}
	return ", narrowed to [" + strings.Join(actions, ", ") + "]"
}

func orEmptyRefs(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func orNoFlags(f []string) []string {
	if f == nil {
		return []string{}
	}
	return f
}

// validCode accepts a reason or flag code: snake_case, optionally one
// ":"-qualified part, at most 128 bytes in all.
func validCode(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	head, tail, qualified := strings.Cut(s, ":")
	return snake(head) && (!qualified || snake(tail))
}

func snake(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}
