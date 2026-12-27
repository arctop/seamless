package console

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

// Home with no item open: the owner's briefing (plan:console-next I3;
// inbox_brief.go).

var (
	hbPaneRe    = regexp.MustCompile(`(?s)<article class="reader-sheet home-sheet home-brief" id="home-brief" data-home-brief="([^"]+)".*?</article>`)
	hbTitleRe   = regexp.MustCompile(`(?s)<h2 class="reader-title" id="home-brief-title" tabindex="-1">(.*?)</h2>`)
	hbNoteRe    = regexp.MustCompile(`(?s)<p class="home-brief-note">(.*?)</p>`)
	hbSayRe     = regexp.MustCompile(`(?s)<li class="home-say" id="([^"]+)" data-says="([^"]+)">.*?<p>(.*?)</p></li>`)
	hbPlanRe    = regexp.MustCompile(`(?s)<li class="home-plan" id="(h[mb]-[^"]+)" data-row tabindex="-1"(?: data-href="([^"]+)")?[^>]*>(.*?)</li>`)
	hbWaitRe    = regexp.MustCompile(`(?s)<li class="home-wait" id="([^"]+)" data-row tabindex="-1" data-href="([^"]+)">(.*?)</li>`)
	hbWaitsMore = regexp.MustCompile(`(?s)<p class="home-more" id="hb-waits-more">(.*?)</p>`)
	hbReadyRe   = regexp.MustCompile(`(?s)<li class="home-ready-row" id="hb-rd-([^"]+)" data-row tabindex="-1" data-work-row>(.*?)</li>`)
	hbReadyMore = regexp.MustCompile(`<p class="home-more">\+(\d+) more can start &middot; <a href="([^"]+)">`)
	hbYesterday = regexp.MustCompile(`(?s)<section class="home-yesterday" id="home-yesterday"[^>]*>(.*?)</section>`)
	hbHrefRe    = regexp.MustCompile(`href="([^"]+)"`)
	hbTagRe     = regexp.MustCompile(`<[^>]*>`)
)

// hbWords is markup as the words a reader sees.
func hbWords(markup string) string {
	return strings.Join(strings.Fields(html.UnescapeString(hbTagRe.ReplaceAllString(markup, ""))), " ")
}

// hbRowWords is a row's markup as its words, one part after another.
func hbRowWords(markup string) string {
	return strings.Join(strings.Fields(html.UnescapeString(hbTagRe.ReplaceAllString(markup, " "))), " ")
}

// hbSaid is one line of the pane: its words, what it is about and where its
// one link leads.
type hbSaid struct{ ID, About, Text, Href string }

// hbRow is one row the pane draws: a plan that moved or stalled, or a thing
// that waits, with its words and where it leads.
type hbRow struct{ ID, Text, Href string }

// hbRead is the briefing a page draws: the plans that moved (Home's rows),
// what has waited longest, the plans that stalled, and the lines (Says).
type hbRead struct {
	Pane, Span, Title, Note string
	Moved, Waits, Stalled   []hbRow
	WaitsMore               string
	Says                    []hbSaid
	Ready                   []string
}

func (b hbRead) texts() []string {
	out := []string{}
	for _, s := range b.Says {
		out = append(out, s.Text)
	}
	return out
}

