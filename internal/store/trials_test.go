package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

func TestQueryTrials_LimitServiceBoundary(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	for _, limit := range []int{-1, MaxTrialQueryLimit + 1} {
		_, err := QueryTrials(ctx, db, TrialFilter{Limit: limit})
		require.ErrorIs(t, err, ErrInvalidTrialQueryLimit)
	}
	for _, limit := range []int{0, 1, MaxTrialQueryLimit} {
		_, err := QueryTrials(ctx, db, TrialFilter{Limit: limit})
		require.NoError(t, err)
	}
}

func addTrial(t *testing.T, db *sql.DB, lab, title string, outcome core.TrialOutcome, metrics map[string]any, seq int) string {
	t.Helper()
	return addTrialIn(t, db, lab, title, outcome, metrics, "demo", "", seq)
}

func addTrialIn(t *testing.T, db *sql.DB, lab, title string, outcome core.TrialOutcome, metrics map[string]any, project, session string, seq int) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	ts := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC).Add(time.Duration(seq) * time.Minute)
	require.NoError(t, CreateTrial(context.Background(), db, core.Trial{
		ID: id, Lab: lab, Title: title, Outcome: outcome, Metrics: metrics,
		ProjectSlug: project, SessionID: session, CreatedAt: ts,
	}))
	return id
}

func TestQueryTrialsFilters(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	addTrial(t, db, "demo-dfu", "baseline", core.OutcomeFail, map[string]any{"fw": "2.0.3", "hz": 497}, 1)
	addTrial(t, db, "demo-dfu", "retry", core.OutcomePass, map[string]any{"fw": "2.0.4", "hz": 500}, 2)
	addTrial(t, db, "other-lab", "unrelated", core.OutcomePass, map[string]any{"hz": 497}, 3)

	// Lab filter, newest first.
	byLab, err := QueryTrials(ctx, db, TrialFilter{Lab: "demo-dfu"})
	require.NoError(t, err)
	require.Len(t, byLab, 2)
	require.Equal(t, "retry", byLab[0].Title)

	// Outcome filter.
	fails, err := QueryTrials(ctx, db, TrialFilter{Lab: "demo-dfu", Outcome: string(core.OutcomeFail)})
	require.NoError(t, err)
	require.Len(t, fails, 1)
	require.Equal(t, "baseline", fails[0].Title)

	// Metrics equality filter: 497 (int literal) matches the stored 497.
	byHz, err := QueryTrials(ctx, db, TrialFilter{Lab: "demo-dfu", MetricsEquals: map[string]any{"hz": 497}})
	require.NoError(t, err)
	require.Len(t, byHz, 1)
	require.Equal(t, "baseline", byHz[0].Title)
	require.EqualValues(t, 497, byHz[0].Metrics["hz"])

	// Multi-key metrics filter that nothing satisfies.
	none, err := QueryTrials(ctx, db, TrialFilter{MetricsEquals: map[string]any{"hz": 497, "fw": "9.9.9"}})
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestQueryTrials_SessionFilter(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	sessA, err := core.NewID()
	require.NoError(t, err)
	addTrialIn(t, db, "lab-a", "by session a", core.OutcomePass, nil, "demo", sessA, 1)
	addTrialIn(t, db, "lab-a", "no session", core.OutcomeFail, nil, "demo", "", 2)

	bySess, err := QueryTrials(ctx, db, TrialFilter{SessionID: sessA})
	require.NoError(t, err)
	require.Len(t, bySess, 1)
	require.Equal(t, "by session a", bySess[0].Title)
}

func TestTrialByID(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	id := addTrial(t, db, "demo-dfu", "baseline", core.OutcomeFail, map[string]any{"hz": 497}, 1)

	tr, found, err := TrialByID(ctx, db, id)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "baseline", tr.Title)
	require.Equal(t, "demo-dfu", tr.Lab)
	require.EqualValues(t, 497, tr.Metrics["hz"])

	_, found, err = TrialByID(ctx, db, "nope")
	require.NoError(t, err)
	require.False(t, found)
}

