package plans

// The graph pass (plan:console-next, step P1): one computation over a plan's
// dependency edges. BuildGraph is pure: tasks and edges in, facts out, no
// database and no clock, so every surface that words a plan (its card, its
// page, Now, the Diary, the owner's API) says the same thing about it.
//
// The rules are the store's own (internal/store/tasks_gates.go), read once
// over the whole chain instead of one edge at a time:
//
//   - A finished step, done or dropped alike, blocks nothing and waits on
//     nothing: it is in no layer, no gate holds it, it counts in no number,
//     and a step whose only blockers are finished can start. One fact still
//     reads it: a dependency path that runs through a finished step is a
//     path all the same (StartPaths).
//   - A gate (a task of kind gate) and a step whose own gate is open wait on
//     a person: neither can start, both stay in their layer, and both hold
//     every unfinished task behind them (Gates).
//   - A step in progress, and a step held for the owner's approval, are in
//     their layer and not in Start.
//   - A task outside the plan is read like any other when the caller hands
//     it over (Outside): it is in a layer while a step of the plan waits on
//     it, it counts in what a step of the plan unblocks, and it is never in
//     Start. An edge to a task the caller did not hand over counts that task
//     as finished, the rule the console words a row by, and Unknown names
//     the edge so the caller can tell.
//   - A blocker in a locked project is never handed over. The caller says
//     how many a step has (Hidden); the step cannot start, and nothing else
//     is said of the blocker: it stays a step in a locked project.
//   - The store refuses an edge that would close a cycle. Handed one anyway,
//     the pass still ends, and Cycle names the tasks on it or behind it.
//
// What the pass can never say is that two steps are safe to run at the same
// time: a task does not record the files it touches. Its answer is narrower,
// and worded so: there is no dependency between them.

import (
	"cmp"
	"math"
	"slices"

	"github.com/arctop/seamless/internal/core"
)

// GraphStep is one task as the pass reads it. The zero value but for ID is
// an open step of the plan that nothing but its edges holds.
type GraphStep struct {
	// ID is the task's id. A blank id, and a second step with an id already
	// seen, are skipped.
	ID string
	// Outside marks a task that is not a step of the plan: a blocker or a
	// dependent the caller's read followed out of it.
	Outside bool
	// Closed is a finished task: done or dropped, which the pass reads alike.
	Closed bool
	// Started is a task in progress, held by a claim or not.
	Started bool
	// Gate is a task of kind gate: a person's action the tasks behind it
	// wait for. Nobody claims it.
	Gate bool
	// OwnGate is a step whose own gate is open: it waits on a person.
	OwnGate bool
	// Proposed is a task held for the owner's approval: not claimable until
	// it is approved.
	Proposed bool
	// Hidden counts the unfinished blockers the caller knows the task has
	// and cannot hand over: the ones in a locked project it does not read.
	Hidden int
}

// GraphEdge is one dependency: Task waits on DependsOn (a task_deps row). An
// edge with a blank end, and one whose Task was not handed over, is skipped.
type GraphEdge struct {
	// Task is the id of the task that waits.
	Task string `json:"task"`
	// DependsOn is the id of the task it waits on.
	DependsOn string `json:"dependsOn"`
}

// GraphFacts is what the pass says of one unfinished task.
type GraphFacts struct {
	// ID is the task's id.
	ID string `json:"id"`
	// Outside repeats GraphStep.Outside: the task is no step of the plan.
	Outside bool `json:"outside,omitempty"`
	// Layer is the task's index in Graph.Layers, -1 for a task in none: one
	// outside the plan that no step of the plan waits on, and one that waits
	// on an unfinished cycle.
	Layer int `json:"layer"`
	// Column is the column a board draws the task in: ColumnNow for one that
	// nothing unfinished comes before, or that somebody started; ColumnNext
	// for one that waits on the tasks of Now; ColumnThen for everything
	// later. A task with a hidden blocker is never in Now unless it is
	// started: something it waits on is not finished.
	Column string `json:"column"`
	// Ready says an agent could claim the task now: open, no gate of its own,
	// not held for approval, and no unfinished blocker, handed over or hidden.
	Ready bool `json:"ready"`
	// Unblocks counts the unfinished tasks that wait on this one through the
	// whole chain, not only the ones that name it (Graph.Behind lists them).
	Unblocks int `json:"unblocks"`
	// HeldBy is the gates of Graph.Gates that hold the task, by id, in
	// Gates' order. A step whose own gate is open names itself.
	HeldBy []string `json:"heldBy,omitempty"`
}

