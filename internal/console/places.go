package console

// The six places (plan:console-next S1, owner decision D6 of 2026-12-25): what
// the owner opens the console to do, one question each. Home decides, Work
// follows, the Diary reviews, Agents watches, the Library knows, System runs.
//
// places is the one spot that says which screen is in which place and in what
// order. Everything that lists screens takes the order from it: the sidebar
// and the phone's drawer, the g keys, Help's Keys, the palette, the level
// cards and the docs matrix. Merging two screens is a change to their entries
// (screens.go) and to one line here.
//
// The sidebar draws a row for each place and, under the one the page is in,
// its screens. The other places' lists are in the page too, hidden: the keys
// and the palette reach every screen, a page needs no script to draw the
// right list, and there is no open state to store. A place's row opens the
// first of its screens this console offers.
//
// The rule that keeps it so: a feature that needs the owner adds a kind of
// item to Home (internal/needs), and a feature that shows work adds a part to
// Work. Neither adds a row to the sidebar or a counted badge. Home's is the
// only counted one (places_test.go).

import (
	"context"
	"slices"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/update"
)

// placeDef is one place.
type placeDef struct {
	// ID is the stable identifier.
	ID string
	// Label is the owner-facing name, identical at every level.
	Label string
	// Icon is the row's lucide glyph.
	Icon string
	// Screens are the place's screens by id, in the order its list shows them.
	Screens []string
	// Badge, BadgeKind and BadgeTitle are the row's number, as a screen's are.
	Badge      string
	BadgeKind  badgeKind
	BadgeTitle string
}

// places is the sidebar, top to bottom. A place none of whose screens this
// console offers (the Diary while it is off) has no row.
var places = []placeDef{
	// Home is one screen. What asks for the owner is an item of it, and the
	// screens of those queues stand under the place they belong to.
	{ID: "home", Label: "Home", Icon: "inbox", Screens: []string{homeScreenID},
		Badge: "needs", BadgeKind: badgeQueue, BadgeTitle: "Need you: what an agent or a plan waits on you for, and the loose ends"},
	{ID: "work", Label: "Work", Icon: "layout-dashboard", Screens: []string{"projects", "plans", "tasks", "locks"}},
	{ID: "diary", Label: "Diary", Icon: "book-open", Screens: []string{"diary"}},
	{ID: "agents", Label: "Agents", Icon: "bot", Screens: []string{"now", "sessions", "board", "interactions", "mishaps"},
		Badge: "now", BadgeKind: badgePulse, BadgeTitle: "Agents live now"},
	{ID: "library", Label: "Library", Icon: "folder-open",
		Screens: []string{"memories", "notes", skyScreenID, "gardener", "held", "retrieval", "labs", "trials", "context", "search"}},
	{ID: "system", Label: "System", Icon: "server",
		Screens: []string{"settings", "system", "privacy", "families", "devices", "approvers", "access", "warrants"}},
}

// screenPlace returns the place the screen id is in; found is false for an id
// that names no screen.
func screenPlace(id string) (placeDef, bool) {
	for _, p := range places {
		if slices.Contains(p.Screens, id) {
			return p, true
		}
	}
	return placeDef{}, false
}

// alone reports a place that is one screen: its row is that screen's own link,
// and there is no list to open under it.
func (p placeDef) alone() bool { return len(p.Screens) == 1 }

// knownScreens is every screen a console path can belong to, place by place:
// the registry's, and the ones only some deployments have.
func knownScreens() []screen {
	every := slices.Concat(screens, lockScreens, []screen{devicesScreen, warrantsScreen, familiesScreen})
	out := make([]screen, 0, len(every))
	for _, p := range places {
		for _, id := range p.Screens {
			if i := slices.IndexFunc(every, func(sc screen) bool { return sc.ID == id }); i >= 0 {
				out = append(out, every[i])
			}
		}
	}
	return out
}

// offeredScreens is the screens this request's console offers, place by place.
// The sidebar is drawn from it (withChrome), and Home and the Knowledge sky
// offer a link only into a screen on it (linkOffer).
func (s *Service) offeredScreens(ctx context.Context, feats config.Features, lvl level) []screen {
	var out []screen
	for _, known := range knownScreens() {
		if sc, ok := s.offered(ctx, known, feats, lvl); ok {
			out = append(out, sc)
		}
	}
	return out
}

// offered is the one rule of what a console offers: a screen whose feature is
// on, from its level up (visibleAt). Named here is what a deployment has or
// has not, and the two screens that outlive their switch. Whatever a level
// hides, a request that waits on the owner is on Home at every level, and its
// own page answers.
func (s *Service) offered(ctx context.Context, sc screen, feats config.Features, lvl level) (screen, bool) {
	switch sc.ID {
	case "access": // while a project is locked, or read grants are on
		return sc, s.cfg.Approvals != nil || s.grantsOnWith(feats)
	case "approvers": // the credentials that open a locked project
		return sc, s.cfg.Approvals != nil
	case "devices": // a server that pairs other computers
		return sc, s.cfg.Devices != nil
	case "warrants":
		return sc, s.warrantsOn(feats)
	case "families": // from Standard, or at every level while a fence stands
		return s.familiesNav(ctx, feats, lvl)
	case "held": // with write screening off, the restricted accounts' proposals
		return sc, s.heldModeFor(feats) != heldOff
	}
	return sc, sc.visibleAt(feats, lvl)
}