// ListLabs aggregates each lab's outcome tallies (free-form and empty outcomes
// land in Other), distinct sessions and projects, and the first/last stamps,
// most recently active lab first.
func TestListLabsAggregates(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	sessA, err := core.NewID()
	require.NoError(t, err)
	addTrialIn(t, db, "old-lab", "ancient", core.OutcomePass, nil, "demo", "", 1)
	addTrialIn(t, db, "hot-lab", "t1", core.OutcomePass, nil, "", sessA, 2)
	addTrialIn(t, db, "hot-lab", "t2", core.OutcomeFail, nil, "demo", sessA, 3)
	addTrialIn(t, db, "hot-lab", "t3", core.TrialOutcome("exploded"), nil, "demo", "", 4)
	addTrialIn(t, db, "hot-lab", "t4", "", nil, "demo", "", 5)

	labs, err := ListLabs(ctx, db)
	require.NoError(t, err)
	require.Len(t, labs, 2)

	hot := labs[0]
	require.Equal(t, "hot-lab", hot.Lab, "most recently active lab first")
	require.Equal(t, 4, hot.Trials)
	require.Equal(t, 1, hot.Pass)
	require.Equal(t, 1, hot.Fail)
	require.Zero(t, hot.Partial)
	require.Zero(t, hot.Inconclusive)
	require.Equal(t, 2, hot.Other, "free-form and empty outcomes both count as other")
	require.Equal(t, 1, hot.Sessions, "distinct sessions, empty excluded")
	require.Equal(t, []string{"", "demo"}, hot.Projects, "distinct projects sorted, global kept")
	require.True(t, hot.LastAt.After(hot.FirstAt))

	require.Equal(t, "old-lab", labs[1].Lab)
	require.Equal(t, []string{"demo"}, labs[1].Projects)
}

func TestSearchTrials(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	id := addTrial(t, db, "demo-dfu", "baseline sweep", core.OutcomeFail, nil, 1)
	addTrial(t, db, "demo-dfu", "retry sweep", core.OutcomePass, nil, 2)
	addTrial(t, db, "other-lab", "unrelated", core.OutcomePass, nil, 3)

	// Title match, newest first.
	byTitle, err := SearchTrials(ctx, db, "sweep", 10)
	require.NoError(t, err)
	require.Len(t, byTitle, 2)
	require.Equal(t, "retry sweep", byTitle[0].Title)

	// Lab match.
	byLab, err := SearchTrials(ctx, db, "other-lab", 10)
	require.NoError(t, err)
	require.Len(t, byLab, 1)
	require.Equal(t, "unrelated", byLab[0].Title)

	// Exact id match.
	byID, err := SearchTrials(ctx, db, id, 10)
	require.NoError(t, err)
	require.Len(t, byID, 1)
	require.Equal(t, "baseline sweep", byID[0].Title)

	// LIKE metacharacters match literally, not as wildcards.
	none, err := SearchTrials(ctx, db, "%", 10)
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestGetNavCounts_CountsLabsAndTrials(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	addTrial(t, db, "lab-a", "t1", core.OutcomePass, nil, 1)
	addTrial(t, db, "lab-a", "t2", core.OutcomeFail, nil, 2)
	addTrial(t, db, "lab-b", "t3", core.OutcomePass, nil, 3)

	n, err := GetNavCounts(ctx, db)
	require.NoError(t, err)
	require.Equal(t, 2, n.Labs)
	require.Equal(t, 3, n.Trials)
}

func TestCountTrials_MatchesTheFilterWithoutALimit(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for i := range 5 {
		outcome := core.OutcomePass
		if i%2 == 0 {
			outcome = core.OutcomeFail
		}
		id, err := core.NewID()
		require.NoError(t, err)
		require.NoError(t, CreateTrial(ctx, db, core.Trial{ID: id, Lab: "count-lab", Title: "t", Outcome: outcome, CreatedAt: time.Now().UTC()}))
	}
	n, err := CountTrials(ctx, db, TrialFilter{Lab: "count-lab"})
	require.NoError(t, err)
	require.Equal(t, 5, n)
	n, err = CountTrials(ctx, db, TrialFilter{Lab: "count-lab", Outcome: string(core.OutcomeFail)})
	require.NoError(t, err)
	require.Equal(t, 3, n)
	_, err = CountTrials(ctx, db, TrialFilter{MetricsEquals: map[string]any{"hz": 1}})
	require.Error(t, err, "a metrics filter is QueryTrials' alone")
}

// The metrics filter reaches every trial and the count is of every match,
// whatever the limit: it used to look at eight times the limit's newest trials
// and answer an empty list for a match behind them.
func TestQueryTrialsCounted_MetricsFilterReachesEveryTrial(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	const n = DefaultTrialQueryLimit*8 + 10
	for i := range n {
		hz := 500
		if i < 3 { // the oldest three
			hz = 497
		}
		addTrial(t, db, "sweep", fmt.Sprintf("t%03d", i), core.OutcomePass, map[string]any{"hz": hz}, i)
	}
	addTrial(t, db, "sweep", "no metrics", core.OutcomeFail, nil, n)

	want := map[string]any{"hz": 497}
	got, total, err := QueryTrialsCounted(ctx, db, TrialFilter{Lab: "sweep", MetricsEquals: want})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, []string{"t002", "t001", "t000"}, trialTitles(got), "newest first")

	got, total, err = QueryTrialsCounted(ctx, db, TrialFilter{Lab: "sweep", MetricsEquals: want, Limit: 1})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Equal(t, []string{"t002"}, trialTitles(got))
	require.EqualValues(t, 497, got[0].Metrics["hz"], "a match is read whole")

	got, total, err = QueryTrialsCounted(ctx, db, TrialFilter{Lab: "sweep"})
	require.NoError(t, err)
	require.Len(t, got, DefaultTrialQueryLimit)
	require.Equal(t, n+1, total, "a cut list counts what it leaves out")
}

