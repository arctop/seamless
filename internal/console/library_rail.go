package console

// The Library's rail and its front page (templates/library_shared.html's
// library-rail and library-shelf).
//
// The rail is the left column that narrows the list: the two halves with what
// each holds, the memories by kind, the notes' plan narratives and folded
// working copies, the toggles, the busiest projects and the tags. It adds no
// filter of its own: every row is a choice the list already had (the type
// switch, the kind and tag chips, the toggles, the Project menu) with the
// count that choice would show, read from the two halves the request read.
// The half the list leaves out is read for those counts alone, under the
// filters both halves know (the text, the project, the star, the tag).
//
// The shelves stand over the list while nothing narrows it: a few things to
// open, picked from the rows the list already holds (the index, the
// retrieval stats), with no read of their own. What was written today is not
// one of them: the list under them opens with it.

import (
	"cmp"
	"net/url"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/validate"
)

// How much of each group the rail draws, so the whole rail stands in a
// window of ordinary height. A project past the first ones is found with the
// switcher over them. A tag past the first ones is drawn when the group is
// opened (railTagsParam), up to railTags of them with a field that finds one;
// the list's filter finds any.
const (
	railProjects  = 6
	railTagsShown = 6
	railTags      = 60
)

// railTagsParam opens the rail's tags. No other link carries it, so the
// group folds again with the next choice.
const railTagsParam = "alltags"

// libRail is the rail. Each link's Count is what choosing it would show.
type libRail struct {
	// All, Memories and Notes are the collections; a kind chosen leaves
	// Memories current for a reader and marks the kind.
	All, Memories, Notes libLink
	// Kinds are the memory kinds that hold a match, in core's order.
	Kinds []libLink
	// Plans is the notes that belong to a plan, Fold the working copies' line.
	Plans libLink
	Fold  noteFold
	// Projects are the busiest scopes, the chosen one always; ProjectCount is
	// how many hold a match.
	Projects     []libLink
	ProjectCount int
	// Tags are the tags most items in view carry, most first, the chosen one
	// always: the first railTagsShown, or the group opened (TagsOpen).
	// TagsRest is how many more opening it would list, TagsHref the page with
	// the group the other way.
	Tags     []libLink
	TagsRest int
	TagsOpen bool
	TagsHref string
	// Bare is a Library that holds nothing at all: the page says so and
	// draws no rail. A half or a project that holds nothing keeps the rail,
	// which is the way out of it.
	Bare bool
}

// railMemoryQuery is the memories as the rail counts them beside a list of
// notes: the filters both halves know.
func railMemoryQuery(nq libQuery, nv noteView) (libQuery, memoryView) {
	return libQuery{Sort: nq.Sort, Q: nq.Q, Project: nq.Project, Fav: nq.Fav, Type: libTypeMemories},
		memoryView{Tag: nv.Tag, page: true}
}

// railNoteQuery is the notes as the rail counts them beside a list of
// memories.
func railNoteQuery(mq libQuery, mv memoryView) (libQuery, noteView) {
	q := libQuery{Sort: mq.Sort, Q: mq.Q, Project: mq.Project, Fav: mq.Fav, Type: libTypeNotes}
	if !slices.Contains(noteSortKeys, q.Sort) {
		q.Sort = libDefaultSort
	}
	return q, noteView{Tag: mv.Tag}
}

// railOf builds the rail for the list v of type kind, and the list's toggles,
// which the rail draws. md and nd are the two halves as read: the list's own,
// and the other for its counts.
func railOf(v *libraryView, kind string, md *memoriesData, nd *notesData, mq libQuery, mv memoryView, nq libQuery, nv noteView) *libRail {
	rail := &libRail{Fold: nd.Fold, Bare: md.Total+md.RetiredTotal+nd.Total == 0}
	for _, t := range v.Types {
		t.Title = ""
		switch t.Value {
		case libTypeAll:
			t.Label, t.Count = "Everything", md.held+nd.held
			rail.All = t
		case libTypeMemories:
			t.Count = md.held
			rail.Memories = t
		case libTypeNotes:
			t.Count = nd.held
			rail.Notes = t
		}
	}
	// Among the memories the head row is All kinds: it keeps what narrows
	// them (going stale, never reached, archived) and counts under it.
	if kind == libTypeMemories && len(md.KindChips) > 0 {
		all := md.KindChips[0]
		rail.Memories.Href, rail.Memories.Count, rail.Memories.On = all.Href, all.Count, all.On
	}
	if len(md.KindChips) > 1 {
		rail.Kinds = md.KindChips[1:]
	}
	rail.Plans = nd.planLink
	if kind == libTypeNotes {
		rail.Notes.On = !nv.Plans
		rail.Notes.Href = noteListHref(nq, noteView{Tag: nv.Tag, Caches: nv.Caches})
		// With the working copies shown the row leads to them too.
		rail.Notes.Count = nd.heldDrawn
	}

	// The toggles: Starred over what the list shows, then what only a memory
	// has (never reached, going stale, archived and superseded), each leading
	// to the memories it keeps.
	fav := v.FavLink
	fav.Title = starredTitle(fav.On, "item", "items")
	v.Flags = []libFlag{{libLink: fav, Icon: "star"}}
	for _, f := range memoryFlags(md) {
		if f.Icon == "star" {
			continue
		}
		// In a column every toggle reads the same way: its words, then its
		// count at the row's end.
		if f.Lone {
			f.Lone, f.Label = false, "Archived and superseded"
		}
		v.Flags = append(v.Flags, f)
	}

	rail.Projects, rail.ProjectCount = railProjectsOf(v.Projects)
	rail.Tags = railTagsOf(kind, v.Count, md, nd, mq, mv, nq, nv)
	return rail
}

