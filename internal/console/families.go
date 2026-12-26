package console

// The Families screen: every family, open and fenced, on one page. An open
// family shares its members' recent findings in each other's briefings
// (families_open.go makes, changes and deletes one); a fenced family is also
// an isolation unit (plan family-fences-board-warrants, FF6), with its members
// and their roles, its level, its standing flows and its change record. Every
// change to a fenced family -- fence, attach, detach, role, level, flow add,
// flow end, unfence -- is previewed first (store.PreviewFamilyChange: the
// effects by unit, and the counts the apply acts on as they stand then), then
// applied with the preview's hash (store.ApplyFamilyChange recomputes it inside
// its write and refuses a world that moved since: the owner is shown the new
// preview).
//
// The proof (owner answers R1 and F7):
//
//   - a release -- a change that lets content reach a place it could not
//     reach before -- is the owner's alone. Under peer_auth it takes the
//     owner's approver passkey, whose challenge is the preview hash itself
//     (approval.BeginHashApproval). Without peer_auth it takes today's loosen
//     proof: an agent's process is refused (refusedFromAgent), and the owner
//     confirms the preview;
//   - a pure tightening takes a confirm carrying the preview hash, from the
//     owner or one of the owner's agents (decided_by says which).
//
// The store records no event and checks no passkey: this file does both, and
// records family.changed with ids, fixed words and the hash only.
//
// The page reads the fence topology through the main handle (writeDB), as the
// lock page reads a lock: the preview's hash is computed over the whole world
// the apply will see, and a filtered handle without a locked project would
// hash another one. What it shows is metadata -- names, levels, kinds, ids,
// hashes and times -- never a project's content.
//
// The open families are core: the screen and a family's page answer whatever
// the switch says. Fences are the optional part: with family_fences off and no
// fenced family the page draws no fence and no fence change answers; a fence
// that exists keeps holding with the switch off, so the page still shows it,
// read-only, and its changes wait for the switch.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/passkey"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// familiesPath is the family page.
const familiesPath = "/console/families"

// familiesScreen is the Families screen's registry entry. Like Warrants it is
// not in screens, because when it shows is more than one level and one
// feature can say: it is the home of every family, open ones included, so it
// shows from Standard (the level Settings > Workspaces, their home before it,
// shows at); and while family fences are on, or a fenced family still holds,
// it shows at every level as the feature's screen, which Settings > Features'
// Family fences row links. familiesNav chooses; withFamiliesScreen places it,
// in the Server group (what agents can reach). Its chord is z.
var familiesScreen = screen{ID: "families", Label: "Families", Icon: "folder-tree", Href: familiesPath, Group: groupServer, Key: "z",
	Purpose: "Projects grouped because they work together: their agents see each other's recent findings in their briefings. A fence isolates a family as one unit, and every change to it shows its preview first.",
	Doc:     "reference/console#family-fences", Words: []string{"Family", "Isolation", "Confidential", "Sealed"},
	Min: levelBasic, Feature: features.FamilyFences, NavRow: true}

// familiesCoreScreen is the Families screen offered for the open families
// alone: from Standard, owned by no feature, so no feature's row links it.
var familiesCoreScreen = func() screen {
	sc := familiesScreen
	sc.Min, sc.Feature = levelStandard, ""
	return sc
}()

// familiesNav is the Families screen a request is offered, and whether it is
// offered at all: the feature's screen while the fence surfaces show
// (familiesOffered), else the core screen from Standard.
func (s *Service) familiesNav(ctx context.Context, feats config.Features, lvl level) (screen, bool) {
	if s.familiesOffered(ctx, feats) {
		return familiesScreen, true
	}
	return familiesCoreScreen, lvl >= familiesCoreScreen.Min
}

// withFamiliesScreen returns visible with the Families screen (the feature's
// entry) after the Server group's last entry, as placeFamiliesScreen places
// it, when shown, or visible itself.
func withFamiliesScreen(visible []screen, shown bool) []screen {
	return placeFamiliesScreen(visible, familiesScreen, shown)
}

// placeFamiliesScreen returns visible with sc after the Server group's last
// entry (ahead of Settings when the level shows no Server screen) when shown,
// or visible itself.
func placeFamiliesScreen(visible []screen, sc screen, shown bool) []screen {
	if !shown {
		return visible
	}
	at := -1
	for i, v := range visible {
		if v.Group == groupServer {
			at = i
		}
	}
	if at < 0 {
		return beforeTail(visible, []screen{sc})
	}
	return slices.Concat(visible[:at+1:at+1], []screen{sc}, visible[at+1:])
}

// familiesOffered is familiesVisible for the sidebar, failure-soft like the
// badges: a read that fails costs the nav row, not the page.
func (s *Service) familiesOffered(ctx context.Context, feats config.Features) bool {
	if features.Enabled(feats, features.FamilyFences) {
		return true
	}
	fenced, err := store.FencedFamilies(ctx, s.writeDB())
	if err != nil {
		s.logger.Warn("console: fenced families for the sidebar", "error", err)
		return false
	}
	return len(fenced) > 0
}

// familyDecidedByAgent is decided_by for a pure tightening one of the owner's
// agents confirmed through the console (its process on the peer_auth socket):
// never the owner's word, so the record says an agent decided.
const familyDecidedByAgent = "agent"

// familyHref is a family's own page.
func familyHref(name string) string { return familiesPath + "/" + url.PathEscape(name) }

// familyChangeHref is the preview page of change.
func familyChangeHref(c store.FamilyChange) string {
	return familyHref(c.Family) + "/change" + encodeQS(familyChangeValues(c))
}

// familyChangeValues is change as its form fields: what the preview page's
// forms carry back, and its URL.
func familyChangeValues(c store.FamilyChange) url.Values {
	v := url.Values{"kind": {c.Kind}}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	set("project", c.Project)
	set("level", string(c.Level))
	set("own", string(c.Own))
	set("flow", c.Flow)
	for _, m := range c.Members {
		v.Add("members", m)
	}
	for _, k := range c.Kinds {
		v.Add("kinds", k)
	}
	return v
}

