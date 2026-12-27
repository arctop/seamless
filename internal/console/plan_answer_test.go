package console

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// Plans that answer (plan:console-next, step P2): one sentence computed from
// the graph, the same on every surface; the steps in columns by layer; the ids
// of the steps that can start, to copy; the next step on a folded card; and
// the plan page's head.

// paSeed is a project's plan "pages": one step closed, two that can start
// with no dependency between them, and one behind each.
type paSeed struct {
	done, draw, move, serve, check string
}

func paPages(t *testing.T, db *sql.DB, project string, created time.Time) paSeed {
	t.Helper()
	at := func(m int) time.Time { return created.Add(time.Duration(m) * time.Minute) }
	var s paSeed
	s.done = pvbStep(t, db, project, "pages", "list the pages", at(0), func(k *core.Task) {
		closed := at(60)
		k.Status, k.ClosedAt = core.TaskDone, &closed
	})
	s.draw = pvbStep(t, db, project, "pages", "draw the pages", at(1), func(k *core.Task) { k.DependsOn = []string{s.done} })
	s.move = pvbStep(t, db, project, "pages", "move the texts", at(2), func(k *core.Task) { k.DependsOn = []string{s.done} })
	s.serve = pvbStep(t, db, project, "pages", "serve the pages", at(3), func(k *core.Task) { k.DependsOn = []string{s.draw} })
	s.check = pvbStep(t, db, project, "pages", "check the texts", at(4), func(k *core.Task) { k.DependsOn = []string{s.move} })
	return s
}

// paColumn is one column of a page's plan card: from its section to its end.
func paColumn(t *testing.T, page, key string) string {
	t.Helper()
	at := strings.Index(page, `<section class="plan-col" data-col="`+key+`"`)
	require.GreaterOrEqual(t, at, 0, "no column %s", key)
	col := page[at:]
	return col[:strings.Index(col, "</section>")]
}

// paRows is the ids of the step rows in part of a page, in order.
func paRows(part string) []string {
	var ids []string
	for _, row := range strings.Split(part, `<details class="step `)[1:] {
		at := strings.Index(row, `id="`) + len(`id="`)
		ids = append(ids, row[at:at+26])
	}
	return ids
}

// The plan with two steps that can start says so in one text (plans.AnswerFor's),
// whole on its own page, in the reading panel and in its JSON. Its card, on
// the board, on its project's tab and alone, lists those steps and says only
// the rest of that text. One press copies both ids and nothing else.
func TestPaAnswer_OneTextOnEverySurface(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-web", "example-web")
	s := paPages(t, db, "example-web", time.Now().UTC().Add(-3*24*time.Hour))
	const lead, rest = "2 steps can start now.", "No dependency between them. 2 more follow. Longest chain left: 2."
	shown := `data-plan-answer><b>` + lead + `</b> ` + rest
	copyBoth := `<button type="button" class="copy-btn id-chip" data-copy="` + s.draw + ` ` + s.move + `" data-copy-ids aria-label="Copy both ids"`

	page := "/console/plans/pages?project=example-web"
	// Its page says the whole text, with the one press that copies both ids.
	whole := getHTMLBody(t, mux, page)
	require.Equal(t, 1, strings.Count(whole, shown), "its page")
	require.Equal(t, 1, strings.Count(whole, copyBoth), "its page")
	// A card lists the two steps that can start as rows, so its foot says
	// only the rest of the same text (plans.Answer's Ahead), and the press
	// stands under the two rows: on the board, on the project's tab and as
	// the card alone.
	const ahead = "2 more follow. Longest chain left: 2."
	require.Contains(t, rest, ahead, "the foot's words are the answer's own")
	copyRows := `<li class="wk-now-more" data-now="next-more"><button type="button" class="copy-btn id-chip" data-copy="` + s.draw + ` ` + s.move + `" data-copy-ids `
	for name, path := range map[string]string{
		"the board": "/console/plans", "the project's tab": "/console/projects/example-web?tab=tasks", "the card alone": page + "&reader=1",
	} {
		body := getHTMLBody(t, mux, path)
		require.Equal(t, 1, strings.Count(body, `data-plan-answer="ahead">`+ahead+`</span>`), name)
		require.Equal(t, 1, strings.Count(body, copyRows), name)
		require.NotContains(t, body, lead, "%s: the rows say what can start, so the card does not say it again", name)
	}
	require.NotContains(t, getHTMLBody(t, mux, page+"&steps=1"), "data-plan-answer", "an opened card adds its steps: the card above them has said the rest")
	panel := getHTMLBody(t, mux, page+"&peek=1")
	require.Contains(t, panel, shown, "the reading panel")
	require.NotContains(t, panel, "data-copy-ids", "the panel's rows carry each id")

	var d planDetailData
	getJSON(t, mux, page+"&format=json", &d)
	require.Equal(t, lead+" "+rest, d.Answer)
	require.Equal(t, "1 step closed in 3 days", d.Pace)
}

