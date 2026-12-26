package console

import (
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	docssrc "github.com/arctop/seamless/docs-src"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/markdown"
)

// The guide, inside the console (plan:console-next, S11).
//
// The pages of docs-src/ that Help shows are files of the binary (package
// docssrc), so they match the running version and need no network. This file
// turns one into what a console page or the reading panel can draw:
//
//   - the documentation site's own markup comes out as plain markdown first
//     (helpFlatten): front matter, `::: when` containers, figures,
//     disclosures and the generated parts;
//   - the page is cut at its headings (helpParts), each part under the anchor
//     the site gives it, so a link to #mishaps means the same in both places;
//   - a part's text goes through internal/markdown like any other text the
//     console draws, which sanitizes it and shows an image as a link;
//   - its links are led on (helpLinks): to a page that is embedded, inside
//     Help; to one that is not, on the documentation website, and the link
//     says so.
//
// An address is /console/help/<page>, and ?s=<anchor> is one part of it. The
// console reference is 300 KB, so a part is what a screen asks for: the panel
// draws the few KB of its section and never the page.

// helpPath is where the guide lives.
const helpPath = "/console/help"

// helpSite is the documentation website: where a page that is not embedded is
// read, and the newest text of one that is.
const (
	helpHome = "https://thereisnospoon.org/"
	helpSite = helpHome + "docs/"
)

const (
	// helpPageMax is the most markdown a page is shown whole at. A longer one
	// (the console reference, peer_auth, the network install) shows its
	// opening and its contents.
	helpPageMax = 64 << 10
	// helpPartMax is the same for a part that has parts of its own: Settings
	// is 40 KB, and shows its opening and its sections.
	helpPartMax = 16 << 10
)

// helpPage is one page of the guide.
type helpPage struct {
	// Path is its address below helpPath: "reference/console".
	Path        string
	Title       string
	Description string
	// Opening is the markdown ahead of the first heading.
	Opening string
	// Parts are its headings in order, each with the markdown up to the next.
	Parts []helpPart
	// Size is the page's markdown, in bytes.
	Size int
}

// helpPart is one heading of a page and the text under it, up to the next
// heading of any level.
type helpPart struct {
	// ID is the anchor the documentation site gives the heading.
	ID    string
	Level int
	// Head is the heading's markdown, and Name the words it reads as.
	Head string
	Name string
	Body string
}

// helpBook is every page, by path, and the order a list shows them in.
type helpBook struct {
	Pages map[string]*helpPage
	Order []string
}

// help is the guide, read once. The pages are embedded and a test renders
// each one, so an error here is a build that never passed its tests.
var help = sync.OnceValues(func() (*helpBook, error) { return readHelp(docssrc.Help) })

// helpGroups are the lists of the guide's first page, in order: the pages a
// newcomer reads first, then everything under a folder.
var helpGroups = []struct{ Title, Under string }{
	{"Start here", ""},
	{"The console, and its words", "reference"},
	{"How it works", "concepts"},
	{"Guides", "guides"},
}

func readHelp(files fs.FS) (*helpBook, error) {
	book := &helpBook{Pages: map[string]*helpPage{}}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".md") {
			return err
		}
		raw, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		p, err := parseHelpPage(strings.TrimSuffix(strings.TrimSuffix(name, ".md"), "/index"), string(raw))
		if err != nil {
			return fmt.Errorf("console: help page %s: %w", name, err)
		}
		book.Pages[p.Path] = p
		book.Order = append(book.Order, p.Path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The quickstart comes before the first prompts, and a folder's own page
	// before what is in it; the rest is by title.
	slices.SortStableFunc(book.Order, func(a, b string) int {
		if a == "quickstart" || b == "quickstart" {
			return strings.Compare(b, a)
		}
		if strings.HasPrefix(b, a+"/") {
			return -1
		}
		if strings.HasPrefix(a, b+"/") {
			return 1
		}
		return strings.Compare(book.Pages[a].Title, book.Pages[b].Title)
	})
	return book, nil
}

// helpGenerated writes the parts of a page the documentation build generates
// from the console's own tables, for the pages that name one.
var helpGenerated = map[string]func() string{
	"console-levels": helpLevels,
	"console-words":  helpWordsMarkdown,
}

// helpGenerateHere is where a page's generated part goes.
const helpGenerateHere = "<!-- generate here -->"

