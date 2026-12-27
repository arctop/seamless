package console

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// projectGroupKeys / projectSortKeys / projectShowKeys are the strict enums
// the board's toolbar GET params accept. An unknown value is a 400 (never a
// silent default): an agent driving the console by URL must see the fix, not a
// page that quietly ignored its param. The first key of each is its default:
// the Activity view, and every project shown (?show=attention narrows the
// board to the projects that need attention).
var (
	projectGroupKeys = []string{"activity", "family", "flat"}
	projectSortKeys  = []string{"recent", "coverage", "name", "favorites"}
	projectShowKeys  = []string{"all", "attention"}
)

// projectQuietAfter is how long a project goes with no live agent and no
// session or task touched before the Activity view counts it Quiet.
const projectQuietAfter = 30 * 24 * time.Hour

// planStalledAfter is how long a plan with a step still open goes with no
// step changing before the board counts it stalled rather than moving (the
// plan note's Stalled state: nothing moved for 7 days). A live claim's
// heartbeat changes its step, so a held plan is moving.
const planStalledAfter = 7 * 24 * time.Hour

// projectRowVM is one board row: a project's strict per-slug health (from
// store.ProjectsWithCounts) merged with its registry metadata (name, parent,
// retired) and a console-side family role. Global is the "" scope's row: it is
// not a project, so the board draws it as the shared-context line and never as
// a row in a grouping. A Locked row is a project this request cannot read: its
// name, its counts and LastActive (store.ProjectTally) and nothing else, and it
// links to its unlock page.
type projectRowVM struct {
	Slug         string
	Name         string
	Description  string
	ParentSlug   string
	Global       bool
	Parent       bool
	Child        bool
	Indent       bool `json:"-"` // drawn under its parent in a family band
	Retired      bool
	Favorite     bool
	Unregistered bool
	Locked       bool           `json:",omitempty"`
	Isolation    core.Isolation // agent-facing fence; drives the row's lock pill
	TileClass    string
	TileIcon     string
	Working      int // live (active) sessions
	Sessions     int
	OpenTasks    int
	// The open work in the Tasks page's words (store.TaskCounts): Blocked
	// waits on unfinished work, Waiting on people; InProgress is held by a
	// live claim, Lapsed and Unclaimed are in progress with no live claim.
	Ready      int
	InProgress int
	Lapsed     int
	Unclaimed  int
	Blocked    int
	Waiting    int
	GatesOpen  int
	OwnerGates int // the open gates that wait on the owner (ownerGateOpen)
	// Proposed is its tasks waiting for the owner's approval
	// (store.TaskCounts.Proposed, FF6).
	Proposed int
	// PlansActive are its plans with a step still open; PlansMoving those a
	// step changed in within planStalledAfter; PlansAwaiting its captured
	// plans presented and awaiting approval.
	PlansActive   int
	PlansMoving   int
	PlansAwaiting int
	// Attention: something here waits on the owner or is stuck
	// (projectNeedsAttention). Needs says what, Work is the row's work line;
	// both are drawn from the counts above, which a JSON caller reads instead.
	Attention bool
	Needs     []projectBit `json:"-"`
	Work      []projectBit `json:"-"`
	Memories  int
	Notes     int
	Inherited int // memories a child inherits from its parent's shared briefing
	ReachRate int
	Surfaced  int
	Active    int
	HasReach  bool // the project has >=1 active memory (a reach denominator)
	// could is the project's active memories a session of the window could
	// have received, and couldSurfaced how many of them reached an agent: what
	// the sums over projects count (store.SessionScopes.Over).
	could, couldSurfaced int
	// ShowReach says the row draws its reach: the page's level gate
	// (projectsShowReach), carried here because the row's template sees only
	// the row. Without it the row's last figure is its memory count alone.
	ShowReach bool `json:"-"`
	// LastActive is the project's last activity: its latest session update or
	// task change, whichever is later. A locked row's is the tally's latest
	// session start or end.
	LastActive  time.Time
	TokensTotal int // real model tokens burned across the project's sessions
	// Stage is the momentum maturity glyph, pre-rendered ("" when the stages
	// could not be judged -- no trace in the row markup).
	Stage    template.HTML
	seedling bool // Stage is the first one, which the Activity view leaves out
	// Card draws the row as a card (the Activity view's first band), Line as
	// one line (its other bands): Pulse is the sessions it started a day over
	// projectPulseDays, Mix a card's open tasks as one bar, by their words.
	Card  bool          `json:"-"`
	Line  bool          `json:"-"`
	Pulse template.HTML `json:"-"`
	Mix   template.HTML `json:"-"`
}

// projectBit is one phrase of a row's work line or of what it needs: Key names
// it for the page (data-word), Tone is a status tone class, Hint its title.
type projectBit struct {
	Key  string
	Text string
	Tone string
	Hint string
}