func hbOf(t *testing.T, page string) hbRead {
	t.Helper()
	m := hbPaneRe.FindStringSubmatch(page)
	require.NotNil(t, m, "the pane is the briefing")
	b := hbRead{Pane: m[0], Span: m[1]}
	title := hbTitleRe.FindStringSubmatch(b.Pane)
	require.NotNil(t, title)
	b.Title = hbWords(title[1])
	if note := hbNoteRe.FindStringSubmatch(b.Pane); note != nil {
		b.Note = hbWords(note[1])
	}
	for _, s := range hbSayRe.FindAllStringSubmatch(b.Pane, -1) {
		hrefs := hbHrefRe.FindAllStringSubmatch(s[3], -1)
		require.LessOrEqual(t, len(hrefs), 1, "one link a sentence: %s", s[3])
		said := hbSaid{ID: s[1], About: s[2], Text: hbWords(s[3])}
		if len(hrefs) == 1 {
			said.Href = html.UnescapeString(hrefs[0][1])
		}
		b.Says = append(b.Says, said)
	}
	require.LessOrEqual(t, len(b.Says), diary.BriefingMax)
	for _, m := range hbPlanRe.FindAllStringSubmatch(b.Pane, -1) {
		row := hbRow{ID: m[1], Text: hbRowWords(m[3]), Href: html.UnescapeString(m[2])}
		if strings.HasPrefix(row.ID, "hb-s-") {
			b.Stalled = append(b.Stalled, row)
		} else {
			b.Moved = append(b.Moved, row)
		}
	}
	for _, m := range hbWaitRe.FindAllStringSubmatch(b.Pane, -1) {
		b.Waits = append(b.Waits, hbRow{ID: m[1], Text: hbRowWords(m[3]), Href: html.UnescapeString(m[2])})
	}
	// A list never folds one row alone (few).
	require.LessOrEqual(t, len(b.Moved), homeBriefMoved+1)
	require.LessOrEqual(t, len(b.Waits), homeBriefWaits+1)
	require.LessOrEqual(t, len(b.Stalled), homeBriefStalled+1)
	if more := hbWaitsMore.FindStringSubmatch(b.Pane); more != nil {
		b.WaitsMore = hbWords(more[1])
	}
	for _, r := range hbReadyRe.FindAllStringSubmatch(b.Pane, -1) {
		b.Ready = append(b.Ready, r[1])
		require.Contains(t, r[2], `href="/console/tasks/`+r[1]+`"`)
		require.Contains(t, r[2], `data-copy="`+r[1]+`"`, "each task that can start carries the chip that copies its id")
	}
	return b
}

// Home opens on the briefing with no row selected and nothing pinned: a row
// opens by its own address, where the briefing is one link away, and the pane
// alone answers an in-place swap back to it.
func TestHomeBrief_IsWhatHomeOpensOn(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	page := sbPage(t, c.mux, homeItemsPath)
	for _, r := range hmRows(t, page) {
		require.False(t, r.Selected, r.ID)
	}
	require.NotContains(t, page, "data-auto-url", "no item is chosen for the owner, so none is pinned")
	require.NotContains(t, page, "data-home-item")
	rest := regexp.MustCompile(`<a class="home-rest" id="home-rest" href="([^"]+)" data-lib-rest data-title="The queue"( aria-current="page")?>`)
	m := rest.FindStringSubmatch(page)
	require.NotNil(t, m)
	require.Equal(t, homeItemsPath, m[1])
	require.NotEmpty(t, m[2], "the briefing is where the owner is")

	b := hbOf(t, page)
	require.Equal(t, []string{
		"No plan and no task moved: 1 session started, 1 proposal raised, 1 mishap reported.",
		"1 agent works now, on a plan; 2 tasks in progress have nobody on them.",
	}, b.texts())
	// What waits is drawn, the longest wait first, and each row opens here.
	require.Len(t, b.Waits, homeBriefWaits+1, "four wait: a list never folds one row alone")
	require.Equal(t, homeItemHref(needs.ItemID(needs.Gates, s.gateID)), b.Waits[0].Href, "what waited longest opens in this pane")
	require.Regexp(t, `^Sign the vendor renewal Gate · example-ops.* 2h$`, b.Waits[0].Text)
	require.Empty(t, b.WaitsMore)
	require.Empty(t, b.Moved, "no plan moved")
	// A JSON caller reads the same facts as sentences, as before.
	var answer homeData
	getJSON(t, c.mux, homeItemsPath, &answer)
	require.NotNil(t, answer.Brief)
	var told []string
	for _, said := range answer.Brief.Says {
		told = append(told, said.About)
	}
	require.Equal(t, []string{diary.SaysWaits, diary.SaysWaits, diary.SaysOther, diary.SaysAgents}, told)
	require.Equal(t, planHref("example-ops", "rate-limits"), answer.Brief.Says[0].Pieces[0].Href)

	// The same pane, alone.
	alone := sbPage(t, c.mux, homeItemsPath+"?reader=1")
	require.NotContains(t, alone, "<html")
	require.Equal(t, b.texts(), hbOf(t, alone).texts())

	// On an item the briefing is a link, and not there.
	page = sbPage(t, c.mux, homeItemHref(needs.ItemID(needs.Gates, s.gateID)))
	require.NotRegexp(t, hbPaneRe, page)
	m = rest.FindStringSubmatch(page)
	require.NotNil(t, m)
	require.Empty(t, m[2])
	require.True(t, hmRowOf(t, hmRows(t, page), needs.ItemID(needs.Gates, s.gateID)).Selected)
}