// The columns of a plan's unfinished work (GraphFacts.Column), in reading
// order. A finished step is in none of them.
const (
	ColumnNow  = "now"
	ColumnNext = "next"
	ColumnThen = "then"
)

// GraphGate is one open gate and everything it holds.
type GraphGate struct {
	// ID is the gate: a task of kind gate, or a step whose own gate is open.
	ID string `json:"id"`
	// Own marks a step's own gate (GraphStep.OwnGate on a task that is not
	// of kind gate): the step is then the first task it holds.
	Own bool `json:"own,omitempty"`
	// Holds is every unfinished task that waits for the gate, through the
	// whole chain, nearest first (by layer, then in the plan's order). For a
	// step's own gate it starts with the step itself.
	Holds []string `json:"holds"`
}

// GraphPath says two steps of Graph.Start have a dependency path between
// them: Then waits on First through steps that are finished.
type GraphPath struct {
	// First is the step the path leads back to.
	First string `json:"first"`
	// Then is the step that depends on it.
	Then string `json:"then"`
}

// Graph is the pass's result for one plan. Every list holds task ids, in the
// plan's own order (the order the steps were handed in) unless its field
// says otherwise, and is empty rather than nil.
type Graph struct {
	// Edges is every dependency the pass read: both ends handed over, each
	// edge once, finished steps' edges included, ordered by the task that
	// waits and then by the task it waits on.
	Edges []GraphEdge `json:"edges"`
	// Layers is the unfinished work in dependency order: Layers[0] waits on
	// no unfinished task that was handed over, and each later layer holds
	// the tasks whose last unfinished blocker sits in the layer before. It
	// holds the plan's unfinished steps and the unfinished tasks outside the
	// plan that one of them waits on. A task in Layers[0] is not always
	// claimable (it may be in progress, or wait on a person): Start says
	// which are.
	Layers [][]string `json:"layers"`
	// Start is the plan's steps an agent could claim now (GraphFacts.Ready).
	Start []string `json:"start"`
	// NoDependencyBetween is the steps of Start with no dependency path
	// between any two of them: Start in the plan's order, each step taken
	// unless StartPaths links it to one already taken. It equals Start
	// whenever StartPaths is empty. It says nothing about the files the
	// steps touch: a task records none.
	NoDependencyBetween []string `json:"noDependencyBetween"`
	// StartPaths is the pairs of Start that do have a dependency path
	// between them. Such a path runs through finished steps only: an
	// unfinished step on it would keep the later one from starting. The
	// pass finds the paths in the edges it was handed: store.PlanGraph
	// hands over every step of the plan, finished ones included, and
	// outside the plan stops at the first finished task, so a path that
	// leaves the plan through two finished tasks in a row is not read.
	StartPaths []GraphPath `json:"startPaths,omitempty"`
	// Steps is the facts of every unfinished task that was handed over.
	Steps []GraphFacts `json:"steps"`
	// Gates is every open gate that is a step of the plan or holds one, with
	// what it holds.
	Gates []GraphGate `json:"gates"`
	// LongestChain is the longest run of unfinished tasks, each waiting on
	// the one before it, that ends at a step of the plan: first to last. Its
	// length is how many tasks are left on the plan's longest way to done; a
	// tie goes to the earlier step in the plan's order.
	LongestChain []string `json:"longestChain"`
	// Cycle names the tasks on a dependency cycle, or behind one, in the
	// edges as they were handed over, finished steps included. The store
	// refuses such an edge, so a Cycle that is not empty says the graph is
	// damaged. A task that waits on an unfinished cycle is in no layer, is
	// never in Start, and is left out of LongestChain.
	Cycle []string `json:"cycle,omitempty"`
	// Unknown is the edges of a task in Layers that name a blocker the pass
	// was not handed. The pass read each such blocker as finished.
	Unknown []GraphEdge `json:"unknown,omitempty"`

	// The index Behind and Fact read: the tasks' ids in the order handed in,
	// each id's place, each task's unfinished dependents, its depth (-1 in
	// no order), and its place in Steps (-1 for a finished task).
	ids      []string
	pos      map[string]int
	liveDown [][]int
	depth    []int
	fact     []int
}

