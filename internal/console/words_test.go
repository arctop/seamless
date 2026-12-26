package console

import (
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// wordsRule is one retired word, compiled.
type wordsRule struct {
	say, word string
	re, not   *regexp.Regexp
	docs      bool
}

func wordsRules(t *testing.T) []wordsRule {
	t.Helper()
	var out []wordsRule
	for _, c := range canon {
		for _, r := range c.Retired {
			re, err := r.re()
			require.NoError(t, err, "%s: %s", c.Say, r.Word)
			not, err := r.unless()
			require.NoError(t, err, "%s: %s", c.Say, r.Word)
			out = append(out, wordsRule{say: c.Say, word: r.Word, re: re, not: not, docs: r.Docs})
		}
	}
	return out
}

// wordsBlank replaces s with spaces, keeping its line breaks, so a hit still
// names its line.
func wordsBlank(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return ' '
	}, s)
}

var (
	wordsTplComment  = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
	wordsHTMLComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	wordsScript      = regexp.MustCompile(`(?s)<(script|style)\b.*?</(script|style)>`)
	wordsAction      = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	wordsLiteral     = regexp.MustCompile("\"(?:\\\\.|[^\"\\\\])*\"|`[^`]*`")
	wordsTag         = regexp.MustCompile(`(?s)</?[a-zA-Z][^<>]*>`)
	wordsAttr        = regexp.MustCompile(`(?s)([a-zA-Z][a-zA-Z0-9:-]*)\s*=\s*"([^"]*)"`)
	wordsProse       = regexp.MustCompile(`\s|^\p{Lu}`)
	wordsKey         = regexp.MustCompile(`^[a-z0-9_./:#?&=%+,@*<>\[\]{}()|^$\\-]*$`)
	wordsRoute       = regexp.MustCompile(`^(GET|POST|PUT|DELETE) /`)
	wordsParam       = regexp.MustCompile(`^invalid [a-z_]+ %q`)
)

// wordsTextAttrs are the attributes whose value a person reads or hears.
var wordsTextAttrs = map[string]bool{
	"title": true, "aria-label": true, "aria-description": true, "placeholder": true, "alt": true, "label": true,
	"data-confirm": true, "data-confirm-label": true, "data-autosave-note": true, "data-request-example": true,
	"data-ix-title": true, "data-tip": true,
}

// wordsShown is a template with everything a page never shows blanked:
// comments, scripts, the actions (a string an action passes on as prose
// stays: it has a space or opens with a capital), and inside a tag everything
// but the text attributes. Line structure is kept.
func wordsShown(src string) string {
	for _, re := range []*regexp.Regexp{wordsTplComment, wordsHTMLComment, wordsScript} {
		src = re.ReplaceAllStringFunc(src, wordsBlank)
	}
	src = wordsAction.ReplaceAllStringFunc(src, func(act string) string {
		out := []byte(wordsBlank(act))
		for _, loc := range wordsLiteral.FindAllStringIndex(act, -1) {
			lit := act[loc[0]+1 : loc[1]-1]
			if wordsProse.MatchString(lit) {
				copy(out[loc[0]+1:], lit)
			}
		}
		return string(out)
	})
	return wordsTag.ReplaceAllStringFunc(src, func(tag string) string {
		out := []byte(wordsBlank(tag))
		for _, m := range wordsAttr.FindAllStringSubmatchIndex(tag, -1) {
			if wordsTextAttrs[strings.ToLower(tag[m[2]:m[3]])] {
				copy(out[m[4]:], tag[m[4]:m[5]])
			}
		}
		return string(out)
	})
}