// familyChangeOf reads the change a request names: family (the path's, or
// the index form's field), the rest from v, each single field at most once.
// The store judges what the kind takes.
func familyChangeOf(family string, v url.Values) (store.FamilyChange, error) {
	family = strings.TrimSpace(family)
	if err := validate.Name(family); err != nil {
		return store.FamilyChange{}, fmt.Errorf("family name: %w", err)
	}
	c := store.FamilyChange{Family: family, Members: v["members"], Kinds: v["kinds"]}
	for _, f := range []struct {
		key  string
		dest *string
	}{{"kind", &c.Kind}, {"project", &c.Project}, {"flow", &c.Flow}} {
		vals := v[f.key]
		if len(vals) > 1 {
			return store.FamilyChange{}, fmt.Errorf("%s must be given at most once", f.key)
		}
		if len(vals) == 1 {
			*f.dest = strings.TrimSpace(vals[0])
		}
	}
	for _, f := range []struct {
		key  string
		dest *core.Isolation
	}{{"level", &c.Level}, {"own", &c.Own}} {
		vals := v[f.key]
		if len(vals) > 1 {
			return store.FamilyChange{}, fmt.Errorf("%s must be given at most once", f.key)
		}
		if len(vals) == 1 {
			*f.dest = core.Isolation(strings.TrimSpace(vals[0]))
		}
	}
	if c.Kind == "" {
		return store.FamilyChange{}, fmt.Errorf("kind is required: valid values are %s", strings.Join(store.FamilyChangeKinds, ", "))
	}
	return c, nil
}

// atOwnLevel fills an attach that names no own level (the Attach form's
// default, "at its own level") with the project's own isolation: an open
// project joins as a plain member, a confidential or sealed one as a
// compartment at that level. So the default never loosens a project; joining
// at a looser level is a choice the form makes by name. The preview carries
// the level it resolved into its forms, so the apply names it. Any other
// change, and a project this request does not show, comes back as it is: the
// store then names what the change lacks.
func (s *Service) atOwnLevel(ctx context.Context, c store.FamilyChange) (store.FamilyChange, error) {
	if c.Kind != store.FamilyChangeAttach || c.Own != "" || c.Project == "" {
		return c, nil
	}
	p, found, err := store.ProjectBySlug(ctx, s.db(ctx), c.Project)
	if err != nil || !found {
		return c, err
	}
	c.Own = p.Isolation
	if c.Own == "" {
		c.Own = core.IsolationOpen
	}
	return c, nil
}

// familiesOn reports the family_fences feature on for this request.
func (s *Service) familiesOn(ctx context.Context) bool {
	return features.Enabled(s.effectiveFeatures(ctx), features.FamilyFences)
}

// familiesShown wraps a fenced family's change preview so it answers only
// while the fence surfaces show: the feature on, or a fenced family that
// still holds (shown read-only). Otherwise it is the switched-off page, as a
// gated route's. The index and a family's own page answer whatever the switch
// says: the open families are core.
func (s *Service) familiesShown(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		shown, err := s.familiesVisible(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if !shown {
			s.featureOff(w, r, features.FamilyFences)
			return
		}
		next(w, r)
	}
}

// familiesVisible reports whether the fence surfaces show: the feature on,
// or a fenced family that still holds.
func (s *Service) familiesVisible(ctx context.Context) (bool, error) {
	if s.familiesOn(ctx) {
		return true, nil
	}
	fenced, err := store.FencedFamilies(ctx, s.writeDB())
	return len(fenced) > 0, err
}

// familiesWritable wraps a family change route so it answers only while the
// feature is on: switched off, a fence keeps holding and nothing changes it.
func (s *Service) familiesWritable(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.familiesOn(r.Context()) {
			s.featureOff(w, r, features.FamilyFences)
			return
		}
		next(w, r)
	}
}

// passkeyRequired reports that a release takes the owner's passkey: peer_auth
// is on (R1). Without it, an agent in the owner's account can write the data
// dir directly, so a passkey would add no real boundary, and a release takes
// the loosen proof instead.
func (s *Service) passkeyRequired() bool { return s.cfg.Approvals != nil || s.cfg.PeerAuth }

// hashApprover is the approval service's hash-bound ceremony
// (approval.BeginHashApproval), which *approval.Service provides.
type hashApprover interface {
	BeginHashApproval(ctx context.Context, purpose approval.HashPurpose, hash string) (approval.Begun, error)
	FinishHashApproval(ctx context.Context, id string, purpose approval.HashPurpose, hash string, response []byte) (store.ApproverCredential, error)
}

// hashApprovals is the hash-bound ceremony this console runs, false without
// one (peer_auth off, or an approval service that offers none).
func (s *Service) hashApprovals() (hashApprover, bool) {
	if s.cfg.Approvals == nil {
		return nil, false
	}
	h, ok := s.cfg.Approvals.(hashApprover)
	return h, ok
}

// passkeyReady is where a passkey ceremony on this page stands for this
// request, as the lock page words it: whether one can run here, and if not,
// why.
type passkeyReady struct {
	PasskeysOn bool `json:"passkeysOn"`
	HasPasskey bool `json:"hasPasskey"`
	Browser    bool `json:"-"`
	OnOrigin   bool `json:"-"`
	Origin     string
}

// Ready reports that the ceremony can run in this browser now.
func (p passkeyReady) Ready() bool { return p.PasskeysOn && p.HasPasskey && p.Browser && p.OnOrigin }

// passkeyReadyFor reads the passkey state for r.
func (s *Service) passkeyReadyFor(r *http.Request) (passkeyReady, error) {
	var p passkeyReady
	if s.cfg.Approvals == nil {
		return p, nil
	}
	creds, err := store.ApproverCredentials(r.Context(), s.writeDB(), store.ApproverPasskey)
	if err != nil {
		return p, err
	}
	p.PasskeysOn, p.HasPasskey = s.cfg.Approvals.PasskeysOn(), len(creds) > 0
	p.Browser = s.classify(r) == credCookie
	p.OnOrigin = true
	if origins := s.cfg.Approvals.Origins(); len(origins) > 0 {
		p.Origin = origins[0]
		p.OnOrigin = slices.Contains(origins, requestOrigin(r))
	}
	return p, nil
}

// --- The page's model ---------------------------------------------------------

// familiesData is the Families screen: every fenced family, the open
// families, and, on a family's own page, that family.
type familiesData struct {
	// On says the feature is on: the page offers fence changes. ReadOnly says
	// it is off: the fences that still hold show, and no fence change is
	// offered (the open families stay editable either way).
	On       bool `json:"on"`
	ReadOnly bool `json:"readOnly"`
	// PasskeyRequired says a release takes the owner's passkey here.
	PasskeyRequired bool          `json:"passkeyRequired"`
	Families        []familyView  `json:"families"`
	Open            []familyGroup `json:"open"`
	// Family is the family a family's own page shows; OpenFamily the open
	// family of that name when no fenced one has it.
	Family     *familyView  `json:"family,omitempty"`
	OpenFamily *familyGroup `json:"openFamily,omitempty"`
	// Choices are the projects a new fence may take: registered, not
	// retired, in no fenced family.
	Choices []string `json:"-"`
	// Levels and FlowKinds are the forms' options.
	Levels    []core.Isolation `json:"-"`
	FlowKinds []string         `json:"-"`
	// Preview is the preview page's change, when the page is one.
	Preview *familyPreviewData `json:"-"`

	// Fences says the page draws what a fence lets through (the level key):
	// the feature is on, or a fenced family still holds.
	Fences bool `json:"-"`
	// Editors are the open families' cards and edit dialogs, in name order;
	// OpenEdit is the open family a family's own page shows, as its card and
	// its dialog draw it. NewChoices are the projects a new family may take,
	// and NewLevels the levels it may take (open alone with the switch off).
	Editors    []familyEditDialog `json:"-"`
	OpenEdit   *familyEditDialog  `json:"-"`
	NewChoices []familyChoice     `json:"-"`
	NewLevels  []core.Isolation   `json:"-"`
	// Share is what an open family's members carry into each other's
	// briefings, as the live briefing settings have it.
	Share familyShare `json:"-"`
}

