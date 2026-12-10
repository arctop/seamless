package console

// The open families on the Families screen: the project_families setting
// `seamlessd family` manages too, made, renamed, changed and deleted from the
// screen's dialogs (Settings > Workspaces held them before the screen took
// every family). An open family only shares its members' recent findings in
// each other's briefings; fencing one is a family change (families.go), which
// previews first. So is a new family made at a fenced level: its dialog posts
// here, and the answer is that fence's preview, never a save.
//
// The open families are read through the request's handle, as Settings read
// them (console-reads-through-the-request-handle); the fence topology beside
// them is the main handle's (familiesModel says why).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// familyChoice is a project the new family's dialog offers: registered, not
// retired, and in no fenced family. Isolation is its own fence: an isolated
// project joins a fenced family as a compartment at its own level, and no
// open family.
type familyChoice struct {
	Slug      string
	Name      string
	Isolation core.Isolation
}

// Fenced reports a choice whose own isolation fences it.
func (c familyChoice) Fenced() bool { return c.Isolation.FencesOutbound() }

// familyEditDialog is one open family's edit dialog: its element id, the page
// its forms return to, and the family as its editor draws it.
type familyEditDialog struct {
	ID     string
	Return string
	familyEditor
}

// Href is the family's own page.
func (e familyEditDialog) Href() string { return familyHref(e.Name) }

// familyEditDialogs are the index's edit dialogs, one per open family.
func familyEditDialogs(editors []familyEditor) []familyEditDialog {
	out := make([]familyEditDialog, 0, len(editors))
	for i, e := range editors {
		out = append(out, familyEditDialog{ID: fmt.Sprintf("family-editor-%d", i), Return: familiesPath, familyEditor: e})
	}
	return out
}

// openFamilyOptions are an edit dialog's projects: its members first, then
// the rest, each part in slug order, leaving out the projects a fenced family
// holds (they join no other family; store.SaveProjectFamily refuses them).
func openFamilyOptions(options []familyProjectOption, inFenced map[string]string) []familyProjectOption {
	out := make([]familyProjectOption, 0, len(options))
	for _, o := range options {
		if o.Selected || inFenced[o.Slug] == "" {
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b familyProjectOption) int {
		switch {
		case a.Selected == b.Selected:
			return strings.Compare(a.Slug, b.Slug)
		case a.Selected:
			return -1
		default:
			return 1
		}
	})
	return out
}

// withOpenFamilies fills the page's open families -- their cards' and
// dialogs' editors, the new family's choices, and the open family a page
// names -- through the request's handle. inFenced names each fenced
// family's members, who join no other family.
func (s *Service) withOpenFamilies(ctx context.Context, d *familiesData, open map[string][]string, inFenced map[string]string, name string) error {
	projects, err := store.ListProjects(ctx, s.db(ctx))
	if err != nil {
		return err
	}
	scopes, _ := buildWorkspaceRegistry(projects, nil, open)
	editors, _ := buildFamilyEditors(scopes, open)
	for i := range editors {
		editors[i].Options = openFamilyOptions(editors[i].Options, inFenced)
	}
	d.Editors = familyEditDialogs(editors)
	for _, e := range editors {
		if e.Name == name {
			d.OpenEdit = &familyEditDialog{ID: "family-edit", Return: familyHref(name), familyEditor: e}
		}
	}
	for _, p := range projects {
		slug := strings.TrimSpace(p.Slug)
		if slug == "" || p.Retired() || inFenced[slug] != "" {
			continue
		}
		c := familyChoice{Slug: slug, Name: p.Name, Isolation: isolationOf(p)}
		// Without fences an isolated project has nowhere to join.
		if c.Fenced() && !d.On {
			continue
		}
		d.NewChoices = append(d.NewChoices, c)
	}
	return nil
}

// --- What crosses a fence -------------------------------------------------------

// familyGate is one mark of what crosses a family's edge at a level: its
// state ("yes", "no", or "flow": only through a standing flow), its glyph,
// its word and the sentence its tooltip says.
type familyGate struct {
	State string
	Icon  string
	Word  string
	Title string
}

// familyGates is what crosses a family's edge at a level, as three marks: do
// sessions outside read in, do they write in, and how do the family's own
// sessions write out. It words the matrix (store.CanRead and CanWrite) for the
// eye and decides nothing: no fence reads it.
type familyGates struct {
	Level core.Isolation
	Label string
	Marks []familyGate
}

