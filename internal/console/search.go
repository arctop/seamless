package console

// Global search: one query across every entity the console can link to.
//
// Two surfaces share this handler. The page (GET /console/search) runs the full
// fused semantic+FTS retrieval; the command palette fetches the same route with
// ?format=json&fast=1, which drops the semantic leg so a query per keystroke
// never costs a remote embedding round-trip. The JSON shape is the palette's
// contract and is CLI-visible, so its field names are stable surface.
//
// One finder. Every box reads a query by the rule in store/search.go: its
// words, in any order; a whole id, the start or the end of one, and a whole
// name or slug first, badged; a name that holds every word as a boost inside
// the relevance order. Memories and notes come through retrieve.Search (fused,
// snippeted, ranked); tasks, trials and sessions must hold every word, with
// the rows that hold some as the fallback (store.Search*), and plans and
// projects every word in their slug and title or name. A word that names a
// memory kind or a project, alone in the box, becomes a filter chip, and so do
// the kind:, project: and tag: operators (readSearchQuery). A search that
// finds nothing offers the nearest indexed words (searchSuggestions). The
// Memories and Notes filters use the same words (libFilter, library.go).
//
// Coverage is deliberately partial. Events are excluded because the telemetry
// stream has its own Interactions surface and would flood results. Superseded
// and archived memories, which every other search leaves out, come from their
// own console-only lookup (store.SearchRetiredMemories): by exact name or id
// always, by text with "Include archived".
//
// Counts are honest. Each kind is fetched one past what it shows, so a cut
// kind says "20+" and offers Show more (?more=<kind>) instead of passing the
// cap off as its total; the starred rule and the window run inside every
// query, before its cap, so "Starred only" cannot lose a starred match ranked
// past the cut, and under every view a starred match takes a slot before an
// unstarred one.

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// searchScopes are the ?scope values in selector order: "all", the two
// knowledge kinds retrieve.Search understands, and one per structured entity.
// It is the full set; which of them a request may use comes from the screen
// registry, where each scope is owned by the screen that lists its entities
// (screen.Scope).
var searchScopes = []string{"all", "memories", "notes", "tasks", "plans", "trials", "projects", "sessions"}

// searchScopesFor returns the scopes offered at this level and feature state:
// "all" plus every scope whose owning screen is visible, in selector order.
//
// Two callers, two answers. At the top level it is the ACCEPTED enum, which is
// level-blind on purpose (hidden, not locked): a scope belonging to a disabled
// optional feature leaves it entirely, so ?scope=trials gets the same
// named-values 400 as any misspelling rather than silently searching
// everything, while a scope merely above the level still works by URL. At the
// request's own level it is what the page OFFERS: the selector's choices and
// what "all" covers on the HTML page. JSON callers always get the level-blind
// set, so a level never changes a JSON answer.
func searchScopesFor(cfg config.Features, lvl level) []string {
	out := make([]string, 0, len(searchScopes))
	for _, scope := range searchScopes {
		if scope == "all" {
			out = append(out, scope)
			continue
		}
		if sc, ok := scopeScreen(scope); ok && sc.visibleAt(cfg, lvl) {
			out = append(out, scope)
		}
	}
	return out
}

// searchWindowKeys / searchSortKeys are the strict URL enums for the search
// controls. Search defaults to all time so adding the window control does not
// silently hide results that the page exposed before it existed.
var (
	searchWindowKeys = []string{"24h", "7d", "30d", "1y", "all"}
	searchSortKeys   = []string{"relevance", "newest", "oldest", "project", "confidence"}
)

// searchQueryMax caps the query length. Longer input is truncated rather than
// rejected: a paste is a clumsy search, not an error.
const searchQueryMax = 200

// searchQueryMin is the shortest query worth running. It matches the floor in
// store's ftsQuery, which drops single-character tokens -- below this the
// lexical leg has nothing to match and the page would promise results it cannot
// deliver.
const searchQueryMin = 2

// Result depth per group: the page shows a full page of hits, the palette shows
// a preview it can render in a dropdown, and a kind whose Show more is open
// (?more=) shows up to searchMoreLimit. Each is fetched one past itself, which
// is how a group knows it was cut.
const (
	searchPageLimit = 20
	searchFastLimit = 5
	// searchFastTasks is how many of a query's best tasks the palette picks
	// its five from.
	searchFastTasks = 60
	searchMoreLimit = 200
)

// searchRetiredKind is the group of superseded and archived memories: part of
// the memories scope, not a scope of its own, but a group with its own count
// and its own Show more.
const searchRetiredKind = "retired"

// searchAccents is the accent each group kind (and the scope that names it)
// wears: the singular kind its rows carry, which is what console.css keys
// --search-accent on (data-search-kind). A breakdown chip, a type pill, the
// palette's group head and every row of the kind then wear one color, so a
// chip reads as the legend for its rows. The retired memories wear the memory
// accent, muted by their data-retired mark: retired knowledge, not a new kind.
var searchAccents = map[string]string{
	"memories": "memory", searchRetiredKind: "memory", "notes": "note", "tasks": "task",
	"plans": "plan", "trials": "trial", "projects": "project", "sessions": "session",
}

// searchRow is one result, already resolved to the URL it links to. Href is
// always an in-console path; Peek marks the rows that have a ?peek=1 fragment
// (every kind here has, but the flag keeps the template honest). It is a hint
// only: the reading panel (static/panel.js) opens by the row's href, and a
// project's row opens the project's page.
type searchRow struct {
	Kind        string                    `json:"kind"`
	ID          string                    `json:"id"`
	Title       string                    `json:"title"`
	Identifier  string                    `json:"identifier,omitempty"`
	MatchedID   string                    `json:"matchedId,omitempty"`
	MatchKind   store.IdentifierMatchKind `json:"matchKind,omitempty"`
	Project     string                    `json:"project,omitempty"`
	Age         string                    `json:"age"`
	Href        string                    `json:"href"`
	Description string                    `json:"description,omitempty"`
	SnippetHTML template.HTML             `json:"snippetHtml,omitempty"`
	Updated     time.Time                 `json:"updated"`
	Lexical     bool                      `json:"lexical,omitempty"`
	// Similarity is the semantic leg's cosine similarity as a percentage
	// (1-100), so the observer can see where relevance falls off. Zero for a
	// lexical-only hit -- an FTS match has a highlighted snippet instead of a
	// distance -- and for the structured-entity groups, which match by LIKE.
	Similarity int    `json:"similarity,omitempty"`
	ScoreTone  string `json:"-"`
	Favorite   bool   `json:"favorite,omitempty"`
	// Account is the restricted local account (peer_auth.restricted) that
	// wrote the item -- a memory or note's current content, a task it
	// created, a trial it recorded, a session it started -- for the "written
	// by account" chip; "" for the owner's items, which render as before.
	Account string `json:"account,omitempty"`
	// MayContain is the item's provenance stamps (console stamp.go): the
	// hit's for a memory or a note, the index's for a task or a session.
	MayContain []core.Stamp `json:"mayContain,omitempty"`
	Peek       bool         `json:"peek"`
	// Face is a session's face (agent_face.go), which searchFaces reads; nil
	// for every other kind.
	Face *bdFace `json:"-"`
	// Retired is a superseded or archived memory's status ("superseded",
	// "archived"); "" for everything live.
	Retired string `json:"retired,omitempty"`
	// SupersededBy is the memory that replaced a superseded one, when this
	// request may read it.
	SupersededBy *searchRef `json:"supersededBy,omitempty"`
	// Listed marks a row a filter chip listed with no words to match it by
	// ("gotcha": the memories of that kind): it wears no match badge.
	Listed bool `json:"listed,omitempty"`
	// Badge is what the page's match column shows for the row (rowBadge):
	// "identifier", "score", "text", "related", or "" for nothing.
	Badge string `json:"-"`
}

// searchRef is a link to another item.
type searchRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Href string `json:"href"`
}

// searchGroup is one entity kind's results.
type searchGroup struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Accent is the singular kind the group's rows carry (searchAccents): the
	// data-search-kind its chip and the palette's group head wear.
	Accent string `json:"accent"`
	// Retired marks the superseded and archived memories' group, which wears
	// the memory accent muted.
	Retired bool `json:"retired,omitempty"`
	// Scope is the search scope the group belongs to: its own kind, except
	// the retired memories, which are memories.
	Scope string `json:"scope"`
	// Count is the number of Rows. With More set it is a floor, never the
	// total: the page shows "20+".
	Count int `json:"count"`
	// More reports that the kind has more matches than it shows.
	More bool `json:"more,omitempty"`
	// MoreHref is the console page that shows more of the kind: for the
	// palette, Search narrowed to it; on the page, this page with the kind's
	// Show more open. "" when no page would show more.
	MoreHref string      `json:"moreHref,omitempty"`
	Rows     []searchRow `json:"rows"`
	// Capped says, on the page, that the kind's Show more is open and still
	// cut: how many it shows and that a narrower search shows the rest.
	Capped string `json:"-"`
}

