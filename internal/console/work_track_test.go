package console

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/stretchr/testify/require"
)

// The step track (work_track.go): a plan's steps as one picture, a cell a
// step, and the same states counted as a bar.

// A track is one svg whatever its length: a path a state, a letter a step in
// its data, and its figures in words for a reader who cannot see it.
func TestTrack_ACellAStepByState(t *testing.T) {
	cells := []trackCell{
		{ID: "A", Title: "first", State: trackDone, Word: "done"},
		{ID: "B", Title: "second", State: trackLive, Word: "in progress"},
		{ID: "C", Title: "third", State: trackYou, Word: "waiting on you"},
		{ID: "D", Title: "fourth", State: trackReady, Word: "ready"},
		{ID: "E", Title: "fifth", State: trackBlocked, Word: "blocked"},
	}
	got := string(stepTrack(stepTrackVM{Cells: cells, Src: "/console/plans/p?project=example-ops&track=1"}))
	require.True(t, strings.HasPrefix(got, `<div class="trk" data-track data-cells="dlwrb" data-cols="5" data-src="/console/plans/p?project=example-ops&amp;track=1" tabindex="0" data-own-keys role="img" aria-label="1 of 5 steps closed: 1 in progress, 1 waiting on you, 1 ready, 1 blocked">`), got)
	require.Equal(t, 1, strings.Count(got, "<svg "), "one picture")
	require.Contains(t, got, ` aria-hidden="true">`, "the picture is named by its frame, not read cell by cell")
	for _, state := range []string{trackDone, trackLive, trackYou, trackReady, trackBlocked} {
		require.Equal(t, 1, strings.Count(got, `<path class="trk-`+state+`" d="M`), "one path for the state %s", state)
	}
	for _, state := range []string{trackDropped, trackLoose, trackOthers} {
		require.NotContains(t, got, `class="trk-`+state+`"`, "no path for a state no step is in")
	}
	require.NotContains(t, got, "first", "the titles are not in the page: the track's script asks for them")

	// Every word of the legend is a state's own, and each state has a color.
	css := string(staticFiles["screen-work.css"].body)
	require.NotEmpty(t, css)
	for _, def := range trackStateDefs {
		require.Contains(t, css, "\n.trk-"+def.Key+" { stroke: ", def.Label)
		require.Contains(t, css, "\n.mix-"+def.Key+" { fill: ", def.Label)
	}

	// No step, no track; a track that tells no step takes no focus; a plan's
	// page draws it large.
	require.Empty(t, stepTrack(stepTrackVM{}))
	require.Equal(t, "No steps", stepTrackVM{}.Label())
	quiet := string(stepTrack(stepTrackVM{Cells: cells[:1], Size: trackSizePage}))
	require.True(t, strings.HasPrefix(quiet, `<div class="trk is-lg" data-track data-cells="d" data-cols="1" role="img" aria-label="1 of 1 step closed">`), quiet)
}

// A long plan costs what a short one does: a run of cells in one state is
// one stroke, and a track too long for a row wraps into rows of equal length.
func TestTrack_ALongPlanIsAsLightAsAShortOne(t *testing.T) {
	var cells []trackCell
	for i := range 600 {
		state := trackDone
		if i >= 590 {
			state = trackReady
		}
		cells = append(cells, trackCell{ID: fmt.Sprintf("T%03d", i), Title: "a step with a title of ordinary length", State: state})
	}
	got := string(stepTrack(stepTrackVM{Cells: cells, Src: "/x"}))
	require.Less(t, len(got), 1500, "600 steps: %d bytes", len(got))
	require.Contains(t, got, ` data-cols="120" `, "five rows of 120")
	require.Equal(t, trackGeom{cols: 120, rows: 5, width: 1200, pitch: 10, gap: 2, band: 10, cellH: 8}, trackGeomOf(600, trackSizeLine))
	g := trackGeomOf(130, trackSizeLine)
	require.Equal(t, []int{65, 2}, []int{g.cols, g.rows}, "130 steps are two rows of 65, not 120 and 10")
	g = trackGeomOf(81, trackSizePage)
	require.Equal(t, []int{41, 2, 20}, []int{g.cols, g.rows, g.band}, "the page's track wraps at 80 and is twice as tall")
}