// familyShare is what an open family shares, read from the briefing settings
// in force (Settings > Briefing): its members' recent findings, their
// memories, both, or nothing while both channels are off.
type familyShare struct {
	Label, Title string
	Off          bool
}

func familyShareOf(b config.Briefing) familyShare {
	findings, memories := b.SiblingFindingsCount > 0, b.IncludeSiblingMemories
	switch {
	case findings && memories:
		return familyShare{Label: "shares findings and memories",
			Title: fmt.Sprintf("Each member's briefing carries its siblings' %d most recent findings and their memories", b.SiblingFindingsCount)}
	case findings:
		return familyShare{Label: "shares findings",
			Title: fmt.Sprintf("Each member's briefing carries its siblings' %d most recent findings", b.SiblingFindingsCount)}
	case memories:
		return familyShare{Label: "shares memories", Title: "Each member's briefing carries its siblings' memories"}
	default:
		return familyShare{Label: "shares nothing", Off: true,
			Title: "Sibling findings and memories are both off in Settings, Briefing"}
	}
}

// Total counts every family the index shows, fenced and open.
func (d familiesData) Total() int { return len(d.Families) + len(d.Editors) }

// FencesReadOnly says fenced families show with nothing to change them: the
// switch is off while one still holds.
func (d familiesData) FencesReadOnly() bool { return d.ReadOnly && len(d.Families) > 0 }

// KeyLevels are the levels the index's key explains, open to sealed.
func (d familiesData) KeyLevels() []core.Isolation { return familyLevels }

// familyView is one fenced family as the page shows it.
type familyView struct {
	Name    string             `json:"name"`
	Level   core.Isolation     `json:"level"`
	Href    string             `json:"href"`
	Members []familyMemberView `json:"members"`
	Flows   []familyFlowView   `json:"flows"`
	Changes []familyChangeView `json:"changes,omitempty"`
	// Attachable are the projects an attach may name; FlowTargets the
	// projects a new standing flow may go into. HTML only.
	Attachable  []string `json:"-"`
	FlowTargets []string `json:"-"`
}

// Plain are the members that share freely, in project order.
func (f familyView) Plain() []familyMemberView {
	var out []familyMemberView
	for _, m := range f.Members {
		if m.Role != "compartment" {
			out = append(out, m)
		}
	}
	return out
}

// Walled are the members that keep a fence of their own, in project order.
func (f familyView) Walled() []familyMemberView {
	var out []familyMemberView
	for _, m := range f.Members {
		if m.Role == "compartment" {
			out = append(out, m)
		}
	}
	return out
}

// familyMemberView is one member and its role.
type familyMemberView struct {
	Project string `json:"project"`
	// Role is "plain" or "compartment".
	Role string `json:"role"`
	// Own is the member's own isolation (open for a plain member), Presents
	// the level it presents outside the family.
	Own      core.Isolation `json:"own"`
	Presents core.Isolation `json:"presents"`
}

// RoleText is the role in a sentence.
func (m familyMemberView) RoleText() string {
	if m.Role == "plain" {
		return "plain member"
	}
	return string(m.Own) + " compartment"
}

// familyMemberMenuView is one member as the fence map draws it (the
// family-member partial): its chip, and with fences on, the menu that changes
// its role or detaches it. Base is the family's change route.
type familyMemberMenuView struct {
	On     bool
	Base   string
	Member familyMemberView
}

// familyMemberMenu builds a member's chip and menu for the template.
func familyMemberMenu(on bool, base string, m familyMemberView) familyMemberMenuView {
	return familyMemberMenuView{On: on, Base: base, Member: m}
}

// familyFlowView is one open standing flow.
type familyFlowView struct {
	ID    string    `json:"id"`
	To    string    `json:"to"`
	Kinds []string  `json:"kinds"`
	Since time.Time `json:"since"`
}

// KindsText is the kinds in a sentence.
func (f familyFlowView) KindsText() string { return approval.JoinAnd(f.Kinds) }

// familyChangeView is one applied change in the change record.
type familyChangeView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject,omitempty"`
	Summary   string    `json:"summary"`
	Release   bool      `json:"release"`
	Proof     string    `json:"proof"`
	DecidedBy string    `json:"decidedBy"`
	Hash      string    `json:"hash"`
	At        time.Time `json:"at"`
}

// ShortHash is the hash's first twelve hex digits, for a row.
func (c familyChangeView) ShortHash() string { return shortHash(c.Hash) }

// shortHash shortens a "sha256:<hex>" hash for a row.
func shortHash(h string) string {
	hexPart := strings.TrimPrefix(h, "sha256:")
	if len(hexPart) > 12 {
		hexPart = hexPart[:12]
	}
	return hexPart
}

// memberView projects a member's fence.
func memberView(f store.Fence) familyMemberView {
	m := familyMemberView{Project: f.Project, Role: "plain", Own: f.Inner, Presents: f.Outer}
	if f.Compartment {
		m.Role = "compartment"
	}
	return m
}

// familyViewOf projects a fenced family, with its change record when
// withChanges.
func (s *Service) familyViewOf(ctx context.Context, f store.FencedFamily, withChanges bool) (familyView, error) {
	v := familyView{Name: f.Name, Level: f.Isolation, Href: familyHref(f.Name), Members: []familyMemberView{},
		Flows: []familyFlowView{}}
	for _, m := range f.Members {
		v.Members = append(v.Members, memberView(m))
	}
	for _, fl := range f.Flows {
		v.Flows = append(v.Flows, familyFlowView{ID: fl.ID, To: fl.To, Kinds: fl.Kinds, Since: fl.CreatedAt})
	}
	if !withChanges {
		return v, nil
	}
	changes, err := store.FamilyChanges(ctx, s.writeDB(), f.Name)
	if err != nil {
		return familyView{}, err
	}
	for _, c := range changes {
		v.Changes = append(v.Changes, familyChangeView{
			ID: c.ID, Kind: c.Kind, Subject: c.Subject, Summary: familyChangeSummary(c.Effects.Change),
			Release: c.Effects.Release, Proof: c.Proof, DecidedBy: c.DecidedBy, Hash: c.Hash, At: c.At,
		})
	}
	return v, nil
}

