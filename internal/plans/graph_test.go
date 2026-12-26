package plans

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// gtEdges reads "b>a c>b" as edges: b waits on a, c waits on b.
func gtEdges(spec string) []GraphEdge {
	var out []GraphEdge
	for _, f := range strings.Fields(spec) {
		task, dep, _ := strings.Cut(f, ">")
		out = append(out, GraphEdge{Task: task, DependsOn: dep})
	}
	return out
}

// gtSteps reads "a b:closed g:gate" as steps in the plan's order. The marks:
// closed, started, gate, owngate, proposed, outside, hidden (one hidden
// blocker); several join with a plus sign.
func gtSteps(t *testing.T, spec string) []GraphStep {
	t.Helper()
	var out []GraphStep
	for _, f := range strings.Fields(spec) {
		id, marks, _ := strings.Cut(f, ":")
		st := GraphStep{ID: id}
		for mark := range strings.SplitSeq(marks, "+") {
			switch mark {
			case "":
			case "closed":
				st.Closed = true
			case "started":
				st.Started = true
			case "gate":
				st.Gate = true
			case "owngate":
				st.OwnGate = true
			case "proposed":
				st.Proposed = true
			case "outside":
				st.Outside = true
			case "hidden":
				st.Hidden = 1
			default:
				t.Fatalf("unknown mark %q", mark)
			}
		}
		out = append(out, st)
	}
	return out
}

// gtLayers prints the layers as "a b | c | d".
func gtLayers(g Graph) string {
	parts := make([]string, 0, len(g.Layers))
	for _, l := range g.Layers {
		parts = append(parts, strings.Join(l, " "))
	}
	return strings.Join(parts, " | ")
}

// gtUnblocks prints each unfinished task's whole-chain count as "a=2 b=1".
func gtUnblocks(g Graph) string {
	parts := make([]string, 0, len(g.Steps))
	for _, f := range g.Steps {
		parts = append(parts, fmt.Sprintf("%s=%d", f.ID, f.Unblocks))
	}
	return strings.Join(parts, " ")
}

// gtGates prints the gates as "g:[a b] s(own):[s t]".
func gtGates(g Graph) string {
	parts := make([]string, 0, len(g.Gates))
	for _, gate := range g.Gates {
		own := ""
		if gate.Own {
			own = "(own)"
		}
		parts = append(parts, gate.ID+own+":["+strings.Join(gate.Holds, " ")+"]")
	}
	return strings.Join(parts, " ")
}

// gtPaths prints StartPaths as "a<b": b waits on a through finished steps.
func gtPaths(g Graph) string {
	parts := make([]string, 0, len(g.StartPaths))
	for _, p := range g.StartPaths {
		parts = append(parts, p.First+"<"+p.Then)
	}
	return strings.Join(parts, " ")
}

