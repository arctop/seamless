package console

// The Diary's day opens with the work (plan:console-next, step H4): the
// threads directly under the headline, what the day took as one line that
// opens to the tiles and the rhythm, a thread's busiest sessions, a long
// list's first rows, the sessions with no token record as a count, and a plan
// thread's closing line.

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// dyFoldOpen is a <details> the page draws open.
var dyFoldOpen = regexp.MustCompile(`<details[^>]*\sopen[\s=>]`)

// dyWorked reports whether a fixture day's page lays work out (not a quiet
// day, a first run or a day still to come).
func dyWorked(d dyDay) bool {
	return !d.data.Future && d.data.Character.Word != diary.WordQuiet
}

// The work comes first: on every day with work the threads follow the date
// block with one line between them, the line carries the tiles' four figures
// and holds the tiles and the rhythm closed, and no fold is drawn open (the
// live refresh keeps an open one open, and would reopen one drawn open).
func TestDiary_TheDayOpensWithTheWork(t *testing.T) {
	_, mux, fx := dySeeded(t, config.Features{Diary: true, Research: true})
	worked, rhythms := 0, 0
	for _, d := range dyAllDays(t, mux, fx) {
		key := d.day.Date.Format("2006-01-02")
		main := dyMain(t, d.page)
		require.NotRegexp(t, dyFoldOpen, main, "%s: every fold starts closed", key)
		require.NotContains(t, main, `class="dy-note"`, "%s: no footnote box above the work", key)
		if !dyWorked(d) {
			require.NotContains(t, main, `id="dy-took"`, "%s: a day with no work has no line of figures", key)
			continue
		}
		worked++
		head, took := strings.Index(main, `<p class="dy-headline">`), strings.Index(main, `<details class="dy-took" id="dy-took">`)
		cols, work := strings.Index(main, `<div class="dy-cols" data-rows>`), strings.Index(main, `<header class="kit-head is-inset is-title"><h2>What was worked on</h2></header>`)
		usage := strings.Index(main, `id="diary-usage"`)
		require.Positive(t, head, key)
		require.Greater(t, took, head, "%s: the line of figures follows the headline", key)
		require.Greater(t, cols, took, key)
		require.Greater(t, work, cols, "%s: the work follows the line", key)
		require.Greater(t, usage, work, "%s: the usage panel follows the work in the document", key)
		require.Regexp(t, `</header>\s*<details class="dy-took" id="dy-took">`, main, "%s: nothing between the date block and the line", key)

		// What the line holds: the tiles and the rhythm, and nothing else of
		// the day. The work starts right where the line ends.
		fold := main[took:cols]
		require.Equal(t, 1, strings.Count(fold, `<details`), "%s: the line is one disclosure", key)
		require.Regexp(t, `</details>\s*$`, fold, "%s: the work starts where the line ends", key)
		require.Contains(t, fold, `class="ov2-vitals dy-tiles"`, key)
		require.NotContains(t, main[:took]+main[cols:], `class="ov2-vitals dy-tiles"`, "%s: the tiles are behind the line only", key)
		if strings.Contains(main, `id="diary-rhythm"`) {
			rhythms++
			require.Contains(t, fold, `id="diary-rhythm"`, "%s: the rhythm is behind the line", key)
		}
		require.NotContains(t, fold, `class="dy-card`, key)

		// Its summary says the tiles' four figures.
		summary := fold[:strings.Index(fold, `</summary>`)]
		f := d.data.Facts
		busy := busyFigure(f.Busy)
		if f.Busy == 0 && f.Approximate {
			busy = "n/a"
		}
		for _, fig := range []string{
			`<strong>` + busy + `</strong> busy time`,
			`<strong>` + compactNum(f.Tokens) + `</strong> model tokens`,
			`<strong>` + strconv.Itoa(f.TasksClosed) + `</strong> ` + map[bool]string{true: "task closed", false: "tasks closed"}[f.TasksClosed == 1],
			`<strong>` + strconv.Itoa(f.Kept) + `</strong> kept`,
		} {
			require.Contains(t, summary, fig, key)
		}
		if f.Unreported > 0 {
			require.Contains(t, summary, `<em class="dy-unrep">(`+strconv.Itoa(f.Unreported)+` unreported)</em>`, key)
		}
		require.NotContains(t, summary, "usual day", "%s: the comparison is the tiles'", key)
	}
	require.Greater(t, worked, 10)
	require.Positive(t, rhythms)
}

