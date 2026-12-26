package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// A lock declaration that waits for the owner stops an agent, so it is
// reachable at every level: Home lists it, counts it and links its page, and
// the page answers with the declaration on it. The sidebar's rows do not move
// for it (plan:console-next S1): at Basic, where Repo locks is not offered,
// the page says which level it belongs to and stays readable. With the feature
// off nothing asks.
func TestScreens_RepoLocksIsReachableWhileADeclarationWaits(t *testing.T) {
	for _, lvl := range []level{levelBasic, levelStandard, levelAdvanced} {
		t.Run(lvl.String(), func(t *testing.T) {
			c := ndNew(t, lvl.String(), ndAllOn)
			rows := func() []string {
				var out []string
				for _, l := range plNav(t, sbNav(t, sbPage(t, c.mux, "/console/"))) {
					out = append(out, l.Href)
				}
				return out
			}
			quiet := rows()
			require.Equal(t, lvl >= levelStandard, slices.Contains(quiet, "/console/locks"), "a Standard screen")

			lock := lkSeedLock(t, c.db, "main", "/work/app", core.RepoLockRequested, "example-ops")
			page := sbPage(t, c.mux, "/console/")
			require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: 1}, sbBadges(t, page)[homePath])
			require.Equal(t, quiet, rows(), "a request moves no row")
			require.Contains(t, sbNav(t, page), "data-waiting")
			require.Equal(t, 1, ndRead(t, c.mux).Count, "Home's head counts it")
			frame, _ := atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
			require.Equal(t, 1, atSum(frame.Needs), "and the tab's title")
			pane := ndPane(t, c.mux, ndOf(ndRead(t, c.mux), needLocks)[0])
			require.True(t, pane.Linked, "Home's item opens it")
			require.Equal(t, "/console/locks/"+lock.ID, pane.Screen)
			for _, path := range []string{"/console/locks", "/console/locks/" + lock.ID} {
				body := getHTMLBody(t, c.mux, path)
				require.Contains(t, body, "/work/app", "%s: answers with the declaration", path)
				require.Equal(t, lvl < levelStandard, strings.Contains(body, "data-level-banner"), path)
			}

			_, err := c.db.ExecContext(t.Context(), `UPDATE repo_locks SET state = 'active'`)
			require.NoError(t, err)
			require.False(t, sbBadges(t, sbPage(t, c.mux, "/console/"))[homePath].Drawn, "approved, nothing waits")
		})
	}
	off := ndNew(t, "basic", config.Features{})
	lkSeedLock(t, off.db, "main", "/work/app", core.RepoLockRequested, "example-ops")
	badges := sbBadges(t, sbPage(t, off.mux, "/console/"))
	require.NotContains(t, badges, "/console/locks", "the feature is off")
	require.False(t, badges[homePath].Drawn)
}

// A declaration that starts or stops waiting moves no sidebar row any more:
// every page takes the count from the stream's counts frame, so the event is
// of its own group like the holds, and only the pages that show locks (and
// Home, which draws for every event) draw for it.
func TestScreenEvents_ADeclarationIsALockEvent(t *testing.T) {
	event := func(action string) core.Event {
		return core.Event{Kind: core.EventRepoLockChanged, Payload: map[string]any{"action": action}}
	}
	for _, action := range []string{core.RepoLockActionRequested, core.RepoLockActionApproved, core.RepoLockActionDiscarded} {
		require.Equal(t, evLocks.Name, eventGroupOf(event(action).Kind), action)
	}
	require.Equal(t, evTasks.Name, eventGroupOf(core.EventTaskTransition))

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
	require.Contains(t, recent.Groups, evLocks.Name)
	for _, action := range []string{core.RepoLockActionApproved, core.RepoLockActionAcquired} {
		record(action)
		for {
			frame := c.next(t, 5*time.Second)
			if frame.Event == sseRecentEvent || frame.Event == sseCountsEvent {
				continue
			}
			var row streamRow
			require.NoError(t, json.Unmarshal([]byte(frame.Data), &row))
			require.Equal(t, evLocks.Name, row.Group, action)
			break
		}
	}
}
