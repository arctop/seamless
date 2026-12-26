package console

import (
	"embed"
	"io/fs"
)

// The page scripts: what used to be a template's inline <script> block.
//
// The console's policy (security.go) lets a page run only script files of
// its own origin, so no template carries code. A block that was the same on
// every answer became a file here, static/page-<name>.js, moved as it stood;
// a page that needs it links it through the static template func, at the
// place where the block was, so it runs at the same moment. A value the code
// needs from the page travels as markup: a data- attribute, or a
// <script type="application/json"> block, which a browser never runs.
//
// A file, not a nonce, because a document's HTML is used again after it was
// served: the in-place loads and the live refresh morph a later answer into
// the first one, and the back-forward cache and a prefetched copy show an
// old one. A file's link is the same in all of them.
//
// Every file under static/ whose name starts with page- is embedded and
// versioned like the files static.go names one by one. Like them, each has
// a route of its own in Register (TestStatic_EveryRouteServesItsVersionedFile
// holds the two together).

//go:embed static/page-*.js
var pageScriptFS embed.FS

// pageScripts is the embedded page scripts, by the name a page links.
func pageScripts() staticSet {
	entries, err := fs.ReadDir(pageScriptFS, "static")
	if err != nil {
		panic("console: page scripts: " + err.Error())
	}
	set := staticSet{}
	for _, e := range entries {
		body, err := fs.ReadFile(pageScriptFS, "static/"+e.Name())
		if err != nil {
			panic("console: page scripts: " + err.Error())
		}
		set[e.Name()] = newStaticFile(jsType, body)
	}
	return set
}

// withPageScripts adds the page scripts to the files static.go lists.
func withPageScripts(set staticSet) staticSet {
	for name, f := range pageScripts() {
		if _, taken := set[name]; taken {
			panic("console: two static files named " + name)
		}
		set[name] = f
	}
	return set
}
