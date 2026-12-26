package console

// Tests of the six places (plan:console-next S1, owner decision D6): every
// screen is in exactly one, one place lists its screens at a time, Home's is
// the only counted badge, a level only removes rows, and the sidebar fits a
// short window with everything on. The table is places.go's; the expectations
// here are transcribed on purpose, so a change to the map is two edits.

import (
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	docssrc "github.com/arctop/seamless/docs-src"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/update"
)

// plMap is the owner's decision: what goes where, in order.
var plMap = []struct {
	Place   string
	Screens []string
}{
	{"home", []string{homeScreenID}},
	{"work", []string{"projects", "plans", "tasks", "locks"}},
	{"diary", []string{"diary"}},
	{"agents", []string{"now", "sessions", "board", "interactions", "mishaps"}},
	{"library", []string{"memories", "notes", "sky", "gardener", "held", "retrieval", "labs", "trials", "context", "search"}},
	{"system", []string{"settings", "system", "privacy", "families", "devices", "approvers", "access", "warrants"}},
}

// plLink is one link of the sidebar as the page draws it.
type plLink struct {
	Place, Href, Key, Label string
	// Row says it is a place's own link; the others are a list's.
	Row, Hidden, Current, Open bool
}

var (
	plPartRe = regexp.MustCompile(`(?s)<div class="nav-list" id="nav-([a-z]+)" role="group" aria-label="([^"]*)"( hidden)?>(.*?)</div>|` + plAnchor)
	plLinkRe = regexp.MustCompile(plAnchor)
)

const plAnchor = `<a href="(/console/[^"]*)"(?: data-key="([^"]*)")? data-tip="([^"]*)" class="([^"]*)"( aria-current="page")?>.*?<span class="nav-label">([^<]*)</span>`

// plNav reads the sidebar's places off a nav: each row, then its list. A row
// followed by a list is named after it, a row alone after its label.
func plNav(t *testing.T, nav string) []plLink {
	t.Helper()
	scroll := nav[strings.Index(nav, `<div class="nav-scroll">`):]
	if at := strings.Index(scroll, `<div class="nav-pinned">`); at >= 0 {
		scroll = scroll[:at]
	}
	scroll = scroll[:strings.LastIndex(scroll, "</div>")]
	link := func(m []string) plLink {
		require.Equal(t, m[3], m[6], "the tip and the label are one name")
		return plLink{Href: m[1], Key: m[2], Label: m[6], Open: m[4] == "open", Current: m[5] != ""}
	}
	var out []plLink
	for _, m := range plPartRe.FindAllStringSubmatch(scroll, -1) {
		if m[1] == "" {
			l := link(append([]string{m[0]}, m[5:]...))
			l.Row, l.Place = true, strings.ToLower(l.Label)
			out = append(out, l)
			continue
		}
		require.NotEmpty(t, out)
		row := out[len(out)-1]
		require.True(t, row.Row && row.Place == m[1] && row.Label == m[2], "%s's list stands under its row", m[1])
		for _, lm := range plLinkRe.FindAllStringSubmatch(m[4], -1) {
			l := link(lm)
			l.Place, l.Hidden = m[1], m[3] != ""
			out = append(out, l)
		}
	}
	return out
}

// plRows is how many rows the sidebar shows: the places', and the open
// list's.
func plRows(links []plLink) int {
	n := 0
	for _, l := range links {
		if !l.Hidden {
			n++
		}
	}
	return n
}

// visibleScreens lists the registry's screens this feature state and level
// show, place by place: what a console with no lock, no paired device and no
// restricted account offers beside Families.
func visibleScreens(feats config.Features, lvl level) []screen {
	return slices.DeleteFunc(knownScreens(), func(sc screen) bool {
		_, core := screenByID(sc.ID)
		return !core || !sc.visibleAt(feats, lvl)
	})
}