// Noun is the group's label as its count reads in the page's breakdown: the
// singular for exactly one ("1 Session"), the label otherwise ("2 Sessions",
// "5+ Sessions"). The retired memories' label is no plural, so it stays. The
// palette heads a group with Label, a category, whatever its count.
func (g searchGroup) Noun() string {
	if g.Count == 1 && !g.More && !g.Retired && g.Accent != "" {
		return titleWord(g.Accent)
	}
	return g.Label
}

// searchData is the page/JSON payload.
type searchData struct {
	Query       string `json:"query"`
	Scope       string `json:"scope"`
	Sort        string `json:"sort"`
	Window      string `json:"window"`
	WindowLabel string `json:"windowLabel"`
	Fast        bool   `json:"fast"`
	Fav         bool   `json:"favoritesOnly"`
	// Archived is the "Include archived" toggle (?archived=1): superseded and
	// archived memories found by text, not only by exact name.
	Archived bool `json:"includeArchived"`
	// Expanded are the kinds whose Show more is open (?more=), in group order.
	Expanded []string      `json:"expanded,omitempty"`
	Groups   []searchGroup `json:"groups"`
	Total    int           `json:"total"`
	// Partial reports that some group was cut: Total is then a floor.
	Partial bool `json:"partial,omitempty"`
	// TooShort reports a query below searchQueryMin: nothing was searched.
	TooShort bool `json:"tooShort,omitempty"`
	// Filters are the words of the query read as filters (readSearchQuery):
	// the chips under the box, each with the search without it.
	Filters []searchFilter `json:"filters,omitempty"`
	// Offers are the words that could narrow the search but were left as
	// words: a chip each, which applies the filter (page only).
	Offers []searchFilter `json:"offers,omitempty"`
	// Suggestions are what a search that found nothing offers instead: the
	// query with each word no row holds replaced by the nearest indexed one.
	// Each finds something.
	Suggestions []searchSuggestion `json:"suggestions,omitempty"`
	// KeywordOnly reports that no embedder is configured: every match is by
	// keyword. The page says it once, under the box (KeywordNote), instead of
	// badging every row "Text match".
	KeywordOnly bool        `json:"keywordOnly,omitempty"`
	KeywordNote string      `json:"-"`
	Rows        []searchRow `json:"-"` // unified, globally sorted page projection
	Since       time.Time   `json:"-"`
	// TrialsScope reports whether the research feature exposes the trials
	// scope: while it is off, not even ?scope=all may reach past it.
	TrialsScope bool `json:"-"`
	// Offered is what "all" covers for this response: every accepted scope for
	// a JSON caller (level-blind), the level's visible scopes on the page.
	Offered []string `json:"-"`
	// ScopeNoun names the offered kinds as prose ("memories, notes, and
	// sessions") for the page copy.
	ScopeNoun string               `json:"-"`
	Scopes    []searchScope        `json:"-"`
	Windows   []searchWindowOption `json:"-"`
	Sorts     []searchSortOption   `json:"-"`
	// The page's toggles: each href is this page with the toggle flipped.
	SortLabel       string `json:"-"` // the chosen order, as the sort menu names it
	StarredHref     string `json:"-"`
	ArchivedHref    string `json:"-"`
	ArchivedOffered bool   `json:"-"` // memories are in scope, so the toggle changes something
	MoreParam       string `json:"-"` // Expanded as the ?more= value
	// The empty state: each active restriction as a chip that removes it,
	// one link that removes them all (with two or more), and, when archived
	// memories match what nothing live does, a line that includes them.
	Chips       []searchChip `json:"-"`
	ClearHref   string       `json:"-"`
	RetiredHint string       `json:"-"`
}

// searchChip is one active restriction on an empty page: what it is, and the
// page without it. Accent is the kind's accent for a scope chip, "" otherwise.
type searchChip struct {
	Label  string
	Href   string
	Accent string
}

// searchFilter is one word of the query read as a filter: a memory kind, a
// project, or a tag. As a filter in force its Href is the search without it
// (the word searched as a word, for one typed bare); as an offer, the search
// with it applied.
type searchFilter struct {
	Type  string `json:"type"`  // kind | project | tag
	Value string `json:"value"` // the kind, the project's slug, the tag
	Label string `json:"label"` // "Kind: gotcha"
	Href  string `json:"href"`
	// Title says what the chip's link does.
	Title string `json:"-"`
	// Accent is the accent of the rows the filter narrows: memory for a kind.
	Accent string `json:"-"`
	// auto marks a filter read from a bare word: it steps back when it would
	// leave nothing to show.
	auto bool
}

// searchSuggestion is one query a search that found nothing offers instead.
type searchSuggestion struct {
	Query string `json:"query"`
	Href  string `json:"href"`
}

// searchRead is a query as the finder reads it: the filters its words name,
// and the words left to search by.
type searchRead struct {
	// Text is what every kind searches by: the query without its filters,
	// quotes dropped.
	Text string
	// MemText is what the memories search by: Text, except that a bare word
	// read as their kind is no word for them.
	MemText string
	// Kind is a memory kind (memories alone), Project a project's slug (every
	// kind), Tag a tag (memories and notes). "" is no filter.
	Kind, Project, Tag string
	Filters            []searchFilter
}

// filter is the structured queries' filter under this reading.
func (rd searchRead) filter(d searchData) store.SearchFilter {
	f := store.SearchFilter{Since: d.Since, Starred: d.starred()}
	if rd.Project != "" {
		f.Projects = []string{rd.Project}
	}
	return f
}

// searches reports whether a kind that takes Text has anything to do: words
// to match, or a project to list.
func (rd searchRead) searches() bool { return rd.Text != "" || rd.Project != "" }

// auto reports a reading whose filter came from a bare word.
func (rd searchRead) auto() bool {
	return slices.ContainsFunc(rd.Filters, func(f searchFilter) bool { return f.auto })
}

// plainRead is q read with every word a word: what a bare-word filter steps
// back to when it would leave nothing to show.
func plainRead(q string) searchRead {
	text := strings.TrimSpace(strings.ReplaceAll(q, `"`, ""))
	return searchRead{Text: text, MemText: text}
}

// searchKindWord reads a bare word as a memory kind: the kind itself, or its
// plural ("gotchas").
func searchKindWord(word string) (string, bool) {
	word = strings.ToLower(word)
	for _, w := range []string{word, strings.TrimSuffix(word, "s")} {
		if core.MemoryKind(w).Valid() {
			return w, true
		}
	}
	return "", false
}

// searchOperator splits a token such as kind:gotcha into its key and value.
// A quoted token is never an operator: quotes are how a word stays a word.
func searchOperator(token string) (key, value string, ok bool) {
	if strings.Contains(token, `"`) {
		return "", "", false
	}
	key, value, ok = strings.Cut(token, ":")
	key = strings.ToLower(key)
	if !ok || value == "" || (key != "kind" && key != "project" && key != "tag") {
		return "", "", false
	}
	return key, value, true
}

