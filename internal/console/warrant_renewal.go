package console

// Scope warrant renewals (plan family-fences-board-warrants, WR5; design note
// WR1 section 6): the owner's renewal page and the renewal chain beside a
// warrant.
//
//	GET  /console/warrants/{id}/renewal       a renewal's page: the scope it renews, the
//	                                          diff (a widening flagged), and the digest
//	                                          note, labeled with who attached it
//	POST /console/warrants/{id}/renewal/sign  ready it for the owner's signature
//	                                          (warrants.PrepareRenewal), then on to the
//	                                          warrant page, whose ceremony signs it
//	GET  /console/warrants/{id}/renew         the owner's renewal form for scope warrant {id}
//	POST /console/warrants/{id}/renew         file the owner's renewal (warrants.RenewByOwner)
//
// The warrant page itself, its passkey and SSHSIG ceremonies, the queue and
// the batch page are WR3's (/console/warrants, /console/warrants/{id}). This
// file gives that page one hook, warrantChainBox and the "warrant-chain"
// block of templates/warrant_chain_shared.html: the chain list and its Renew
// link (see WR5 HOOK below).
//
// Every route is behind the warrants feature and the warrants service
// (Config.WarrantRenewals; nil -- no peer_auth -- is a 404). A warrant of a
// project this request's handle does not show (a locked one) is a 404, and a
// digest note is read through the same handle. Starting a renewal and
// readying one are the owner's decisions (ownerHands): an agent's process and
// a paired device are refused. The signature itself is the warrant page's
// ceremony, which only a proof completes.

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/warrants"
	"github.com/arctop/seamless/warrant"
)

// wrGated is gated(features.Warrants, h). INTEGRATION NOTE: it stands in
// for the gate in Register until the warrants feature's registry entry lists
// its route prefix, /console/warrants, with the warrant queue (WR3); the
// guard TestGatedRoutes_AreCoveredByARegistryRoutePrefix holds every
// gated(...) route in console.go to a listed prefix, and that prefix needs
// the queue's route. Once both land, Register gates these routes with
// gated(features.Warrants, ...) like every other.
func (s *Service) wrGated(h http.HandlerFunc) http.HandlerFunc { return s.gate(features.Warrants, h) }

// renewalSvc is the warrants service the renewal routes use (one place to
// repoint should the console's Config carry it under another name).
func (s *Service) renewalSvc() *warrants.Service { return s.cfg.WarrantRenewals }

// wrScopeRow is one scope field as the pages show it.
type wrScopeRow struct {
	Field string   `json:"field"`
	Label string   `json:"label"`
	Items []string `json:"items,omitempty"`
	Value string   `json:"value,omitempty"`
	List  bool     `json:"list"`
	// Widens marks a row the renewal widens.
	Widens bool `json:"widens,omitempty"`
}

// wrScopeRows lays a scope out field by field, in the warrant's order.
func wrScopeRows(sc *warrant.Scope, changes []warrants.ScopeChange) []wrScopeRow {
	if sc == nil {
		return nil
	}
	widens := map[string]bool{}
	for _, c := range changes {
		widens[c.Field] = widens[c.Field] || c.Widens
	}
	rows := []wrScopeRow{
		{Field: "accounts", Label: "Accounts", Items: sc.Accounts, List: true},
		{Field: "projects", Label: "Projects", Items: sc.Projects, List: true},
		{Field: "plans", Label: "Plans", Items: sc.Plans, List: true},
		{Field: "session_budget", Label: "Session budget", Value: strconv.FormatInt(sc.SessionBudget, 10)},
		{Field: "urgent", Label: "Urgent", Value: map[bool]string{true: "yes", false: "no"}[sc.Urgent]},
		{Field: "renewal_period_s", Label: "Renewal period", Value: wrSeconds(sc.RenewalPeriodS)},
	}
	for i := range rows {
		rows[i].Widens = widens[rows[i].Field]
	}
	return rows
}