// A thread's card shows its busiest sessions and keeps the rest behind "Show
// all N": three of more than four, in the day model's order, and a flagged
// one whatever its place.
func TestDiary_AThreadShowsItsBusiestSessions(t *testing.T) {
	rows := func(n int, flagged ...int) []dySession {
		out := make([]dySession, n)
		for i := range out {
			out[i].ID = "s" + strconv.Itoa(i)
		}
		for _, i := range flagged {
			out[i].Flag = template.HTML("<span>flag</span>")
		}
		return out
	}
	ids := func(rows []dySession) string {
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	head, rest := topSessions(rows(dyTopSessions + dyTopSlack))
	require.Len(t, head, 4, "a fold that hid one session would cost a row itself")
	require.Empty(t, rest)
	head, rest = topSessions(rows(5))
	require.Equal(t, "s0 s1 s2", ids(head))
	require.Equal(t, "s3 s4", ids(rest))
	head, rest = topSessions(rows(7, 5))
	require.Equal(t, "s0 s1 s2 s5", ids(head), "a flagged session stays on the card")
	require.Equal(t, "s3 s4 s6", ids(rest))

	// Rendered: seven sessions in one project's thread.
	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	day := dyMidnight(time.Now()).AddDate(0, 0, -1)
	want := make([]string, 7) // busiest first
	for i := range want {
		want[i] = fmt.Sprintf("01KSESS00000000000000000%02d", i+1)
		dyWorkedSession(t, db, want[i], "cc/worker-"+strconv.Itoa(i+1), "", "claude-opus-5-5", day.Add(9*time.Hour), 80-10*i, 8_000)
	}
	_, data := dyAnswer(t, mux, dyDayPath(day))
	require.Len(t, data.Spotlight, 1)
	th := data.Spotlight[0]
	require.Len(t, th.Sessions, 7)
	for i, sd := range th.Sessions {
		require.Equal(t, want[i], sd.Session.ID, "the day model orders a thread's sessions by busy time")
	}
	main := dyMain(t, dyPage(t, mux, dyDayPath(day)))
	card := main[strings.Index(main, `<article class="dy-card" data-row tabindex="-1" id="`+dyElementID(th.Key)+`">`):]
	card = card[:strings.Index(card, `</article>`)]
	foldID := dyElementID(th.Key) + "-all-" + day.Format("2006-01-02")
	at := strings.Index(card, `<details class="dy-fold dy-fold-sessions" id="`+foldID+`">`)
	require.Positive(t, at, "the rest is behind a fold whose id names the thread and the day")
	shown, folded := card[:at], card[at:strings.Index(card, `</details>`)]
	require.Equal(t, 3, strings.Count(shown, `<li class="dy-sess" `))
	require.Equal(t, 4, strings.Count(folded, `<li class="dy-sess" `))
	for i, id := range want {
		row := `<li class="dy-sess" data-row tabindex="-1" id="` + dyElementID(th.Key) + `-` + id + `">`
		if i < 3 {
			require.Contains(t, shown, row)
		} else {
			require.Contains(t, folded, row)
		}
	}
	require.Contains(t, folded, `<span class="dy-fold-closed">Show all 7 sessions</span><span class="dy-fold-open">Show fewer</span>`+
		`<span class="dy-fold-note">4 more, by busy time</span></summary>`)
	require.Contains(t, card, plural(7, "session", "sessions"), "the card's own count is every session, folded or not")
	require.Nil(t, th.Now)
	require.NotContains(t, card, `class="dy-card-next"`, "a project thread has no plan to go on to")
}

// A long list shows its first rows and keeps the rest behind a fold: Kept and
// Moments on a busy day, with the fold's line saying what it holds; a list
// within the slack shows whole.
func TestDiary_LongListsShowTheirHead(t *testing.T) {
	ints := func(n int) []int { return make([]int, n) }
	whole := folded(ints(dyFoldAfter+dyFoldSlack), "x", "2026-12-22", "rows", nil)
	require.Len(t, whole.Head, 10)
	require.Nil(t, whole.Fold)
	require.Empty(t, whole.Rest)
	long := folded(ints(11), dyPartKept, "2026-12-22", "kept items", nil)
	require.Len(t, long.Head, dyFoldAfter)
	require.Len(t, long.Rest, 3)
	require.Equal(t, &dyFold{ID: "dy-kept-all-2026-12-22", All: "Show all 11 kept items", Note: "3 more"}, long.Fold)
	rest := []dyMoment{{Kind: dyMomentCommit}, {Kind: dyMomentCommit}}
	for range 12 {
		rest = append(rest, dyMoment{Kind: dyMomentMishap})
	}
	require.Equal(t, "14 more: 2 commits and 12 mishaps", momentsNote(rest), "a mishap under the fold is announced on its line")
	require.Equal(t, "3 more: 1 plan shipped, 1 flag, and 1 mishap", momentsNote(
		[]dyMoment{{Kind: dyMomentShipped}, {Kind: dyMomentFlag}, {Kind: dyMomentMishap}}))

	// Rendered: a day that kept twelve memories and reported eleven mishaps.
	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	ctx := context.Background()
	noon := dyMidnight(time.Now()).AddDate(0, 0, -1).Add(12 * time.Hour)
	key := noon.Format("2006-01-02")
	sess := mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: sess, Name: "cc/busy-writer", ProjectSlug: "demo", Status: core.SessionCompleted,
		Ambient: true, CreatedAt: noon.UTC(), UpdatedAt: noon.Add(time.Hour).UTC(),
	}))
	rec := events.NewRecorder(db)
	for i := range 12 {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventMemoryWritten, SessionID: sess, ProjectSlug: "demo",
			ItemID: fmt.Sprintf("01KMEM000000000000000000%02d", i+1), TS: noon.Add(time.Duration(i) * time.Minute).UTC(),
			Payload: map[string]any{"name": "kept-" + strconv.Itoa(i+1)}})
		require.NoError(t, err)
	}
	for i := range 11 {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, SessionID: sess, ProjectSlug: "demo",
			TS:      noon.Add(time.Duration(20+i) * time.Minute).UTC(),
			Payload: map[string]any{"description": "shell-trap: mishap " + strconv.Itoa(i+1), "type": "shell-trap"}})
		require.NoError(t, err)
	}
	_, data := dyAnswer(t, mux, "/console/diary?day="+key)
	require.Len(t, data.Kept.Memories, 12)
	require.Len(t, data.Moments.Mishaps, 11)
	main := dyMain(t, dyPage(t, mux, "/console/diary?day="+key))
	require.NotRegexp(t, dyFoldOpen, main)

	panel := func(open string) (shown, folded string) {
		t.Helper()
		at := strings.Index(main, open)
		require.Positive(t, at, open)
		p := main[at:]
		p = p[:strings.Index(p, `</section>`)]
		fold := strings.Index(p, `<details class="dy-fold" id="`)
		require.Positive(t, fold, "%s folds", open)
		return p[:fold], p[fold:]
	}
	shown, under := panel(`id="diary-kept"`)
	require.Equal(t, 8, strings.Count(shown, `<li data-row tabindex="-1" id="dy-kept-`))
	require.Equal(t, 4, strings.Count(under, `<li data-row tabindex="-1" id="dy-kept-`))
	require.Contains(t, under, `<details class="dy-fold" id="dy-kept-all-`+key+`">`)
	require.Contains(t, under, `<span class="dy-fold-closed">Show all 12 kept items</span>`)
	require.Contains(t, under, `<span class="dy-fold-note">4 more</span>`)
	require.Contains(t, shown, "12 memories", "the panel's own count is every item, folded or not")

	shown, under = panel(`class="dy-panel dy-moments"`)
	require.Equal(t, 8, strings.Count(shown, `<li class="is-mishap" data-row tabindex="-1" id="dy-m-`))
	require.Equal(t, 3, strings.Count(under, `<li class="is-mishap" data-row tabindex="-1" id="dy-m-`))
	require.Contains(t, under, `<details class="dy-fold" id="dy-moments-all-`+key+`">`)
	require.Contains(t, under, `<span class="dy-fold-closed">Show all 11 moments</span>`)
	require.Contains(t, under, `<span class="dy-fold-note">3 more: 3 mishaps</span>`)

	// The tile's count is the whole day's, whatever the panel shows first.
	require.Contains(t, main, `<strong>12</strong> kept`)
}