// readSearchQuery reads d.Query as the finder does. A token kind:<kind>,
// project:<slug> or tag:<tag> is a filter when it names one this request can
// read (the first of each type; anything else stays text). A bare word, alone
// in the box, that names a memory kind or a project is a filter too: "gotcha"
// lists the gotchas, with the word still searched in every other kind, and a
// project's slug lists the project. In a longer query a bare word stays a
// word, so "pricing decision" never loses a hit to a guess (searchOffers
// offers the filter instead). A quoted word is never a filter.
func (s *Service) readSearchQuery(ctx context.Context, d searchData) (searchRead, error) {
	tokens := strings.Fields(d.Query)
	var (
		rd       searchRead
		text     []string
		projects map[string]string
	)
	project := func(word string) (string, error) {
		if projects == nil {
			var err error
			if projects, err = s.projectNames(ctx); err != nil {
				return "", err
			}
		}
		for slug := range projects {
			if strings.EqualFold(slug, word) {
				return slug, nil
			}
		}
		return "", nil
	}
	without := func(i int) string {
		rest := slices.Delete(slices.Clone(tokens), i, i+1)
		return strings.Join(rest, " ")
	}
	chip := func(typ, value, q string, auto bool) searchFilter {
		l := d.link()
		l.q, l.more = q, nil
		f := searchFilter{Type: typ, Value: value, Label: titleWord(typ) + ": " + value, Href: l.href(), auto: auto,
			Title: "Remove this filter"}
		if auto {
			f.Title = "Search for the word " + value + " instead"
		}
		if typ == "kind" {
			f.Accent = "memory"
		}
		return f
	}
	knowledge := d.wants("memories") || d.wants("notes")
	for i, token := range tokens {
		key, value, ok := searchOperator(token)
		if !ok {
			text = append(text, strings.ReplaceAll(token, `"`, ""))
			continue
		}
		switch {
		case key == "kind" && rd.Kind == "" && d.wants("memories") && core.MemoryKind(strings.ToLower(value)).Valid():
			rd.Kind = strings.ToLower(value)
			rd.Filters = append(rd.Filters, chip("kind", rd.Kind, without(i), false))
			continue
		case key == "project" && rd.Project == "":
			slug, err := project(value)
			if err != nil {
				return searchRead{}, err
			}
			if slug != "" {
				rd.Project = slug
				rd.Filters = append(rd.Filters, chip("project", slug, without(i), false))
				continue
			}
		case key == "tag" && rd.Tag == "" && knowledge:
			searchCtx, hidden := s.searchReach(ctx)
			tags, err := store.KnowledgeTagsNamed(searchCtx, s.db(ctx), []string{value}, hidden)
			if err != nil {
				return searchRead{}, err
			}
			if len(tags) == 1 {
				rd.Tag = tags[0]
				rd.Filters = append(rd.Filters, chip("tag", rd.Tag, without(i), false))
				continue
			}
		}
		text = append(text, token)
	}
	rd.Text = strings.TrimSpace(strings.Join(text, " "))
	rd.MemText = rd.Text

	// One bare word, alone in the box.
	if len(tokens) == 1 && len(rd.Filters) == 0 && !strings.Contains(tokens[0], `"`) {
		word := tokens[0]
		if kind, ok := searchKindWord(word); ok && d.wants("memories") {
			rd.Kind, rd.MemText = kind, ""
			rd.Filters = append(rd.Filters, chip("kind", kind, `"`+word+`"`, true))
			return rd, nil
		}
		slug, err := project(word)
		if err != nil {
			return searchRead{}, err
		}
		if slug != "" {
			rd.Project, rd.Text, rd.MemText = slug, "", ""
			rd.Filters = append(rd.Filters, chip("project", slug, `"`+word+`"`, true))
		}
	}
	return rd, nil
}

// searchOffersMax bounds the filters a page offers under its box.
const searchOffersMax = 3

// searchOffers lists the filters the query's bare words could become, for the
// page to offer: a word that names a memory kind with a memory to show, a
// project, or a tag. Each chip applies its filter (the word becomes its
// operator). A type already filtered is not offered again.
func (s *Service) searchOffers(ctx context.Context, d searchData, rd searchRead) ([]searchFilter, error) {
	tokens := strings.Fields(d.Query)
	searchCtx, hidden := s.searchReach(ctx)
	var (
		offers   []searchFilter
		bare     []string
		projects map[string]string
	)
	offer := func(i int, typ, value string) {
		l := d.link()
		swapped := slices.Clone(tokens)
		swapped[i] = typ + ":" + value
		l.q, l.more = strings.Join(swapped, " "), nil
		f := searchFilter{Type: typ, Value: value, Label: titleWord(typ) + ": " + value, Href: l.href(),
			Title: "Narrow the search to this " + typ}
		if typ == "kind" {
			f.Accent = "memory"
		}
		offers = append(offers, f)
	}
	taken := map[string]bool{"kind": rd.Kind != "" || !d.wants("memories"), "project": rd.Project != "",
		"tag": rd.Tag != "" || !(d.wants("memories") || d.wants("notes"))}
	for i, token := range tokens {
		if strings.ContainsAny(token, `":`) {
			continue
		}
		if kind, ok := searchKindWord(token); ok && !taken["kind"] {
			some, err := store.ListKnowledge(searchCtx, s.db(ctx), core.ItemKindMemory, store.KnowledgeListing{
				KnowledgeScope: store.KnowledgeScope{MemKind: kind}, Exclude: hidden}, 1)
			if err != nil {
				return nil, err
			}
			if len(some) > 0 {
				offer(i, "kind", kind)
				taken["kind"] = true
				continue
			}
		}
		if !taken["project"] {
			if projects == nil {
				var err error
				if projects, err = s.projectNames(ctx); err != nil {
					return nil, err
				}
			}
			slug := ""
			for known := range projects {
				if strings.EqualFold(known, token) {
					slug = known
				}
			}
			if slug != "" {
				offer(i, "project", slug)
				taken["project"] = true
				continue
			}
		}
		// A word offered as one filter is not offered as another.
		bare = append(bare, strings.ToLower(token))
	}
	if !taken["tag"] && len(bare) > 0 {
		tags, err := store.KnowledgeTagsNamed(searchCtx, s.db(ctx), bare, hidden)
		if err != nil {
			return nil, err
		}
		if len(tags) > 0 {
			for i, token := range tokens {
				if strings.EqualFold(token, tags[0]) {
					offer(i, "tag", tags[0])
					break
				}
			}
		}
	}
	if len(offers) > searchOffersMax {
		offers = offers[:searchOffersMax]
	}
	return offers, nil
}

// searchLink is the state a search URL carries. href writes it in one fixed
// order -- scope, w, sort, the toggles, more, then q -- so every control on
// the page builds the same URL for the same state.
type searchLink struct {
	q, scope, window, sort string
	fav, archived          bool
	more                   []string
}

func (l searchLink) href() string {
	var b strings.Builder
	b.WriteString("/console/search?scope=" + searchEscape(l.scope))
	b.WriteString("&w=" + searchEscape(l.window))
	b.WriteString("&sort=" + searchEscape(l.sort))
	if l.fav {
		b.WriteString("&fav=1")
	}
	if l.archived {
		b.WriteString("&archived=1")
	}
	if len(l.more) > 0 {
		b.WriteString("&more=" + searchEscape(strings.Join(l.more, ",")))
	}
	b.WriteString("&q=" + searchEscape(l.q))
	return b.String()
}

// searchEscape escapes a query value with a space as %20, the way the page's
// links always wrote it (QueryEscape's "+" renders as &#43; in an attribute).
// A literal "+" is already %2B by then.
func searchEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// link is the state this page carries.
func (d searchData) link() searchLink {
	return searchLink{q: d.Query, scope: d.Scope, window: d.Window, sort: d.Sort,
		fav: d.Fav, archived: d.Archived, more: d.Expanded}
}

// limitFor is a group's cap: searchMoreLimit once its Show more is open,
// base otherwise.
func (d searchData) limitFor(kind string, base int) int {
	if slices.Contains(d.Expanded, kind) {
		return searchMoreLimit
	}
	return base
}

// starred is the starred rule every query of this search runs under.
func (d searchData) starred() store.SearchStarred {
	if d.Fav {
		return store.StarredOnly
	}
	return store.StarredFirst
}

// highlightSnippet renders an FTS snippet as safe HTML with the matched terms
// wrapped in <mark>.
//
// The order below is the whole security argument and must not be reversed:
// escape the raw item text FIRST, so any markup a writer put in their own body
// becomes inert entities, and only THEN substitute the sentinels for real tags.
// Escaping second would escape our own <mark>; substituting first would let an
// item's body smuggle live markup through. The sentinels are control characters
// (store.SnippetStartMark/EndMark) precisely so this substitution cannot collide
// with anything HTMLEscapeString emits -- an attacker who embeds a literal
// sentinel in their body gets a stray, inert <mark>, never an injection.
func highlightSnippet(raw string) template.HTML {
	esc := template.HTMLEscapeString(raw)
	esc = strings.ReplaceAll(esc, store.SnippetStartMark, "<mark>")
	esc = strings.ReplaceAll(esc, store.SnippetEndMark, "</mark>")
	return template.HTML(esc)
}

// wants reports whether scope selects the given kind: "all" selects every
// offered kind, a named scope selects itself.
func (d searchData) wants(kind string) bool {
	if d.Scope == "all" {
		return slices.Contains(d.Offered, kind)
	}
	return d.Scope == kind
}

var searchParamNames = []string{"q", "scope", "w", "sort", "fast", "fav", "archived", "more", "format"}