func parseHelpPage(at, raw string) (*helpPage, error) {
	head, body, ok := strings.Cut(strings.TrimPrefix(raw, "---\n"), "\n---\n")
	if !ok || !strings.HasPrefix(raw, "---\n") {
		return nil, fmt.Errorf("no front matter")
	}
	p := &helpPage{Path: at}
	for line := range strings.SplitSeq(head, "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found || strings.HasPrefix(key, " ") {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "title":
			p.Title = value
		case "description":
			p.Description = value
		case "generate":
			write, known := helpGenerated[value]
			if !known || !strings.Contains(body, helpGenerateHere) {
				return nil, fmt.Errorf("a generated part Help cannot write (%s)", value)
			}
			body = strings.Replace(body, helpGenerateHere, write(), 1)
		}
	}
	if p.Title == "" {
		return nil, fmt.Errorf("no title")
	}
	body = helpFlatten(body)
	p.Size = len(body)
	p.Opening, p.Parts = helpParts(body)
	return p, nil
}

// helpParser reads headings exactly as the documentation build does (its
// engine, its two heading options), so an anchor is the site's anchor.
var helpParser = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID(), parser.WithHeadingAttribute()),
).Parser()

// helpParts cuts a page at its headings of level 2 and below.
func helpParts(body string) (opening string, parts []helpPart) {
	src := []byte(body)
	type cut struct{ from, to int }
	var cuts []cut
	for n := helpParser.Parse(text.NewReader(src)).FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.Heading)
		if !ok || h.Level < 2 || h.Lines().Len() == 0 {
			continue
		}
		id, _ := h.AttributeString("id")
		name, _ := id.([]byte)
		line := h.Lines().At(0)
		from := strings.LastIndexByte(body[:line.Start], '\n') + 1
		to := len(body)
		if end := strings.IndexByte(body[line.Stop:], '\n'); end >= 0 {
			to = line.Stop + end + 1
		}
		words := strings.TrimSpace(string(line.Value(src)))
		parts = append(parts, helpPart{ID: string(name), Level: h.Level, Head: words, Name: markdown.PlainText(words)})
		cuts = append(cuts, cut{from, to})
	}
	opening = body
	for i, c := range cuts {
		if i == 0 {
			opening = body[:c.from]
		}
		end := len(body)
		if i+1 < len(cuts) {
			end = cuts[i+1].from
		}
		parts[i].Body = body[c.to:end]
	}
	return opening, parts
}

// The documentation site's own markup, as plain markdown. Each is what the
// site's markdown copies do with it too (cmd/docsgen/twin.go, variants.go):
// nothing is left out, and nothing is a browser's part.
var (
	helpFigure  = regexp.MustCompile(`(?s)<figure class="doc-figure".*?</figure>`)
	helpPicker  = regexp.MustCompile(`(?s)<div class="cfg".*?</div>\n?`)
	helpSummary = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
	helpDetails = regexp.MustCompile(`</?details[^>]*>\n?`)
	helpComment = regexp.MustCompile(`(?s)<!--.*?-->\n?`)
	helpBreak   = regexp.MustCompile(`<br\s*/?>`)
	helpTag     = regexp.MustCompile(`<[^>]+>`)
)

// helpFlatten rewrites what only the documentation site draws: a `::: when`
// container is its label in bold over its text, a figure its lines, a
// disclosure its summary in bold over its content.
// The setup picker and the authors' comments go.
func helpFlatten(body string) string {
	body = helpVariants(body)
	body = helpFigure.ReplaceAllStringFunc(body, func(block string) string {
		block = helpTag.ReplaceAllString(helpBreak.ReplaceAllString(block, "\n"), " ")
		var lines []string
		for line := range strings.SplitSeq(html.UnescapeString(block), "\n") {
			if words := strings.Fields(line); len(words) > 0 {
				lines = append(lines, strings.Join(words, " "))
			}
		}
		return "```text\n" + strings.Join(lines, "\n") + "\n```"
	})
	body = helpPicker.ReplaceAllString(body, "")
	body = helpDetails.ReplaceAllString(body, "")
	body = helpSummary.ReplaceAllString(body, "**$1**")
	return helpComment.ReplaceAllString(body, "")
}

// helpVariantNames are the labels of a `::: when` container's values, as the
// site's picker writes them.
var helpVariantNames = map[string]string{
	"macos": "macOS", "linux": "Linux", "windows": "Windows",
	"claude": "Claude Code", "claude-desktop": "Claude app chat", "codex": "Codex",
}