// Every row a fold moves carries an id of its own, so the live refresh's
// morph moves a row instead of rewriting the ones after it: a session's line,
// a task closed, an item kept, a moment. No id is drawn twice on a day.
func TestDiary_RowIDsAreUnique(t *testing.T) {
	_, mux, fx := dySeeded(t, config.Features{Diary: true, Research: true})
	idRe := regexp.MustCompile(`\sid="(dy-[^"]+)"`)
	itemsRe := regexp.MustCompile(`(?s)<ul class="dy-items">.*?</ul>`)
	rows := 0
	for _, d := range dyAllDays(t, mux, fx) {
		main := dyMain(t, d.page)
		seen := map[string]bool{}
		for _, m := range idRe.FindAllStringSubmatch(main, -1) {
			require.False(t, seen[m[1]], "%s: id %q is drawn twice", d.data.Day, m[1])
			seen[m[1]] = true
		}
		require.NotContains(t, main, `<li class="dy-sess">`, "%s: a session's line with no id", d.data.Day)
		for _, list := range itemsRe.FindAllString(main, -1) {
			n := strings.Count(list, `<li>`) + strings.Count(list, `<li `)
			require.Equal(t, n, strings.Count(list, `<li data-row tabindex="-1" id="dy-`)+strings.Count(list, `<li class="is-`),
				"%s: every row of a usage panel list carries its id", d.data.Day)
			rows += n
		}
	}
	require.Greater(t, rows, 40)
}