// searchGroupKinds are the kinds a ?more= may name: every accepted scope but
// "all", with the retired memories beside memories, in group order.
func searchGroupKinds(accepted []string) []string {
	var out []string
	for _, k := range accepted {
		if k == "all" {
			continue
		}
		out = append(out, k)
		if k == "memories" {
			out = append(out, searchRetiredKind)
		}
	}
	return out
}

// searchMoreParam parses ?more=, the kinds whose Show more is open: a
// comma-separated list of group kinds. Absent is none; an empty, unknown, or
// repeated kind is refused like every other control. The answer is in group
// order, so one state has one URL.
func searchMoreParam(values url.Values, kinds []string) ([]string, error) {
	vals, ok := values["more"]
	if !ok {
		return nil, nil
	}
	var out []string
	for _, k := range strings.Split(vals[0], ",") {
		if !slices.Contains(kinds, k) {
			return nil, fmt.Errorf("invalid more %q: valid values are %s, comma-separated", vals[0], strings.Join(kinds, ", "))
		}
		if slices.Contains(out, k) {
			return nil, fmt.Errorf("invalid more %q: %s is named twice", vals[0], k)
		}
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Index(kinds, a) - slices.Index(kinds, b) })
	return out, nil
}

// searchFlagParam reads a toggle that is "1" or absent.
func searchFlagParam(values url.Values, key string) (bool, error) {
	vals, ok := values[key]
	if !ok {
		return false, nil
	}
	if vals[0] != "1" {
		return false, fmt.Errorf("invalid %s %q: valid values are 1 (or omit)", key, vals[0])
	}
	return true, nil
}

// validateSearchParams rejects misspelled and ambiguous query parameters. The
// search controls are bookmarkable API inputs: silently ignoring ?srot=project
// would render a plausible relevance-ordered page that the caller cannot tell
// from success.
func validateSearchParams(values url.Values) error {
	for key, vals := range values {
		if !slices.Contains(searchParamNames, key) {
			return fmt.Errorf("invalid parameter %q: valid parameters are %s", key, strings.Join(searchParamNames, ", "))
		}
		if len(vals) != 1 {
			return fmt.Errorf("parameter %q must be provided exactly once", key)
		}
	}
	if format, ok := values["format"]; ok && format[0] != "json" {
		return fmt.Errorf("invalid format %q: valid value is json (or omit)", format[0])
	}
	return nil
}

// searchEnumParam applies a default only when the key is absent. An explicitly
// empty or unknown value is an error, matching the console's no-silent-fallback
// boundary contract.
func searchEnumParam(values url.Values, key, fallback string, valid []string) (string, error) {
	vals, ok := values[key]
	if !ok {
		return fallback, nil
	}
	value := vals[0]
	if !slices.Contains(valid, value) {
		return "", fmt.Errorf("invalid %s %q: valid values are %s", key, value, strings.Join(valid, ", "))
	}
	return value, nil
}