// levelRegistry is the screens the levels are about, place by place: the
// registry's and Families, which shows from Standard, or at every level while
// family fences are on (families.go familiesNav).
func levelRegistry(feats config.Features) []screen {
	out := make([]screen, 0, len(screens)+1)
	for _, sc := range knownScreens() {
		if sc.ID == familiesScreen.ID && !features.Enabled(feats, features.FamilyFences) {
			sc = familiesCoreScreen
		}
		if _, core := screenByID(sc.ID); core || sc.ID == familiesScreen.ID {
			out = append(out, sc)
		}
	}
	return out
}

// lastWithoutPlaces is the last release whose sidebar listed every screen.
var lastWithoutPlaces = update.Version{Major: 0, Minor: 13, Patch: 1}

// upgradePlaces is what the day-after-an-upgrade banner says once about the
// places: which one has the screens the owner used. It is empty for an
// upgrade from a release that had them.
func upgradePlaces(from update.Version) string {
	if from.Compare(lastWithoutPlaces) > 0 {
		return ""
	}
	return "The sidebar is by place now: Projects, Plans and Tasks are in Work, Now and Sessions in Agents, " +
		"Memories, Notes and Review in Library, and Settings in System. Review is the Gardener's screen by its new name. " +
		"Home's number is everything that needs you."
}

// navEntry is one rendered sidebar link: a screen's, or a place's own row (a
// screen with that place's label, icon and badge, and no key), plus this
// request's facts.
type navEntry struct {
	screen
	// Count is the badge number (meaningful only when Badge is set).
	Count int
	// Shown says the badge is drawn: a queue or a tend while it is non-zero,
	// a pulse at every value.
	Shown bool
	// LinkClass is the link's full class attribute value.
	LinkClass string
	// Current says this link is the page shown: the layout draws
	// aria-current="page" on it, beside the active class.
	Current bool
}

// waiting reports a queue with something in it: something an agent or a
// plan waits on the owner for. A tend never waits.
func (e navEntry) waiting() bool { return e.BadgeKind == badgeQueue && e.Count > 0 }

// badged fills the entry's badge from counts.
func (e navEntry) badged(counts navCounts) navEntry {
	if e.Badge != "" {
		e.Count, _ = counts.count(e.Badge)
		e.Shown = e.BadgeKind == badgePulse || e.Count > 0
	}
	return e
}

// navPlace is one place as the sidebar draws it.
type navPlace struct {
	ID string
	// Row is the place's own link, to the first of its screens. A place that
	// is one screen has that screen's link, with its key, and no List.
	Row  navEntry
	List []navEntry
	// Open says the page is one of the place's: its list is drawn. A closed
	// place's list is in the page and hidden.
	Open bool
}

// navPlaces is the sidebar's places, in order.
type navPlaces []navPlace

// Waiting says something waits on the owner: it marks the nav
// (data-waiting), which lights the phone bar's menu button.
func (ns navPlaces) Waiting() bool {
	return slices.ContainsFunc(ns, func(p navPlace) bool { return p.Row.waiting() })
}

// entries is every link of the sidebar, in its order.
func (ns navPlaces) entries() []navEntry {
	var out []navEntry
	for _, p := range ns {
		out = append(append(out, p.Row), p.List...)
	}
	return out
}

// navPlacesOf lays the visible screens out as the sidebar's places, marking
// the page shown (active, a screen's id) and filling each badge. The place of
// a screen the level hides is open as well, with no row marked.
func navPlacesOf(visible []screen, active string, counts navCounts) navPlaces {
	var out navPlaces
	for _, p := range places {
		np := navPlace{ID: p.ID, Open: slices.Contains(p.Screens, active)}
		for _, sc := range visible {
			if !sc.NavRow || !slices.Contains(p.Screens, sc.ID) {
				continue
			}
			e := navEntry{screen: sc, Current: sc.ID == active}
			if e.Current {
				e.LinkClass = "active"
			}
			np.List = append(np.List, e.badged(counts))
		}
		if len(np.List) == 0 {
			continue
		}
		if p.alone() {
			np.Row, np.List = np.List[0], nil
		} else {
			np.Row = navEntry{screen: screen{ID: p.ID, Label: p.Label, Icon: p.Icon, Href: np.List[0].Href}}
			if np.Open {
				np.Row.LinkClass = "open"
			}
		}
		np.Row.Badge, np.Row.BadgeKind, np.Row.BadgeTitle = p.Badge, p.BadgeKind, p.BadgeTitle
		np.Row = np.Row.badged(counts)
		out = append(out, np)
	}
	return out
}