// familiesModel reads the page's model: every fenced family (with its change
// record when one is named), the open families, and the forms' choices.
func (s *Service) familiesModel(ctx context.Context, name string) (familiesData, error) {
	db := s.writeDB()
	on := s.familiesOn(ctx)
	fenced, err := store.FencedFamilies(ctx, db)
	if err != nil {
		return familiesData{}, err
	}
	open, err := store.ProjectFamilies(ctx, db)
	if err != nil {
		return familiesData{}, err
	}
	projects, err := store.ListProjects(ctx, db)
	if err != nil {
		return familiesData{}, err
	}
	d := familiesData{On: on, ReadOnly: !on, PasskeyRequired: s.passkeyRequired(), Families: []familyView{},
		Open: sortedFamilies(open), Levels: []core.Isolation{core.IsolationConfidential, core.IsolationSealed},
		FlowKinds: access.FlowKinds, Fences: on || len(fenced) > 0, NewLevels: []core.Isolation{core.IsolationOpen}}
	if on {
		d.NewLevels = familyLevels
	}
	inFenced := map[string]string{}
	for _, f := range fenced {
		for _, m := range f.Members {
			inFenced[m.Project] = f.Name
		}
	}
	var registered []string
	for _, p := range projects {
		if p.Retired() || strings.TrimSpace(p.Slug) == "" {
			continue
		}
		registered = append(registered, p.Slug)
		if inFenced[p.Slug] == "" {
			d.Choices = append(d.Choices, p.Slug)
		}
	}
	for _, f := range fenced {
		v, err := s.familyViewOf(ctx, f, f.Name == name)
		if err != nil {
			return familiesData{}, err
		}
		if f.Name == name {
			v.Attachable = slices.Clone(d.Choices)
			flowed := map[string]bool{}
			for _, fl := range f.Flows {
				flowed[fl.To] = true
			}
			for _, slug := range registered {
				if inFenced[slug] != f.Name && !flowed[slug] {
					v.FlowTargets = append(v.FlowTargets, slug)
				}
			}
			d.Family = &v
		}
		d.Families = append(d.Families, v)
	}
	if name != "" && d.Family == nil {
		for i := range d.Open {
			if d.Open[i].Name == name {
				d.OpenFamily = &d.Open[i]
			}
		}
	}
	if err := s.withOpenFamilies(ctx, &d, open, inFenced, name); err != nil {
		return familiesData{}, err
	}
	briefing, _, err := store.BriefingConfig(ctx, s.db(ctx), s.cfg.BriefingCfg)
	if err != nil {
		return familiesData{}, err
	}
	d.Share = familyShareOf(briefing)
	return d, nil
}

// familiesPage is the Families screen: GET /console/families. With kind= it
// is the preview of a new family's fence (the answer to the new family's
// dialog at a fenced level, familySave: its name is a field there, not yet a
// path), which answers only while the fence surfaces show.
func (s *Service) familiesPage(w http.ResponseWriter, r *http.Request) {
	if q := r.URL.Query(); q.Has("kind") {
		shown, err := s.familiesVisible(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if !shown {
			s.featureOff(w, r, features.FamilyFences)
			return
		}
		names := q["family"]
		if len(names) != 1 {
			s.badRequest(w, r, "family must be given exactly once: the family's name")
			return
		}
		change, err := familyChangeOf(names[0], q)
		if err != nil {
			s.badRequest(w, r, err.Error())
			return
		}
		s.renderFamilyPreview(w, r, change)
		return
	}
	d, err := s.familiesModel(r.Context(), "")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, "families", pageData{Title: "Families", Active: "families", Data: d})
}

// familyPage is one family's page: GET /console/families/{name}.
func (s *Service) familyPage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := validate.Name(name); err != nil {
		s.badRequest(w, r, "family name: "+err.Error())
		return
	}
	d, err := s.familiesModel(r.Context(), name)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Family == nil && d.OpenFamily == nil {
		s.notFound(w, r, "No family named "+name+".")
		return
	}
	s.render(w, r, "families", pageData{Title: "Family " + name, Active: "families", Data: d})
}

// --- Words --------------------------------------------------------------------

// familyChangeSummary says a change in the owner's words.
func familyChangeSummary(c store.FamilyChange) string {
	switch c.Kind {
	case store.FamilyChangeFence:
		line := "Fence family " + c.Family + " at " + string(c.Level)
		if len(c.Members) > 0 {
			line += ", with " + approval.JoinAnd(c.Members)
		}
		return line
	case store.FamilyChangeAttach:
		if !c.Own.FencesOutbound() {
			return "Attach " + c.Project + " to family " + c.Family + " as a plain member"
		}
		return "Attach " + c.Project + " to family " + c.Family + " as a " + string(c.Own) + " compartment"
	case store.FamilyChangeDetach:
		return "Detach " + c.Project + " from family " + c.Family
	case store.FamilyChangeRole:
		if !c.Own.FencesOutbound() {
			return "Make " + c.Project + " a plain member of family " + c.Family
		}
		return "Make " + c.Project + " a " + string(c.Own) + " compartment of family " + c.Family
	case store.FamilyChangeLevel:
		return "Set family " + c.Family + "'s level to " + string(c.Level)
	case store.FamilyChangeFlowAdd:
		return "Open a standing flow from family " + c.Family + " into " + c.Project + ", for " + approval.JoinAnd(c.Kinds)
	case store.FamilyChangeFlowEnd:
		return "End the standing flow " + shortID(c.Flow) + " of family " + c.Family
	case store.FamilyChangeUnfence:
		return "Unfence family " + c.Family
	}
	return c.Kind
}

// fenceWords says where a project sits.
func fenceWords(f store.Fence) string {
	switch {
	case f.Family == "" && !f.Outer.FencesOutbound():
		return "open, in no fenced family"
	case f.Family == "":
		return string(f.Outer) + ", standalone"
	case f.Compartment:
		return string(f.Inner) + " compartment of " + f.Family + " (presents " + string(f.Outer) + ")"
	}
	return "plain member of " + f.Family + " (presents " + string(f.Outer) + ")"
}

