package console

import (
	"bytes"
	"slices"
	"strings"
	"sync"

	"github.com/arctop/seamless/internal/features"
)

// The instant shell (plan:console-next, step S12): a link from one opted-in
// screen to another keeps the document and swaps the view (static/navigation.js,
// swapTo). This file is the opt-in. Every address stays a whole server-rendered
// page for a direct visit, a reload, a new tab, a modified click and a browser
// without script: nothing here changes what a page is, only what its links may
// do.
//
// A screen is in when both hold:
//
//   - its page (the template name render is called with) is in swapPages: the
//     layout then names the page in its head (meta seamless-page), which is
//     how an answer says it may be swapped in, and how a view says a swap may
//     start from it;
//   - the addresses that draw it are in swapPaths: a link is swapped only to a
//     listed address. "/a/*" is one more part below /a/.
//
// A page may be listed only when every script it links has a life
// (SeamConsole.page: an init and a teardown the loader calls), which a test
// holds (swap_test.go). An answer that turns out not to be one of these pages
// (an error page, the sign-in, a locked project's page) names no page, and
// the link becomes a plain navigation.
//
// A swap's fetch says so (swapHeader): its patch then carries the page's
// script links, which a live refresh and an in-place load of the view shown
// have no use for.
var swapPages = map[string]bool{
	"inbox":         true, // Home, its queue and one item of it
	"now":           true,
	"sessions":      true,
	"session":       true,
	"plans":         true, // the list and a plan's page
	"tasks":         true, // the list and a task's page
	"projects":      true,
	"projectdetail": true,
	"diary":         true,
	"gardener":      true, // Review
	"library":       true, // the list, a memory's page and a note's
}

// swapPath is an address a link may be swapped to, and the optional feature
// its screen belongs to ("" = core): while the feature is off no page names
// the address.
type swapPath struct {
	Path    string
	Feature features.Key
}

// swapPaths are the addresses of the pages above, in the order the owner
// opens screens (decision D4).
var swapPaths = []swapPath{
	{Path: homePath}, {Path: homeItemsPath}, {Path: homeItemsPath + "/*"},
	{Path: "/console/now"},
	{Path: "/console/plans"}, {Path: "/console/plans/*"},
	{Path: "/console/tasks"}, {Path: "/console/tasks/*"},
	{Path: "/console/projects"}, {Path: "/console/projects/*"},
	{Path: "/console/diary", Feature: features.Diary},
	{Path: libraryPath}, {Path: memoriesListPath + "/*"}, {Path: notesListPath + "/*"},
	{Path: "/console/sessions"}, {Path: "/console/sessions/*"},
	{Path: "/console/gardener"}, {Path: "/console/gardener/*"},
}

// swapHeader marks the fetch of a view to swap in.
const swapHeader = "X-Seam-Swap"

// swapScriptFeature is the optional feature a script with a life belongs
// to, where it has one.
var swapScriptFeature = map[string]features.Key{"diary.js": features.Diary}

// swapMark is what a script with a life calls to register it.
const swapMark = "SeamConsole.page("

// swapScripts are the script files of this build that have a life, by name,
// sorted: read off the files once, so the list cannot drift from them.
var swapScripts = sync.OnceValue(func() []string {
	var names []string
	for name, f := range staticFiles {
		if strings.HasSuffix(name, ".js") && name != "navigation.js" && bytes.Contains(f.body, []byte(swapMark)) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
})

// Swap is the page's name when its view may be swapped in and out, for the
// layout to write in the head; "" for every other page.
func (pd pageData) Swap() string {
	if swapPages[pd.Page] {
		return pd.Page
	}
	return ""
}

// SwapPaths and SwapScripts are the two lists the layout writes in the head,
// space-separated, for navigation.js: the addresses this request's feature
// state offers, and the files with a life.
func (pd pageData) SwapPaths() string {
	var paths []string
	for _, p := range swapPaths {
		if p.Feature == "" || features.Enabled(pd.Features, p.Feature) {
			paths = append(paths, p.Path)
		}
	}
	return strings.Join(paths, " ")
}

// SwapScripts leaves out an optional feature's script while the feature is
// off: no page then says the feature exists.
func (pd pageData) SwapScripts() string {
	var names []string
	for _, name := range swapScripts() {
		if f := swapScriptFeature[name]; f == "" || features.Enabled(pd.Features, f) {
			names = append(names, name)
		}
	}
	return strings.Join(names, " ")
}
