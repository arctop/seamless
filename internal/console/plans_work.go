package console

// The Work board's frame (plan:console-next, step S2). Plans, Tasks and a
// project's Plans & tasks tab are one board: a scope (every project, or one)
// and a lens (Plans, Loose tasks, Shipped). Each address keeps the lens it
// always opened; this file is what the three draw in common, above their
// rows:
//
//   - the lenses, as links that keep the scope (workLenses);
//   - what waits on the owner in the scope, first in every lens (workWaits).
//
// The rows that wait are the needs model's items (needsItems), the list Home
// draws, so the board never keeps a second list of what waits. A row names
// its item as Home's row does (homeTitle, homeSub, homeKinds) and leads to
// the item on Home, where the evidence is. A decision the board's own rows
// always took with what the row shows (a gate's answer, a claim's release,
// a plan's approval) is made in place, on the route and in the words Home
// uses (homeDecisions); every other kind is read on Home first.

import (
	"net/http"
	"net/url"
	"time"

	"github.com/arctop/seamless/internal/needs"
)

// The lenses.
const (
	workLensPlans   = "plans"
	workLensTasks   = "tasks"
	workLensShipped = "shipped"
)

// workLensParam is the query parameter that names the Shipped lens on Plans.
const workLensParam = "lens"

// workLens is one lens of the board, as a link.
type workLens struct {
	Key, Label, Href, Title string
	On                      bool
}

// workWait is one row that waits on the owner.
type workWait struct {
	// ID is the item's id (needs.Item.ID); Dom the row's element id, stable,
	// so a live refresh keeps the row and its focus.
	ID, Dom, Kind string
	// Href is the item on Home.
	Href        string
	Label, Icon string
	// Mark is the row\'s state mark, in the task rows\' vocabulary.
	Mark       string
	Title, Sub string
	// What is what must happen before a gate is cleared, in the agent's
	// words, and Question what the agent asks, "" for none. An answer is
	// given on the row only because the row says both.
	What      string
	Question  string
	Since     time.Time
	Blocking  bool
	Decisions []homeDecision
}

// workFrame is what the board draws above its rows.
type workFrame struct {
	Lens   string
	Lenses []workLens
	// Scoped says the frame is one project's, Project which (its label).
	Scoped  bool
	Project string
	// Tab says the frame stands on a project's page, where the lenses lead
	// to the board with the project as its scope.
	Tab   bool
	Waits []workWait
}

// workInPlace is the decisions a row of the board takes itself: what the
// row shows is all the decision acts on. A held write, a proposed task, an
// access request and the rest are read whole on Home before they are
// decided.
var workInPlace = map[string]bool{
	needs.Gates + " " + needs.Clear:       true,
	needs.Lapsed + " " + needs.Release:    true,
	needs.Unclaimed + " " + needs.Release: true,
	needs.Plans + " " + needs.Approve:     true,
}

// workKinds is the kinds of item the board draws with every project in
// scope: the ones about a task or a plan. With one project in scope the
// board draws every item of that project Home draws.
var workKinds = map[string]bool{
	needs.Gates: true, needs.Proposed: true, needs.Plans: true, needs.Lapsed: true, needs.Unclaimed: true,
}

// workNoProject is the kinds that belong to no project, whose empty project
// is therefore not the global scope.
var workNoProject = map[string]bool{needs.Locks: true, needs.Device: true}

// workLenses is the three lenses under a scope: project is the scope's
// ?project= value, "" for every project.
func workLenses(on, project string) []workLens {
	scope := url.Values{}
	if project != "" {
		scope.Set("project", project)
	}
	shipped := url.Values{workLensParam: {workLensShipped}}
	if project != "" {
		shipped.Set("project", project)
	}
	return []workLens{
		{Key: workLensPlans, Label: "Plans", Href: "/console/plans" + encodeQS(scope), On: on == workLensPlans,
			Title: "Every plan still open, one line each, by state"},
		{Key: workLensTasks, Label: "Loose tasks", Href: "/console/tasks" + encodeQS(scope), On: on == workLensTasks,
			Title: "The tasks outside a plan, by state"},
		{Key: workLensShipped, Label: "Shipped", Href: "/console/plans" + encodeQS(shipped), On: on == workLensShipped,
			Title: "The plans whose every step closed"},
	}
}