// wrSeconds names a number of seconds the way a person reads a period.
func wrSeconds(n int64) string {
	d := time.Duration(n) * time.Second
	switch {
	case n > 0 && n%86400 == 0:
		return strconv.FormatInt(n/86400, 10) + " d (" + strconv.FormatInt(n, 10) + " s)"
	case n > 0 && n%3600 == 0:
		return strconv.FormatInt(n/3600, 10) + " h (" + strconv.FormatInt(n, 10) + " s)"
	case n >= 60 && n < 1<<40:
		return d.String() + " (" + strconv.FormatInt(n, 10) + " s)"
	}
	return strconv.FormatInt(n, 10) + " s"
}

// wrChainLink is one warrant of a chain, newest first.
type wrChainLink struct {
	ID        string    `json:"id"`
	Short     string    `json:"short"`
	State     string    `json:"state"`
	Signed    bool      `json:"signed"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Renews    string    `json:"renews,omitempty"`
	Href      string    `json:"href"`
	// RenewalHref is a renewal's own page.
	RenewalHref string `json:"renewal_href,omitempty"`
	Current     bool   `json:"current,omitempty"`
}

// wrChainBox is the renewal chain beside a scope warrant: the validity read's
// answer as a broker gets it, every warrant of the chain, and the way to
// renew it. It is the data of the "warrant-chain" block.
type wrChainBox struct {
	Chain      string        `json:"chain"`
	Status     string        `json:"status"`
	ValidUntil *time.Time    `json:"valid_until,omitempty"`
	Links      []wrChainLink `json:"links"`
	// RenewHref starts the owner's renewal (the chain's newest signed
	// warrant is signed or expired, and no renewal waits); PendingHref is
	// the renewal that waits for the owner.
	RenewHref   string `json:"renew_href,omitempty"`
	PendingHref string `json:"pending_href,omitempty"`
}

// WR5 HOOK (for WR3's warrant page, /console/warrants/{id}): call
// s.warrantChainBox(ctx, id) and, when it answers a box, draw it with
// {{template "warrant-chain" .}} from templates/warrant_chain_shared.html,
// which that page's template set parses (as warrant_renewal.html's does). A
// warrant that is not a scope warrant answers nil, and the page draws
// nothing.
func (s *Service) warrantChainBox(ctx context.Context, id string) (*wrChainBox, error) {
	svc := s.renewalSvc()
	if svc == nil {
		return nil, nil
	}
	v, err := svc.Get(ctx, id)
	if errors.Is(err, warrants.ErrNotFound) {
		return nil, nil
	}
	if err != nil || v.Warrant.Kind != warrant.KindScope || v.Warrant.Chain == "" {
		return nil, err
	}
	info, err := svc.Chain(ctx, v.Warrant.Chain)
	if err != nil {
		return nil, err
	}
	return wrChainBoxOf(info, id), nil
}

func wrChainBoxOf(info warrants.ChainInfo, current string) *wrChainBox {
	box := &wrChainBox{Chain: info.Chain, Status: info.Validity.Status, ValidUntil: info.Validity.ValidUntil}
	for i := len(info.Links) - 1; i >= 0; i-- {
		l := info.Links[i]
		link := wrChainLink{ID: l.ID, Short: shortID(l.ID), State: l.State, Signed: l.Signed, IssuedAt: l.CreatedAt,
			ExpiresAt: l.ExpiresAt, Renews: l.Renews, Href: wrWarrantHref(l.ID), Current: l.ID == current}
		if l.Renews != "" {
			link.RenewalHref = wrRenewalHref(l.ID)
		}
		box.Links = append(box.Links, link)
	}
	if info.Pending != nil {
		box.PendingHref = wrRenewalHref(info.Pending.ID)
	}
	if info.Renewable != nil {
		box.RenewHref = "/console/warrants/" + url.PathEscape(info.Renewable.ID) + "/renew"
	}
	return box
}

func wrWarrantHref(id string) string { return "/console/warrants/" + url.PathEscape(id) }

func wrRenewalHref(id string) string { return wrWarrantHref(id) + "/renewal" }

// wrNote is a renewal's digest note as its page shows it.
type wrNote struct {
	ID      string        `json:"id"`
	Title   string        `json:"title,omitempty"`
	Project string        `json:"project,omitempty"`
	Body    template.HTML `json:"-"`
	// BodyHash is the SHA-256 of the body shown; Bound the one the renewal
	// binds. They differ when the note changed since the renewal was filed:
	// readying the renewal makes its bytes again with the body shown.
	BodyHash string `json:"body_sha256,omitempty"`
	Bound    string `json:"bound_sha256"`
	Matches  bool   `json:"matches"`
	// Hidden is a note this request's handle does not show (a locked
	// project); Missing one that no longer exists. Neither can be signed.
	Hidden  bool `json:"hidden,omitempty"`
	Missing bool `json:"missing,omitempty"`
}

// wrPage is the renewal page's payload, and its JSON.
type wrPage struct {
	ID        string    `json:"id"`
	Short     string    `json:"short"`
	Hash      string    `json:"hash"`
	State     string    `json:"state"`
	Catalog   string    `json:"catalog"`
	Action    string    `json:"action"`
	Executor  string    `json:"executor"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// Requester is the principal that filed the renewal, and attached its
	// notes; ByConsole says the owner filed it here.
	Requester     string `json:"requester"`
	ByConsole     bool   `json:"by_console,omitempty"`
	Session       string `json:"session,omitempty"`
	Mission       string `json:"mission,omitempty"`
	Justification string `json:"justification,omitempty"`
	// Previous is the warrant it renews.
	PreviousID      string                 `json:"renews"`
	PreviousState   string                 `json:"renews_state"`
	PreviousExpires time.Time              `json:"renews_expires_at"`
	PreviousScope   []wrScopeRow           `json:"renews_scope"`
	Scope           []wrScopeRow           `json:"scope"`
	Changes         []warrants.ScopeChange `json:"changes"`
	Widening        bool                   `json:"widening"`
	Notes           []wrNote               `json:"notes"`
	Chain           *wrChainBox            `json:"chain,omitempty"`
	// CanSign says the renewal waits for the owner and every note can be
	// read; Stale that readying it will make its bytes again (older than
	// warrants.RenewalFresh, or a note changed since it was filed).
	CanSign bool   `json:"can_sign"`
	Stale   bool   `json:"stale,omitempty"`
	PageURL string `json:"page"`
}

