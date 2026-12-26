package console

import (
	"embed"
	"io/fs"
	"slices"
	"strings"
)

// The stylesheets: one core file and one per screen.
//
// static/console.css is the core, which every page links: the tokens, the
// base, the shell, the shared parts (the kit) and everything the reading
// panel can show on any page. A screen's own rules are a file of its own,
// static/screen-<name>.css, which only that screen's template links, in a
// "styles" block the layout draws in the head after the core:
//
//	{{define "styles"}}<link rel="stylesheet" href="{{static "screen-now.css"}}">{{end}}
//
// So a page loads the core and its own screen, not every screen's rules. The
// answer to one of the console's own fetches carries the same block, and
// navigation.js adds a stylesheet the open document lacks before it draws
// the view: a load in place that lands on another screen is styled too.
//
// The rules stand in cascade layers, which the core declares first:
// tokens, legacy, kit, screen. A later layer wins whatever the selectors
// weigh. A rule moved out of the core as it stood keeps its layer (legacy);
// a new rule for one screen goes in that screen's file inside @layer screen;
// a part two screens draw goes in the core's kit layer. No rule stands
// outside a layer: it would beat all four.
//
// Every file under static/ named screen-*.css is embedded and versioned like
// the files static.go names one by one, and each has a route of its own in
// Register (TestStatic_EveryRouteServesItsVersionedFile holds the two
// together). The tests read all of them as one text (consoleStyles).

//go:embed static/console.css
var coreCSS []byte

//go:embed static/screen-*.css
var screenStyleFS embed.FS

// coreStylesheet is the name of the stylesheet every page links.
const coreStylesheet = "console.css"

// screenStyles is the embedded screen stylesheets, by the name a page links.
func screenStyles() staticSet {
	entries, err := fs.ReadDir(screenStyleFS, "static")
	if err != nil {
		panic("console: screen stylesheets: " + err.Error())
	}
	set := staticSet{}
	for _, e := range entries {
		body, err := fs.ReadFile(screenStyleFS, "static/"+e.Name())
		if err != nil {
			panic("console: screen stylesheets: " + err.Error())
		}
		set[e.Name()] = newStaticFile(cssType, body)
	}
	return set
}

// withScreenStyles adds the screen stylesheets to the files static.go lists.
func withScreenStyles(set staticSet) staticSet {
	for name, f := range screenStyles() {
		if _, taken := set[name]; taken {
			panic("console: two static files named " + name)
		}
		set[name] = f
	}
	return set
}

// stylesheetNames lists every stylesheet of set in the order a page that
// linked them all would load them: the core first, then the others by name.
func stylesheetNames(set staticSet) []string {
	var names []string
	for name, f := range set {
		if f.contentType == cssType && name != coreStylesheet {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if _, ok := set[coreStylesheet]; ok {
		names = append([]string{coreStylesheet}, names...)
	}
	return names
}

// consoleStyles is every stylesheet the console serves as one text, in load
// order (stylesheetNames), each file ending in a newline. The guards that
// read "the stylesheet" read this, so a rule in a screen's file is held to
// what a rule in the core is held to.
func consoleStyles() []byte {
	var b strings.Builder
	for _, name := range stylesheetNames(staticFiles) {
		b.Write(staticFiles[name].body)
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}