// projectGroupVM is a band on the board: a labeled header plus its rows. Key
// names it in the page (id="pg-<key>"), so a live refresh keeps a fold the
// owner opened. A Folded band is a <details>, closed unless Open: Quiet and
// Retired fold, and open when a filter matches a project inside them.
type projectGroupVM struct {
	Key         string
	Label       string
	Icon        string
	Count       int
	Note        string // e.g. "parent injects 6 memories into 2 children"
	Folded      bool
	Open        bool
	Rows        []projectRowVM
	Working     int
	OpenTasks   int
	Blocked     int
	Waiting     int
	PlansMoving int
	Attention   int // rows that need attention
	Memories    int
	Notes       int
	TokensTotal int
	// ReachRate is over every active memory of its rows, as it always was for
	// a JSON caller; the page draws ReachOfReachable, over the Reachable ones.
	ReachRate        int
	HasReach         bool
	Reachable        int
	ReachOfReachable int
	ShowReach        bool `json:"-"` // the band's head draws its reach (projectsShowReach)
	Cards            bool `json:"-"` // its rows are cards (projectShapes)
	Lines            bool `json:"-"` // its rows are one line each (projectShapes)
	Unregistered     int
}

// projectGlobalVM is the shared-context line under the projects: the
// global ("") scope's knowledge, which every project's briefing draws on.
type projectGlobalVM struct {
	Memories  int
	Notes     int
	ReachRate int
	HasReach  bool
	Line      string // "6 memories, 2 notes, reach 50%"
}

// projectsData is the board page payload.
type projectsData struct {
	Group       string
	Sort        string
	Query       string
	Show        string // all, or attention: only the projects that need attention
	Window      string
	WindowLabel string           `json:"-"`
	ShowReach   bool             `json:"-"` // the board draws knowledge reach (projectsShowReach)
	Windows     []windowOption   `json:"-"`
	Groups      []projectGroupVM // activity and family views
	Flat        []projectRowVM   // flat view
	Global      *projectGlobalVM `json:",omitempty"` // the shared-context line; nil while the global scope holds nothing
	Projects    int              // # project rows, locked ones included (the global scope is not one)
	Working     int              // total live sessions across visible scopes
	LiveScopes  int              // visible projects with at least one live session
	Families    int              // # shared-briefing family bands
	Sessions    int
	OpenTasks   int
	// The open work across the rows shown, in the Tasks page's words.
	Ready         int
	InProgress    int
	Lapsed        int
	Unclaimed     int
	Blocked       int
	Waiting       int
	GatesOpen     int
	OwnerGates    int // the ones that wait on the owner, across the rows shown
	Proposed      int // store.TaskCounts.Proposed across the rows shown (FF6)
	PlansActive   int
	PlansMoving   int
	PlansAwaiting int
	TaskLine      string `json:"-"` // "1 in progress · 3 ready · ..." under the Open tasks tile
	PlanLine      string `json:"-"` // "of 4 with open steps · 1 stalled" under the Plans tile
	Memories      int
	Notes         int
	// LockedTasks and LockedMemories are the parts of OpenTasks and Memories
	// that sit in locked projects: counted in the totals, as their rows show
	// them, but never in the task breakdown or the reach, which read work a
	// locked project hides. The tiles name them so the parts add up.
	LockedTasks    int `json:"lockedTasks,omitempty"`
	LockedMemories int `json:"lockedMemories,omitempty"`
	TokensTotal    int
	// Surfaced of Active is over every active memory of the rows shown.
	Surfaced  int
	Active    int
	ReachRate int
	HasReach  bool
	// ReachableSurfaced of Reachable is over the memories a session of the
	// window could have received, as /console/retrieval names them. The page
	// shows these; the four above keep their meaning for a script.
	Reachable         int
	ReachableSurfaced int
	ReachOfReachable  int
	ReachBand         band `json:"-"`
	Attention         int  // projects shown that need attention (projectNeedsAttention)
	Unregistered      int
	Retired           int
	// Locked are the locked projects this request cannot read (peer_auth.
	// locked): name, counts and last activity only, aggregates taken on the
	// main handle. Each is also a Locked row in the view's groupings, sorted
	// with the others and linking to its unlock page; this list is the same
	// tallies for a script. Empty while nothing is locked.
	Locked []store.ProjectTally `json:"locked,omitempty"`
}