// BuildGraph runs the pass over one plan: steps in the plan's own order, and
// the edges between them. It always ends, whatever the edges, and never
// fails: what it could not read it names (Cycle, Unknown).
func BuildGraph(steps []GraphStep, edges []GraphEdge) Graph {
	g := Graph{Edges: []GraphEdge{}, Layers: [][]string{}, Start: []string{}, NoDependencyBetween: []string{},
		Steps: []GraphFacts{}, Gates: []GraphGate{}, LongestChain: []string{}, pos: make(map[string]int, len(steps))}
	nodes := make([]GraphStep, 0, len(steps))
	for _, st := range steps {
		if _, dup := g.pos[st.ID]; st.ID == "" || dup {
			continue
		}
		g.pos[st.ID] = len(nodes)
		nodes = append(nodes, st)
		g.ids = append(g.ids, st.ID)
	}
	n := len(nodes)
	live := func(i int) bool { return !nodes[i].Closed }

	// The edges, each once, in a total order: up[i] are the tasks i waits on,
	// down[i] the tasks that wait on i, both sorted by place.
	type edge struct{ task, dep int }
	var known []edge
	type dangling struct {
		task int
		dep  string
	}
	var unknown []dangling
	for _, e := range edges {
		ti, ok := g.pos[e.Task]
		if !ok || e.DependsOn == "" {
			continue // an edge of a task the pass was not handed, or to no task, says nothing here
		}
		if di, ok := g.pos[e.DependsOn]; ok {
			known = append(known, edge{ti, di})
		} else {
			unknown = append(unknown, dangling{ti, e.DependsOn})
		}
	}
	slices.SortFunc(known, func(a, b edge) int { return cmp.Or(cmp.Compare(a.task, b.task), cmp.Compare(a.dep, b.dep)) })
	known = slices.Compact(known)
	up, down := make([][]int, n), make([][]int, n)
	liveUp := make([][]int, n)
	g.liveDown = make([][]int, n)
	for _, e := range known {
		up[e.task] = append(up[e.task], e.dep)
		down[e.dep] = append(down[e.dep], e.task)
		if live(e.task) && live(e.dep) {
			liveUp[e.task] = append(liveUp[e.task], e.dep)
			g.liveDown[e.dep] = append(g.liveDown[e.dep], e.task)
		}
		g.Edges = append(g.Edges, GraphEdge{Task: nodes[e.task].ID, DependsOn: nodes[e.dep].ID})
	}

	// Depth over the unfinished tasks: 0 with no unfinished blocker, else one
	// more than the deepest of them. A task that waits on an unfinished cycle
	// never comes up, and keeps -1.
	g.depth = topoDepth(n, liveUp, g.liveDown, live)
	// The same walk over every edge, finished steps included, finds a cycle
	// wherever it is.
	for i, d := range topoDepth(n, up, down, func(int) bool { return true }) {
		if d < 0 {
			g.Cycle = append(g.Cycle, nodes[i].ID)
		}
	}

	// In the layers: the plan's unfinished steps, and every unfinished task
	// one of them waits on, through the whole chain.
	scope := make([]bool, n)
	var stack []int
	for i := range nodes {
		if live(i) && !nodes[i].Outside {
			scope[i] = true
			stack = append(stack, i)
		}
	}
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, b := range liveUp[i] {
			if !scope[b] {
				scope[b] = true
				stack = append(stack, b)
			}
		}
	}
	layered := func(i int) bool { return scope[i] && g.depth[i] >= 0 }
	for i := range nodes {
		if !layered(i) {
			continue
		}
		for len(g.Layers) <= g.depth[i] {
			g.Layers = append(g.Layers, []string{})
		}
		g.Layers[g.depth[i]] = append(g.Layers[g.depth[i]], nodes[i].ID)
	}
	slices.SortFunc(unknown, func(a, b dangling) int { return cmp.Or(cmp.Compare(a.task, b.task), cmp.Compare(a.dep, b.dep)) })
	for _, u := range slices.Compact(unknown) {
		if live(u.task) && scope[u.task] {
			g.Unknown = append(g.Unknown, GraphEdge{Task: nodes[u.task].ID, DependsOn: u.dep})
		}
	}

	// Each unfinished task's facts, and the gates with what they hold.
	g.fact = make([]int, n)
	ready := make([]bool, n)
	for i, st := range nodes {
		g.fact[i] = -1
		if !live(i) {
			continue
		}
		ready[i] = !st.Started && !st.Gate && !st.OwnGate && !st.Proposed && st.Hidden <= 0 && len(liveUp[i]) == 0
		f := GraphFacts{ID: st.ID, Outside: st.Outside, Layer: -1, Ready: ready[i]}
		if layered(i) {
			f.Layer = g.depth[i]
		}
		behind := g.behind(i)
		f.Unblocks = len(behind)
		g.fact[i] = len(g.Steps)
		g.Steps = append(g.Steps, f)
		if ready[i] && !st.Outside {
			g.Start = append(g.Start, st.ID)
		}
		if !st.Gate && !st.OwnGate {
			continue
		}
		gate := GraphGate{ID: st.ID, Own: !st.Gate, Holds: make([]string, 0, len(behind)+1)}
		ofPlan := !st.Outside
		if gate.Own {
			gate.Holds = append(gate.Holds, st.ID)
		}
		for _, h := range behind {
			gate.Holds = append(gate.Holds, nodes[h].ID)
			ofPlan = ofPlan || !nodes[h].Outside
		}
		if ofPlan { // a gate outside the plan that holds no step of it is left out
			g.Gates = append(g.Gates, gate)
		}
	}
	for _, gate := range g.Gates {
		for _, id := range gate.Holds {
			held := &g.Steps[g.fact[g.pos[id]]]
			held.HeldBy = append(held.HeldBy, gate.ID)
		}
	}

	g.columns(nodes, liveUp)
	g.startPaths(nodes, up, ready)
	g.longestChain(nodes, liveUp, layered)
	return g
}