// wordsHits are the retired words in text, one line a hit: "<name>:<line>:
// ...". at is the line text's first line is in its file (1 for a whole file).
func wordsHits(rules []wordsRule, name string, at int, text string, docsOnly bool) []string {
	var hits []string
	for i, line := range strings.Split(text, "\n") {
		for _, r := range rules {
			if docsOnly && !r.docs {
				continue
			}
			probe := line
			if r.not != nil {
				probe = r.not.ReplaceAllStringFunc(probe, wordsBlank)
			}
			if m := r.re.FindString(probe); m != "" {
				hits = append(hits, name+":"+strconv.Itoa(at+i)+": \""+strings.TrimSpace(m)+"\" is retired ("+r.word+
					"): say \""+r.say+"\". "+clip(strings.Join(strings.Fields(line), " "), 160))
			}
		}
	}
	return hits
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// wordsTemplates are the hits in every template's shown text.
func wordsTemplates(t *testing.T, rules []wordsRule) []string {
	t.Helper()
	var hits []string
	require.NoError(t, fs.WalkDir(templateFS, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := templateFS.ReadFile(path)
		require.NoError(t, err)
		hits = append(hits, wordsHits(rules, path, 1, wordsShown(string(b)), false)...)
		return nil
	}))
	return hits
}

// wordsGoStrings are the hits in the string literals of Go source: every
// literal but a struct tag, a compiled pattern, a log line's arguments and a
// key (one lower-case token: a JSON name, a route, a class, a query value).
func wordsGoStrings(t *testing.T, rules []wordsRule, path string, src any) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, 0)
	require.NoError(t, err)
	var hits []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if x.Tag != nil {
				return false // a struct tag names a key, never a label
			}
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "plural" {
				// plural's nouns are labels, one lower-case word or not.
				for _, a := range x.Args {
					if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if v, err := strconv.Unquote(lit.Value); err == nil {
							pos := fset.Position(lit.Pos())
							hits = append(hits, wordsHits(rules, pos.Filename, pos.Line, v, false)...)
						}
					}
				}
				return false
			}
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				if sel.Sel.Name == "MustCompile" {
					return false
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "slog" {
					return false
				}
				if in, ok := sel.X.(*ast.SelectorExpr); ok && in.Sel.Name == "logger" {
					return false
				}
			}
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return true
			}
			v, err := strconv.Unquote(x.Value)
			if err != nil || wordsKey.MatchString(v) || wordsRoute.MatchString(v) {
				return true
			}
			// A refusal names the query parameter it refuses, by its key.
			v = wordsParam.ReplaceAllStringFunc(v, wordsBlank)
			if strings.Contains(v, "<") && strings.Contains(v, ">") {
				v = wordsShown(v) // markup written in Go: its classes are no labels
			}
			pos := fset.Position(x.Pos())
			hits = append(hits, wordsHits(rules, pos.Filename, pos.Line, v, false)...)
		}
		return true
	})
	return hits
}

var (
	wordsFence      = regexp.MustCompile("(?ms)^```.*?^```[ \t]*$")
	wordsCodeSpan   = regexp.MustCompile("`[^`\n]*`")
	wordsLinkTarget = regexp.MustCompile(`\]\([^)\n]*\)`)
	wordsAnchor     = regexp.MustCompile(`\{#[^}\n]*\}`)
)

// wordsDocShown is a docs page with what is not prose blanked: fenced code,
// code spans (a key, a command and a tool's own output keep their words),
// link targets, heading anchors and comments.
func wordsDocShown(src string) string {
	for _, re := range []*regexp.Regexp{wordsFence, wordsHTMLComment, wordsCodeSpan, wordsLinkTarget, wordsAnchor} {
		src = re.ReplaceAllStringFunc(src, wordsBlank)
	}
	return src
}

// No template shows a retired word: the canon (words.go) has one name for
// each idea, and a label says that name.
func TestWords_NoRetiredWordInATemplate(t *testing.T) {
	hits := wordsTemplates(t, wordsRules(t))
	require.Empty(t, hits, "a template shows a retired word (words.go is the canon):\n%s", strings.Join(hits, "\n"))
}

// No Go string of the console says one either: the strings a handler hands a
// template are labels too.
func TestWords_NoRetiredWordInAGoString(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	rules := wordsRules(t)
	var hits []string
	for _, path := range files {
		// The canon itself names the retired words.
		if strings.HasSuffix(path, "_test.go") || path == "words.go" {
			continue
		}
		hits = append(hits, wordsGoStrings(t, rules, path, nil)...)
	}
	require.Empty(t, hits, "a Go string of the console says a retired word (words.go is the canon):\n%s", strings.Join(hits, "\n"))
}

