package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

func ratingIn(id string, impact core.MishapImpact, cause string) MishapRatingInput {
	return MishapRatingInput{EventID: id, Impact: impact, Why: "what it cost", Cause: cause}
}

func TestMishapRatingInput_Check(t *testing.T) {
	ok := ratingIn("01MS0000000000000000000001", core.ImpactMinor, "shell-quoting")
	require.Empty(t, ok.Check())
	for name, tc := range map[string]struct {
		in   func(MishapRatingInput) MishapRatingInput
		want string
	}{
		"no id":         {func(in MishapRatingInput) MishapRatingInput { in.EventID = " "; return in }, "id is required"},
		"bad impact":    {func(in MishapRatingInput) MishapRatingInput { in.Impact = "huge"; return in }, `impact "huge" is not a level`},
		"no why":        {func(in MishapRatingInput) MishapRatingInput { in.Why = ""; return in }, "why is required"},
		"two lines":     {func(in MishapRatingInput) MishapRatingInput { in.Why = "a\nb"; return in }, "one line"},
		"long why":      {func(in MishapRatingInput) MishapRatingInput { in.Why = string(make([]byte, MishapWhyMax+1)); return in }, "at most 300"},
		"bad cause":     {func(in MishapRatingInput) MishapRatingInput { in.Cause = "Shell Quoting"; return in }, "cause"},
		"bad type":      {func(in MishapRatingInput) MishapRatingInput { in.SuggestedType = "oops"; return in }, "suggestedType"},
		"type other":    {func(in MishapRatingInput) MishapRatingInput { in.SuggestedType = core.MishapOther; return in }, "suggestedType"},
		"double dash":   {func(in MishapRatingInput) MishapRatingInput { in.Cause = "a--b"; return in }, "cause"},
		"leading digit": {func(in MishapRatingInput) MishapRatingInput { in.Cause = "1-cause"; return in }, "cause"},
	} {
		require.Contains(t, tc.in(ok).Check(), tc.want, name)
	}
}

// impactDB opens a file-backed store (a view needs the path) holding three
// reports: two in example-ops, one in example-finance.
func impactDB(t *testing.T) (path string, db *sql.DB, now time.Time) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	now = time.Now().UTC()
	mishapAt(t, db, "01MS0000000000000000000001", "S1", "example-ops", `{"description":"shell-trap: a 100% sure == died","type":"shell-trap"}`, now.Add(-time.Hour))
	mishapAt(t, db, "01MS0000000000000000000002", "S1", "example-ops", `{"description":"pkill matched the live daemon"}`, now.Add(-2*time.Hour))
	mishapAt(t, db, "01MS0000000000000000000003", "S2", "example-finance", `{"description":"live-state: wrote the ledger","type":"live-state"}`, now.Add(-3*time.Hour))
	return path, db, now
}