func trialTitles(trials []core.Trial) []string {
	out := make([]string, 0, len(trials))
	for _, tr := range trials {
		out = append(out, tr.Title)
	}
	return out
}

// Projects is the caller's reach: nil is every project, an empty list none, and
// every read and count of the lab keeps to it.
func TestTrialFilter_ProjectsBoundEveryRead(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	addTrialIn(t, db, "shared", "a1", core.OutcomePass, map[string]any{"k": 1}, "alpha", "", 1)
	addTrialIn(t, db, "shared", "b1", core.OutcomeFail, map[string]any{"k": 1}, "beta", "", 2)
	addTrialIn(t, db, "shared", "g1", core.OutcomeFail, map[string]any{"k": 1}, "", "", 3)
	addTrialIn(t, db, "beta-only", "b2", core.OutcomePass, nil, "beta", "", 4)

	projects, err := TrialProjects(ctx, db, TrialFilter{Lab: "shared"})
	require.NoError(t, err)
	require.Equal(t, []string{"", "alpha", "beta"}, projects)

	for _, tc := range []struct {
		name     string
		projects []string
		titles   []string
		outcomes map[string]int
		labs     []string
	}{
		{"every project", nil, []string{"g1", "b1", "a1"}, map[string]int{"pass": 1, "fail": 2}, []string{"beta-only", "shared"}},
		{"two of them", []string{"alpha", ""}, []string{"g1", "a1"}, map[string]int{"pass": 1, "fail": 1}, []string{"shared"}},
		{"none", []string{}, []string{}, map[string]int{}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := TrialFilter{Lab: "shared", Projects: tc.projects}
			got, total, err := QueryTrialsCounted(ctx, db, f)
			require.NoError(t, err)
			require.Equal(t, tc.titles, trialTitles(got))
			require.Equal(t, len(tc.titles), total)

			byMetrics := f
			byMetrics.MetricsEquals = map[string]any{"k": 1}
			got, total, err = QueryTrialsCounted(ctx, db, byMetrics)
			require.NoError(t, err)
			require.Equal(t, tc.titles, trialTitles(got))
			require.Equal(t, len(tc.titles), total)

			outcomes, err := CountTrialOutcomes(ctx, db, f)
			require.NoError(t, err)
			require.Equal(t, tc.outcomes, outcomes)

			labs, err := ListLabsIn(ctx, db, tc.projects)
			require.NoError(t, err)
			names := []string{}
			for _, l := range labs {
				names = append(names, l.Lab)
			}
			require.Equal(t, tc.labs, names)
		})
	}
	_, err = CountTrialOutcomes(ctx, db, TrialFilter{MetricsEquals: map[string]any{"k": 1}})
	require.Error(t, err)
}

// A lab's goal is the newest its trials carry, within the reader's reach, and
// it is searchable through the trial that carries it.
func TestLabGoals_TheNewestInReach(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	for i, tr := range []core.Trial{
		{ID: "01G1", Lab: "race", Title: "one", Goal: "find the boot race", ProjectSlug: "alpha"},
		{ID: "01G2", Lab: "race", Title: "two", ProjectSlug: "alpha"},
		{ID: "01G3", Lab: "race", Title: "three", Goal: "prove the lockstep theory", ProjectSlug: "beta"},
		{ID: "01G4", Lab: "race", Title: "four", ProjectSlug: "beta"},
		{ID: "01G5", Lab: "plain", Title: "five", ProjectSlug: "beta"},
	} {
		tr.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, CreateTrial(ctx, db, tr))
	}
	goals, err := LabGoals(ctx, db, nil)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"race": "prove the lockstep theory"}, goals)
	goals, err = LabGoals(ctx, db, []string{"alpha"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"race": "find the boot race"}, goals)

	labs, err := ListLabs(ctx, db)
	require.NoError(t, err)
	require.Equal(t, "", labs[0].Goal)
	require.Equal(t, "prove the lockstep theory", labs[1].Goal)

	hits, err := FTSSearchAllTerms(ctx, db, []string{"lockstep"}, "beta", []string{core.ItemKindTrial}, []string{"beta"}, 5)
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, "01G3", hits[0].ItemID)
}
