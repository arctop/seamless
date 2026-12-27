package console

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/store"
)

// snAtRe reads what a page's Caught up form says the page shows.
var snAtRe = regexp.MustCompile(`(?s)action="/console/since".*?<input type="hidden" name="at" value="([^"]+)">`)

func snAt(t *testing.T, page string) string {
	t.Helper()
	m := snAtRe.FindStringSubmatch(page)
	require.NotNil(t, m, "the page's Caught up form says what it shows")
	return html.UnescapeString(m[1])
}

// Caught up marks what the page showed. The page holds its updates back while
// the owner types in it, so what is recorded meanwhile is not on it: pressed
// there, on Home and on Plans, the press leaves that new, and says
// so; the next page, drawn with it, marks it.
func TestSinceCaughtUp_LeavesNewWhatThePageDidNotShow(t *testing.T) {
	for _, path := range []string{homePath, "/console/plans"} {
		t.Run(path, func(t *testing.T) {
			db, mux := newConsole(t)
			now := time.Now().UTC()
			opSession(t, db, "example-ops", "cc/first")
			id := pvbStep(t, db, "example-ops", "rollout", "schema", now.Add(-4*time.Hour), nil)
			snMove(t, db, id, "example-ops", now.Add(-time.Hour), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
			snSetStamp(t, db, now.Add(-2*time.Hour))
			counts := func() (act store.ActivitySince) {
				t.Helper()
				getJSON(t, mux, "/console/since", &act)
				return act
			}
			held := getHTMLBody(t, mux, path)

			// Recorded behind the held page's back: a memory, and the step's close.
			unseen := time.Now().UTC()
			pvEvent(t, db, core.EventMemoryWritten, "example-ops", "", "01MEMO", `{"name":"unseen"}`, unseen)
			snMove(t, db, id, "example-ops", unseen.Add(time.Millisecond), map[string]any{"to": "done", "from": "in_progress"}, core.TaskDone)
			time.Sleep(2 * time.Millisecond)
			rr := ndPost(mux, "/console/since", url.Values{"next": {path}, "at": {snAt(t, held)}}, false)
			require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
			landing, err := url.Parse(rr.Header().Get("Location"))
			require.NoError(t, err)
			require.Equal(t, "Caught up with what this page showed. What came after it is still new.", landing.Query().Get("notice"))
			stamp, found := snStamp(t, db)
			require.True(t, found)
			require.True(t, stamp.Equal(unseen), "the stamp stands at the first thing the page did not show: %s", stamp)
			act := counts()
			require.Equal(t, 1, act.MemoriesWritten)
			require.Equal(t, 1, act.TasksClosed)
			board := getHTMLBody(t, mux, "/console/plans")
			require.Regexp(t, `<span>1 plan moved since you caught up`, board)

			// Pressed again on the held page, nothing more is seen.
			ndPost(mux, "/console/since", url.Values{"at": {snAt(t, held)}}, false)
			again, _ := snStamp(t, db)
			require.True(t, again.Equal(unseen))

			// The page as it is now shows both, and its press takes both, with
			// the moment of the press as the stamp.
			before := time.Now().UTC()
			fresh := getHTMLBody(t, mux, "/console/")
			require.NotEqual(t, snAt(t, held), snAt(t, fresh), "a page that draws more says so")
			rr = ndPost(mux, "/console/since", url.Values{"at": {snAt(t, fresh)}}, false)
			require.Equal(t, "/console/?notice=Caught+up.", rr.Header().Get("Location"))
			stamp, _ = snStamp(t, db)
			require.False(t, stamp.Before(before), "nothing was recorded after the page: the stamp is when it was pressed")
			require.Equal(t, store.ActivitySince{}, counts())
			require.NotContains(t, getHTMLBody(t, mux, "/console/plans"), "moved since you caught up")
		})
	}
}

// A page drawn while nothing is recorded says that too: what comes first is
// new after its press. A page drawn before the forms said what they show, and
// a caller that shows none, marks everything up to the press, as before.
func TestSinceCaughtUp_FromAnEmptyPageAndFromAnOldOne(t *testing.T) {
	db, mux := newConsole(t)
	snSetStamp(t, db, time.Now().UTC().Add(-time.Hour))
	opTask(t, db, "example-ops", "a task no event tells of", nil) // so that Home has something to say, and the press
	at := snAt(t, getHTMLBody(t, mux, "/console/"))
	require.Equal(t, core.FormatTime(time.Unix(0, 0)), at)
	first := time.Now().UTC()
	pvEvent(t, db, core.EventNoteWritten, "example-ops", "", "01NOTE", `{"title":"n"}`, first)
	time.Sleep(time.Millisecond)
	ndPost(mux, "/console/since", url.Values{"at": {at}}, false)
	stamp, _ := snStamp(t, db)
	require.True(t, stamp.Equal(first), "the first thing recorded is still new")
	ndPost(mux, "/console/since", url.Values{}, false)
	stamp, _ = snStamp(t, db)
	require.True(t, stamp.After(first))
}

// What a page asks of the span is what it shows, and it says what the whole
// span says: the board's cards, a plan's page, a project's tab and the Tasks
// list, with a stamp weeks old and other projects busy since. Home's briefing
// tells the same change of every plan, with the count it started from.
func TestSince_EveryPageSaysWhatTheWholeSpanSays(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	for _, p := range []string{"example-ops", "example-web"} {
		pvProject(t, db, p, p)
	}
	stamp := now.Add(-40 * 24 * time.Hour)
	snSetStamp(t, db, stamp)
	loose := map[string]string{}
	for _, p := range []string{"example-ops", "example-web"} {
		for _, slug := range []string{"rollout", "schema"} {
			for i, title := range []string{"one", "two"} {
				id := pvbStep(t, db, p, slug, p+" "+slug+" "+title, stamp.Add(-time.Hour), nil)
				snMove(t, db, id, p, stamp.Add(time.Duration(i+1)*time.Hour), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
				if slug == "schema" || i == 0 {
					snMove(t, db, id, p, now.Add(-time.Duration(i+1)*time.Hour), map[string]any{"to": "done", "from": "in_progress"}, core.TaskDone)
				}
			}
		}
		loose[p] = opTask(t, db, p, "loose "+p, func(k *core.Task) { k.CreatedAt = stamp.Add(-time.Hour) })
		snMove(t, db, loose[p], p, now.Add(-time.Hour), map[string]any{"to": "in_progress", "claimed_by": "S1"}, core.TaskInProgress)
	}
	whole, err := diary.Since(t.Context(), db, stamp, now.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, whole.Plans, 4)
	require.Len(t, whole.Tasks, 10)

	home := hbOf(t, getHTMLBody(t, mux, homeItemsPath))
	var answer homeData
	getJSON(t, mux, homeItemsPath, &answer)
	require.NotNil(t, answer.Brief)
	var sentences []string
	for _, said := range answer.Brief.Says {
		var b strings.Builder
		for _, piece := range said.Pieces {
			b.WriteString(piece.Text)
		}
		sentences = append(sentences, b.String())
	}
	board := getHTMLBody(t, mux, "/console/plans?w=all")
	ops := getHTMLBody(t, mux, "/console/plans?w=all&project=example-ops")
	require.Contains(t, board, "<span>4 plans moved since you caught up")
	require.Contains(t, ops, "<span>2 plans moved since you caught up")
	for _, p := range whole.Plans {
		line := html.EscapeString(p.Line)
		require.Contains(t, board, line)
		require.Contains(t, getHTMLBody(t, mux, "/console/plans/"+p.Slug+"?project="+p.Project), line)
		require.Contains(t, getHTMLBody(t, mux, "/console/projects/"+p.Project+"?tab=tasks"), line)
		if p.Shipped {
			require.Contains(t, line, "Shipped: 2 steps closed, 2 of 2 now")
		}
		now := fmt.Sprintf(", %d of %d now", p.End.Closed, p.End.Total)
		require.Contains(t, p.Line, now)
		told := strings.Replace(p.Line, now, fmt.Sprintf(", %d of %d to %d of %d", p.Start.Closed, p.Start.Total, p.End.Closed, p.End.Total), 1)
		// The briefing draws the plan as a row of the same read: where it
		// stands, and the steps the span closed.
		at := slices.IndexFunc(home.Moved, func(r hbRow) bool { return r.Href == planHref(p.Project, p.Slug) })
		require.GreaterOrEqual(t, at, 0, "Home tells of %s in %s", p.Slug, p.Project)
		require.Contains(t, home.Moved[at].Text, fmt.Sprintf("+%d %d of %d", p.End.Closed-p.Start.Closed, p.End.Closed, p.End.Total))
		// And says it in the span's words to a JSON caller.
		said := slices.IndexFunc(sentences, func(text string) bool { return strings.HasPrefix(text, "plan:"+p.Slug+" in "+p.Project) })
		require.GreaterOrEqual(t, said, 0, "the briefing's sentences tell of %s in %s", p.Slug, p.Project)
		require.Contains(t, strings.ToLower(sentences[said]), strings.ToLower(told))
	}
	require.Contains(t, home.texts(), "Outside a plan: 2 tasks claimed.")
	tab := getHTMLBody(t, mux, "/console/projects/example-ops?tab=tasks")
	require.Contains(t, tab, "Loose example-ops was claimed")
	require.NotContains(t, tab, "loose example-web")
	list := getHTMLBody(t, mux, "/console/tasks?steps=1&closed=all")
	for _, task := range whole.Tasks {
		require.Contains(t, tlRow(t, list, task.ID), "data-since-new", task.Title)
	}
	require.NotContains(t, getHTMLBody(t, mux, "/console/tasks?q=nothing-matches-this"), "data-since-new", "a list with no row reads nothing")
}