func (s *Service) projectsList(w http.ResponseWriter, r *http.Request) {
	group := r.URL.Query().Get("group")
	if group == "" {
		group = projectGroupKeys[0]
	}
	if !slices.Contains(projectGroupKeys, group) {
		s.badRequest(w, r, fmt.Sprintf("invalid group %q: valid values are %s",
			group, strings.Join(projectGroupKeys, ", ")))
		return
	}
	sortKey := r.URL.Query().Get("sort")
	if sortKey == "" {
		sortKey = "recent"
	}
	if !slices.Contains(projectSortKeys, sortKey) {
		s.badRequest(w, r, fmt.Sprintf("invalid sort %q: valid values are %s",
			sortKey, strings.Join(projectSortKeys, ", ")))
		return
	}
	show := r.URL.Query().Get("show")
	if show == "" {
		show = projectShowKeys[0]
	}
	if !slices.Contains(projectShowKeys, show) {
		s.badRequest(w, r, fmt.Sprintf("invalid show %q: valid values are %s",
			show, strings.Join(projectShowKeys, ", ")))
		return
	}
	attentionOnly := show == "attention"
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	now := time.Now().UTC()
	win := store.ResolveRetrievalWindow(r.URL.Query().Get("w"), now)

	r = s.navAhead(r)
	ctx := r.Context()
	locked := lockedProjects(ctx)
	showReach := projectsShowReach(s.consoleLevel(ctx).Level, sortKey)
	reach := sortKey == "coverage" || wantsJSON(r) // the order reads it at every level
	scopesRead := soonErr(func() (store.SessionScopes, error) {
		if !reach {
			return store.SessionScopes{}, nil
		}
		return s.sessionScopes(ctx, win)
	})
	workRead := soonErr(func() (map[string]projectWorkFacts, error) { return s.projectWork(ctx, locked, now) })
	board, err := s.projectsBoard(ctx, win, now, reach)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	projects, err := store.ListProjects(ctx, s.db(ctx))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Reach is over the memories that could have reached an agent: those a
	// session in the window could have received (ledger_reach.go).
	scopes, err := scopesRead()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	work, err := workRead()
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	meta := make(map[string]core.Project, len(projects))
	childrenOf := map[string][]string{}
	isParent := map[string]bool{}
	for _, p := range projects {
		meta[p.Slug] = p
		if p.ParentSlug != "" {
			childrenOf[p.ParentSlug] = append(childrenOf[p.ParentSlug], p.Slug)
			isParent[p.ParentSlug] = true
		}
	}

	// memoriesBySlug lets a child show how many memories it inherits from its
	// parent (the shared briefing injects the parent's active memories).
	memoriesBySlug := make(map[string]int, len(board))
	for _, b := range board {
		memoriesBySlug[b.Project] = b.Memories
	}

	data := projectsData{
		Group: group, Sort: sortKey, Query: query, Show: show,
		Window: win.Key, WindowLabel: win.Label, Windows: windowOptions(win.Key),
	}
	data.ShowReach = showReach
	vmBySlug := make(map[string]projectRowVM, len(board))
	var rows []projectRowVM // every project row the filter keeps, locked ones included
	count := func(vm projectRowVM) {
		data.Working += vm.Working
		data.Sessions += vm.Sessions
		data.OpenTasks += vm.OpenTasks
		data.Ready += vm.Ready
		data.InProgress += vm.InProgress
		data.Lapsed += vm.Lapsed
		data.Unclaimed += vm.Unclaimed
		data.Blocked += vm.Blocked
		data.Waiting += vm.Waiting
		data.GatesOpen += vm.GatesOpen
		data.OwnerGates += vm.OwnerGates
		data.Proposed += vm.Proposed
		data.PlansActive += vm.PlansActive
		data.PlansMoving += vm.PlansMoving
		data.PlansAwaiting += vm.PlansAwaiting
		data.Memories += vm.Memories
		data.Notes += vm.Notes
		data.TokensTotal += vm.TokensTotal
		data.Surfaced += vm.Surfaced
		data.Active += vm.Active
		data.ReachableSurfaced += vm.couldSurfaced
		data.Reachable += vm.could
	}
	stages := s.projectStages(ctx, board, win, now, reach)
	q := strings.ToLower(query)
	for _, b := range board {
		p := meta[b.Project]
		vm := newProjectRowVM(b, p, isParent[b.Project])
		vm.ShowReach = showReach
		vm.couldSurfaced, vm.could = scopes.Over(b.Reach)
		if p.ParentSlug != "" {
			vm.Inherited = memoriesBySlug[p.ParentSlug]
		}
		if info, ok := stages[b.Project]; ok {
			vm.Stage, vm.seedling = stageGlyph(info, now), info.Stage == store.StageSeedling
		}
		work[b.Project].apply(&vm)
		if vm.Global {
			// The shared-context line stands apart from the filter and from
			// every grouping; the totals count global only when it matches,
			// as they always have.
			data.Global = newProjectGlobalVM(vm)
		}
		// Global is not a project, so it never needs attention: the
		// attention view leaves it out of the totals as it leaves out every
		// project that needs nothing.
		if !matchesQuery(vm, q) || (attentionOnly && !vm.Attention) {
			continue
		}
		count(vm)
		if vm.Global {
			continue
		}
		vmBySlug[b.Project] = vm
		rows = append(rows, vm)
		data.Projects++
		if vm.Working > 0 {
			data.LiveScopes++
		}
		if vm.Attention {
			data.Attention++
		}
		if vm.Unregistered {
			data.Unregistered++
		}
		if vm.Retired {
			data.Retired++
		}
	}
	data.HasReach, data.ReachRate = data.Active > 0, percent(data.Surfaced, data.Active)
	data.ReachOfReachable = percent(data.ReachableSurfaced, data.Reachable)
	if data.Reachable > 0 {
		data.ReachBand = reachBand(win)
	}

	if len(locked) > 0 {
		tallies, err := store.ProjectTallies(ctx, s.writeDB(), locked)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		for _, t := range tallies {
			// A locked row is never read past its counts, so it cannot be
			// judged to need attention: the attention view leaves it out.
			if attentionOnly || !t.Registered || (q != "" && !strings.Contains(strings.ToLower(t.Slug), q) && !strings.Contains(strings.ToLower(t.Name), q)) {
				continue
			}
			data.Locked = append(data.Locked, t)
			vm := newLockedRowVM(t)
			count(vm)
			data.LockedTasks += vm.OpenTasks
			data.LockedMemories += vm.Memories
			rows = append(rows, vm)
			data.Projects++
		}
	}
	for parent, children := range childrenOf {
		if _, ok := vmBySlug[parent]; ok {
			data.Families++
			continue
		}
		for _, child := range children {
			if _, ok := vmBySlug[child]; ok {
				data.Families++
				break
			}
		}
	}

	data.TaskLine, data.PlanLine = boardTaskLine(data), boardPlanLine(data)

	less := boardLess(group, sortKey)
	filtered := q != "" || attentionOnly
	switch group {
	case "flat":
		flat := make([]projectRowVM, 0, len(rows))
		flat = append(flat, rows...)
		sortRows(flat, less)
		data.Flat = flat
	case "family":
		data.Groups = familyGroups(rows, vmBySlug, childrenOf, isParent, memoriesBySlug, less, filtered)
	default:
		data.Groups = activityGroups(rows, now, less, filtered)
		s.projectShapes(ctx, data.Groups, now)
	}
	for i := range data.Groups {
		data.Groups[i].ShowReach = showReach
	}
	s.render(w, r, "projects", pageData{Title: "Projects", Active: "projects", Data: data})
}