func (s *Service) searchPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	values := r.URL.Query()
	if err := validateSearchParams(values); err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	q := strings.TrimSpace(values.Get("q"))
	if n := []rune(q); len(n) > searchQueryMax {
		q = strings.TrimSpace(string(n[:searchQueryMax]))
	}
	feats := s.effectiveFeatures(ctx)
	// The accepted enum is level-blind (see searchScopesFor); the level only
	// decides what the page offers and what "all" covers there.
	accepted := searchScopesFor(feats, levelAdvanced)
	scope, err := searchEnumParam(values, "scope", "all", accepted)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	offered, lvl := accepted, levelAdvanced
	if !wantsJSON(r) {
		lvl = s.consoleLevel(ctx).Level
		offered = searchScopesFor(feats, lvl)
	}
	sortKey, err := searchEnumParam(values, "sort", "relevance", searchSortKeys)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	windowKey, err := searchEnumParam(values, "w", "all", searchWindowKeys)
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	fast, err := searchFlagParam(values, "fast")
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	fav, err := searchFlagParam(values, "fav")
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	archived, err := searchFlagParam(values, "archived")
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	expanded, err := searchMoreParam(values, searchGroupKinds(accepted))
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	window := resolveSearchWindow(windowKey, time.Now().UTC())

	data := searchData{
		Query: q, Scope: scope, Sort: sortKey,
		Window: window.Key, WindowLabel: window.Label, Since: window.Since,
		Fast: fast, Fav: fav, Archived: archived, Expanded: expanded,
		TrialsScope: slices.Contains(accepted, "trials"),
		Offered:     offered, ScopeNoun: searchScopeNoun(offered),
		Sorts: searchSortOptions(sortKey),
	}
	if data.KeywordOnly = s.cfg.Retrieve == nil || !s.cfg.Retrieve.Semantic(); data.KeywordOnly {
		data.KeywordNote = "Matching by meaning needs an embeddings key."
		if s.cfg.Embedding.OverriddenOff {
			data.KeywordNote = "Matching by meaning is switched off in Settings."
		}
	}
	data.decorate()
	// A scope above the level still searches (hidden, not locked), under the
	// banner that names its screen.
	pd := pageData{Title: "Search", Active: "search", Data: data}
	if sc, ok := scopeScreen(scope); ok {
		pd.LevelBanner = levelBannerFor(sc.ID, lvl)
	}
	if q == "" {
		s.render(w, r, "search", pd)
		return
	}
	if len([]rune(q)) < searchQueryMin {
		// Too short to match anything: say so, rather than run a query that
		// would promise results it cannot find, or report "nothing matches".
		data.TooShort = true
		pd.Data = data
		s.render(w, r, "search", pd)
		return
	}

	limit := searchPageLimit
	if fast {
		limit = searchFastLimit
	}
	rd, groups, err := s.runSearch(ctx, data, limit)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data.Filters = rd.Filters
	data.setGroups(groups)
	if !data.Fast {
		s.searchFaces(ctx, data.Rows)
		if data.Offers, err = s.searchOffers(ctx, data, rd); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if len(data.Rows) == 0 {
		if data.Suggestions, err = s.searchSuggestions(ctx, data, rd); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if len(data.Rows) == 0 && !data.Fast && !wantsJSON(r) {
		if err := s.searchEmptyState(ctx, &data, rd); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	pd.Data = data
	s.render(w, r, "search", pd)
}

// runSearch reads d's query (readSearchQuery) and runs it (searchGroups). A
// filter read from a bare word steps back when it leaves nothing to show: the
// word is then searched as a word, like any other, so reading a word as a
// filter never turns a search that finds something into one that finds
// nothing.
//
// The queries run sequentially on purpose: the pool is SetMaxOpenConns(1), so
// fanning out over goroutines would serialize on the connection anyway while
// adding failure modes.
func (s *Service) runSearch(ctx context.Context, d searchData, limit int) (searchRead, []searchGroup, error) {
	rd, err := s.readSearchQuery(ctx, d)
	if err != nil {
		return searchRead{}, nil, err
	}
	groups, err := s.searchGroups(ctx, d, rd, limit)
	if err != nil {
		return searchRead{}, nil, err
	}
	if rd.auto() && searchDeadEnd(rd, groups) {
		rd = plainRead(d.Query)
		if groups, err = s.searchGroups(ctx, d, rd, limit); err != nil {
			return searchRead{}, nil, err
		}
	}
	return rd, groups, nil
}

// searchFaces gives each session among the results its face, read through
// the request's handle, each session once.
func (s *Service) searchFaces(ctx context.Context, rows []searchRow) {
	namer := s.sessionNamer(ctx)
	for i := range rows {
		if rows[i].Kind == core.ItemKindSession {
			rows[i].Face = faceIn(namer(rows[i].ID))
		}
	}
}

// setGroups takes the search's groups: the totals, each cut group's way to
// more, and the page's unified, sorted rows with the badge each one shows.
func (d *searchData) setGroups(groups []searchGroup) {
	d.Groups, d.Total, d.Partial, d.Rows = groups, 0, false, nil
	for i := range d.Groups {
		g := &d.Groups[i]
		d.Total += g.Count
		d.Partial = d.Partial || g.More
		g.MoreHref = d.moreHref(*g)
		if g.More && g.MoreHref == "" && !d.Fast {
			g.Capped = fmt.Sprintf("%s: showing the first %d. Narrow the search to see the rest.", g.Label, g.Count)
		}
		d.Rows = append(d.Rows, g.Rows...)
	}
	for i := range d.Rows {
		d.Rows[i].Badge = rowBadge(d.Rows[i], d.KeywordOnly)
	}
	sortSearchRows(d.Rows, d.Sort)
}

// rowBadge is what the page's match column shows for a row. An identifier
// lookup says so. A semantic hit shows its similarity. A keyword hit says
// "Text match" only while the semantic leg is on: with no embedder every row
// would wear it, so the page says "Keyword search only" once, under the box,
// and the rows say nothing. A row a filter chip listed matched no words.
func rowBadge(r searchRow, keywordOnly bool) string {
	switch {
	case r.MatchKind != "":
		return "identifier"
	case r.Similarity > 0:
		return "score"
	case r.Listed || keywordOnly:
		return ""
	case r.Lexical:
		return "text"
	default:
		return "related"
	}
}

// searchDeadEnd reports that a bare-word filter leaves nothing to show: a
// kind with no memory of it, a project with nothing in it.
func searchDeadEnd(rd searchRead, groups []searchGroup) bool {
	for _, f := range rd.Filters {
		if !f.auto {
			continue
		}
		switch f.Type {
		case "kind":
			if !slices.ContainsFunc(groups, func(g searchGroup) bool { return g.Kind == "memories" }) {
				return true
			}
		case "project":
			// The project's own row is no content.
			if !slices.ContainsFunc(groups, func(g searchGroup) bool { return g.Kind != "projects" }) {
				return true
			}
		}
	}
	return false
}

// searchSuggestionsMax bounds the queries an empty search offers instead.
const searchSuggestionsMax = 3

// searchSuggestions is what a search that found nothing offers instead: the
// query with each word no readable row holds replaced by the nearest indexed
// word (store.SuggestSearchWords: the FTS vocabulary and edit distance, no
// model). With one such word, its nearest few make a suggestion each; with
// several, each takes its nearest and they make one. A suggestion is kept
// only when searching it finds something, so none is a second dead end.
func (s *Service) searchSuggestions(ctx context.Context, d searchData, rd searchRead) ([]searchSuggestion, error) {
	words := store.SearchWords(rd.Text)
	if len(words) == 0 {
		return nil, nil
	}
	searchCtx, hidden := s.searchReach(ctx)
	var unknown []string
	near := map[string][]string{}
	for _, w := range words {
		known, err := store.SearchWordIndexed(searchCtx, s.db(ctx), w, hidden)
		if err != nil {
			return nil, err
		}
		if known {
			continue
		}
		alts, err := store.SuggestSearchWords(searchCtx, s.db(ctx), w, hidden, searchSuggestionsMax)
		if err != nil {
			return nil, err
		}
		if len(alts) > 0 {
			unknown, near[w] = append(unknown, w), alts
		}
	}
	var queries []string
	switch len(unknown) {
	case 0:
		return nil, nil
	case 1:
		for _, alt := range near[unknown[0]] {
			queries = append(queries, replaceSearchWord(d.Query, unknown[0], alt))
		}
	default:
		q := d.Query
		for _, w := range unknown {
			q = replaceSearchWord(q, w, near[w][0])
		}
		queries = append(queries, q)
	}
	var out []searchSuggestion
	for _, q := range queries {
		probe := d
		probe.Query, probe.Fast, probe.Expanded = q, true, nil
		_, groups, err := s.runSearch(ctx, probe, 1)
		if err != nil {
			return nil, err
		}
		if len(groups) == 0 {
			continue
		}
		l := d.link()
		l.q, l.more = q, nil
		out = append(out, searchSuggestion{Query: q, Href: l.href()})
	}
	return out, nil
}

// replaceSearchWord returns q with every occurrence of word, as one of
// store.SearchWords' words (a whole run of letters and digits, any case),
// replaced by with. Everything else in q stays as typed.
func replaceSearchWord(q, word, with string) string {
	var b strings.Builder
	run := func(text string) {
		if strings.EqualFold(text, word) {
			b.WriteString(with)
			return
		}
		b.WriteString(text)
	}
	start := -1
	for i, r := range q {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			run(q[start:i])
			start = -1
		}
		b.WriteRune(r)
	}
	if start >= 0 {
		run(q[start:])
	}
	return b.String()
}

// decorate fills in the page's control hrefs from its state.
func (d *searchData) decorate() {
	d.Scopes = searchScopeOptions(d.Scope, d.Offered)
	for i := range d.Scopes {
		l := d.link()
		l.scope = d.Scopes[i].Key
		d.Scopes[i].Href = l.href()
	}
	d.Windows = searchWindowOptions(d.Window)
	for i := range d.Windows {
		l := d.link()
		l.window = d.Windows[i].Key
		d.Windows[i].Href = l.href()
	}
	for i := range d.Sorts {
		l := d.link()
		l.sort = d.Sorts[i].Key
		d.Sorts[i].Href = l.href()
		if d.Sorts[i].Selected {
			d.SortLabel = d.Sorts[i].Label
		}
	}
	l := d.link()
	l.fav = !d.Fav
	d.StarredHref = l.href()
	l = d.link()
	l.archived = !d.Archived
	d.ArchivedHref = l.href()
	d.ArchivedOffered = d.wants("memories")
	d.MoreParam = strings.Join(d.Expanded, ",")
}

// moreHref is where a cut group's "more" goes: for the palette (fast), Search
// narrowed to the group's scope -- archived memories included, for theirs --
// and on the page, this page with the group's Show more opened too. "" when
// the group was not cut, or its Show more is already open: no link that
// changes nothing.
func (d searchData) moreHref(g searchGroup) string {
	if !g.More {
		return ""
	}
	if d.Fast {
		return searchLink{q: d.Query, scope: g.Scope, window: d.Window, sort: d.Sort,
			fav: d.Fav, archived: d.Archived || g.Kind == searchRetiredKind}.href()
	}
	if slices.Contains(d.Expanded, g.Kind) {
		return ""
	}
	l := d.link()
	kinds := searchGroupKinds(searchScopes)
	l.more = append(slices.Clone(d.Expanded), g.Kind)
	slices.SortFunc(l.more, func(a, b string) int { return slices.Index(kinds, a) - slices.Index(kinds, b) })
	return l.href()
}

// searchEmptyState explains a page with no results: each active restriction
// (the scope, the window, Starred only) as a chip that removes it, one link
// that removes them all, and -- when archived memories match where nothing
// live does -- a line that includes them. Every link changes the search.
func (s *Service) searchEmptyState(ctx context.Context, d *searchData, rd searchRead) error {
	all := d.link()
	all.scope, all.window, all.fav = "all", "all", false
	if d.Scope != "all" {
		l := d.link()
		l.scope = "all"
		d.Chips = append(d.Chips, searchChip{Label: searchScopeLabel(d.Scope), Href: l.href(), Accent: searchAccents[d.Scope]})
	}
	if d.Window != "all" {
		l := d.link()
		l.window = "all"
		d.Chips = append(d.Chips, searchChip{Label: "Updated in the " + d.WindowLabel, Href: l.href()})
	}
	if d.Fav {
		l := d.link()
		l.fav = false
		d.Chips = append(d.Chips, searchChip{Label: "Starred only", Href: l.href()})
	}
	if len(d.Chips) > 1 {
		d.ClearHref = all.href()
	}
	if d.Archived || !d.wants("memories") || rd.MemText == "" {
		return nil
	}
	searchCtx, _ := s.searchReach(ctx)
	limit := d.limitFor(searchRetiredKind, searchPageLimit)
	retired, err := store.SearchRetiredMemories(searchCtx, s.db(ctx), rd.MemText, rd.filter(*d), false, limit+1)
	if err != nil {
		return err
	}
	retired = rd.keepRetired(retired)
	switch n := len(retired); {
	case n > limit:
		d.RetiredHint = fmt.Sprintf("%d+ archived or superseded memories match.", limit)
	case n > 1:
		d.RetiredHint = fmt.Sprintf("%d archived or superseded memories match.", n)
	case n == 1:
		d.RetiredHint = "1 archived or superseded memory matches."
	}
	return nil
}

// searchReach is the context the knowledge reads run under, and the projects
// their answers must still drop. The fused search reads the main handle and
// filters it by the request's View, which hides every locked project. A
// browser's console unlock opens some (it is a console cookie, never part of
// the View), so for that browser the reads run with no View, and their hits
// are filtered by exactly what this request's handle hides: inside the fused
// search, before each kind's cap (retrieve.SearchInput.Exclude), so a locked
// project's matches no longer take a kind's slots. They can still fill the
// candidate legs' depth: at least 60 per kind on the page, the cap itself in
// the palette (see Exclude). The retired memories need no list: they read the
// request's handle, where the hidden projects do not exist.
func (s *Service) searchReach(ctx context.Context) (context.Context, []string) {
	if rc := reachOf(ctx); rc != nil && len(rc.unlocked) > 0 && s.cfg.Views != nil {
		return access.WithView(ctx, access.View{}), s.cfg.Views.Hidden(rc.open)
	}
	return ctx, nil
}

// keepRetired keeps the retired memories a kind or a tag filter allows: the
// retired lookup has neither, and its few rows are filtered here.
func (rd searchRead) keepRetired(hits []store.RetiredMemoryHit) []store.RetiredMemoryHit {
	if rd.Kind == "" && rd.Tag == "" {
		return hits
	}
	return slices.DeleteFunc(hits, func(h store.RetiredMemoryHit) bool {
		if rd.Kind != "" && string(h.Memory.Kind) != rd.Kind {
			return true
		}
		return rd.Tag != "" && !slices.ContainsFunc(h.Memory.Tags, func(t string) bool { return strings.EqualFold(t, rd.Tag) })
	})
}

// searchGroups runs each in-scope entity query under the reading rd and
// returns the non-empty groups in display order. Each kind is fetched one past
// its cap, and cut there. A kind searches by the words rd leaves it, inside
// rd's filters; a kind with neither words nor a filter of its own is skipped.
func (s *Service) searchGroups(ctx context.Context, data searchData, rd searchRead, limit int) ([]searchGroup, error) {
	var groups []searchGroup
	add := func(kind, label, scope string, rows []searchRow, shown int) {
		if len(rows) == 0 {
			return
		}
		g := searchGroup{Kind: kind, Label: label, Scope: scope, Accent: searchAccents[kind], Retired: kind == searchRetiredKind}
		if len(rows) > shown {
			rows, g.More = rows[:shown], true
		}
		g.Rows, g.Count = rows, len(rows)
		groups = append(groups, g)
	}
	filter := rd.filter(data)
	searchCtx, hidden := s.searchReach(ctx)

	// Memories + notes: each kind ranked and capped on its own so neither
	// crowds the other out of its count. They are one retrieval, unless a kind
	// filter gives the memories words and a filter the notes do not share.
	memLimit, noteLimit := data.limitFor("memories", limit), data.limitFor("notes", limit)
	knowledge := func(scope, query, memKind string) ([]searchRow, error) {
		if query == "" && memKind == "" && rd.Tag == "" && rd.Project == "" {
			return nil, nil
		}
		hits, err := s.cfg.Retrieve.Search(searchCtx, retrieve.SearchInput{
			Query: query, Scope: scope, Semantic: !data.Fast, Since: data.Since,
			PerKind: map[string]int{core.ItemKindMemory: memLimit + 1, core.ItemKindNote: noteLimit + 1},
			Starred: data.starred(), Exclude: hidden,
			Projects: filter.Projects, MemKind: memKind, Tag: rd.Tag,
		})
		if err != nil {
			return nil, err
		}
		rows := make([]searchRow, 0, len(hits))
		for _, h := range hits {
			// A belt: Exclude already left the hidden projects out, before
			// the cap.
			if slices.Contains(hidden, h.Project) {
				continue
			}
			rows = append(rows, hitRow(h))
		}
		return rows, nil
	}
	var mems, notes []searchRow
	if s.cfg.Retrieve != nil {
		var err error
		switch wantMems, wantNotes := data.wants("memories"), data.wants("notes"); {
		case rd.Kind == "" && wantMems && wantNotes:
			var both []searchRow
			if both, err = knowledge("all", rd.Text, ""); err != nil {
				return nil, err
			}
			for _, row := range both {
				if row.Kind == core.ItemKindNote {
					notes = append(notes, row)
				} else {
					mems = append(mems, row)
				}
			}
		default:
			if wantMems {
				if mems, err = knowledge("memories", rd.MemText, rd.Kind); err != nil {
					return nil, err
				}
			}
			if wantNotes {
				if notes, err = knowledge("notes", rd.Text, ""); err != nil {
					return nil, err
				}
			}
		}
	}
	add("memories", "Memories", "memories", mems, memLimit)

	// Superseded and archived memories: by exact name or id on every search,
	// by text too with Include archived. The request's handle leaves out what
	// it may not read.
	if data.wants("memories") && rd.MemText != "" {
		retiredLimit := data.limitFor(searchRetiredKind, limit)
		retired, err := store.SearchRetiredMemories(searchCtx, s.db(ctx), rd.MemText, filter, !data.Archived, retiredLimit+1)
		if err != nil {
			return nil, err
		}
		rows, err := s.retiredRows(ctx, rd.keepRetired(retired))
		if err != nil {
			return nil, err
		}
		add(searchRetiredKind, "Archived & superseded", "memories", rows, retiredLimit)
	}
	add("notes", "Notes", "notes", notes, noteLimit)

	if data.wants("tasks") && rd.searches() {
		taskLimit := data.limitFor("tasks", limit)
		read := taskLimit + 1
		if data.Fast {
			read = max(read, searchFastTasks)
		}
		tasks, err := store.SearchTasksFiltered(ctx, s.db(ctx), rd.Text, filter, read)
		if err != nil {
			return nil, err
		}
		// The palette's five are for going somewhere now: of the best matches,
		// the ones still open come before the closed. Search keeps the store's
		// order.
		if data.Fast {
			place := func(t core.Task) int {
				switch {
				case t.Favorite: // starred first, as in every group
					return 0
				case !t.Status.Closed():
					return 1
				}
				return 2
			}
			slices.SortStableFunc(tasks, func(a, b core.Task) int { return place(a) - place(b) })
			tasks = tasks[:min(len(tasks), taskLimit+1)]
		}
		rows := make([]searchRow, 0, len(tasks))
		ids := make([]string, len(tasks))
		for i, t := range tasks {
			ids[i] = t.ID
		}
		stamps := s.stampsByID(ctx, core.ItemKindTask, ids)
		// A hit says its state in the console's words (taskwords.go), never
		// the stored status: "open" is a ready step and a blocked one alike.
		words, err := s.wordTasks(ctx, tasks, time.Now())
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			row := searchRow{
				Kind: "task", ID: t.ID, Title: t.Title, Project: t.ProjectSlug,
				Age: ago(t.UpdatedAt), Href: "/console/tasks/" + t.ID,
				Description: words[t.ID].Text, Updated: t.UpdatedAt,
				Favorite: t.Favorite, Account: t.Account, Lexical: true, Peek: true,
				MayContain: core.StampsShown(stamps[t.ID], t.ProjectSlug),
			}
			rd.mark(&row, t.ID, "")
			rows = append(rows, row)
		}
		add("tasks", "Tasks", "tasks", rows, taskLimit)
	}

	if data.wants("plans") && rd.searches() {
		planLimit := data.limitFor("plans", limit)
		plans, err := store.SearchPlansFiltered(ctx, s.db(ctx), rd.Text, filter, planLimit+1)
		if err != nil {
			return nil, err
		}
		rows := make([]searchRow, 0, len(plans))
		for _, p := range plans {
			row := searchRow{
				Kind: "plan", ID: p.Slug, Title: p.Title, Project: p.Project,
				Identifier: p.Slug,
				Age:        ago(p.Updated), Updated: p.Updated, Href: planHref(p.Project, p.Slug),
				Favorite: p.Favorite, Account: p.Account, Lexical: true, Peek: true,
			}
			rd.mark(&row, "", p.Slug)
			rows = append(rows, row)
		}
		add("plans", "Plans", "plans", rows, planLimit)
	}

	// Trials belong to the research feature: while it is off the scope is not
	// even in the accepted enum, and ?scope=all must not reach past it either.
	if data.TrialsScope && data.wants("trials") && rd.searches() {
		trialLimit := data.limitFor("trials", limit)
		trials, err := store.SearchTrialsFiltered(ctx, s.db(ctx), rd.Text, filter, trialLimit+1)
		if err != nil {
			return nil, err
		}
		rows := make([]searchRow, 0, len(trials))
		for _, tr := range trials {
			desc := "lab " + tr.Lab
			if tr.Outcome != "" {
				desc += " · " + string(tr.Outcome)
			}
			row := searchRow{
				Kind: "trial", ID: tr.ID, Title: tr.Title, Project: tr.ProjectSlug,
				Age: ago(tr.CreatedAt), Href: "/console/trials/" + tr.ID,
				Description: desc, Updated: tr.CreatedAt,
				Favorite: tr.Favorite, Account: tr.Account, Lexical: true, Peek: true,
			}
			rd.mark(&row, tr.ID, "")
			rows = append(rows, row)
		}
		add("trials", "Trials", "trials", rows, trialLimit)
	}

	if data.wants("projects") && rd.searches() {
		projectLimit := data.limitFor("projects", limit)
		// A project filter with words left is no search for projects: the chip
		// already names the project. With none it lists that project.
		var projects []core.Project
		if rd.Project == "" || rd.Text == "" {
			var err error
			if projects, err = store.SearchProjectsFiltered(ctx, s.db(ctx), rd.Text, filter, projectLimit+1); err != nil {
				return nil, err
			}
		}
		rows := make([]searchRow, 0, len(projects))
		for _, p := range projects {
			row := searchRow{
				Kind: "project", ID: p.Slug, Title: p.Slug, Project: p.Slug, Age: ago(p.UpdatedAt),
				Identifier: p.Slug,
				Href:       "/console/projects/" + p.Slug, Description: p.Name,
				Updated: p.UpdatedAt, Favorite: p.Favorite, Lexical: true, Peek: true,
			}
			rd.mark(&row, "", p.Slug)
			if rd.Project == p.Slug {
				row.MatchKind = store.IdentifierMatchExactIdentifier
			}
			rows = append(rows, row)
		}
		add("projects", "Projects", "projects", rows, projectLimit)
	}

	if data.wants("sessions") && rd.searches() {
		sessionLimit := data.limitFor("sessions", limit)
		sessions, err := store.SearchSessionsFiltered(ctx, s.db(ctx), rd.Text, filter, sessionLimit+1)
		if err != nil {
			return nil, err
		}
		rows := make([]searchRow, 0, len(sessions))
		ids := make([]string, len(sessions))
		for i, sess := range sessions {
			ids[i] = sess.ID
		}
		stamps := s.stampsByID(ctx, core.ItemKindSession, ids)
		words := store.SearchWords(rd.Text)
		var unlined []string // found by the words, with no line of findings to show
		for _, sess := range sessions {
			row := searchRow{
				Kind: "session", ID: sess.ID, Title: sess.Name, Project: sess.ProjectSlug,
				Age: ago(sess.UpdatedAt), Href: "/console/sessions/" + sess.ID,
				Description: string(sess.Status), Updated: sess.UpdatedAt,
				Favorite: sess.Favorite, Account: sess.Account, Lexical: true, Peek: true,
				MayContain: core.StampsShown(stamps[sess.ID], sess.ProjectSlug),
			}
			rd.mark(&row, sess.ID, sess.Name)
			// The line of its findings that holds the words: why this session
			// is here, where the row would only say "completed".
			if line := matchedLine(sess.Findings, words); line != "" {
				row.SnippetHTML = highlightSnippet(line)
			} else if len(words) > 0 && row.MatchKind == "" {
				unlined = append(unlined, sess.ID)
			}
			rows = append(rows, row)
		}
		// A session the index found through a stem ("deploys" for "deploy")
		// has no line that holds the word as typed: the index's own snippet
		// says why it is here, unless it is the name the row already shows.
		// A failed read costs those rows their text, never the results.
		if len(unlined) > 0 {
			hits, serr := store.FTSSearchSnippetsWithin(ctx, s.db(ctx), rd.Text, unlined)
			if serr != nil {
				s.logger.Warn("console: session search snippets", "error", serr)
			}
			stemmed := make(map[string]string, len(hits))
			for _, h := range hits {
				stemmed[h.ItemID] = h.Snippet
			}
			unmark := strings.NewReplacer(store.SnippetStartMark, "", store.SnippetEndMark, "")
			for i := range rows {
				snippet := stemmed[rows[i].ID]
				if snippet == "" || rows[i].SnippetHTML != "" || unmark.Replace(snippet) == rows[i].Title {
					continue
				}
				rows[i].SnippetHTML = highlightSnippet(snippet)
			}
		}
		add("sessions", "Sessions", "sessions", rows, sessionLimit)
	}

	promoteIdentifierGroups(groups)
	return groups, nil
}

