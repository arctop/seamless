package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The open families live on the Families screen beside the fenced ones
// (families_open.go): made, changed and deleted from its dialogs, each answer
// landing back on that screen.

// A family is made, renamed with new members, and deleted; each answer lands
// on the Families screen: a new family on its card, an edit made on the
// family's own page back on that page under its new name.
func TestOpenFamilySave_CreateUpdateAndDelete(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{})
	ctx := context.Background()
	for _, slug := range []string{"app", "backend", "ops"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}

	rr := postForm(mux, "/console/families/save", url.Values{
		"return": {"/console/families"}, "name": {"product"}, "members": {"app", "backend"},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/families?notice="+url.QueryEscape(`Family "product" created.`)+"#family-product",
		rr.Header().Get("Location"))
	families, err := store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"product": {"app", "backend"}}, families)

	// A create using an occupied name errors instead of silently replacing it.
	rr = postForm(mux, "/console/families/save", url.Values{"name": {"product"}, "members": {"ops"}}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/families?error="), rr.Header().Get("Location"))
	families, err = store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []string{"app", "backend"}, families["product"])

	// Editing on the family's page replaces the member set and can rename the
	// family in one write; the answer is the page under its new name.
	rr = postForm(mux, "/console/families/save", url.Values{
		"return": {"/console/families/product"}, "original_name": {"product"}, "name": {"platform"}, "members": {"backend", "ops"},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/families/platform?notice="+url.QueryEscape(`Family "platform" updated.`), rr.Header().Get("Location"))
	families, err = store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"platform": {"backend", "ops"}}, families)

	// The picker is a closed set: a forged or stale unknown slug is rejected,
	// and the error lands where the form was.
	rr = postForm(mux, "/console/families/save", url.Values{
		"return": {"/console/families/platform"}, "original_name": {"platform"}, "name": {"platform"}, "members": {"not-a-project"},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/families/platform?error="), rr.Header().Get("Location"))
	families, err = store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []string{"backend", "ops"}, families["platform"])

	rr = postForm(mux, "/console/families/delete", url.Values{
		"return": {"/console/families/platform"}, "original_name": {"platform"},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/families?notice="+url.QueryEscape(`Family "platform" deleted.`), rr.Header().Get("Location"),
		"a deleted family's page is gone: back to the index")
	families, err = store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, families)
}

