package console

// The Warrants screen (the warrants optional feature; design note WR1,
// sections 2, 3 and 5): the queue of warrants waiting for the owner's
// signature, with the history; a warrant's own page, rendered from its
// canonical bytes (warrants_fields.go); a batch's page; and the owner's
// decisions -- sign with a passkey (an assertion over the warrant's hash, kept
// as the proof an executor verifies offline), attach an external SSH
// signature, decline, revoke.
//
// It exists only under peer_auth (Config.Warrants set: every requester and
// executor is an account the socket names) and only while the feature is on.
// With peer_auth off every route is a 404 and nothing shows; with the feature
// off a route answers the "switched off" page, as every optional feature's
// screen does.
//
// Every route is the owner's alone. A process an agent started, and a paired
// device, are refused (refusedFromAgent), GETs included: the page exists for
// the owner's signature, and an agent reads its own warrants with
// warrant_list. A cookie write proves its origin like every console POST
// (auth). Nothing here is an access request: the in-session Touch ID dialog
// and seam approve, which prove the owner to Seamless but leave no signature
// an executor can check (WR1 section 2.3), never sign a warrant.

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// WarrantsView is what the Warrants screen needs of the daemon's warrants
// service (*warrants.Service): the owner's decisions and what the page says
// about them. Reads go through the request's own handle (s.db), so a locked
// project's warrants are absent from them.
type WarrantsView interface {
	// Sweep settles warrants past their expiry before the queue is read.
	Sweep(ctx context.Context)
	Challenge(ctx context.Context, t warrants.Target) ([32]byte, error)
	AttachPasskeyProof(ctx context.Context, t warrants.Target, approverCredential string, a warrants.PasskeyAssertion) ([]store.Warrant, error)
	AttachSSHSig(ctx context.Context, t warrants.Target, armored []byte) ([]store.Warrant, error)
	Decline(ctx context.Context, id, by string) (store.Warrant, error)
	Revoke(ctx context.Context, id, by string) (store.Warrant, error)
	CreateBatch(ctx context.Context, ids []string) (store.WarrantBatch, error)
	AcceptedProofs(ctx context.Context, w store.Warrant) ([]string, error)
	MaxBatch() int
	ChecksSSHSigners() bool
	// The re-check a sign page asks for (warrants_recheck.go).
	Recheckable(ctx context.Context, w store.Warrant) (bool, error)
	AskRecheck(ctx context.Context, ws []store.Warrant) (time.Time, int, error)
	Rechecked(id string, asked time.Time) (time.Time, bool)
	RecheckPace(ws ...store.Warrant) (slow, lapse time.Duration)
}

// warrantsScreen is the Warrants screen's registry entry. Like Devices it is
// not in screens: a console without peer_auth has no such page, so its
// sidebar, palette and docs matrix never name it. withWarrantsScreen places
// it, in the Work group, while the feature is on. Its chord is u.
var warrantsScreen = screen{ID: "warrants", Label: "Warrants", Icon: "shield-check", Href: warrantsPath, Group: groupWork, Key: "u",
	Min: levelBasic, Feature: features.Warrants, NavRow: true, Badge: "warrants", BadgeKind: badgeQueue,
	BadgeTitle: "Warrants waiting for your signature"}

// warrantsPath is the screen's address; a warrant's or a batch's page is
// warrantsPath/<id>.
const warrantsPath = "/console/warrants"

// warrantsOffWords is the 404's sentence with peer_auth off.
const warrantsOffWords = "warrants need peer_auth, which runs the daemon as an account of its own, and it is off on this install"

// warrantsOn reports whether the Warrants screen is offered: peer_auth is on
// (the service exists) and so is the feature.
func (s *Service) warrantsOn(feats config.Features) bool {
	return s.cfg.Warrants != nil && features.Enabled(feats, features.Warrants)
}

// withWarrantsScreen returns visible with the Warrants screen after the Work
// group's last entry when on, or visible itself.
func withWarrantsScreen(visible []screen, on bool) []screen {
	if !on {
		return visible
	}
	at := -1
	for i, sc := range visible {
		if sc.Group == groupWork {
			at = i
		}
	}
	if at < 0 {
		return beforeTail(visible, []screen{warrantsScreen})
	}
	return slices.Concat(visible[:at+1:at+1], []screen{warrantsScreen}, visible[at+1:])
}

// warrantRoute guards every Warrants route, inside the feature's gate: a 404
// with peer_auth off, and a refusal for a process an agent started or a
// paired device.
func (s *Service) warrantRoute(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Warrants == nil {
			s.notFound(w, r, warrantsOffWords)
			return
		}
		if refusedFromAgent(w, r) {
			return
		}
		next(w, r)
	}
}

// warrantsAwaiting counts the warrants waiting for the owner's signature
// through db (the request's handle): the sidebar's Warrants badge and the
// Overview's warrant-signature item both read it. Its predicate
// (store.Warrant.AwaitsSignature, the queue's own) and its read
// (store.WarrantsAwaitingSignature) are the owner briefing's WARRANTS line's
// too.
func warrantsAwaiting(ctx context.Context, db *sql.DB, now time.Time) (int, error) {
	rows, err := store.WarrantsAwaitingSignature(ctx, db, now)
	return len(rows), err
}

// needWarrantSignature is the Overview's item kind for the warrants waiting
// for the owner's signature (needs.go's kinds).
const needWarrantSignature = "warrant-signature"

