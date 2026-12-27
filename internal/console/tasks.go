package console

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// taskRow is a display projection of a task.
type taskRow struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Project  string     `json:"project"`
	Status   string     `json:"status"`
	Favorite bool       `json:"favorite,omitempty"`
	Deps     int        `json:"deps"`
	Account  string     `json:"account,omitempty"` // restricted account that created it ("" = owner)
	Created  time.Time  `json:"created"`
	Closed   *time.Time `json:"closed,omitempty"`
	Blockers []blocker  `json:"blockers,omitempty"`
	// LockedBlockers are the unfinished blockers this request's handle does
	// not hold because they sit in a locked project it does not read:
	// that project's slug, once per blocker, never the
	// blocker itself. nil while nothing is locked -- absent from the JSON.
	LockedBlockers []string `json:"lockedBlockers,omitempty"`
	// MayContain is the task's provenance stamps, set only where a list shows
	// them (a project page's came-from filter, camefrom.go).
	MayContain []core.Stamp `json:"mayContain,omitempty"`
	// Kind is "gate" for a gate-kind task and "" for a step; Gate is what the
	// task waits on outside Seamless, nil when nothing.
	Kind string        `json:"kind,omitempty"`
	Gate *taskGateView `json:"gate,omitempty"`
	// ClaimedBy is the session id the claim names ("" for none), ClaimLive
	// whether that claim is live as of the read (core.Task.ClaimLive, the
	// only authority on held), and Holder the session it resolved to, set
	// where a list names holders (the Tasks rail's in progress group).
	ClaimedBy string       `json:"claimedBy,omitempty"`
	ClaimLive bool         `json:"claimLive,omitempty"`
	Holder    *taskSession `json:"holder,omitempty"`
	// Plan is the plan the task is a step of, "" for a task outside a plan:
	// the rail's plan chip.
	Plan string `json:"plan,omitempty"`
	// Updated is the task's last change. Untouched marks a ready task nothing
	// changed on for untouchedAfter or more (the Tasks page sets it).
	Updated   time.Time `json:"updated"`
	Untouched bool      `json:"untouched,omitempty"`
	// Lease says where a named claim's lease stands as of the read
	// (claimLease: "lease live, 12m left", "lapsed 3m ago"); LeaseExpiry is
	// the instant it names.
	Lease       string     `json:"lease,omitempty"`
	LeaseExpiry *time.Time `json:"leaseExpiry,omitempty"`
	// Since is when the task entered the state its word names (rowSince),
	// set where a list shows the time in state (the Tasks page).
	Since *time.Time `json:"since,omitempty"`
	// Proposed says the task is held for the owner's approval (FF5): its
	// word is proposed, but a step in progress keeps its own (wordFor).
	Proposed bool `json:"proposed,omitempty"`
	// dependsOn is the task's own dependencies, for a list that reads their
	// blockers after the fact (readRowBlockers); blockersRead says Blockers
	// is the row's whole set of unfinished blockers.
	dependsOn    []string
	blockersRead bool
}

// Word is the row's state in the owner's words (taskwords.go).
func (r taskRow) Word() taskWord {
	return wordFor(taskFacts{
		Status: r.Status, Gate: r.Kind == string(core.TaskKindGate), WaitsOn: r.WaitsOn(),
		Blocked: r.BlockedBy(), Holder: r.ClaimedBy != "", Live: r.ClaimLive, Proposed: r.Proposed,
	})
}

// LeaseLapsed reports a named claim whose lease ran out: the rail shows its
// lease line in the lapsed tone.
func (r taskRow) LeaseLapsed() bool { return r.Lease != "" && !r.ClaimLive }

// LeaseLeft is what a live claim's lease has left ("12m left"), "" for a
// row no live claim holds.
func (r taskRow) LeaseLeft() string {
	if !r.ClaimLive || r.LeaseExpiry == nil {
		return ""
	}
	return leaseLeft(*r.LeaseExpiry, time.Now())
}

// task is the row as the task facts the owner's queue reads (ownerGateOpen,
// looseClaim): its kind, status, gate and claim.
func (r taskRow) task() core.Task {
	t := core.Task{ID: r.ID, Status: core.TaskStatus(r.Status), Kind: core.TaskKind(r.Kind),
		ClaimedBy: r.ClaimedBy, LeaseExpiresAt: r.LeaseExpiry, PlanSlug: r.Plan, ProjectSlug: r.Project}
	if r.Kind == "" {
		t.Kind = core.TaskKindStep
	}
	if g := r.Gate; g != nil {
		t.Gate = core.TaskGate{Who: g.Who, What: g.What, Decision: g.Decision, ReadyWhen: g.ReadyWhen,
			ClearedAt: g.ClearedAt, ClearedBy: g.ClearedBy, Note: g.Note}
	}
	return t
}

// FirstBlocker is the row's oldest unfinished blocker it names, nil for none.
func (r taskRow) FirstBlocker() *blocker {
	if len(r.Blockers) == 0 {
		return nil
	}
	return &r.Blockers[0]
}

// InState is the row's time in its state as the rail shows it ("ready 12d",
// "in progress 2h"), a <time> whose title is the instant; "" when the list
// read no Since.
func (r taskRow) InState() template.HTML {
	if r.Since == nil || r.Since.IsZero() {
		return ""
	}
	word, ok := stateWords[r.Word().Key]
	if !ok {
		word = r.Word().Text
	}
	return timeAs(*r.Since, word+" "+agoAt(*r.Since, time.Now()))
}

// stateWords name each word's state for the time in it: a claim that lapsed
// or was never taken is a task started, not one in progress.
var stateWords = map[string]string{
	wordReady: "ready", wordInProgress: "in progress", wordLapsed: "started", wordUnclaimed: "started",
	wordBlocked: "blocked", wordWaiting: "waiting", wordDone: "done", wordDropped: "dropped",
	wordProposed: "proposed",
}

// taskGateView is a task's gate as the console shows it (core.TaskGate).
type taskGateView struct {
	Who       string     `json:"who"`
	What      string     `json:"what"`
	Decision  string     `json:"decision,omitempty"`
	ReadyWhen string     `json:"readyWhen,omitempty"`
	Open      bool       `json:"open"`
	ClearedAt *time.Time `json:"clearedAt,omitempty"`
	ClearedBy string     `json:"clearedBy,omitempty"`
	Note      string     `json:"note,omitempty"`
	// Mark identifies what the gate asks (store.GateMark). The form that
	// clears it posts the mark back, and a script does the same, so an
	// answer never clears a gate that asks something else by then.
	Mark string `json:"mark"`
	// Kind is the task's own kind, for the words on the button.
	Kind core.TaskKind `json:"-"`
}

// gateView projects a task's gate, nil when it has none.
func gateView(t core.Task) *taskGateView {
	if !t.Gate.Set() {
		return nil
	}
	g := t.Gate
	return &taskGateView{
		Kind: t.Kind,
		Who:  g.Who, What: g.What, Decision: g.Decision, ReadyWhen: g.ReadyWhen, Open: g.Open(),
		ClearedAt: g.ClearedAt, ClearedBy: g.ClearedBy, Note: g.Note, Mark: store.GateMark(g),
	}
}

// taskKind is a task's kind as the console carries it: "gate", or "" for a
// step (a step reads as every task always has).
func taskKind(t core.Task) string {
	if t.IsGate() {
		return string(core.TaskKindGate)
	}
	return ""
}

// BlockedBy counts every unfinished blocker of the row: the ones it names and
// the ones in locked projects.
func (r taskRow) BlockedBy() int { return len(r.Blockers) + len(r.LockedBlockers) }

// LockedIn is the locked projects the row's locked blockers sit in, once each.
func (r taskRow) LockedIn() []string { return slices.Compact(slices.Clone(r.LockedBlockers)) }

type blocker struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	Status string        `json:"status"`
	Kind   string        `json:"kind,omitempty"`
	Gate   *taskGateView `json:"gate,omitempty"`
	// project is the blocker's own project, which may be another than the
	// row's: the owner API names it then (phoneElsewhere).
	project string
}

// WaitsOn is who an entry of the people's rails waits on: its own open
// gate's who, else the who of each open gate blocking it, once each.
func (r taskRow) WaitsOn() []string {
	var who []string
	if r.Gate != nil && r.Gate.Open {
		who = append(who, r.Gate.Who)
	}
	for _, b := range r.Blockers {
		if b.Kind == string(core.TaskKindGate) && b.Gate != nil && !slices.Contains(who, b.Gate.Who) {
			who = append(who, b.Gate.Who)
		}
	}
	return who
}

// tasksData is the payload for the Tasks screen. List and View drive the
// HTML page only.
//
// The rails are the queue's groups (store/tasks_gates.go) under the page's
// filters: Ready, InProgress (every step in progress: held by a live claim,
// lapsed, or started with no claim), Blocked, Gates (gate-kind tasks, open
// or in progress: the people's queue) and Gated (steps waiting on people),
// the last two present only when they hold something; then Closed, one page
// of the done and dropped tasks, newest first, with ClosedMore the closed
// tasks this page does not show and ClosedTotal all of them. Counts counts
// them in the board's words (taskCounts).
//
// The page draws them as one list (plan:console-ux-pass UX 30, taskList):
// NeedsYou first, the tasks waiting on the owner as the needs model counts
// them (needs.go: a gate on the owner, a lapsed claim, a claimless start),
// plan steps included whatever the steps toggle says, then the rest by
// state. ClosedRecent is how many tasks closed in the last week.
type tasksData struct {
	Ready      []taskRow `json:"ready"`
	InProgress []taskRow `json:"inProgress"`
	Blocked    []taskRow `json:"blocked"`
	Gates      []taskRow `json:"gates,omitempty"`
	Gated      []taskRow `json:"gated,omitempty"`
	// Proposed is the tasks held for the owner's approval (FF5) that no other
	// rail holds (store.FilteredProposedTasks: a proposed step in progress
	// stays in progress), plan steps included whatever the steps toggle says:
	// the list's Waiting for your approval, right after Needs you.
	Proposed   []taskRow `json:"proposed,omitempty"`
	Closed     []taskRow `json:"closed"`
	ClosedMore int       `json:"closedMore"`
	// ClosedTotal is every closed task under the filters; ClosedPage and
	// ClosedPages say which page of them Closed is (closed=all).
	ClosedTotal int `json:"closedTotal"`
	ClosedPage  int `json:"closedPage"`
	ClosedPages int `json:"closedPages"`
	// Counts is the header's tally; Projects the projects with unfinished
	// tasks under the other filters, for the project menu.
	Counts   taskCounts         `json:"counts"`
	Projects []taskProjectCount `json:"projects"`
	// Filter is the state the page was read with, as its URL names it.
	Filter taskFilterJSON `json:"filter"`
	// ClosedRecent is how many tasks under the filters closed in the last
	// recentlyClosed: the list's Recently closed.
	ClosedRecent int `json:"closedRecent"`
	// NeedsYou is the list's first group, in its order: the tasks waiting on
	// the owner (taskList's Needs you).
	NeedsYou []taskRow `json:"needsYou"`
	// List is the page's one list, its groups in order. HTML only.
	List *taskList `json:"-"`
	// View is the page's controls (taskView). HTML only.
	View *taskView `json:"-"`
	// Item is a task's own page (itempage.go): set, the screen draws it
	// instead of the list. HTML only.
	Item *itemPage `json:"-"`
	// needSteps are the plan steps that wait on the owner while the list
	// keeps the plan steps out: the Needs you group holds them, no rail does.
	needSteps []taskRow
}

// listsAny reports a row in any rail.
func (d tasksData) listsAny() bool {
	return len(d.Ready)+len(d.InProgress)+len(d.Blocked)+len(d.Gates)+len(d.Gated)+len(d.Closed)+len(d.needSteps)+
		len(d.Proposed) > 0
}