// foldTags draws the tags folded to the first ones or, on the address that
// opens them, whole. q is the request's query.
func (rail *libRail) foldTags(q url.Values) {
	rail.TagsOpen = q.Get(railTagsParam) == "1"
	other := url.Values{}
	for k, vs := range q {
		if k != railTagsParam {
			other[k] = vs
		}
	}
	if !rail.TagsOpen {
		other.Set(railTagsParam, "1")
		if few(railTagsShown, len(rail.Tags)) < len(rail.Tags) {
			rail.TagsRest = len(rail.Tags) - railTagsShown
			rail.Tags = rail.Tags[:railTagsShown]
		}
	}
	rail.TagsHref = libraryPath + encodeQS(other)
}

// railProjectsOf picks the rail's projects from the Project menu (its first
// entry is All projects): the ones that hold most, the chosen one first. The
// chosen one leads back to every project.
func railProjectsOf(menu []libLink) ([]libLink, int) {
	if len(menu) < 2 {
		return nil, 0
	}
	all, scopes := menu[0], slices.Clone(menu[1:])
	slices.SortStableFunc(scopes, func(a, b libLink) int {
		if a.On != b.On {
			if a.On {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Label, b.Label))
	})
	n := len(scopes)
	scopes = scopes[:min(n, railProjects)]
	for i := range scopes {
		if scopes[i].On {
			scopes[i].Href, scopes[i].Title = all.Href, "Show every project again"
		}
	}
	return scopes, n
}

// railTagsOf lists the tags of what the list shows, each with what choosing
// it would show. A tag chosen leads back to every tag; one the rail would
// not list (a tag software stamps, asked for in the address) counts the
// shown rows the list holds.
func railTagsOf(kind string, shown int, md *memoriesData, nd *notesData, mq libQuery, mv memoryView, nq libQuery, nv noteView) []libLink {
	counts := map[string]int{}
	chosen := cmp.Or(mv.Tag, nv.Tag)
	if kind != libTypeNotes {
		for t, n := range md.tagCounts {
			counts[t] += n
		}
	}
	if kind != libTypeMemories {
		for t, n := range nd.tagCounts {
			counts[t] += n
		}
	}
	href := func(tag string) string {
		switch kind {
		case libTypeMemories:
			return memoryListHref(mq, memoryView{Inactive: mv.Inactive, Stale: mv.Stale, Tag: tag})
		case libTypeNotes:
			return noteListHref(nq, noteView{Tag: tag, Caches: nv.Caches})
		}
		q := mq.values(false)
		carryNoteValues(q, noteView{Tag: tag})
		return libraryPath + encodeQS(q)
	}
	tags := make([]string, 0, len(counts))
	for t := range counts {
		tags = append(tags, t)
	}
	slices.SortFunc(tags, func(a, b string) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b)) })
	tags = tags[:min(len(tags), railTags)]
	if chosen != "" && !slices.Contains(tags, chosen) {
		tags = append([]string{chosen}, tags...)
		if _, counted := counts[chosen]; !counted {
			counts[chosen] = shown
		}
	}
	out := make([]libLink, 0, len(tags))
	for _, t := range tags {
		l := libLink{Label: t, Href: href(t), Count: counts[t], Value: t}
		if t == chosen {
			l.On, l.Href, l.Title = true, href(""), "Show every tag again"
		}
		out = append(out, l)
	}
	// The chosen tag leads, so it is in sight whatever its count.
	slices.SortStableFunc(out, func(a, b libLink) int {
		if a.On == b.On {
			return 0
		}
		if a.On {
			return -1
		}
		return 1
	})
	return out
}

// libShelf is the front page's shelf: a few things worth opening, each a card
// that says why it is there, and where the rest of each kind of reason are.
type libShelf struct {
	Cards []libCard
	Doors []libDoor
}

// libDoor leads to the whole list a reason's cards are the head of.
type libDoor struct{ Href, Label, Gloss string }

// libCard is one thing on the shelf.
type libCard struct {
	Href, Title string
	// Reason keys why it is here (asked, stale, starred); Why says it.
	Reason, Why string
	// Kind is a memory's kind, "" for a note.
	Kind string
	// Scope is where it lives, and Reach how often it reached an agent.
	Scope string
	Reach int
}

