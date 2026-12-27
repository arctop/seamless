package console

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
)

// pwWaits is a plan's page's Waits on you line, and whether every link in it
// that names a place on the page has one; "" when the head draws none.
func pwWaits(t *testing.T, page string) string {
	t.Helper()
	head := ppBlock(t, page, "data-plan-head>", "</dl>")
	if !strings.Contains(head, `data-plan-line="waits"`) {
		return ""
	}
	line := ppBlock(t, head, `data-plan-line="waits"`, "</dd>")
	require.NotContains(t, line, "<form", "the head draws no form")
	for _, m := range strings.Split(line, `href="#`)[1:] {
		id := m[:strings.Index(m, `"`)]
		require.Contains(t, page, ` id="`+id+`"`, "a link leads to a place on the page")
		require.Contains(t, m[:strings.Index(m, ">")], "data-jump")
	}
	return line
}

// Waits on you is everything a plan waits on the owner for, each with a link
// to where it is acted on, and the board puts a plan under Needs you exactly
// when it is drawn: a captured plan to approve, a draft too, a
// step proposed for approval, a claim nobody live carries, a claimless start,
// a gate that names the owner, also one outside the plan or under a live
// claim. A gate on somebody else is none of the owner's, whatever its plan.
func TestPlanWaits_TheHeadAndTheBoardSayTheSame(t *testing.T) {
	now := time.Now().UTC()
	gone, live := now.Add(-time.Hour), now.Add(time.Hour)
	const project, slug = "example-ops", "storage"
	step := func(t *testing.T, c *ndConsole, title string, mut func(*core.Task)) string {
		return pvbStep(t, c.db, project, slug, title, now.Add(-2*time.Hour), mut)
	}
	gate := func(who string) core.TaskGate {
		return core.TaskGate{Who: who, What: "the window", Decision: "Saturday or Sunday?"}
	}
	for _, tc := range []struct {
		name  string
		seed  func(t *testing.T, c *ndConsole) string // returns the id the line links to
		line  string
		state string
	}{
		{"a presented plan", func(t *testing.T, c *ndConsole) string {
			ndCapture(t, c.mgr, project, slug, plans.StatusPresented)
			return "plan-approve"
		}, "The plan waits for your approval</a></p>", planStateNeeds},
		{"a draft", func(t *testing.T, c *ndConsole) string {
			ndCapture(t, c.mgr, project, slug, plans.StatusDraft)
			return "plan-approve"
		}, "The plan is a draft you can approve</a></p>", planStateNeeds},
		{"an approved plan", func(t *testing.T, c *ndConsole) string {
			ndCapture(t, c.mgr, project, slug, plans.StatusApproved)
			return ""
		}, "", planStateReady},
		{"a proposed step", func(t *testing.T, c *ndConsole) string {
			step(t, c, "proposed", func(k *core.Task) { k.Approval = core.TaskApproval{State: core.TaskApprovalProposed} })
			return "proposals"
		}, "1 step waits for your approval</a></p>", planStateNeeds},
		{"two proposed steps", func(t *testing.T, c *ndConsole) string {
			for _, title := range []string{"one", "two"} {
				step(t, c, title, func(k *core.Task) { k.Approval = core.TaskApproval{State: core.TaskApprovalProposed} })
			}
			return "proposals"
		}, "2 steps wait for your approval</a></p>", planStateNeeds},
		{"a lapsed claim", func(t *testing.T, c *ndConsole) string {
			return step(t, c, "half done", func(k *core.Task) {
				k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, "01GONE", &gone
			})
		}, `half done</a> <span class="muted">claim lapsed</span></p>`, planStateNeeds},
		{"a lapsed claim behind hardware", func(t *testing.T, c *ndConsole) string {
			return step(t, c, "half done", func(k *core.Task) {
				k.Status, k.ClaimedBy, k.LeaseExpiresAt, k.Gate = core.TaskInProgress, "01GONE", &gone, gate("hardware")
			})
		}, `half done</a> <span class="muted">claim lapsed</span></p>`, planStateNeeds},
		{"a claimless start", func(t *testing.T, c *ndConsole) string {
			return step(t, c, "just started", func(k *core.Task) { k.Status = core.TaskInProgress })
		}, `just started</a> <span class="muted">unclaimed</span></p>`, planStateNeeds},
		{"a held step's gate on the owner", func(t *testing.T, c *ndConsole) string {
			return step(t, c, "asks", func(k *core.Task) {
				k.Status, k.ClaimedBy, k.LeaseExpiresAt, k.Gate = core.TaskInProgress, "01LIVE", &live, gate("owner")
			})
		}, `<q>Saturday or Sunday?</q></a> <span class="muted">asks &middot; holds 1 step</span></p>`, planStateNeeds},
		{"a gate on the owner outside the plan", func(t *testing.T, c *ndConsole) string {
			g := ndTask(t, c.db, core.Task{ProjectSlug: project, Title: "outside", Kind: core.TaskKindGate, Gate: gate("owner")})
			step(t, c, "behind it", func(k *core.Task) { k.DependsOn = []string{g} })
			return "/console/tasks/" + g
		}, `<q>Saturday or Sunday?</q></a> <span class="muted">outside &middot; holds 1 step</span></p>`, planStateNeeds},
		{"a gate on hardware", func(t *testing.T, c *ndConsole) string {
			g := step(t, c, "board arrives", func(k *core.Task) { k.Kind, k.Gate = core.TaskKindGate, gate("hardware") })
			step(t, c, "behind it", func(k *core.Task) { k.DependsOn = []string{g} })
			return ""
		}, "", planStateReady},
		{"a gate on hardware, a step in hand", func(t *testing.T, c *ndConsole) string {
			step(t, c, "board arrives", func(k *core.Task) { k.Kind, k.Gate = core.TaskKindGate, gate("hardware") })
			step(t, c, "in hand", func(k *core.Task) { k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, "01LIVE", &live })
			return ""
		}, "", planStateInProgress},
		{"a gate on hardware, nothing moved for nine days", func(t *testing.T, c *ndConsole) string {
			pvbStep(t, c.db, project, slug, "board arrives", now.Add(-9*24*time.Hour), func(k *core.Task) { k.Kind, k.Gate = core.TaskKindGate, gate("hardware") })
			return ""
		}, "", planStateStalled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			feats := ndAllOn
			feats.FamilyFences = true
			c := ndNew(t, "advanced", feats)
			pvProject(t, c.db, project, "Ops")
			free := step(t, c, "free to start", nil)
			if tc.name == "a gate on hardware, nothing moved for nine days" {
				_, err := c.db.ExecContext(t.Context(), `UPDATE tasks SET created_at = ?, updated_at = ? WHERE id = ?`,
					core.FormatTime(now.Add(-9*24*time.Hour)), core.FormatTime(now.Add(-9*24*time.Hour)), free)
				require.NoError(t, err)
			}
			target := tc.seed(t, c)

			page := getHTMLBody(t, c.mux, "/console/plans/"+slug+"?project="+project)
			line := pwWaits(t, page)
			if target == "" {
				require.Empty(t, line)
			} else {
				require.NotEmpty(t, line)
				if !strings.HasPrefix(target, "/") {
					target = "#" + target
				}
				require.Equal(t, 1, strings.Count(line, "<p>"), line)
				require.Contains(t, line, `<a href="`+target+`"`)
				require.Contains(t, line, tc.line)
			}
			require.Contains(t, page, `data-plan-state="`+tc.state+`"`)
			require.Equal(t, tc.state, pvbGroupOf(t, getHTMLBody(t, c.mux, "/console/plans"), project, slug))
		})
	}
}

