package console

import (
	"context"
	_ "embed" // help.js and help.css
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/markdown"
)

// Help (plan:console-next, S11): the ? dialog with its three tabs, the guide's
// pages, and the palette's answers for what is not in the sidebar. Everything
// here is read-only and comes from the binary and the registries: a screen's
// purpose, section and words are fields of its registry entry (screens.go), the
// guide is the embedded pages (help_pages.go), and the words are the
// glossary's own. Nothing is fetched from another host.
//
//   - GET /console/help is the guide's contents; /console/help/<page> a page of
//     it, ?s=<anchor> one section. With ?peek=1 either is the fragment the
//     reading panel draws (static/panel.js), which is how Read more opens.
//   - GET /console/help/sheet?at=<path> is the dialog for the page at that
//     path. static/help.js fetches it each time Help opens; a page carries the
//     opener and the two addresses, and nothing of Help's.
//   - GET /console/help/find is the palette's part, in JSON.

//go:embed static/help.js
var helpJS []byte

//go:embed static/help.css
var helpCSS []byte

// docHref is the address in Help of a registry entry's Doc
// ("reference/console#mishaps").
func docHref(doc string) string {
	page, id, _ := strings.Cut(doc, "#")
	return (&helpPage{Path: page}).href(id)
}

// brief is a purpose's first sentence, without its full stop: the line that
// stands beside the screen's name in the palette and on the Experience cards.
func brief(purpose string) string {
	first, _, _ := strings.Cut(purpose, ". ")
	return strings.TrimSuffix(first, ".")
}

// pageAbout renders a screen's purpose as an (i) disclosure beside its h1, with
// Read more to the guide's section on it, which the reading panel opens. Both
// come from the screen's registry entry. text says something else for a page
// inside the screen that is not the screen (the gardener's decision history).
//
// The compact title bar keeps the purpose off the screen until asked for, but
// a title attribute was the only way to ask -- invisible to touch, and to
// anyone who never hovers a heading. A <details> needs no script, survives the
// live morph open (navigation.js keeps a DETAILS element's open state), and is
// announced as a button by assistive tech.
func pageAbout(id string, text ...string) (template.HTML, error) {
	i := slices.IndexFunc(knownScreens(), func(sc screen) bool { return sc.ID == id })
	var sc screen
	if i >= 0 {
		sc = knownScreens()[i]
	} else if sec, ok := settingsSectionByID(id); ok && sec.Path != "" {
		sc = screen{ID: id, Label: sec.Label, Purpose: sec.Purpose, Doc: sec.Doc}
	} else {
		return "", fmt.Errorf("console: about: no screen %q", id)
	}
	words := sc.Purpose
	if len(text) > 0 {
		words = text[0]
	}
	if words == "" || sc.Doc == "" {
		return "", fmt.Errorf("console: about: screen %q has no purpose or no section of the guide", id)
	}
	return template.HTML(`<details class="page-about"><summary aria-label="About this page" title="About this page">` + //nolint:gosec // every part is escaped here
		string(icon("info")) + `</summary><p class="page-about-pop" role="note">` + template.HTMLEscapeString(words) +
		` <a href="` + template.HTMLEscapeString(docHref(sc.Doc)) + `" aria-label="Read more about ` + template.HTMLEscapeString(sc.Label) +
		`">Read more</a></p></details>`), nil
}

// helpView is a page of the guide, or one section of it, as a console page or
// the reading panel draws it.
type helpView struct {
	// Page is the guide's page ("reference/console"), "" on the contents.
	Page  string `json:"page"`
	Title string `json:"title"`
	About string `json:"about,omitempty"`
	// Section is the anchor asked for, and Name its heading.
	Section string `json:"section,omitempty"`
	Name    string `json:"name,omitempty"`
	// Up leads from the page to the section above this one.
	Up []helpRef `json:"up,omitempty"`
	// Text is the page's or the section's own, sanitized.
	Text template.HTML `json:"html,omitempty"`
	// Parts are the sections the text leaves out for its length.
	Parts []helpRef `json:"parts,omitempty"`
	// Contents is every top section of the page; the panel does not draw it.
	Contents []helpRef `json:"contents,omitempty"`
	// Site is the same text on the documentation website, its newest version.
	Site string `json:"site"`
	// Groups are the guide's pages, on the contents.
	Groups []helpGroup `json:"groups,omitempty"`
}

// helpGroup is one list of pages.
type helpGroup struct {
	Title string    `json:"title"`
	Pages []helpRef `json:"pages"`
}