// needWarrantSignatures is the Overview's item for the warrants waiting for
// the owner's signature, while the Warrants screen is offered: the sidebar's
// Warrants badge counts the same read (warrantsAwaiting, over
// store.Warrant.AwaitsSignature) through the same handle, so a locked project's warrants
// are absent from both. Signing is a ceremony on a warrant's (or a batch's)
// own page, so the item links to the queue's waiting group and acts on
// nothing: its requester waits until then.
func (s *Service) needWarrantSignatures(ctx context.Context, now time.Time) []attnCard {
	if !s.warrantsOn(s.effectiveFeatures(ctx)) {
		return nil
	}
	n, err := warrantsAwaiting(ctx, s.db(ctx), now)
	if err != nil {
		s.logger.Warn("console: warrants for the needs strip", "error", err)
		return nil
	}
	if n == 0 {
		return nil
	}
	return []attnCard{{
		Kind: needWarrantSignature, Sev: "warn", Icon: "shield-check", Count: n, Blocking: true,
		Title: plural(n, "warrant waits for your signature", "warrants wait for your signature"),
		Sub:   "an executor acts only once you sign · or decline it",
		Href:  warrantsPath + "#awaiting",
	}}
}

// ---------------------------------------------------------------------------
// The queue
// ---------------------------------------------------------------------------

