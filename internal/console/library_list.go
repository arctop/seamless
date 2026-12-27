package console

// The Library's one list (plan:console-next S4): memories and notes, in one
// list with one text filter (libFilter: words in any order, in the names,
// descriptions, tags and texts) and a rail beside it that narrows it
// (library_rail.go: the two halves, the kinds, the projects, the tags). It
// lives at /console/library; the two addresses it took in answer JSON as they
// did and lead here with their type and every parameter they take
// (libraryMoved).
//
// memoriesPage and notesPage read and filter the two halves and say what each
// control would show; this file puts them in the one shape
// templates/library_shared.html draws (libraryView), for the Library and for a
// project's Memories and Notes tabs, whose scope is the project (libFixed).
// Everything goes through the request's handle (s.db).

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/validate"
)

// libraryPath is the Library's address.
const libraryPath = "/console/library"

// The types the switch chooses between: ?type=, "" for both.
const (
	libTypeAll      = ""
	libTypeMemories = "memories"
	libTypeNotes    = "notes"
)

// libTypes are the switch's choices, in order.
var libTypes = []struct{ Type, Label string }{
	{libTypeAll, "All"}, {libTypeMemories, "Memories"}, {libTypeNotes, "Notes"},
}

// libraryData is the Library's payload. Its JSON is the two lists' own, each
// as its old address answers it; a type chosen leaves the other out.
type libraryData struct {
	Type     string        `json:"type"`
	Memories *memoriesData `json:"memories,omitempty"`
	Notes    *notesData    `json:"notes,omitempty"`
	// View is what the page draws, Item an item's own page (itempage.go): one
	// of them is set. HTML only.
	View *libraryView `json:"-"`
	Item *itemPage    `json:"-"`
}

// libraryView is the list as a page draws it: the head's words, the controls
// and the rows.
type libraryView struct {
	libView
	// Type is the switch's current choice, Types its links (none in a
	// project's tab, which is one type).
	Type  string
	Types []libLink
	// Count of Total are the numbers in the head: Total is every item of the
	// list's status whatever the filters. Noun is what they count.
	Count, Total int
	Noun         string
	// Inactive is the archived and superseded memories' list.
	Inactive bool
	// OneKind says the filter or each group's heading names the one kind of
	// the rows under it: a row says it again to nobody.
	OneKind bool
	// Any says the request reads at least one item, whatever its status: a
	// list with none draws the shared empty state.
	Any   bool
	Query string
	Sort  string
	// Flags are the toggles; Chips the kind or tag chips; Fold the agent
	// working copies' line. A project's tab draws them over its list; the
	// Library draws its rail instead (Rail, nil in a tab).
	Flags []libFlag
	Chips []libLink
	Fold  noteFold
	Rail  *libRail
	// Shelf is the front page's: a few things to open, while nothing narrows
	// the list (library_rail.go).
	Shelf libShelf
	List  libList
	// Fixed is a project's tab: the scope is the project, so the page draws
	// no head of its own, and no project on a row.
	Fixed string
	// From is the project a tab's came-from filter narrows it to ("" for none).
	From string
	// Bad says why a tab's list could not be read from the address.
	Bad string
	// Acts is what can be decided about the rows chosen.
	Acts libActs
	// Base is the address the filter's form asks, and Level the console level,
	// for the parts a level hides (the partial has no page around it to ask).
	Base  string
	Level level
}

// libFlag is one toggle of the head. Standard says the level it needs is
// Standard: the screen registry's surfaces table names it.
type libFlag struct {
	libLink
	Icon     string
	Standard bool
	// Lone draws the count before the label ("12 archived and superseded").
	Lone bool
}

// libList is the rows, in groups.
type libList struct {
	Groups       []libGroup
	Shown, Total int
	Noun         string
	// More is the same list with MoreN more rows ("" when every match is
	// drawn); Rest says those are all the rows left.
	More  string
	MoreN int
	Rest  bool
	Order string
}