// Ratings are written in one transaction through the reader's handle: a
// report the handle hides, or one that does not exist, writes nothing; a
// report rated again replaces its row.
func TestRateMishaps_AllOrNothingThroughTheView(t *testing.T) {
	ctx := context.Background()
	path, db, now := impactDB(t)
	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })

	_, err = RateMishaps(ctx, view, db, []MishapRatingInput{
		ratingIn("01MS0000000000000000000001", core.ImpactMinor, "shell-quoting"),
		ratingIn("01MS0000000000000000000003", core.ImpactSevere, "live-writes"),
	}, "S9", "m", now)
	require.True(t, errors.Is(err, ErrMishapNotFound), "the hidden project's report reads as absent: %v", err)
	n, err := CountMishapsSelected(ctx, db, MishapFilter{Impact: core.MishapNotRated})
	require.NoError(t, err)
	require.Equal(t, 3, n, "nothing written")

	res, err := RateMishaps(ctx, view, db, []MishapRatingInput{
		ratingIn("01MS0000000000000000000001", core.ImpactMinor, "shell-quoting"),
		ratingIn("01MS0000000000000000000002", core.ImpactMajor, "wrong-target"),
	}, "S9", "claude-fable-5", now)
	require.NoError(t, err)
	require.Equal(t, MishapRateResult{Rated: 2}, res)
	res, err = RateMishaps(ctx, db, db, []MishapRatingInput{ratingIn("01MS0000000000000000000002", core.ImpactSevere, "wrong-target")}, "S9", "", now)
	require.NoError(t, err)
	require.Equal(t, MishapRateResult{Rerated: 1}, res)

	byImpact, err := CountMishapImpacts(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Equal(t, map[core.MishapImpact]int{core.ImpactMinor: 1, core.ImpactSevere: 1, "": 1}, byImpact)

	rows, err := ListMishaps(ctx, db, MishapFilter{Impact: string(core.ImpactSevere)})
	require.NoError(t, err)
	require.Equal(t, []string{"01MS0000000000000000000002"}, mishapIDs(rows))
	require.NotNil(t, rows[0].Rating)
	require.Equal(t, "wrong-target", rows[0].Rating.Cause)
	require.Equal(t, "pkill matched the live daemon", rows[0].Description, "the report is never rewritten")

	// The view hides the hidden project's rating row as it hides the report.
	_, err = RateMishaps(ctx, db, db, []MishapRatingInput{ratingIn("01MS0000000000000000000003", core.ImpactSevere, "live-writes")}, "S9", "", now)
	require.NoError(t, err)
	causes, err := ListMishapCauses(ctx, view, MishapFilter{}, 10)
	require.NoError(t, err)
	for _, c := range causes {
		require.NotEqual(t, "live-writes", c.Cause)
	}
	var viewRows int
	require.NoError(t, view.QueryRowContext(ctx, `SELECT COUNT(*) FROM mishap_ratings`).Scan(&viewRows))
	require.Equal(t, 2, viewRows)
}

// The list filters: impact (unrated: no rating row), cause, words in the
// text (a % or _ is a literal), and the page's offset.
func TestListMishaps_ImpactCauseQueryAndOffset(t *testing.T) {
	ctx := context.Background()
	_, db, now := impactDB(t)
	_, err := RateMishaps(ctx, db, db, []MishapRatingInput{ratingIn("01MS0000000000000000000001", core.ImpactMinor, "shell-quoting")}, "", "", now)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		f    MishapFilter
		want []string
	}{
		"unrated":  {MishapFilter{Impact: core.MishapNotRated}, []string{"01MS0000000000000000000002", "01MS0000000000000000000003"}},
		"cause":    {MishapFilter{Cause: "shell-quoting"}, []string{"01MS0000000000000000000001"}},
		"query":    {MishapFilter{Query: "LIVE"}, []string{"01MS0000000000000000000002", "01MS0000000000000000000003"}},
		"percent":  {MishapFilter{Query: "100%"}, []string{"01MS0000000000000000000001"}},
		"wildcard": {MishapFilter{Query: "%"}, []string{"01MS0000000000000000000001"}},
		"offset":   {MishapFilter{Limit: 1, Offset: 1}, []string{"01MS0000000000000000000002"}},
	} {
		rows, err := ListMishaps(ctx, db, tc.f)
		require.NoError(t, err, name)
		require.Equal(t, tc.want, mishapIDs(rows), name)
		n, err := CountMishapsSelected(ctx, db, MishapFilter{Impact: tc.f.Impact, Cause: tc.f.Cause, Query: tc.f.Query})
		require.NoError(t, err, name)
		if tc.f.Limit == 0 {
			require.Equal(t, len(tc.want), n, name)
		}
	}
	stamps, err := ListMishapStamps(ctx, db, MishapFilter{})
	require.NoError(t, err)
	require.Len(t, stamps, 3)
	for _, st := range stamps {
		if st.ID == "01MS0000000000000000000001" {
			require.Equal(t, core.ImpactMinor, st.Impact)
			require.Equal(t, "shell-quoting", st.Cause)
		} else {
			require.Empty(t, st.Impact, st.ID)
		}
	}
}

