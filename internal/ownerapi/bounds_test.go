package ownerapi

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/needs"
)

// TestBounds_NoAnswerGrowsWithTheCorpus: a list an answer does not page is
// served up to its bound, and the answer says how many entries it left out.
func TestBounds_NoAnswerGrowsWithTheCorpus(t *testing.T) {
	steps := func(n int) []Step {
		out := make([]Step, n)
		for i := range out {
			out[i] = Step{ID: fmt.Sprintf("01JPH0NE00000000000%07d", i)}
		}
		return out
	}
	refs := func(n int) []TaskRef { return make([]TaskRef, n) }

	plan := Plan{Body: strings.Repeat("a", wholeMax+10), Columns: []Column{{Key: "now", Steps: steps(3)}, {Key: "done", Steps: steps(columnMax + 7)}},
		Attached: make([]NoteRef, refsMax+2), Graph: &Graph{Edges: make([]GraphEdge, graphMax+1), Steps: make([]GraphFact, 5)}}
	boundPlan(&plan)
	require.Len(t, plan.Body, wholeMax)
	require.True(t, plan.BodyCut)
	require.Len(t, plan.Columns[0].Steps, 3)
	require.Zero(t, plan.Columns[0].More)
	require.Len(t, plan.Columns[1].Steps, columnMax)
	require.Equal(t, 7, plan.Columns[1].More)
	require.Equal(t, "01JPH0NE000000000000000000", plan.Columns[1].Steps[0].ID, "the column's first steps, in its order")
	require.Len(t, plan.Attached, refsMax)
	require.Equal(t, 2, plan.AttachedMore)
	require.True(t, plan.Graph.Cut)
	require.Empty(t, plan.Graph.Edges)
	require.Empty(t, plan.Graph.Steps)
	small := Plan{Graph: &Graph{Edges: make([]GraphEdge, graphMax)}}
	boundPlan(&small)
	require.False(t, small.Graph.Cut)
	require.Len(t, small.Graph.Edges, graphMax)
	require.NotNil(t, small.Attached)

	task := Task{Body: strings.Repeat("\u00e9", wholeMax), DependsOn: refs(refsMax + 1), Blocks: refs(refsMax + 300)}
	boundTask(&task)
	require.LessOrEqual(t, len(task.Body), wholeMax)
	require.True(t, task.BodyCut)
	require.Len(t, task.DependsOn, refsMax)
	require.Equal(t, 1, task.DependsOnMore)
	require.Len(t, task.Blocks, refsMax)
	require.Equal(t, 300, task.BlocksMore)
	require.NotNil(t, task.History)

	thread := diary.Thread{Key: "project:example-ops", Sessions: make([]diary.SessionDay, threadMax+4), Moved: make([]diary.Move, threadMax+1),
		Kept: make([]diary.Ref, 2), Commits: make([]diary.Ref, threadMax+9)}
	entry := diary.Entry{Day: "2026-12-24", Start: apiNow, Spotlight: []diary.Thread{thread}, Also: make([]diary.Thread, dayMax+3)}
	entry.Kept.Memories, entry.Kept.Notes = make([]diary.KeptItem, dayMax), make([]diary.KeptItem, 5)
	entry.Moments.Commits = make([]diary.Ref, dayMax+20)
	entry.Usage.Projects = make([]diary.ProjectUsage, dayMax+1)
	entry.Usage.Hours = make([]diary.HourUsage, 30)
	entry.Short = diary.Short{Count: dayMax + 6, Sessions: make([]diary.SessionDay, dayMax+6)}
	entry.Also[0].Moved = make([]diary.Move, threadMax+dayMax)
	for i := range entry.Also[0].Moved {
		entry.Also[0].Moved[i] = diary.Move{Closed: true, At: apiNow.Add(time.Duration(i) * time.Second)}
	}
	day := diaryOf(entry)
	boundDay(&day)
	require.Len(t, day.Also, dayMax)
	require.Len(t, day.Kept, dayMax)
	require.Len(t, day.Moments, dayMax)
	require.Len(t, day.Projects, dayMax)
	require.Len(t, day.ByHour, 25)
	require.Len(t, day.ShortSessions, dayMax)
	require.Equal(t, dayMax+6, day.Short.Sessions, "the line's count is of all of them")
	require.Len(t, day.TasksClosed, dayMax, "from every move of the thread, whose own list is cut")
	require.Equal(t, Stamp(apiNow), day.TasksClosed[0].At, "the first that closed")
	require.Equal(t, map[string]int{"also": 3, "kept": 5, "moments": 20, "projects": 1, "short_sessions": 6, "tasks_closed": threadMax}, day.More)
	got := day.Spotlight[0]
	require.Len(t, got.Sessions, threadMax)
	require.Len(t, got.Moved, threadMax)
	require.Len(t, got.Commits, threadMax)
	require.Len(t, got.Kept, 2)
	require.Equal(t, map[string]int{"sessions": 4, "moved": 1, "commits": 9}, got.More)
	require.Equal(t, threadMax+4, got.Use.Sessions, "the thread's count is of all its sessions")
	quiet := diaryOf(apiEntry())
	boundDay(&quiet)
	require.Nil(t, quiet.More, "a day within its bounds says nothing of more")
	require.Nil(t, quiet.Spotlight[0].More)

	kept, more := newest([]int{1, 2, 3, 4, 5}, 2)
	require.Equal(t, []int{4, 5}, kept)
	require.Equal(t, 3, more)
}

// TestBounds_OverTheWire: the wake rows of a list are the newest 200, a
// review's reports and a conversation's counterparts are bounded, and a page
// of entries is never more than was asked for, whatever the backend answers.
func TestBounds_OverTheWire(t *testing.T) {
	r := newAPIRig(t, Limits{})
	p := r.pair("phone-one")
	rows := r.rows(wakeMax + 30)
	var n Needs
	r.get(p, "needs", &n)
	require.Len(t, n.Wake.Waiting, wakeMax)
	require.Equal(t, 30, n.Wake.More)
	require.Equal(t, rows[len(rows)-1], n.Wake.Cursor)
	require.Equal(t, rows[len(rows)-1], n.Wake.Waiting[wakeMax-1].ID, "the newest are kept")
	require.Equal(t, rows[30], n.Wake.Waiting[0].ID)

	mishaps := needs.ItemID(needs.Mishaps, "review")
	access := needs.ItemID(needs.Access, apiAccess)
	r.fake.mu.Lock()
	x := r.fake.extras[mishaps]
	x.Reports, x.ReportsMore = make([]Report, reportsMax+50), 7
	r.fake.extras[mishaps] = x
	x = r.fake.extras[access]
	x.Choices = &Choices{Counterparts: make([]Counterpart, refsMax+3)}
	x.Advisory = true
	r.fake.extras[access] = x
	r.fake.mu.Unlock()
	var it Item
	r.get(p, "item?id="+escape(mishaps), &it)
	require.Len(t, it.Reports, reportsMax)
	require.Equal(t, 57, it.ReportsMore, "what is cut here, and what the backend left out")
	r.get(p, "item?id="+escape(access), &it)
	require.True(t, it.Advisory, "what the backend says of the approval is served")
	require.Len(t, it.Choices.Counterparts, refsMax)
	require.Equal(t, 3, it.Choices.CounterpartsMore)
}