// libGroup is one group: a local day, a kind, or the one group of an order
// that has none. Key is its element id after ml-g-.
type libGroup struct {
	Key, Label, Kind, Gloss, Note string
	// All leads to every row of the group where it shows the first ones.
	All  string
	Rows []libRow
}

// libRow is one item's row.
type libRow struct {
	ID   string
	Href string
	// Kind is a memory's kind, "" for a note.
	Kind     string
	Title    string
	Desc     string
	Favorite bool
	Account  string
	// Status is active, superseded (By names what replaced it) or archived.
	Status, By string
	// Scope names the item's project where the list holds several.
	Scope string
	When  time.Time
	// Injects is how often a memory reached agents.
	Injects int
	// Cache marks an agent working copy, Words is a note's length in words
	// ("1,180 words", "" when its file cannot be read).
	Cache      bool
	Words      string
	MayContain []core.Stamp
	// Pick is the row's value in a decision: its id and the start of its
	// content's hash as this page read it (libPick). "" offers no choosing.
	Pick string
}

// Note reports a note's row.
func (r libRow) Note() bool { return r.Kind == "" }

// libActs says what the bar over a selection offers. Zero: nothing.
type libActs struct {
	// On is set where the console can write items at all.
	On bool
	// Restore is the archived memories' list, which offers Restore alone.
	Restore bool
	// Memories says the list can hold memories: only they are archived, have
	// a kind, or are merged.
	Memories bool
	// Projects are the scopes a move may name, Kinds the kinds.
	Projects []libLink
	Kinds    []string
	// Next is the address a decision lands back on.
	Next string
}

// libPickHash is how much of a content hash a row carries: enough that no
// edit keeps it, short enough for a page of rows.
const libPickHash = 16

// libPick is an item's value in a decision's form: its id and the start of
// the hash of its file as the page read it.
func libPick(id, hash string) string {
	if hash == "" {
		return ""
	}
	return id + "." + hash[:min(len(hash), libPickHash)]
}

// rowPick is libPick for a row of the index, whose hash is blank while an
// embedding waits to be retried: the file's own then.
func (s *Service) rowPick(id, hash, path string, note bool) string {
	if s.cfg.Files == nil {
		return ""
	}
	if hash == "" && path != "" {
		if note {
			if n, err := s.cfg.Files.Store().ReadNote(path); err == nil {
				hash = n.ContentHash
			}
		} else if m, err := s.cfg.Files.Store().ReadMemory(path); err == nil {
			hash = m.ContentHash
		}
	}
	return libPick(id, hash)
}

// parseLibraryType reads ?type=. A filter only one of the two has (a kind, a
// status) chooses it, since the other half could only be empty.
func parseLibraryType(q url.Values) (string, bool) {
	switch t := q.Get("type"); t {
	case libTypeMemories, libTypeNotes:
		return t, true
	case libTypeAll:
	default:
		return "", false
	}
	for _, key := range []string{"kind", "surfaced", "status", "stale"} {
		if q.Get(key) != "" {
			return libTypeMemories, true
		}
	}
	if slices.Contains([]string{"reach", "utility"}, q.Get("sort")) {
		return libTypeMemories, true
	}
	for _, key := range []string{"plans", "caches"} {
		if q.Get(key) != "" {
			return libTypeNotes, true
		}
	}
	return libTypeAll, true
}

// libraryMoved leads from a list's old address to the Library with its type
// set, every parameter kept. JSON is answered where it always was.
func (s *Service) libraryMoved(kind string, json http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if wantsJSON(r) {
			json(w, r)
			return
		}
		q := r.URL.Query()
		q.Set("type", kind)
		http.Redirect(w, r, libraryPath+encodeQS(q), http.StatusSeeOther)
	}
}