// groups lists every page under its group.
func (b *helpBook) groups() []helpGroup {
	out := make([]helpGroup, len(helpGroups))
	for i, g := range helpGroups {
		out[i].Title = g.Title
	}
	for _, at := range b.Order {
		folder, _, _ := strings.Cut(at, "/")
		i := slices.IndexFunc(helpGroups, func(g struct{ Title, Under string }) bool { return g.Under == folder })
		p := b.Pages[at]
		i = max(i, 0) // a page of no folder is one to start with
		out[i].Pages = append(out[i].Pages, helpRef{Name: p.Title, Href: p.href(""), About: p.Description})
	}
	return out
}

// view is page p, or its section id. head is the level its headings start at.
func (b *helpBook) view(p *helpPage, id string) (helpView, bool) {
	v := helpView{Page: p.Path, Title: p.Title, About: p.Description, Site: p.site(id), Contents: p.contents(0, len(p.Parts), 2)}
	if id == "" {
		text := b.whole(p, 2)
		v.Text, v.Parts = text.HTML, text.Parts
		if len(v.Parts) > 0 {
			v.Contents = nil // the text's own list is the page's contents
		}
		return v, true
	}
	i, ok := p.at(id)
	if !ok {
		return v, false
	}
	v.Section, v.Name = id, p.Parts[i].Name
	v.Up = []helpRef{{Name: p.Title, Href: p.href("")}}
	top := i
	for level, j := p.Parts[i].Level, i; j >= 0; j-- {
		if part := p.Parts[j]; part.Level < level {
			v.Up = slices.Insert(v.Up, 1, helpRef{Name: part.Name, Href: p.href(part.ID)})
			level, top = part.Level, j
		}
	}
	for n := range v.Contents {
		v.Contents[n].Current = v.Contents[n].Href == p.href(p.Parts[top].ID)
	}
	text := b.part(p, i, 3)
	v.Text, v.Parts = text.HTML, text.Parts
	return v, true
}

// helpPageRoute serves the guide: its contents, a page, or a section.
func (s *Service) helpPageRoute(w http.ResponseWriter, r *http.Request) {
	book, err := help()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := helpView{Title: "Help", Site: helpSite}
	at, sections := strings.Trim(r.PathValue("page"), "/"), r.URL.Query()["s"]
	if at == "" {
		v.Groups = book.groups()
	} else {
		p, ok := book.Pages[at]
		if !ok {
			s.notFound(w, r, fmt.Sprintf("Help has no page %q. Its contents are at %s; the documentation website has the rest.", at, helpPath))
			return
		}
		if len(sections) > 1 {
			s.badRequest(w, r, `parameter "s" must be provided at most once`)
			return
		}
		id := ""
		if len(sections) == 1 {
			id = sections[0]
		}
		if v, ok = book.view(p, id); !ok {
			s.notFound(w, r, fmt.Sprintf("The page %q has no section %q.", p.Title, id))
			return
		}
	}
	if !wantsJSON(r) && r.URL.Query().Get("peek") == "1" {
		s.renderReader(w, r, "help", "help-peek", v)
		return
	}
	title := v.Title
	if v.Name != "" {
		title = v.Name
	}
	s.render(w, r, "help", pageData{Title: title, Active: "help", Data: v})
}

// helpWord is one term of the glossary.
type helpWord struct {
	Name string
	// Line is what it means in one sentence, and Text the whole entry.
	Line string
	Text template.HTML
}

// helpEntry is how the glossary writes a term: "**Lease** - a time limit...".
var helpEntry = regexp.MustCompile(`(?s)^\*\*(.+?)\*\*\s+-\s+(.+)$`)

// helpPair is how it writes a pair: "**Archive vs. delete.** *Archive*: ...".
var helpPair = regexp.MustCompile(`(?s)^\*\*(.+?)\.\*\*\s+(.+)$`)

