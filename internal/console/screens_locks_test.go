package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// A lock declaration that waits for the owner stops an agent, so Repo locks
// is in the sidebar at every level while one does: at Basic, where the
// screen is otherwise not offered, its row stands at its registry place with
// its badge, the screen says nothing of a higher level, and the row goes when
// the declaration is approved. With the feature off nothing brings it back.
func TestScreens_RepoLocksIsReachableWhileADeclarationWaits(t *testing.T) {
	for _, lvl := range []level{levelBasic, levelStandard, levelAdvanced} {
		t.Run(lvl.String(), func(t *testing.T) {
			c := ndNew(t, lvl.String(), ndAllOn)
			quiet := sbBadges(t, sbPage(t, c.mux, "/console/"))
			_, offered := quiet["/console/locks"]
			require.Equal(t, lvl >= levelStandard, offered, "nothing waits: a Standard screen")

			lock := lkSeedLock(t, c.db, "main", "/work/app", core.RepoLockRequested, "example-ops")
			page := sbPage(t, c.mux, "/console/")
			require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: 1}, sbBadges(t, page)["/console/locks"])
			require.Contains(t, sbNav(t, page), "data-waiting")
			require.Equal(t, 1, ncRead(t, c.mux).NeedsTotal, "the Overview's head counts it")
			frame, _ := atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
			require.Equal(t, 1, atSum(frame.Needs), "and the tab's title")
			require.Contains(t, frame.Links, "/console/locks")
			for _, path := range []string{"/console/locks", "/console/locks/" + lock.ID} {
				require.NotContains(t, getHTMLBody(t, c.mux, path), "level-banner", "%s: the sidebar offers it", path)
			}

			_, err := c.db.ExecContext(t.Context(), `UPDATE repo_locks SET state = 'active'`)
			require.NoError(t, err)
			require.Equal(t, quiet, sbBadges(t, sbPage(t, c.mux, "/console/")), "approved, the sidebar is what it was")
		})
	}
	off := ndNew(t, "basic", config.Features{})
	lkSeedLock(t, off.db, "main", "/work/app", core.RepoLockRequested, "example-ops")
	require.NotContains(t, sbBadges(t, sbPage(t, off.mux, "/console/")), "/console/locks", "the feature is off")
}

// A declaration that starts or stops waiting changes the sidebar of every
// page, which only a patch can draw, so its event is of no group and no page
// leaves it alone; the holds and the queue moves of the same kind still are.
func TestScreenEvents_ADeclarationDrawsEveryPage(t *testing.T) {
	event := func(action string) core.Event {
		return core.Event{Kind: core.EventRepoLockChanged, Payload: map[string]any{"action": action}}
	}
	for _, action := range []string{core.RepoLockActionRequested, core.RepoLockActionApproved, core.RepoLockActionDiscarded} {
		require.Empty(t, eventGroupFor(event(action)), action)
	}
	require.Equal(t, evLocks.Name, eventGroupFor(event(core.RepoLockActionAcquired)))
	require.Equal(t, evLocks.Name, eventGroupFor(core.Event{Kind: core.EventRepoLockChanged}))
	require.Equal(t, evTasks.Name, eventGroupFor(core.Event{Kind: core.EventTaskTransition}))

	// The stream says so in both of its frames: in what the page missed
	// before it opened, and on the row.
	c := rfConsole(t)
	record := func(action string) {
		e := event(action)
		e.ID, e.TS = mustID(t), time.Now().UTC()
		_, err := c.rec.Record(t.Context(), e)
		require.NoError(t, err)
	}
	record(core.RepoLockActionRequested)
	c.open(t, "/console/events", true)
	var recent recentFrame
	require.NoError(t, json.Unmarshal([]byte(c.next(t, 5*time.Second).Data), &recent))
	require.NotZero(t, recent.Other)
	require.NotContains(t, recent.Groups, evLocks.Name)
	for action, group := range map[string]string{core.RepoLockActionApproved: "", core.RepoLockActionAcquired: evLocks.Name} {
		record(action)
		for {
			frame := c.next(t, 5*time.Second)
			if frame.Event == sseRecentEvent || frame.Event == sseCountsEvent {
				continue
			}
			var row streamRow
			require.NoError(t, json.Unmarshal([]byte(frame.Data), &row))
			require.Equal(t, group, row.Group, action)
			break
		}
	}
}