// libraryList answers GET /console/library.
func (s *Service) libraryList(w http.ResponseWriter, r *http.Request) {
	kind, ok := parseLibraryType(r.URL.Query())
	if !ok {
		s.badRequest(w, r, "invalid type "+strconv.Quote(r.URL.Query().Get("type"))+": valid values are memories, notes (or omit)")
		return
	}
	r = s.navAhead(r)
	ctx := r.Context()
	data, err := s.libraryRead(r, kind, libFixed{}, time.Now())
	var bad *libBadQuery
	switch {
	case errors.As(err, &bad):
		s.badRequest(w, r, bad.Error())
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if !wantsJSON(r) {
		if err := s.finishLibrary(ctx, data, libFixed{}); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, "library", pageData{Title: libraryTitle(kind), Active: libraryScreenID, Data: *data})
}

// libraryTitle names the page by its type.
func libraryTitle(kind string) string {
	switch kind {
	case libTypeMemories:
		return "Memories"
	case libTypeNotes:
		return "Notes"
	}
	return "Library"
}

// libFixed is a list with its scope fixed: a project's Memories or Notes tab.
// Its links stay on Path and carry Tab, and name neither a type nor a
// project. Zero: the Library itself.
type libFixed struct {
	Project string
	Path    string
	Tab     string
	// Keep are parameters of the page around it its links keep (the came-from
	// filter), Only the items it lists (nil: all).
	Keep url.Values
	Only map[string]bool
	// Inherits adds the global memories after the project's own.
	Inherits bool
}

// libraryRead reads one state of the list: the halves its type names, and the
// view over them (none for JSON). An error of the query itself is a
// *libBadQuery, and nothing was read.
func (s *Service) libraryRead(r *http.Request, kind string, fx libFixed, now time.Time) (*libraryData, error) {
	ctx := r.Context()
	data := &libraryData{Type: kind}
	var mq, nq libQuery
	var mv memoryView
	var nv noteView
	var err error
	if kind != libTypeNotes {
		sorts := memorySortKeys
		if kind == libTypeAll {
			sorts = noteSortKeys
		}
		if mq, mv, err = parseMemoryState(r.URL.Query(), sorts); err != nil {
			return nil, &libBadQuery{err}
		}
	}
	if kind != libTypeMemories {
		if nq, nv, err = parseNoteState(r.URL.Query()); err != nil {
			return nil, &libBadQuery{err}
		}
	}
	mq.Type, nq.Type = kind, kind
	if fx.Path != "" {
		mq.fix(fx)
		nq.fix(fx)
	}
	page := !wantsJSON(r) || fx.Path != ""
	mv.page = page
	if kind != libTypeNotes {
		m, err := s.memoriesPageAt(ctx, mq, mv, now)
		if err != nil {
			return nil, err
		}
		data.Memories = &m
	}
	if kind != libTypeMemories {
		n, err := s.notesPageAt(ctx, nq, nv, now)
		if err != nil {
			return nil, err
		}
		data.Notes = &n
	}
	if !page {
		return data, nil
	}
	switch kind {
	case libTypeMemories:
		data.View = memoriesViewOf(data.Memories, mq, mv)
	case libTypeNotes:
		data.View = notesViewOf(data.Notes, nq, nv)
	default:
		data.View = allViewOf(data.Memories, data.Notes, mq, nv, now)
	}
	v := data.View
	v.Type, v.Fixed, v.Query, v.Sort = kind, fx.Project, cmp.Or(mq.Q, nq.Q), cmp.Or(mq.Sort, nq.Sort)
	v.Acts.Next, v.Base, v.Level = returnPath(r), libraryPath, s.consoleLevel(ctx).Level
	if fx.Path != "" {
		v.Base = fx.Path
		return data, nil
	}
	lq := mq
	if kind == libTypeNotes {
		lq = nq
	}
	v.Types = libTypeLinks(kind, lq, cmp.Or(mv.Tag, nv.Tag))

	// The rail counts both halves: the one the list leaves out is read for
	// that alone, and is no part of the answer.
	md, nd := data.Memories, data.Notes
	if md == nil {
		hq, hv := railMemoryQuery(nq, nv)
		m, err := s.memoriesPageAt(ctx, hq, hv, now)
		if err != nil {
			return nil, err
		}
		md, mq, mv = &m, hq, hv
	}
	if nd == nil {
		hq, hv := railNoteQuery(mq, mv)
		n, err := s.notesPageAt(ctx, hq, hv, now)
		if err != nil {
			return nil, err
		}
		nd, nq, nv = &n, hq, hv
	}
	v.Rail = railOf(v, kind, md, nd, mq, mv, nq, nv)
	v.Rail.foldTags(r.URL.Query())
	if frontPage(kind, mq, mv, nv) {
		v.Shelf = shelfOf(md.listed, nd.listed, now, s.staleDays(), v.Level >= levelStandard)
	}
	return data, nil
}

// libBadQuery is a query the list cannot read: a 400 that says what it takes.
type libBadQuery struct{ err error }

func (e *libBadQuery) Error() string { return e.err.Error() }
func (e *libBadQuery) Unwrap() error { return e.err }

// libraryTab reads the list as a project's tab draws it. A filter it cannot
// read is said in the tab, with the way back, since the page around it reads
// its own query and is sound.
func (s *Service) libraryTab(r *http.Request, kind string, fx libFixed) (*libraryView, error) {
	data, err := s.libraryRead(r, kind, fx, time.Now())
	var bad *libBadQuery
	if errors.As(err, &bad) {
		return &libraryView{Type: kind, Fixed: fx.Project, Bad: bad.Error(), libView: libView{ClearHref: libQuery{fixed: &fx}.href()}}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := s.finishLibrary(r.Context(), data, fx); err != nil {
		return nil, err
	}
	v := data.View
	if data.Memories != nil && !v.Filtered && !v.Inactive && len(data.Memories.inherited) > 0 {
		v.List.Groups = append(v.List.Groups, inheritedGroup(data.Memories.inherited))
	}
	return v, nil
}

// stampLibrary gives a tab's rows their provenance stamps, those project
// shows.
func (s *Service) stampLibrary(ctx context.Context, v *libraryView, kind, project string) {
	if v == nil {
		return
	}
	var ids []string
	for _, g := range v.List.Groups {
		for _, row := range g.Rows {
			ids = append(ids, row.ID)
		}
	}
	stamps := s.stampsByID(ctx, kind, ids)
	for gi := range v.List.Groups {
		for ri := range v.List.Groups[gi].Rows {
			row := &v.List.Groups[gi].Rows[ri]
			row.MayContain = core.StampsShown(stamps[row.ID], project)
		}
	}
}

// inheritedShown is how many of the global memories a project's tab lists.
const inheritedShown = 12

// inheritedGroup is the global memories every session of the project gets too,
// after its own: the tab's count is the project's alone. They are read here,
// and decided on the Library.
func inheritedGroup(rows []memoryRow) libGroup {
	sortMemoryRows(rows, libDefaultSort)
	g := libGroup{Key: "inherited", Label: "Inherited", Gloss: "Global memories, which every project's agents get.",
		Note: strconv.Itoa(len(rows)), All: libraryPath + "?project=" + validate.GlobalProject + "&type=" + libTypeMemories}
	for _, m := range rows[:min(len(rows), inheritedShown)] {
		row := memoryLibRow(m, "", false)
		row.Pick = ""
		g.Rows = append(g.Rows, row)
	}
	return g
}

// libTypeLinks are the switch's choices: each keeps what both halves know
// (the text, the project, the star, the tag, a shared sort).
func libTypeLinks(kind string, lq libQuery, tag string) []libLink {
	out := make([]libLink, 0, len(libTypes))
	for _, t := range libTypes {
		o := libQuery{Type: t.Type, Sort: lq.Sort, Q: lq.Q, Project: lq.Project, Fav: lq.Fav}
		if !slices.Contains(noteSortKeys, o.Sort) && t.Type != libTypeMemories {
			o.Sort = libDefaultSort
		}
		v := o.values(false)
		if tag != "" {
			v.Set("tag", tag)
		}
		out = append(out, libLink{Label: t.Label, Href: libraryPath + encodeQS(v), On: t.Type == kind, Value: t.Type})
	}
	return out
}

// memoryLibRow is a memory's row; qs is the list its link names.
func memoryLibRow(m memoryRow, qs string, scoped bool) libRow {
	r := libRow{ID: m.ID, Href: memoriesListPath + "/" + m.ID + qs, Kind: m.Kind, Title: m.Name, Desc: m.Description,
		Favorite: m.Favorite, Account: m.Account, Status: m.Status, By: m.ReplacedBy, When: m.Updated, Injects: m.Injects,
		Pick: m.hash}
	if scoped {
		r.Scope = m.ScopeLabel()
	}
	return r
}

// noteLibRow is a note's row; qs is the list its link names.
func noteLibRow(n noteRow, qs string, scoped bool) libRow {
	r := libRow{ID: n.ID, Href: notesListPath + "/" + n.ID + qs, Title: n.Title, Desc: n.Description,
		Favorite: n.Favorite, Account: n.Account, Status: "active", When: n.Updated, Cache: n.Cache, Pick: n.hash}
	if scoped {
		r.Scope = n.ScopeLabel()
	}
	return r
}

// memoriesViewOf is the memories' half as the page draws it.
func memoriesViewOf(d *memoriesData, lq libQuery, v memoryView) *libraryView {
	out := &libraryView{libView: d.libView, Count: d.ActiveCount, Total: d.Total, Noun: "active", Inactive: v.Inactive,
		OneKind: lq.Kind != "" || d.List.ByKind,
		Any:     d.Total+d.RetiredTotal > 0, Chips: d.KindChips,
		Acts: libActs{On: d.CanArchive, Memories: true, Restore: v.Inactive}}
	if v.Inactive {
		out.Count, out.Total, out.Noun = d.InactiveCount, d.RetiredTotal, "archived & superseded"
	}
	if v.Tag != "" {
		off := v
		off.Tag, off.Show = "", 0
		out.Chips = append(slices.Clone(out.Chips), libLink{Label: v.Tag, Href: memoryListHref(lq, off), On: true,
			Count: d.List.Total, Title: "Only the memories tagged " + v.Tag + ": choose it again to show every one"})
	}
	out.Flags = memoryFlags(d)
	l := d.List
	out.List = libList{Shown: l.Shown, Total: l.Total, More: l.More, MoreN: l.MoreN, Order: l.Order, Noun: nounOf(l.Total, "memory", "memories")}
	for _, g := range l.Groups {
		lg := libGroup{Key: g.Key, Label: g.Label, Kind: g.Kind, Gloss: g.Gloss, Note: g.Note}
		for _, m := range g.Rows {
			lg.Rows = append(lg.Rows, memoryLibRow(m, l.RowQS, !l.ByKind))
		}
		out.List.Groups = append(out.List.Groups, lg)
	}
	return out
}

// memoryFlags are the toggles a list of memories has: Starred, Never reached,
// and, while they hold anything, Going stale and the archived and superseded.
func memoryFlags(d *memoriesData) []libFlag {
	fav, never, stale, status := d.FavLink, d.NeverLink, d.StaleLink, d.StatusLink
	fav.Title = starredTitle(fav.On, "memory", "memories")
	never.Title = "Show only memories that have never reached an agent's context"
	if never.On {
		never.Title = "Show every memory again"
	}
	flags := []libFlag{{libLink: fav, Icon: "star"}, {libLink: never, Icon: "eye-off", Standard: true}}
	if stale.On || stale.Count > 0 {
		if stale.On {
			stale.Title = "Show every memory again"
		} else {
			stale.Title = "Show only memories going stale: " + stale.Title
		}
		flags = append(flags, libFlag{libLink: stale, Icon: "timer"})
	}
	if status.On || status.Count > 0 {
		status.Title = "Show the memories that were archived or replaced: they no longer reach agents"
		if status.On {
			status.Title = "Show the active memories again"
		}
		flags = append(flags, libFlag{libLink: status, Icon: "archive", Lone: true})
	}
	return flags
}

// starredTitle says what the Starred toggle would show.
func starredTitle(on bool, one, many string) string {
	if on {
		return "Show every " + one + " again"
	}
	return "Show only starred " + many
}

// notesViewOf is the notes' half as the page draws it.
func notesViewOf(d *notesData, _ libQuery, _ noteView) *libraryView {
	out := &libraryView{libView: d.libView, Count: d.List.Total, Total: d.Total - d.folded, Noun: nounOf(d.List.Total, "note", "notes"),
		Any: d.Total > 0, Chips: d.TagChips, Fold: d.Fold, Acts: libActs{On: true}}
	if out.Filtered {
		out.Noun = nounOf(out.Total, "note", "notes")
	}
	d.FavLink.Title = starredTitle(d.FavLink.On, "note", "notes")
	out.Flags = []libFlag{{libLink: d.FavLink, Icon: "star"}}
	l := d.List
	out.List = libList{Shown: l.Shown, Total: l.Total, More: l.More, MoreN: l.MoreN, Rest: l.Rest, Order: l.Order, Noun: nounOf(l.Total, "note", "notes")}
	for _, g := range l.Groups {
		lg := libGroup{Key: g.Key, Label: g.Label, Note: g.Note}
		for _, n := range g.Rows {
			lg.Rows = append(lg.Rows, noteLibRow(n, l.RowQS, !l.ByProject))
		}
		out.List.Groups = append(out.List.Groups, lg)
	}
	return out
}

// allViewOf is both halves in one list: the active memories and the notes,
// newest first by local day, or in the chosen order. The controls are the
// memories', which know every scope and count, with the notes' counts added.
// A row names no list: its page places it among its own kind.
func allViewOf(md *memoriesData, nd *notesData, lq libQuery, nv noteView, now time.Time) *libraryView {
	out := &libraryView{libView: md.libView, Count: md.ActiveCount + nd.List.Total, Total: md.Total + nd.Total - nd.folded,
		Noun: "memories and notes", Any: md.Total+md.RetiredTotal+nd.Total > 0, Fold: nd.Fold,
		Acts: libActs{On: md.CanArchive, Memories: true}}
	out.FavLink.Count = md.FavLink.Count + nd.FavLink.Count
	out.FavLink.Title = starredTitle(out.FavLink.On, "item", "items")
	out.Flags = []libFlag{{libLink: out.FavLink, Icon: "star"}}
	out.Filtered, out.Narrowed = md.Filtered || nd.Filtered, md.Narrowed || nd.Narrowed
	out.Projects, out.ProjectLabel = mergeProjectMenus(md.Projects, nd.Projects), md.ProjectLabel

	rows := make([]libRow, 0, len(md.listed)+len(nd.listed))
	scoped := lq.Project == ""
	for _, m := range md.listed {
		rows = append(rows, memoryLibRow(m, "", scoped))
	}
	for _, n := range nd.listed {
		rows = append(rows, noteLibRow(n, "", scoped))
	}
	slices.SortStableFunc(rows, func(a, b libRow) int {
		switch lq.Sort {
		case "name":
			return cmp.Or(cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.ID, b.ID))
		case "favorites":
			if a.Favorite != b.Favorite {
				if a.Favorite {
					return -1
				}
				return 1
			}
		}
		return cmp.Or(b.When.Compare(a.When), cmp.Compare(b.ID, a.ID))
	})
	order := noteOrders[lq.Sort]
	l := libList{Total: len(rows), Noun: nounOf(len(rows), "item", "items"), Order: strings.ToUpper(order[:1]) + order[1:]}
	shown := rows
	if size := nv.size(); len(rows) > size {
		shown = rows[:size]
		left := len(rows) - size
		q := lq.values(false)
		carryNoteValues(q, nv)
		q.Set("show", strconv.Itoa(size+notePageSize))
		l.More, l.MoreN, l.Rest = libraryPath+encodeQS(q), min(notePageSize, left), left <= notePageSize
	}
	l.Shown = len(shown)
	var counts [len(memoryDays)]int
	for _, r := range rows {
		counts[memoryDay(r.When, now)]++
	}
	for _, r := range shown {
		key, label, note := "all", l.Order, strconv.Itoa(len(rows))
		if lq.Sort == libDefaultSort {
			day := memoryDay(r.When, now)
			key, label, note = memoryDays[day].key, memoryDays[day].label, strconv.Itoa(counts[day])+" changed"
		}
		if n := len(l.Groups); n == 0 || l.Groups[n-1].Key != key {
			l.Groups = append(l.Groups, libGroup{Key: key, Label: label, Note: note})
		}
		g := &l.Groups[len(l.Groups)-1]
		g.Rows = append(g.Rows, r)
	}
	out.List = l
	return out
}

// mergeProjectMenus adds the notes' counts to the memories' Project menu, in
// its order: every project first, then the scopes as sortScopes has them.
func mergeProjectMenus(a, b []libLink) []libLink {
	out := slices.Clone(a)
	for _, l := range b {
		if i := slices.IndexFunc(out, func(o libLink) bool { return o.Value == l.Value }); i >= 0 {
			out[i].Count += l.Count
			continue
		}
		out = append(out, l)
	}
	if len(out) > 1 {
		slices.SortStableFunc(out[1:], func(x, y libLink) int {
			if g := validate.GlobalProject; (x.Value == g) != (y.Value == g) {
				if x.Value == g {
					return -1
				}
				return 1
			}
			return cmp.Compare(x.Value, y.Value)
		})
	}
	return out
}

// topTags are the noteChipLimit tags most items carry, most first, and chosen
// after them when it is not among them.
func topTags(counts map[string]int, chosen string) []string {
	tags := make([]string, 0, len(counts))
	for t := range counts {
		tags = append(tags, t)
	}
	slices.SortFunc(tags, func(a, b string) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b)) })
	if len(tags) > noteChipLimit {
		tags = tags[:noteChipLimit]
	}
	if chosen != "" && !slices.Contains(tags, chosen) {
		tags = append(tags, chosen)
	}
	return tags
}