// The shapes the step names: a chain, a diamond, a gate in the middle, a
// dropped step, a cycle. Each row says every fact of the result, so a rule
// that moves shows up in the row that states it.
func TestBuildGraph_Shapes(t *testing.T) {
	for _, tc := range []struct {
		name         string
		steps, edges string
		layers       string // "a | b | c"
		start        string
		apart        string // NoDependencyBetween
		paths        string // StartPaths, "first<then"
		unblocks     string // "a=2 b=1"
		gates        string // "g:[b c]"
		chain        string
		cycle        string
		unknown      string // "task>blocker"
	}{
		{
			name:  "nothing",
			steps: "", edges: "",
		},
		{
			name:  "a chain: one step can start, each layer holds one, the chain is the plan",
			steps: "a b c d", edges: "b>a c>b d>c",
			layers: "a | b | c | d", start: "a", apart: "a",
			unblocks: "a=3 b=2 c=1 d=0", chain: "a b c d",
		},
		{
			name:  "a chain half done: the finished steps leave every number",
			steps: "a:closed b:closed c d", edges: "b>a c>b d>c",
			layers: "c | d", start: "c", apart: "c",
			unblocks: "c=1 d=0", chain: "c d",
		},
		{
			name:  "a diamond: the two middle steps follow together, the last counts once",
			steps: "a b c d", edges: "b>a c>a d>b d>c",
			layers: "a | b c | d", start: "a", apart: "a",
			unblocks: "a=3 b=1 c=1 d=0", chain: "a b d",
		},
		{
			name:  "a diamond with its head done: both middle steps start, no dependency between them",
			steps: "a:closed b c d", edges: "b>a c>a d>b d>c",
			layers: "b c | d", start: "b c", apart: "b c",
			unblocks: "b=1 c=1 d=0", chain: "b d",
		},
		{
			name:  "uneven arms: a step sits one past its deepest blocker",
			steps: "a b c d", edges: "b>a d>b d>c",
			layers: "a c | b | d", start: "a c", apart: "a c",
			unblocks: "a=2 b=1 c=1 d=0", chain: "a b d",
		},
		{
			name:  "a gate in the middle holds the whole chain behind it, not only the step that names it",
			steps: "a g:gate b c", edges: "b>a b>g c>b",
			layers: "a g | b | c", start: "a", apart: "a",
			unblocks: "a=2 g=2 b=1 c=0", gates: "g:[b c]", chain: "a b c",
		},
		{
			name:  "a gate after work: it waits in its layer and still holds what follows",
			steps: "a g:gate b", edges: "g>a b>g",
			layers: "a | g | b", start: "a", apart: "a",
			unblocks: "a=2 g=1 b=0", gates: "g:[b]", chain: "a g b",
		},
		{
			name:  "a step's own open gate: it cannot start, and it is the first thing its gate holds",
			steps: "a:owngate b c", edges: "b>a",
			layers: "a c | b", start: "c", apart: "c",
			unblocks: "a=1 b=0 c=0", gates: "a(own):[a b]", chain: "a b",
		},
		{
			name:  "a finished gate holds nothing",
			steps: "g:gate+closed b", edges: "b>g",
			layers: "b", start: "b", apart: "b",
			unblocks: "b=0", chain: "b",
		},
		{
			name:  "a dropped step in the middle: what waited on it starts, and the path through it is still a path",
			steps: "a b:closed c", edges: "b>a c>b",
			layers: "a c", start: "a c", apart: "a", paths: "a<c",
			unblocks: "a=0 c=0", chain: "a",
		},
		{
			name:  "a dropped step between a gate and a step: the gate no longer holds the step",
			steps: "g:gate b:closed c", edges: "b>g c>b",
			layers: "g c", start: "c", apart: "c",
			unblocks: "g=0 c=0", gates: "g:[]", chain: "g",
		},
		{
			name:  "in progress and proposed: in their layer, not in Start, and they still block",
			steps: "a:started b:proposed c d", edges: "c>a d>b",
			layers: "a b | c d", start: "", apart: "",
			unblocks: "a=1 b=1 c=0 d=0", chain: "a c",
		},
		{
			name:  "a blocker in a locked project: the step cannot start, and nothing else is said of it",
			steps: "a:hidden b c", edges: "b>a",
			layers: "a c | b", start: "c", apart: "c",
			unblocks: "a=1 b=0 c=0", chain: "a b",
		},
		{
			name:  "a blocker outside the plan, handed over: it leads the layers and the chain, never Start",
			steps: "x:outside a b", edges: "a>x b>a",
			layers: "x | a | b", start: "", apart: "",
			unblocks: "x=2 a=1 b=0", chain: "x a b",
		},
		{
			name:  "a finished blocker outside the plan blocks nothing",
			steps: "x:outside+closed a", edges: "a>x",
			layers: "a", start: "a", apart: "a",
			unblocks: "a=0", chain: "a",
		},
		{
			name:  "a dependent outside the plan counts in what a step unblocks and has no layer",
			steps: "a b y:outside z:outside", edges: "b>a y>b z>y",
			layers: "a | b", start: "a", apart: "a",
			unblocks: "a=3 b=2 y=1 z=0", chain: "a b",
		},
		{
			name:  "a gate outside the plan is listed while it holds a step of the plan",
			steps: "g:outside+gate a h:outside+gate y:outside", edges: "a>g h>a y>h",
			layers: "g | a", start: "", apart: "",
			unblocks: "g=3 a=2 h=1 y=0", gates: "g:[a h y]", chain: "g a",
		},
		{
			name:  "a blocker that was not handed over counts as finished, and the edge is named",
			steps: "a b", edges: "a>nowhere b>a",
			layers: "a | b", start: "a", apart: "a",
			unblocks: "a=1 b=0", chain: "a b", unknown: "a>nowhere",
		},
		{
			name:  "a cycle among unfinished steps: no layer for them or what waits on them; the rest is read",
			steps: "a b c d e", edges: "a>c b>a c>b d>c",
			layers: "e", start: "e", apart: "e",
			unblocks: "a=3 b=3 c=3 d=0 e=0", chain: "e", cycle: "a b c d",
		},
		{
			name:  "a step that waits on itself",
			steps: "a b", edges: "a>a b>a",
			layers: "", start: "", apart: "",
			unblocks: "a=1 b=0", cycle: "a b",
		},
		{
			name:  "a cycle through a finished step: the unfinished ones still layer, and it is said",
			steps: "a b:closed c", edges: "a>b b>a c>a",
			layers: "a | c", start: "a", apart: "a",
			unblocks: "a=1 c=0", chain: "a c", cycle: "a b c",
		},
		{
			name:  "a second step with an id already seen, a repeated edge and an edge with a blank end are skipped",
			steps: "a b a:closed", edges: "b>a b>a >a b> nowhere>a",
			layers: "a | b", start: "a", apart: "a",
			unblocks: "a=1 b=0", chain: "a b",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := BuildGraph(gtSteps(t, tc.steps), gtEdges(tc.edges))
			require.Equal(t, tc.layers, gtLayers(g), "layers")
			require.Equal(t, tc.start, strings.Join(g.Start, " "), "start")
			require.Equal(t, tc.apart, strings.Join(g.NoDependencyBetween, " "), "no dependency between")
			require.Equal(t, tc.paths, gtPaths(g), "start paths")
			require.Equal(t, tc.unblocks, gtUnblocks(g), "unblocks")
			require.Equal(t, tc.gates, gtGates(g), "gates")
			require.Equal(t, tc.chain, strings.Join(g.LongestChain, " "), "longest chain")
			require.Equal(t, tc.cycle, strings.Join(g.Cycle, " "), "cycle")
			var unknown []string
			for _, e := range g.Unknown {
				unknown = append(unknown, e.Task+">"+e.DependsOn)
			}
			require.Equal(t, tc.unknown, strings.Join(unknown, " "), "unknown")
			// What every result owes: Start is the ready steps of the plan, a
			// layered task names its layer, and the chain is as long as the
			// layers are deep.
			for _, id := range g.Start {
				f, ok := g.Fact(id)
				require.True(t, ok)
				require.True(t, f.Ready && !f.Outside, "%s is in Start", id)
			}
			for depth, layer := range g.Layers {
				require.NotEmpty(t, layer, "no empty layer")
				for _, id := range layer {
					f, ok := g.Fact(id)
					require.True(t, ok)
					require.Equal(t, depth, f.Layer, "%s names its layer", id)
				}
			}
			for _, f := range g.Steps {
				require.Len(t, g.Behind(f.ID), f.Unblocks, "%s: Behind lists what Unblocks counts", f.ID)
			}
		})
	}
}