// The documentation says the console's words as the console does. Only the
// names the canon marks for the docs are refused there: the rest are also
// plain English, or a mechanism's own word.
func TestWords_NoRetiredWordInTheDocs(t *testing.T) {
	root := filepath.Join("..", "..", "docs-src")
	rules := wordsRules(t)
	var hits []string
	pages := 0
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".md" {
			return err
		}
		if d.Name() == "changelog.md" {
			return nil // a release's notes say what that release said
		}
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		pages++
		rel, err := filepath.Rel(filepath.Join("..", ".."), path)
		require.NoError(t, err)
		hits = append(hits, wordsHits(rules, filepath.ToSlash(rel), 1, wordsDocShown(string(b)), true)...)
		return nil
	}))
	require.Greater(t, pages, 20, "docs-src was not read")
	require.Empty(t, hits, "docs-src says a retired word (internal/console/words.go is the canon):\n%s", strings.Join(hits, "\n"))
}

// The guard catches a retired word put back, in each of the three places it
// reads, and leaves alone what only looks like one: a class, a key, a field
// of the model, a comment, and the same letters with another meaning.
func TestWords_TheGuardCatchesARetiredWordPutBack(t *testing.T) {
	rules := wordsRules(t)
	tpl := func(s string) []string { return wordsHits(rules, "x.html", 1, wordsShown(s), false) }
	for _, s := range []string{
		`<span>Never surfaced</span>`,
		`<a title="Show the memories that never surfaced">x</a>`,
		`{{about "How often each memory was injected into a session."}}`,
		`<p>held by {{.Agent}}</p>`,
		`<p>claim went stale</p>`,
		`<h2>{{.N}} open gates</h2>`,
		`<dt>Utility</dt>`,
		`<a href="/console/held">Open Held</a>`,
		`<span>retained knowledge</span>`,
	} {
		require.NotEmpty(t, tpl(s), "the guard missed: %s", s)
	}
	for _, s := range []string{
		`<span class="lib-surfaced-all" data-utility="1" id="held-by">{{.Surfaced}} {{.LastInjected}}</span>`,
		`{{if eq .Sort "utility"}}{{template "memory-surfaced-chip" .}}{{end}}`,
		`{{/* surfaced, held by, open gates */}}<!-- went stale -->`,
		`<script>var injected = "held by";</script>`,
		`<p>fails a screen (a secret, an injection marker, hidden characters)</p>`,
		`<p>Held writes wait for you. A write held by screening stays out.</p>`,
		`<p>claimed by {{.Agent}}, claim lapsed, waits on you, reached 3 times</p>`,
	} {
		require.Empty(t, tpl(s), "the guard refused what a page never shows, or a canon word: %s", s)
	}

	src := "package x\ntype r struct {\n\tSurfaced int `json:\"surfaced\"`\n}\n" +
		"var a = \"utility\"\nvar b = \"Never surfaced by a briefing\"\nvar c = \"a claim went stale\"\n"
	hits := wordsGoStrings(t, rules, "x.go", src)
	require.Len(t, hits, 2, "the tag and the key are no labels; the two sentences are: %v", hits)
	require.Contains(t, hits[0], "x.go:6:")
	require.Contains(t, hits[1], "x.go:7:")

	doc := "A memory surfaced twice.\n\n```\nsurfaced 3 times\n```\n\nRun `seam memory --surfaced x`. Open [the list](/x/#surfaced) on the Held screen.\n"
	dh := wordsHits(rules, "x.md", 1, wordsDocShown(doc), true)
	require.Len(t, dh, 2, "prose is read, code and link targets are not: %v", dh)
	require.Contains(t, dh[0], "x.md:1:")
	require.Contains(t, dh[1], "x.md:7:")
	require.Empty(t, wordsHits(rules, "x.md", 1, "The hook injects the briefing; its utility_mode key ranks by utility. "+
		"A lock is held by one session, and a gate is open until it is cleared.", true),
		"a mechanism's own word, and plain English, stay in the docs")
}