// wrRow is one warrant in the queue or the history.
type wrRow struct {
	ID       string `json:"id"`
	Hash     string `json:"hash"`
	Catalog  string `json:"catalog"`
	Action   string `json:"action"`
	Executor string `json:"executor"`
	// Title is the catalog's title for the action: the executor's words.
	Title     string    `json:"title,omitempty"`
	Kind      string    `json:"kind"`
	Tier      string    `json:"tier"`
	State     string    `json:"state"`
	Requester string    `json:"requester"`
	Mission   string    `json:"mission,omitempty"`
	Project   string    `json:"project,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	UpdatedAt time.Time `json:"updated_at"`
	ClaimedBy string    `json:"claimed_by,omitempty"`
	Batch     string    `json:"batch,omitempty"`
	// Batchable says it may join a batch: it waits for a signature, its
	// action is batchable in its catalog, and it renews nothing (W4).
	Batchable bool `json:"batchable"`
	// NoReceipt is the claimed warrant past its expiry with no receipt.
	NoReceipt bool `json:"no_receipt,omitempty"`
	// Flags are the executor's latest prechecks.
	Flags []string `json:"flags,omitempty"`
	// Target is the warrant's target, the field that says where it acts:
	// what tells two requests for one action apart in a list. Empty when
	// the stored bytes do not parse.
	Target []wrField `json:"target"`
}

// ShortHash is the hash's first twelve hex digits.
func (r wrRow) ShortHash() string { return wrShort(r.Hash) }

// TitleHTML is the action's title drawn for the page.
func (r wrRow) TitleHTML() template.HTML { return wrShown(r.Title, false) }

// MissionHTML is the requester's self-reported mission drawn for the page.
func (r wrRow) MissionHTML() template.HTML { return wrShown(r.Mission, false) }

func wrShort(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// wrQueueData is the Warrants screen.
type wrQueueData struct {
	View string `json:"view"` // "queue"
	// Awaiting waits for the owner's signature; Automatic waits for its
	// executor, no signature needed; Signed is signed and not yet claimed
	// (revocable); Claimed is claimed and waiting for a receipt.
	Awaiting  []wrRow `json:"awaiting"`
	Automatic []wrRow `json:"automatic"`
	Signed    []wrRow `json:"signed"`
	Claimed   []wrRow `json:"claimed"`
	// History is every settled warrant, newest first: HistoryShown of them,
	// More when there are others (?history=all shows them all).
	History []wrRow `json:"history"`
	More    bool    `json:"more"`
	All     bool    `json:"all"`
	// MaxBatch is warrants.max_batch; Batchable counts the awaiting
	// warrants that may join a batch.
	MaxBatch  int `json:"max_batch"`
	Batchable int `json:"batchable"`
}

// wrHistoryPage is how many settled warrants the queue shows by default.
const wrHistoryPage = 50

// wrCatalogs caches the catalog versions one request reads, by hash.
type wrCatalogs struct {
	ctx  context.Context
	db   *sql.DB
	seen map[string]*warrant.Catalog
}

func newWRCatalogs(ctx context.Context, db *sql.DB) *wrCatalogs {
	return &wrCatalogs{ctx: ctx, db: db, seen: map[string]*warrant.Catalog{}}
}

// of is the catalog version hash names, nil when it is not recorded or does
// not parse.
func (c *wrCatalogs) of(hash string) *warrant.Catalog {
	if cat, ok := c.seen[hash]; ok {
		return cat
	}
	var cat *warrant.Catalog
	if row, ok, err := store.WarrantCatalogByHash(c.ctx, c.db, hash); err == nil && ok {
		if parsed, err := warrant.ParseCatalog(row.Canonical); err == nil {
			cat = parsed
		}
	}
	c.seen[hash] = cat
	return cat
}

// action is w's action in the catalog version it was made against, nil when
// that version is not recorded.
func (c *wrCatalogs) action(w store.Warrant) *warrant.Action {
	cat := c.of(w.CatalogHash)
	if cat == nil {
		return nil
	}
	a, ok := cat.Action(w.Action)
	if !ok {
		return nil
	}
	return a
}

// wrFlags reads a precheck's flags (a JSON array of codes, which the
// service validated before storing it).
func wrFlags(raw string) ([]string, error) {
	var out []string
	if raw == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("console: a stored precheck's flags: %w", err)
	}
	return out, nil
}

// wrRowOf is w as the queue lists it.
func (s *Service) wrRowOf(ctx context.Context, cats *wrCatalogs, w store.Warrant, now time.Time) (wrRow, error) {
	row := wrRow{
		ID: w.ID, Hash: w.Hash, Catalog: w.Catalog, Action: w.Action, Executor: w.Executor, Kind: w.Kind, Tier: w.Tier,
		State: w.State, Requester: w.RequesterAccount, Mission: w.Mission, Project: w.Project, CreatedAt: w.CreatedAt,
		ExpiresAt: w.ExpiresAt, UpdatedAt: w.UpdatedAt, ClaimedBy: w.ClaimedBy, Batch: w.Batch, NoReceipt: w.NoReceipt(now),
	}
	a := cats.action(w)
	if a != nil {
		row.Title = a.Title
	}
	row.Target = []wrField{}
	if parsed, err := warrant.ParseWarrant(w.Canonical); err == nil {
		row.Target = wrStringFields(parsed.Target)
	}
	row.Batchable = w.AwaitsSignature(now) && w.Renews == "" && a != nil && a.Batchable
	if w.State == store.WarrantRequested {
		checks, err := store.WarrantPrechecksOf(ctx, cats.db, w.ID)
		if err != nil {
			return wrRow{}, err
		}
		if len(checks) > 0 {
			if row.Flags, err = wrFlags(checks[len(checks)-1].Flags); err != nil {
				return wrRow{}, err
			}
		}
	}
	return row, nil
}

// warrantsQueue is GET /console/warrants.
func (s *Service) warrantsQueue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s.cfg.Warrants.Sweep(ctx)
	now := time.Now().UTC()
	db := s.db(ctx)
	cats := newWRCatalogs(ctx, db)
	d := wrQueueData{View: "queue", Awaiting: []wrRow{}, Automatic: []wrRow{}, Signed: []wrRow{}, Claimed: []wrRow{},
		History: []wrRow{}, MaxBatch: s.cfg.Warrants.MaxBatch(), All: r.URL.Query().Get("history") == "all"}
	open, err := store.ListWarrants(ctx, db, store.WarrantFilter{
		States: []string{store.WarrantRequested, store.WarrantSigned, store.WarrantClaimed}, Limit: -1})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, wr := range open {
		row, err := s.wrRowOf(ctx, cats, wr, now)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		switch {
		case wr.AwaitsSignature(now):
			d.Awaiting = append(d.Awaiting, row)
			if row.Batchable {
				d.Batchable++
			}
		case wr.State == store.WarrantRequested && wr.Tier == store.WarrantTierAutomatic:
			d.Automatic = append(d.Automatic, row)
		case wr.State == store.WarrantSigned:
			d.Signed = append(d.Signed, row)
		case wr.State == store.WarrantClaimed:
			d.Claimed = append(d.Claimed, row)
		}
	}
	var settled []string
	for _, st := range store.WarrantStates {
		if store.WarrantFinal(st) {
			settled = append(settled, st)
		}
	}
	limit := wrHistoryPage + 1
	if d.All {
		limit = -1
	}
	past, err := store.ListWarrants(ctx, db, store.WarrantFilter{States: settled, Limit: limit})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !d.All && len(past) > wrHistoryPage {
		past, d.More = past[:wrHistoryPage], true
	}
	for _, wr := range past {
		row, err := s.wrRowOf(ctx, cats, wr, now)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.History = append(d.History, row)
	}
	s.render(w, r, "warrants", pageData{Title: "Warrants", Active: "warrants", Data: d})
}

// ---------------------------------------------------------------------------
// A warrant's page, and a batch's
// ---------------------------------------------------------------------------

// wrRef is what a page's {id} names: a warrant, or a batch, read through
// the request's handle.
type wrRef struct {
	target warrants.Target
	w      store.Warrant
	batch  store.WarrantBatch
	// members are a batch's warrants in its order, as the handle shows
	// them; hidden counts those it does not (a locked project's).
	members []store.Warrant
	hashes  []string
	hidden  int
}

func (ref wrRef) isBatch() bool { return ref.target.Batch != "" }

// warrantRef resolves id through the request's handle; ok is false when it
// names neither a warrant nor a batch this request may read.
func (s *Service) warrantRef(ctx context.Context, id string) (wrRef, bool, error) {
	db := s.db(ctx)
	if w, ok, err := store.WarrantByID(ctx, db, id); err != nil || ok {
		return wrRef{target: warrants.Target{Warrant: id}, w: w}, ok, err
	}
	b, ok, err := store.WarrantBatchByID(ctx, db, id)
	if err != nil || !ok {
		return wrRef{}, false, err
	}
	parsed, err := warrant.ParseBatch(b.Canonical)
	if err != nil {
		return wrRef{}, false, fmt.Errorf("console: stored batch %s: %w", b.ID, err)
	}
	ref := wrRef{target: warrants.Target{Batch: id}, batch: b, hashes: parsed.Warrants}
	for _, h := range parsed.Warrants {
		m, found, err := store.WarrantByHash(ctx, db, h)
		if err != nil {
			return wrRef{}, false, err
		}
		if !found {
			ref.hidden++
			continue
		}
		ref.members = append(ref.members, m)
	}
	return ref, true, nil
}

// wrNotFoundWords is a missing warrant's sentence.
func wrNotFoundWords(id string) string {
	return "No warrant or batch " + id + " this console shows: it may not exist, or it was filed from a locked project, " +
		"which shows here once you unlock it in this browser."
}

// warrantRefOr404 is warrantRef for a route, answering the 404 itself.
func (s *Service) warrantRefOr404(w http.ResponseWriter, r *http.Request) (wrRef, bool) {
	id := r.PathValue("id")
	ref, ok, err := s.warrantRef(r.Context(), id)
	switch {
	case err != nil:
		s.serverError(w, r, err)
		return wrRef{}, false
	case !ok:
		s.notFound(w, r, wrNotFoundWords(id))
		return wrRef{}, false
	}
	return ref, true
}

// wrPasskey is what the page says about signing with a passkey here.
type wrPasskey struct {
	// Accepted says the warrant accepts a passkey proof at all.
	Accepted bool `json:"accepted"`
	// On says passkeys are configured; Has that one is enrolled under the
	// relying party (only those sign, as only those are exported); OnOrigin
	// that this page was loaded from a passkey origin, Origin the first.
	On       bool   `json:"on"`
	Has      bool   `json:"has"`
	OnOrigin bool   `json:"-"`
	Origin   string `json:"-"`
	// Browser is false for a bearer or socket caller: a ceremony needs a
	// browser.
	Browser bool `json:"-"`
}

// Ready says the page can run the ceremony.
func (p wrPasskey) Ready() bool { return p.Accepted && p.On && p.Has && p.OnOrigin && p.Browser }

// wrSigning is a page's signing controls: what it may do now and how.
type wrSigning struct {
	// Open says it waits for a signature: requested, signed tier, unexpired,
	// every member visible for a batch.
	Open       bool      `json:"open"`
	ProofKinds []string  `json:"proof_kinds"`
	Passkey    wrPasskey `json:"passkey"`
	// SSHSig says an SSHSIG proof is accepted; ChecksSigners that
	// warrants.ssh_signers checks its key before it is stored.
	SSHSig        bool `json:"sshsig"`
	ChecksSigners bool `json:"checks_signers"`
	// Why is what stops a signature, when Open is false.
	Why string `json:"why,omitempty"`
	// Base is the page's own address, under which its ceremony and its
	// signature are posted.
	Base string `json:"-"`
	// File is the canonical bytes' download name; KeygenCommand signs that
	// file with ssh-keygen, SignCommand does it all with seam.
	File          string `json:"file"`
	KeygenCommand string `json:"keygen_command"`
	SignCommand   string `json:"sign_command"`
	// Recheck is the executor's fresh look the page asks for when it opens
	// (warrants_recheck.go); nil where the executor posts no prechecks before
	// a signature.
	Recheck *wrRecheck `json:"recheck,omitempty"`
}

// wrProofRow is one stored proof.
type wrProofRow struct {
	Kind       string `json:"kind"`
	Covers     string `json:"covers"`
	Credential string `json:"credential"`
	// CredentialName is an approver passkey's name, when the credential is
	// one this console lists.
	CredentialName string    `json:"credential_name,omitempty"`
	Checked        string    `json:"checked"`
	AddedAt        time.Time `json:"added_at"`
}

// wrWarrantData is a warrant's page: every field from its canonical bytes.
type wrWarrantData struct {
	View   string   `json:"view"` // "warrant"
	ID     string   `json:"id"`
	Hash   string   `json:"hash"`
	Groups []string `json:"-"`
	State  string   `json:"state"`
	// Parsed is false when the stored bytes do not parse as a warrant,
	// which nothing should sign: Problem says why.
	Parsed  bool   `json:"parsed"`
	Problem string `json:"problem,omitempty"`
	Kind    string `json:"kind"`
	Tier    string `json:"tier"`
	// Executor is the audience; Catalog, Action and CatalogHash name what it
	// runs, against which catalog version.
	Executor    string `json:"executor"`
	Catalog     string `json:"catalog"`
	CatalogHash string `json:"catalog_hash"`
	Action      string `json:"action"`
	// The executor's description of its catalog and of the action, from the
	// catalog version the warrant names; CatalogKnown is false when that
	// version is not recorded.
	CatalogKnown       bool             `json:"catalog_known"`
	CatalogDescription string           `json:"catalog_description,omitempty"`
	ActionTitle        string           `json:"action_title,omitempty"`
	ActionDescription  string           `json:"action_description,omitempty"`
	Params             []wrField        `json:"params"`
	Target             []wrField        `json:"target"`
	Objects            []wrObject       `json:"objects"`
	Preconditions      []wrPrecondition `json:"preconditions"`
	Scope              *wrScope         `json:"scope,omitempty"`
	Chain              string           `json:"chain,omitempty"`
	Renews             string           `json:"renews,omitempty"`
	Attachments        []wrField        `json:"attachments,omitempty"`
	IssuedAt           time.Time        `json:"issued_at"`
	ExpiresAt          time.Time        `json:"expires_at"`
	Expired            bool             `json:"expired"`
	Nonce              string           `json:"nonce"`
	// The requester, as Seamless identified it; Mission is self-reported.
	Principal string `json:"principal"`
	Session   string `json:"session"`
	Mission   string `json:"mission,omitempty"`
	Project   string `json:"project,omitempty"`
	// Justification is the requester's words, quoted.
	Justification string `json:"justification"`
	// Prechecks are the flags the executor posted, newest last.
	Prechecks   []wrPrecheckRow           `json:"prechecks"`
	Proofs      []wrProofRow              `json:"proofs"`
	Batch       string                    `json:"batch,omitempty"`
	Receipt     *store.WarrantReceipt     `json:"receipt,omitempty"`
	NoReceipt   bool                      `json:"no_receipt"`
	ClaimedBy   string                    `json:"claimed_by,omitempty"`
	Transitions []store.WarrantTransition `json:"transitions"`
	// Canonical is the bytes the owner signs, as text.
	Canonical string    `json:"canonical"`
	Signing   wrSigning `json:"signing"`
	// CanDecline and CanRevoke are the owner's tightenings, neither needing
	// a proof: decline a requested warrant, revoke a signed one no executor
	// has claimed.
	CanDecline bool `json:"can_decline"`
	CanRevoke  bool `json:"can_revoke"`
	// ChainBox is a scope warrant's renewal chain and its Renew link
	// (warrantChainBox, warrant_renewal.go); nil for any other warrant.
	ChainBox *wrChainBox `json:"chain_box,omitempty"`
}

// wrPrecheckRow is one precheck, or several in a row from one executor whose
// flags are the same: At is then the newest one's.
type wrPrecheckRow struct {
	Executor string    `json:"executor"`
	Flags    []string  `json:"flags"`
	At       time.Time `json:"at"`
}

// Strings drawn for the page, with escapes marked.
func (d wrWarrantData) JustificationHTML() template.HTML { return wrShown(d.Justification, true) }
func (d wrWarrantData) MissionHTML() template.HTML       { return wrShown(d.Mission, false) }
func (d wrWarrantData) ActionTitleHTML() template.HTML   { return wrShown(d.ActionTitle, false) }
func (d wrWarrantData) ActionDescriptionHTML() template.HTML {
	return wrShown(d.ActionDescription, false)
}
func (d wrWarrantData) CatalogDescriptionHTML() template.HTML {
	return wrShown(d.CatalogDescription, false)
}
func (d wrWarrantData) CanonicalHTML() template.HTML { return wrShown(d.Canonical, false) }
func (d wrWarrantData) PrincipalHTML() template.HTML { return wrShown(d.Principal, false) }
func (d wrWarrantData) SessionHTML() template.HTML   { return wrShown(d.Session, false) }

// Live says it still waits on someone: the owner, or its executor.
func (d wrWarrantData) Live() bool { return !store.WarrantFinal(d.State) }

// warrantPage is GET /console/warrants/{id}: a warrant's page, or a batch's.
func (s *Service) warrantPage(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.warrantRefOr404(w, r)
	if !ok {
		return
	}
	if ref.isBatch() {
		d, err := s.wrBatchData(r, ref)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, "warrants", pageData{Title: "Batch of " + plural(len(ref.hashes), "warrant", "warrants"), Active: "warrants", Data: d})
		return
	}
	d, err := s.wrWarrantDataFor(r, ref.w)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	title := d.Catalog + "/" + d.Action
	if d.ActionTitle != "" {
		title = wrPlain(d.ActionTitle)
	}
	s.render(w, r, "warrants", pageData{Title: "Warrant: " + title, Active: "warrants", Data: d})
}

// wrSigningFor is a page's signing controls, for the warrants it would sign.
func (s *Service) wrSigningFor(r *http.Request, file, target string, members []store.Warrant, hidden int) (wrSigning, error) {
	ctx := r.Context()
	now := time.Now().UTC()
	sg := wrSigning{File: file, Base: warrantsPath + "/" + target, ChecksSigners: s.cfg.Warrants.ChecksSSHSigners(), ProofKinds: []string{}}
	sg.KeygenCommand = "ssh-keygen -Y sign -n " + warrant.Namespace + " -f <your key> " + file
	sg.SignCommand = "seam warrant sign " + target + " --key <your key>"
	sg.Open = len(members) > 0 && hidden == 0
	var kinds []string
	for i, m := range members {
		if !m.AwaitsSignature(now) {
			sg.Open = false
			switch {
			case m.Tier != store.WarrantTierSigned:
				sg.Why = "It runs at the automatic tier: no signature is needed."
			case m.State != store.WarrantRequested:
				sg.Why = "It is " + m.State + ": only a warrant waiting for a signature is signed."
			default:
				sg.Why = "It expired before it was signed."
			}
			if len(members) > 1 {
				sg.Why = "Warrant " + m.ID + " no longer waits for a signature, so the batch cannot be signed: sign the others alone, or in a new batch."
			}
			break
		}
		got, err := s.cfg.Warrants.AcceptedProofs(ctx, m)
		if err != nil {
			return wrSigning{}, err
		}
		if i == 0 {
			kinds = got
		} else {
			kinds = slices.DeleteFunc(kinds, func(k string) bool { return !slices.Contains(got, k) })
		}
	}
	if hidden > 0 {
		sg.Why = plural(hidden, "warrant", "warrants") + " in this batch belong to a locked project: unlock it in this browser to review and sign them."
	}
	if !sg.Open {
		return sg, nil
	}
	if kinds == nil {
		kinds = []string{}
	}
	sg.ProofKinds = kinds
	sg.SSHSig = slices.Contains(kinds, warrant.ProofSSHSIG)
	sg.Passkey.Accepted = slices.Contains(kinds, warrant.ProofPasskey)
	if len(kinds) == 0 {
		sg.Open = false
		sg.Why = "No proof kind its catalog accepts is one the owner's tier allows, so nothing can sign it."
	}
	if a := s.cfg.Approvals; a != nil {
		sg.Passkey.On = a.PasskeysOn()
		rpID, origins := a.RelyingParty()
		if len(origins) > 0 {
			sg.Passkey.Origin = origins[0]
		}
		sg.Passkey.OnOrigin = slices.Contains(origins, requestOrigin(r))
		creds, err := store.ApproverCredentials(ctx, s.writeDB(), store.ApproverPasskey)
		if err != nil {
			return wrSigning{}, err
		}
		sg.Passkey.Has = slices.ContainsFunc(creds, func(c store.ApproverCredential) bool { return c.RPID == rpID })
	}
	sg.Passkey.Browser = s.classify(r) == credCookie
	var err error
	sg.Recheck, err = s.wrRecheckFor(ctx, members)
	return sg, err
}

// wrWarrantDataFor builds w's page from its canonical bytes.
func (s *Service) wrWarrantDataFor(r *http.Request, w store.Warrant) (wrWarrantData, error) {
	ctx := r.Context()
	db := s.db(ctx)
	now := time.Now().UTC()
	d := wrWarrantData{
		View: "warrant", ID: w.ID, Hash: w.Hash, Groups: wrGroups(w.Hash, 8), State: w.State, Kind: w.Kind, Tier: w.Tier,
		Executor: w.Executor, Catalog: w.Catalog, CatalogHash: w.CatalogHash, Action: w.Action, Project: w.Project,
		ExpiresAt: w.ExpiresAt, IssuedAt: w.CreatedAt, Batch: w.Batch, ClaimedBy: w.ClaimedBy, NoReceipt: w.NoReceipt(now),
		Canonical: string(w.Canonical), Params: []wrField{}, Target: []wrField{}, Objects: []wrObject{},
		Preconditions: []wrPrecondition{}, Prechecks: []wrPrecheckRow{}, Proofs: []wrProofRow{},
		Transitions: []store.WarrantTransition{},
	}
	d.Expired = !now.Before(w.ExpiresAt)
	cats := newWRCatalogs(ctx, db)
	a := cats.action(w)
	if cat := cats.of(w.CatalogHash); cat != nil {
		d.CatalogKnown, d.CatalogDescription = true, cat.Description
	}
	if a != nil {
		d.ActionTitle, d.ActionDescription = a.Title, a.Description
	}
	parsed, err := warrant.ParseWarrant(w.Canonical)
	switch {
	case err != nil:
		d.Problem = "Its stored bytes do not parse as a warrant (" + err.Error() + "), so nothing here can sign it."
	case warrant.HashHex(w.Canonical) != w.Hash || parsed.ID != w.ID:
		d.Problem = "Its stored bytes do not match its record, so nothing here can sign it."
	default:
		d.Parsed = true
		d.Kind, d.Tier, d.Executor, d.Catalog, d.CatalogHash, d.Action = parsed.Kind, parsed.Tier, parsed.Audience,
			parsed.Catalog, parsed.CatalogHash, parsed.Action
		d.Params = wrFieldsOf(parsed.Params)
		d.Target = wrStringFields(parsed.Target)
		d.Objects = wrObjectsOf(parsed.Objects)
		d.Preconditions = wrPreconditionsOf(parsed.Preconditions, a)
		d.Scope = wrScopeOf(parsed.Scope)
		d.Chain, d.Renews = parsed.Chain, parsed.Renews
		for _, at := range parsed.Attachments {
			d.Attachments = append(d.Attachments, wrField{Name: at.Note, Value: at.SHA256, String: true})
		}
		d.IssuedAt, d.ExpiresAt, d.Nonce = parsed.IssuedAt, parsed.ExpiresAt, parsed.Nonce
		d.Expired = !now.Before(parsed.ExpiresAt)
		d.Principal, d.Session, d.Mission = parsed.Requester.Principal, parsed.Requester.Session, parsed.Requester.Mission
		d.Justification = parsed.Justification
	}
	checks, err := store.WarrantPrechecksOf(ctx, db, w.ID)
	if err != nil {
		return wrWarrantData{}, err
	}
	for _, c := range checks {
		flags, err := wrFlags(c.Flags)
		if err != nil {
			return wrWarrantData{}, err
		}
		if n := len(d.Prechecks); n > 0 && d.Prechecks[n-1].Executor == c.Executor && slices.Equal(d.Prechecks[n-1].Flags, flags) {
			d.Prechecks[n-1].At = c.At
			continue
		}
		d.Prechecks = append(d.Prechecks, wrPrecheckRow{Executor: c.Executor, Flags: flags, At: c.At})
	}
	proofs, err := store.WarrantProofsOf(ctx, db, w)
	if err != nil {
		return wrWarrantData{}, err
	}
	names := s.wrApproverNames(ctx)
	for _, p := range proofs {
		row := wrProofRow{Kind: p.Kind, Covers: warrant.CoversWarrant, Credential: p.Credential, CredentialName: names[p.Credential],
			Checked: p.Checked, AddedAt: p.AddedAt}
		if p.Batch != "" {
			row.Covers = warrant.CoversBatch
		}
		d.Proofs = append(d.Proofs, row)
	}
	if rc, ok, err := store.WarrantReceiptOf(ctx, db, w.ID); err != nil {
		return wrWarrantData{}, err
	} else if ok {
		d.Receipt = &rc
	}
	if d.Transitions, err = store.WarrantTransitionsOf(ctx, db, w.ID); err != nil {
		return wrWarrantData{}, err
	}
	if d.Transitions == nil {
		d.Transitions = []store.WarrantTransition{}
	}
	members := []store.Warrant{w}
	if !d.Parsed {
		members = nil
	}
	if d.Signing, err = s.wrSigningFor(r, "warrant-"+w.ID+".json", w.ID, members, 0); err != nil {
		return wrWarrantData{}, err
	}
	if !d.Parsed {
		d.Signing.Why = d.Problem
	}
	d.CanDecline = w.State == store.WarrantRequested
	d.CanRevoke = w.State == store.WarrantSigned && w.ClaimedBy == ""
	if d.ChainBox, err = s.warrantChainBox(ctx, w.ID); err != nil {
		return wrWarrantData{}, err
	}
	return d, nil
}

// wrApproverNames maps approver credential ids to their names, for the
// proofs a passkey made.
func (s *Service) wrApproverNames(ctx context.Context) map[string]string {
	out := map[string]string{}
	creds, err := store.ApproverCredentials(ctx, s.writeDB(), store.ApproverPasskey)
	if err != nil {
		return out
	}
	for _, c := range creds {
		out[c.ID] = c.Name
	}
	return out
}

// wrBatchMember is one warrant of a batch, as its page lists it: its row
// (with its target) and its hash in groups.
type wrBatchMember struct {
	wrRow
	Groups []string `json:"-"`
}

// wrBatchData is a batch's page.
type wrBatchData struct {
	View      string          `json:"view"` // "batch"
	ID        string          `json:"id"`
	Hash      string          `json:"hash"`
	Groups    []string        `json:"-"`
	CreatedAt time.Time       `json:"created_at"`
	Members   []wrBatchMember `json:"members"`
	// Hidden counts members in a locked project this request does not show.
	Hidden    int       `json:"hidden"`
	Canonical string    `json:"canonical"`
	Signing   wrSigning `json:"signing"`
	// Signed says a proof over the batch signed its members.
	Signed bool `json:"signed"`
}

// CanonicalHTML is the batch's bytes drawn for the page.
func (d wrBatchData) CanonicalHTML() template.HTML { return wrShown(d.Canonical, false) }

// wrBatchData builds a batch's page.
func (s *Service) wrBatchData(r *http.Request, ref wrRef) (wrBatchData, error) {
	ctx := r.Context()
	now := time.Now().UTC()
	db := s.db(ctx)
	cats := newWRCatalogs(ctx, db)
	d := wrBatchData{View: "batch", ID: ref.batch.ID, Hash: ref.batch.Hash, Groups: wrGroups(ref.batch.Hash, 8),
		CreatedAt: ref.batch.CreatedAt, Hidden: ref.hidden, Canonical: string(ref.batch.Canonical), Members: []wrBatchMember{}}
	for _, m := range ref.members {
		row, err := s.wrRowOf(ctx, cats, m, now)
		if err != nil {
			return wrBatchData{}, err
		}
		d.Members = append(d.Members, wrBatchMember{wrRow: row, Groups: wrGroups(m.Hash, 8)})
		if m.Batch == ref.batch.ID {
			d.Signed = true
		}
	}
	var err error
	if d.Signing, err = s.wrSigningFor(r, "warrant-batch-"+ref.batch.ID+".json", ref.batch.ID, ref.members, ref.hidden); err != nil {
		return wrBatchData{}, err
	}
	if d.Signed {
		d.Signing.Open, d.Signing.Why = false, "This batch's signature signed its warrants."
	}
	return d, nil
}

// warrantBytes is GET /console/warrants/{id}/bytes: the canonical bytes a
// signature covers, as a download -- exactly the bytes, nothing added -- for
// ssh-keygen -Y sign, and for seam warrant sign, which renders them again
// in the owner's terminal before it signs.
func (s *Service) warrantBytes(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.warrantRefOr404(w, r)
	if !ok {
		return
	}
	canonical, name := ref.w.Canonical, "warrant-"+ref.w.ID+".json"
	if ref.isBatch() {
		canonical, name = ref.batch.Canonical, "warrant-batch-"+ref.batch.ID+".json"
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(canonical)
}

// ---------------------------------------------------------------------------
// The owner's decisions
// ---------------------------------------------------------------------------

// wrWords is a warrants error as the owner reads it: the service's sentence
// without the package's prefix.
func wrWords(err error) string {
	msg := err.Error()
	for _, sentinel := range []error{warrants.ErrInvalid, warrants.ErrBadProof, warrants.ErrNotFound} {
		msg = strings.ReplaceAll(msg, sentinel.Error()+": ", "")
		msg = strings.ReplaceAll(msg, sentinel.Error()+" ", "")
	}
	return msg
}

// wrStatus is the HTTP status of a refused decision.
func wrStatus(err error) (int, bool) {
	switch {
	case errors.Is(err, warrants.ErrNotFound):
		return http.StatusNotFound, true
	case errors.Is(err, warrants.ErrBadProof):
		return http.StatusBadRequest, true
	case errors.Is(err, warrants.ErrInvalid):
		return http.StatusConflict, true
	}
	return 0, false
}

// warrantRefused answers a refused decision: JSON for a script and the
// ceremony's steps, else the page with the sentence as its error.
func (s *Service) warrantRefused(w http.ResponseWriter, r *http.Request, back string, err error) {
	status, known := wrStatus(err)
	if !known {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": wrWords(err)})
		return
	}
	http.Redirect(w, r, back+"?error="+url.QueryEscape(wrWords(err)), http.StatusSeeOther)
}

// warrantDone answers a decision that landed.
func (s *Service) warrantDone(w http.ResponseWriter, r *http.Request, back, notice string, payload map[string]any) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, payload)
		return
	}
	http.Redirect(w, r, back+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

// warrantDecline is POST /console/warrants/{id}/decline: the owner will not
// sign it. A tightening needs no proof.
func (s *Service) warrantDecline(w http.ResponseWriter, r *http.Request) {
	s.warrantTighten(w, r, "decline")
}

// warrantRevoke is POST /console/warrants/{id}/revoke: a signed warrant no
// executor has claimed is no longer claimable. A tightening needs no proof.
func (s *Service) warrantRevoke(w http.ResponseWriter, r *http.Request) {
	s.warrantTighten(w, r, "revoke")
}

func (s *Service) warrantTighten(w http.ResponseWriter, r *http.Request, verb string) {
	ref, ok := s.warrantRefOr404(w, r)
	if !ok {
		return
	}
	back := warrantsPath + "/" + r.PathValue("id")
	if ref.isBatch() {
		s.warrantRefused(w, r, back, fmt.Errorf("%w: a batch is not declined or revoked: open each warrant", warrants.ErrInvalid))
		return
	}
	var got store.Warrant
	var err error
	notice := ""
	if verb == "decline" {
		got, err = s.cfg.Warrants.Decline(r.Context(), ref.w.ID, "console")
		notice = "Declined. Its requester is told, and no executor will see it signed."
	} else {
		got, err = s.cfg.Warrants.Revoke(r.Context(), ref.w.ID, "console")
		notice = "Revoked. Its executor can no longer claim it, and its requester is told."
	}
	if err != nil {
		s.warrantRefused(w, r, back, err)
		return
	}
	s.warrantDone(w, r, back, notice, map[string]any{"id": got.ID, "state": got.State})
}

// warrantBatchCreate is POST /console/warrants/batch: the selected warrants
// (id, repeated) become one batch, signed with one signature over its hash
// (WR1 Q4: at most warrants.max_batch, batchable actions only, never a
// renewal). It answers the batch's page, where the owner signs it.
func (s *Service) warrantBatchCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var ids []string
	for _, id := range r.PostForm["id"] {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		s.warrantRefused(w, r, warrantsPath, fmt.Errorf("%w: choose the warrants to sign together first", warrants.ErrInvalid))
		return
	}
	// Each warrant is read through this request's handle first: one it does
	// not show is not batched.
	for _, id := range ids {
		if _, ok, err := store.WarrantByID(ctx, s.db(ctx), id); err != nil {
			s.serverError(w, r, err)
			return
		} else if !ok {
			s.warrantRefused(w, r, warrantsPath, fmt.Errorf("%w: %s", warrants.ErrNotFound, wrNotFoundWords(id)))
			return
		}
	}
	b, err := s.cfg.Warrants.CreateBatch(ctx, ids)
	if err != nil {
		s.warrantRefused(w, r, warrantsPath, err)
		return
	}
	page := warrantsPath + "/" + b.ID
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"batch": b.ID, "hash": b.Hash, "url": page, "warrants": ids})
		return
	}
	http.Redirect(w, r, page, http.StatusSeeOther)
}

// warrantCeremony reads what both passkey steps share: the target, which a
// browser must be signing. It writes the answer and reports false when the
// request cannot go on.
func (s *Service) warrantCeremony(w http.ResponseWriter, r *http.Request) (wrRef, bool) {
	ref, ok, err := s.warrantRef(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		s.serverError(w, r, err)
		return wrRef{}, false
	case !ok:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": wrNotFoundWords(r.PathValue("id"))})
		return wrRef{}, false
	case s.classify(r) != credCookie:
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "a warrant is signed with a passkey in a browser: open its page " +
			"in the browser you sign in to the console with, or sign it with your SSH key (seam warrant sign)"})
		return wrRef{}, false
	case s.cfg.Approvals == nil:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "passkeys are not configured on this daemon"})
		return wrRef{}, false
	case ref.hidden > 0:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a warrant in this batch belongs to a locked project: unlock it in " +
			"this browser to review and sign it"})
		return wrRef{}, false
	}
	return ref, true
}

// warrantPasskeyBegin is POST /console/warrants/{id}/passkey/begin: the
// navigator.credentials.get options for an assertion whose challenge is the
// warrant's (or the batch's) hash, with user verification required. It
// holds nothing: finish computes the hash again.
func (s *Service) warrantPasskeyBegin(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.warrantCeremony(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	challenge, err := s.cfg.Warrants.Challenge(ctx, ref.target)
	if err != nil {
		s.warrantCeremonyError(w, r, err)
		return
	}
	opts, err := s.cfg.Approvals.WarrantOptions(ctx, challenge)
	if err != nil {
		s.warrantCeremonyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": opts, "hash": hex.EncodeToString(challenge[:])})
}

// warrantPasskeyFinish is POST /console/warrants/{id}/passkey/finish:
// verifies the assertion over the hash against the enrolled passkeys under
// the relying party, records the passkey's use, and keeps the assertion as
// the proof that signs what it covers -- the record an executor verifies
// offline against the key it pinned.
func (s *Service) warrantPasskeyFinish(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.warrantCeremony(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	response := []byte(r.PostForm.Get("response"))
	challenge, err := s.cfg.Warrants.Challenge(ctx, ref.target)
	if err != nil {
		s.warrantCeremonyError(w, r, err)
		return
	}
	cred, err := s.cfg.Approvals.VerifyWarrantAssertion(ctx, challenge, response)
	if err != nil {
		s.warrantCeremonyError(w, r, err)
		return
	}
	assertion, err := warrants.AssertionFromJSON(response)
	if err != nil {
		s.warrantCeremonyError(w, r, err)
		return
	}
	signed, err := s.cfg.Warrants.AttachPasskeyProof(ctx, ref.target, cred.ID, assertion)
	if err != nil {
		s.warrantCeremonyError(w, r, err)
		return
	}
	ids := make([]string, len(signed))
	for i, sw := range signed {
		ids[i] = sw.ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"signed": ids, "passkey": cred.Name})
}

// warrantCeremonyError answers a refused ceremony step in the owner's words.
func (s *Service) warrantCeremonyError(w http.ResponseWriter, r *http.Request, err error) {
	if status, known := wrStatus(err); known {
		writeJSON(w, status, map[string]string{"error": wrWords(err)})
		return
	}
	switch {
	case errors.Is(err, approval.ErrNoPasskey):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "no passkey is enrolled under this daemon's relying party: " +
			"add one on the Approvers page first"})
		return
	case errors.Is(err, passkey.ErrUnknownCredential):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "that passkey is not enrolled here under this relying party, " +
			"so no executor could verify its signature"})
		return
	}
	s.approverError(w, r, err)
}

// warrantSSHSig is POST /console/warrants/{id}/sshsig: an external SSHSIG
// signature (signature=, pasted, or a file the page reads into the field)
// over the canonical bytes, in namespace seamless-warrant. The service checks
// it parses, names the namespace and verifies over those bytes -- and, with
// warrants.ssh_signers, that its key is allowed -- before it stores it and
// signs what it covers. Executors verify it themselves in every case.
func (s *Service) warrantSSHSig(w http.ResponseWriter, r *http.Request) {
	ref, ok := s.warrantRefOr404(w, r)
	if !ok {
		return
	}
	back := warrantsPath + "/" + r.PathValue("id")
	if ref.hidden > 0 {
		s.warrantRefused(w, r, back, fmt.Errorf("%w: a warrant in this batch belongs to a locked project: unlock it in this browser "+
			"to review and sign it", warrants.ErrInvalid))
		return
	}
	sig := strings.TrimSpace(r.PostForm.Get("signature"))
	if sig == "" {
		s.warrantRefused(w, r, back, fmt.Errorf("%w: paste the signature ssh-keygen wrote (the .sig file, from -----BEGIN SSH "+
			"SIGNATURE-----), or choose that file", warrants.ErrBadProof))
		return
	}
	signed, err := s.cfg.Warrants.AttachSSHSig(r.Context(), ref.target, []byte(sig))
	if err != nil {
		s.warrantRefused(w, r, back, err)
		return
	}
	ids := make([]string, len(signed))
	for i, sw := range signed {
		ids[i] = sw.ID
	}
	notice := "Signed with your SSH key. Its executor may claim it now."
	if len(ids) > 1 {
		notice = "Signed " + plural(len(ids), "warrant", "warrants") + " with your SSH key. Their executors may claim them now."
	}
	s.warrantDone(w, r, back, notice, map[string]any{"signed": ids})
}