// wrVisible reports whether this request's handle shows project's warrants:
// the global scope always, a project when the handle holds it (a locked one
// only after a console unlock).
func (s *Service) wrVisible(ctx context.Context, project string) (bool, error) {
	if project == "" {
		return true, nil
	}
	_, ok, err := store.ProjectBySlug(ctx, s.db(ctx), project)
	return ok, err
}

// wrLoad reads the warrant a route names, answering the request itself when
// there is none this request may see.
func (s *Service) wrLoad(w http.ResponseWriter, r *http.Request) (warrants.View, bool) {
	svc := s.renewalSvc()
	if svc == nil {
		s.notFound(w, r, "Warrants need peer_auth: this daemon runs without it.")
		return warrants.View{}, false
	}
	id := r.PathValue("id")
	v, err := svc.Get(r.Context(), id)
	if errors.Is(err, warrants.ErrNotFound) {
		s.notFound(w, r, "No warrant with id "+id+".")
		return warrants.View{}, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return warrants.View{}, false
	}
	ok, err := s.wrVisible(r.Context(), v.Warrant.Project)
	if err != nil {
		s.serverError(w, r, err)
		return warrants.View{}, false
	}
	if !ok {
		s.notFound(w, r, "No warrant with id "+id+".")
		return warrants.View{}, false
	}
	return v, true
}