// The sessions with no token record are a count in the usage panel, with
// their names behind a disclosure: no list of ids above the work.
func TestDiary_UnreportedSessionsAreACountWithTheNamesBehindIt(t *testing.T) {
	_, mux, fx := dySeeded(t, config.Features{Diary: true})
	found := false
	for _, d := range dyAllDays(t, mux, fx) {
		main := dyMain(t, d.page)
		require.NotContains(t, main, "no token record yet:", "%s: the names are never listed in the line", d.data.Day)
		n := len(d.data.Usage.Unreported)
		if n == 0 || !dyWorked(d) {
			require.NotContains(t, main, `class="dy-fold dy-unreported"`, d.data.Day)
			continue
		}
		at := strings.Index(main, `<details class="dy-fold dy-unreported" id="dy-unreported-`+d.data.Day+`">`)
		require.Greater(t, at, strings.Index(main, `id="diary-usage"`), "%s: it sits in the usage panel", d.data.Day)
		fold := main[at:]
		fold = fold[:strings.Index(fold, `</details>`)]
		say := map[bool]string{true: "session has", false: "sessions have"}[n == 1]
		require.Contains(t, fold, `<span>`+strconv.Itoa(n)+` `+say+` no token record yet</span></summary>`, d.data.Day)
		require.Contains(t, fold, "A live session reports as it works, or when it ends.")
		require.Equal(t, n, strings.Count(fold, `<li>`), "%s: one name each", d.data.Day)
		for _, ref := range d.data.Usage.Unreported {
			require.Contains(t, fold, `<li><a href="`+ref.Href+`" data-peek>`, "%s: each links to its session", d.data.Day)
			if ref.ID == fx.Links.UnreportedSession {
				found = true
			}
		}
		// Above the work, the day says only how many.
		require.NotContains(t, main[:strings.Index(main, `<div class="dy-cols" data-rows>`)], `href="/console/sessions/`,
			"%s: no session is linked above the work", d.data.Day)
	}
	require.True(t, found, "the fixture's session from a client without hooks is behind the disclosure")
}