// finishLibrary completes what a page draws beyond the lists' own reads: the
// switcher, each note row's length, each row's value in a decision, and the
// decisions' own choices. JSON never asks for it.
func (s *Service) finishLibrary(ctx context.Context, data *libraryData, fx libFixed) error {
	v := data.View
	if fx.Path == "" {
		scope, err := s.projectSwitcher(ctx, v.Projects)
		if err != nil {
			return err
		}
		v.Scope = scope
	}
	s.fillLibNotes(v, data.Notes)
	if s.cfg.Files == nil {
		v.Acts = libActs{}
	}
	if !v.Acts.On {
		for gi := range v.List.Groups {
			for ri := range v.List.Groups[gi].Rows {
				v.List.Groups[gi].Rows[ri].Pick = ""
			}
		}
		return nil
	}
	paths := map[string]string{}
	if data.Memories != nil {
		for _, m := range data.Memories.listed {
			paths[m.ID] = m.FilePath
		}
	}
	if data.Notes != nil {
		for _, n := range data.Notes.listed {
			paths[n.ID] = n.file
		}
	}
	for gi := range v.List.Groups {
		for ri := range v.List.Groups[gi].Rows {
			r := &v.List.Groups[gi].Rows[ri]
			r.Pick = s.rowPick(r.ID, r.Pick, paths[r.ID], r.Note())
		}
	}
	if !v.Acts.Restore {
		targets, err := s.moveTargets(ctx)
		if err != nil {
			return err
		}
		v.Acts.Projects = targets
	}
	if v.Acts.Memories {
		for _, k := range core.MemoryKinds {
			v.Acts.Kinds = append(v.Acts.Kinds, string(k))
		}
	}
	return nil
}

// fillLibNotes gives the note rows the page draws their length in words, read
// from their files: the rows drawn, never the matches.
func (s *Service) fillLibNotes(v *libraryView, nd *notesData) {
	if nd == nil {
		return
	}
	files := make(map[string]string, len(nd.listed))
	for _, n := range nd.listed {
		files[n.ID] = n.file
	}
	for gi := range v.List.Groups {
		for ri := range v.List.Groups[gi].Rows {
			if r := &v.List.Groups[gi].Rows[ri]; r.Note() {
				r.Words = noteRow{Words: s.noteWords(files[r.ID])}.WordsLabel()
			}
		}
	}
}