// The ids to copy are the steps that can start, however many, and are
// offered only while there are at least two: one step has its own id chip.
func TestPaCopyStart(t *testing.T) {
	require.Nil(t, planTimelineVM{}.CopyStart())
	require.Nil(t, planTimelineVM{Start: []string{"A"}}.CopyStart())
	require.Equal(t, &planStartCopy{IDs: "A B", Label: "Copy both ids"}, planTimelineVM{Start: []string{"A", "B"}}.CopyStart())
	require.Equal(t, &planStartCopy{IDs: "A B C", Label: "Copy all 3 ids"}, planTimelineVM{Start: []string{"A", "B", "C"}}.CopyStart())

	// A step in hand or behind a gate is not among them.
	db, mux := newConsole(t)
	now := time.Now().UTC()
	free := pvbStep(t, db, "example-ops", "one", "free", now, nil)
	pvbStep(t, db, "example-ops", "one", "gated", now.Add(time.Second), func(k *core.Task) {
		k.Gate = core.TaskGate{Who: "owner", What: "choose"}
	})
	card := pvbCard(t, getHTMLBody(t, mux, "/console/plans"), "example-ops", "one")
	require.NotContains(t, card, "data-copy-ids")
	require.Contains(t, card, `data-copy="`+free+`" data-work-id`)

	// rows.js marks each of the ids as copied, as a press on its own chip does.
	js := string(rowsJS)
	require.Contains(t, js, `chip.hasAttribute('data-copy-ids')`)
	require.Contains(t, js, `btn.getAttribute('data-copy').split(' ')`)
}