// A plan thread ends with where its plan stands now, linked as its title is:
// the plan's page when it has one in that project, else the project's Plans &
// tasks tab, else text. The link is the plan Ref's own href, never a second
// address, and its words are the ones the plan's own page says of it.
func TestDiary_APlanThreadEndsWithWhereThePlanStandsNow(t *testing.T) {
	now := &diary.Standing{Closed: 1, Total: 3, InProgress: 1, Open: 1}
	plan := func(ref diary.Ref) diary.Thread {
		ref.Kind, ref.ID, ref.Title, ref.Resolved = diary.RefPlan, "rollout", "rollout", true
		return diary.Thread{Kind: diary.ThreadPlan, Plan: &ref, Now: now}
	}
	const line = "1 step can start now. 1 more is in hand."
	require.Equal(t, `<a class="dy-next-link" href="/console/plans/rollout?project=example-ops" data-peek title="The plan as it stands now">`+line+`</a>`,
		string(threadNext(plan(diary.Ref{Project: "example-ops", HasPage: true, Href: "/console/plans/rollout?project=example-ops"}), line)))
	require.Equal(t, `<a class="dy-next-link" href="/console/projects/example-ops?tab=tasks" title="Plans &amp; tasks in example-ops">`+line+`</a>`,
		string(threadNext(plan(diary.Ref{Project: "example-ops", Href: "/console/projects/example-ops?tab=tasks"}), line)),
		"a task-only plan goes on to its project's Plans & tasks tab")
	require.Equal(t, `<span class="dy-next-link dy-text" title="A plan in the global scope, with no page of its own">`+line+`</span>`,
		string(threadNext(plan(diary.Ref{}), line)), "a plan with no page to offer is text, never a guessed link")
	require.Empty(t, threadNext(diary.Thread{Kind: diary.ThreadProject}, line))
	noSteps := plan(diary.Ref{Project: "example-ops", HasPage: true, Href: "/console/plans/rollout?project=example-ops"})
	noSteps.Now = nil
	require.Empty(t, threadNext(noSteps, line), "a plan with no step to count says nothing")

	_, mux, fx := dySeeded(t, config.Features{Diary: true})
	var pages, tabs, projects int
	for _, d := range dyAllDays(t, mux, fx) {
		main := dyMain(t, d.page)
		for _, th := range dyThreads(d.data.Entry) {
			if th.Kind == diary.ThreadPlan && th.Progress != nil {
				require.NotNil(t, th.Now, "%s %s: a plan with steps carries its standing", d.data.Day, th.Key)
				require.Equal(t, th.Now.Total, th.Now.Closed+th.Now.InProgress+th.Now.Open)
			}
		}
		for _, th := range d.data.Spotlight {
			at := strings.Index(main, `" id="`+dyElementID(th.Key)+`">`)
			require.Positive(t, at, "%s %s: the thread's card", d.data.Day, th.Key)
			card := main[at:]
			card = card[:strings.Index(card, `</article>`)]
			if th.Now == nil {
				require.NotContains(t, card, `class="dy-card-next"`, "%s %s", d.data.Day, th.Key)
				if th.Kind == diary.ThreadProject {
					projects++
				}
				continue
			}
			require.NotNil(t, th.Plan)
			var page planDetailData
			getJSON(t, mux, "/console/plans/"+th.Plan.ID+"?project="+th.Plan.Project, &page)
			require.NotEmpty(t, page.Answer, "%s %s", d.data.Day, th.Key)
			want := string(refLinkAs(*th.Plan, "dy-next-link", page.Answer, "The plan as it stands now"))
			require.Contains(t, card, `<p class="dy-card-next">`, "%s %s", d.data.Day, th.Key)
			require.Contains(t, card, `<span>Now: `+want+`</span></p>`, "%s %s", d.data.Day, th.Key)
			// The closing line is the card's last: the thread ends with it.
			require.Regexp(t, `<span>Now: [^\n]*</span></p>\s*</footer>\s*$`, card, "%s %s", d.data.Day, th.Key)
			switch {
			case th.Plan.HasPage:
				require.Contains(t, want, `href="`+th.Plan.Href+`" data-peek`)
				require.True(t, strings.HasPrefix(th.Plan.Href, "/console/plans/"))
				pages++
			case th.Plan.Href != "":
				require.Contains(t, want, `href="/console/projects/`+th.Project+`?tab=tasks"`)
				tabs++
			}
		}
	}
	require.Positive(t, pages, "a plan thread with a page of its own")
	require.Positive(t, tabs, "a task-only plan's thread")
	require.Positive(t, projects, "project threads, which carry no closing line")
}