// projectsShowReach reports whether the board draws knowledge reach: its
// tile, its window, each band's and each row's figure. It is what the Reach
// sort is for, so the board draws it there and nowhere else: in every other
// order the page is about work, and one more number a row is one more to read
// past. Reach is a judged number that Basic draws on no other screen
// (Memories hides how often a memory surfaced, the Knowledge sky its vitals),
// so the sort is offered from Standard up (templates/projects.html, registered
// in screens.go surfaces). The level only removes: a JSON caller, the sort and
// the window by URL are the same at every level.
func projectsShowReach(lvl level, sortKey string) bool {
	return lvl >= levelStandard && sortKey == "coverage"
}

// activityGroups is the default view: what is going on now (an active project
// with a live agent, or with something that needs attention), then the other
// Active ones (a session or task touched within projectQuietAfter), then
// Quiet, then Retired. Quiet and Retired fold; a band folds open when the
// filter matched a project inside it, and Quiet stands open when nothing is
// active, since then nothing waits above it. Locked rows sort among the others
// by their last activity.
func activityGroups(rows []projectRowVM, now time.Time, less func(a, b projectRowVM) bool, filtered bool) []projectGroupVM {
	var going, active, quiet, retired []projectRowVM
	for _, vm := range rows {
		switch {
		case vm.Retired:
			retired = append(retired, vm)
		case !projectIsActive(vm, now):
			quiet = append(quiet, vm)
		case vm.Working > 0 || vm.Attention:
			going = append(going, vm)
		default:
			active = append(active, vm)
		}
	}
	var groups []projectGroupVM
	if len(going) > 0 {
		sortRows(going, less)
		groups = append(groups, newProjectGroupVM("now", "Going on now", "activity", "An agent is at work, or something needs you", going))
	}
	if len(active) > 0 {
		sortRows(active, less)
		groups = append(groups, newProjectGroupVM("active", "Active", "activity", "A session or a task in the last 30 days", active))
	}
	if len(quiet) > 0 {
		sortRows(quiet, less)
		g := newProjectGroupVM("quiet", "Quiet", "moon", "No session and no task in the last 30 days", quiet)
		g.Folded, g.Open = true, filtered || len(going)+len(active) == 0
		groups = append(groups, g)
	}
	if len(retired) > 0 {
		sortRows(retired, less)
		g := newProjectGroupVM("retired", "Retired", "archive", "Historical projects kept for lineage", retired)
		g.Folded, g.Open = true, filtered
		groups = append(groups, g)
	}
	return groups
}

// projectPulseDays is how many days a project's pulse goes back, today
// included.
const projectPulseDays = 14

// projectShapes makes the first band's rows cards and every other band's one
// line each: a project with something going on is worth a card, whose two small
// pictures say what it is made of and how busy it has been before any word is
// read, and a hundred others are a list to find a name in. A band that stands
// open keeps the pulse. A pulse that could not be read leaves the row without
// one, never the page.
func (s *Service) projectShapes(ctx context.Context, groups []projectGroupVM, now time.Time) {
	from := localMidnight(now).AddDate(0, 0, 1-projectPulseDays)
	started, err := store.SessionStartsByProject(ctx, s.db(ctx), from, projectPulseDays)
	if err != nil {
		s.logger.Warn("console: projects: sessions a day", "error", err)
	}
	for i := range groups {
		g := &groups[i]
		g.Cards, g.Lines = g.Key == "now", g.Key != "now"
		for j := range g.Rows {
			row := &g.Rows[j]
			row.Card, row.Line = g.Cards, g.Lines
			if row.seedling {
				row.Stage = "" // most of them are, so a card and a line say nothing of it
			}
			if err == nil && !g.Folded && !row.Locked {
				row.Pulse = projectPulse(started[row.Slug])
			}
			if g.Cards {
				row.Mix = projectMix(*row)
			}
		}
	}
}