// The columns: Now, Next, Then and Done, each step once, on the board, the
// tab and the page; a column with no step is not drawn. Now reads as the
// track does: what is in hand, then what waits on the owner, then what can
// start; the other columns keep the plan's order.
func TestPaColumns_ByLayer(t *testing.T) {
	db, mux := newConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC()
	at := func(m int) time.Time { return now.Add(time.Duration(m-60) * time.Minute) }
	done := pvbStep(t, db, "example-ops", "storage", "inventory", at(0), func(k *core.Task) {
		closed := at(5)
		k.Status, k.ClosedAt = core.TaskDone, &closed
	})
	bench := pvbStep(t, db, "example-ops", "storage", "benchmark", at(1), func(k *core.Task) { k.DependsOn = []string{done} })
	gate := pvbStep(t, db, "example-ops", "storage", "approve the window", at(2), func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "approve the window", Decision: "Saturday or Sunday?"}
	})
	migrate := pvbStep(t, db, "example-ops", "storage", "migrate", at(3), func(k *core.Task) { k.DependsOn = []string{bench, gate} })
	verify := pvbStep(t, db, "example-ops", "storage", "verify", at(4), func(k *core.Task) { k.DependsOn = []string{migrate} })
	retire := pvbStep(t, db, "example-ops", "storage", "retire the old pool", at(5), func(k *core.Task) { k.DependsOn = []string{verify} })
	pvbStep(t, db, "example-ops", "flat", "one step", now, nil)

	board := planAnchor("example-ops", "storage")
	const page = "/console/plans/storage?project=example-ops"
	require.Contains(t, getHTMLBody(t, mux, page), `data-plan-answer="beside"><b>1 step can start now.</b> 3 more follow. Longest chain left: 4.`)
	require.Contains(t, pvbCard(t, getHTMLBody(t, mux, "/console/plans"), "example-ops", "storage"), `data-plan-answer="ahead">3 more follow. Longest chain left: 4.</span>`,
		"the card's rows say what can start and what waits: its foot adds what follows")
	// The board's card fetches its steps when it is opened (anchor ""); the
	// page and the project's tab have them in the page.
	for path, anchor := range map[string]string{
		page + "&steps=1": "", page: board, "/console/projects/example-ops?tab=tasks": "plan-storage",
	} {
		body := getHTMLBody(t, mux, path)
		at := strings.Index(body, `id="`+anchor+`"`)
		if anchor == "" {
			at = 0
		}
		require.GreaterOrEqual(t, at, 0, "%s has the card", path)
		body = body[at:]
		require.Equal(t, []string{gate, bench}, paRows(paColumn(t, body, "now")), path)
		require.Equal(t, []string{migrate}, paRows(paColumn(t, body, "next")), path)
		require.Equal(t, []string{verify, retire}, paRows(paColumn(t, body, "then")), path)
		require.Equal(t, []string{done}, paRows(paColumn(t, body, "done")), path)

		// The gate's question and its answer: one form, on the gate's row.
		require.Equal(t, 1, strings.Count(body, `action="/console/tasks/`+gate+`/gate/clear"`), "%s: one form for the gate", path)
		require.Contains(t, paColumn(t, body, "now"), `<q class="work-gate-q" data-gate-decision title="Saturday or Sunday?">`, path)

		// A row names the blockers it names itself. The gate is a row of this
		// card and the row says who it waits on, so its chip is left out.
		row := opRow(t, body, migrate)
		require.Contains(t, row, `title="blocked by benchmark`, path)
		require.Contains(t, row, `data-gate-who="owner"`, path)
		require.NotContains(t, row, `title="blocked by approve the window`, path)
		require.NotContains(t, opRow(t, body, retire), "blocked by migrate", "%s: the columns are the rest of the chain", path)
	}

	flat := getHTMLBody(t, mux, "/console/plans/flat?project=example-ops")
	require.Equal(t, 1, strings.Count(flat, `class="plan-col"`), "a plan of one step draws one column")
}