// After the last decision the briefing is what is left, and an item that no
// longer waits leads back to it when nothing else does.
func TestHomeBrief_IsWhatTheLastDecisionLeaves(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	id := hmGate(t, c, "The only question", "answer it", "", time.Now().UTC().Add(-time.Hour))
	item := homeItemHref(needs.ItemID(needs.Gates, id))
	f := hmFormTo(t, sbPage(t, c.mux, item), "/console/tasks/"+id+"/gate/clear")
	path, notice, errMsg := hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.NotEmpty(t, notice)
	require.Equal(t, homeItemsPath, path)
	page := sbPage(t, c.mux, path)
	require.Empty(t, hbOf(t, page).Waits)
	require.Contains(t, page, `<p class="rail-none" id="hq-none">Nothing waits on you.</p>`)
	require.Contains(t, page, "Recently decided")

	gone := sbPage(t, c.mux, item)
	require.Contains(t, gone, "data-home-gone")
	require.Contains(t, gone, `href="`+homeItemsPath+`" data-lib-rest data-reader-key="a"`)
	require.Contains(t, gone, "Back to the briefing")
}

// With the Diary off the sentences are all there and no usage figure is; a
// plan is named by its slug and leads to its page.
func TestHomeBrief_TellsWithTheDiaryOff(t *testing.T) {
	db, mux := newConsole(t)
	f := snSeed(t, db)
	page := getHTMLBody(t, mux, homeItemsPath)
	b := hbOf(t, page)
	require.Equal(t, spanCaughtUp, b.Span)
	require.Equal(t, "Since you caught up 2h ago", b.Title)
	require.Empty(t, b.Note)
	require.Equal(t, []string{
		"Outside a plan: Rotate the staging key was claimed.",
		"No agent works now; 2 tasks in progress have nobody on them.",
	}, b.texts())
	// The plan that moved is a row of Home's: the steps the span closed, where
	// it stands, and what else its steps did.
	require.Len(t, b.Moved, 1)
	require.Equal(t, "rollout example-ops +1 1 of 3 1 claimed · latest: Benchmark the replay", b.Moved[0].Text)
	require.Equal(t, planHref("example-ops", "rollout"), b.Moved[0].Href)
	require.Contains(t, b.Pane, `<a class="home-plan-t" href="`+html.EscapeString(planHref("example-ops", "rollout"))+`">rollout</a>`)
	require.ElementsMatch(t, []string{f.still, f.quiet, f.looseStill}, b.Ready)
	require.NotContains(t, page, "home-yesterday")
	require.NotRegexp(t, `(?i)token|busy time|/console/diary`, b.Pane, "a usage figure is the Diary's, behind its switch")
}