// Every entry of the canon can be drawn and listed: a word, a sentence that
// ends, patterns that compile, and no retired name that its own canon word
// or sentence would trip.
func TestWords_TheCanonIsWellFormed(t *testing.T) {
	rules := wordsRules(t)
	seen := map[string]bool{}
	for _, c := range canon {
		require.NotEmpty(t, c.Say)
		require.False(t, seen[strings.ToLower(c.Say)], "%q is in the canon twice", c.Say)
		seen[strings.ToLower(c.Say)] = true
		require.True(t, strings.HasSuffix(c.Means, "."), "%q: the sentence ends with a period", c.Say)
		require.False(t, consoleDash.MatchString(c.Means), "%q: no dash", c.Say)
		for _, s := range append([]string{c.Say, c.Means}, c.Examples...) {
			require.Empty(t, wordsHits(rules, "canon", 1, s, false), "the canon's own text says a retired word: %q", s)
		}
		out, err := term(c.Say)
		require.NoError(t, err)
		require.Contains(t, string(out), ">"+template.HTMLEscapeString(c.Say)+"</button>")
		require.Contains(t, string(out), template.HTMLEscapeString(c.Means))
	}
	_, err := term("surfaced")
	require.Error(t, err, "a word outside the canon fails the render")
	require.Len(t, Words(), len(canon))
}

// A canon word in a label is the kit's hint with the word as its button: the
// same markup shell.js opens on a click or a tap and CSS on hover and focus,
// so the sentence is one press away and no script is added. Two of the same
// word on a page get ids of their own, as two equal hints do.
func TestWords_TermDrawsTheKitsHint(t *testing.T) {
	out, err := term("reached")
	require.NoError(t, err)
	means, ok := canonMeans("reached")
	require.True(t, ok)
	id := hintID("reached", means)
	require.Equal(t, `<span class="hint term"><button type="button" class="hint-btn" aria-describedby="`+id+`">reached</button>`+
		`<span class="hint-pop" id="`+id+`" role="tooltip">`+template.HTMLEscapeString(means)+`</span></span>`, string(out))

	shown, err := term("reach", "Memory reach")
	require.NoError(t, err)
	require.Contains(t, string(shown), `>Memory reach</button>`)
	reachMeans, _ := canonMeans("reach")
	require.Contains(t, string(shown), template.HTMLEscapeString(reachMeans), "other words, the same sentence")

	twice := string(uniqueHintIDs([]byte(string(out) + string(out))))
	require.Equal(t, 2, strings.Count(twice, `"`+id+`"`), "the first keeps its id")
	require.Equal(t, 2, strings.Count(twice, `"`+id+`-2"`), "the second is numbered, button and tooltip together")

	// The stylesheet draws the word as text, and nothing new is scripted:
	// the hint's own rules and shell.js's hint code carry it.
	css := string(consoleCSS)
	require.Contains(t, css, ".term .hint-btn {")
	require.NotContains(t, string(shellJS), ".term", "the canon's hint adds no script")

	// Where the console explains a canon word today, it is this hint.
	db, mgr, mux := newConsoleWithFiles(t)
	m := writeMemory(t, mgr, core.KindGotcha, "pay", "pay-term", "a trap")
	now := time.Now().UTC()
	libSession(t, db, "WORDS1", "cc/words001", "pay", now)
	libInject(t, db, "WORDS1", "pay", now.Add(-time.Minute), m.ID)
	keptMeans, _ := canonMeans("kept")
	sessions := getHTMLBody(t, mux, "/console/sessions")
	require.Contains(t, sessions, `<span class="mv2-sort-label"><span class="hint term"><button type="button" class="hint-btn" aria-describedby="`)
	require.Contains(t, sessions, `>Kept</button>`)
	require.Contains(t, sessions, template.HTMLEscapeString(keptMeans))
	page := getHTMLBody(t, mux, "/console/memories/"+m.ID)
	require.Contains(t, page, `>reached agents</button>`)
	require.Contains(t, page, template.HTMLEscapeString(means))
	peek := getPeek(t, mux, "/console/memories/"+m.ID+"?peek=1").Body.String()
	require.Contains(t, peek, `<dt><span class="hint term">`)
	require.Contains(t, peek, `>Reached</button>`)
	projects := getHTMLBody(t, mux, "/console/projects")
	require.Contains(t, projects, `>Reach</button>`)
	require.Contains(t, projects, "</span> = active memories that reached an agent")
}