// A plan of forty steps stays a page: a long Next or Then shows its first
// rows and folds the rest, Now is never folded, and what takes the owner's
// answer is never behind a fold.
func TestPaColumns_FortyStepsStayScannable(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	n := 0
	step := func(title string, mut func(*core.Task), deps ...string) string {
		n++
		return pvbStep(t, db, "example-web", "rebuild", title, now.Add(time.Duration(n-200)*time.Minute), func(k *core.Task) {
			k.DependsOn = deps
			if mut != nil {
				mut(k)
			}
		})
	}
	var asks string
	for i := range 10 {
		a := step(fmt.Sprintf("move %d", i), nil)
		b := step(fmt.Sprintf("test %d", i), nil, a)
		c := step(fmt.Sprintf("document %d", i), func(k *core.Task) {
			if i == 9 {
				k.Gate = core.TaskGate{Who: "owner", What: "choose the text", Decision: "Which text?"}
			}
		}, b)
		if i == 9 {
			asks = c
		}
		step(fmt.Sprintf("ship %d", i), nil, c)
	}
	// The board's card fetches its steps when it is opened.
	body := getHTMLBody(t, mux, "/console/plans/rebuild?project=example-web&steps=1")
	require.Len(t, paRows(body), 40, "every step is a row")
	split := func(key string) (shown, folded []string) {
		col := paColumn(t, body, key)
		open, fold, _ := strings.Cut(col, `<details class="step-run"`)
		return paRows(open), paRows(fold)
	}
	shown, folded := split("now")
	require.Len(t, shown, 10)
	require.Empty(t, folded, "what can start is never folded")
	shown, folded = split("next")
	require.Len(t, shown, colFoldShown)
	require.Len(t, folded, 10-colFoldShown)
	require.Contains(t, paColumn(t, body, "next"), `<summary>4 more steps</summary>`)
	shown, folded = split("then")
	require.Len(t, shown, colFoldShown+1)
	require.Equal(t, asks, shown[colFoldShown], "the step whose question waits on the owner stays in sight")
	require.Len(t, folded, 20-colFoldShown-1)
	whole := getHTMLBody(t, mux, "/console/plans/rebuild?project=example-web")
	require.Contains(t, whole, `<b>10 steps can start now.</b> No dependency between them. 29 more follow. Longest chain left: 4.`)
	require.Contains(t, whole, `aria-label="Copy all 10 ids"`)
	// The card offers the first three of the ten, says how many more can
	// start, and copies all ten ids in one press.
	card := pvbCard(t, getHTMLBody(t, mux, "/console/plans"), "example-web", "rebuild")
	require.Equal(t, planNextShown, strings.Count(card, `data-now="next"`))
	require.Regexp(t, `<li class="wk-now-more" data-now="next-more"><span>7 more ready</span><button type="button" class="copy-btn id-chip" data-copy="[0-9A-Z ]{269}" data-copy-ids [^>]*>Copy all 10 ids</button></li>`, card)
	require.Contains(t, card, `data-plan-answer="ahead">29 more follow. Longest chain left: 4.</span>`)
}

// Two blockers named, the rest counted, and only the ones the step names.
func TestPaNameBlockers(t *testing.T) {
	chip := func(id string) depChipVM { return depChipVM{ID: id, OnPage: true} }
	pc := planStepCtx{cache: map[string]core.Task{"g": {ID: "g", Kind: core.TaskKindGate, Gate: core.TaskGate{Who: "owner", What: "act"}}}}
	row := planStepVM{deps: []string{"a", "g", "b", "c", "d"},
		Chain: []depChipVM{chip("a"), chip("g"), chip("b"), chip("c"), chip("d"), chip("behind-a")}}
	nameBlockers(&row, pc)
	require.Equal(t, []depChipVM{chip("a"), chip("b")}, row.Chain)
	require.Equal(t, 2, row.ChainMore)

	// A gate on another page keeps its chip: it is the way to it.
	away := planStepVM{deps: []string{"g"}, Chain: []depChipVM{{ID: "g"}}}
	nameBlockers(&away, pc)
	require.Len(t, away.Chain, 1)
	require.Zero(t, away.ChainMore)
}