// With the Diary on, yesterday's four figures are that day's own line in the
// Diary, and the line leads to that day.
func TestHomeBrief_YesterdayIsTheDiarysLine(t *testing.T) {
	db, mux, _ := dySeeded(t, config.Features{Diary: true})
	day := dyMidnight(time.Now()).AddDate(0, 0, -1)
	// The fixture's weekends have no work, so on a Sunday and a Monday
	// yesterday has no figures: this session gives it some on every weekday.
	dyWorkedSession(t, db, "01KSESS0000000000000000021", "cc/yesterday", "", "claude-opus-5-5", day.Add(9*time.Hour), 40, 40_000)
	page := dyPage(t, mux, homeItemsPath)
	m := hbYesterday.FindStringSubmatch(page)
	require.NotNil(t, m)
	href := hbHrefRe.FindStringSubmatch(m[1])
	require.NotNil(t, href)
	theDay := dyPage(t, mux, html.UnescapeString(href[1]))
	require.Contains(t, theDay, `id="dy-took"`)
	_, answer := dyAnswer(t, mux, html.UnescapeString(href[1]))
	require.Equal(t, day.Format("2006-01-02"), answer.Day, "the link is yesterday's")
	figs := regexp.MustCompile(`(?s)<span class="dy-took-figs">(.*?)</span>\s*<span class="dy-took-more">`).FindStringSubmatch(theDay)
	require.NotNil(t, figs)
	var want, got []string
	for _, part := range strings.Split(figs[1], `<span class="dy-took-fig"`)[1:] {
		want = append(want, hbWords(`<span `+part))
	}
	for _, part := range strings.Split(m[1], `<span class="home-figure"`)[1:] {
		got = append(got, hbWords(`<span `+part))
	}
	require.Len(t, want, 4)
	require.Equal(t, want, got)
	require.Contains(t, hbWords(m[1]), "Yesterday, "+day.Format("Mon Jan 2"))
	require.NotNil(t, hbOf(t, page).Says, "and the sentences are there with it")
}

// The title says which span is told: since the stamp, by its length once it
// is long, and the last day when there is no stamp to count from, never a
// span the console did not read. Each kind has its quiet words.
func TestHomeBrief_TheSpan(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name               string
		stamp              time.Duration // 0 for none
		moved              time.Duration // how long ago the one step moved
		span, title, quiet string
		note               string
	}{
		{"no stamp", 0, 2 * time.Hour, spanNever, "The last 24 hours", "Nothing changed in the last 24 hours",
			"Press Caught up once you have read this: from then on it tells what changed since."},
		{"since the stamp", 9 * time.Hour, 2 * time.Hour, spanCaughtUp, "Since you caught up 9h ago", "Nothing changed since you caught up 9h ago", ""},
		{"two weeks are still since", 14 * 24 * time.Hour, 2 * time.Hour, spanCaughtUp, "Since you caught up 14d ago", "Nothing changed since you caught up 14d ago", ""},
		{"longer is named by its length", 40 * 24 * time.Hour, 30 * 24 * time.Hour, spanLong, "The last 40 days", "Nothing changed in the last 40 days",
			"You last caught up on DATE, and this tells everything since."},
		{"past what the console counts", 130 * 24 * time.Hour, 2 * time.Hour, spanTooOld, "The last 24 hours", "Nothing changed in the last 24 hours",
			"You last caught up 4mo ago, too long ago to count from. Press Caught up, and it counts from there again."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mux := newConsole(t)
			_, err := store.EnsureProject(context.Background(), db, "example-ops", "example-ops")
			require.NoError(t, err)
			step := pvbStep(t, db, "example-ops", "rollout", "The step", now.Add(-200*24*time.Hour), nil)
			note := tc.note
			if tc.stamp > 0 {
				snSetStamp(t, db, now.Add(-tc.stamp))
				note = strings.ReplaceAll(note, "DATE", now.Add(-tc.stamp).In(time.Local).Format("2006-01-02 15:04"))
			}
			b := hbOf(t, getHTMLBody(t, mux, homeItemsPath))
			require.Equal(t, tc.quiet, b.Title)
			require.Equal(t, []string{"No agent works now."}, b.texts())

			// Older than the last day, so only a span that reaches it tells it.
			snMove(t, db, step, "example-ops", now.Add(-tc.moved), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
			b = hbOf(t, getHTMLBody(t, mux, homeItemsPath))
			require.Equal(t, tc.span, b.Span)
			require.Equal(t, tc.title, b.Title)
			require.Equal(t, note, b.Note)
			require.Len(t, b.Moved, 1)
			require.Equal(t, "rollout example-ops +1 1 of 1 Shipped: its last step closed", b.Moved[0].Text)
			require.Contains(t, b.Pane, `action="/console/since"`, "Caught up is there in every state")
		})
	}
}