// mark sets how the words name a structured row itself: its id (whole, its
// start, or its end: the short id a row prints), or its whole name or slug.
// Only such a reference is a MatchKind, so only it wears the identifier badge
// and ranks first; a name that merely holds the words is the store's order to
// decide. A row a filter listed with no words is Listed.
func (rd searchRead) mark(row *searchRow, id, name string) {
	if rd.Text == "" {
		row.Listed, row.Lexical = true, false
		return
	}
	if id != "" {
		if row.MatchKind = store.IDIdentifierMatch(rd.Text, id); row.MatchKind != "" {
			row.MatchedID = id
			return
		}
	}
	if name != "" && store.NaturalIdentifierMatch(rd.Text, name) == store.IdentifierMatchExactIdentifier {
		row.MatchKind = store.IdentifierMatchExactIdentifier
	}
}

// searchLineMax is how many characters of a matched line a session row shows.
const searchLineMax = 180

// matchedLine returns the line of text that holds the most of words (the
// first of them on a tie), with every occurrence wrapped in the snippet marks
// highlightSnippet turns into <mark>, or "" when no line holds any. It is raw
// item text: the caller escapes it. A long line is cut to a window around its
// first occurrence. The words match as typed, in any case: a row found only
// through a stem ("deploys" for "deploy") has no such line, and the caller
// asks the index for its snippet instead.
func matchedLine(text string, words []string) string {
	if len(words) == 0 || strings.TrimSpace(text) == "" {
		return ""
	}
	best, bestCount := "", 0
	for line := range strings.Lines(text) {
		lower := strings.ToLower(line)
		count := 0
		for _, w := range words {
			if strings.Contains(lower, w) {
				count++
			}
		}
		if count > bestCount {
			best, bestCount = line, count
		}
	}
	if bestCount == 0 {
		return ""
	}
	// The item's own sentinels, if it has any, are not ours.
	line := strings.NewReplacer(store.SnippetStartMark, "", store.SnippetEndMark, "").Replace(best)
	line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*#>"))
	lower := strings.ToLower(line)
	if len(lower) != len(line) {
		return line // a case fold that moved the offsets: the line, unmarked
	}
	// The occurrences, in order, never overlapping.
	type span struct{ from, to int }
	var spans []span
	for at := 0; at < len(lower); {
		next, width := -1, 0
		for _, w := range words {
			if i := strings.Index(lower[at:], w); i >= 0 && (next < 0 || at+i < next || (at+i == next && len(w) > width)) {
				next, width = at+i, len(w)
			}
		}
		if next < 0 {
			break
		}
		spans = append(spans, span{next, next + width})
		at = next + width
	}
	if len(spans) == 0 {
		return ""
	}
	// A window around the first occurrence, cut on character boundaries.
	from, to := 0, len(line)
	if utf8.RuneCountInString(line) > searchLineMax {
		from = spans[0].from
		for back := 0; from > 0 && back < searchLineMax/4; back++ {
			_, size := utf8.DecodeLastRuneInString(line[:from])
			from -= size
		}
		to = from
		for n := 0; to < len(line) && n < searchLineMax; n++ {
			_, size := utf8.DecodeRuneInString(line[to:])
			to += size
		}
	}
	var b strings.Builder
	if from > 0 {
		b.WriteString("... ")
	}
	at := from
	for _, sp := range spans {
		if sp.from < from || sp.to > to {
			continue
		}
		b.WriteString(line[at:sp.from])
		b.WriteString(store.SnippetStartMark + line[sp.from:sp.to] + store.SnippetEndMark)
		at = sp.to
	}
	b.WriteString(line[at:to])
	if to < len(line) {
		b.WriteString(" ...")
	}
	return b.String()
}