// A plan is one card on the board: its honest figure, its track, the steps
// that can start as rows with their ids, and a fold that is shut, its other
// steps left to load. A plan nothing can be done with says its whole answer.
func TestPaPlanLine_IsFoldedAndLoadsItsSteps(t *testing.T) {
	db, mux := newConsole(t)
	quiet := time.Now().UTC().AddDate(0, 0, -9)
	at := func(m int) time.Time { return quiet.Add(time.Duration(m) * time.Minute) }
	pvbStep(t, db, "example-ops", "quiet", "a small thing", at(0), nil)
	head := pvbStep(t, db, "example-ops", "quiet", "the first of three", at(1), nil)
	next := pvbStep(t, db, "example-ops", "quiet", "the second", at(2), func(k *core.Task) { k.DependsOn = []string{head} })
	pvbStep(t, db, "example-ops", "quiet", "the third", at(3), func(k *core.Task) { k.DependsOn = []string{next} })
	// Nothing of this plan can start.
	outside := opTask(t, db, "example-web", "work elsewhere", nil)
	pvbStep(t, db, "example-ops", "stuck", "after the work elsewhere", at(0), func(k *core.Task) { k.DependsOn = []string{outside} })

	board := getHTMLBody(t, mux, "/console/plans")
	line := func(slug string) (card, foot string) {
		card = pvbCard(t, board, "example-ops", slug)
		require.Contains(t, card, `<details class="plan-fold" id="fold-`+planAnchor("example-ops", slug)+`">`, "%s is folded", slug)
		return card, ppBlock(t, card, `<summary class="wk-plan-ft">`, "</summary>")
	}
	quietCard, quietFoot := line("quiet")
	require.Contains(t, quietCard, `data-plan-summary><b>0</b> of 4<span class="sr-only"> steps closed</span></span>`)
	require.Contains(t, quietCard, `<div class="trk" data-track data-cells="rrbb" data-cols="4" data-src="/console/plans/quiet?project=example-ops&amp;track=1" tabindex="0" data-own-keys role="img" aria-label="0 of 4 steps closed: 2 ready, 2 blocked">`,
		"its track: a cell a step, in the order the work runs")
	require.NotContains(t, quietFoot, "<form", "a form in a summary would toggle the fold")
	require.Contains(t, quietFoot, `<span class="wk-fold-lbl">4 open steps</span>`)
	require.Contains(t, quietCard, `data-now="next"><span class="wk-dot" data-trk="r"></span><a class="wk-now-t" href="/console/tasks/`+head+`">the first of three</a><span class="wk-now-sub"><span data-unblocks>unblocks 2</span></span>`,
		"a step that can start is a row of the card, with what it unblocks")
	require.NotContains(t, quietCard, "the second", "no other step is in the page until the card is opened")
	require.NotContains(t, quietCard, `<details class="step`)
	require.Contains(t, quietCard, `data-copy="plan:quiet"`, "the plan's tag is copied from the shut card")
	require.Contains(t, quietCard, `data-plan-steps="/console/plans/quiet?project=example-ops&amp;steps=1"`)
	ids := regexp.MustCompile(`data-copy="([^"]+)" data-copy-ids`).FindStringSubmatch(quietCard)
	require.NotNil(t, ids, "the ids of what can start are copied from the card")
	require.Contains(t, ids[1], head)
	require.Len(t, strings.Fields(ids[1]), 2, "both of them, and nothing else")
	opened := getPeek(t, mux, "/console/plans/quiet?project=example-ops&steps=1&next="+url.QueryEscape("/console/plans?project=example-ops")).Body.String()
	require.Contains(t, opened, "the second")
	require.Contains(t, opened, "the third")

	stuckCard, stuckFoot := line("stuck")
	require.Contains(t, stuckCard, ` data-cells="b" `)
	require.Contains(t, stuckCard, `<li class="wk-now-note" data-now="stalled">Nothing can start.</li>`, "a stalled plan says why it stands")
	require.NotContains(t, stuckCard, "wk-now-row", "and nothing can be done with it now")
	require.Contains(t, stuckFoot, `<span class="plan-answer" data-plan-answer="ahead">1 step waits on work outside the plan.</span>`, "its foot does not say that twice")
}

