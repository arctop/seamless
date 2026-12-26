package console

// plan:console-next G3: a plan in motion opens one target, wherever it is
// drawn.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// Every row of the Overview's Plans in progress opens its plan's page, its
// project named: a plan with a narrative note, a plan of steps only, and one
// in the global scope alike. A plan of steps only once opened its project's
// Plans & tasks tab (the Plans board for the global scope) beside neighbors
// that opened a plan's page, by no rule the page showed.
func TestWkOverview_PlansInProgressOpenThePlansPage(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	ctx := context.Background()
	now := time.Now().UTC()
	live := ndSession(t, c.db, "cc/wk-live", "example-ops", true)
	held := func(project, plan, title string) {
		id := ndTask(t, c.db, core.Task{ProjectSlug: project, PlanSlug: plan, Title: title})
		_, err := store.ClaimTask(ctx, c.db, id, live, time.Hour, now)
		require.NoError(t, err)
	}
	held("example-ops", "wk-noted", "Write the migration")
	held("example-ops", "wk-steps-only", "Run the dry run")
	held("", "wk-global-steps", "Read the release notes")
	_, err := c.mgr.WriteNote(ctx, core.Note{ID: mustID(t), Slug: "wk-noted-narrative", Title: "The noted plan",
		Project: "example-ops", Body: "# The noted plan\n", Tags: []string{plans.SlugTag("wk-noted")}, Created: now, Updated: now})
	require.NoError(t, err)

	m := ndRead(t, c.mux).Motion
	require.NotNil(t, m)
	require.Equal(t, 3, m.PlansHeld)
	require.Len(t, m.Plans, 3)
	want := map[string]string{
		"wk-noted":        "/console/plans/wk-noted?project=example-ops",
		"wk-steps-only":   "/console/plans/wk-steps-only?project=example-ops",
		"wk-global-steps": "/console/plans/wk-global-steps?project=global",
	}
	body := ndMain(t, getHTMLBody(t, c.mux, "/console/"))
	motion := body[strings.Index(body, `data-motion="plans"`):]
	motion = motion[:strings.Index(motion, `data-motion="loose"`)]
	for _, p := range m.Plans {
		require.Equal(t, want[p.Slug], p.Href, "plan:%s", p.Slug)
		require.Equal(t, planHref(p.Project, p.Slug), p.Href)
		require.Contains(t, motion, `<a class="mono" href="`+p.Href+`">plan:`+p.Slug+`</a>`)
		require.Equal(t, http.StatusOK, getPeek(t, c.mux, p.Href).Code, "plan:%s has a page", p.Slug)
	}
	require.NotContains(t, motion, "?tab=tasks", "no row opens a project's tab")
	require.NotContains(t, motion, `href="/console/plans"`, "nor the Plans board")
	require.Contains(t, getPeek(t, c.mux, want["wk-steps-only"]).Body.String(), "No narrative note yet.")
}