// famGates is a level's marks, for the fam-gates partial. The level may come
// as a core.Isolation or as the template's own word.
func famGates(level any) familyGates {
	l := core.Isolation(fmt.Sprint(level))
	yes := func(word, title string) familyGate {
		return familyGate{State: "yes", Icon: "check", Word: word, Title: title}
	}
	no := func(word, title string) familyGate {
		return familyGate{State: "no", Icon: "x", Word: word, Title: title}
	}
	flow := familyGate{State: "flow", Icon: "arrow-up-right", Word: "out by flow",
		Title: "Its sessions write outside only through a standing flow you opened"}
	switch l {
	case core.IsolationConfidential:
		return familyGates{Level: l, Label: "Confidential: nothing outside reads in; outside may write in; out only through a standing flow",
			Marks: []familyGate{
				no("read in", "Sessions outside may not read it"),
				yes("write in", "Sessions outside may still write into it: that is how knowledge gets in"),
				flow,
			}}
	case core.IsolationSealed:
		return familyGates{Level: l, Label: "Sealed: nothing outside reads in or writes in; out only through a standing flow",
			Marks: []familyGate{
				no("read in", "Sessions outside may not read it"),
				no("write in", "Sessions outside may not write into it"),
				flow,
			}}
	}
	return familyGates{Level: core.IsolationOpen, Label: "Open: no fence; its members share their recent findings",
		Marks: []familyGate{
			yes("read in", "Sessions outside may read it"),
			yes("write in", "Sessions outside may write into it"),
			yes("write out", "Its sessions may write anywhere"),
		}}
}

// familyLevels are the levels a new family may take, in the dialog's order.
var familyLevels = []core.Isolation{core.IsolationOpen, core.IsolationConfidential, core.IsolationSealed}

// --- Making, changing and deleting an open family ------------------------------

// familyFormReturn is the page an open family's form came from: the index, or
// one family's own page, and nothing else.
func familyFormReturn(r *http.Request) string {
	ret := strings.TrimSpace(r.PostForm.Get("return"))
	u, err := url.Parse(ret)
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" {
		return familiesPath
	}
	name, ok := strings.CutPrefix(u.Path, familiesPath+"/")
	if !ok || validate.Name(name) != nil {
		return familiesPath
	}
	return familyHref(name)
}

