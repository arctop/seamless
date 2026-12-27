package ownerapi

// The bounds of an answer. The lists a phone pages (the needs, a review's
// entries, the plans, the tasks) carry a cursor. Every other list of an
// answer is one read's own detail (a plan's steps, a day's threads, a task's
// blockers), served whole up to a bound: past it the answer says how many
// entries it left out, and the console's page shows them. So no answer grows
// with the corpus beyond what these constants allow.
const (
	// wakeMax bounds the wake rows a list carries: the newest.
	wakeMax = 200
	// columnMax bounds the steps of one column of a plan.
	columnMax = 200
	// graphMax bounds a plan's dependency facts: past it the graph is left
	// out and marked cut.
	graphMax = 2000
	// refsMax bounds a list of references: a task's blockers and dependents,
	// a plan's attached notes, a conversation's counterparts.
	refsMax = 200
	// dayMax bounds each list of a Diary day, and threadMax each list of one
	// of its threads.
	dayMax, threadMax = 100, 50
)

// capped is s cut to its first n entries, and how many it left out.
func capped[T any](s []T, n int) ([]T, int) {
	if len(s) <= n {
		return s, 0
	}
	return s[:n:n], len(s) - n
}

// newest is s cut to its last n entries, and how many it left out.
func newest[T any](s []T, n int) ([]T, int) {
	if len(s) <= n {
		return s, 0
	}
	return s[len(s)-n:], len(s) - n
}

// left records under name how many entries a list left out.
func left(more *map[string]int, name string, n int) {
	if n == 0 {
		return
	}
	if *more == nil {
		*more = map[string]int{}
	}
	(*more)[name] = n
}

// boundPlan holds a plan's lists to their bounds.
func boundPlan(p *Plan) {
	body, _ := whole("body", p.Body)
	p.Body, p.BodyCut = body.Value, body.Cut
	for i := range p.Columns {
		p.Columns[i].Steps, p.Columns[i].More = capped(list(p.Columns[i].Steps), columnMax)
	}
	p.Attached, p.AttachedMore = capped(list(p.Attached), refsMax)
	if g := p.Graph; g != nil && (len(g.Edges) > graphMax || len(g.Steps) > graphMax || len(g.Outside) > graphMax || len(g.StartPaths) > graphMax) {
		p.Graph = &Graph{Edges: []GraphEdge{}, Layers: [][]string{}, Start: []string{}, NoDependencyBetween: []string{},
			StartPaths: []GraphPath{}, Steps: []GraphFact{}, Gates: []GraphGate{}, LongestChain: []string{}, Cycle: []string{},
			Outside: []TaskRef{}, Cut: true}
	}
}

// boundTask holds a task's lists to their bounds.
func boundTask(t *Task) {
	// The body is bounded as an item's whole text is (wholeMax).
	body, _ := whole("body", t.Body)
	t.Body, t.BodyCut = body.Value, body.Cut
	t.DependsOn, t.DependsOnMore = capped(list(t.DependsOn), refsMax)
	t.Blocks, t.BlocksMore = capped(list(t.Blocks), refsMax)
	t.History = list(t.History)
}

// boundDay holds a day's lists, and each thread's, to their bounds.
func boundDay(d *Diary) {
	threads := func(name string, ts []DiaryThread) []DiaryThread {
		ts, n := capped(ts, dayMax)
		left(&d.More, name, n)
		for i := range ts {
			t := &ts[i]
			var n int
			t.Moved, n = capped(t.Moved, threadMax)
			left(&t.More, "moved", n)
			t.Sessions, n = capped(t.Sessions, threadMax)
			left(&t.More, "sessions", n)
			t.Kept, n = capped(t.Kept, threadMax)
			left(&t.More, "kept", n)
			t.Commits, n = capped(t.Commits, threadMax)
			left(&t.More, "commits", n)
		}
		return ts
	}
	d.Spotlight, d.Also = threads("spotlight", d.Spotlight), threads("also", d.Also)
	var n int
	d.ShortSessions, n = capped(list(d.ShortSessions), dayMax)
	left(&d.More, "short_sessions", n)
	d.TasksClosed, n = capped(list(d.TasksClosed), dayMax)
	left(&d.More, "tasks_closed", n)
	d.Kept, n = capped(d.Kept, dayMax)
	left(&d.More, "kept", n)
	d.Moments, n = capped(d.Moments, dayMax)
	left(&d.More, "moments", n)
	d.Agents, n = capped(d.Agents, dayMax)
	left(&d.More, "agents", n)
	d.Projects, n = capped(d.Projects, dayMax)
	left(&d.More, "projects", n)
	d.ByHour, _ = capped(d.ByHour, 25)
}