// projectPulse draws the sessions a project started on each day as bars, the
// newest at the right: nil is a project that started none. Its scale is the
// project's own busiest day, and at least four, so a day with one session
// never fills the box.
func projectPulse(days []int) template.HTML {
	const width, height, pitch, bar = 76.0, 22.0, 5.5, 4.0 // bar is the stroke's width in screen-projects.css
	counts := make([]int, projectPulseDays)
	copy(counts, days)
	top, total := 4, 0
	for _, n := range counts {
		top, total = max(top, n), total+n
	}
	says := fmt.Sprintf("%s started in %d days, %d today", plural(total, "session", "sessions"), projectPulseDays, counts[len(counts)-1])
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="project-pulse" viewBox="0 0 %g %g" role="img"><title>%s</title>`, width, height, says)
	// One shape for the days with none, one for those with some, one for
	// today: a board of a hundred cards is not a thousand and a half bars.
	var none, some, today strings.Builder
	for i, n := range counts {
		h, shape := 2.0, &none
		if n > 0 {
			h, shape = 3+(height-3)*float64(n)/float64(top), &some
			if i == len(counts)-1 {
				shape = &today
			}
		}
		fmt.Fprintf(shape, "M%g %gv-%.3g", float64(i)*pitch+bar/2, height, h)
	}
	for _, p := range []struct {
		class string
		shape *strings.Builder
	}{{"is-none", &none}, {"is-some", &some}, {"is-today", &today}} {
		if p.shape.Len() > 0 {
			fmt.Fprintf(&b, `<path class="%s" d="%s"/>`, p.class, p.shape)
		}
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// projectMix draws a project's open tasks as one bar in the order an owner
// asks for them: under way, stuck, ready, waiting on the owner, waiting on
// somebody else, blocked. The words under it say the numbers, so the bar is a
// picture alone. A project with nothing open has an empty one.
func projectMix(vm projectRowVM) template.HTML {
	yours := min(vm.OwnerGates, vm.Waiting)
	parts := []struct {
		key string
		n   int
	}{
		{"in-progress", vm.InProgress}, {"stuck", vm.Lapsed + vm.Unclaimed}, {"ready", vm.Ready},
		{"yours", yours + vm.Proposed}, {"waiting", vm.Waiting - yours}, {"blocked", vm.Blocked},
	}
	total := 0
	for _, p := range parts {
		total += p.n
	}
	var b strings.Builder
	b.WriteString(`<svg class="project-mix" viewBox="0 0 100 5" preserveAspectRatio="none" aria-hidden="true">`)
	at := 0
	for _, p := range parts {
		if p.n == 0 {
			continue
		}
		fmt.Fprintf(&b, `<rect data-mix="%s" x="%.2f" width="%.2f" height="5"/>`, p.key,
			100*float64(at)/float64(total), 100*float64(p.n)/float64(total))
		at += p.n
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// familyGroups is the Family view: each shared-briefing family (a parent row
// followed by its indented children), then Standalone, then Retired, folded.
// A locked row has no family it can show, so it is standalone.
func familyGroups(rows []projectRowVM, vmBySlug map[string]projectRowVM, childrenOf map[string][]string,
	isParent map[string]bool, memoriesBySlug map[string]int, less func(a, b projectRowVM) bool, filtered bool) []projectGroupVM {
	var standalone, retired []projectRowVM
	for _, vm := range rows {
		switch {
		case vm.Retired:
			retired = append(retired, vm)
		case !vm.Locked && (vm.Child || isParent[vm.Slug]):
			// placed into family bands below
		default:
			standalone = append(standalone, vm)
		}
	}

	var groups []projectGroupVM
	parents := make([]string, 0, len(isParent))
	for slug := range isParent {
		parents = append(parents, slug)
	}
	sort.Strings(parents)
	// Order the family bands by their parent row under the active sort.
	sort.SliceStable(parents, func(i, j int) bool {
		return less(vmBySlug[parents[i]], vmBySlug[parents[j]])
	})
	for _, parent := range parents {
		var band []projectRowVM
		if pv, ok := vmBySlug[parent]; ok && !pv.Retired {
			band = append(band, pv)
		}
		kids := make([]projectRowVM, 0, len(childrenOf[parent]))
		for _, cs := range childrenOf[parent] {
			if cv, ok := vmBySlug[cs]; ok && !cv.Retired {
				cv.Indent = true
				kids = append(kids, cv)
			}
		}
		sortRows(kids, less)
		band = append(band, kids...)
		if len(band) == 0 {
			continue // whole family filtered out by the query
		}
		groups = append(groups, newProjectGroupVM(
			"family-"+parent,
			parent+" · shared briefing",
			"folder-tree",
			familyNote(memoriesBySlug[parent], len(kids)),
			band,
		))
	}

	if len(standalone) > 0 {
		sortRows(standalone, less)
		groups = append(groups, newProjectGroupVM("standalone", "Standalone", "box", "Independent projects", standalone))
	}
	if len(retired) > 0 {
		sortRows(retired, less)
		g := newProjectGroupVM("retired", "Retired by split", "archive", "Historical projects kept for lineage", retired)
		g.Folded, g.Open = true, filtered
		groups = append(groups, g)
	}
	return groups
}

// projectIsActive reports whether a row belongs in the Activity view's Active
// band: a live agent, or activity within projectQuietAfter of now.
func projectIsActive(vm projectRowVM, now time.Time) bool {
	return vm.Working > 0 || (!vm.LastActive.IsZero() && now.Sub(vm.LastActive) <= projectQuietAfter)
}

// newProjectGlobalVM draws the global scope's row as the shared-context line.
func newProjectGlobalVM(vm projectRowVM) *projectGlobalVM {
	g := &projectGlobalVM{Memories: vm.Memories, Notes: vm.Notes, ReachRate: vm.ReachRate, HasReach: vm.HasReach}
	g.Line = plural(g.Memories, "memory", "memories") + ", " + plural(g.Notes, "note", "notes")
	if g.HasReach {
		g.Line += fmt.Sprintf(", reach %d%%", g.ReachRate)
	}
	return g
}

// newLockedRowVM is a locked project's row: what its tally holds and nothing
// more. No description, isolation, star, reach or stage is read for it.
func newLockedRowVM(t store.ProjectTally) projectRowVM {
	return projectRowVM{
		Slug: t.Slug, Name: t.Name, Locked: true, TileIcon: "lock",
		Sessions: t.Sessions, OpenTasks: t.OpenTasks, Memories: t.Memories, Notes: t.Notes,
		LastActive: t.LastActive,
	}
}

// newProjectRowVM projects a board row + its registry metadata into a display
// row, assigning a family role and a role-based tile (language is not tracked,
// so the tile reflects structure: parent/global/retired/leaf).
func newProjectRowVM(b store.ProjectBoardRow, p core.Project, parent bool) projectRowVM {
	vm := projectRowVM{
		Slug:         b.Project,
		Name:         p.Name,
		Description:  p.Description,
		ParentSlug:   p.ParentSlug,
		Global:       b.Project == "",
		Parent:       parent,
		Child:        p.ParentSlug != "",
		Retired:      p.Retired(),
		Favorite:     p.Favorite,
		Unregistered: b.Unregistered,
		Isolation:    isolationOf(p),
		Working:      b.LiveSessions,
		Sessions:     b.Sessions,
		OpenTasks:    b.OpenTasks,
		Ready:        b.Ready,
		InProgress:   b.InProgress,
		Lapsed:       b.Lapsed,
		Unclaimed:    b.Unclaimed,
		Blocked:      b.Blocked,
		Waiting:      b.Waiting,
		GatesOpen:    b.GatesOpen,
		Proposed:     b.Proposed,
		Memories:     b.Memories,
		Notes:        b.Notes,
		ReachRate:    b.ReachRate,
		Surfaced:     b.Surfaced,
		Active:       b.Active,
		HasReach:     b.Active > 0,
		LastActive:   b.LastActive,
		TokensTotal:  b.TokensTotal,
	}
	if b.LastTask.After(vm.LastActive) {
		vm.LastActive = b.LastTask
	}
	if vm.Name == "" {
		vm.Name = b.Project
	}
	switch {
	case vm.Global:
		vm.Name = "global"
		vm.TileClass, vm.TileIcon = "grp", "database"
	case vm.Retired:
		vm.TileClass, vm.TileIcon = "", "archive"
	case parent:
		vm.TileClass, vm.TileIcon = "grp", "folder-tree"
	default:
		vm.TileClass, vm.TileIcon = "", "box"
	}
	return vm
}

// newProjectGroupVM rolls the same strict project metrics up to a visible
// family band. Reach is recomputed from surfaced/active counts rather than
// averaging row percentages, so one tiny project cannot outweigh a large one.
func newProjectGroupVM(key, label, icon, note string, rows []projectRowVM) projectGroupVM {
	g := projectGroupVM{Key: key, Label: label, Icon: icon, Count: len(rows), Note: note, Rows: rows}
	var surfaced, active, reached int
	for _, row := range rows {
		g.Working += row.Working
		g.OpenTasks += row.OpenTasks
		g.Blocked += row.Blocked
		g.Waiting += row.Waiting
		g.PlansMoving += row.PlansMoving
		if row.Attention {
			g.Attention++
		}
		g.Memories += row.Memories
		g.Notes += row.Notes
		g.TokensTotal += row.TokensTotal
		surfaced += row.Surfaced
		active += row.Active
		reached += row.couldSurfaced
		g.Reachable += row.could
		if row.Unregistered {
			g.Unregistered++
		}
	}
	g.HasReach = active > 0
	g.ReachRate = percent(surfaced, active)
	g.ReachOfReachable = percent(reached, g.Reachable)
	return g
}

// projectNeedsAttention is what the board's attention chip means: something
// in an open project waits on the owner or is stuck -- a claim that lapsed, a
// task marked in progress that no claim holds, an open gate that names the
// owner, a captured plan or a proposed task awaiting approval, or data under a
// slug the project registry does not know. Work that waits on other work is
// ordinary plan sequencing, not a reason: blocked tasks never flag a project.
// Neither does a gate on somebody else or an event, which the work line counts
// as waiting on people. A locked row is not read, so it is never
// judged.
func projectNeedsAttention(row projectRowVM) bool {
	if row.Retired || row.Locked || row.Global {
		return false
	}
	return row.Lapsed > 0 || row.Unclaimed > 0 || row.OwnerGates > 0 || row.PlansAwaiting > 0 || row.Proposed > 0 ||
		row.Unregistered
}

// projectWorkFacts is what the board reads about a project's work beyond its
// board row: its plans with a step still open and how many of those moved
// within planStalledAfter (store.AllPlanRollups), its captured plans awaiting
// approval, its open gates that wait on the owner, and lockedBlocked, the tasks ready on this request's handle that
// unfinished work in a locked project blocks.
type projectWorkFacts struct {
	plansActive   int
	plansMoving   int
	awaiting      int
	ownerGates    int
	ownerWaiting  int // the owner gates of tasks no live claim holds: the ones Waiting counts
	lockedBlocked int
}

// projectWork gathers projectWorkFacts for every project, through the
// request's handle: a locked project's plans and captures are absent from the
// read itself. While a project is locked, the ready tasks its unfinished work
// blocks move from ready to blocked, by the Tasks page's rule
// (markLockedBlockers): the filtered handle hides a locked project's tasks and
// their dependency edges, so the main handle is asked for those blockers'
// projects alone, never their content.
func (s *Service) projectWork(ctx context.Context, locked []string, now time.Time) (map[string]projectWorkFacts, error) {
	out := map[string]projectWorkFacts{}
	rollups, err := store.AllPlanRollups(ctx, s.db(ctx))
	if err != nil {
		return nil, err
	}
	for _, p := range rollups {
		if p.Done >= p.Total {
			continue // every step closed: shipped, not in motion
		}
		f := out[p.Project]
		f.plansActive++
		if now.Sub(p.LastActivity) <= planStalledAfter {
			f.plansMoving++
		}
		out[p.Project] = f
	}
	captures, err := store.NotesByTag(ctx, s.db(ctx), "", plans.TagPlan)
	if err != nil {
		return nil, err
	}
	for _, n := range captures {
		if plans.StatusFromTags(n.Tags) == plans.StatusPresented {
			f := out[n.Project]
			f.awaiting++
			out[n.Project] = f
		}
	}
	queue, err := store.OwnerQueueTasks(ctx, s.db(ctx))
	if err != nil {
		return nil, err
	}
	for _, t := range queue {
		if ownerGateOpen(t) {
			f := out[t.ProjectSlug]
			f.ownerGates++
			if !t.ClaimLive(now) {
				f.ownerWaiting++
			}
			out[t.ProjectSlug] = f
		}
	}
	if len(locked) == 0 {
		return out, nil
	}
	ready, err := store.ReadyTaskProjects(ctx, s.db(ctx))
	if err != nil || len(ready) == 0 {
		return out, err
	}
	ids := make([]string, 0, len(ready))
	for id := range ready {
		ids = append(ids, id)
	}
	by, err := store.OpenBlockerProjects(ctx, s.writeDB(), ids, locked)
	if err != nil {
		return nil, err
	}
	for id := range by {
		f := out[ready[id]]
		f.lockedBlocked++
		out[ready[id]] = f
	}
	return out, nil
}

// apply folds the facts into a row and draws its work line and its needs.
func (f projectWorkFacts) apply(vm *projectRowVM) {
	moved := min(f.lockedBlocked, vm.Ready)
	vm.Ready -= moved
	vm.Blocked += moved
	vm.PlansActive, vm.PlansMoving, vm.PlansAwaiting = f.plansActive, f.plansMoving, f.awaiting
	vm.OwnerGates = f.ownerGates
	vm.Attention = projectNeedsAttention(*vm)
	if vm.Attention {
		vm.Needs = projectNeeds(*vm)
	}
	vm.Work = projectWorkLine(*vm, f.ownerWaiting)
}

// projectWorkLine is a row's work line, plans first: "2 plans moving, 1 in
// progress, 3 ready". Each phrase is a word of the task vocabulary
// (taskwords.go); a row with no open work has none. The gates that wait on the
// owner (yours) are its need's to count, right beside the line, so the line
// counts only the tasks that wait beside them.
func projectWorkLine(vm projectRowVM, yours int) []projectBit {
	var bits []projectBit
	if vm.PlansMoving > 0 {
		bits = append(bits, projectBit{Key: "plans", Text: plural(vm.PlansMoving, "plan moving", "plans moving"),
			Hint: "A plan with a step still open that moved in the last 7 days"})
	}
	if stalled := vm.PlansActive - vm.PlansMoving; stalled > 0 {
		bits = append(bits, projectBit{Key: "stalled", Text: plural(stalled, "plan stalled", "plans stalled"),
			Hint: "A plan with a step still open and nothing moved in 7 days"})
	}
	bits = append(bits, taskBits(vm.InProgress, vm.Ready, vm.Blocked, max(vm.Waiting-yours, 0))...)
	if n := len(bits); yours > 0 && n > 0 && bits[n-1].Key == wordWaiting {
		bits[n-1].Text = fmt.Sprintf("%d behind a gate", vm.Waiting-yours)
		bits[n-1].Hint = "A step a waiting gate holds, or a gate on somebody else"
	}
	return bits
}

// taskBits words open-task counts: in progress, ready, blocked, waiting on
// a gate, each only when there is one.
func taskBits(inProgress, ready, blocked, waiting int) []projectBit {
	var bits []projectBit
	for _, b := range []struct {
		n               int
		key, text, hint string
	}{
		{inProgress, wordInProgress, "in progress", "Claimed by an agent"},
		{ready, wordReady, "ready", "Nothing unfinished before it: an agent can claim it now"},
		{blocked, wordBlocked, "blocked", "Waits on unfinished work before it"},
		{waiting, wordWaiting, "waiting on a gate", "A gate, or a step a waiting gate holds"},
	} {
		if b.n > 0 {
			bits = append(bits, projectBit{Key: b.key, Text: fmt.Sprintf("%d %s", b.n, b.text), Hint: b.hint})
		}
	}
	return bits
}

// projectNeeds says why a row needs attention, in the task vocabulary's words
// and tones. Data the registry does not know is the row's role badge instead.
func projectNeeds(vm projectRowVM) []projectBit {
	var bits []projectBit
	if vm.Lapsed > 0 {
		bits = append(bits, projectBit{Key: wordLapsed, Tone: "danger", Text: plural(vm.Lapsed, "claim lapsed", "claims lapsed"),
			Hint: "In progress, but its holder's lease ran out: any agent can claim it"})
	}
	if vm.Unclaimed > 0 {
		bits = append(bits, projectBit{Key: wordUnclaimed, Tone: "danger", Text: plural(vm.Unclaimed, "unclaimed task", "unclaimed tasks"),
			Hint: "Marked in progress without a claim: any agent can claim it"})
	}
	if vm.OwnerGates > 0 {
		bits = append(bits, projectBit{Key: "gate", Tone: "warn", Text: plural(vm.OwnerGates, "gate waits on you", "gates wait on you"),
			Hint: "A task waits for your answer or your action"})
	}
	if vm.PlansAwaiting > 0 {
		bits = append(bits, projectBit{Key: "approval", Tone: "warn", Text: plural(vm.PlansAwaiting, "plan awaiting approval", "plans awaiting approval"),
			Hint: "A captured plan, presented and awaiting your approval"})
	}
	if vm.Proposed > 0 {
		bits = append(bits, projectBit{Key: wordProposed, Tone: "warn", Text: plural(vm.Proposed, "task proposed", "tasks proposed"),
			Hint: "Proposed through a control view: nobody claims it until you approve it"})
	}
	return bits
}

// boardTaskLine is the Tasks tile's line over the rows shown.
func boardTaskLine(d projectsData) string {
	var parts []string
	for _, b := range taskBits(d.InProgress, d.Ready, d.Blocked, d.Waiting) {
		parts = append(parts, b.Text)
	}
	if d.Lapsed > 0 {
		parts = append(parts, plural(d.Lapsed, "claim lapsed", "claims lapsed"))
	}
	if d.Unclaimed > 0 {
		parts = append(parts, plural(d.Unclaimed, "unclaimed", "unclaimed"))
	}
	if d.Proposed > 0 {
		parts = append(parts, fmt.Sprintf("%d proposed", d.Proposed))
	}
	if d.LockedTasks > 0 {
		parts = append(parts, fmt.Sprintf("%d in locked projects", d.LockedTasks))
	}
	if len(parts) == 0 {
		return "nothing open"
	}
	return strings.Join(parts, " \u00b7 ")
}

// boardPlanLine is the Plans tile's line over the rows shown.
func boardPlanLine(d projectsData) string {
	var parts []string
	if d.PlansActive == 0 {
		parts = append(parts, "no plan has an open step")
	} else {
		parts = append(parts, fmt.Sprintf("of %d with open steps", d.PlansActive))
		if stalled := d.PlansActive - d.PlansMoving; stalled > 0 {
			parts = append(parts, fmt.Sprintf("%d stalled", stalled))
		}
	}
	if d.PlansAwaiting > 0 {
		parts = append(parts, fmt.Sprintf("%d awaiting approval", d.PlansAwaiting))
	}
	return strings.Join(parts, " \u00b7 ")
}

// familyNote describes a shared-briefing band: the parent injects its active
// memories into each child.
func familyNote(parentMemories, children int) string {
	if children == 0 {
		return ""
	}
	return fmt.Sprintf("parent hands %s to %s",
		plural(parentMemories, "memory", "memories"), plural(children, "child", "children"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// few is how many of n rows a short list draws when it aims for shown: all of
// them when only one would be left out, since "1 more" costs the line the row
// itself would have taken.
func few(shown, n int) int {
	if n <= shown+1 {
		return n
	}
	return shown
}

// boardLess is the row comparator a view sorts with: projectLess, except that
// the Activity view's default Recent puts what needs attention first, then
// starred projects, then those with a live agent, then the most recent.
func boardLess(group, sortKey string) func(a, b projectRowVM) bool {
	less := projectLess(sortKey)
	if group != "activity" || sortKey != "recent" {
		return less
	}
	return func(a, b projectRowVM) bool {
		if a.Attention != b.Attention {
			return a.Attention
		}
		if a.Favorite != b.Favorite {
			return a.Favorite
		}
		if (a.Working > 0) != (b.Working > 0) {
			return a.Working > 0
		}
		return less(a, b)
	}
}

// projectLess builds the row comparator for a sort key: recent = most recent
// activity first, coverage = highest reach first, name = slug ascending,
// favorites = starred first (then most recent activity).
func projectLess(sortKey string) func(a, b projectRowVM) bool {
	switch sortKey {
	case "favorites":
		return func(a, b projectRowVM) bool {
			if a.Favorite != b.Favorite {
				return a.Favorite
			}
			if !a.LastActive.Equal(b.LastActive) {
				return a.LastActive.After(b.LastActive)
			}
			return a.Slug < b.Slug
		}
	case "coverage":
		return func(a, b projectRowVM) bool {
			if a.ReachRate != b.ReachRate {
				return a.ReachRate > b.ReachRate
			}
			return a.Slug < b.Slug
		}
	case "name":
		return func(a, b projectRowVM) bool { return a.Slug < b.Slug }
	default: // recent
		return func(a, b projectRowVM) bool {
			if !a.LastActive.Equal(b.LastActive) {
				return a.LastActive.After(b.LastActive)
			}
			return a.Slug < b.Slug
		}
	}
}

func sortRows(rows []projectRowVM, less func(a, b projectRowVM) bool) {
	sort.SliceStable(rows, func(i, j int) bool { return less(rows[i], rows[j]) })
}

// matchesQuery reports whether a row matches a lowercased free-text filter over
// its slug, name, and description. An empty query matches everything.
func matchesQuery(vm projectRowVM, q string) bool {
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(vm.Slug), q) ||
		strings.Contains(strings.ToLower(vm.Name), q) ||
		strings.Contains(strings.ToLower(vm.Description), q)
}