// familiesBack answers an open family's form with a 303 to page, the flash in
// param ("notice" or "error") and anchor, when one is given, as its fragment.
func familiesBack(w http.ResponseWriter, r *http.Request, page, param, msg, anchor string) {
	target := page + "?" + param + "=" + url.QueryEscape(msg)
	if anchor != "" {
		target += "#" + anchor
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// familyCardAnchor is a family's card on the index.
func familyCardAnchor(name string) string { return "family-" + url.PathEscape(name) }

// familySave makes an open family, or replaces one family's name and members:
// POST /console/families/save. The picker submits a closed list of known
// project slugs; accepting an arbitrary slug here would let a typo make a
// plausible but inert member that never contributes context.
//
// A new family whose level= is confidential or sealed is not saved here: a
// fence is a family change, and a change previews first. The answer is the
// fence's preview (GET /console/families?kind=fence), which applies nothing
// until it is confirmed there.
func (s *Service) familySave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	back := familyFormReturn(r)
	flash := func(msg string) { familiesBack(w, r, back, "error", msg, "") }
	names, ok := r.PostForm["name"]
	if !ok || len(names) != 1 {
		flash("Enter one family name.")
		return
	}
	name := strings.TrimSpace(names[0])
	if err := validate.Name(name); err != nil {
		flash("Family name: " + err.Error())
		return
	}

	previousName := ""
	if previous, present := r.PostForm["original_name"]; present {
		if len(previous) != 1 || strings.TrimSpace(previous[0]) == "" {
			flash("The family being edited is missing.")
			return
		}
		previousName = strings.TrimSpace(previous[0])
		if err := validate.Name(previousName); err != nil {
			flash("Original family name: " + err.Error())
			return
		}
	}

	members := uniqueNonEmpty(r.PostForm["members"])
	if len(members) == 0 {
		flash("Choose at least one project for the family.")
		return
	}
	for _, member := range members {
		if err := validate.Name(member); err != nil {
			flash("Project slug: " + err.Error())
			return
		}
	}

	level, once, present := formOnce(r, "level")
	if present && !once {
		flash("Choose one level.")
		return
	}
	switch core.Isolation(level) {
	case "", core.IsolationOpen:
	case core.IsolationConfidential, core.IsolationSealed:
		if previousName != "" {
			flash("A family is fenced from its own page, after a preview.")
			return
		}
		if !s.familiesOn(ctx) {
			flash("Family fences are switched off: turn them on in Settings to fence a family.")
			return
		}
		fence := url.Values{"kind": {store.FamilyChangeFence}, "family": {name}, "level": {level}, "members": members}
		http.Redirect(w, r, familiesPath+"?"+fence.Encode(), http.StatusSeeOther)
		return
	default:
		flash("Choose a level: open, confidential or sealed.")
		return
	}

	projects, err := store.ListProjects(ctx, s.db(ctx))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	families, err := store.ProjectFamilies(ctx, s.db(ctx))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	allowed := make(map[string]bool, len(projects)+len(members))
	for _, project := range projects {
		allowed[project.Slug] = true
	}
	if previousName != "" {
		currentMembers, exists := families[previousName]
		if !exists {
			flash(fmt.Sprintf("Family %q no longer exists.", previousName))
			return
		}
		for _, member := range currentMembers {
			allowed[member] = true
		}
	}
	for _, member := range members {
		if !allowed[member] {
			flash(fmt.Sprintf("Unknown project %q.", member))
			return
		}
	}

	// A fenced family's member belongs to no other family. The store refuses
	// it too (ErrFamilyMember); this names the projects and their families.
	fencedFams, err := store.FencedFamilies(ctx, s.writeDB())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	inFenced := map[string]string{}
	for _, f := range fencedFams {
		for _, m := range f.Members {
			inFenced[m.Project] = f.Name
		}
	}
	var held []string
	for _, member := range members {
		if f := inFenced[member]; f != "" {
			held = append(held, fmt.Sprintf("%s (in %s)", member, f))
		}
	}
	if len(held) > 0 {
		flash(fmt.Sprintf("A fenced family's projects join no other family: %s.", strings.Join(held, ", ")))
		return
	}

	// Isolation requires a standalone project, so a fenced slug may not join a
	// family. The guard lives here rather than inside SaveProjectFamily on
	// purpose: gardener.Apply calls AddFamilyMembers during a split, and a new
	// error out of the store would land in serverError's 500 branch instead of
	// this flash. The owner's other route into a family -- tightening a project
	// that is already in one -- is handled by TightenProjectIsolation, which
	// detaches it as part of the tighten.
	fenced, err := store.IsolatedSlugs(ctx, s.db(ctx), members)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(fenced) > 0 {
		labels := make([]string, len(fenced))
		for i, f := range fenced {
			labels[i] = fmt.Sprintf("%s (%s)", f.Slug, f.State)
		}
		flash(fmt.Sprintf("Isolated projects cannot join an open family: %s. Fence the family instead, or set them back to open first.",
			strings.Join(labels, ", ")))
		return
	}

	_, err = store.SaveProjectFamily(ctx, s.writeDB(), previousName, name, members)
	switch {
	case errors.Is(err, store.ErrFamilyExists):
		flash(fmt.Sprintf("A family named %q already exists.", name))
		return
	case errors.Is(err, store.ErrFamilyNotFound):
		flash(fmt.Sprintf("Family %q no longer exists.", previousName))
		return
	case errors.Is(err, store.ErrFamilyMember):
		flash("A fenced family's projects join no other family.")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	verb := "created"
	if previousName != "" {
		verb = "updated"
	}
	msg := fmt.Sprintf("Family %q %s.", name, verb)
	// Back to the family's own page when the form was on it (under its new
	// name), else to its card on the index.
	if previousName != "" && back == familyHref(previousName) {
		familiesBack(w, r, familyHref(name), "notice", msg, "")
		return
	}
	familiesBack(w, r, familiesPath, "notice", msg, familyCardAnchor(name))
}

// familyDelete removes an open family: POST /console/families/delete. Its
// projects lose the shared findings, and nothing else about them changes.
func (s *Service) familyDelete(w http.ResponseWriter, r *http.Request) {
	back := familyFormReturn(r)
	names, ok := r.PostForm["original_name"]
	if !ok || len(names) != 1 {
		familiesBack(w, r, back, "error", "Choose one family to delete.", "")
		return
	}
	name := strings.TrimSpace(names[0])
	if err := validate.Name(name); err != nil {
		familiesBack(w, r, back, "error", "Family name: "+err.Error(), "")
		return
	}
	_, err := store.RemoveFamilyMembers(r.Context(), s.writeDB(), name, nil)
	switch {
	case errors.Is(err, store.ErrFamilyNotFound):
		familiesBack(w, r, back, "error", fmt.Sprintf("Family %q no longer exists.", name), "")
		return
	case errors.Is(err, store.ErrFamilyFenced):
		familiesBack(w, r, back, "error", fmt.Sprintf("Family %q is fenced: unfence it on its page to dissolve it.", name), "")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	familiesBack(w, r, familiesPath, "notice", fmt.Sprintf("Family %q deleted.", name), "")
}