// Every screen is in exactly one place, in the decided order, and every id
// the table names is a screen. A new screen fails here until it has a place;
// a new place is the owner's to decide.
func TestPlaces_EveryScreenIsInOne(t *testing.T) {
	require.Len(t, places, len(plMap))
	labels := []string{"Home", "Work", "Diary", "Agents", "Library", "System"}
	for i, p := range places {
		require.Equal(t, plMap[i].Place, p.ID)
		require.Equal(t, plMap[i].Screens, p.Screens, p.ID)
		require.Equal(t, labels[i], p.Label)
		require.NotEmpty(t, p.Icon)
	}
	every := map[string]int{}
	for _, sc := range slices.Concat(screens, lockScreens, []screen{devicesScreen, warrantsScreen, familiesScreen}) {
		every[sc.ID]++
	}
	named := map[string]int{}
	for _, p := range places {
		for _, id := range p.Screens {
			named[id]++
			got, ok := screenPlace(id)
			require.True(t, ok)
			require.Equal(t, p.ID, got.ID, id)
		}
	}
	require.Equal(t, every, named, "each screen is in one place, once")
	require.Len(t, knownScreens(), len(every))
	_, ok := screenPlace("no-such-screen")
	require.False(t, ok)
}

// The one counted badge is Home's: what waits on the owner is a kind of item
// there. The one pulse is Agents'. A screen's own number is housekeeping.
func TestPlaces_OnlyHomeIsCounted(t *testing.T) {
	for _, p := range places {
		switch p.ID {
		case "home":
			require.Equal(t, badgeQueue, p.BadgeKind)
			require.Equal(t, "needs", p.Badge)
		case "agents":
			require.Equal(t, badgePulse, p.BadgeKind)
		default:
			require.Empty(t, p.Badge, "%s: a feature that needs the owner adds a kind of item to Home", p.ID)
			require.Empty(t, p.BadgeKind, p.ID)
		}
	}
	for _, sc := range knownScreens() {
		if sc.Badge != "" {
			require.Equal(t, badgeTend, sc.BadgeKind, "%s: a feature that needs the owner adds a kind of item to Home", sc.ID)
		}
	}
	// Every blocking kind is in Home's number, whatever kinds there are.
	for _, kind := range ownerneeds.Kinds {
		nav := navPlacesOf(knownScreens(), "", navCounts{Needs: ownerneeds.Counts{kind: 3}})
		require.True(t, nav.Waiting(), kind)
		require.Equal(t, 3, nav[0].Row.Count, kind)
	}
}

// The page's place is open: its list is drawn and the others' are in the page
// and hidden, so the keys and the palette reach them and no script is needed
// to show the right one. One link is the page. A page with no row, or one the
// level hides, still opens its place.
func TestPlaces_ThePagesPlaceIsOpen(t *testing.T) {
	c := ndNew(t, "advanced", featuresAll(true))
	for _, tc := range []struct{ path, open, current string }{
		{"/console/", "", "Home"},
		{"/console/diary", "", "Diary"},
		{"/console/projects", "work", "Projects"},
		{"/console/tasks", "work", "Tasks"},
		{"/console/sessions", "agents", "Sessions"},
		{"/console/mishaps", "agents", "Mishaps"},
		{"/console/gardener", "library", "Gardener"},
		{"/console/context", "library", "Context"},
		{"/console/search?q=x", "library", ""},
		{"/console/settings", "system", "Settings"},
		{"/console/families", "system", "Families"},
	} {
		nav := sbNav(t, sbPage(t, c.mux, tc.path))
		open, current := "", []string{}
		for _, l := range plNav(t, nav) {
			if l.Open {
				require.True(t, l.Row)
				require.Empty(t, open, "%s: one place is open", tc.path)
				open = l.Place
			}
			if l.Current {
				require.False(t, l.Hidden, "%s: the page's row shows", tc.path)
				current = append(current, l.Label)
			}
		}
		require.Equal(t, tc.open, open, tc.path)
		want := []string{}
		if tc.current != "" {
			want = append(want, tc.current)
		}
		require.Equal(t, want, current, "%s: one link is the page", tc.path)
		for _, l := range plNav(t, nav) {
			if !l.Row {
				require.Equal(t, l.Place != tc.open, l.Hidden, "%s: %s", tc.path, l.Label)
			}
		}
	}

	// At Basic the page of a hidden screen opens its place, with no row.
	low := ndNew(t, "basic", featuresAll(true))
	links := plNav(t, sbNav(t, sbPage(t, low.mux, "/console/retrieval")))
	at := slices.IndexFunc(links, func(l plLink) bool { return l.Open })
	require.GreaterOrEqual(t, at, 0)
	require.Equal(t, "library", links[at].Place)
	require.False(t, slices.ContainsFunc(links, func(l plLink) bool { return l.Current || l.Label == "Retrieval" }))
}