// Days are the owner's calendar days: yesterday and a long span's length are
// right across midnight, on both nights the clocks change and over eight
// days, whatever the hours in between.
func TestHomeBrief_DaysAreTheCalendars(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	local := time.Local
	time.Local = ny
	defer func() { time.Local = local }()
	c := ndNew(t, "advanced", ndAllOn)
	svc, err := New(Config{DB: c.db, Files: c.mgr, Events: events.NewRecorder(c.db), APIKey: testKey, Level: "advanced",
		Features: config.Features{Diary: true}})
	require.NoError(t, err)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, ny) }
	for _, tc := range []struct {
		name            string
		stamp, now      time.Time
		ago             string
		days            int
		yesterday, span string
	}{
		{"just after midnight", at(2026, 11, 18, 23, 50), at(2026, 11, 19, 0, 10), "20m ago", 1, "Wed Nov 18", spanCaughtUp},
		{"the clocks went back", at(2026, 10, 31, 23, 30), at(2026, 11, 1, 23, 40), "1d ago", 1, "Sat Oct 31", spanCaughtUp},
		{"the morning after they went back", at(2026, 11, 1, 0, 30), at(2026, 11, 2, 0, 15), "1d ago", 1, "Sun Nov 1", spanCaughtUp},
		{"the clocks went forward", at(2026, 3, 7, 23, 30), at(2026, 3, 9, 0, 15), "23h ago", 2, "Sun Mar 8", spanCaughtUp},
		{"eight days", at(2026, 11, 10, 9, 0), at(2026, 11, 18, 9, 0), "8d ago", 8, "Tue Nov 17", spanCaughtUp},
		{"fifteen days, an hour short", at(2026, 2, 28, 9, 0), at(2026, 3, 15, 8, 30), "14d ago", 15, "Sat Mar 14", spanLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, homeItemsPath, nil)
			since := svc.sinceShown(r.Context())
			since.now = tc.now
			since.stamp = func() (time.Time, bool) { return tc.stamp.UTC(), true }
			b := svc.homeBriefing(r, svc.homeQueue(r, ""), since)
			require.Equal(t, tc.span, b.Span)
			require.Equal(t, tc.ago, b.Ago)
			require.Equal(t, tc.days, b.Days)
			require.NotNil(t, b.Yesterday)
			require.Equal(t, tc.yesterday, b.Yesterday.Day)
			require.Contains(t, b.Yesterday.Href, "day="+dyMidnight(tc.now).AddDate(0, 0, -1).Format("2006-01-02"))
		})
	}
}

// A plan that stopped moving is told in the span it began to count as stalled,
// by the board's own rule, and one nobody left alone is not: a live claim on
// a step of it keeps it moving.
func TestHomeBrief_APlanThatStalled(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	last := now.Add(-planStalledAfter - 24*time.Hour) // stalled a day ago
	for _, slug := range []string{"stuck", "held"} {
		pvbStep(t, db, "example-ops", slug, "First", last, nil)
		pvbStep(t, db, "example-ops", slug, "Second", last, nil)
	}
	lease := now.Add(time.Hour)
	ndTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: "held", Title: "Third", Status: core.TaskInProgress, CreatedAt: last, UpdatedAt: last,
		ClaimedBy: opSession(t, db, "example-ops", "cc/holder"), LeaseExpiresAt: &lease})
	snSetStamp(t, db, now.Add(-48*time.Hour))
	stalled := func() []hbRow { return hbOf(t, getHTMLBody(t, mux, homeItemsPath)).Stalled }
	said := stalled()
	require.Len(t, said, 1)
	require.Equal(t, "stuck example-ops 0 of 2 Nothing has moved for 8d", said[0].Text)
	require.Equal(t, planHref("example-ops", "stuck"), said[0].Href)
	require.Contains(t, getHTMLBody(t, mux, "/console/plans"), "stalled 8d", "the board says it of the same plan")

	snSetStamp(t, db, now.Add(-12*time.Hour))
	require.Empty(t, stalled(), "it had stalled before the span: no news of it")
}