// A new family at a fenced level is not saved: the answer is its fence's
// preview, which fences nothing until it is confirmed there. An edit never
// fences (a family is fenced from its own page).
func TestOpenFamilySave_AFencedLevelOpensThePreview(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	ctx := context.Background()

	rr := postForm(mux, "/console/families/save", url.Values{
		"name": {"example-new"}, "level": {"sealed"}, "members": {ffAlpha, ffBeta},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	want := url.Values{"kind": {"fence"}, "family": {"example-new"}, "level": {"sealed"}, "members": {ffAlpha, ffBeta}}
	require.Equal(t, "/console/families?"+want.Encode(), rr.Header().Get("Location"))
	page := getHTMLBody(t, mux, strings.Replace(rr.Header().Get("Location"), "/console/families?", "/console/settings?s=families&", 1))
	require.Contains(t, page, "data-family-preview")
	require.Contains(t, page, `<a class="btn small door-way" href="/console/families">Cancel</a>`,
		"a family that is not yet anywhere goes back to the index")
	fenced, err := store.FencedFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, fenced, "the preview fences nothing")
	open, err := store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, open)

	_, err = store.SaveProjectFamily(ctx, db, "", ffFamily, []string{ffGamma})
	require.NoError(t, err)
	rr = postForm(mux, "/console/families/save", url.Values{
		"original_name": {ffFamily}, "name": {ffFamily}, "level": {"confidential"}, "members": {ffGamma},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")

	// An open family's fence preview goes back to that family's page.
	page = getHTMLBody(t, mux, "/console/families/"+ffFamily+"/change?kind=fence&level=confidential")
	require.Contains(t, page, `<a class="btn small door-way" href="/console/families/`+ffFamily+`">Cancel</a>`)

	rr = postForm(mux, "/console/families/save", url.Values{
		"name": {"example-other"}, "level": {"porous"}, "members": {ffGamma},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")
}

// A fenced family's member belongs to no other family: an open family's
// save that names one is refused with the project and its family named, not
// a server error, and a fenced family is not deleted as an open one.
func TestOpenFamilySave_RefusesAFencedFamilysMember(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	ctx := context.Background()
	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{ffAlpha: core.IsolationOpen})

	rr := postForm(mux, "/console/families/save", url.Values{
		"name": {"example-open"}, "members": {ffAlpha, ffGamma},
	}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	location := rr.Header().Get("Location")
	require.Contains(t, location, "error=")
	require.Contains(t, location, url.QueryEscape(ffAlpha+" (in "+ffFamily+")"))
	open, err := store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, open)

	rr = postForm(mux, "/console/families/delete", url.Values{"original_name": {ffFamily}}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")
	fenced, err := store.FencedFamilies(ctx, db)
	require.NoError(t, err)
	require.Len(t, fenced, 1)

	// Its edit dialogs never offer a fenced family's member, and list the
	// family's own members first.
	_, err = store.SaveProjectFamily(ctx, db, "", "example-open", []string{ffOutTo})
	require.NoError(t, err)
	page := getHTMLBody(t, mux, "/console/families/example-open")
	dialog := page[strings.Index(page, `<dialog class="family-dialog fam-dialog" id="family-edit"`):]
	dialog = dialog[:strings.Index(dialog, "</dialog>")]
	require.NotContains(t, dialog, `value="`+ffAlpha+`"`)
	require.Less(t, strings.Index(dialog, `value="`+ffOutTo+`" checked`), strings.Index(dialog, `value="`+ffBeta+`"`))
}

// The return field names where the form was: the index or one family's page,
// and nothing else.
func TestFamilyFormReturn_StaysOnTheFamiliesScreen(t *testing.T) {
	for in, want := range map[string]string{
		"":                                        "/console/families",
		"/console/families":                       "/console/families",
		"/console/families/example-co":            "/console/families/example-co",
		"/console/settings?s=workspaces":          "/console/families",
		"/console/families/example-co?x=1":        "/console/families",
		"/console/families/example-co#top":        "/console/families",
		"/console/families/../settings":           "/console/families",
		"https://example.com/console/families/x":  "/console/families",
		"//example.com/console/families/x":        "/console/families",
		"/console/families/example-co/change":     "/console/families",
		"/console/families/example-co%2Fchange":   "/console/families",
		"javascript:alert(1)//console/families/x": "/console/families",
	} {
		req := httptest.NewRequest(http.MethodPost, "/console/families/save", nil)
		req.PostForm = url.Values{"return": {in}}
		require.Equal(t, want, familyFormReturn(req), in)
	}
}

// An edit dialog lists the family's members first, then the rest, each in
// slug order, and leaves out what a fenced family holds unless it is
// already a member.
func TestOpenFamilyOptions_MembersFirstFencedLeftOut(t *testing.T) {
	got := openFamilyOptions([]familyProjectOption{
		{Slug: "a"}, {Slug: "b", Selected: true}, {Slug: "c"}, {Slug: "d", Selected: true}, {Slug: "e"}, {Slug: "f", Selected: true},
	}, map[string]string{"c": "vault", "f": "vault"})
	var slugs []string
	for _, o := range got {
		slugs = append(slugs, o.Slug)
	}
	require.Equal(t, []string{"b", "d", "f", "a", "e"}, slugs)
}

// Each level's three marks: what reads in, what writes in, and how anything
// leaves.
func TestFamGates_EachLevel(t *testing.T) {
	for level, want := range map[string][]string{
		"open":         {"yes", "yes", "yes"},
		"confidential": {"no", "yes", "flow"},
		"sealed":       {"no", "no", "flow"},
	} {
		g := famGates(level)
		require.Equal(t, core.Isolation(level), g.Level)
		require.NotEmpty(t, g.Label)
		var states []string
		for _, m := range g.Marks {
			states = append(states, m.State)
			require.NotEmpty(t, m.Word)
			require.NotEmpty(t, m.Title)
		}
		require.Equal(t, want, states, level)
	}
	require.Equal(t, famGates("open"), famGates(core.IsolationOpen), "a level as the template's word or as itself")
}

// What an open family shares follows the briefing settings in force.
func TestFamilyShareOf_FollowsTheBriefing(t *testing.T) {
	for _, tc := range []struct {
		findings int
		memories bool
		label    string
		off      bool
	}{
		{3, true, "shares findings and memories", false},
		{3, false, "shares findings", false},
		{0, true, "shares memories", false},
		{0, false, "shares nothing", true},
	} {
		got := familyShareOf(config.Briefing{SiblingFindingsCount: tc.findings, IncludeSiblingMemories: tc.memories})
		require.Equal(t, tc.label, got.Label)
		require.Equal(t, tc.off, got.Off)
		require.NotEmpty(t, got.Title)
	}
}

// The index draws every family as a card whose border is its fence: a
// fenced family in its level's tone, each compartment boxed in its own, its
// flows (or that nothing leaves) underneath; an open family dashed, with its
// edit dialog and the fence it may take. With none, the empty state offers
// the one way in.
func TestFamilies_IndexDrawsEachFamilyAsItsFence(t *testing.T) {
	db, mux := newConsoleFeatures(t, config.Features{FamilyFences: true})
	ffProjects(t, db)
	ctx := context.Background()

	empty := getHTMLBody(t, mux, "/console/settings?s=families")
	require.Contains(t, empty, `<section class="fam-empty"`)
	require.Contains(t, empty, `data-dialog-open="family-new"`)
	require.NotContains(t, empty, `<ul class="fam-cards"`)

	storetest.FenceFamily(t, db, ffFamily, core.IsolationConfidential, map[string]core.Isolation{
		ffAlpha: core.IsolationOpen, ffBeta: core.IsolationSealed})
	_, err := store.SaveProjectFamily(ctx, db, "", "example-open", []string{ffGamma, ffOutTo})
	require.NoError(t, err)

	index := getHTMLBody(t, mux, "/console/settings?s=families")
	require.Contains(t, index, `<div class="fam-key" role="list"`)
	require.Contains(t, index, `<li class="fam-card lv-confidential" id="family-`+ffFamily+`" data-family="`+ffFamily+`">`)
	require.Contains(t, index, `<a class="fam-chip is-walled lv-sealed" href="/console/projects/`+ffBeta+`"`)
	require.Contains(t, index, `nothing leaves`)
	require.Contains(t, index, `<li class="fam-card lv-open" id="family-example-open" data-open-family="example-open">`)
	require.Contains(t, index, `<dialog class="family-dialog fam-dialog" id="family-editor-0"`)
	require.Contains(t, index, `<strong>2</strong>families`)
	require.NotContains(t, index, `<section class="fam-empty"`)

	// The new family's dialog offers every level while fences are on; a
	// project that is fenced itself says so, and joins only a fenced family.
	require.NoError(t, store.SetProjectIsolation(ctx, db, ffOutTo, core.IsolationSealed))
	_, err = store.RemoveFamilyMembers(ctx, db, "example-open", []string{ffOutTo})
	require.NoError(t, err)
	index = getHTMLBody(t, mux, "/console/settings?s=families")
	for _, level := range []string{"open", "confidential", "sealed"} {
		require.Contains(t, index, `<input type="radio" name="level" value="`+level+`"`)
	}
	require.Contains(t, index, `class="family-project-option is-fenced lv-sealed" data-family-option data-family-fenced>`)

	// Switched off, a new family is open alone, and a project that is fenced
	// itself has no family to join.
	offDB, off := newConsoleFeatures(t, config.Features{})
	ffProjects(t, offDB)
	require.NoError(t, store.SetProjectIsolation(ctx, offDB, ffOutTo, core.IsolationSealed))
	page := getHTMLBody(t, off, "/console/settings?s=families")
	require.NotContains(t, page, `<input type="radio" name="level"`)
	require.NotContains(t, page, `value="`+ffOutTo+`"`)
	require.Contains(t, page, `value="`+ffAlpha+`"`)
}