// The pass reads the steps in the order they are handed in and the edges in
// any: the same plan with its edges shuffled gives the same result, byte for
// byte, so two renders of one plan never differ.
func TestBuildGraph_EdgeOrderDoesNotMatter(t *testing.T) {
	steps := gtSteps(t, "a b c:closed d g:gate e f x:outside")
	edges := gtEdges("b>a c>a d>c d>b e>g e>d f>e x>f g>a")
	want, err := json.Marshal(BuildGraph(steps, edges))
	require.NoError(t, err)
	for shift := 1; shift < len(edges); shift++ {
		rotated := append(append([]GraphEdge{}, edges[shift:]...), edges[:shift]...)
		got, err := json.Marshal(BuildGraph(steps, rotated))
		require.NoError(t, err)
		require.JSONEq(t, string(want), string(got), "rotated by %d", shift)
	}
}

// A step can be held by two gates, and a gate later in the plan's order than
// a task it holds is still named on that task.
func TestBuildGraph_HeldByNamesEveryGate(t *testing.T) {
	g := BuildGraph(gtSteps(t, "a s:owngate b g:gate"), gtEdges("s>a s>g b>s"))
	require.Equal(t, "s(own):[s b] g:[s b]", gtGates(g))
	for id, want := range map[string][]string{"a": nil, "s": {"s", "g"}, "b": {"s", "g"}, "g": nil} {
		f, ok := g.Fact(id)
		require.True(t, ok, id)
		require.Equal(t, want, f.HeldBy, id)
	}
}

// Two steps that can both start, with a dependency path through finished
// steps between some of them: NoDependencyBetween takes the plan's order and
// leaves out a step linked to one already taken, and StartPaths names every
// linked pair.
func TestBuildGraph_StartPathsThroughFinishedSteps(t *testing.T) {
	// a <- x(done) <- b <- y(done) <- c would chain all three; here c hangs
	// off x too, and d stands alone.
	g := BuildGraph(gtSteps(t, "a x:closed b c d"), gtEdges("x>a b>x c>x"))
	require.Equal(t, []string{"a", "b", "c", "d"}, g.Start)
	require.Equal(t, "a<b a<c", gtPaths(g))
	require.Equal(t, []string{"a", "d"}, g.NoDependencyBetween, "b and c each lead back to a")

	g = BuildGraph(gtSteps(t, "x:closed b c d"), gtEdges("b>x c>x"))
	require.Equal(t, []string{"b", "c", "d"}, g.NoDependencyBetween, "siblings behind one finished step: no path between them")
	require.Empty(t, g.StartPaths)
}