// A level only removes: the order, the names, the addresses and the keys are
// the same at each, and a place's row opens the first screen it lists.
func TestPlaces_LevelsOnlyRemove(t *testing.T) {
	read := func(lvl string, feats config.Features) []plLink {
		c := ndNew(t, lvl, feats)
		return plNav(t, sbNav(t, sbPage(t, c.mux, "/console/")))
	}
	all := read("advanced", featuresAll(true))
	for _, lvl := range []string{"basic", "standard", "advanced"} {
		for _, on := range []bool{false, true} {
			links := read(lvl, featuresAll(on))
			i := 0
			for n, l := range links {
				if l.Row {
					first := l.Href
					if n+1 < len(links) && !links[n+1].Row {
						first = links[n+1].Href
					}
					require.Equal(t, first, l.Href, "%s: %s opens its first screen", lvl, l.Label)
					l.Href = ""
				}
				at := slices.IndexFunc(all[i:], func(a plLink) bool {
					if a.Row {
						a.Href = ""
					}
					return a == l
				})
				require.GreaterOrEqual(t, at, 0, "%s: %s keeps its place, name, address and key", lvl, l.Label)
				i += at + 1
			}
			diary := slices.ContainsFunc(links, func(l plLink) bool { return l.Label == "Diary" })
			require.Equal(t, on, diary, "%s: the Diary has a row while its feature is on", lvl)
		}
	}
	// What a place's row opens, at the levels that differ.
	href := func(links []plLink, place string) string {
		return links[slices.IndexFunc(links, func(l plLink) bool { return l.Row && l.Place == place })].Href
	}
	require.Equal(t, "/console/sessions", href(read("basic", config.Features{}), "agents"), "Now is a Standard screen")
	require.Equal(t, "/console/now", href(all, "agents"))
	require.Equal(t, "/console/projects", href(all, "work"))
	require.Equal(t, "/console/memories", href(all, "library"))
	require.Equal(t, "/console/settings", href(all, "system"))
}

// plRowPx is a row's height with its gap, and plRowRoom how many rows fit
// between the head and the foot of a 900 px window (measured in the browser:
// 661 px with the level's foot row; the phone's drawer lists a place's screens
// two in a line, so its 522 px of 800 hold the same rows).
const (
	plRowPx   = 36
	plRowRoom = 661 / plRowPx
)

// With everything on, any deployment's any place open, the sidebar fits a
// 900 px window without scrolling at every level. The counts are pinned: a
// row added to a place is a decision.
func TestPlaces_TheSidebarFits(t *testing.T) {
	for _, tc := range []struct {
		lvl  level
		want map[string]int
	}{
		{levelBasic, map[string]int{homeScreenID: 6, "projects": 9, "sessions": 9, "memories": 11, "settings": 12}},
		{levelStandard, map[string]int{homeScreenID: 6, "projects": 10, "sessions": 10, "memories": 13, "settings": 14}},
		{levelAdvanced, map[string]int{homeScreenID: 6, "projects": 10, "sessions": 11, "memories": 15, "settings": 14}},
	} {
		// Every screen some deployment has, at this level.
		var most []screen
		for _, sc := range knownScreens() {
			if _, core := screenByID(sc.ID); !core || sc.ID == "held" || sc.visibleAt(featuresAll(true), tc.lvl) {
				most = append(most, sc)
			}
		}
		for active, want := range tc.want {
			n := 0
			for _, p := range navPlacesOf(most, active, navCounts{}) {
				n++
				if p.Open {
					n += len(p.List)
				}
			}
			require.Equal(t, want, n, "%s with %s open", tc.lvl, active)
			require.LessOrEqual(t, n, plRowRoom, "%s with %s open", tc.lvl, active)
		}
	}
	// The page draws what the table says.
	c := ndNew(t, "advanced", featuresAll(true))
	require.Equal(t, 6, plRows(plNav(t, sbNav(t, sbPage(t, c.mux, "/console/")))))
}