// What can start is Now's ready lane: its rows, in its order, and its count.
func TestHomeBrief_WhatCanStartIsNowsLane(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	for i := range 9 {
		opTask(t, db, "example-ops", fmt.Sprintf("Task %d", i), func(k *core.Task) {
			k.CreatedAt = now.Add(-time.Duration(i*7%9) * time.Hour)
			if i%3 == 0 {
				k.PlanSlug = "rollout"
			}
		})
	}
	var lane nowData
	getJSON(t, mux, "/console/now", &lane)
	require.Equal(t, 9, lane.ReadyTotal)
	var want []string
	for _, r := range lane.UpNext[:homeReadyShown] {
		want = append(want, r.ID)
	}
	b := hbOf(t, getHTMLBody(t, mux, homeItemsPath))
	require.Equal(t, want, b.Ready)
	require.Contains(t, b.Pane, `Can start now <span class="n">9</span>`)
	more := hbReadyMore.FindStringSubmatch(b.Pane)
	require.NotNil(t, more)
	require.Equal(t, "4", more[1])
	require.Equal(t, readyTasksHref(""), html.UnescapeString(more[2]))
	require.Contains(t, getHTMLBody(t, mux, html.UnescapeString(more[2])), b.Ready[0], "and that list has them")
}

// Levels only remove: at Basic, which offers no Now, the sentence about the
// agents leads to Sessions.
func TestHomeBrief_LinksWhatTheLevelOffers(t *testing.T) {
	for lvl, want := range map[string]string{"basic": "/console/sessions", "standard": nowPath, "advanced": nowPath} {
		c := ndNew(t, lvl, ndAllOn)
		ndFixture(t, c)
		b := hbOf(t, sbPage(t, c.mux, homeItemsPath))
		at := slices.IndexFunc(b.Says, func(s hbSaid) bool { return s.About == diary.SaysAgents })
		require.GreaterOrEqual(t, at, 0)
		require.Equal(t, want, b.Says[at].Href, lvl)
		require.Equal(t, "1 agent works now, on a plan; 2 tasks in progress have nobody on them.", b.Says[at].Text)
	}
}