// The mix counts every step once, by the track's states, and its bar draws
// the states that count something.
func TestTrack_TheMixCountsEachStepOnce(t *testing.T) {
	a := stepTrackVM{Cells: []trackCell{{State: trackDone}, {State: trackDone}, {State: trackDropped}, {State: trackReady}}}
	b := stepTrackVM{Cells: []trackCell{{State: trackYou}, {State: trackReady}, {State: trackLive}}}
	m := workMix(nil).add(a).add(b)
	require.Equal(t, []int{7, 3, 4}, []int{m.Total(), m.Closed(), m.Left()})
	var shown []string
	for _, p := range m.Shown() {
		shown = append(shown, fmt.Sprintf("%d %s", p.N, p.Label))
	}
	require.Equal(t, []string{"2 done", "1 dropped", "1 in progress", "1 waiting on you", "2 ready"}, shown, "in the track's order, the states with none left out")
	bar := string(workMixBar(m))
	require.Equal(t, 5, strings.Count(bar, "<rect "))
	require.Contains(t, bar, `<svg class="wk-mix" viewBox="0 0 1000 10" preserveAspectRatio="none" aria-hidden="true">`)
	require.Empty(t, workMixBar(nil))
}

// A plan's track is drawn in the order the work runs: the closed steps as
// they closed, then what is in hand, what nobody carries, what waits on the
// owner, what can start, and what follows. Its titles are asked for at the
// address it names, in the same order, in the task words.
func TestTrack_APlansTrackAndItsTitles(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	at := func(m int) time.Time { return now.Add(time.Duration(m-120) * time.Minute) }
	sess := mustID(t)
	require.NoError(t, store.CreateSession(t.Context(), db, core.Session{ID: sess, Name: "cc/track", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	done := pvbStep(t, db, "example-ops", "rollout", "inventory", at(0), func(k *core.Task) {
		closed := at(10)
		k.Status, k.ClosedAt = core.TaskDone, &closed
	})
	ready := pvbStep(t, db, "example-ops", "rollout", "write the notes", at(1), nil)
	gate := pvbStep(t, db, "example-ops", "rollout", "choose the window", at(2), pgGate("choose the window"))
	held := pvbStep(t, db, "example-ops", "rollout", "stage it", at(3), nil)
	_, err := store.ClaimTask(t.Context(), db, held, sess, 15*time.Minute, now)
	require.NoError(t, err)
	after := pvbStep(t, db, "example-ops", "rollout", "run it", at(4), func(k *core.Task) { k.DependsOn = []string{held} })

	card := pvbCard(t, getHTMLBody(t, mux, "/console/plans"), "example-ops", "rollout")
	require.Contains(t, card, `<div class="trk" data-track data-cells="dlwrb" data-cols="5" data-src="/console/plans/rollout?project=example-ops&amp;track=1" tabindex="0" data-own-keys role="img" aria-label="1 of 5 steps closed: 1 in progress, 1 waiting on you, 1 ready, 1 blocked">`)
	page := getHTMLBody(t, mux, "/console/plans/rollout?project=example-ops")
	cock := ppBlock(t, page, `<section class="wk-cock" aria-label="Where the plan stands" data-plan-cockpit>`, "</section>")
	require.Contains(t, cock, `<p class="wk-cock-fig"><strong>1</strong><span>of 5 steps closed<small>4 to go &middot; 1 closed in the last 7 days</small></span></p>`)
	require.Contains(t, cock, `<div class="trk is-lg" data-track data-cells="dlwrb" `, "the plan's page draws the same track, large")
	legend := regexp.MustCompile(`<li data-mix="([a-z])"><span class="wk-dot" data-trk="[a-z]"></span><b>(\d+)</b> ([a-z ]+)</li>`).FindAllStringSubmatch(cock, -1)
	require.Len(t, legend, 5)
	require.Equal(t, []string{"w", "1", "waiting on you"}, legend[2][1:])

	var got struct {
		Cells [][3]string `json:"cells"`
	}
	getJSON(t, mux, "/console/plans/rollout?project=example-ops&track=1", &got)
	require.Equal(t, [][3]string{
		{done, "inventory", "done"}, {held, "stage it", "in progress"}, {gate, "choose the window", "waiting on you"},
		{ready, "write the notes", "ready"}, {after, "run it", "blocked"},
	}, got.Cells, "a cell's id, title and word, in the track's order")
	rr := getPeek(t, mux, "/console/plans/rollout?project=example-ops&track=2")
	require.Equal(t, http.StatusBadRequest, rr.Code, "the parameter is read strictly")
}

// A locked project's plan gives its track's titles to nobody who has not
// unlocked it.
func TestTrack_ALockedPlansTitlesStayLocked(t *testing.T) {
	lc := newLockedConsole(t)
	pvbStep(t, lc.db, lockedSlug, "secret-plan", lockedSecret, time.Now().UTC(), nil)
	code, body := lc.get(t, "/console/plans/secret-plan?project="+lockedSlug+"&track=1", "")
	require.NotEqual(t, http.StatusOK, code)
	require.NotContains(t, body, lockedSecret)
}