// Which screens a console offers beyond the registry's is one rule
// (Service.offered): what the deployment has. Each stands at its place at
// every level, and what waits in it is on Home.
func TestPlaces_EachDeploymentsScreens(t *testing.T) {
	offered := func(mux *http.ServeMux) map[string]string {
		out := map[string]string{}
		for _, l := range plNav(t, sbNav(t, sbPage(t, mux, "/console/"))) {
			if !l.Row {
				out[l.Label] = l.Place
			}
		}
		return out
	}
	only := []string{"Access requests", "Approvers", "Devices", "Warrants"}
	for _, lvl := range config.ConsoleLevels {
		// None of them on a plain console, whatever features are on.
		plain := ndNew(t, lvl, featuresAll(true))
		got := offered(plain.mux)
		for _, label := range only {
			require.NotContains(t, got, label, lvl)
		}

		// A locked project: Access requests and Approvers.
		lc := signinNewLockedConsole(t, func(cfg *Config) { cfg.Level = lvl })
		status, page := lc.get(t, "/console/memories", "")
		require.Equal(t, http.StatusOK, status)
		links := plNav(t, sbNav(t, page))
		for _, label := range only[:2] {
			at := slices.IndexFunc(links, func(l plLink) bool { return l.Label == label })
			require.GreaterOrEqual(t, at, 0, "%s: %s", lvl, label)
			require.Equal(t, "system", links[at].Place)
		}

		// Read grants with no locked project: Access requests alone. A server
		// that pairs computers: Devices.
		db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		rec := events.NewRecorder(db)
		cs, err := New(Config{DB: db, Events: rec, APIKey: testKey, Level: lvl,
			Grants:            approval.NewGrants(approval.GrantsConfig{DB: db, Events: rec, LeaseCap: 8 * time.Hour}),
			IsolationRequests: true,
			Devices:           devices.New(devices.Config{DB: db, Events: rec, LocalHost: "example-server"})})
		require.NoError(t, err)
		mux := http.NewServeMux()
		cs.Register(mux)
		got = offered(mux)
		require.Equal(t, "system", got["Access requests"], lvl)
		require.Equal(t, "system", got["Devices"], lvl)
		require.NotContains(t, got, "Approvers", "no approver credentials without peer_auth")
	}
}

// The day after the upgrade that brought the places, the banner says where
// the screens went, once: a later upgrade says nothing of it. The screens it
// names are in the places it names.
func TestPlaces_TheUpgradeSaysWhereTheScreensWent(t *testing.T) {
	now := time.Now()
	page := func(from, to update.Version) string {
		st := releaseStatus(now)
		st.Version = to.String()
		st.Updated = &update.Updated{From: from, To: to, At: now.Add(-time.Hour), Direction: update.DirectionUpgrade}
		_, mux, _ := newUpdatesConsole(t, config.Update{}, &st)
		return getPeek(t, mux, "/console/").Body.String()
	}
	require.Contains(t, page(ver(0, 13, 1), ver(0, 14, 0)), "The sidebar is by place now: Projects, Plans and Tasks are in Work,")
	require.Contains(t, page(ver(0, 9, 0), ver(0, 14, 1)), "The sidebar is by place now:")
	later := page(ver(0, 14, 0), ver(0, 14, 1))
	require.Contains(t, later, "Seamless updated to v0.14.1")
	require.NotContains(t, later, "The sidebar is by place now")

	says := upgradePlaces(ver(0, 13, 1))
	says = says[:strings.Index(says, ". ")]
	for _, part := range []struct{ place, screens string }{
		{"work", "Projects, Plans and Tasks are in Work"},
		{"agents", "Now and Sessions in Agents"},
		{"library", "Memories, Notes and Gardener in Library"},
		{"system", "Settings in System"},
	} {
		require.Contains(t, says, part.screens)
		p := places[slices.IndexFunc(places, func(p placeDef) bool { return p.ID == part.place })]
		require.True(t, strings.HasSuffix(part.screens, " in "+p.Label))
		for _, label := range regexp.MustCompile(`, | and `).Split(strings.TrimSuffix(strings.TrimSuffix(part.screens, " in "+p.Label), " are"), -1) {
			at := slices.IndexFunc(knownScreens(), func(sc screen) bool { return sc.Label == label })
			require.GreaterOrEqual(t, at, 0, label)
			got, _ := screenPlace(knownScreens()[at].ID)
			require.Equal(t, part.place, got.ID, label)
		}
	}
}