// helpWords is the glossary (docs-src/reference/glossary.md) as a list: its
// terms, the console's own words and the pairs it tells apart, by name. It is
// read from the page the guide shows, so there is no second list to keep.
var helpWords = sync.OnceValues(func() ([]helpWord, error) {
	book, err := help()
	if err != nil {
		return nil, err
	}
	p, ok := book.Pages["reference/glossary"]
	if !ok {
		return nil, fmt.Errorf("console: Help has no glossary")
	}
	var out []helpWord
	add := func(name, body string) {
		name = markdown.PlainText(name)
		body = titleWord(body) // the glossary goes on from the term in one sentence
		plain := markdown.PlainText(body)
		line := plain
		if first, _, more := strings.Cut(plain, ". "); more {
			line = first + "."
		}
		// A term that is also a word of the console is one entry, with both.
		if i := slices.IndexFunc(out, func(w helpWord) bool { return strings.EqualFold(w.Name, name) }); i >= 0 {
			out[i].Text += book.draw(p, body)
			return
		}
		out = append(out, helpWord{Name: name, Line: line, Text: book.draw(p, body)})
	}
	for _, part := range p.Parts {
		if strings.HasPrefix(part.ID, "word-") {
			add(part.Name, part.Body)
			continue
		}
		for block := range strings.SplitSeq(part.Body, "\n\n") {
			block = strings.TrimSpace(block)
			if m := helpEntry.FindStringSubmatch(block); m != nil {
				add(m[1], m[2])
			} else if m := helpPair.FindStringSubmatch(block); m != nil {
				add(m[1], m[2])
			}
		}
	}
	slices.SortStableFunc(out, func(a, b helpWord) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
})

// helpWordNamed finds a term by its name, whatever its case.
func helpWordNamed(words []helpWord, name string) (helpWord, bool) {
	i := slices.IndexFunc(words, func(w helpWord) bool { return strings.EqualFold(w.Name, name) })
	if i < 0 {
		return helpWord{}, false
	}
	return words[i], true
}

// helpSheet is the ? dialog for one page.
type helpSheet struct {
	// Name, Icon and Purpose are the page's: its screen's, or its Settings
	// section's. Name is empty on a page no screen owns. Place is the
	// sidebar's place the screen is in, "" where it is the place.
	Name    string
	Place   string
	Icon    string
	Purpose string
	More    string
	// Used are the terms on the screen, and Words the whole glossary.
	Used  []helpWord
	Words []helpWord
	// Start are the two pages a newcomer reads, and All the guide's contents.
	Start []helpRef
	All   string
}

// helpSheetRoute serves the ? dialog. at is the path and query of the page it
// was opened on.
func (s *Service) helpSheetRoute(w http.ResponseWriter, r *http.Request) {
	at, err := url.Parse(r.URL.Query().Get("at"))
	if err != nil || !strings.HasPrefix(at.Path, "/console") || at.Host != "" {
		s.badRequest(w, r, `parameter "at" must be the path of a console page`)
		return
	}
	book, err := help()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	words, err := helpWords()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sheet := helpSheet{Words: words, All: helpPath}
	for _, page := range []string{"quickstart", "first-prompts"} {
		p := book.Pages[page]
		sheet.Start = append(sheet.Start, helpRef{Name: p.Title, Href: p.href("")})
	}
	sc, ok := screenForPath(knownScreens(), at.Path)
	if sec, in := settingsSectionAt(at); in && s.hasSection(sec.ID) {
		settings, _ := screenByID("settings")
		sc, ok = settings, true
		sc.Label, sc.Icon, sc.Purpose, sc.Doc = "Settings \u203a "+sec.Label, sec.Icon, sec.Blurb+".", sec.Doc
		if sec.Purpose != "" {
			sc.Purpose, sc.Words = sec.Purpose, sec.Words
		}
	}
	if ok {
		sheet.Name, sheet.Icon, sheet.Purpose, sheet.More = sc.Label, sc.Icon, sc.Purpose, docHref(sc.Doc)
		if p, ok := screenPlace(sc.ID); ok && !p.alone() {
			sheet.Place = p.Label
		}
		for _, name := range sc.Words {
			if word, ok := helpWordNamed(words, name); ok {
				sheet.Used = append(sheet.Used, word)
			}
		}
	}
	s.renderReader(w, r, "help", "help-sheet", sheet)
}

// place is somewhere this console can go that its sidebar does not show, as the
// palette names it: "Briefing", "a Settings section at Standard".
type place struct {
	Title string `json:"title"`
	// Line says what it is for, and Where where it lives.
	Line  string `json:"line"`
	Where string `json:"where"`
	Href  string `json:"href"`
}

// hiddenPlaces lists what this request's sidebar and Settings menu leave out,
// and why: the screens and Settings sections above the level, each opening
// where it always did, under the level banner; and the optional features that
// are off, each opening its switch. The screens that exist only in a deployment
// this one is not (the access screens without a lock, Devices on a server that
// pairs none) are not named: there is nothing to open.
func (s *Service) hiddenPlaces(ctx context.Context) []place {
	feats, lvl := s.effectiveFeatures(ctx), s.consoleLevel(ctx).Level
	offered := s.offeredScreens(ctx, feats, lvl)
	out := []place{}
	named := map[features.Key]bool{}
	for _, sc := range levelRegistry() {
		if slices.ContainsFunc(offered, func(v screen) bool { return v.ID == sc.ID }) {
			continue
		}
		p := place{Title: sc.Label, Line: brief(sc.Purpose), Where: aLevel(sc.Min) + " screen", Href: sc.Href}
		if sc.Feature != "" && !features.Enabled(feats, sc.Feature) {
			f, _ := features.Get(sc.Feature)
			p.Where, p.Href = featureWhere(f, sc.Label), featureHref(f)
			named[f.Key] = f.Label == sc.Label
		}
		out = append(out, p)
	}
	sections := s.offeredSections(ctx, feats, lvl)
	for _, sec := range settingsSections {
		if s.hasSection(sec.ID) && !slices.ContainsFunc(sections, func(v settingsSection) bool { return v.ID == sec.ID }) {
			out = append(out, place{Title: sec.Label, Line: sec.Blurb,
				Where: "a Settings section at " + sec.Min.Label(), Href: sec.Href()})
		}
	}
	for _, f := range features.Registry() {
		if !named[f.Key] && !features.Enabled(feats, f.Key) {
			out = append(out, place{Title: f.Label, Line: strings.TrimSuffix(f.Line, "."), Where: featureWhere(f, f.Label), Href: featureHref(f)})
		}
	}
	return out
}

// aLevel names a level with its article: "a Standard", "an Advanced".
func aLevel(l level) string {
	return levelBanner{Min: l}.MinArticle() + " " + l.Label()
}

// featureHref is an optional feature's switch.
func featureHref(f features.Feature) string {
	return "/console/settings?s=features#feature-" + string(f.Key)
}

// featureWhere says that what is named so belongs to a feature that is off,
// and where its switch is.
func featureWhere(f features.Feature, name string) string {
	it := "it on"
	if f.Label != name {
		it = "on " + f.Label
	}
	return "optional, off: switch " + it + " in Settings \u203a Features"
}

// helpFind is the palette's part of Help.
type helpFind struct {
	// Screens is what each screen of the sidebar is for, by its address: a
	// word of it finds the screen.
	Screens map[string]string `json:"screens"`
	Places  []place           `json:"places"`
	Words   []findWord        `json:"words"`
}

// findWord is a glossary term and its one line.
type findWord struct {
	Title string `json:"title"`
	Line  string `json:"line"`
}

// helpFindRoute answers the palette: what the sidebar leaves out, and the
// glossary's terms. The palette asks once each time it opens, so a level or a
// feature changed a moment ago is what it names.
func (s *Service) helpFindRoute(w http.ResponseWriter, r *http.Request) {
	words, err := helpWords()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx := r.Context()
	out := helpFind{Screens: map[string]string{}, Places: s.hiddenPlaces(ctx)}
	for _, sc := range s.offeredScreens(ctx, s.effectiveFeatures(ctx), s.consoleLevel(ctx).Level) {
		out.Screens[sc.Href] = brief(sc.Purpose)
	}
	for _, word := range words {
		out.Words = append(out.Words, findWord{Title: word.Name, Line: word.Line})
	}
	writeJSON(w, http.StatusOK, out)
}

// moreScreens is the quiet row at the foot of the sidebar: how many screens and
// Settings sections the levels above this one add.
type moreScreens struct {
	Count int
	// Title says what the number counts.
	Title string
}

// moreAbove counts what the levels above lvl add and the sidebar does not
// already offer: the names the Experience cards list under those levels, where
// the row leads. nil when nothing is hidden.
func (s *Service) moreAbove(feats config.Features, offered []screen, listed []settingsSection, lvl level) *moreScreens {
	screens, sections := 0, 0
	for _, sc := range levelRegistry() {
		if sc.Min > lvl && sc.visibleAt(feats, sc.Min) && !slices.ContainsFunc(offered, func(v screen) bool { return v.ID == sc.ID }) {
			screens++
		}
	}
	for _, sec := range settingsSections {
		if sec.Min > lvl && s.hasSection(sec.ID) && !slices.ContainsFunc(listed, func(v settingsSection) bool { return v.ID == sec.ID }) {
			sections++
		}
	}
	if screens+sections == 0 {
		return nil
	}
	return &moreScreens{Count: screens + sections,
		Title: "Not shown at " + lvl.Label() + ": " + plural(screens, "screen", "screens") + " and " +
			plural(sections, "Settings section", "Settings sections") + ". See what each one is for"}
}
