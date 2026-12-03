package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A project-less session (one that never bound to a project) is no global
// item: only a project-less caller reads it, and never a restricted account.
// The rule (CanReadSession) and the two reads that apply it in their queries,
// the fts table's and the briefing's findings, agree; a global memory beside
// it stays readable to every caller, so the fence is about the session alone.
func TestUnboundSessions_OnlyAProjectlessCallerReadsThem(t *testing.T) {
	db := openTestDB(t)
	owner := context.Background()
	restricted := restrictedCtx(t, "example-open")
	now := time.Now().UTC()
	for _, slug := range []string{"example-open", "example-conf"} {
		_, err := EnsureProject(owner, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, SetProjectIsolation(owner, db, "example-conf", core.IsolationConfidential))

	for i, s := range []core.Session{
		{ID: "01UNBOUND", Name: "cc/unbound", Findings: "quokka vault firmware notes"},
		{ID: "01OPEN", Name: "cc/open", ProjectSlug: "example-open", Findings: "quokka open project notes"},
	} {
		s.Status, s.CreatedAt, s.UpdatedAt = core.SessionCompleted, now, now.Add(time.Duration(i)*time.Second)
		require.NoError(t, CreateSession(owner, db, s))
		require.NoError(t, UpdateSession(owner, db, s))
	}
	_, err := db.ExecContext(owner, `INSERT INTO fts (item_id, kind, project, title, name, description, body)
		VALUES ('01GLOBALMEM', 'memory', '', '', 'quokka-global', 'quokka global knowledge', 'quokka global knowledge')`)
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		ctx    context.Context
		caller string
		want   bool
	}{
		{"a project-less owner session", owner, "", true},
		{"an open-bound owner session", owner, "example-open", false},
		{"a confidential-bound owner session", owner, "example-conf", false},
		{"a restricted account, unbound", restricted, "", false},
		{"a restricted account bound to an open project", restricted, "example-open", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := CanReadSession(tc.ctx, db, tc.caller, "")
			require.NoError(t, err)
			require.Equal(t, tc.want, ok, "CanReadSession")
			require.Equal(t, tc.want, ReadsUnboundSessions(tc.ctx, tc.caller))

			hits, err := FTSSearchSnippetsSince(tc.ctx, db, "quokka", tc.caller, nil, []string{tc.caller, ""}, "", time.Time{}, 10)
			require.NoError(t, err)
			ids := map[string]bool{}
			for _, h := range hits {
				ids[h.ItemID] = true
			}
			require.Equal(t, tc.want, ids["01UNBOUND"], "fts: %v", ids)
			require.True(t, ids["01GLOBALMEM"], "a global memory stays readable: %v", ids)

			probe, err := FTSSearchAllTerms(tc.ctx, db, []string{"quokka", "firmware"}, tc.caller, nil, []string{tc.caller, ""}, 10)
			require.NoError(t, err)
			require.Equal(t, tc.want, len(probe) == 1, "all-terms probe: %v", probe)

			rf, err := RecentFindings(tc.ctx, db, tc.caller, 10)
			require.NoError(t, err)
			found := false
			for _, s := range rf {
				found = found || s.ID == "01UNBOUND"
			}
			require.Equal(t, tc.want, found, "RecentFindings: %v", rf)
		})
	}

	// A session in a project is CanRead's: the open one reads its own, the
	// restricted account reads the open project's, and nothing reads across
	// the confidential fence.
	for _, tc := range []struct {
		ctx            context.Context
		caller, target string
		want           bool
	}{
		{restricted, "example-open", "example-open", true},
		{owner, "example-open", "example-conf", false},
		{owner, "example-conf", "example-open", true},
	} {
		ok, err := CanReadSession(tc.ctx, db, tc.caller, tc.target)
		require.NoError(t, err)
		require.Equal(t, tc.want, ok, "%s reading %s", tc.caller, tc.target)
	}
}