// The three lists of keys read the sidebar place by place: the g hint and
// Help's Keys tab (one list a place) from the rendered links, hidden ones
// included, and the palette names the place beside the screen.
func TestPlaces_TheKeysAndThePaletteAreByPlace(t *testing.T) {
	shell, help, search := string(shellJS), string(helpJS), string(searchJS)
	require.Contains(t, shell, "function byPlace(draw)")
	require.Contains(t, shell, "'.nav-list'")
	require.Contains(t, shell, "chord-place")
	require.Contains(t, help, "S.byPlace(function (name, links) {")
	require.Contains(t, search, ".nav-list")
	require.Contains(t, search, "return out.concat(tops);", "a screen comes before a place of the same name")

	// Every letter a screen has is its own, and a place's row has none: no
	// letter is free for one (26 and the comma).
	letters := map[string]string{}
	for _, sc := range knownScreens() {
		if sc.Key != "" {
			require.Empty(t, letters[sc.Key], "%s and %s share g %s", sc.ID, letters[sc.Key], sc.Key)
			letters[sc.Key] = sc.ID
		}
	}
	c := ndNew(t, "advanced", featuresAll(true))
	for _, l := range plNav(t, sbNav(t, sbPage(t, c.mux, "/console/"))) {
		if l.Row && l.Label != "Home" && l.Label != "Diary" {
			require.Empty(t, l.Key, l.Label)
		}
	}
}

// Help's "This screen" names the place the screen is in.
func TestPlaces_HelpNamesThePlace(t *testing.T) {
	c := ndNew(t, "advanced", featuresAll(true))
	for path, place := range map[string]string{"/console/gardener": "Library", "/console/tasks": "Work", "/console/system": "System"} {
		require.Contains(t, sbPage(t, c.mux, "/console/help/sheet?at="+path), "<small>in "+place+"</small>", path)
	}
	require.NotContains(t, sbPage(t, c.mux, "/console/help/sheet?at=/console/"), "<small>in ", "a place that is one screen is not in itself")
}

// The count on Home's row is the same request to request while its place is
// closed: a gate waits, and every page of every place says so.
func TestPlaces_HomesNumberIsOnEveryPage(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	for i := range 3 {
		ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "gate " + strconv.Itoa(i), Kind: core.TaskKindGate,
			Gate: core.TaskGate{Who: "owner", What: "sign"}})
	}
	for _, path := range []string{"/console/", "/console/tasks", "/console/sessions", "/console/notes", "/console/settings"} {
		require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: 3}, sbBadges(t, sbPage(t, c.mux, path))[homePath], path)
	}
}

// The guide's map (docs-src/reference/console.md, "Getting around") is this
// table: each screen under its place, in the sidebar's order, with its key and
// the first level that lists it. Only the last column, when a deployment has
// the screen, is written by hand.
func TestPlaces_TheGuidesMapIsTheTable(t *testing.T) {
	raw, err := docssrc.Help.ReadFile("reference/console.md")
	require.NoError(t, err)
	guide := string(raw)
	at := strings.Index(guide, "| Place | Screen | Key | From | When |\n|---|---|---|---|---|\n")
	require.Greater(t, at, strings.Index(guide, "\n## Getting around\n"))
	table, _, _ := strings.Cut(guide[at:], "\n\n")
	var want []string
	for _, p := range places {
		for i, id := range p.Screens {
			sc := knownScreens()[slices.IndexFunc(knownScreens(), func(sc screen) bool { return sc.ID == id })]
			place, key, from := "", "no key", sc.Min.Label()
			if i == 0 {
				place = "**" + p.Label + "**"
			}
			if sc.Key != "" {
				key = "`g` `" + sc.Key + "`"
			}
			if !sc.NavRow {
				from = "no row"
			}
			if sc.ID == familiesScreen.ID {
				from = familiesCoreScreen.Min.Label()
			}
			doc, anchor, _ := strings.Cut(sc.Doc, "#")
			if doc = "/" + doc + "/"; doc == "/reference/console/" {
				doc = ""
			}
			want = append(want, "| "+place+" | ["+sc.Label+"]("+doc+"#"+anchor+") | "+key+" | "+from+" |")
		}
	}
	var got []string
	for _, line := range strings.Split(table, "\n")[2:] {
		got = append(got, line[:strings.LastIndex(strings.TrimSuffix(line, " |"), "|")+1])
	}
	require.Equal(t, strings.Join(want, "\n"), strings.Join(got, "\n"))
}