// Through the request's handle a locked project is absent: none of its plans,
// its waits, its tasks and its counts is told.
func TestHomeBrief_LockedProjectIsAbsent(t *testing.T) {
	lc := newLockedConsole(t)
	now := time.Now().UTC()
	old := now.Add(-24 * time.Hour)
	hidden := pvbStep(t, lc.db, lockedSlug, lc.plan, "reconcile the ledger", old, nil)
	shown := pvbStep(t, lc.db, openSlug, "rollout", "the open step", old, nil)
	snMove(t, lc.db, hidden, lockedSlug, now.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	snMove(t, lc.db, shown, openSlug, now.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	opTask(t, lc.db, lockedSlug, "ready "+lockedSecret, nil)
	snSetStamp(t, lc.db, now.Add(-2*time.Hour))
	code, page := lc.get(t, homeItemsPath, "")
	require.Equal(t, http.StatusOK, code)
	b := hbOf(t, page)
	require.Len(t, b.Moved, 1, "the open project's plan alone")
	require.Equal(t, "rollout "+openSlug+" +1 1 of 1 Shipped: its last step closed", b.Moved[0].Text)
	require.NotContains(t, page, lockedSecret)
	require.NotContains(t, b.Pane, lc.plan)
	require.NotContains(t, b.Pane, "reconcile")
	for _, s := range b.Says {
		require.NotContains(t, s.Text, lockedSlug)
	}
	for _, row := range slices.Concat(b.Moved, b.Waits, b.Stalled) {
		require.NotContains(t, row.Text, lockedSlug)
	}
}

// The briefing costs the same statements whatever moved, waits and can start:
// every part is one read, and no row and no plan asks for its own.
func TestHomeBrief_NoStatementPerRow(t *testing.T) {
	db, mux, log := pgCountedConsole(t)
	now := time.Now().UTC()
	_, err := store.EnsureProject(context.Background(), db, "example-ops", "example-ops")
	require.NoError(t, err)
	snSetStamp(t, db, now.Add(-20*24*time.Hour))
	add := func(i int) {
		slug := fmt.Sprintf("plan-%d", i)
		done := pvbStep(t, db, "example-ops", slug, fmt.Sprintf("step %d", i), now.Add(-24*24*time.Hour), nil)
		snMove(t, db, done, "example-ops", now.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
		pvbStep(t, db, "example-ops", slug, fmt.Sprintf("next %d", i), now.Add(-24*24*time.Hour), nil)
		ndTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: slug, Title: fmt.Sprintf("gate %d", i), Kind: core.TaskKindGate,
			CreatedAt: now.Add(-2 * time.Hour), Gate: core.TaskGate{Who: "owner", What: "decide"}})
		opTask(t, db, "example-ops", fmt.Sprintf("loose %d", i), nil)
	}
	for i := range 2 {
		add(i)
	}
	few := pgStatements(t, mux, log, homeItemsPath)
	for i := 2; i < 14; i++ {
		add(i)
	}
	require.Len(t, pgStatements(t, mux, log, homeItemsPath), len(few), "twelve more plans, gates and tasks cost no statement")
	b := hbOf(t, getHTMLBody(t, mux, homeItemsPath))
	require.Len(t, b.Moved, homeBriefMoved)
	require.Len(t, b.Waits, homeBriefWaits)
	require.Equal(t, "and 11 more in the queue", b.WaitsMore)
	require.Contains(t, b.Pane, "9 more plans moved", "what does not fit is counted")
}

// A part that does not read is said, and costs neither the page nor what else
// it tells.
func TestHomeBrief_AFailedReadCostsItsPart(t *testing.T) {
	db, mux := newConsole(t)
	snSeed(t, db)
	// The transitions' payloads no longer parse: what moved cannot be told.
	_, err := db.ExecContext(context.Background(), `ALTER TABLE events RENAME COLUMN payload TO payload_gone`)
	require.NoError(t, err)
	page := getHTMLBody(t, mux, homeItemsPath)
	b := hbOf(t, page)
	require.Contains(t, b.Pane, "data-home-unread")
	require.Equal(t, "Since you caught up 2h ago", b.Title, "unread is never told as quiet")
	require.NotEmpty(t, b.Ready)
}

// Amber in the briefing is what waits on the owner, and nothing else: the
// rows of what waits wear it, and no line does.
func TestHomeBrief_OnlyWhatWaitsIsColored(t *testing.T) {
	css := string(staticFiles["screen-home.css"].body)
	require.Contains(t, css, `.home-wait-ico { display: inline-flex; grid-row: 1 / span 2; align-items: center; justify-content: center; width: 26px; height: 26px; border-radius: var(--radius-sm); color: var(--role-wait); background: var(--role-wait-soft); }`)
	require.Contains(t, css, `.home-wait-age { grid-column: 3; grid-row: 1 / span 2; color: var(--role-wait);`)
	require.NotContains(t, css, ".home-say[data-says=", "a line wears no color of its own")
	for about, glyph := range homeSaysIcons {
		require.Contains(t, lucidePaths, glyph, about)
	}
}