// shelfCards is how many cards the shelf holds.
const shelfCards = 4

// shelfOf picks the front page's shelf from the rows the list holds: the
// memories agents asked for most lately, the memories going stale, and the
// starred, taken in turn so that each reason with something to show has a
// card before any has two. asked says the level shows the Asked for sort,
// whose first rows that reason's are (the surfaces table's "the Reach and
// Asked for sorts").
func shelfOf(mems []memoryRow, notes []noteRow, now time.Time, staleDays int, asked bool) libShelf {
	var shelf libShelf
	card := func(m memoryRow, reason, why string) libCard {
		return libCard{Href: memoriesListPath + "/" + m.ID, Title: cmp.Or(m.Description, m.Name),
			Reason: reason, Why: why, Kind: m.Kind, Scope: m.ScopeLabel(), Reach: m.Injects}
	}
	var picks [][]libCard

	// Asked for: the decayed score recall, prompt matches and reads feed.
	var wanted []memoryRow
	if asked {
		wanted = slices.DeleteFunc(slices.Clone(mems), func(m memoryRow) bool { return m.Utility <= 0 })
	}
	slices.SortStableFunc(wanted, func(a, b memoryRow) int {
		return cmp.Or(cmp.Compare(b.Utility, a.Utility), cmp.Compare(b.Injects, a.Injects), cmp.Compare(a.Name, b.Name))
	})
	if len(wanted) > 0 {
		var cards []libCard
		for _, m := range wanted[:min(len(wanted), shelfCards)] {
			cards = append(cards, card(m, "asked", "Asked for lately"))
		}
		picks = append(picks, cards)
		shelf.Doors = append(shelf.Doors, libDoor{Href: libraryPath + "?sort=utility&type=" + libTypeMemories, Label: "Most asked for",
			Gloss: "The memories agents looked up most: by recall, a matching prompt or a read."})
	}

	// Going stale: quiet the longest first.
	stale := slices.DeleteFunc(slices.Clone(mems), func(m memoryRow) bool { return !m.quiet })
	slices.SortStableFunc(stale, func(a, b memoryRow) int { return cmp.Or(a.seen.Compare(b.seen), cmp.Compare(a.Name, b.Name)) })
	if len(stale) > 0 {
		var cards []libCard
		for _, m := range stale[:min(len(stale), shelfCards)] {
			cards = append(cards, card(m, "stale", "Quiet for "+plural(int(now.Sub(m.seen).Hours()/24), "day", "days")))
		}
		picks = append(picks, cards)
		shelf.Doors = append(shelf.Doors, libDoor{Href: libraryPath + "?stale=1", Label: groupDigits(len(stale)) + " going stale",
			Gloss: "Not updated, not read and reaching no agent for " + plural(staleDays, "day", "days") + "."})
	}

	// Starred: the newest changes first.
	type star struct {
		libCard
		at time.Time
	}
	var stars []star
	for _, m := range mems {
		if m.Favorite {
			stars = append(stars, star{card(m, "starred", "Starred"), m.Updated})
		}
	}
	for _, n := range notes {
		if n.Favorite {
			stars = append(stars, star{libCard{Href: notesListPath + "/" + n.ID, Title: shownTitle(n.Title), Reason: "starred", Why: "Starred", Scope: n.ScopeLabel()}, n.Updated})
		}
	}
	slices.SortStableFunc(stars, func(a, b star) int { return b.at.Compare(a.at) })
	if len(stars) > 0 {
		var cards []libCard
		for _, st := range stars[:min(len(stars), shelfCards)] {
			cards = append(cards, st.libCard)
		}
		picks = append(picks, cards)
		shelf.Doors = append(shelf.Doors, libDoor{Href: libraryPath + "?fav=1", Label: groupDigits(len(stars)) + " starred", Gloss: "What you starred."})
	}

	// In turn, one of each reason; what two reasons name is one card.
	on := map[string]bool{}
	for i := range shelfCards {
		for _, cards := range picks {
			if i < len(cards) && !on[cards[i].Href] && len(shelf.Cards) < shelfCards {
				on[cards[i].Href] = true
				shelf.Cards = append(shelf.Cards, cards[i])
			}
		}
	}
	return shelf
}

// frontPage reports the Library with nothing narrowing it: both halves, every
// project, no text, no tag, the default order and the first rows.
func frontPage(kind string, mq libQuery, mv memoryView, nv noteView) bool {
	return kind == libTypeAll && mq.Q == "" && !mq.narrowed() && mq.Sort == libDefaultSort && mq.Group == "" &&
		!mv.Inactive && !mv.Stale && mv.Tag == "" && mv.Show == 0 && nv.Tag == "" && !nv.Plans && !nv.Caches && nv.Show == 0 &&
		mq.Project != validate.GlobalProject
}