// columns fills each unfinished task's Column: how many columns it is past
// Now, counted from its unfinished blockers' own columns, so what waits only
// on a step somebody already started is next. A task in no order (on a
// cycle, or behind one) is later than anything that has one.
func (g *Graph) columns(nodes []GraphStep, liveUp [][]int) {
	order := make([]int, 0, len(g.Steps))
	for i := range nodes {
		if g.fact[i] >= 0 {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(g.depth[a], g.depth[b]) })
	past := make([]int, len(nodes))
	for _, i := range order {
		switch {
		case nodes[i].Started:
		case g.depth[i] < 0:
			past[i] = 2
		default:
			if nodes[i].Hidden > 0 {
				past[i] = 1
			}
			for _, b := range liveUp[i] {
				past[i] = max(past[i], past[b]+1)
			}
		}
		g.Steps[g.fact[i]].Column = []string{ColumnNow, ColumnNext, ColumnThen}[min(past[i], 2)]
	}
}

// topoDepth is each task's depth in the order the edges allow, among the
// tasks in says take part: 0 with no blocker among them, else one more than
// its deepest blocker, and -1 for a task that never comes up because it is on
// a cycle or behind one.
func topoDepth(n int, up, down [][]int, in func(int) bool) []int {
	depth, wait := make([]int, n), make([]int, n)
	var queue []int
	for i := range n {
		depth[i] = -1
		if !in(i) {
			continue
		}
		for _, b := range up[i] {
			if in(b) {
				wait[i]++
			}
		}
		if wait[i] == 0 {
			depth[i] = 0
			queue = append(queue, i)
		}
	}
	deepest := make([]int, n)
	for head := 0; head < len(queue); head++ {
		i := queue[head]
		for _, d := range down[i] {
			if !in(d) {
				continue
			}
			deepest[d] = max(deepest[d], depth[i]+1)
			if wait[d]--; wait[d] == 0 {
				depth[d] = deepest[d]
				queue = append(queue, d)
			}
		}
	}
	return depth
}

// behind is the unfinished tasks that wait on task i through the whole
// chain, nearest first: by depth, a task in no order last, then by place. i
// itself is never among them, cycle or not.
func (g *Graph) behind(i int) []int {
	seen := make([]bool, len(g.ids))
	seen[i] = true
	var out []int
	stack := []int{i}
	for len(stack) > 0 {
		at := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, d := range g.liveDown[at] {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
				stack = append(stack, d)
			}
		}
	}
	rank := func(i int) int {
		if g.depth[i] < 0 {
			return math.MaxInt
		}
		return g.depth[i]
	}
	slices.SortFunc(out, func(a, b int) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b)) })
	return out
}

// startPaths fills StartPaths and NoDependencyBetween: for each step of
// Start, the other steps of Start it leads back to over any edge, finished
// steps' included.
func (g *Graph) startPaths(nodes []GraphStep, up [][]int, ready []bool) {
	start := func(i int) bool { return ready[i] && !nodes[i].Outside }
	linked := map[[2]int]bool{}
	hasPath := make([]bool, len(nodes))
	for i := range nodes {
		if !start(i) || len(up[i]) == 0 {
			continue
		}
		seen := make([]bool, len(nodes))
		seen[i] = true
		stack := []int{i}
		var first []int
		for len(stack) > 0 {
			at := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, b := range up[at] {
				if seen[b] {
					continue
				}
				seen[b] = true
				stack = append(stack, b)
				if start(b) {
					first = append(first, b)
				}
			}
		}
		slices.Sort(first)
		for _, b := range first {
			g.StartPaths = append(g.StartPaths, GraphPath{First: nodes[b].ID, Then: nodes[i].ID})
			linked[[2]int{b, i}], linked[[2]int{i, b}] = true, true
			hasPath[b], hasPath[i] = true, true
		}
	}
	var taken []int
	for i := range nodes {
		if !start(i) || (hasPath[i] && slices.ContainsFunc(taken, func(t int) bool { return linked[[2]int{t, i}] })) {
			continue
		}
		taken = append(taken, i)
		g.NoDependencyBetween = append(g.NoDependencyBetween, nodes[i].ID)
	}
}