// Behind and Fact answer nothing for a finished task, an unknown id, and the
// zero Graph.
func TestGraph_BehindAndFact(t *testing.T) {
	g := BuildGraph(gtSteps(t, "a:closed b c d"), gtEdges("b>a c>b d>b"))
	require.Equal(t, []string{"c", "d"}, g.Behind("b"))
	require.Nil(t, g.Behind("a"), "a finished task")
	require.Nil(t, g.Behind("d"), "nothing waits on it")
	require.Nil(t, g.Behind("nowhere"))
	_, ok := g.Fact("a")
	require.False(t, ok)
	_, ok = g.Fact("nowhere")
	require.False(t, ok)
	var zero Graph
	require.Nil(t, zero.Behind("a"))
	_, ok = zero.Fact("a")
	require.False(t, ok)
}

// The result's JSON has every list, empty or not, and omits only what says
// something is off (cycle, unknown) or is usually empty (startPaths).
func TestGraph_JSONShape(t *testing.T) {
	raw, err := json.Marshal(BuildGraph(nil, nil))
	require.NoError(t, err)
	require.JSONEq(t, `{"edges":[],"layers":[],"start":[],"noDependencyBetween":[],"steps":[],"gates":[],"longestChain":[]}`, string(raw))

	raw, err = json.Marshal(BuildGraph(gtSteps(t, "a g:gate b"), gtEdges("b>a b>g")))
	require.NoError(t, err)
	require.JSONEq(t, `{
		"edges": [{"task":"b","dependsOn":"a"},{"task":"b","dependsOn":"g"}],
		"layers": [["a","g"],["b"]],
		"start": ["a"],
		"noDependencyBetween": ["a"],
		"steps": [
			{"id":"a","layer":0,"column":"now","ready":true,"unblocks":1},
			{"id":"g","layer":0,"column":"now","ready":false,"unblocks":1},
			{"id":"b","layer":1,"column":"next","ready":false,"unblocks":0,"heldBy":["g"]}],
		"gates": [{"id":"g","holds":["b"]}],
		"longestChain": ["a","b"]
	}`, string(raw))
}

// gtTask is a task as the store reads it.
func gtTask(id, project, plan string, at time.Time, mut func(*core.Task)) core.Task {
	k := core.Task{ID: id, ProjectSlug: project, PlanSlug: plan, Title: id, Status: core.TaskOpen,
		Kind: core.TaskKindStep, CreatedAt: at, UpdatedAt: at}
	if mut != nil {
		mut(&k)
	}
	return k
}