// taskCounts is the Tasks header's tally, in the words the project board
// counts with (store.TaskCounts): InProgress is a live claim's alone, Lapsed
// and Unclaimed the steps in progress that none holds, Waiting the gates and
// the steps an open gate holds. Open is every unfinished task the rails show.
type taskCounts struct {
	Open       int `json:"open"`
	InProgress int `json:"inProgress"`
	Lapsed     int `json:"lapsed"`
	Unclaimed  int `json:"unclaimed"`
	Ready      int `json:"ready"`
	Blocked    int `json:"blocked"`
	Waiting    int `json:"waiting"`
	// Proposed is the tasks waiting for the owner's approval (FF5).
	Proposed int `json:"proposed,omitempty"`
}

// taskProjectCount is one entry of the project menu: a project ("" for the
// global scope) and its unfinished tasks under the other filters.
type taskProjectCount struct {
	Project string `json:"project"`
	Open    int    `json:"open"`
}

// taskFilterJSON is the page's state in its URL's words.
type taskFilterJSON struct {
	Project string `json:"project,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Steps   bool   `json:"steps,omitempty"`
	Q       string `json:"q,omitempty"`
	Closed  string `json:"closed,omitempty"`
	Page    int    `json:"page,omitempty"`
	Sort    string `json:"sort"`
	// Ready is "all" while the list draws every ready task (?ready=all).
	Ready string `json:"ready,omitempty"`
	// Show is the groups the page draws whole (?show=), as the URL names them.
	Show string `json:"show,omitempty"`
}

const closedLimit = 25

// recentlyClosed is how far back the list's Recently closed reaches.
const recentlyClosed = 7 * 24 * time.Hour

// readyShown is how many rows the list draws of each open group before it
// says how many more there are ("218 more ready: show them"): a group is
// read from its top, and the rest is one press away (?show=<group>).
const readyShown = 8

// closedFoldShown is how many rows the folded Recently closed draws: the
// last three, so a task just closed is there to reopen. All N closed tasks,
// at the list's foot, leads to the rest.
const closedFoldShown = 3

// untouchedAfter is how long a ready task sits with nothing changed on it
// before its rail row says so.
const untouchedAfter = 30 * 24 * time.Hour

// taskQuery is the Tasks page's state, read from its URL (parseTaskQuery).
// Every part is strict: a value the page cannot read is a 400 naming what it
// takes, never a quiet default.
type taskQuery struct {
	// Project is "" for every project, validate.GlobalProject for the global
	// scope, else a project's slug (?project=).
	Project string
	// Plan narrows to one plan's steps (?plan=). Steps includes the plan
	// steps beside the tasks outside a plan (?steps=1); the default list
	// leaves them out, which is what tasks_ready means for agents.
	Plan  string
	Steps bool
	// Loose keeps a search to the tasks outside a plan (?steps=0): a search
	// finds a plan's steps too unless it is said.
	Loose bool
	// Q is the text filter, trimmed (?q=): title, body, or id, a pasted
	// short id included.
	Q string
	// ClosedAll pages through every closed task (?closed=all), Page (1-based,
	// ?page=) at a time; without it the rail shows the newest closedLimit.
	ClosedAll bool
	Page      int
	// Sort orders the open groups: taskSortOldest, the default, is the order
	// agents claim in; taskSortNewest the newest-created first.
	Sort string
	// ReadyAll draws every ready task (?ready=all); without it the list draws
	// the first readyShown and says how many more there are. Show is the
	// groups the list draws whole (?show=, group keys with commas between
	// them, in the list's order): ready=all is show=ready by its older name.
	ReadyAll bool
	Show     []string
}

// shows reports that the list draws every row of the group key.
func (q taskQuery) shows(key string) bool {
	return slices.Contains(q.Show, key) || (key == taskGroupReady && q.ReadyAll)
}

// showing is q with the group key drawn whole (on), or capped again.
func (q taskQuery) showing(key string, on bool) taskQuery {
	o := q
	o.Show = nil
	for _, k := range taskShowKeys {
		if k == key {
			if on {
				o.Show = append(o.Show, k)
			}
			continue
		}
		if q.shows(k) {
			o.Show = append(o.Show, k)
		}
	}
	o.ReadyAll = false
	return o
}

// The Tasks page's sort keys.
const (
	taskSortOldest = "oldest"
	taskSortNewest = "newest"
)

var taskSortKeys = []string{taskSortOldest, taskSortNewest}

// parseTaskQuery reads the Tasks page's state from its URL. Parameters it
// does not know (format, reader, a flash) are left to their readers.
func parseTaskQuery(v url.Values) (taskQuery, error) {
	q := taskQuery{Q: strings.TrimSpace(v.Get("q")), Sort: taskSortOldest, Page: 1}
	if raw := strings.TrimSpace(v.Get("project")); raw != "" {
		slug, err := validate.Project(raw)
		if err != nil {
			return q, fmt.Errorf("invalid project %q: name a project's slug, or global for the global scope", raw)
		}
		q.Project = slug
		if slug == "" {
			q.Project = validate.GlobalProject
		}
	}
	if raw := strings.TrimSpace(v.Get("plan")); raw != "" {
		// A plan copies as plan:<slug>; pasted whole, it names the same plan.
		slug := strings.TrimPrefix(raw, "plan:")
		if validate.Name(slug) != nil {
			return q, fmt.Errorf("invalid plan %q: name a plan's slug (plan:<slug> works too)", raw)
		}
		q.Plan = slug
	}
	switch steps := v.Get("steps"); steps {
	case "":
	case "1":
		q.Steps = true
	case "0":
		q.Loose = true
	default:
		return q, fmt.Errorf("invalid steps %q: valid values are 1 and 0 (or omit)", steps)
	}
	switch closed := v.Get("closed"); closed {
	case "":
	case "all":
		q.ClosedAll = true
	default:
		return q, fmt.Errorf("invalid closed %q: valid values are all (or omit)", closed)
	}
	if raw := v.Get("page"); raw != "" {
		if !q.ClosedAll {
			return q, fmt.Errorf("invalid page %q: page pages through the closed tasks, with closed=all", raw)
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return q, fmt.Errorf("invalid page %q: a page number from 1", raw)
		}
		q.Page = n
	}
	if sortKey := v.Get("sort"); sortKey != "" {
		if !slices.Contains(taskSortKeys, sortKey) {
			return q, fmt.Errorf("invalid sort %q: valid values are %s", sortKey, strings.Join(taskSortKeys, ", "))
		}
		q.Sort = sortKey
	}
	switch ready := v.Get("ready"); ready {
	case "":
	case "all":
		q.ReadyAll = true
	default:
		return q, fmt.Errorf("invalid ready %q: valid values are all (or omit)", ready)
	}
	if raw := v.Get("show"); raw != "" {
		named := strings.Split(raw, ",")
		for _, key := range named {
			if !slices.Contains(taskShowKeys, key) {
				return q, fmt.Errorf("invalid show %q: name groups among %s, with commas between them", raw, strings.Join(taskShowKeys, ", "))
			}
		}
		for _, key := range taskShowKeys { // the list's order, each once
			if slices.Contains(named, key) {
				q.Show = append(q.Show, key)
			}
		}
	}
	return q, nil
}

// values is the state's parts that are not their defaults.
func (q taskQuery) values() url.Values {
	v := url.Values{}
	if q.Project != "" {
		v.Set("project", q.Project)
	}
	if q.Plan != "" {
		v.Set("plan", q.Plan)
	}
	switch {
	case q.Steps:
		v.Set("steps", "1")
	case q.Loose && q.Q != "": // without a search the list is the loose tasks already
		v.Set("steps", "0")
	}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	if q.ClosedAll {
		v.Set("closed", "all")
		if q.Page > 1 {
			v.Set("page", strconv.Itoa(q.Page))
		}
	}
	if q.Sort != taskSortOldest {
		v.Set("sort", q.Sort)
	}
	if q.ReadyAll {
		v.Set("ready", "all")
	}
	if len(q.Show) > 0 {
		v.Set("show", strings.Join(q.Show, ","))
	}
	return v
}

// QS is the state as a ?query suffix, "" when every part is its default.
func (q taskQuery) QS() string { return encodeQS(q.values()) }

// href is path with the state's query.
func (q taskQuery) href(path string) string { return path + q.QS() }

// readyTasksHref is the Tasks list of every task claimable now, plan steps
// included, in a project ("" for every project, "global" for the global
// scope): what Now's Up next counts, where it
// sends the ones it has no room to list.
func readyTasksHref(project string) string {
	return taskQuery{Project: project, Steps: true, ReadyAll: true, Sort: taskSortOldest}.href("/console/tasks")
}

// narrowed reports a filter that keeps some tasks out: a project, a plan or
// text. The steps toggle only lets more in.
func (q taskQuery) narrowed() bool { return q.Project != "" || q.Plan != "" || q.Q != "" }

// withSteps reports whether the list holds plan steps beside the loose
// tasks: a search does (a step it finds says which plan it is in and leads
// there), and so does ?steps=1, which the list's own switch and the links of
// other screens name.
//
// ?steps=0 keeps a search to the loose tasks: the switch's other side.
func (q taskQuery) withSteps() bool { return q.Steps || (q.Q != "" && !q.Loose) }

// filter is the state as the store's filter.
func (q taskQuery) filter() store.TaskFilter {
	f := store.TaskFilter{Plan: q.Plan, Steps: q.withSteps(), Query: q.Q}
	switch q.Project {
	case "":
	case validate.GlobalProject:
		f.ByProject = true
	default:
		f.ByProject, f.Project = true, q.Project
	}
	return f
}

// json is the state in its URL's words, for the JSON model.
func (q taskQuery) json() taskFilterJSON {
	out := taskFilterJSON{Project: q.Project, Plan: q.Plan, Steps: q.Steps, Q: q.Q, Sort: q.Sort}
	if q.ClosedAll {
		out.Closed, out.Page = "all", q.Page
	}
	if q.ReadyAll {
		out.Ready = "all"
	}
	out.Show = strings.Join(q.Show, ",")
	return out
}

// placeList is the list q names as the place query reads it
// (store.TaskList) at now: its closed tasks the last recentlyClosed's, or
// every one with closed=all, and lockedBlocked the open tasks a locked
// project blocks (lockedBlockedIDs).
func (q taskQuery) placeList(now time.Time, lockedBlocked []string) store.TaskList {
	l := store.TaskList{Filter: q.filter(), Newest: q.Sort == taskSortNewest, LockedBlocked: lockedBlocked}
	if !q.ClosedAll {
		l.ClosedSince = now.Add(-recentlyClosed)
	}
	return l
}

// lockedBlockedIDs is the open tasks an unfinished task in a locked project
// this request does not read blocks, from the main handle by project only
// (markLockedBlockers' rule); nil while nothing is locked.
func (s *Service) lockedBlockedIDs(ctx context.Context) ([]string, error) {
	locked := lockedProjects(ctx)
	if len(locked) == 0 {
		return nil, nil
	}
	return store.LockedBlockedTasks(ctx, s.writeDB(), locked)
}

// taskQueryOf reads the request's Tasks state and checks the project and
// the plan it names against what the request reads: one that names nothing
// here -- that does not exist, or sits in a locked project, whose tasks stay
// absent -- is a 400, never an empty list that reads as "no tasks". ok=false
// means the answer was written.
func (s *Service) taskQueryOf(w http.ResponseWriter, r *http.Request) (taskQuery, bool) {
	ctx := r.Context()
	q, err := parseTaskQuery(r.URL.Query())
	if err != nil {
		s.badRequest(w, r, err.Error())
		return taskQuery{}, false
	}
	db := s.db(ctx)
	if q.Project != "" && q.Project != validate.GlobalProject {
		_, found, err := store.ProjectBySlug(ctx, db, q.Project)
		if err == nil && !found {
			found, err = store.TaskProjectExists(ctx, db, q.Project)
		}
		switch {
		case err != nil:
			s.serverError(w, r, err)
			return taskQuery{}, false
		case !found && lockedHere(ctx, q.Project):
			s.badRequest(w, r, fmt.Sprintf("invalid project %q: it is locked, and its tasks stay out of this view until this browser unlocks it", q.Project))
			return taskQuery{}, false
		case !found:
			s.badRequest(w, r, fmt.Sprintf("invalid project %q: no project has that slug", q.Project))
			return taskQuery{}, false
		}
	}
	if q.Plan != "" {
		found, err := store.TaskPlanExists(ctx, db, q.Plan)
		if err != nil {
			s.serverError(w, r, err)
			return taskQuery{}, false
		}
		if !found {
			s.badRequest(w, r, fmt.Sprintf("invalid plan %q: no task here is a step of that plan", q.Plan))
			return taskQuery{}, false
		}
	}
	return q, true
}

// closedPageError is tasksPage's answer to a closed=all page past the last:
// the page asked for and how many there are.
type closedPageError struct{ page, pages int }

func (e *closedPageError) Error() string {
	return fmt.Sprintf("no page %d of the closed tasks: they fill %d", e.page, e.pages)
}

// tasksPage assembles the Tasks page's rails under q, each through the
// request's handle (s.db), so a locked project's tasks are absent from the
// reads themselves.
func (s *Service) tasksPage(ctx context.Context, q taskQuery) (tasksData, error) {
	db, f := s.db(ctx), q.filter()
	ready, err := store.FilteredReadyTasks(ctx, db, f)
	if err != nil {
		return tasksData{}, err
	}
	blocked, err := store.FilteredBlockedTasks(ctx, db, f)
	if err != nil {
		return tasksData{}, err
	}
	// The people's queue and the work in progress are read with the plan
	// steps too (WithOwnerQueue): a step that waits on the owner joins Needs
	// you, and the rest of the steps stay out of the rails as the filter says.
	wide := f.WithOwnerQueue()
	started, err := store.FilteredStartedTasks(ctx, db, wide)
	if err != nil {
		return tasksData{}, err
	}
	gated, err := store.FilteredGatedTasks(ctx, db, wide)
	if err != nil {
		return tasksData{}, err
	}
	gates, err := store.FilteredGateTasks(ctx, db, wide)
	if err != nil {
		return tasksData{}, err
	}
	proposed, err := store.FilteredProposedTasks(ctx, db, f)
	if err != nil {
		return tasksData{}, err
	}
	page := 1
	if q.ClosedAll {
		page = q.Page
	}
	closed, total, err := store.FilteredClosedTasks(ctx, db, f, closedLimit, (page-1)*closedLimit)
	if err != nil {
		return tasksData{}, err
	}
	pages := max(1, (total+closedLimit-1)/closedLimit)
	if page > pages {
		return tasksData{}, &closedPageError{page: page, pages: pages}
	}
	now := time.Now().UTC()
	namer := s.sessionNamer(ctx)
	data := tasksData{
		Ready:      taskRows(ready),
		Blocked:    blockedRows(blocked),
		Proposed:   taskRows(proposed),
		Closed:     taskRows(closed),
		ClosedMore: total - len(closed), ClosedTotal: total, ClosedPage: page, ClosedPages: pages,
		Filter: q.json(),
	}
	// A plan step read only for the owner's queue joins Needs you when it
	// waits on the owner, and is left out otherwise.
	split := func(rows []taskRow) []taskRow {
		if wide == f {
			return rows
		}
		kept := rows[:0]
		for _, r := range rows {
			switch {
			case r.Plan == "":
				kept = append(kept, r)
			case taskNeed(r, now) != "":
				data.needSteps = append(data.needSteps, r)
			}
		}
		return kept
	}
	data.InProgress = split(heldRows(taskRows(started), namer))
	data.Gates = split(blockedRows(gates))
	data.Gated = split(blockedRows(gated))
	if err := s.markLockedBlockers(ctx, &data); err != nil {
		return tasksData{}, err
	}
	if err := s.stampTaskTimes(ctx, &data, now); err != nil {
		return tasksData{}, err
	}
	// The store reads each group oldest-created first, the order agents
	// claim in, which the default sort keeps; markLockedBlockers may have
	// moved a ready row to the blocked group's end. The people's queue keeps
	// its own order: by who must act.
	for _, bucket := range [][]taskRow{data.Ready, data.InProgress, data.Blocked, data.Gated, data.Proposed} {
		if q.Sort == taskSortNewest {
			sortTaskRowsNewest(bucket)
		} else {
			sortTaskRowsOldest(bucket)
		}
	}
	data.Counts = countTaskRows(data)
	if data.ClosedRecent, err = store.CountClosedSince(ctx, db, f, now.Add(-recentlyClosed)); err != nil {
		return tasksData{}, err
	}
	if err := s.buildTaskList(ctx, &data, q, now); err != nil {
		return tasksData{}, err
	}
	counts, err := store.OpenTaskCountsByProject(ctx, db, f)
	if err != nil {
		return tasksData{}, err
	}
	// The head counts the rows the list draws, and while the list keeps the
	// plan steps out those are more than f holds: each project's count takes
	// the same steps, so the switcher's All projects is the head.
	steps, err := s.ownerQueueSteps(ctx, f, data, now)
	if err != nil {
		return tasksData{}, err
	}
	for slug, n := range steps {
		counts[slug] += n
	}
	data.Projects = make([]taskProjectCount, 0, len(counts))
	for slug, n := range counts {
		data.Projects = append(data.Projects, taskProjectCount{Project: slug, Open: n})
	}
	sort.Slice(data.Projects, func(i, j int) bool {
		a, b := data.Projects[i].Project, data.Projects[j].Project
		if (a == "") != (b == "") {
			return a == ""
		}
		return a < b
	})
	return data, nil
}

// ownerQueueSteps counts, by project, the plan steps the list draws while
// its filter keeps the plan steps out: the steps that wait on the owner,
// which Needs you holds (needSteps), and the proposed steps (FF6).
// store.OpenTaskCountsByProject reads under f and leaves them out, so the
// project menu adds them: a project's count is then the head its choice
// opens (countTaskRows' Open), and All projects is this page's head, where
// the head once said 100 open beside the switcher's 97. data holds those
// steps for every project while the page names none; under a project the
// same queues are read again with the project cleared, through the
// request's handle, by the list's own rule (taskNeed). Empty while f lists
// the plan steps itself.
func (s *Service) ownerQueueSteps(ctx context.Context, f store.TaskFilter, data tasksData, now time.Time) (map[string]int, error) {
	out := map[string]int{}
	wide := f.WithOwnerQueue()
	if wide == f {
		return out, nil
	}
	count := func(rows []taskRow, waits func(taskRow) bool) {
		for _, r := range rows {
			if r.Plan != "" && waits(r) {
				out[r.Project]++
			}
		}
	}
	every := func(taskRow) bool { return true }
	if !f.ByProject {
		count(data.needSteps, every)
		count(data.Proposed, every)
		return out, nil
	}
	wide.ByProject, wide.Project = false, ""
	db := s.db(ctx)
	started, err := store.FilteredStartedTasks(ctx, db, wide)
	if err != nil {
		return nil, err
	}
	gated, err := store.FilteredGatedTasks(ctx, db, wide)
	if err != nil {
		return nil, err
	}
	gates, err := store.FilteredGateTasks(ctx, db, wide)
	if err != nil {
		return nil, err
	}
	proposed, err := store.FilteredProposedTasks(ctx, db, wide)
	if err != nil {
		return nil, err
	}
	needs := func(r taskRow) bool { return taskNeed(r, now) != "" }
	count(taskRows(started), needs)
	count(blockedRows(gates), needs)
	count(blockedRows(gated), needs)
	count(taskRows(proposed), every)
	return out, nil
}

// --- The list (plan:console-ux-pass UX 30) ----------------------------------

// The list's groups, by key, in its order. Each one's element id is
// taskGroupID(key): the pills and the pager link to it.
const (
	taskGroupNeeds      = "needs"
	taskGroupInProgress = "inprogress"
	taskGroupReady      = "ready"
	taskGroupBlocked    = "blocked"
	taskGroupWaiting    = "waiting"
	taskGroupClosed     = "closed"
)

// taskGroupID is a group's element id.
func taskGroupID(key string) string { return "tl-g-" + key }

// taskShowKeys are the groups ?show= draws whole, in the list's order: the
// open ones. The closed tasks page with closed=all.
var taskShowKeys = []string{taskGroupNeeds, taskGroupProposed, taskGroupInProgress, taskGroupReady, taskGroupBlocked, taskGroupWaiting}

// Why a row of Needs you waits on the owner (taskNeed).
const (
	rowNeedGate      = "gate"      // a gate on the owner
	rowNeedLapsed    = "lapsed"    // a claim whose lease ran out
	rowNeedClaimless = "claimless" // in progress with no claim
)

// taskNeed is why r waits on the owner as the needs model counts it
// (needs.go's needGateCards and needClaims, through ownerGateOpen and
// looseClaim, the predicates the sidebar's Tasks badge counts by too) as of
// now; "" when it does not.
func taskNeed(r taskRow, now time.Time) string {
	t := r.task()
	if ownerGateOpen(t) {
		return rowNeedGate
	}
	switch looseClaim(t, now) {
	case "lapsed":
		return rowNeedLapsed
	case "claimless":
		return rowNeedClaimless
	}
	return ""
}

// heldByOwnersGates reports a step of the people's queue that waits only on
// the owner's gates: its own gate is not open, and every gate among its
// unfinished blockers waits on the owner. Those gates are in Needs you, so
// the list draws the step as blocked by them, not as waiting on others
// (store.TaskPlace's rank says the same).
func heldByOwnersGates(r taskRow) bool {
	if r.Gate != nil && r.Gate.Open {
		return false
	}
	held := false
	for _, b := range r.Blockers {
		if b.Kind != string(core.TaskKindGate) {
			continue
		}
		if b.Gate == nil || !core.GateWhoMatches(b.Gate.Who, gateClearedByOwner) {
			return false
		}
		held = true
	}
	return held
}

// The one action a row offers, each posting to the route the task's own
// page posts it to (task_shared.html).
const (
	rowActHandle  = "handle"  // Mark as handled: POST /console/tasks/{id}/gate/clear
	rowActRelease = "release" // Release claim: POST /console/tasks/{id}/release
	rowActDone    = "done"    // Mark done: POST /console/tasks/{id}/status, to=done
)

// rowAction is the one action a row of group needs, need being why it waits
// on the owner: Mark as handled on a gate on the owner, Release claim on a
// lapsed claim, Mark done on a ready task and on one in progress that no
// live claim holds. A live claim, a closed task, and everything else offer
// none here (the task's own page offers the rest). Each is one actionsFor
// offers the task too. Mark as handled on a gate that asks a question is
// drawn under the row, beside the owner's answer (the row's Work), for every
// row whose own gate waits on the owner, a step a live claim holds
// included; on a gate that asks nothing it stays the row's one-click action.
func rowAction(r taskRow, need, group string) string {
	switch {
	case r.ClaimLive || core.TaskStatus(r.Status).Closed():
		return ""
	case need == rowNeedGate && r.Gate != nil && r.Gate.Open:
		return rowActHandle
	case need == rowNeedLapsed:
		return rowActRelease
	case need != "" || group == taskGroupReady:
		return rowActDone
	}
	return ""
}

// LooseField is the form field that says a row's Release claim was offered
// for a claim shown as lapsed (taskRelease): the release then leaves alone a
// claim an agent has taken again since the page showed it.
func (r taskListRow) LooseField() string { return looseClaimField }

// taskList is the Tasks page as one list: its groups in order, the empty
// ones left out (Ready stays while the list holds anything). HTML only;
// the JSON carries the Needs you group as needsYou.
type taskList struct {
	Groups []taskGroup
}

// scope is the listed tasks, for their "new" marks (since.go).
func (l *taskList) scope() store.SinceScope {
	var out store.SinceScope
	if l == nil {
		return out
	}
	for _, g := range l.Groups {
		for _, r := range g.Rows {
			out.Tasks = append(out.Tasks, r.ID)
		}
	}
	return out
}

// group is the list's group of key, nil when it draws none.
func (l *taskList) group(key string) *taskGroup {
	if l == nil {
		return nil
	}
	for i := range l.Groups {
		if l.Groups[i].Key == key {
			return &l.Groups[i]
		}
	}
	return nil
}

// taskGroup is one group of the list.
type taskGroup struct {
	Key, Label, Gloss string
	// Pill is the group's pill under the bar: its words after the count,
	// and its status class.
	Pill, PillClass string
	// Rows are the rows the page draws; Total is how many the group holds
	// (a long group and the closed tasks draw fewer).
	Rows  []taskListRow
	Total int
	// More is how many of the group's tasks are past the ones drawn, in
	// MoreWord's words ("218 more ready"); MoreHref draws every one,
	// landing on the first of them. LessHref caps a group drawn whole again.
	More               int
	MoreWord           string
	MoreHref, LessHref string
	// Stale is how many of a group's ready tasks nothing changed on for
	// untouchedAfter: the ones to sweep.
	Stale int
	// Fold draws the group folded (the closed tasks); Open unfolds it, as
	// closed=all does.
	Fold, Open bool
}

// taskListRow is one row of the list: the task, why it waits on the owner
// (Need, in Needs you), the mark its state draws, the tone of the line that
// says what holds it, the one action it needs, and its links.
type taskListRow struct {
	taskRow
	Need string
	// Mark is the state mark's key; Tone the line's tone, "" for quiet.
	Mark, Tone string
	Act        string
	// Holds is how many unfinished tasks a gate holds. Unblocks is how many
	// wait on a task that is no gate, through the whole chain, and
	// UnblocksTitle names the first of them (unblocksTitle).
	Holds         int
	Unblocks      int
	UnblocksTitle string
	// Drop says the row offers Drop beside its action: an open task nothing
	// holds, which a sweep closes without doing it.
	Drop bool
	// Href opens the task with the list's state, which its page places it
	// in. Next is where the row's action returns: the list, at the row,
	// wherever its new group puts it (a gate's answer returns to the list
	// with no row named: Work). PlanHref is its plan: its line on Plans,
	// or its page.
	Href, Next, PlanHref string
	// Suggest is the Gardener's waiting suggestion about the task
	// (suggest.go), nil for none: a quiet mark on the row, decided on the
	// task's own page.
	Suggest *suggestion
}

// MoreBlockers is how many unfinished blockers the row has past the first
// it names.
func (r taskListRow) MoreBlockers() int { return max(0, len(r.Blockers)-1) }

// --- The work row (plan:console-next H3 and H2) ------------------------------

// workRow is a task as every list that shows one draws its id and its gate
// (task_shared.html's work-id and work-gate): a row of the Tasks list, a
// plan's step on a plan card and on a project's tab, a claim
// or a row on Now, and the task's peek. Each of those
// models answers Work.
type workRow struct {
	ID, Title string
	// Claim is what holds the task as the row shows it (the claim words
	// below). shell.js's Work rows read it to say whether an id the owner copied
	// was picked up.
	Claim string
	// Ask is the task's own open gate as a question, nil for none.
	Ask *gateAsk
	// Why is why the row stands where it does in the ready lane (ready.go,
	// drawn by workWhy), nil on every other list.
	Why []readyWhy
}

// The claim a work row shows (workRow.Claim).
const (
	claimOpen   = "open"   // not started: nothing holds it
	claimLoose  = "loose"  // in progress, but no live claim holds it
	claimLive   = "live"   // held by a live claim
	claimClosed = "closed" // done or dropped
	claimGate   = "gate"   // a gate: nobody claims it
)

// claimOf is the claim a task's row shows: its stored status, whether it is
// a gate, and whether a live claim holds it (core.Task.ClaimLive).
func claimOf(status string, gate, live bool) string {
	switch {
	case core.TaskStatus(status).Closed():
		return claimClosed
	case gate:
		return claimGate
	case live:
		return claimLive
	case core.TaskStatus(status) == core.TaskInProgress:
		return claimLoose
	}
	return claimOpen
}

// gateAsk is a task's own open gate as the question a row shows and, while
// the row takes it, answers: who must act and what must happen, the decision
// the task's agent asks for, and when the task is ready.
type gateAsk struct {
	Who, What, Decision, ReadyWhen string
	// Owner says the gate waits on the owner.
	Owner bool
	// Lead draws who and what as the block's first line, for a row whose own
	// words do not say them (Now's rows).
	Lead bool
	// Answer says the row takes Mark as handled: the gate waits on the
	// owner, and POST /console/tasks/{id}/gate/clear clears it as the task
	// stands (what actionsFor offers as Handle). With a Decision it is the
	// owner's answer in a field; a gate that asks nothing keeps the one-click
	// action. Next is where it returns, and Kind the task's kind ("gate", ""
	// for a step), for the button's hint.
	Answer bool
	Next   string
	Kind   string
	// Mark identifies the question (store.GateMark): the form posts it, and
	// it is part of the answer field's id, so a live refresh draws a changed
	// question a field of its own and what was typed for the old one goes.
	Mark string
	// Aside says the row draws that one-click action itself, in its own
	// action place (the Tasks list's), so the block under it draws no form.
	Aside bool
	// Fold says the row keeps the answer's field behind Answer, which opens
	// it: a row of a list (a plan's step, a task of the Tasks list).
	Fold bool
}

// Shown reports whether the gate has anything to draw under its row: Mark as
// handled, the lead line, or a question the row's own words leave out.
func (a *gateAsk) Shown() bool {
	return a != nil && (a.Answer && !a.Aside || a.Lead || a.Decision != "" || a.ReadyWhen != "")
}

// askOf is the gate g of a task as its row's question, nil unless the gate
// is open and the task is not closed. kind is the task's kind, live whether a
// live claim holds it: a held step's gate is cleared over its holder's claim
// (the gate waits on a person, not on the holder), a held gate's is not
// (taskGateClear), so the row offers what actionsFor does.
func askOf(g *taskGateView, kind string, closed, live bool, next string) *gateAsk {
	if g == nil || !g.Open || closed {
		return nil
	}
	a := &gateAsk{
		Who: g.Who, What: g.What, Decision: g.Decision, ReadyWhen: g.ReadyWhen,
		Owner: core.GateWhoMatches(g.Who, gateClearedByOwner), Next: next, Mark: g.Mark,
	}
	if kind == string(core.TaskKindGate) {
		a.Kind = kind
	}
	a.Answer = a.Owner && (!live || a.Kind == "")
	return a
}

// led is the row with who and what as its gate's first line.
func (w workRow) led() workRow {
	if w.Ask != nil {
		w.Ask.Lead = true
	}
	return w
}

// At is the row with its gate's answer returning to next: a page that knows
// its own address (Now under a scope) names it.
func (w workRow) At(next string) workRow {
	if w.Ask != nil {
		ask := *w.Ask
		ask.Next = next
		w.Ask = &ask
	}
	return w
}

// Work is a task row as every list draws its id: a list that draws the row
// with nothing under it (a project's came-from filter) shows no gate.
func (r taskRow) Work() workRow {
	return workRow{ID: r.ID, Title: r.Title, Claim: claimOf(r.Status, r.Kind != "", r.ClaimLive)}
}

// Work is the list's row as every list draws its id and its gate. The answer
// returns to the list with no row to land on: the gate it handled leaves
// Needs you, and the next one moves into its place. Who and what lead the
// question on a row whose line says something else (a live claim's holder, a
// lapsed claim): the lines of a gate on the owner and of a row waiting on
// others say them already (task-row-line).
func (r taskListRow) Work() workRow {
	w := r.taskRow.Work()
	next, _, _ := strings.Cut(r.Next, "#")
	w.Ask = askOf(r.Gate, r.Kind, core.TaskStatus(r.Status).Closed(), r.ClaimLive, next)
	if w.Ask != nil {
		w.Ask.Lead = r.Need != rowNeedGate && r.Mark != taskGroupWaiting
		// A gate that asks nothing keeps its one click where the row's
		// action stands, unless the row needs another action there. One that
		// asks a question keeps its field behind Answer.
		w.Ask.Aside = w.Ask.Answer && w.Ask.Decision == "" && (r.Act == "" || r.Act == rowActHandle)
		w.Ask.Fold = true
	}
	return w
}

// Work is a live claim on Now as a work row: the claim is live, and its gate
// is one the agent set on the step it holds.
func (c nowClaimVM) Work() workRow {
	return workRow{ID: c.ID, Title: c.Title, Claim: claimLive,
		Ask: askOf(c.Gate, "", false, true, nowPath)}.led()
}

// Work is one of Now's loose ends as a work row: a quiet holder's claim is
// still live, a lapsed or missing one is not.
func (l nowLooseVM) Work() workRow {
	live := l.State == "quiet-holder"
	return workRow{ID: l.ID, Title: l.Title, Claim: claimOf(string(core.TaskInProgress), false, live),
		Ask: askOf(l.Gate, "", false, live, nowPath)}.led()
}

// Work is a ready task on Now as a work row.
func (r nowReadyVM) Work() workRow {
	return workRow{ID: r.ID, Title: r.Title, Claim: claimOpen, Why: r.Why}
}

// Work is the task's peek and its own page as a work row: c copies its id
// there too. Its gate is drawn by task-gate, with every line it has.
func (d taskDetail) Work() workRow {
	return workRow{ID: d.ID, Title: d.Title, Claim: claimOf(d.Status, d.Kind != "", d.ClaimLive)}
}

// nowPath is Now's address, where an answer given on Now returns.
const nowPath = "/console/now"

// buildTaskList draws data's rails as the list q names, at now: Needs you
// (the gates on the owner, the lapsed claims, the claimless starts, each
// part in the sort's order), Waiting for your approval (the proposed tasks,
// FF6), In progress (a live claim's), Ready, Blocked,
// Waiting on others (the gates on anyone else, by who must act, then the
// steps an open gate holds), and the closed tasks: those of the last
// recentlyClosed from the newest page, folded, or the closed=all page. It
// reads what each gate holds through the request's handle, and sets
// NeedsYou for the JSON.
func (s *Service) buildTaskList(ctx context.Context, data *tasksData, q taskQuery, now time.Time) error {
	order := sortTaskRowsOldest
	if q.Sort == taskSortNewest {
		order = sortTaskRowsNewest
	}
	var gates, lapsed, claimless, live, waitGates, waitGated []taskRow
	need := func(r taskRow) {
		switch taskNeed(r, now) {
		case rowNeedGate:
			gates = append(gates, r)
		case rowNeedLapsed:
			lapsed = append(lapsed, r)
		case rowNeedClaimless:
			claimless = append(claimless, r)
		}
	}
	for _, r := range data.Gates {
		if taskNeed(r, now) == rowNeedGate {
			gates = append(gates, r)
		} else {
			waitGates = append(waitGates, r)
		}
	}
	blocked := data.Blocked
	for _, r := range data.Gated {
		switch {
		case taskNeed(r, now) == rowNeedGate:
			gates = append(gates, r)
		case heldByOwnersGates(r):
			blocked = append(slices.Clip(blocked), r)
		default:
			waitGated = append(waitGated, r)
		}
	}
	if len(blocked) > len(data.Blocked) {
		order(blocked)
	}
	for _, r := range data.InProgress {
		if taskNeed(r, now) == "" {
			live = append(live, r)
		} else {
			need(r)
		}
	}
	for _, r := range data.needSteps {
		need(r)
	}
	for _, part := range [][]taskRow{gates, lapsed, claimless} {
		order(part)
	}
	needs := slices.Concat(gates, lapsed, claimless)

	// The rows the page draws of each open group: the first readyShown,
	// unless the address asks for the group whole (taskQuery.shows).
	const list = "/console/tasks"
	cut := func(key string, src []taskRow) (shown []taskRow, more int, moreHref, lessHref string) {
		switch {
		case few(readyShown, len(src)) == len(src):
			return src, 0, "", ""
		case q.shows(key):
			return src, 0, "", q.showing(key, false).href(list) + "#" + taskGroupID(key)
		}
		return src[:readyShown], len(src) - readyShown, q.showing(key, true).href(list) + "#tl-" + src[readyShown].ID, ""
	}
	waiting := slices.Concat(waitGates, waitGated)
	type part struct {
		key  string
		rows []taskRow
	}
	parts := []part{{taskGroupNeeds, needs}, {taskGroupProposed, data.Proposed}, {taskGroupInProgress, live},
		{taskGroupReady, data.Ready}, {taskGroupBlocked, blocked}, {taskGroupWaiting, waiting}}
	var drawn []string
	for _, p := range parts {
		shown, _, _, _ := cut(p.key, p.rows)
		for _, r := range shown {
			drawn = append(drawn, r.ID)
		}
	}
	// What waits on each row the page draws, through the whole chain, the
	// gates left out (plans.AnswerFor's count): what a gate holds, and what
	// closing a task unblocks. One batched read, for the drawn rows alone.
	behind, err := s.waitingBehind(ctx, drawn)
	if err != nil {
		return err
	}
	holds := make(map[string]int, len(behind))
	unblocks := make(map[string]string, len(behind))
	for id, held := range behind {
		var chips []depChipVM
		for _, t := range held {
			if !t.IsGate() {
				holds[id]++
				chips = append(chips, depChip(t, false))
			}
		}
		unblocks[id] = unblocksTitle(chips)
	}

	listHref := q.href(list)
	row := func(r taskRow, need, group string) taskListRow {
		out := taskListRow{taskRow: r, Need: need, Act: rowAction(r, need, group),
			Href: "/console/tasks/" + r.ID + q.QS(), Next: listHref + "#tl-" + r.ID}
		if r.Kind == string(core.TaskKindGate) {
			out.Holds = holds[r.ID]
		} else {
			out.Unblocks, out.UnblocksTitle = holds[r.ID], unblocks[r.ID]
		}
		// A sweep drops what nobody wants: an open task nothing holds, which
		// offers no other decision that a stray key could take for it.
		out.Drop = out.Act == rowActDone && group != taskGroupNeeds
		switch need {
		case rowNeedGate:
			out.Mark, out.Tone = "gate", "warn"
		case rowNeedLapsed, rowNeedClaimless:
			out.Mark, out.Tone = need, "danger"
		default:
			out.Mark = group
		}
		switch group {
		case taskGroupInProgress:
			out.Mark = "live"
		case taskGroupClosed:
			out.Mark = r.Word().Key
		case taskGroupProposed:
			out.Tone = "warn"
		}
		if r.Plan != "" {
			// The step's plan, on Plans at its card. A closed step's
			// may have shipped, and then has none: its own page is always there.
			if out.PlanHref = planLineHref(r.Project, r.Plan); core.TaskStatus(r.Status).Closed() {
				out.PlanHref = planHref(r.Project, r.Plan)
			}
		}
		return out
	}
	rows := func(src []taskRow, group string) []taskListRow {
		out := make([]taskListRow, 0, len(src))
		for _, r := range src {
			need := taskNeed(r, now)
			if group == taskGroupProposed {
				need = "" // what waits is the approval, whatever else would
			}
			out = append(out, row(r, need, group))
		}
		return out
	}

	l := &taskList{}
	add := func(g taskGroup) {
		if g.Total > 0 || len(g.Rows) > 0 {
			l.Groups = append(l.Groups, g)
		}
	}
	// fill gives a group its rows: the ones the page draws, and how many
	// more it holds, in the group's own words.
	fill := func(g taskGroup, src []taskRow, moreWord string) taskGroup {
		shown, more, moreHref, lessHref := cut(g.Key, src)
		g.Rows, g.Total = rows(shown, g.Key), len(src)
		g.More, g.MoreWord, g.MoreHref, g.LessHref = more, moreWord, moreHref, lessHref
		return g
	}
	needsPill := "tasks need you"
	if len(needs) == 1 {
		needsPill = "task needs you"
	}
	needsGloss := "a gate waits on you, or a claim lapsed"
	if !q.Steps {
		needsGloss += "; plan steps included"
	}
	add(fill(taskGroup{Key: taskGroupNeeds, Label: "Needs you", Gloss: needsGloss,
		Pill: needsPill, PillClass: "status-blocked"}, needs, "more wait on you"))
	add(fill(proposedGroup(nil), data.Proposed, "more wait for your approval"))
	add(fill(taskGroup{Key: taskGroupInProgress, Label: "In progress", Gloss: "claimed by an agent",
		Pill: "in progress", PillClass: "status-live"}, live, "more in progress"))
	ready := fill(taskGroup{Key: taskGroupReady, Label: "Ready", Gloss: "an agent can claim it now",
		Pill: "ready", PillClass: "status-ready"}, data.Ready, "more ready")
	for _, r := range data.Ready {
		if r.Untouched {
			ready.Stale++
		}
	}
	readyAt := len(l.Groups)
	add(ready)
	add(fill(taskGroup{Key: taskGroupBlocked, Label: "Blocked", Gloss: "waits for unfinished work",
		Pill: "blocked", PillClass: "status-blocked"}, blocked, "more blocked"))
	add(fill(taskGroup{Key: taskGroupWaiting, Label: "Waiting on others",
		Gloss: "a person, or an event outside Seamless, must act first",
		Pill:  "waiting on others", PillClass: "status-blocked"}, waiting, "more wait on others"))
	closed := taskGroup{Key: taskGroupClosed, Fold: true, Pill: "closed this week"}
	if q.ClosedAll {
		closed.Label, closed.Gloss, closed.Open, closed.Pill = "Closed", "every closed task, newest closed first", true, "closed"
		closed.Rows, closed.Total = rows(data.Closed, taskGroupClosed), data.ClosedTotal
	} else {
		since := now.Add(-recentlyClosed)
		var recent []taskRow
		for _, r := range data.Closed {
			at := r.Updated
			if r.Closed != nil {
				at = *r.Closed
			}
			if !at.Before(since) {
				recent = append(recent, r)
			}
		}
		closed.Label, closed.Gloss = "Recently closed", "closed in the last 7 days"
		// The fold draws the last few; the list's foot leads to all of them.
		if len(recent) > closedFoldShown {
			recent = recent[:closedFoldShown]
		}
		closed.Rows, closed.Total = rows(recent, taskGroupClosed), data.ClosedRecent
		if len(recent) == 0 {
			closed.Total = 0
		}
	}
	add(closed)
	if len(l.Groups) > 0 && (len(l.Groups) == readyAt || l.Groups[readyAt].Key != taskGroupReady) {
		// The list holds something, but nothing ready: Ready still says so.
		l.Groups = slices.Insert(l.Groups, readyAt, ready)
	}
	data.List = l
	data.NeedsYou = needs
	if data.NeedsYou == nil {
		data.NeedsYou = []taskRow{}
	}
	return nil
}

// countTaskRows tallies the rails in the board's words (taskCounts).
func countTaskRows(d tasksData) taskCounts {
	c := taskCounts{Ready: len(d.Ready), Blocked: len(d.Blocked), Waiting: len(d.Gates) + len(d.Gated), Proposed: len(d.Proposed)}
	for _, r := range d.InProgress {
		switch r.Word().Key {
		case wordInProgress:
			c.InProgress++
		case wordLapsed:
			c.Lapsed++
		case wordUnclaimed:
			c.Unclaimed++
		case wordWaiting:
			c.Waiting++
		}
	}
	// Open is every unfinished row the list draws, so the head equals its
	// rows: the plan steps that wait on the owner join Needs you while the
	// list keeps the other steps out (needSteps), and count with it.
	c.Open = len(d.Ready) + len(d.InProgress) + len(d.Blocked) + len(d.Gates) + len(d.Gated) + len(d.needSteps) + len(d.Proposed)
	return c
}

// stampTaskTimes sets each row's time in state (rowSince) from one read of
// when each task's state began, through the request's handle, and marks the
// ready rows nothing changed on for untouchedAfter.
func (s *Service) stampTaskTimes(ctx context.Context, data *tasksData, now time.Time) error {
	buckets := []*[]taskRow{&data.Ready, &data.InProgress, &data.Blocked, &data.Gates, &data.Gated, &data.Closed, &data.needSteps,
		&data.Proposed}
	var tasks []core.Task
	for _, b := range buckets {
		for _, r := range *b {
			tasks = append(tasks, core.Task{ID: r.ID, Status: core.TaskStatus(r.Status)})
		}
	}
	since, err := store.TaskStateSince(ctx, s.db(ctx), tasks)
	if err != nil {
		return err
	}
	for _, b := range buckets {
		rows := *b
		for i := range rows {
			if at := rowSince(rows[i], since[rows[i].ID]); !at.IsZero() {
				rows[i].Since = &at
			}
		}
	}
	for i := range data.Ready {
		data.Ready[i].Untouched = !data.Ready[i].Updated.IsZero() && now.Sub(data.Ready[i].Updated) >= untouchedAfter
	}
	return nil
}

// rowSince is when a row entered the state its word names, from what the
// record tells (store.TaskSince), falling back on the row's own times:
//
//	done, dropped      when it closed
//	in progress        when this run of being in progress began: its first
//	                   claim or start since it was last open (a heartbeat
//	                   continues it); its last change when nothing says
//	waiting            when it was last opened or its gate set, the later
//	blocked            when it was last opened (created, reopened, released)
//	ready              the latest of that, its gate's clearing, and its last
//	                   blocker's close
func rowSince(r taskRow, s store.TaskSince) time.Time {
	switch core.TaskStatus(r.Status) {
	case core.TaskDone, core.TaskDropped:
		if r.Closed != nil {
			return *r.Closed
		}
		if !s.Status.IsZero() {
			return s.Status
		}
		return r.Updated
	case core.TaskInProgress:
		if !s.Status.IsZero() {
			return s.Status
		}
		return r.Updated
	}
	at := r.Created
	if s.Status.After(at) {
		at = s.Status
	}
	switch {
	case r.Gate != nil && r.Gate.Open:
		if s.GateSet.After(at) {
			at = s.GateSet
		}
	case r.BlockedBy() > 0:
	default:
		if r.Gate != nil && r.Gate.ClearedAt != nil && r.Gate.ClearedAt.After(at) {
			at = *r.Gate.ClearedAt
		}
		if s.BlockersClosed.After(at) {
			at = s.BlockersClosed
		}
	}
	return at
}

// markLockedBlockers tells the owner which open tasks a locked project
// blocks. The request's handle hides a locked project it
// does not read -- its tasks and their dependency edges both -- so a task one
// of them blocks reads as ready on it, and a blocked one as blocked by fewer.
// This asks the main handle for those blockers' projects alone, moves such a
// ready task to the blocked rail, and records each blocker by its locked
// project (LockedBlockers): the console is the owner's surface, which lists
// locked projects by name, and their content stays out. Nothing runs while
// nothing is locked.
func (s *Service) markLockedBlockers(ctx context.Context, data *tasksData) error {
	locked := lockedProjects(ctx)
	if len(locked) == 0 {
		return nil
	}
	ids := make([]string, 0, len(data.Ready)+len(data.Blocked)+len(data.Gated)+len(data.Gates)+len(data.needSteps))
	for _, bucket := range [][]taskRow{data.Ready, data.Blocked, data.Gated, data.Gates, data.needSteps} {
		for _, row := range bucket {
			ids = append(ids, row.ID)
		}
	}
	by, err := store.OpenBlockerProjects(ctx, s.writeDB(), ids, locked)
	if err != nil || len(by) == 0 {
		return err
	}
	for _, bucket := range [][]taskRow{data.Blocked, data.Gated, data.Gates, data.needSteps} {
		for i := range bucket {
			bucket[i].LockedBlockers = by[bucket[i].ID]
		}
	}
	ready := data.Ready[:0]
	for _, row := range data.Ready {
		if projects := by[row.ID]; len(projects) > 0 {
			row.LockedBlockers = projects
			data.Blocked = append(data.Blocked, row)
			continue
		}
		ready = append(ready, row)
	}
	data.Ready = ready
	return nil
}

func (s *Service) tasks(w http.ResponseWriter, r *http.Request) {
	q, ok := s.taskQueryOf(w, r)
	if !ok {
		return
	}
	r = s.navAhead(r)
	ctx := r.Context()
	data, ok := s.tasksPageFor(w, r, q)
	if !ok {
		return
	}
	// The page is one list (taskList), with no reader beside it: a row's
	// title reads the task in place (the read-in-place panel) or opens its
	// own page.
	if !wantsJSON(r) {
		names, err := s.projectNames(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		data.View = newTaskView(q, data, names)
		s.suggestOnTaskRows(ctx, data.List)
		if data.View.Scope, err = s.projectSwitcher(ctx, data.View.Projects); err != nil {
			s.serverError(w, r, err)
			return
		}
		if !data.listsAny() && !q.narrowed() && !q.Steps {
			steps, err := store.AnyPlanStep(ctx, s.db(ctx))
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			data.View.StepsOnly = steps
		}
	}
	s.render(w, r, "tasks", pageData{Title: "Tasks", Active: "tasks", Data: data, Since: s.sinceFor(ctx).over(data.List.scope())})
}

// tasksPageFor is tasksPage for a request: a closed page past the last is a
// 404 naming how many there are, any other failure a 500. ok=false means the
// answer was written.
func (s *Service) tasksPageFor(w http.ResponseWriter, r *http.Request, q taskQuery) (tasksData, bool) {
	data, err := s.tasksPage(r.Context(), q)
	var past *closedPageError
	switch {
	case errors.As(err, &past):
		s.notFound(w, r, fmt.Sprintf("No page %d of the closed tasks: they fill %s.", past.page, plural(past.pages, "page", "pages")))
		return tasksData{}, false
	case err != nil:
		s.serverError(w, r, err)
		return tasksData{}, false
	}
	return data, true
}

// listNext is where the reader's actions on task id return to while the
// page carries a state: the task with that state, so a triage pass keeps
// its filters. "" with none, which leaves each action on its own default
// (the task's page).
func (q taskQuery) listNext(id string) string {
	if q.QS() == "" {
		return ""
	}
	return q.href("/console/tasks/" + id)
}

// taskView is the Tasks page's controls under its state: the text filter's
// hidden fields, the project switcher, the plan steps toggle, the sort menu
// and the closed pager. HTML only.
type taskView struct {
	Query taskQuery
	// QS is the state as a ?query suffix: every row's link carries it.
	QS string
	// Filtered is a filter that keeps tasks out (narrowed); ClearHref goes
	// back to the default list, the sort kept; SearchHref looks for the
	// text across everything, on Search.
	Filtered              bool
	ClearHref, SearchHref string
	// Keep is the text filter's hidden inputs.
	Keep []libField
	// Projects is the project menu the switcher is built from (Scope),
	// ProjectLabel its current choice.
	Projects     []libLink
	ProjectLabel string
	Scope        projectSwitcher
	// PlanClear drops the plan filter.
	PlanClear string
	// Sorts is the sort menu; SortLabel its choice.
	Sorts     []libLink
	SortLabel string
	// ClosedAllHref pages through every closed task; ClosedNewer and
	// ClosedOlder step a page of them.
	ClosedAllHref, ClosedNewer, ClosedOlder string
	// StepsOnly says the default list is empty while plan steps exist, so
	// the page offers them rather than saying there are no tasks.
	StepsOnly bool
	// Lenses is the list's two reaches: the tasks outside a plan, and those
	// with every plan's steps beside them (?steps=1).
	Lenses []libLink
}

// newTaskView draws the controls for state q over data; names are the
// projects' display names, for the switcher to match by typing. A choice
// that changes what the list holds starts its closed pages over.
func newTaskView(q taskQuery, data tasksData, names map[string]string) *taskView {
	v := &taskView{Query: q, QS: q.QS(), Filtered: q.narrowed()}
	const list = "/console/tasks"
	fresh := func(mut func(*taskQuery)) string {
		o := q
		o.Page = 1
		mut(&o)
		return o.href(list)
	}
	v.ClearHref = fresh(func(o *taskQuery) { *o = taskQuery{Sort: q.Sort, Page: 1} })
	if q.Q != "" {
		v.SearchHref = "/console/search?q=" + url.QueryEscape(q.Q)
	}
	keep := q.values()
	keep.Del("q")
	keep.Del("page")
	keys := make([]string, 0, len(keep))
	for name := range keep {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		v.Keep = append(v.Keep, libField{Name: name, Value: keep.Get(name)})
	}

	total := 0
	for _, p := range data.Projects {
		total += p.Open
	}
	v.Projects = []libLink{{Label: "All projects", Href: fresh(func(o *taskQuery) { o.Project = "" }),
		Count: total, On: q.Project == ""}}
	v.ProjectLabel = "All"
	chosen := q.Project
	if chosen == validate.GlobalProject {
		chosen = ""
	}
	listed := false
	for _, p := range data.Projects {
		listed = listed || (q.Project != "" && p.Project == chosen)
	}
	entries := data.Projects
	if q.Project != "" && !listed {
		entries = append(slices.Clone(entries), taskProjectCount{Project: chosen})
	}
	for _, p := range entries {
		slug, label, title := p.Project, p.Project, names[p.Project]
		if slug == "" {
			slug, label, title = validate.GlobalProject, "global", ""
		}
		if title == label {
			title = ""
		}
		on := q.Project != "" && p.Project == chosen
		if on {
			v.ProjectLabel = label
		}
		v.Projects = append(v.Projects, libLink{Label: label, Href: fresh(func(o *taskQuery) { o.Project = slug }),
			Title: title, Count: p.Open, On: on, Value: slug})
	}

	if q.Plan != "" {
		v.PlanClear = fresh(func(o *taskQuery) { o.Plan = "" })
	}
	v.Lenses = []libLink{
		{Label: "Loose tasks", Href: fresh(func(o *taskQuery) { o.Steps, o.Loose = false, true }), On: !q.withSteps(),
			Title: "The tasks outside a plan: what tasks_ready hands an agent"},
		{Label: "With plan steps", Href: fresh(func(o *taskQuery) { o.Steps, o.Loose = true, false }), On: q.withSteps(),
			Title: "Every plan's steps beside them, each with its plan"},
	}
	for _, key := range taskSortKeys {
		o := q
		o.Sort = key
		label := "Oldest first"
		if key == taskSortNewest {
			label = "Newest first"
		}
		if key == q.Sort {
			v.SortLabel = label
		}
		v.Sorts = append(v.Sorts, libLink{Label: label, Href: o.href(list), On: key == q.Sort})
	}
	closedAt := "#" + taskGroupID(taskGroupClosed)
	if !q.ClosedAll {
		shown := 0
		if g := data.List.group(taskGroupClosed); g != nil {
			shown = len(g.Rows)
		}
		if data.ClosedTotal > shown {
			v.ClosedAllHref = fresh(func(o *taskQuery) { o.ClosedAll = true }) + closedAt
		}
		return v
	}
	if data.ClosedPage > 1 {
		o := q
		o.Page = data.ClosedPage - 1
		v.ClosedNewer = o.href(list) + closedAt
	}
	if data.ClosedPage < data.ClosedPages {
		o := q
		o.Page = data.ClosedPage + 1
		v.ClosedOlder = o.href(list) + closedAt
	}
	return v
}

// taskRelease is the owner override for a claimed task: it force-releases the
// claim (reopening the task for any agent to claim) regardless of who holds it,
// and whether it holds one at all: a claimless start or a lapsed lease is
// released the same way. It is reachable only from this owner surface (the
// console button and the bearer-authenticated `seam task release --force`),
// never the agent MCP tools. A task no longer in progress has nothing to
// release: the owner is told so, a JSON caller gets a 409, never a 500.
//
// looseClaimField says the owner was shown a claim that had run out, or none
// (Home's loose ends, a row of the Tasks list): the release then leaves alone a claim
// that is live again when it is written.
func (s *Service) taskRelease(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := s.taskForAction(w, r)
	if !ok {
		return
	}
	next := r.PostFormValue("next")
	if t.Status != core.TaskInProgress {
		s.taskNothingToRelease(w, r, t.ID, next)
		return
	}
	released, err := s.releaseClaim(ctx, t.ID, r.PostFormValue(looseClaimField) != "")
	if err != nil {
		switch {
		case errors.Is(err, store.ErrTaskNotFound):
			s.notFound(w, r, "No task with id "+t.ID+".")
		case errors.Is(err, store.ErrTaskClaimLive):
			s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
				"Nothing was released: an agent has claimed this task again since the page showed it.")
		case errors.Is(err, store.ErrTaskClaimConflict):
			// It left in progress between the read and the release.
			s.taskNothingToRelease(w, r, t.ID, next)
		default:
			s.serverError(w, r, err)
		}
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, taskDetailJSON(released))
		return
	}
	http.Redirect(w, r, releaseNext(next, released.ID), http.StatusSeeOther)
}

// releaseClaim is the release itself: the store's force-release of the task
// id, which refuses one that is not in progress in its own transaction
// (store.ErrTaskClaimConflict), and its event. loose says the owner was shown
// a claim that had run out, or none: one that is live again by then stays with
// its holder (store.ErrTaskClaimLive). The route and a paired phone's signed
// decision (phone_apply.go) both end here.
func (s *Service) releaseClaim(ctx context.Context, id string, loose bool) (core.Task, error) {
	release := store.ForceReleaseTask
	if loose {
		release = store.ReleaseLooseClaim
	}
	released, err := release(ctx, s.writeDB(), id, time.Now().UTC())
	if err != nil {
		return core.Task{}, err
	}
	if s.cfg.Events != nil {
		if _, err := s.eventLog(ctx).Record(ctx, core.Event{
			Kind: core.EventTaskTransition, ProjectSlug: released.ProjectSlug, ItemID: released.ID,
			Payload: decidedBy(ctx, map[string]any{"to": string(released.Status), "released": true, "by": "console"}),
		}); err != nil {
			s.logger.Warn("console: record task release event", "error", err)
		}
	}
	return released, nil
}

// taskNothingToRelease answers a release of a task that is not in progress:
// the owner's page says so, a JSON caller reads it as a 409.
func (s *Service) taskNothingToRelease(w http.ResponseWriter, r *http.Request, id, next string) {
	s.taskAnswer(w, r, id, next, http.StatusConflict, "notice",
		"Nothing to release: the task is not in progress.")
}

// releaseNext resolves where a force-release returns to (taskNext).
func releaseNext(raw, taskID string) string {
	return taskNext(raw, taskID, "notice", "Released the claim.")
}

// taskNext resolves where an owner's task action returns to, carrying its
// one-shot flash (param is "notice" or "error"). The task's page is the
// default, but the actions also live on surfaces that own their own view --
// the project workspace's step dossier, which posts its own URL -- and
// redirecting those to the library would morph the workspace into it.
// nextAddress refuses anything off-console; a refused next falls back to the
// task rather than dumping the owner on Home. A flash the next
// already carried is dropped, and a fragment stays last.
func taskNext(raw, taskID, param, msg string) string {
	dest := "/console/tasks/" + taskID
	if next, ok := nextAddress(raw); ok {
		dest = next
	}
	dest, frag, hasFrag := strings.Cut(dest, "#")
	path, query, _ := strings.Cut(dest, "?")
	var kept []string
	for _, part := range strings.Split(query, "&") {
		if part == "" || strings.HasPrefix(part, "notice=") || strings.HasPrefix(part, "error=") {
			continue
		}
		kept = append(kept, part)
	}
	kept = append(kept, param+"="+url.QueryEscape(msg))
	out := path + "?" + strings.Join(kept, "&")
	if hasFrag {
		out += "#" + frag
	}
	return out
}

// The owner's task actions (plan:console-ux-pass UX 06): mark a task done,
// drop it, reopen it, and mark its gate as handled, beside the release above.
// Each goes through the store call tasks_update makes (store.UpdateTaskDetailed),
// so the holder rule, the unblocking of dependents and the plan settlement are
// the MCP path's own, and records the task.transition event it records, with
// "by": "console" and no session.

// gateClearedByOwner is who a gate the console clears was cleared by
// (store.TaskGateClear: "owner" from an owner surface).
const gateClearedByOwner = "owner"

// taskStatusMoves are the statuses POST /console/tasks/{id}/status moves a
// task to, with what the notice says was done; the notice then names the
// task (the decision contract, follow.go).
var taskStatusMoves = map[core.TaskStatus]string{
	core.TaskDone:    "Marked done",
	core.TaskDropped: "Dropped",
	core.TaskOpen:    "Reopened",
}

// taskStatus moves a task to done, dropped or open (the form's to). It
// refuses to close a task a live claim holds -- the owner releases the claim
// first, which tells its holder -- and a reopen of a task in progress, which
// the release is. A move to the status the task already has writes nothing.
func (s *Service) taskStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := s.taskForAction(w, r)
	if !ok {
		return
	}
	next := r.PostFormValue("next")
	to := core.TaskStatus(strings.TrimSpace(r.PostFormValue("to")))
	notice, valid := taskStatusMoves[to]
	if !valid {
		s.formError(w, r, http.StatusBadRequest, "to must be done, dropped or open")
		return
	}
	switch {
	case t.Status == to:
		s.taskAnswer(w, r, t.ID, next, http.StatusOK, "notice", "The task is already "+string(to)+".")
		return
	case to == core.TaskOpen && !t.Status.Closed():
		s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
			"The task is in progress, not closed: Release claim reopens it.")
		return
	}
	if s.refusedHeld(w, r, t, next) {
		return
	}
	res, err := store.UpdateTaskDetailed(ctx, s.writeDB(), t.ID, store.TaskPatch{Status: &to}, "", time.Now().UTC())
	if err != nil {
		s.taskActionFailed(w, r, t.ID, next, err)
		return
	}
	s.recordTaskAction(ctx, res, nil)
	s.offerStatusUndo(w, r, res, next)
	s.taskActionDone(w, r, res.Task, next, notice+": "+shownTitle(res.Task.Title)+".")
}

// offerStatusUndo names the move that takes a status move back (the decision
// contract, follow.go): Reopen for a task just closed, and the status it had
// for one just reopened, through this same route, so the holder rule and the
// unblocking are the route's own. A task closed while in progress reopens:
// nothing puts a claim back.
func (s *Service) offerStatusUndo(w http.ResponseWriter, r *http.Request, res store.TaskUpdateResult, next string) {
	back := res.From
	if !back.Closed() {
		back = core.TaskOpen
	}
	if back == res.Task.Status {
		return
	}
	fields := url.Values{"to": {string(back)}}
	if next != "" {
		fields.Set("next", next)
	}
	offerUndo(w, r, "/console/tasks/"+url.PathEscape(res.Task.ID)+"/status", fields)
}

// taskGateClear marks a task's open gate as handled, with the owner's
// optional one-line note: a step's gate clears and the step goes ahead once
// nothing else blocks it; a gate clears and closes as done, which unblocks
// the tasks that depend on it. The clearance names the owner.
//
// The form names the gate it was drawn for (mark, store.GateMark), and the
// store compares it with the gate it would clear, in the clearing's own
// transaction. A gate that asks something else by then is not cleared and
// nothing is stored: the answer was given to another question. A note with
// no mark comes from a page that cannot say which question it answered, and
// is refused the same way; Mark as handled alone, with no note, needs none.
//
// A step a live claim holds is cleared all the same, as tasks_update
// gate_clear clears it for any session (the store's holder-lock exception,
// passesHolderLock): the gate waits on a person, not on the holder, and the
// holder is told once. A gate-kind task a claim holds is refused (refusedHeld).
func (s *Service) taskGateClear(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := s.taskForAction(w, r)
	if !ok {
		return
	}
	next := r.PostFormValue("next")
	// One line: a note typed across lines, or padded, reads as one.
	note := strings.Join(strings.Fields(r.PostFormValue("note")), " ")
	mark := strings.TrimSpace(r.PostFormValue("mark"))
	switch {
	case !t.Gate.Set():
		s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error", "The task has no gate to mark as handled.")
		return
	case !t.Gate.Open():
		s.gateHandledBefore(w, r, t, next, note)
		return
	case mark == "" && note != "":
		s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
			"Nothing was stored: this page is too old to say which question you answered. "+gateAsksNow(t.Gate))
		return
	}
	if t.IsGate() && s.refusedHeld(w, r, t, next) {
		return
	}
	res, err := s.clearGate(ctx, t.ID, note, mark)
	if err != nil {
		s.gateNotCleared(w, r, t, next, note, err)
		return
	}
	did := "Marked as handled"
	if note != "" {
		did = "Answered"
	}
	msg := did + ": the step's gate is cleared."
	if res.Task.IsGate() {
		msg = did + ": the gate is done."
	}
	s.taskActionDone(w, r, res.Task, next, msg)
}

// clearGate is the clearing itself: the store's, which compares mark with the
// gate it would clear inside its own transaction (store.ErrTaskGateChanged),
// and its event. The route and a paired phone's signed decision
// (phone_apply.go) both end here.
func (s *Service) clearGate(ctx context.Context, id, note, mark string) (store.TaskUpdateResult, error) {
	res, err := store.UpdateTaskDetailed(ctx, s.writeDB(), id, store.TaskPatch{
		ClearGate: &store.TaskGateClear{By: gateClearedByOwner, Note: note, Mark: mark},
	}, "", time.Now().UTC())
	if err != nil {
		return store.TaskUpdateResult{}, err
	}
	s.recordTaskAction(ctx, res, map[string]any{"gate": "cleared"})
	return res, nil
}

// gateNotCleared answers a clearing the store refused: the gate asks
// something else than the page showed, or was cleared between the read and
// the write. Anything else is taskActionFailed's.
func (s *Service) gateNotCleared(w http.ResponseWriter, r *http.Request, t core.Task, next, note string, err error) {
	changed := errors.Is(err, store.ErrTaskGateChanged)
	if changed || errors.Is(err, store.ErrTaskGate) {
		now, rerr := store.TaskByID(r.Context(), s.db(r.Context()), t.ID)
		switch {
		case rerr != nil:
		case now.Gate.Set() && !now.Gate.Open():
			s.gateHandledBefore(w, r, now, next, note)
			return
		case changed:
			what := "what this task waits for"
			if now.Gate.Decision != "" {
				what = "the question"
			}
			s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
				"Nothing was stored: "+what+" changed after the page showed it. "+gateAsksNow(now.Gate))
			return
		}
	}
	s.taskActionFailed(w, r, t.ID, next, err)
}

// gateHandledBefore answers a clearing of a gate that is cleared already. A
// second press of one button changes nothing and says so. An answer the gate
// did not take is an error: it reaches nobody, whoever was first.
func (s *Service) gateHandledBefore(w http.ResponseWriter, r *http.Request, t core.Task, next, note string) {
	switch {
	case note == "" || note == t.Gate.Note:
		s.taskAnswer(w, r, t.ID, next, http.StatusOK, "notice", "The gate is already handled.")
	case t.Gate.Note == "":
		s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
			"The gate is already handled: your answer was not stored.")
	default:
		s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
			"The gate is already handled, with \u201c"+snippet(t.Gate.Note, gateQuoteRunes)+"\u201d: your answer was not stored.")
	}
}

// gateQuoteRunes is how much of a question or an answer a notice quotes.
const gateQuoteRunes = 160

// gateAsksNow says what a gate asks as it stands, for an answer that was not
// stored: the page the notice lands on may not draw it (it can wait on
// somebody else by now), so the notice does.
func gateAsksNow(g core.TaskGate) string {
	switch {
	case !g.Set():
		return "It waits on nobody now."
	case !onOwner(g.Who):
		return "It waits on " + g.Who + " now: " + snippet(g.What, gateQuoteRunes)
	case g.Decision != "":
		return "It asks now: \u201c" + snippet(g.Decision, gateQuoteRunes) + "\u201d"
	}
	return "It waits on you now: " + snippet(g.What, gateQuoteRunes)
}

// gateArgWords are the tasks_update gate arguments the store's refusals
// name, each with the form's word for it, longest first so none is read
// inside another.
var gateArgWords = []struct{ arg, words string }{
	{"gate_ready_when", "ready when"},
	{"gate_decision", "the decision"},
	{"gate_what", "what"},
	{"gate_who", "who"},
}

// taskGateSet sets what a task waits on outside Seamless -- who must act and
// what must happen, with the optional decision and ready-when lines -- the
// way tasks_update gate_who and gate_what do (store.TaskGatePatch through
// store.UpdateTaskDetailed): a step whose gate is open leaves the ready queue
// for the people's, and stays there until the gate is marked as handled. A
// gate already cleared opens again as now set. It refuses a closed task, and
// one a live claim holds (as refusedHeld does), in its own words; setting the
// gate the task already has writes nothing. Each line is one line, as typed
// across lines or padded.
func (s *Service) taskGateSet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := s.taskForAction(w, r)
	if !ok {
		return
	}
	next := r.PostFormValue("next")
	line := func(name string) string { return strings.Join(strings.Fields(r.PostFormValue(name)), " ") }
	who, what := line("who"), line("what")
	if who == "" || what == "" {
		s.taskAnswer(w, r, t.ID, next, http.StatusBadRequest, "error",
			"Say who the task waits on and what must happen: both are needed to set its gate.")
		return
	}
	if t.Status.Closed() {
		s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error",
			"The task is "+string(t.Status)+": reopen it first, then say what it waits on.")
		return
	}
	edit := store.TaskGatePatch{Who: &who, What: &what}
	decision, readyWhen := line("decision"), line("ready_when")
	edit.Decision, edit.ReadyWhen = &decision, &readyWhen
	if t.Gate.Open() && t.Gate.Who == who && t.Gate.What == what && t.Gate.Decision == decision && t.Gate.ReadyWhen == readyWhen {
		s.taskAnswer(w, r, t.ID, next, http.StatusOK, "notice", "The task already waits on "+who+".")
		return
	}
	held := func(task core.Task) {
		s.taskAnswer(w, r, task.ID, next, http.StatusConflict, "error",
			s.holderName(ctx, task)+" has a live claim on this task: release the claim first, then say what it waits on.")
	}
	if t.ClaimLive(time.Now().UTC()) {
		held(t)
		return
	}
	res, err := store.UpdateTaskDetailed(ctx, s.writeDB(), t.ID, store.TaskPatch{Gate: &edit}, "", time.Now().UTC())
	switch {
	case errors.Is(err, store.ErrTaskGate):
		s.taskAnswer(w, r, t.ID, next, http.StatusBadRequest, "error", "The gate was not set: "+gateRefusal(err)+".")
		return
	case errors.Is(err, store.ErrTaskClaimConflict):
		// Claimed between the read and the write.
		if now, rerr := store.TaskByID(ctx, s.db(ctx), t.ID); rerr == nil {
			t = now
		}
		held(t)
		return
	case err != nil:
		s.taskActionFailed(w, r, t.ID, next, err)
		return
	}
	s.recordTaskAction(ctx, res, map[string]any{"gate": "set"})
	s.taskActionDone(w, r, res.Task, next, "Waits on "+who+" now: it stays out of the ready queue until its gate is marked as handled.")
}

// gateRefusal is the store's gate refusal in the owner's words: why, with
// the form's field names for the tasks_update arguments.
func gateRefusal(err error) string {
	why := err.Error()
	if _, after, found := strings.Cut(why, store.ErrTaskGate.Error()+": "); found {
		why = after
	}
	for _, f := range gateArgWords {
		why = strings.ReplaceAll(why, "("+f.arg+")", "")
		why = strings.ReplaceAll(why, f.arg, f.words)
	}
	return strings.Join(strings.Fields(why), " ")
}

// taskActions are the owner's actions a task offers, as of the read: the
// buttons the reader and the peek render (task_shared.html's task-actions),
// each the route above that would take it.
type taskActions struct {
	// Release: the task is in progress, so there is a claim to take, live or
	// lapsed, or none at all (a claimless start). Offered holder or not.
	Release bool
	// Held: a live claim holds the task, so nothing closes it until the claim
	// is released; the page names the holder (taskDetail.Holder).
	Held bool
	// Done and Drop close an open or in-progress task no live claim holds.
	// A gate whose gate is still open closes by being marked as handled, so it
	// offers no Done.
	Done, Drop bool
	// Reopen: a done or dropped task.
	Reopen bool
	// Handle: the task's own gate is open and no live claim holds the task,
	// or a live claim holds a step whose own gate is open (clearing a step's
	// gate passes its holder's claim): Mark as handled, with a note.
	Handle bool
	// WaitOn: an open or in-progress task no live claim holds, whose own gate
	// is not open: Set a gate sets one (who and what).
	WaitOn bool
}

// actionsFor is the set of actions t offers; live is core.Task.ClaimLive as
// of the read.
func actionsFor(t core.Task, live bool) taskActions {
	a := taskActions{Release: t.Status == core.TaskInProgress, Held: live}
	switch {
	case t.Status.Closed():
		a.Reopen = true
	case live:
		a.Handle = t.Gate.Open() && !t.IsGate()
	default:
		a.Handle = t.Gate.Open()
		a.Done = !(t.IsGate() && a.Handle)
		a.Drop = true
		a.WaitOn = !a.Handle
	}
	return a
}

// taskForAction reads the task an owner's action names through the request's
// handle, which hides a locked project's tasks: such a task, like one that
// does not exist, answers not found with no title. The action itself runs on
// the write handle (writeDB), which sees every project.
func (s *Service) taskForAction(w http.ResponseWriter, r *http.Request) (core.Task, bool) {
	id := r.PathValue("id")
	t, err := store.TaskByID(r.Context(), s.db(r.Context()), id)
	if err != nil {
		if errors.Is(err, store.ErrTaskNotFound) {
			s.notFound(w, r, "No task with id "+id+".")
			return core.Task{}, false
		}
		s.serverError(w, r, err)
		return core.Task{}, false
	}
	return t, true
}

// refusedHeld refuses, and reports that it did, an action on a task a live
// claim holds: the console never closes a task over its holder's head (the
// holder rule UpdateTask keeps for every caller but the holder). The owner
// releases the claim first, which tells the holder.
func (s *Service) refusedHeld(w http.ResponseWriter, r *http.Request, t core.Task, next string) bool {
	if !t.ClaimLive(time.Now().UTC()) {
		return false
	}
	s.taskAnswer(w, r, t.ID, next, http.StatusConflict, "error", s.heldLine(r.Context(), t))
	return true
}

// heldLine says who holds a task's live claim and what the owner does first.
func (s *Service) heldLine(ctx context.Context, t core.Task) string {
	return s.holderName(ctx, t) + " has a live claim on this task: release the claim first, then close it."
}

// holderName names who holds a task's claim: its session, or an agent.
func (s *Service) holderName(ctx context.Context, t core.Task) string {
	if h := holderLink(t.ClaimedBy, s.sessionNamer(ctx)); h != nil {
		return h.Name
	}
	return "An agent"
}

// taskActionFailed answers a store refusal of an owner's task action: a claim
// taken between the read and the write is the holder's line, a gate change
// the store refuses says why, and anything else is a server error.
func (s *Service) taskActionFailed(w http.ResponseWriter, r *http.Request, id, next string, err error) {
	ctx := r.Context()
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
		s.notFound(w, r, "No task with id "+id+".")
	case errors.Is(err, store.ErrTaskClaimConflict):
		line := "An agent claimed this task a moment ago: release the claim first, then close it."
		if t, rerr := store.TaskByID(ctx, s.db(ctx), id); rerr == nil && t.ClaimLive(time.Now().UTC()) {
			line = s.heldLine(ctx, t)
		}
		s.taskAnswer(w, r, id, next, http.StatusConflict, "error", line)
	case errors.Is(err, store.ErrTaskGate):
		why := err.Error()
		if _, after, found := strings.Cut(why, store.ErrTaskGate.Error()+": "); found {
			why = after
		}
		s.taskAnswer(w, r, id, next, http.StatusBadRequest, "error", "The gate was not marked as handled: "+why+".")
	default:
		s.serverError(w, r, err)
	}
}

// recordTaskAction records an owner's task action as the task.transition
// event tasks_update records -- the status before and after, plus extra --
// with "by": "console" and no session: a console action attributes no
// session to a plan (plan-token-attribution-contract). The recorder mints
// plan.shipped from it when it closes a plan's last step, as it does for the
// MCP path's event.
func (s *Service) recordTaskAction(ctx context.Context, res store.TaskUpdateResult, extra map[string]any) {
	if s.cfg.Events == nil {
		return
	}
	payload := map[string]any{"to": string(res.Task.Status), "from": string(res.From), "by": "console"}
	for k, v := range extra {
		payload[k] = v
	}
	payload = decidedBy(ctx, payload)
	if _, err := s.eventLog(ctx).Record(ctx, core.Event{
		Kind: core.EventTaskTransition, ProjectSlug: res.Task.ProjectSlug, ItemID: res.Task.ID, Payload: payload,
	}); err != nil {
		s.logger.Warn("console: record task action event", "task", res.Task.ID, "error", err)
	}
}

// taskActionDone answers a landed action: the task as JSON, or the page the
// owner acted from with the action's notice.
func (s *Service) taskActionDone(w http.ResponseWriter, r *http.Request, t core.Task, next, notice string) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, taskDetailJSON(t))
		return
	}
	http.Redirect(w, r, taskNext(next, t.ID, "notice", notice), http.StatusSeeOther)
}

// taskAnswer answers an action that changed nothing: a JSON caller gets msg
// with status (an error unless status is 200), a browser the page it acted
// from with msg as its flash.
func (s *Service) taskAnswer(w http.ResponseWriter, r *http.Request, id, next string, status int, param, msg string) {
	if wantsJSON(r) {
		if status == http.StatusOK {
			writeJSON(w, status, map[string]string{"id": id, "notice": msg})
			return
		}
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	http.Redirect(w, r, taskNext(next, id, param, msg), http.StatusSeeOther)
}

// taskDetailJSON is the minimal task view returned to a CLI/JSON caller of
// taskRelease, so `seam task release --force` can print the reopened task.
func taskDetailJSON(t core.Task) map[string]any {
	return map[string]any{
		"id": t.ID, "title": t.Title, "project": t.ProjectSlug, "status": string(t.Status),
	}
}

// closedAt returns the rail timestamp for a terminal task. Legacy rows without
// closed_at fall back to their final update rather than sorting at time zero.
func closedAt(t core.Task) time.Time {
	if t.ClosedAt != nil {
		return *t.ClosedAt
	}
	return t.UpdatedAt
}

// sortTaskRowsNewest orders an open-state rail group newest-created first.
// ID is the deterministic newest-first tie-breaker.
func sortTaskRowsNewest(rows []taskRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].Created.Equal(rows[j].Created) {
			return rows[i].Created.After(rows[j].Created)
		}
		return rows[i].ID > rows[j].ID
	})
}

// sortTaskRowsOldest orders an open-state rail group oldest-created first,
// ties by id: the order the store reads the queue in, and agents claim in.
func sortTaskRowsOldest(rows []taskRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].Created.Equal(rows[j].Created) {
			return rows[i].Created.Before(rows[j].Created)
		}
		return rows[i].ID < rows[j].ID
	})
}

// taskRows projects tasks into rows. A row knows its blockers only when its
// list read them: an open row with dependencies reads them through
// readRowBlockers, or a list of ready tasks has none to read.
func taskRows(tasks []core.Task) []taskRow {
	now := time.Now().UTC()
	out := make([]taskRow, 0, len(tasks))
	for _, t := range tasks {
		row := rowOf(t, now)
		row.blockersRead = len(t.DependsOn) == 0
		out = append(out, row)
	}
	return out
}

// rowOf is the row every list projects a task into, as of now: its blockers
// are its list's to read.
func rowOf(t core.Task, now time.Time) taskRow {
	row := taskRow{
		ID: t.ID, Title: t.Title, Project: t.ProjectSlug, Status: string(t.Status),
		Favorite: t.Favorite, Deps: len(t.DependsOn), Account: t.Account, Created: t.CreatedAt, Closed: t.ClosedAt,
		Kind: taskKind(t), Gate: gateView(t),
		ClaimedBy: t.ClaimedBy, ClaimLive: t.ClaimLive(now),
		Plan: t.PlanSlug, Updated: t.UpdatedAt, Proposed: t.Approval.Proposed(),
		dependsOn: t.DependsOn,
	}
	if t.ClaimedBy != "" && t.Status == core.TaskInProgress {
		row.Lease, row.LeaseExpiry = claimLease(t.LeaseExpiresAt, row.ClaimLive, now), t.LeaseExpiresAt
	}
	return row
}

// heldRows names each row's holder, the session its claim names.
func heldRows(rows []taskRow, namer func(string) core.Session) []taskRow {
	for i := range rows {
		rows[i].Holder = holderLink(rows[i].ClaimedBy, namer)
	}
	return rows
}

// readRowBlockers reads the unfinished blockers of the open rows a list
// projected without them (taskRows), in one query through the request's
// handle, and the ones in locked projects by project only
// (markLockedBlockers' rule), so each row's word tells ready from blocked.
func (s *Service) readRowBlockers(ctx context.Context, rows []taskRow) error {
	var ids, open []string
	for _, r := range rows {
		if r.blockersRead || core.TaskStatus(r.Status).Closed() {
			continue
		}
		open = append(open, r.ID)
		for _, id := range r.dependsOn {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if len(open) == 0 {
		return nil
	}
	deps, err := store.TasksByIDs(ctx, s.db(ctx), ids)
	if err != nil {
		return err
	}
	var lockedBy map[string][]string
	if locked := lockedProjects(ctx); len(locked) > 0 {
		if lockedBy, err = store.OpenBlockerProjects(ctx, s.writeDB(), open, locked); err != nil {
			return err
		}
	}
	for i := range rows {
		r := &rows[i]
		if r.blockersRead || core.TaskStatus(r.Status).Closed() {
			continue
		}
		for _, id := range r.dependsOn {
			if d, ok := deps[id]; ok && !d.Status.Closed() {
				r.Blockers = append(r.Blockers, blocker{ID: d.ID, Title: d.Title, Status: string(d.Status),
					Kind: taskKind(d), Gate: gateView(d), project: d.ProjectSlug})
			}
		}
		r.LockedBlockers = lockedBy[r.ID]
		r.blockersRead = true
	}
	return nil
}

func blockedRows(blocked []store.BlockedTask) []taskRow {
	now := time.Now().UTC()
	out := make([]taskRow, 0, len(blocked))
	for _, b := range blocked {
		row := rowOf(b.Task, now)
		row.blockersRead = true
		for _, bl := range b.Blockers {
			row.Blockers = append(row.Blockers, blocker{ID: bl.ID, Title: bl.Title, Status: string(bl.Status),
				Kind: taskKind(bl), Gate: gateView(bl), project: bl.ProjectSlug})
		}
		out = append(out, row)
	}
	return out
}

// suggestOnTaskRows marks the rows of a list the Gardener has a waiting
// suggestion about: one statement for the page, whatever the number of rows
// (suggestionsFor).
func (s *Service) suggestOnTaskRows(ctx context.Context, list *taskList) {
	if list == nil {
		return
	}
	var ids []string
	for _, g := range list.Groups {
		for _, r := range g.Rows {
			ids = append(ids, r.ID)
		}
	}
	sugg := s.suggestionsFor(ctx, ids)
	for gi := range list.Groups {
		for ri := range list.Groups[gi].Rows {
			row := &list.Groups[gi].Rows[ri]
			row.Suggest = sugg[row.ID]
		}
	}
}