// longestChain fills LongestChain: from the deepest step of the plan that
// has a layer, back through the deepest blocker each time, the earlier one
// in the plan's order on a tie.
func (g *Graph) longestChain(nodes []GraphStep, liveUp [][]int, layered func(int) bool) {
	end := -1
	for i := range nodes {
		if layered(i) && !nodes[i].Outside && (end < 0 || g.depth[i] > g.depth[end]) {
			end = i
		}
	}
	for at := end; at >= 0; {
		g.LongestChain = append(g.LongestChain, nodes[at].ID)
		next := -1
		for _, b := range liveUp[at] {
			if g.depth[b] == g.depth[at]-1 {
				next = b
				break
			}
		}
		at = next
	}
	slices.Reverse(g.LongestChain)
}

// Behind returns the unfinished tasks that wait on id through the whole
// chain: what closing it unblocks in the end, nearest first (by layer, then
// in the plan's order). It is nil for a finished task, for one nothing waits
// on, and for an id the pass was not handed.
func (g Graph) Behind(id string) []string {
	i, ok := g.pos[id]
	if !ok || g.fact[i] < 0 {
		return nil
	}
	var out []string
	for _, d := range g.behind(i) {
		out = append(out, g.ids[d])
	}
	return out
}

// Fact returns the pass's facts for one unfinished task; false for a
// finished task and for an id the pass was not handed.
func (g Graph) Fact(id string) (GraphFacts, bool) {
	i, ok := g.pos[id]
	if !ok || g.fact[i] < 0 {
		return GraphFacts{}, false
	}
	return g.Steps[g.fact[i]], true
}

// GraphInput turns tasks as the store reads them (store.PlanGraph,
// store.TaskGraph) into BuildGraph's input: each task once, in the plan's own
// order (oldest created first, then by id), with its DependsOn as its edges.
// inPlan says which tasks the graph is about (a plan's own steps); every
// other task is Outside. hidden counts, by task id, the unfinished blockers a
// task has in locked projects the caller does not read; nil when it has
// none.
func GraphInput(tasks []core.Task, inPlan func(core.Task) bool, hidden map[string]int) ([]GraphStep, []GraphEdge) {
	ordered := slices.Clone(tasks)
	slices.SortStableFunc(ordered, func(a, b core.Task) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	steps := make([]GraphStep, 0, len(ordered))
	var edges []GraphEdge
	for _, t := range ordered {
		steps = append(steps, GraphStep{
			ID: t.ID, Outside: !inPlan(t), Closed: t.Status.Closed(), Started: t.Status == core.TaskInProgress,
			Gate: t.IsGate(), OwnGate: !t.IsGate() && t.Gate.Open(), Proposed: t.Approval.Proposed(),
			Hidden: hidden[t.ID],
		})
		for _, dep := range t.DependsOn {
			edges = append(edges, GraphEdge{Task: t.ID, DependsOn: dep})
		}
	}
	return steps, edges
}

// GraphForPlan runs the pass for the plan slug in project over the tasks
// store.PlanGraph read for it: the steps of that project and slug are the
// plan's, every other task is outside it. A plan is keyed by its project and
// slug, so the same slug in another project is another plan.
func GraphForPlan(project, slug string, tasks []core.Task, hidden map[string]int) Graph {
	return BuildGraph(GraphInput(tasks, func(t core.Task) bool {
		return t.ProjectSlug == project && t.PlanSlug == slug
	}, hidden))
}

// GraphForTasks runs the pass for a set of tasks that are no one plan (a
// ready queue's rows, a list's gates) over the tasks store.TaskGraph read
// for them: the tasks named by ids are the graph's own, every other task is
// outside it.
func GraphForTasks(ids []string, tasks []core.Task, hidden map[string]int) Graph {
	own := make(map[string]bool, len(ids))
	for _, id := range ids {
		own[id] = true
	}
	return BuildGraph(GraphInput(tasks, func(t core.Task) bool { return own[t.ID] }, hidden))
}