// GraphInput reads the store's rows: the plan's order is oldest created
// first, then by id, whatever order the rows come in; a status, a kind, a
// gate and an approval each land on their mark; and a plan is keyed by its
// project and slug, so the same slug in another project is outside it.
func TestGraphInput_ReadsTasksAsTheStoreReadsThem(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	cleared := t0.Add(time.Hour)
	tasks := []core.Task{
		gtTask("late", "example-ops", "move", t0.Add(3*time.Minute), func(k *core.Task) { k.DependsOn = []string{"gate", "early"} }),
		gtTask("gate", "example-ops", "move", t0.Add(time.Minute), func(k *core.Task) {
			k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "pick the window"}
		}),
		gtTask("early", "example-ops", "move", t0, func(k *core.Task) { k.Status = core.TaskInProgress }),
		gtTask("asked", "example-ops", "move", t0.Add(2*time.Minute), func(k *core.Task) {
			k.Gate = core.TaskGate{Who: "owner", What: "say which pool"}
		}),
		gtTask("answered", "example-ops", "move", t0.Add(2*time.Minute), func(k *core.Task) {
			k.Gate = core.TaskGate{Who: "owner", What: "say which disk", ClearedAt: &cleared}
		}),
		gtTask("dropped", "example-ops", "move", t0.Add(4*time.Minute), func(k *core.Task) { k.Status = core.TaskDropped }),
		gtTask("done", "example-ops", "move", t0.Add(4*time.Minute), func(k *core.Task) { k.Status = core.TaskDone }),
		gtTask("held", "example-ops", "move", t0.Add(5*time.Minute), func(k *core.Task) {
			k.Approval.State = core.TaskApprovalProposed
		}),
		gtTask("twin", "example-web", "move", t0.Add(6*time.Minute), func(k *core.Task) { k.DependsOn = []string{"late"} }),
		gtTask("loose", "example-ops", "", t0.Add(7*time.Minute), nil),
	}
	inPlan := func(k core.Task) bool { return k.ProjectSlug == "example-ops" && k.PlanSlug == "move" }
	steps, edges := GraphInput(tasks, inPlan, map[string]int{"late": 2})
	require.Equal(t, []GraphStep{
		{ID: "early", Started: true},
		{ID: "gate", Gate: true},
		{ID: "answered"},
		{ID: "asked", OwnGate: true},
		{ID: "late", Hidden: 2},
		{ID: "done", Closed: true},
		{ID: "dropped", Closed: true},
		{ID: "held", Proposed: true},
		{ID: "twin", Outside: true},
		{ID: "loose", Outside: true},
	}, steps)
	require.Equal(t, gtEdges("late>gate late>early twin>late"), edges)

	g := GraphForPlan("example-ops", "move", tasks, map[string]int{"late": 2})
	require.Equal(t, "early gate answered asked held | late", gtLayers(g))
	require.Equal(t, []string{"answered"}, g.Start)
	require.Equal(t, "gate:[late twin] asked(own):[asked]", gtGates(g))
	late, ok := g.Fact("late")
	require.True(t, ok)
	require.Equal(t, 1, late.Unblocks, "the other project's step of the same slug waits on it, from outside the plan")

	// The same rows read for a set of tasks: the ones named are the graph's.
	g = GraphForTasks([]string{"gate", "loose"}, tasks, nil)
	require.Equal(t, []string{"loose"}, g.Start)
	require.Equal(t, "gate:[late twin]", gtGates(g))
	require.Equal(t, "gate loose", gtLayers(g), "what waits on the tasks named has no layer")
}

// The pass on a plan of a few hundred steps: a chain (the deepest shape) and
// a wide plan behind one gate. The times are logged, never asserted: under
// the race suites anything can take seconds (BenchmarkBuildGraph measures).
func TestBuildGraph_AFewHundredSteps(t *testing.T) {
	const n = 400
	chain := make([]GraphStep, 0, n)
	var chainEdges []GraphEdge
	for i := range n {
		chain = append(chain, GraphStep{ID: fmt.Sprintf("s%03d", i)})
		if i > 0 {
			chainEdges = append(chainEdges, GraphEdge{Task: chain[i].ID, DependsOn: chain[i-1].ID})
		}
	}
	began := time.Now()
	g := BuildGraph(chain, chainEdges)
	took := time.Since(began)
	require.Len(t, g.Layers, n)
	require.Len(t, g.LongestChain, n)
	require.Equal(t, []string{"s000"}, g.Start)
	first, _ := g.Fact("s000")
	require.Equal(t, n-1, first.Unblocks)
	t.Logf("%d-step chain: %s", n, took)

	// Wide: 20 lanes of 20, each lane's head behind one gate.
	wide := []GraphStep{{ID: "gate", Gate: true}}
	var wideEdges []GraphEdge
	for lane := range 20 {
		for i := range 20 {
			id := fmt.Sprintf("l%02d-%02d", lane, i)
			wide = append(wide, GraphStep{ID: id})
			if i == 0 {
				wideEdges = append(wideEdges, GraphEdge{Task: id, DependsOn: "gate"})
			} else {
				wideEdges = append(wideEdges, GraphEdge{Task: id, DependsOn: fmt.Sprintf("l%02d-%02d", lane, i-1)})
			}
		}
	}
	began = time.Now()
	g = BuildGraph(wide, wideEdges)
	took = time.Since(began)
	require.Len(t, g.Gates, 1)
	require.Len(t, g.Gates[0].Holds, 400)
	require.Len(t, g.Layers, 21)
	require.Empty(t, g.Start, "everything waits on the gate")
	t.Logf("401-task wide plan: %s", took)
}

// BenchmarkBuildGraph times the pass on a 400-step chain, the shape that
// costs it most: every step's whole chain is walked.
func BenchmarkBuildGraph(b *testing.B) {
	const n = 400
	steps := make([]GraphStep, 0, n)
	var edges []GraphEdge
	for i := range n {
		steps = append(steps, GraphStep{ID: fmt.Sprintf("s%03d", i)})
		if i > 0 {
			edges = append(edges, GraphEdge{Task: steps[i].ID, DependsOn: steps[i-1].ID})
		}
	}
	b.ResetTimer()
	for b.Loop() {
		BuildGraph(steps, edges)
	}
}