// retiredRows projects retired memories into result rows, each with its
// status and, for a superseded one, the memory that replaced it when this
// request may read it.
func (s *Service) retiredRows(ctx context.Context, hits []store.RetiredMemoryHit) ([]searchRow, error) {
	if len(hits) == 0 {
		return nil, nil
	}
	ids := make([]string, len(hits))
	var successors []string
	for i, h := range hits {
		ids[i] = h.Memory.ID
		if h.Memory.SupersededBy != "" {
			successors = append(successors, h.Memory.SupersededBy)
		}
	}
	next, err := store.MemoriesByIDs(ctx, s.db(ctx), successors)
	if err != nil {
		return nil, err
	}
	stamps := s.stampsByID(ctx, core.ItemKindMemory, ids)
	rows := make([]searchRow, 0, len(hits))
	for _, h := range hits {
		m := h.Memory
		row := searchRow{
			Kind: "memory", ID: m.ID, Title: m.Name, Identifier: m.Name, Project: m.Project,
			Age: ago(m.Updated), Href: "/console/memories/" + m.ID, Description: m.Description,
			Updated: m.Updated, Favorite: m.Favorite, Account: m.Account, Peek: true,
			MayContain: core.StampsShown(stamps[m.ID], m.Project),
			Retired:    "archived",
		}
		// Only a reference to the memory is a badge; a name that holds the
		// words is a match like any other.
		if h.Match.Promoted() {
			row.MatchKind = h.Match
		}
		if m.SupersededBy != "" {
			row.Retired = "superseded"
			if succ, ok := next[m.SupersededBy]; ok {
				row.SupersededBy = &searchRef{ID: succ.ID, Name: succ.Name, Href: "/console/memories/" + succ.ID}
			}
		}
		if h.Match == store.IdentifierMatchExactID || h.Match == store.IdentifierMatchIDPrefix || h.Match == store.IdentifierMatchIDSuffix {
			row.MatchedID = m.ID
		}
		if h.Snippet != "" {
			row.SnippetHTML = highlightSnippet(h.Snippet)
		}
		row.Lexical = h.Snippet != "" || h.Match != ""
		rows = append(rows, row)
	}
	return rows, nil
}