// warrantRenewalPage is GET /console/warrants/{id}/renewal.
func (s *Service) warrantRenewalPage(w http.ResponseWriter, r *http.Request) {
	v, ok := s.wrLoad(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if v.Warrant.Renews == "" {
		s.notFound(w, r, "Warrant "+v.Warrant.ID+" renews nothing: it has no renewal page.")
		return
	}
	info, err := s.renewalSvc().Renewal(ctx, v.Warrant.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := wrPage{
		ID: v.Warrant.ID, Short: shortID(v.Warrant.ID), Hash: v.Warrant.Hash, State: v.Warrant.State, Catalog: v.Warrant.Catalog,
		Action: v.Warrant.Action, Executor: v.Warrant.Executor, IssuedAt: info.Warrant.IssuedAt, ExpiresAt: info.Warrant.ExpiresAt,
		Requester: info.AttachedBy, ByConsole: info.ByConsole, Session: info.Warrant.Requester.Session,
		Mission: info.Warrant.Requester.Mission, Justification: info.Warrant.Justification,
		PreviousID: info.PreviousRecord.ID, PreviousState: info.PreviousRecord.State, PreviousExpires: info.PreviousRecord.ExpiresAt,
		PreviousScope: wrScopeRows(info.Previous.Scope, nil), Scope: wrScopeRows(info.Warrant.Scope, info.Changes),
		Changes: info.Changes, Widening: warrants.Widening(info.Changes), Chain: wrChainBoxOf(info.Chain, v.Warrant.ID),
		PageURL: wrWarrantHref(v.Warrant.ID),
	}
	d.CanSign = v.Warrant.State == store.WarrantRequested
	d.Stale = info.Stale
	for _, at := range info.Warrant.Attachments {
		n := wrNote{ID: at.Note, Bound: at.SHA256}
		note, found, err := s.wrNote(ctx, at.Note)
		switch {
		case err != nil:
			s.serverError(w, r, err)
			return
		case !found:
			// Absent from this request's handle: a locked project's note, or
			// one deleted since.
			_, exists, err := store.NoteByID(ctx, s.writeDB(), at.Note)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			n.Hidden, n.Missing = exists, !exists
			d.CanSign = false
		default:
			n.Title, n.Project = note.Title, note.Project
			n.Body = s.renderBody(ctx, note.Body, note.Project)
			n.BodyHash = warrants.NoteBodyHash(note.Body)
			n.Matches = n.BodyHash == at.SHA256
			d.Stale = d.Stale || !n.Matches
		}
		d.Notes = append(d.Notes, n)
	}
	title := "Renewal " + d.Short
	s.render(w, r, "warrant_renewal", pageData{Title: title, Active: "warrants", Data: d})
}

// wrNote reads a digest note through this request's handle, its body from
// its file; found is false for one the handle does not show.
func (s *Service) wrNote(ctx context.Context, id string) (core.Note, bool, error) {
	idx, found, err := store.NoteByID(ctx, s.db(ctx), id)
	if err != nil || !found {
		return core.Note{}, false, err
	}
	if s.cfg.Files == nil {
		return core.Note{}, false, errors.New("console: no files layer to read note " + id + " from")
	}
	note, err := s.cfg.Files.Store().ReadNote(idx.FilePath)
	if err != nil {
		return core.Note{}, false, err
	}
	note.ID, note.Project, note.Title = idx.ID, idx.Project, idx.Title
	return note, true, nil
}

// warrantRenewalSign is POST /console/warrants/{id}/renewal/sign: the owner
// read the renewal and goes to sign it. The form carries, per digest note,
// the SHA-256 of the body the page showed (note.<id>); readying the renewal
// checks them, makes its bytes again when they are stale, and the owner goes
// on to the warrant page, whose ceremony signs exactly those bytes.
func (s *Service) warrantRenewalSign(w http.ResponseWriter, r *http.Request) {
	v, ok := s.wrLoad(w, r)
	if !ok {
		return
	}
	saw := map[string]string{}
	for key, vals := range r.PostForm {
		if id, ok := strings.CutPrefix(key, "note."); ok && len(vals) > 0 {
			saw[id] = vals[0]
		}
	}
	back := wrRenewalHref(v.Warrant.ID)
	// Every digest note must be one this request's handle shows: the owner
	// signs only what the page could show.
	if hidden, err := s.wrHiddenNote(r.Context(), v.Warrant.Canonical); err != nil {
		s.serverError(w, r, err)
		return
	} else if hidden != "" {
		s.wrFail(w, r, http.StatusConflict, back, "Note "+hidden+" is not one this console shows (a locked project's, or deleted): "+
			"it cannot be read, so this renewal cannot be signed here.")
		return
	}
	got, err := s.renewalSvc().PrepareRenewal(r.Context(), v.Warrant.ID, saw)
	switch {
	case errors.Is(err, warrants.ErrNoteChanged):
		s.wrFail(w, r, http.StatusConflict, back, "The digest note changed while you read it. Read it again before you sign.")
		return
	case errors.Is(err, warrants.ErrInvalid), errors.Is(err, warrants.ErrNotFound):
		s.wrFail(w, r, http.StatusConflict, back, err.Error())
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	notice := "Renewal " + shortID(got.ID) + " is ready: sign it here."
	if got.ID != v.Warrant.ID {
		notice = "Renewal made again as " + shortID(got.ID) + ", so its expiry runs from your signature: sign it here."
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"id": got.ID, "hash": got.Hash, "replaces": got.ReissueOf,
			"expires_at": got.ExpiresAt, "page": wrWarrantHref(got.ID)})
		return
	}
	http.Redirect(w, r, wrWarrantHref(got.ID)+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

// wrHiddenNote answers the first digest note of the warrant canonical bytes
// carry that this request's handle does not show, "" when it shows them all.
func (s *Service) wrHiddenNote(ctx context.Context, canonical []byte) (string, error) {
	pw, err := warrant.ParseWarrant(canonical)
	if err != nil {
		return "", err
	}
	for _, at := range pw.Attachments {
		if _, found, err := store.NoteByID(ctx, s.db(ctx), at.Note); err != nil || !found {
			return at.Note, err
		}
	}
	return "", nil
}

// wrFail answers a refused renewal action: JSON for the CLI, else back to
// back with the error flash.
func (s *Service) wrFail(w http.ResponseWriter, r *http.Request, status int, back, msg string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	http.Redirect(w, r, back+"?error="+url.QueryEscape(msg), http.StatusSeeOther)
}

// wrRenewForm is the owner's renewal form's payload.
type wrRenewForm struct {
	ID       string       `json:"id"`
	Short    string       `json:"short"`
	Catalog  string       `json:"catalog"`
	Action   string       `json:"action"`
	Executor string       `json:"executor"`
	State    string       `json:"state"`
	Expires  time.Time    `json:"expires_at"`
	Scope    []wrScopeRow `json:"scope"`
	// Accounts, Projects and Plans prefill the form, one value a line.
	Accounts, Projects, Plans string
	Budget, Period            int64
	Urgent                    bool
	Chain                     *wrChainBox `json:"chain,omitempty"`
}

// warrantRenewForm is GET /console/warrants/{id}/renew: the owner's renewal
// form for a scope warrant, prefilled with its scope. A renewal that already
// waits is where it goes instead; a warrant no renewal may renew says why.
func (s *Service) warrantRenewForm(w http.ResponseWriter, r *http.Request) {
	v, ok := s.wrLoad(w, r)
	if !ok {
		return
	}
	if v.Warrant.Kind != warrant.KindScope {
		s.notFound(w, r, "Warrant "+v.Warrant.ID+" is not a scope warrant: only a scope warrant is renewed.")
		return
	}
	// The same chain box the warrant page draws (the WR5 HOOK).
	box, err := s.warrantChainBox(r.Context(), v.Warrant.ID)
	if err != nil || box == nil {
		s.serverError(w, r, fmt.Errorf("console: scope warrant %s has no chain: %w", v.Warrant.ID, err))
		return
	}
	if box.PendingHref != "" && !wantsJSON(r) {
		http.Redirect(w, r, box.PendingHref, http.StatusSeeOther)
		return
	}
	pw, err := warrant.ParseWarrant(v.Warrant.Canonical)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := wrRenewForm{ID: v.Warrant.ID, Short: shortID(v.Warrant.ID), Catalog: v.Warrant.Catalog, Action: v.Warrant.Action,
		Executor: v.Warrant.Executor, State: v.Warrant.State, Expires: v.Warrant.ExpiresAt, Scope: wrScopeRows(pw.Scope, nil),
		Chain: box}
	if sc := pw.Scope; sc != nil {
		d.Accounts, d.Projects, d.Plans = strings.Join(sc.Accounts, "\n"), strings.Join(sc.Projects, "\n"), strings.Join(sc.Plans, "\n")
		d.Budget, d.Period, d.Urgent = sc.SessionBudget, sc.RenewalPeriodS, sc.Urgent
	}
	s.render(w, r, "warrant_renew", pageData{Title: "Renew " + d.Short, Active: "warrants", Data: d})
}

// warrantRenew is POST /console/warrants/{id}/renew: the owner's renewal of
// scope warrant {id}, then on to its renewal page.
func (s *Service) warrantRenew(w http.ResponseWriter, r *http.Request) {
	v, ok := s.wrLoad(w, r)
	if !ok {
		return
	}
	back := wrWarrantHref(v.Warrant.ID) + "/renew"
	sc, err := wrScopeFromForm(r)
	if err != nil {
		s.wrFail(w, r, http.StatusBadRequest, back, err.Error())
		return
	}
	attach := strings.ToUpper(strings.TrimSpace(r.PostFormValue("attach")))
	if attach != "" {
		// The owner attaches a note this console shows (a locked project's
		// stays out until it is unlocked here).
		if _, found, err := store.NoteByID(r.Context(), s.db(r.Context()), attach); err != nil {
			s.serverError(w, r, err)
			return
		} else if !found {
			s.wrFail(w, r, http.StatusConflict, back, "No note "+attach+" this console shows to attach.")
			return
		}
	}
	res, err := s.renewalSvc().RenewByOwner(r.Context(), v.Warrant.ID, warrants.OwnerRenewal{Scope: sc,
		Attach: attach, Justification: strings.TrimSpace(r.PostFormValue("justification"))})
	switch {
	case errors.Is(err, warrants.ErrInvalid), errors.Is(err, warrants.ErrNotFound):
		s.wrFail(w, r, http.StatusConflict, back, err.Error())
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, res)
		return
	}
	notice := "Renewal " + shortID(res.ID) + " filed: read it, then sign it."
	if len(res.Widens) > 0 {
		notice = "Renewal " + shortID(res.ID) + " filed. It widens the scope in " + strings.Join(res.Widens, ", ") + "."
	}
	http.Redirect(w, r, wrRenewalHref(res.ID)+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

// wrScopeFromForm reads the renewal form's scope: accounts, projects and plans
// one value a line (or comma-separated), session_budget and renewal_period_s
// as whole numbers, urgent a checkbox. A form with none of the fields keeps
// the renewed warrant's scope (nil).
func wrScopeFromForm(r *http.Request) (*warrant.Scope, error) {
	if _, ok := r.PostForm["renewal_period_s"]; !ok {
		return nil, nil
	}
	sc := &warrant.Scope{
		Accounts: wrValues(r.PostFormValue("accounts")),
		Projects: wrValues(r.PostFormValue("projects")),
		Plans:    wrValues(r.PostFormValue("plans")),
		Urgent:   r.PostFormValue("urgent") != "",
	}
	for _, f := range []struct {
		name string
		into *int64
	}{{"session_budget", &sc.SessionBudget}, {"renewal_period_s", &sc.RenewalPeriodS}} {
		raw := strings.TrimSpace(r.PostFormValue(f.name))
		if raw == "" {
			raw = "0"
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 || n > warrant.MaxSafeInteger {
			return nil, errors.New(f.name + " is a whole number of at least 0")
		}
		*f.into = n
	}
	return sc, nil
}

// wrValues splits a form field into its values, one a line or comma-separated,
// blanks dropped.
func wrValues(raw string) []string {
	out := []string{}
	for _, v := range strings.FieldsFunc(raw, func(c rune) bool { return c == '\n' || c == ',' || c == '\r' }) {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// warrantRenewalPages are the renewal page and the owner's renewal form, each
// parsed with the layout, the shared kit and the chain block.
var warrantRenewalPages = []string{"warrant_renewal", "warrant_renew"}

// addWarrantRenewalPages parses the renewal pages into pages (New).
func addWarrantRenewalPages(pages map[string]*template.Template) error {
	for _, name := range warrantRenewalPages {
		t, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/"+name+".html",
			"templates/kit_shared.html", "templates/warrant_chain_shared.html")
		if err != nil {
			return fmt.Errorf("console: parse %s: %w", name, err)
		}
		pages[name] = t
	}
	return nil
}