// workWaitDom is a waiting row's element id.
func workWaitDom(id string) string { return "ww-" + homeDom(id)[len("hq-"):] }

// workTaskKinds is the kinds the Loose tasks lens draws itself, as rows of
// its list's first groups (Needs you, Proposed), each decided on its row: the
// frame leaves them out there, so no task stands twice on the page.
var workTaskKinds = map[string]bool{
	needs.Gates: true, needs.Proposed: true, needs.Lapsed: true, needs.Unclaimed: true,
}

// workWaits is the rows that wait on the owner in a scope, oldest first, as
// Home orders them. scoped with project "" is the global scope. ret is the
// page that draws them, where a decision made in place lands; skip is the
// kinds the page draws as rows of its own.
func (s *Service) workWaits(r *http.Request, project string, scoped bool, ret string, skip map[string]bool) []workWait {
	var items []needs.Item
	for _, it := range s.needsItems(r) {
		if _, drawn := homeKinds[it.Kind]; !drawn || skip[it.Kind] {
			continue
		}
		// An item of no project is not one of the global scope: a lock's
		// declaration and a device's pairing are Home's alone.
		if scoped && (it.Project != project || workNoProject[it.Kind]) {
			continue
		}
		if !scoped && !workKinds[it.Kind] {
			continue
		}
		items = append(items, it)
	}
	byID := make(map[string]needs.Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	var out []workWait
	for _, row := range homeRows(items) {
		it := byID[row.ID]
		w := workWait{ID: it.ID, Dom: workWaitDom(it.ID), Kind: it.Kind, Href: row.Href, Label: row.Label, Icon: row.Icon,
			Title: row.Title, Sub: row.Sub, Since: row.Since, Blocking: it.Blocks}
		switch it.Kind {
		case needs.Lapsed:
			w.Mark = "lapsed"
		case needs.Unclaimed:
			w.Mark = "claimless"
		case needs.Proposed:
			w.Mark = "proposed"
		default:
			w.Mark = "gate"
		}
		w.What = it.Value("what")
		if it.Question != nil {
			w.Question = it.Question.Value
		}
		decisions, _ := homeDecisions(it, "", nil)
		for _, d := range decisions {
			if d.Post == "" || !workInPlace[it.Kind+" "+d.Name] {
				continue
			}
			// The board's own form: the route and the words are Home's, the
			// landing is this page at the row, and nothing names Home's item,
			// so the route answers as it does for its own screen.
			var fields []needField
			for _, f := range d.Fields {
				switch f.Name {
				case homeItemField, homeHashField, homeNextField, "next":
				default:
					fields = append(fields, f)
				}
			}
			d.Fields = append(fields, needField{"next", ret + "#" + w.Dom})
			w.Decisions = append(w.Decisions, d)
		}
		out = append(out, w)
	}
	return out
}

// workFrameFor is the frame of one lens of the board for a request: project
// is the scope's ?project= value ("" for every project), slug the project it
// names ("" for the global scope) and ret the address the page's own actions
// return to.
func (s *Service) workFrameFor(r *http.Request, lens, project, slug string, ret string) *workFrame {
	f := &workFrame{Lens: lens, Lenses: workLenses(lens, project), Scoped: project != ""}
	if f.Scoped {
		f.Project = planProjectLabel(slug)
	}
	var skip map[string]bool
	if lens == workLensTasks {
		skip = workTaskKinds
	}
	f.Waits = s.workWaits(r, slug, f.Scoped, ret, skip)
	return f
}

// planLineHref is an open plan on the Plans lens, at its line: the board with
// the plan's project as its scope, which opens the line the address names
// (page-plan-steps.js). A plan whose every step closed has no line there.
func planLineHref(project, slug string) string {
	return "/console/plans?project=" + url.QueryEscape(planProjectParam(project)) + "#" + planAnchor(project, slug)
}