// A plan whose open work waits on somebody else alone says on whom, and its
// title row does not call it ready: nothing of it can start.
func TestPlanWaits_APlanThatWaitsOnSomebodyElseReadsWaiting(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	now := time.Now().UTC()
	g := pvbStep(t, c.db, "example-ops", "storage", "board arrives", now, func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "hardware", What: "arrives"}
	})
	pvbStep(t, c.db, "example-ops", "storage", "behind it", now, func(k *core.Task) { k.DependsOn = []string{g} })
	const path = "/console/plans/storage?project=example-ops"
	page := getHTMLBody(t, c.mux, path)
	require.Contains(t, page, `data-plan-state="ready">waiting</span>`)
	require.Contains(t, page, "<b>Nothing can start.</b> 1 step waits on hardware.")
	require.Zero(t, ndRead(t, c.mux).Count, "and Home counts nothing for it")
	pvbStep(t, c.db, "example-ops", "storage", "free", now, nil)
	require.Contains(t, getHTMLBody(t, c.mux, path), `data-plan-state="ready">ready</span>`)
}

// What a gate holds is counted one way on a plan's page: the plan's answer,
// the head's line and the gate's row all count its steps and the tasks
// outside it apart, and no gate, since a gate is never what a gate holds.
func TestPlanHolds_TheAnswerTheHeadAndTheRowAgree(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "Ops")
	now := time.Now().UTC()
	ask := func(who string) core.TaskGate { return core.TaskGate{Who: who, What: "approve", Decision: "A or B?"} }
	gate := pvbStep(t, db, "example-ops", "roll", "approve", now, func(k *core.Task) { k.Kind, k.Gate = core.TaskKindGate, ask("owner") })
	on := func(id string) func(*core.Task) { return func(k *core.Task) { k.DependsOn = []string{id} } }
	second := pvbStep(t, db, "example-ops", "roll", "second gate", now, func(k *core.Task) {
		k.Kind, k.Gate, k.DependsOn = core.TaskKindGate, ask("hardware"), []string{gate}
	})
	const path = "/console/plans/roll?project=example-ops"
	page := getHTMLBody(t, mux, path)
	require.NotContains(t, page, "holds ", "only a gate is behind it: it holds nothing")

	pvbStep(t, db, "example-ops", "roll", "do it", now, on(gate))
	pvbStep(t, db, "example-ops", "roll", "after both", now, on(second))
	for _, tc := range []struct{ answer, holds, list string }{
		{"Your answer holds 2 steps.", "holds 2 steps</span>", "holds 2 tasks"},
		{"Your answer holds 2 steps here and 1 outside the plan.", "holds 2 steps here and 1 outside the plan</span>", "holds 3 tasks"},
	} {
		page = getHTMLBody(t, mux, path)
		require.Contains(t, getJSON2(t, mux, path+"&format=json"), tc.answer, "the whole answer, for a reader with no list beside it")
		require.NotContains(t, ppBlock(t, page, "data-plan-answer=\"beside\">", "</p>"), "Your answer", "the panel beside it says what waits")
		require.Contains(t, pwWaits(t, page), `<q>A or B?</q></a> <span class="muted">approve &middot; `+tc.holds)
		for _, where := range []string{path, "/console/projects/example-ops?tab=tasks"} {
			require.Contains(t, opRow(t, getHTMLBody(t, mux, where), gate), tc.holds, where)
		}
		require.Contains(t, tlRow(t, getHTMLBody(t, mux, "/console/tasks?steps=1"), gate), tc.list, "the Tasks list counts tasks, and no gate either")
		pvbStep(t, db, "example-ops", "other", "elsewhere", now, on(gate))
	}
	require.NotContains(t, opRow(t, page, gate), "second gate", "nor does the row's tooltip name it")
}

// Since you caught up is drawn when something of the plan moved since: with no
// stamp, one too old to count from, or nothing moved, the head has no panel
// that says so.
func TestPlanPage_SinceIsDrawnOnlyWhenSomethingMoved(t *testing.T) {
	db, mux := newConsole(t)
	step := pvbStep(t, db, "example-ops", "storage", "measure", time.Now().UTC().Add(-time.Hour), nil)
	pvbStep(t, db, "example-ops", "storage", "migrate", time.Now().UTC().Add(-time.Hour), nil)
	head := func() string {
		return ppBlock(t, getHTMLBody(t, mux, "/console/plans/storage?project=example-ops"), "data-plan-head>", "</dl>")
	}
	const since = `data-plan-line="since"`
	require.NotContains(t, head(), since)
	snSetStamp(t, db, time.Now().UTC().Add(-100*24*time.Hour))
	require.NotContains(t, head(), since)
	snSetStamp(t, db, time.Now().UTC().Add(-time.Minute))
	require.NotContains(t, head(), since)
	snMove(t, db, step, "example-ops", time.Now().UTC(), map[string]any{"to": "done"}, core.TaskDone)
	require.Contains(t, head(), since)
}