// The plan-token rule holds on the reworked page: a task's line carries no
// token figure, a plan thread's closing line counts steps only, and nothing
// on a day is priced.
func TestDiary_NoTokensPerTaskAndNoPrices(t *testing.T) {
	_, mux, fx := dySeeded(t, config.Features{Diary: true, Research: true})
	moveRe := regexp.MustCompile(`(?s)<li class="dy-move">.*?</li>`)
	nextRe := regexp.MustCompile(`(?s)<p class="dy-card-next">.*?</p>`)
	// A token figure: a number, then "tok", "tokens" or "model tokens" (a
	// task's title may say the word).
	tokenRe := regexp.MustCompile(`(?i)\d[\d.,]*[kmb]?\s+(model\s+)?tok(ens)?\b`)
	moves, nexts := 0, 0
	for _, d := range dyAllDays(t, mux, fx) {
		main := dyMain(t, d.page)
		for _, li := range moveRe.FindAllString(main, -1) {
			moves++
			require.NotRegexp(t, tokenRe, li, "%s: a task's line carries no token figure", d.data.Day)
		}
		for _, p := range nextRe.FindAllString(main, -1) {
			nexts++
			require.NotRegexp(t, tokenRe, p, "%s: the closing line counts steps", d.data.Day)
		}
		require.NotRegexp(t, `[$€£]\s?\d`, main, "%s: the Diary shows no cost", d.data.Day)
	}
	require.Positive(t, moves)
	require.Positive(t, nexts)
}

// A rest too long for the page is no part of it: the fold says where to read
// it, and that part of the day answers the rows the page left out. The usage
// panel draws a bar for its busiest projects and says what the others came to.
func TestDiary_ALongRestIsReadWhenItsFoldOpens(t *testing.T) {
	short := folded(make([]int, dyFoldAfter+dyFoldInline), dyPartKept, "2026-12-22", "kept items", nil)
	require.Empty(t, short.Fold.Href, "the page carries a rest of this many")
	long := folded(make([]int, dyFoldAfter+dyFoldInline+1), dyPartKept, "2026-12-22", "kept items", nil)
	require.Equal(t, "/console/diary?day=2026-12-22&part=kept", long.Fold.Href)

	db, mux := newConsoleFeatures(t, config.Features{Diary: true})
	noon := dyMidnight(time.Now()).AddDate(0, 0, -1).Add(12 * time.Hour)
	day := noon.Format("2006-01-02")
	sess := mustID(t)
	require.NoError(t, store.CreateSession(context.Background(), db, core.Session{ID: sess, Name: "cc/busy-writer", ProjectSlug: "demo",
		Status: core.SessionCompleted, Ambient: true, CreatedAt: noon.UTC(), UpdatedAt: noon.Add(time.Hour).UTC()}))
	rec := events.NewRecorder(db)
	for i := range 60 {
		_, err := rec.Record(context.Background(), core.Event{Kind: core.EventMemoryWritten, SessionID: sess, ProjectSlug: "demo",
			ItemID: fmt.Sprintf("01KMEM000000000000000000%02d", i), TS: noon.Add(time.Duration(i) * time.Minute).UTC(),
			Payload: map[string]any{"name": fmt.Sprintf("kept-%02d", i)}})
		require.NoError(t, err)
	}
	page := itPart(t, getHTMLBody(t, mux, "/console/diary?day="+day), `id="diary-kept"`, "</section>")
	require.Contains(t, page, `<details class="dy-fold" id="dy-kept-all-`+day+`" data-fetched="/console/diary?day=`+day+`&amp;part=kept">`)
	require.Equal(t, dyFoldAfter, strings.Count(page, "<li "), "the page carries the first rows alone")
	rows := getHTMLBody(t, mux, "/console/diary?day="+day+"&part=kept")
	require.True(t, strings.HasPrefix(rows, `<ul class="dy-items">`), "the rows alone")
	require.Equal(t, 60-dyFoldAfter, strings.Count(rows, "<li "))
	require.Equal(t, http.StatusBadRequest, getPeek(t, mux, "/console/diary?part=other").Code)

	rank := rankSpec{Unit: unitMinutes, Rows: []rankRow{{Name: "nothing"}}}
	for i := range 20 {
		rank.Rows = append(rank.Rows, rankRow{Name: fmt.Sprintf("p%02d", i), Value: int64(100 - i)})
	}
	bars, more := rankedHead(rank)
	require.Equal(t, dyRankTop, strings.Count(string(bars), `<li class="chart-rank-row"`))
	require.Equal(t, "8 more projects, 11h 16m together", more)
	rank.Rows = rank.Rows[:14]
	bars, more = rankedHead(rank)
	require.Equal(t, 13, strings.Count(string(bars), `<li class="chart-rank-row"`), "within the slack every project shows; one with nothing measured does not")
	require.Empty(t, more)
}