// reachUnitWords names a unit a reach line names: a project, a family's plain
// members, or the outsiders at a level.
func reachUnitWords(unit string) string {
	switch unit {
	case store.ReachOutsideOpen:
		return "open projects and the global scope outside the family"
	case store.ReachOutsideConfidential:
		return "confidential projects outside the family"
	case store.ReachOutsideSealed:
		return "sealed projects outside the family"
	}
	if family, ok := access.FamilyOfLabel(unit); ok {
		return "family " + family + "'s plain members"
	}
	return unit
}

// reachLine says one reach that opens or closes.
func reachLine(rc store.ReachChange) familyEffectLine {
	from, to := reachUnitWords(rc.From), reachUnitWords(rc.To)
	var parts []string
	opens := false
	switch rc.Read {
	case store.ReachOpens:
		parts, opens = append(parts, "may now read "+to), true
	case store.ReachCloses:
		parts = append(parts, "may no longer read "+to)
	}
	switch rc.Write {
	case store.ReachOpens:
		parts, opens = append(parts, "may now write into "+to), true
	case store.ReachCloses:
		parts = append(parts, "may no longer write into "+to)
	}
	tone := "ok"
	if opens {
		tone = "warn"
	}
	return familyEffectLine{Text: "Sessions of " + from + " " + strings.Join(parts, ", and "), Tone: tone}
}

// releaseByKindWords is the banner of a release that opens no reach the
// preview lists: the store counts some changes releases by their kind
// (store.PreviewFamilyChange), whatever their reach does.
func releaseByKindWords(kind string) string {
	what := map[string]string{
		store.FamilyChangeAttach:  "An attach",
		store.FamilyChangeDetach:  "A detach",
		store.FamilyChangeUnfence: "An unfence",
	}[kind]
	if what == "" {
		return "This change is a release by its kind, so it takes your approval even though, as listed below, no reach opens."
	}
	return what + " is always a release, so it takes your approval even though, as listed below, no reach opens."
}

// --- The preview --------------------------------------------------------------

// familyEffectLine is one line of what a change does, with its tone: warn for
// what it opens, ok for what it closes, "" for what it only moves.
type familyEffectLine struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
}