// An analysis counts its window's ratings and resolves its memories; it is
// hidden from a handle that hides a project it read. A decision on an action
// is kept by key; open removes it.
func TestAnalyzeMishaps_CountsHidesAndDecides(t *testing.T) {
	ctx := context.Background()
	path, db, now := impactDB(t)
	_, err := RateMishaps(ctx, db, db, []MishapRatingInput{
		ratingIn("01MS0000000000000000000001", core.ImpactMinor, "shell-quoting"),
		ratingIn("01MS0000000000000000000002", core.ImpactMajor, "wrong-target"),
		ratingIn("01MS0000000000000000000003", core.ImpactSevere, "wrong-target"),
	}, "", "", now)
	require.NoError(t, err)
	doc := MishapAnalysisDoc{Headline: "h", Summary: "s",
		Causes:  []MishapCauseDoc{{Key: "wrong-target", Title: "t", Explanation: "e"}, {Key: "shell-quoting", Title: "t", Explanation: "e"}},
		Actions: []MishapActionDoc{{Key: "name-it", Kind: "process", Title: "t", Why: "w", Causes: []string{"wrong-target"}, Instruction: "i"}},
	}
	require.Empty(t, doc.Check())

	_, _, err = AnalyzeMishaps(ctx, db, db, MishapAnalyzeInput{Doc: doc, Filter: MishapFilter{Since: now.Add(-time.Minute), Until: now}, Now: now})
	require.ErrorIs(t, err, ErrMishapWindowEmpty)

	a, p, err := AnalyzeMishaps(ctx, db, db, MishapAnalyzeInput{Doc: doc, Filter: MishapFilter{Until: now}, By: "S9", Model: "m", Now: now})
	require.NoError(t, err)
	require.Equal(t, 3, p.Stats.Reports)
	require.Equal(t, 3, p.Stats.Rated)
	require.Equal(t, MishapCauseStats{Count: 2, Impacts: map[string]int{"major": 1, "severe": 1},
		Projects: []string{"example-finance", "example-ops"}, Examples: []string{"01MS0000000000000000000003", "01MS0000000000000000000002"},
		First: now.Add(-3 * time.Hour).Truncate(time.Microsecond), Last: now.Add(-2 * time.Hour).Truncate(time.Microsecond)},
		normalizeStats(p.Stats.Causes["wrong-target"]))
	require.Equal(t, 2, p.Stats.Actions["name-it"].Count)
	require.Equal(t, []string{"example-finance", "example-ops"}, p.Projects)

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	listed, err := ListMishapAnalyses(ctx, view, 5)
	require.NoError(t, err)
	require.Empty(t, listed, "it read a hidden project's reports")
	_, err = MishapAnalysisByID(ctx, view, a.ID)
	require.ErrorIs(t, err, ErrMishapNotFound)

	// Scoped to example-ops, the next analysis is visible through the view
	// and compares with the one before.
	b, pb, err := AnalyzeMishaps(ctx, view, db, MishapAnalyzeInput{Doc: doc, Filter: MishapFilter{Project: "example-ops", ByProject: true, Until: now}, Now: now.Add(time.Second)})
	require.NoError(t, err)
	require.Equal(t, 2, pb.Stats.Reports)
	require.Empty(t, pb.Stats.Previous, "the earlier analysis is hidden from this handle")
	listed, err = ListMishapAnalyses(ctx, view, 5)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, b.ID, listed[0].ID)

	require.NoError(t, SetMishapAction(ctx, db, db, "name-it", MishapActionDone, b.ID, now))
	decisions, err := MishapActionDecisions(ctx, db)
	require.NoError(t, err)
	require.Equal(t, MishapActionDone, decisions["name-it"].State)
	require.NoError(t, SetMishapAction(ctx, db, db, "name-it", MishapActionOpen, b.ID, now))
	decisions, err = MishapActionDecisions(ctx, db)
	require.NoError(t, err)
	require.Empty(t, decisions, "open removes the decision")
	require.Error(t, SetMishapAction(ctx, db, db, "name-it", "maybe", b.ID, now))

	// A decision made from a hidden analysis is hidden with it.
	require.NoError(t, SetMishapAction(ctx, db, db, "name-it", MishapActionDismissed, a.ID, now))
	decisions, err = MishapActionDecisions(ctx, view)
	require.NoError(t, err)
	require.Empty(t, decisions)
}

// normalizeStats drops the monotonic part of the times, as a JSON round trip
// would, so a struct compares by value.
func normalizeStats(s MishapCauseStats) MishapCauseStats {
	s.First, s.Last = s.First.Truncate(time.Microsecond), s.Last.Truncate(time.Microsecond)
	return s
}