// helpVariants turns each `::: when os=windows client=codex` container into
// its label and its text. A code sample that shows one is left as it is.
func helpVariants(body string) string {
	var out []string
	fenced := false
	for line := range strings.SplitSeq(body, "\n") {
		words := strings.TrimSpace(line)
		if strings.HasPrefix(words, "```") || strings.HasPrefix(words, "~~~") {
			fenced = !fenced
		}
		if fenced || !strings.HasPrefix(words, ":::") {
			out = append(out, line)
			continue
		}
		when, opens := strings.CutPrefix(words, "::: when ")
		if !opens {
			continue // the container's end
		}
		var names []string
		for _, field := range strings.Fields(when) {
			_, values, _ := strings.Cut(field, "=")
			for value := range strings.SplitSeq(values, ",") {
				name := helpVariantNames[value]
				if name == "" {
					name = value
				}
				names = append(names, name)
			}
		}
		out = append(out, "**"+strings.Join(names, " · ")+":**", "")
	}
	return strings.Join(out, "\n")
}

// helpLevels is what each level shows, from the registries (LevelMatrix): the
// table the documentation build puts in the same place.
func helpLevels() string {
	var b strings.Builder
	rows := LevelMatrix()
	for _, group := range []string{MatrixScreens, MatrixSections, MatrixSurfaces} {
		fmt.Fprintf(&b, "### %s\n\n| |", group)
		for _, lvl := range allLevels() {
			b.WriteString(" " + lvl.Label() + " |")
		}
		b.WriteString("\n|---|" + strings.Repeat("---|", len(config.ConsoleLevels)) + "\n")
		for _, r := range rows {
			if r.Group != group {
				continue
			}
			b.WriteString("| **" + helpCell(r.Name) + "**")
			if r.Note != "" {
				b.WriteString(" - " + helpCell(r.Note))
			}
			b.WriteString(" |")
			first := slices.Index(config.ConsoleLevels, r.Min)
			for i := range config.ConsoleLevels {
				if i >= first {
					b.WriteString(" shown |")
				} else {
					b.WriteString(" - |")
				}
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// helpWordsMarkdown is the canon (words.go) as the glossary lists it, under
// the anchors the documentation build gives the words.
func helpWordsMarkdown() string {
	var b strings.Builder
	for _, w := range Words() {
		fmt.Fprintf(&b, "### %s {#%s}\n\n%s\n\n", titleWord(w.Say), helpWordID(w.Say), w.Means)
		if len(w.Examples) > 0 {
			fmt.Fprintf(&b, "On screen: \"%s\".\n\n", strings.Join(w.Examples, "\", \""))
		}
		if len(w.Retired) > 0 {
			fmt.Fprintf(&b, "Earlier names, which labels no longer say: %s.\n\n", strings.Join(w.Retired, ", "))
		}
	}
	return b.String()
}

// helpWordID is a canon word's anchor: "claim lapsed" is word-claim-lapsed.
func helpWordID(say string) string {
	return "word-" + strings.Join(strings.FieldsFunc(strings.ToLower(say), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}), "-")
}

// helpCell escapes what would end a table's cell.
func helpCell(s string) string { return strings.ReplaceAll(s, "|", `\|`) }

// at finds a part by its anchor.
func (p *helpPage) at(id string) (int, bool) {
	i := slices.IndexFunc(p.Parts, func(part helpPart) bool { return part.ID == id })
	return i, i >= 0
}

// under is the end of the parts that belong to part i: the next heading of
// its level or a higher one.
func (p *helpPage) under(i int) int {
	end := i + 1
	for end < len(p.Parts) && p.Parts[end].Level > p.Parts[i].Level {
		end++
	}
	return end
}

// helpText is a stretch of a page as a screen draws it.
type helpText struct {
	HTML template.HTML
	// Parts are the parts the text leaves out for its length, as links.
	Parts []helpRef
}

// helpRef is a link to a part, or to a page.
type helpRef struct {
	Name string `json:"name"`
	Href string `json:"href"`
	// About is a page's one line.
	About string `json:"about,omitempty"`
	// Current marks the part a page is showing.
	Current bool `json:"current,omitempty"`
}

// whole is the page's text: all of it, or, past helpPageMax, its opening and
// its contents. head is the level its top headings are drawn at.
func (b *helpBook) whole(p *helpPage, head int) helpText {
	if p.Size > helpPageMax {
		return helpText{HTML: b.draw(p, p.Opening), Parts: p.contents(0, len(p.Parts), 2)}
	}
	return helpText{HTML: b.draw(p, p.Opening) + b.parts(p, 0, len(p.Parts), head-2)}
}

// part is one part of the page with everything under it, or, past helpPartMax,
// its own text and links to the parts under it. Its heading is not in the
// text: the page that draws it says it.
func (b *helpBook) part(p *helpPage, i, head int) helpText {
	end, size := p.under(i), 0
	for _, part := range p.Parts[i:end] {
		size += len(part.Body)
	}
	own := b.draw(p, p.Parts[i].Body)
	if end > i+1 && size > helpPartMax {
		return helpText{HTML: own, Parts: p.contents(i+1, end, p.Parts[i+1].Level)}
	}
	return helpText{HTML: own + b.parts(p, i+1, end, head-p.Parts[i].Level)}
}

// parts draws the parts from..to with their headings, each shifted by shift
// levels so the page they stand in skips none.
func (b *helpBook) parts(p *helpPage, from, to, shift int) template.HTML {
	var out strings.Builder
	for _, part := range p.Parts[from:to] {
		level := min(max(part.Level+shift, 2), 6)
		out.WriteString(string(b.draw(p, strings.Repeat("#", level)+" "+part.Head+"\n")))
		out.WriteString(string(b.draw(p, part.Body)))
	}
	return template.HTML(out.String()) //nolint:gosec // every piece left the sanitizer (draw)
}

// contents lists the parts from..to of one level.
func (p *helpPage) contents(from, to, level int) []helpRef {
	var out []helpRef
	for _, part := range p.Parts[from:to] {
		if part.Level == level {
			out = append(out, helpRef{Name: part.Name, Href: p.href(part.ID)})
		}
	}
	return out
}

// href is the page's address, or one of its parts'.
func (p *helpPage) href(id string) string {
	if id == "" {
		return helpPath + "/" + p.Path
	}
	return helpPath + "/" + p.Path + "?s=" + id
}

// site is the page on the documentation website.
func (p *helpPage) site(id string) string {
	u := helpSite + p.Path + "/"
	if id != "" {
		u += "#" + id
	}
	return u
}

// draw renders a stretch of page p and leads its links on.
func (b *helpBook) draw(p *helpPage, body string) template.HTML {
	return template.HTML(b.links(p, string(markdown.Render(body, nil)))) //nolint:gosec // sanitized by Render; links writes only addresses it built
}

// helpAnchor is a link as internal/markdown writes it. The sanitizer escapes
// a quote in any text, so a quoted href is an attribute and nothing else.
var helpAnchor = regexp.MustCompile(`(?s)<a href="([^"]*)"([^>]*)>(.*?)</a>`)

// links leads every link of a rendered text on. A link inside the guide opens
// inside Help; one to a page that is not embedded opens the website, and so
// does one to another site, in a tab of its own.
func (b *helpBook) links(p *helpPage, text string) string {
	return helpAnchor.ReplaceAllStringFunc(text, func(m string) string {
		part := helpAnchor.FindStringSubmatch(m)
		href, away := b.lead(p, html.UnescapeString(part[1]))
		if !away {
			return `<a href="` + html.EscapeString(href) + `">` + part[3] + `</a>`
		}
		mark := ""
		if strings.HasPrefix(href, helpHome) {
			mark = ` <span class="help-away">(website)</span>`
		}
		return `<a href="` + html.EscapeString(href) + `" target="_blank" rel="noopener">` + part[3] + mark + `</a>`
	})
}

// lead is where a link of page p goes: an address inside Help, or, with away,
// another site. The guide's own links are root-absolute (/concepts/memory/#x)
// or an anchor of their page (#x).
func (b *helpBook) lead(p *helpPage, href string) (to string, away bool) {
	where, id, _ := strings.Cut(href, "#")
	switch {
	case where == "":
	case strings.HasPrefix(where, "/scenarios/"):
		// The scenarios stand beside the documentation, not in it.
		return helpHome + strings.TrimPrefix(href, "/"), true
	case strings.HasPrefix(where, "/"):
		target, ok := b.Pages[strings.Trim(where, "/")]
		if !ok {
			return helpSite + strings.TrimPrefix(href, "/"), true
		}
		p = target
	default:
		return href, true
	}
	if _, ok := p.at(id); !ok {
		id = ""
	}
	return p.href(id), false
}