// familyFenceLine is one project whose fence moves.
type familyFenceLine struct {
	Project string `json:"project"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

// familyPreviewData is the preview page: the change, what it does, the hash
// a decision carries, and the proof it takes.
type familyPreviewData struct {
	Change  store.FamilyChange        `json:"change"`
	Summary string                    `json:"summary"`
	Preview store.FamilyChangePreview `json:"preview"`
	Hash    string                    `json:"hash"`
	Release bool                      `json:"release"`
	// ReleaseWhy words a release that opens no reach the page lists: one the
	// store counts a release by its kind (an attach, a detach, an unfence), so
	// the banner never claims reach opens when every line says it closes.
	ReleaseWhy string `json:"release_why,omitempty"`
	Blocked    bool   `json:"blocked"`
	// Proof is the proof the change takes here: passkey or confirm.
	Proof  string            `json:"proof"`
	Fences []familyFenceLine `json:"fences"`
	// Lines are the reach and topology the change moves; Info what it acts
	// on as it stands at the apply, which the hash does not cover.
	Lines []familyEffectLine `json:"lines"`
	Info  []string           `json:"info"`
	// Withheld says the preview leaves out what the change touches in a
	// locked project this request does not read (shownFamilyInfo); Info then
	// ends with familyWithheldWords.
	Withheld bool `json:"withheld,omitempty"`
	// Fields are the change as hidden fields, for the page's forms; Action
	// is where they post; Back the family page.
	Fields []needField `json:"-"`
	Action string      `json:"-"`
	Back   string      `json:"-"`
	// On says changes may be made (the feature on); Passkey where a passkey
	// ceremony stands for this request.
	On      bool         `json:"-"`
	Passkey passkeyReady `json:"-"`
}

// ShortHash is the hash's first twelve hex digits.
func (p *familyPreviewData) ShortHash() string { return shortHash(p.Hash) }

// newFamilyPreviewData words a preview for the request in ctx: what it
// touches in a locked project the request does not read is left out
// (shownFamilyInfo), and the hash stays the one over the whole world.
func (s *Service) newFamilyPreviewData(ctx context.Context, p store.FamilyChangePreview) (*familyPreviewData, error) {
	c := p.Effects.Change
	info, withheld, err := s.shownFamilyInfo(ctx, p.Effects, p.Info)
	if err != nil {
		return nil, err
	}
	p.Info = info
	d := &familyPreviewData{
		Change: c, Summary: familyChangeSummary(c), Preview: p, Hash: p.Hash, Release: p.Effects.Release,
		Blocked: p.Effects.Blocked(), Proof: p.Proof(s.passkeyRequired()), Fences: []familyFenceLine{},
		Lines: []familyEffectLine{}, Info: []string{}, Action: familyHref(c.Family) + "/change", Back: familyHref(c.Family),
	}
	if c.Kind == store.FamilyChangeFence {
		// A fence names a family no fenced page has yet: back is the open
		// family's own page when it fences one, else the index.
		d.Back = familiesPath
		open, err := store.ProjectFamilies(ctx, s.writeDB())
		if err != nil {
			return nil, err
		}
		if _, ok := open[c.Family]; ok {
			d.Back = familyHref(c.Family)
		}
	}
	for _, f := range p.Effects.Fences {
		d.Fences = append(d.Fences, familyFenceLine{Project: f.Project, Before: fenceWords(f.Before), After: fenceWords(f.After)})
	}
	for _, rc := range p.Effects.Reach {
		d.Lines = append(d.Lines, reachLine(rc))
	}
	e := p.Effects
	if e.MovesOpenFamily {
		d.Lines = append(d.Lines, familyEffectLine{Text: "The open family " + c.Family + " becomes this fenced family."})
	}
	for _, l := range e.LeavesFamilies {
		d.Lines = append(d.Lines, familyEffectLine{Text: l.Project + " leaves the open family " + l.Family + "."})
	}
	for _, l := range e.DetachesParents {
		d.Lines = append(d.Lines, familyEffectLine{Text: l.Child + " is detached from its parent " + l.Parent + "."})
	}
	for _, l := range e.BlockedBy {
		d.Lines = append(d.Lines, familyEffectLine{Text: "Blocked: " + l.Child + " is a child of " + l.Parent +
			", and the change would leave the link across the fence. Re-parent it first.", Tone: "danger"})
	}
	for _, id := range e.EndsFlows {
		d.Lines = append(d.Lines, familyEffectLine{Text: "Ends the standing flow " + shortID(id) + ".", Tone: "ok"})
	}
	// A standing flow opens no reach the fences compute: it is its own edge,
	// so the preview words it from the change.
	if c.Kind == store.FamilyChangeFlowAdd {
		d.Lines = append(d.Lines, familyEffectLine{Text: "Sessions of family " + c.Family + "'s plain members may now send " +
			approval.JoinAnd(c.Kinds) + " items into " + c.Project + " through this flow. A compartment's content never rides it.",
			Tone: "warn"})
	}
	if d.Release && !slices.ContainsFunc(d.Lines, func(l familyEffectLine) bool { return l.Tone == "warn" }) {
		d.ReleaseWhy = releaseByKindWords(c.Kind)
	}
	if n := len(p.Info.EndsGrants); n > 0 {
		d.Info = append(d.Info, "Ends "+plural(n, "live grant", "live grants")+" whose project changes unit.")
	}
	for _, hc := range p.Info.Conversations {
		d.Info = append(d.Info, plural(hc.Count, "live conversation", "live conversations")+" homed in "+hc.Project+
			" "+pluralVerb(hc.Count, "is", "are")+" judged by the new fences at its next request.")
	}
	if n := p.Info.Copies; n > 0 {
		d.Info = append(d.Info, plural(n, "item", "items")+" in "+c.Project+" "+pluralVerb(n, "was", "were")+
			" written by sessions homed elsewhere in the family: the detach releases them with it.")
	}
	if withheld {
		d.Withheld = true
		d.Info = append(d.Info, familyWithheldWords)
	}
	for k, vals := range familyChangeValues(c) {
		for _, v := range vals {
			d.Fields = append(d.Fields, needField{k, v})
		}
	}
	slices.SortFunc(d.Fields, func(a, b needField) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	return d, nil
}

// familyWithheldWords stand in a preview for what it leaves out: a locked
// project's work, with no number.
const familyWithheldWords = "Some projects in this change are locked: unlock them to see what the change touches there."

// shownFamilyInfo is info as the request in ctx may see it. The change's
// effects are metadata the owner's surface names (projects, fences, reach),
// but its info counts work: a locked project's live conversations, the items
// a detach releases from it, and the grants into or out of it stay absent
// until the browser unlocks it, as the request's handle keeps them
// (console-reads-through-the-request-handle; lockedHere is the reach that
// chose the handle). withheld reports a project the change moves, or a grant
// it ends, that is locked here, whether or not it held anything: the line
// that says so tells nothing more. The grants are read by id on the main
// handle, for their two projects alone, only while something is locked.
func (s *Service) shownFamilyInfo(ctx context.Context, e store.FamilyChangeEffects, info store.FamilyChangeInfo) (store.FamilyChangeInfo, bool, error) {
	if len(lockedProjects(ctx)) == 0 {
		return info, false, nil
	}
	withheld := false
	for _, f := range e.Fences {
		if lockedHere(ctx, f.Project) {
			withheld = true
		}
	}
	shown := store.FamilyChangeInfo{}
	for _, h := range info.Conversations {
		if lockedHere(ctx, h.Project) {
			withheld = true
			continue
		}
		shown.Conversations = append(shown.Conversations, h)
	}
	if e.Change.Kind == store.FamilyChangeDetach && lockedHere(ctx, e.Change.Project) {
		withheld = true
	} else {
		shown.Copies = info.Copies
	}
	for _, id := range info.EndsGrants {
		g, err := store.AccessGrantByID(ctx, s.writeDB(), id)
		if err != nil {
			return store.FamilyChangeInfo{}, false, fmt.Errorf("console: a grant the change ends: %w", err)
		}
		if lockedHere(ctx, g.Project) || lockedHere(ctx, g.FromProject) {
			withheld = true
			continue
		}
		shown.EndsGrants = append(shown.EndsGrants, id)
	}
	return shown, withheld, nil
}

// pluralVerb is one for n == 1, many otherwise.
func pluralVerb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// familyPreviewError says a preview the store could not answer, and its
// status: the change names nothing it can act on.
func familyPreviewError(err error) (string, int) {
	switch {
	case errors.Is(err, store.ErrInvalidFamilyChange):
		return strings.TrimPrefix(err.Error(), "store.PreviewFamilyChange: "), http.StatusBadRequest
	case errors.Is(err, store.ErrFamilyNotFound):
		return "No fenced family has that name: fence it first.", http.StatusNotFound
	case errors.Is(err, store.ErrProjectNotFound):
		return "That project is not registered.", http.StatusNotFound
	case errors.Is(err, store.ErrFamilyExists):
		return "That family is fenced already.", http.StatusConflict
	case errors.Is(err, store.ErrFamilyMember):
		return "A project it names already belongs to a fenced family: one fenced family per project.", http.StatusConflict
	case errors.Is(err, store.ErrFamilyNoChange):
		return "The change changes nothing: it is that way already.", http.StatusConflict
	case errors.Is(err, store.ErrFamilyNoMembers):
		return "A fenced family needs at least one member: name its members, or unfence it instead.", http.StatusConflict
	case errors.Is(err, store.ErrFamilyFlowExists):
		return "The family already has an open standing flow into that project: end it first.", http.StatusConflict
	case errors.Is(err, store.ErrFamilyFlowNotFound):
		return "The family has no such open standing flow.", http.StatusNotFound
	}
	return "", 0
}

// previewFamilyChange previews change on the main handle, answering a store
// refusal itself (and reporting false) in the request's format.
func (s *Service) previewFamilyChange(w http.ResponseWriter, r *http.Request, change store.FamilyChange) (store.FamilyChangePreview, bool) {
	p, err := store.PreviewFamilyChange(r.Context(), s.writeDB(), change, time.Now().UTC())
	if err == nil {
		return p, true
	}
	msg, status := familyPreviewError(err)
	if status == 0 {
		s.serverError(w, r, err)
		return store.FamilyChangePreview{}, false
	}
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return store.FamilyChangePreview{}, false
	}
	back := familyHref(change.Family)
	if change.Kind == store.FamilyChangeFence {
		back = familiesPath
	}
	http.Redirect(w, r, back+"?error="+url.QueryEscape(msg), http.StatusSeeOther)
	return store.FamilyChangePreview{}, false
}

// familyPreviewJSON is the preview as a JSON caller reads it.
type familyPreviewJSON struct {
	Summary string                    `json:"summary"`
	Preview store.FamilyChangePreview `json:"preview"`
	Hash    string                    `json:"hash"`
	Release bool                      `json:"release"`
	Blocked bool                      `json:"blocked"`
	Proof   string                    `json:"proof"`
	// Withheld says the preview's info leaves out a locked project's work.
	Withheld bool `json:"withheld,omitempty"`
}

func previewJSON(d *familyPreviewData) familyPreviewJSON {
	return familyPreviewJSON{Summary: d.Summary, Preview: d.Preview, Hash: d.Hash, Release: d.Release, Blocked: d.Blocked,
		Proof: d.Proof, Withheld: d.Withheld}
}

// familyChangePreview is the preview page: GET /console/families/{name}/change.
func (s *Service) familyChangePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Has("family") {
		s.badRequest(w, r, "family is the path's: drop the family field")
		return
	}
	change, err := familyChangeOf(r.PathValue("name"), q)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	s.renderFamilyPreview(w, r, change)
}

// renderFamilyPreview answers change's preview: the page, or its JSON.
func (s *Service) renderFamilyPreview(w http.ResponseWriter, r *http.Request, change store.FamilyChange) {
	change, err := s.atOwnLevel(r.Context(), change)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p, ok := s.previewFamilyChange(w, r, change)
	if !ok {
		return
	}
	pd, err := s.newFamilyPreviewData(r.Context(), p)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, previewJSON(pd))
		return
	}
	pd.On = s.familiesOn(r.Context())
	if pd.Passkey, err = s.passkeyReadyFor(r); err != nil {
		s.serverError(w, r, err)
		return
	}
	d, err := s.familiesModel(r.Context(), change.Family)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Preview = pd
	s.render(w, r, "families", pageData{Title: "Preview: " + pd.Summary, Active: "families", Data: d})
}

// familyMoved answers a decision whose preview no longer holds: the world
// moved since the owner looked. The browser is shown the new preview; a JSON
// caller gets it with a 409.
func (s *Service) familyMoved(w http.ResponseWriter, r *http.Request, change store.FamilyChange) {
	const msg = "The family changed since the preview you approved, so nothing was applied. This is the preview as it stands now."
	p, ok := s.previewFamilyChange(w, r, change)
	if !ok {
		return
	}
	if wantsJSON(r) {
		pd, err := s.newFamilyPreviewData(r.Context(), p)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": msg, "moved": true, "preview": previewJSON(pd)})
		return
	}
	http.Redirect(w, r, familyChangeHref(p.Effects.Change)+"&error="+url.QueryEscape(msg), http.StatusSeeOther)
}

// familyApplyAnswer is an applied change, as a JSON caller reads it.
type familyApplyAnswer struct {
	Applied bool                     `json:"applied"`
	Change  store.FamilyChangeRecord `json:"change"`
	// Withheld says Change.Info leaves out a locked project's work.
	Withheld bool   `json:"withheld,omitempty"`
	Message  string `json:"message"`
	Next     string `json:"next"`
}

// familyApplied answers a change that landed.
func (s *Service) familyApplied(w http.ResponseWriter, r *http.Request, rec store.FamilyChangeRecord) {
	msg := familyChangeSummary(rec.Effects.Change) + ": applied."
	next := familyHref(rec.Family) + "#family-changes"
	if rec.Kind == store.FamilyChangeUnfence {
		next = familiesPath
	}
	if wantsJSON(r) {
		// What the apply acted on is the preview's info at the apply: a
		// locked project's part stays out of the answer as it does there.
		info, withheld, err := s.shownFamilyInfo(r.Context(), rec.Effects, rec.Info)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		rec.Info = info
		writeJSON(w, http.StatusOK, familyApplyAnswer{Applied: true, Change: rec, Withheld: withheld, Message: msg, Next: next})
		return
	}
	target, frag, _ := strings.Cut(next, "#")
	if frag != "" {
		frag = "#" + frag
	}
	http.Redirect(w, r, target+"?notice="+url.QueryEscape(msg)+frag, http.StatusSeeOther)
}

// familyRefused answers a decision the change cannot take, nothing written.
func (s *Service) familyRefused(w http.ResponseWriter, r *http.Request, change store.FamilyChange, status int, msg string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	http.Redirect(w, r, familyChangeHref(change)+"&error="+url.QueryEscape(msg), http.StatusSeeOther)
}

// recordFamilyChanged records family.changed for an applied change: its id,
// kind, hash and proof, never a name or a slug.
func (s *Service) recordFamilyChanged(ctx context.Context, rec store.FamilyChangeRecord, by string) {
	log := s.eventLog(ctx)
	if log == nil {
		return
	}
	payload := map[string]any{"kind": rec.Kind, "preview_hash": rec.Hash, "release": rec.Effects.Release,
		"proof": rec.Proof, "by": by}
	if rec.CredentialID != "" {
		payload["credential"] = rec.CredentialID
	}
	if _, err := log.Record(ctx, core.Event{Kind: core.EventFamilyChanged, ItemID: rec.ID, Payload: payload}); err != nil {
		s.logger.Warn("console: record family change", "change", rec.ID, "error", err)
	}
}

// applyFamilyChange applies change with decision and answers the outcome:
// applied (and recorded), moved (the new preview), or refused.
func (s *Service) applyFamilyChange(w http.ResponseWriter, r *http.Request, change store.FamilyChange, d store.FamilyDecision, by string) (store.FamilyChangeRecord, bool) {
	rec, err := store.ApplyFamilyChange(r.Context(), s.writeDB(), change, d, time.Now().UTC())
	switch {
	case errors.Is(err, store.ErrFamilyChangeMoved):
		s.familyMoved(w, r, change)
		return store.FamilyChangeRecord{}, false
	case errors.Is(err, store.ErrFamilyChangeBlocked):
		s.familyRefused(w, r, change, http.StatusConflict, "The change is blocked by parent links across the fence: re-parent them first.")
		return store.FamilyChangeRecord{}, false
	case errors.Is(err, store.ErrFamilyProof):
		s.familyRefused(w, r, change, http.StatusForbidden, "This change is a release, and it takes the owner's own proof.")
		return store.FamilyChangeRecord{}, false
	case err != nil:
		if msg, status := familyPreviewError(err); status != 0 {
			s.familyRefused(w, r, change, status, msg)
			return store.FamilyChangeRecord{}, false
		}
		s.serverError(w, r, err)
		return store.FamilyChangeRecord{}, false
	}
	s.recordFamilyChanged(r.Context(), rec, by)
	return rec, true
}

// familyChangeApply applies a change with a confirm: POST
// /console/families/{name}/change, the change's fields, hash= the preview's
// hash, and confirm=1. A pure tightening takes it from the owner or one of
// the owner's agents; a release takes it from the owner alone (an agent's
// process is refused), and only without peer_auth, where it is today's loosen
// proof. Under peer_auth a release takes the passkey (the /begin and /finish
// routes).
func (s *Service) familyChangeApply(w http.ResponseWriter, r *http.Request) {
	if r.Form.Has("family") {
		s.badRequest(w, r, "family is the path's: drop the family field")
		return
	}
	change, err := familyChangeOf(r.PathValue("name"), r.PostForm)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	hash, once, _ := formOnce(r, "hash")
	if !once || hash == "" {
		s.badRequest(w, r, "hash must be given exactly once: the preview's hash")
		return
	}
	if v, once, _ := formOnce(r, "confirm"); !once || v != "1" {
		s.badRequest(w, r, `confirm must be exactly one value of "1": preview the change first, then confirm it`)
		return
	}
	p, ok := s.previewFamilyChange(w, r, change)
	if !ok {
		return
	}
	if p.Hash != hash {
		s.familyMoved(w, r, change)
		return
	}
	if p.Effects.Blocked() {
		s.familyRefused(w, r, change, http.StatusConflict, "The change is blocked by parent links across the fence: re-parent them first.")
		return
	}
	by, decidedBy := "console", store.FamilyDecidedByOwner
	if p.Effects.Release {
		// A release is the owner's own decision, never an agent's.
		if refusedFromAgent(w, r) {
			return
		}
		if s.passkeyRequired() {
			s.familyRefused(w, r, change, http.StatusConflict,
				"This change is a release: under peer_auth it takes your passkey. Use the passkey button on its preview.")
			return
		}
	} else if access.FromAgent(r.Context()) {
		// One of the owner's agents may confirm a pure tightening (F7); the
		// record says an agent decided it.
		by, decidedBy = familyDecidedByAgent, familyDecidedByAgent
	}
	rec, ok := s.applyFamilyChange(w, r, change, store.FamilyDecision{
		Hash: hash, Proof: store.FamilyProofConfirm, DecidedBy: decidedBy, PasskeyRequired: s.passkeyRequired(),
	}, by)
	if !ok {
		return
	}
	s.familyApplied(w, r, rec)
}

// familyCeremonyRequest reads what both passkey routes share: the change, the
// hash shown, and its preview as it stands, which must still hash to it and
// be a release taking the passkey. It answers and reports false when the
// request cannot go on. The ceremony runs in the browser the owner signed in.
func (s *Service) familyCeremonyRequest(w http.ResponseWriter, r *http.Request) (store.FamilyChange, store.FamilyChangePreview, hashApprover, bool) {
	refuse := func(status int, msg string) (store.FamilyChange, store.FamilyChangePreview, hashApprover, bool) {
		writeJSON(w, status, map[string]string{"error": msg})
		return store.FamilyChange{}, store.FamilyChangePreview{}, nil, false
	}
	approvals, ok := s.hashApprovals()
	if !ok || !s.cfg.Approvals.PasskeysOn() {
		return refuse(http.StatusNotFound, "passkeys are not configured on this daemon: without peer_auth a release takes your confirm")
	}
	if s.classify(r) != credCookie {
		return refuse(http.StatusForbidden, "a release needs your passkey: open its preview in the browser you sign in to the console with")
	}
	if r.Form.Has("family") {
		return refuse(http.StatusBadRequest, "family is the path's: drop the family field")
	}
	change, err := familyChangeOf(r.PathValue("name"), r.PostForm)
	if err != nil {
		return refuse(http.StatusBadRequest, err.Error())
	}
	hash, once, _ := formOnce(r, "hash")
	if !once || hash == "" {
		return refuse(http.StatusBadRequest, "hash must be given exactly once: the preview's hash")
	}
	// The ceremony routes answer JSON whatever the request accepts: the
	// page's script reads them.
	r.Header.Set("Accept", "application/json")
	p, ok := s.previewFamilyChange(w, r, change)
	if !ok {
		return store.FamilyChange{}, store.FamilyChangePreview{}, nil, false
	}
	if p.Hash != hash {
		s.familyMoved(w, r, change)
		return store.FamilyChange{}, store.FamilyChangePreview{}, nil, false
	}
	if p.Effects.Blocked() {
		return refuse(http.StatusConflict, "The change is blocked by parent links across the fence: re-parent them first.")
	}
	if p.Proof(s.passkeyRequired()) != store.FamilyProofPasskey {
		return refuse(http.StatusConflict, "this change only tightens: it takes your confirm, not a passkey")
	}
	return change, p, approvals, true
}

// familyChangeBegin starts the passkey ceremony over a release's preview
// hash: POST /console/families/{name}/change/begin.
func (s *Service) familyChangeBegin(w http.ResponseWriter, r *http.Request) {
	_, p, approvals, ok := s.familyCeremonyRequest(w, r)
	if !ok {
		return
	}
	begun, err := approvals.BeginHashApproval(r.Context(), approval.HashFamilyChange, p.Hash)
	if err != nil {
		s.hashCeremonyError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": begun.ID, "options": begun.Options, "hash": p.Hash})
}

// familyChangeFinish verifies the passkey's assertion over the preview hash
// and applies the release as the owner: POST
// /console/families/{name}/change/finish.
func (s *Service) familyChangeFinish(w http.ResponseWriter, r *http.Request) {
	change, p, approvals, ok := s.familyCeremonyRequest(w, r)
	if !ok {
		return
	}
	cred, err := approvals.FinishHashApproval(r.Context(), r.PostForm.Get("id"), approval.HashFamilyChange, p.Hash,
		[]byte(r.PostForm.Get("response")))
	if err != nil {
		s.hashCeremonyError(w, r, err)
		return
	}
	rec, ok := s.applyFamilyChange(w, r, change, store.FamilyDecision{
		Hash: p.Hash, Proof: store.FamilyProofPasskey, CredentialID: cred.ID, DecidedBy: store.FamilyDecidedByOwner,
		PasskeyRequired: true,
	}, "console")
	if !ok {
		return
	}
	s.familyApplied(w, r, rec)
}

// hashCeremonyError answers a refused hash-bound ceremony in the owner's
// words.
func (s *Service) hashCeremonyError(w http.ResponseWriter, r *http.Request, err error) {
	msg, status := "", http.StatusConflict
	switch {
	case errors.Is(err, approval.ErrNoHashApproval):
		msg = "this approval expired or was already used; start again"
	case errors.Is(err, approval.ErrNoPasskey):
		msg = "no passkey is enrolled: add one on the Approvers page first"
	case errors.Is(err, approval.ErrPasskeysOff):
		msg, status = "passkeys are not configured on this daemon", http.StatusNotFound
	case errors.Is(err, approval.ErrInvalidHash):
		msg, status = "that is no approval hash", http.StatusBadRequest
	case errors.Is(err, passkey.ErrUnknownCredential):
		msg = "that passkey is not enrolled here"
	}
	if msg != "" {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	s.approverError(w, r, err)
}