// hitRow projects a retrieval hit into a result row: the snippet when the
// lexical leg quoted a match, the item's own description otherwise (a
// semantic-only hit has no matched term to quote). Only a reference to the
// item -- its id, the start or the end of it, its whole name or slug -- is a
// MatchKind; a name that holds the words (a name hit) is a lexical match like
// any other, and a hit a filter listed with no words is Listed.
func hitRow(h retrieve.Hit) searchRow {
	row := searchRow{
		Kind: h.Kind, ID: h.ID, Title: h.Title, Project: h.Project,
		Identifier: h.Name,
		Age:        h.Age, Description: h.Description, Updated: h.Updated,
		Favorite: h.Favorite, Account: h.Account, MayContain: h.MayContain, Peek: true,
		Listed: h.Source == "browse",
	}
	if h.IdentifierMatch.Promoted() {
		row.MatchKind = h.IdentifierMatch
	}
	if h.IdentifierMatch == store.IdentifierMatchExactID || h.IdentifierMatch == store.IdentifierMatchIDPrefix ||
		h.IdentifierMatch == store.IdentifierMatchIDSuffix {
		row.MatchedID = h.ID
	}
	if h.Similarity > 0 {
		row.Similarity = min(int(h.Similarity*100+0.5), 100)
		row.ScoreTone = similarityTone(row.Similarity)
	}
	if h.Kind == "note" {
		row.Href = "/console/notes/" + h.ID
	} else {
		row.Href = "/console/memories/" + h.ID
	}
	if h.Snippet != "" {
		row.SnippetHTML = highlightSnippet(h.Snippet)
		row.Lexical = true
	}
	if h.IdentifierMatch != "" {
		row.Lexical = true
	}
	return row
}

// promoteIdentifierGroups keeps the palette's grouped JSON shape while moving
// the group containing the strongest identifier match first. Rows within every
// group are already identifier-ranked by their store/retrieval source.
func promoteIdentifierGroups(groups []searchGroup) {
	priority := func(group searchGroup) int {
		best := store.IdentifierMatchPriority("")
		for _, row := range group.Rows {
			best = min(best, store.IdentifierMatchPriority(row.MatchKind))
		}
		return best
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return priority(groups[i]) < priority(groups[j])
	})
}

func similarityTone(score int) string {
	switch {
	case score >= 70:
		return "strong"
	case score >= 45:
		return "good"
	default:
		return "related"
	}
}

// sortSearchRows orders the unified page projection. Relevance preserves the
// grouped retrieval order -- knowledge is fused-ranked, the structured stores
// provide their own deterministic defaults -- except that starred rows float
// first (a stable partition, so fused order holds within both halves).
func sortSearchRows(rows []searchRow, sortKey string) {
	if sortKey == "relevance" {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].Favorite != rows[j].Favorite {
				return rows[i].Favorite
			}
			return store.IdentifierMatchPriority(rows[i].MatchKind) < store.IdentifierMatchPriority(rows[j].MatchKind)
		})
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch sortKey {
		case "newest":
			return a.Updated.After(b.Updated)
		case "oldest":
			return a.Updated.Before(b.Updated)
		case "project":
			ap, bp := strings.ToLower(a.Project), strings.ToLower(b.Project)
			if ap != bp {
				return ap < bp // global (empty) sorts first
			}
			if !a.Updated.Equal(b.Updated) {
				return a.Updated.After(b.Updated)
			}
			return strings.ToLower(a.Title) < strings.ToLower(b.Title)
		case "confidence":
			aScored, bScored := a.Similarity > 0, b.Similarity > 0
			if aScored != bScored {
				return aScored
			}
			if a.Similarity != b.Similarity {
				return a.Similarity > b.Similarity
			}
			if a.Lexical != b.Lexical {
				return a.Lexical
			}
			return false
		default:
			return false // validated at the HTTP boundary
		}
	})
}

type searchWindow struct {
	Key   string
	Label string
	Since time.Time
}

type searchWindowOption struct {
	Key    string
	Label  string
	Active bool
	Href   string // this page in that window (searchData.decorate)
}

func resolveSearchWindow(key string, now time.Time) searchWindow {
	switch key {
	case "24h":
		return searchWindow{Key: key, Label: "past 24 hours", Since: now.Add(-24 * time.Hour)}
	case "7d":
		return searchWindow{Key: key, Label: "past 7 days", Since: now.AddDate(0, 0, -7)}
	case "30d":
		return searchWindow{Key: key, Label: "past 30 days", Since: now.AddDate(0, 0, -30)}
	case "1y":
		return searchWindow{Key: key, Label: "past year", Since: now.AddDate(-1, 0, 0)}
	default:
		return searchWindow{Key: "all", Label: "all time"}
	}
}

func searchWindowOptions(active string) []searchWindowOption {
	labels := map[string]string{"24h": "24h", "7d": "7d", "30d": "30d", "1y": "1y", "all": "All time"}
	out := make([]searchWindowOption, 0, len(searchWindowKeys))
	for _, key := range searchWindowKeys {
		out = append(out, searchWindowOption{Key: key, Label: labels[key], Active: key == active})
	}
	return out
}

type searchSortOption struct {
	Key      string
	Label    string
	Selected bool
	Href     string // this page in that order (searchData.decorate)
}

func searchSortOptions(active string) []searchSortOption {
	labels := map[string]string{
		"relevance": "Relevance", "newest": "Newest first", "oldest": "Oldest first",
		"project": "Project", "confidence": "Confidence",
	}
	out := make([]searchSortOption, 0, len(searchSortKeys))
	for _, key := range searchSortKeys {
		out = append(out, searchSortOption{Key: key, Label: labels[key], Selected: key == active})
	}
	return out
}

// searchScope is one entry in the page's scope selector.
type searchScope struct {
	Key    string
	Label  string
	Accent string // the kind's accent (searchAccents); "" for "all"
	Active bool
	Href   string // this page in that scope (searchData.decorate)
}

// searchScopeOptions builds the ordered selector entries from the scopes the
// page offers (searchScopesFor), flagging the active one. Labels are the owning
// screens' names, except "all".
func searchScopeOptions(active string, scopes []string) []searchScope {
	// A scope requested by URL that the level does not offer still shows as the
	// active choice, in its usual place, so the selector never hides what the
	// page is searching.
	if !slices.Contains(scopes, active) {
		scopes = slices.DeleteFunc(slices.Clone(searchScopes), func(k string) bool {
			return k != active && !slices.Contains(scopes, k)
		})
	}
	out := make([]searchScope, 0, len(scopes))
	for _, k := range scopes {
		out = append(out, searchScope{Key: k, Label: searchScopeLabel(k), Accent: searchAccents[k], Active: k == active})
	}
	return out
}

// searchScopeLabel names a scope the way its screen is named, except where
// the screen is not what the scope finds: the trials scope finds trials,
// which is what its rows and its count say, and Labs is where they are kept.
func searchScopeLabel(scope string) string {
	if scope == "trials" {
		return "Trials"
	}
	if sc, ok := scopeScreen(scope); ok {
		return sc.Label
	}
	if scope == "all" {
		return "All"
	}
	return scope
}

// searchScopeNoun renders the offered kinds as lowercase prose for the page
// copy: "memories, notes, and sessions".
func searchScopeNoun(scopes []string) string {
	var kinds []string
	for _, k := range scopes {
		if k != "all" {
			kinds = append(kinds, strings.ToLower(searchScopeLabel(k)))
		}
	}
	return joinWithAnd(kinds)
}