// An active plan's page opens with four lines: what the plan answers, what
// waits on the owner by its question (a link to the gate's row, where the
// answer is given), what is in hand and by whom, and what moved since the
// owner caught up. Pace is a fact beside the counts.
func TestPaPlanPage_TheHeadIsFourLines(t *testing.T) {
	db, mux := newConsole(t)
	now := time.Now().UTC()
	created := now.Add(-9 * 24 * time.Hour)
	at := func(m int) time.Time { return created.Add(time.Duration(m) * time.Minute) }
	for i := range 3 {
		pvbStep(t, db, "example-ops", "storage", fmt.Sprintf("closed %d", i), at(i), func(k *core.Task) {
			closed := at(60 * (i + 1))
			k.Status, k.ClosedAt = core.TaskDone, &closed
		})
	}
	held := pvbStep(t, db, "example-ops", "storage", "benchmark", at(5), nil)
	gate := pvbStep(t, db, "example-ops", "storage", "approve", at(6), func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "approve the window", Decision: "Saturday or Sunday?"}
	})
	pvbStep(t, db, "example-ops", "storage", "migrate", at(7), func(k *core.Task) { k.DependsOn = []string{held, gate} })
	sess := mustID(t)
	require.NoError(t, store.CreateSession(t.Context(), db, core.Session{ID: sess, Name: "cc/pa-holder", ProjectSlug: "example-ops",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	_, err := store.ClaimTask(t.Context(), db, held, sess, time.Hour, now.Add(-time.Minute))
	require.NoError(t, err)

	const path = "/console/plans/storage?project=example-ops"
	head := func() string { return ppBlock(t, getHTMLBody(t, mux, path), "data-plan-head>", "</dl>") }
	got := head()
	require.Equal(t, 3, strings.Count(got, "<dt>"), "what comes next, what waits on you, what is in hand: no panel with nothing in it")
	require.Contains(t, got, `<b>Nothing else can start: 1 step is in hand.</b> 1 more follows. Longest chain left: 2.</p>`)
	require.Contains(t, got, `<a href="#`+gate+`" data-jump><q>Saturday or Sunday?</q></a> <span class="muted">approve &middot; holds 1 step</span>`, "the question, and whose it is")
	require.NotContains(t, got, "<form", "the answer is given on the gate's row")
	require.Contains(t, got, `<a href="#`+held+`" data-jump>benchmark</a> <span class="muted">claimed by <a href="/console/sessions/`+sess+`">cc/pa-holder</a>`)
	require.NotContains(t, got, `data-plan-line="since"`)

	body := getHTMLBody(t, mux, path)
	require.Contains(t, body, `data-plan-pace title="From the plan's first step to now">3 steps closed in 9 days</span>`)
	require.Equal(t, 1, strings.Count(body, "data-plan-answer"), "the page says it once, in its head")

	// The stamp is set, and nothing of the plan moved since; then something does.
	snSetStamp(t, db, now)
	require.NotContains(t, head(), `data-plan-line="since"`, "nothing moved: nothing to say")
	snSetStamp(t, db, now.Add(-2*time.Hour))
	snMove(t, db, held, "example-ops", now.Add(-time.Minute), map[string]any{"to": "in_progress", "claimed_by": sess}, core.TaskInProgress)
	require.Contains(t, ppBlock(t, head(), `data-plan-line="since"`, "</dd>"), `id="since-plan-example-ops:storage" data-since-line>`)

	// Answered on the row, the gate leaves the line.
	rr := ndPost(mux, "/console/tasks/"+gate+"/gate/clear", url.Values{"note": {"Sunday"}, "mark": {gmMark(t, db, gate)}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.NotContains(t, head(), `data-plan-line="waits"`)
}

// A finished plan, and one with only its narrative, say so and draw no head.
func TestPaPlanPage_SettledPlansSayOneThing(t *testing.T) {
	db, mgr, mux := newConsoleWithFiles(t)
	now := time.Now().UTC()
	created := now.Add(-20 * 24 * time.Hour)
	for i, status := range []core.TaskStatus{core.TaskDone, core.TaskDone, core.TaskDropped} {
		pvbStep(t, db, "example-ops", "dns", fmt.Sprintf("dns %d", i), created, func(k *core.Task) {
			closed := created.Add(time.Duration(i+1) * 24 * time.Hour)
			k.Status, k.ClosedAt = status, &closed
		})
	}
	pvbNote(t, mgr, "example-ops", "plan-idea", "An idea", "idea", now)
	for slug, want := range map[string]string{
		"dns": `<b>All 3 steps are closed: 2 done, 1 dropped.</b></p>`, "idea": `<b>No steps yet.</b></p>`,
	} {
		body := getHTMLBody(t, mux, "/console/plans/"+slug+"?project=example-ops")
		require.Contains(t, body, want)
		require.NotContains(t, body, "data-plan-head", slug)
	}
	require.Contains(t, getHTMLBody(t, mux, "/console/plans/dns?project=example-ops"),
		`title="From the plan's first step to its last close">3 steps closed in 3 days</span>`)
}

// A step a locked project blocks cannot start, and the plan says that much:
// not which task, not how many. It is under Next, since something it waits
// on is not finished.
func TestPaAnswer_ALockedBlockerIsNeverCounted(t *testing.T) {
	lc := newLockedConsole(t)
	now := time.Now().UTC().Add(-time.Hour)
	var hidden []string
	for i := range 3 {
		hidden = append(hidden, pvbStep(t, lc.db, lockedSlug, "", fmt.Sprintf("hidden %d", i), now, nil))
	}
	held := pvbStep(t, lc.db, openSlug, "rollout", "the open step", now, func(k *core.Task) { k.DependsOn = hidden })
	for _, path := range []string{"/console/plans/rollout?project=" + openSlug, "/console/projects/" + openSlug + "?tab=tasks"} {
		code, body := lc.get(t, path, "")
		require.Equal(t, http.StatusOK, code)
		require.Regexp(t, `<b>Nothing can start.</b> 1 step waits on work in a locked project.</(p|span)>`, body, path)
		require.Equal(t, []string{held}, paRows(paColumn(t, body, "next")), path)
		require.NotContains(t, body, `data-col="now"`, path)
		require.NotContains(t, body, "hidden 0", path)
	}
}

// The project's tab reads its plans' graphs in one statement, however many
// plans and steps it lists, and one more counts what waits on its tasks
// outside a plan.
func TestPaTab_OneGraphReadForEveryPlan(t *testing.T) {
	db, mux, log := pgCountedConsole(t)
	pvProject(t, db, "example-ops", "example-ops")
	now := time.Now().UTC().Add(-time.Hour)
	outside := opTask(t, db, "example-web", "work elsewhere", nil)
	plan := func(slug string, steps int) {
		prev := outside
		for i := range steps {
			prev = pvbStep(t, db, "example-ops", slug, fmt.Sprintf("%s %d", slug, i), now.Add(time.Duration(i)*time.Second), func(k *core.Task) {
				if i%4 == 3 {
					pgGate("answer")(k)
				}
				k.DependsOn = []string{prev}
			})
		}
	}
	loose := opTask(t, db, "example-ops", "a loose task", nil)
	opTask(t, db, "example-web", "waits on the loose task", func(k *core.Task) { k.DependsOn = []string{loose} })
	// Five steps: the fifth waits behind the fourth, a gate. The rows that
	// wait on the owner (the tab's frame) read what a gate holds once
	// something does, so the small tab has such a step too.
	plan("one", 5)
	const tab = "/console/projects/example-ops?tab=tasks"
	few := pgStatements(t, mux, log, tab)
	require.Equal(t, 2, pgWalks(few), "the plans' graphs, and what waits on the loose tasks")
	for i := range 4 {
		plan(fmt.Sprintf("more-%d", i), 12)
	}
	many := pgStatements(t, mux, log, tab)
	require.Equal(t, 2, pgWalks(many))
	require.Len(t, many, len(few), "four more plans of twelve steps, three gates each: no more statements")
	require.Contains(t, opRow(t, getHTMLBody(t, mux, tab), loose), "unblocks 1</span>",
		"a task outside a plan counts what waits on it wherever it is, as a step does")
}

// The words the answer is made of are the console's: none is a name the canon
// retired (words.go), though the text is written in another package.
func TestPaAnswer_SaysTheCanonsWords(t *testing.T) {
	rules := wordsRules(t)
	require.Empty(t, wordsGoStrings(t, rules, "../plans/answer.go", nil))
	require.NotEmpty(t, wordsGoStrings(t, rules, "x.go", "package x\n\nvar s = \"2 open gates\""), "the check reads strings")
	require.Equal(t, plans.Answer{Lead: "No steps yet."}, plans.AnswerFor(plans.AnswerInput{}))
}
