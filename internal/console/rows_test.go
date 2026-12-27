package console

import (
	"context"
	"database/sql"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The work row (plan:console-next H3 and H2): a task's id is the same chip
// wherever a list shows the task, c copies it, and a task's own open gate is
// a question the row shows and answers.

// rowsFleet is one project's tasks in every state a work row draws.
type rowsFleet struct {
	db  *sql.DB
	mux *http.ServeMux
	// holder is a live session; held is the plan step it holds with a live
	// claim, on which it set a gate for the owner.
	holder string
	// The plan's steps: a gate on the owner with a question, the step behind
	// it, a step whose own gate asks the owner, and the held one.
	gate, behind, ownGate, held string
	// Outside the plan: a gate on the owner that asks nothing, a step waiting
	// on someone else with a question, a claimless start whose own gate asks
	// the owner, and a ready task.
	plain, other, loose, ready string
}

const (
	rowsProject = "example-ops"
	rowsPlan    = "rows-plan"
)

func rowsSeed(t *testing.T) rowsFleet {
	t.Helper()
	db, mux := newConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, store.CreateProject(ctx, db, core.Project{
		ID: mustID(t), Slug: rowsProject, Name: "Example ops", CreatedAt: now, UpdatedAt: now,
	}))
	f := rowsFleet{db: db, mux: mux, holder: bkSession(t, db, rowsProject, "cc/rows-holder")}
	live := now.Add(30 * time.Minute)
	mk := func(plan, title string, mut func(*core.Task)) string {
		return tlTask(t, db, rowsProject, plan, title, mut).ID
	}
	f.gate = mk(rowsPlan, "rows approve the window", func(k *core.Task) {
		k.Kind = core.TaskKindGate
		k.Gate = core.TaskGate{Who: "owner", What: "approve the maintenance window", Decision: "Saturday night or Sunday morning?"}
	})
	f.behind = mk(rowsPlan, "rows run the migration", func(k *core.Task) { k.DependsOn = []string{f.gate} })
	f.ownGate = mk(rowsPlan, "rows tighten the firewall", func(k *core.Task) {
		k.Gate = core.TaskGate{Who: "owner", What: "pick the change window", Decision: "Which night can the change run?"}
	})
	f.held = mk(rowsPlan, "rows deploy the exporter", func(k *core.Task) {
		k.Status, k.ClaimedBy, k.LeaseExpiresAt = core.TaskInProgress, f.holder, &live
		k.Gate = core.TaskGate{Who: "owner", What: "choose the deploy color", Decision: "Blue or green?"}
	})
	f.plain = mk("", "rows sign the renewal", func(k *core.Task) {
		k.Kind = core.TaskKindGate
		k.Gate = core.TaskGate{Who: "owner", What: "sign the vendor renewal", ReadyWhen: "the signed copy is in the shared folder"}
	})
	f.other = mk("", "rows review the diff", func(k *core.Task) {
		k.Gate = core.TaskGate{Who: "reviewer:dana", What: "review the diff", Decision: "Is the retry loop safe?"}
	})
	f.loose = mk("", "rows tidy the routing table", func(k *core.Task) {
		k.Status = core.TaskInProgress
		k.Gate = core.TaskGate{Who: "owner", What: "say which routes stay", Decision: "Keep the legacy routes?"}
	})
	f.ready = mk("", "rows reindex the posts", nil)
	return f
}

// rowsChipRe reads one id chip: the id it copies, what holds its task, the
// task's title and the short id it shows.
var rowsChipRe = regexp.MustCompile(`<span class="work-id"><button type="button" class="copy-btn id-chip" data-copy="([0-9A-Z]{26})" data-work-id data-claim="([a-z]+)" data-work-title="([^"]*)" title="Copies the whole id" aria-label="Copy the whole id of [^"]*"><span class="mono">([0-9A-Z]{8})</span></button><span class="id-trail" data-live-skip hidden></span></span>`)

// rowsChips is the page's id chips: what holds each task, by its whole id.
func rowsChips(t *testing.T, page string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range rowsChipRe.FindAllStringSubmatch(page, -1) {
		require.Equal(t, shortID(m[1]), m[4], "the chip shows the last 8 characters of the id it copies")
		out[m[1]] = m[2]
	}
	return out
}

// rowsAsk is the gate block under the row of task id, "" when the page draws
// none for it.
func rowsAsk(page, id string) string {
	at := strings.Index(page, `<div class="work-gate" id="ask-`+id+`"`)
	if at < 0 {
		return ""
	}
	end := strings.Index(page[at:], "</div>")
	return page[at : at+end]
}

// rowsAnswerRe reads a row's gate form (Send answer under a question, Mark as
// handled where the gate asks nothing): its route, where it
// returns, the question it answers (store.GateMark), its field (a gate that asks nothing has none) and its button's
// hint.
var rowsAnswerRe = regexp.MustCompile(`(?s)<form class="gate-handle work-gate-form" method="post" action="([^"]+)" data-gate-answer>\s*<input type="hidden" name="next" value="([^"]+)">\s*<input type="hidden" name="mark" value="([0-9a-f]{12})">\s*(<input class="gate-handle-note" id="gate-answer-[0-9A-Z]{26}-[0-9a-f]{12}" type="text" name="note" maxlength="2000" autocomplete="off" data-live-skip placeholder="[^"]+" aria-label="[^"]+">)?\s*<button class="ract" data-row-key="a" aria-keyshortcuts="a" type="submit" data-task-act="handle" data-confirm="[^"]+" data-confirm-label="(?:Yes, handled|Send it empty)" data-confirm-unless="note" title="([^"]+)">.*?(?:Mark as handled|Send answer)</button>\s*</form>`)

// rowsAnswer is the gate form in markup (a gate block, or a row
// of the Tasks list): its action, its next (unescaped), its field's markup,
// "" for the one-click action, and the button's hint.
func rowsAnswer(t *testing.T, markup string) (action, next, field, hint string) {
	t.Helper()
	m := rowsAnswerRe.FindStringSubmatch(markup)
	require.NotNil(t, m, "no gate form in %q", markup)
	return m[1], html.UnescapeString(m[2]), m[4], html.UnescapeString(m[5])
}

// rowsMark is the question that form answers, as it posts it.
func rowsMark(t *testing.T, markup string) string {
	t.Helper()
	m := rowsAnswerRe.FindStringSubmatch(markup)
	require.NotNil(t, m, "no gate form in %q", markup)
	return m[3]
}

// The button's hint by what the gate asks and what the task is.
const (
	rowsHintAnswer = "The gate is cleared with your answer as its note, and what waits on it goes ahead once nothing else blocks it"
	rowsHintGate   = "The gate is done: the tasks waiting on it go ahead"
)

// rowsPost posts an answer the way the in-place client does, and returns
// where the page lands.
func rowsPost(t *testing.T, mux *http.ServeMux, action, next, mark, note string) *url.URL {
	t.Helper()
	form := url.Values{"next": {next}, "mark": {mark}, "note": {note}}
	req := httptest.NewRequest(http.MethodPost, action, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set(followHeader, "1")
	rr := do(mux, req)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	landing, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	return landing
}

// The places a task is listed, by name: the page and whether its steps are
// the plan's.
func rowsPlaces() map[string]string {
	return map[string]string{
		"tasks":   "/console/tasks?steps=1",
		"plans":   "/console/plans",
		"plan":    "/console/plans/" + rowsPlan + "?project=" + rowsProject,
		"project": "/console/projects/" + rowsProject + "?tab=tasks",
		"now":     "/console/now",
	}
}

// rowsDrawn is the address that draws each place's rows. They are in the
// place's own page everywhere but on the Plans board, whose cards fetch
// their steps when they are opened: there it is the opened card.
func rowsDrawn() map[string]string {
	out := rowsPlaces()
	out["plans"] = planHref(rowsProject, rowsPlan) + "&steps=1&next=" + url.QueryEscape(out["plans"])
	return out
}

// The id is the same chip in every place a task is listed: the last 8
// characters shown, the whole id copied, what holds the task named for the
// copied mark, and the row marked as the one c acts on.
func TestRowsChip_EveryPlaceDrawsTheOneChip(t *testing.T) {
	f := rowsSeed(t)
	planSteps := map[string]string{f.gate: claimGate, f.behind: claimOpen, f.ownGate: claimOpen, f.held: claimLive}
	offPlan := map[string]string{f.plain: claimGate, f.other: claimOpen, f.loose: claimLoose, f.ready: claimOpen}
	want := map[string]map[string]string{
		"tasks":   {},
		"plans":   planSteps,
		"plan":    planSteps,
		"project": {},
		"now":     {f.held: claimLive, f.loose: claimLoose, f.ready: claimOpen},
	}
	for id, claim := range planSteps {
		want["tasks"][id], want["project"][id] = claim, claim
	}
	for id, claim := range offPlan {
		want["tasks"][id], want["project"][id] = claim, claim
	}
	for place, path := range rowsDrawn() {
		page := getHTMLBody(t, f.mux, path)
		got := rowsChips(t, page)
		require.Equal(t, want[place], got, "%s: every task row carries the chip, with what holds its task", place)
		require.NotContains(t, page, `class="copy-btn tl-id"`, place)
		for id := range got {
			require.NotContains(t, page, `<span class="mono">`+shortID(id)+`</span><button type="button" class="copy-btn" data-copy="`+id+`"`,
				"%s: no quiet copy button beside a bare short id", place)
		}
	}

	// The row c acts on: its own element, keyed by the task so a live
	// refresh morphs it in place, or a plan's step (details.step).
	rowOf := map[string]string{
		"tasks": `<div class="kit-row is-list row-link" id="tl-%s" `,
		"plans": `" id="%s">`,
		"now":   `id="cl-%s" data-href="/console/tasks/%[1]s" data-work-row>`,
	}
	ids := map[string]string{"tasks": f.ready, "plans": f.gate, "now": f.held}
	for place, pattern := range rowOf {
		page := getHTMLBody(t, f.mux, rowsDrawn()[place])
		require.Contains(t, page, strings.ReplaceAll(strings.ReplaceAll(pattern, "%[1]s", ids[place]), "%s", ids[place]), place)
	}
	tasks := getHTMLBody(t, f.mux, rowsPlaces()["tasks"])
	require.Regexp(t, `<div class="kit-row is-list row-link" id="tl-`+f.ready+`"[^>]* data-work-row>`, tasks)
	now := getHTMLBody(t, f.mux, rowsPlaces()["now"])
	require.Contains(t, now, `<div class="now-loose" data-state="claimless" data-row tabindex="-1" id="lo-`+f.loose+`" data-work-row>`)
	require.Contains(t, now, `<div class="now-ready" data-row tabindex="-1" id="up-`+f.ready+`" data-work-row>`)
	require.NotRegexp(t, `<a class="now-(claim|lapsed)"`, now, "a button never sits inside a link: a claim is a row with a title link")

	// A task's peek and its own page are work rows too.
	peek := getHTMLBody(t, f.mux, "/console/tasks/"+f.ready+"?peek=1")
	require.Contains(t, peek, ` data-work-row>`)
	require.Equal(t, map[string]string{f.ready: claimOpen}, rowsChips(t, peek))
	own := getHTMLBody(t, f.mux, "/console/tasks/"+f.ready)
	require.Contains(t, own, `data-copy="`+f.ready+`" aria-label="Copy id" title="Copies the whole id, the form an agent takes" data-work-id data-claim="open" data-work-title="rows reindex the posts">`)
}

// claimOf words what holds a task for the copied mark: only a task nothing
// holds, or one in progress with no live claim, still waits to be picked up.
func TestRowsClaimOf(t *testing.T) {
	for _, tc := range []struct {
		status     core.TaskStatus
		gate, live bool
		want       string
	}{
		{core.TaskOpen, false, false, claimOpen},
		{core.TaskInProgress, false, false, claimLoose},
		{core.TaskInProgress, false, true, claimLive},
		{core.TaskOpen, true, false, claimGate},
		{core.TaskInProgress, true, false, claimGate},
		{core.TaskDone, false, false, claimClosed},
		{core.TaskDropped, true, true, claimClosed},
	} {
		require.Equal(t, tc.want, claimOf(string(tc.status), tc.gate, tc.live), "%s gate=%v live=%v", tc.status, tc.gate, tc.live)
	}
}

// A row takes the owner's answer exactly where the route would clear the
// gate (actionsFor's Handle) and the gate waits on the owner; it shows the
// question of any open gate.
func TestRowsAskOf_OffersWhatTheRouteTakes(t *testing.T) {
	now := time.Now().UTC()
	live, cleared := now.Add(time.Hour), now.Add(-time.Hour)
	for _, kind := range []core.TaskKind{core.TaskKindStep, core.TaskKindGate} {
		for _, status := range []core.TaskStatus{core.TaskOpen, core.TaskInProgress, core.TaskDone, core.TaskDropped} {
			for _, held := range []bool{false, true} {
				for _, who := range []string{"owner", "Owner", "reviewer:dana", "hardware"} {
					for _, open := range []bool{true, false} {
						task := core.Task{ID: "T", Kind: kind, Status: status, Gate: core.TaskGate{Who: who, What: "w", Decision: "d"}}
						if !open {
							task.Gate.ClearedAt = &cleared
						}
						if held && status == core.TaskInProgress {
							task.ClaimedBy, task.LeaseExpiresAt = "S", &live
						}
						isLive := task.ClaimLive(now)
						ask := askOf(gateView(task), taskKind(task), status.Closed(), isLive, "/next")
						name := string(kind) + " " + string(status) + " " + who
						if !open || status.Closed() {
							require.Nil(t, ask, "%s: no question on a cleared gate or a closed task", name)
							continue
						}
						require.NotNil(t, ask, name)
						owner := core.GateWhoMatches(who, gateClearedByOwner)
						require.Equal(t, owner, ask.Owner, name)
						require.Equal(t, owner && actionsFor(task, isLive).Handle, ask.Answer,
							"%s held=%v: the row answers what the task's own page marks as handled", name, isLive)
						require.True(t, ask.Shown(), name)
						require.Equal(t, "/next", ask.Next)
					}
				}
			}
		}
	}
	require.Nil(t, askOf(nil, "", false, false, "/next"), "no gate, no question")
	require.False(t, (*gateAsk)(nil).Shown())
	bare := askOf(&taskGateView{Who: "hardware", What: "the disks arrive", Open: true}, "", false, false, "")
	require.False(t, bare.Shown(), "a gate on someone else that asks nothing adds nothing under a row that says who and what")
}

// Every place that lists a gated task shows the gate's question in the
// agent's words, as a quotation, and takes the owner's answer beside Mark as
// handled: the Tasks row, the plan step on a plan card, on the plan's page
// and on a project's tab, and Now. A gate that asks nothing shows who and
// what and keeps the one-click action, with no field (on the Tasks list in
// the row's action place); a gate on someone else shows its question and
// takes no answer.
func TestRowsGate_TheQuestionAndTheAnswerWhereAGateIsListed(t *testing.T) {
	f := rowsSeed(t)
	pages := map[string]string{}
	for place, path := range rowsDrawn() {
		pages[place] = getHTMLBody(t, f.mux, path)
	}
	type gate struct {
		id, decision, readyWhen string
		lead                    string // who and what, where the block says them
		places                  []string
		noAnswer                bool
	}
	steps := []string{"tasks", "plans", "plan", "project"}
	for _, g := range []gate{
		{id: f.gate, decision: "Saturday night or Sunday morning?", places: steps},
		{id: f.ownGate, decision: "Which night can the change run?", places: steps},
		{id: f.held, decision: "Blue or green?", places: steps},
		{id: f.held, decision: "Blue or green?", lead: "waits on you: choose the deploy color", places: []string{"now"}},
		{id: f.plain, readyWhen: "the signed copy is in the shared folder", places: []string{"tasks", "project"}},
		{id: f.loose, decision: "Keep the legacy routes?", places: []string{"tasks", "project"}},
		{id: f.loose, decision: "Keep the legacy routes?", lead: "waits on you: say which routes stay", places: []string{"now"}},
		{id: f.other, decision: "Is the retry loop safe?", places: []string{"tasks", "project"}, noAnswer: true},
	} {
		for _, place := range g.places {
			ask := rowsAsk(pages[place], g.id)
			require.NotEmpty(t, ask, "%s: no gate block for %s", place, g.id)
			if g.decision != "" {
				require.Contains(t, ask, `<q class="work-gate-q" data-gate-decision title="`+g.decision+`">`+g.decision+`</q>`, "%s: the question, in the agent's words, as a quotation", place)
			} else {
				require.NotContains(t, ask, "data-gate-decision", "%s: a gate that asks nothing shows no question", place)
			}
			if g.readyWhen != "" {
				require.Contains(t, ask, `<p class="work-gate-ready" data-gate-ready>Ready when: `+g.readyWhen+`</p>`, place)
			}
			if g.lead != "" {
				require.Regexp(t, `<p class="work-gate-lead" data-gate-who="owner">.*`+g.lead+`</p>`, ask, "%s: who and what, where the row does not say them", place)
			} else {
				require.NotContains(t, ask, "work-gate-lead", "%s: the row's own words say who and what", place)
			}
			if g.noAnswer {
				require.NotContains(t, ask, "<form", "%s: a gate on someone else takes no answer on its row", place)
				require.NotContains(t, ask, "data-gate-owner", place)
				continue
			}
			require.Contains(t, ask, ` data-gate-owner>`, place)
			form := ask
			if place == "tasks" && g.decision == "" {
				// The one-click action stays the row's action on the list.
				require.NotContains(t, ask, "<form", "%s: the block under the row draws no form", place)
				form = tlRow(t, pages[place], g.id)
				require.Contains(t, form, `<span class="kit-end"><form class="gate-handle work-gate-form"`, place)
			}
			action, next, field, hint := rowsAnswer(t, form)
			require.Equal(t, "/console/tasks/"+g.id+"/gate/clear", action, "%s: the route the task's own page posts to", place)
			require.Equal(t, rowsPlaces()[place], next, "%s: back to the page, with no row named", place)
			if g.decision != "" {
				require.Contains(t, field, `id="gate-answer-`+g.id+`-`+gmMark(t, f.db, g.id)+`"`, "%s: the field is keyed by its task and its question", place)
				require.Contains(t, field, `placeholder="Your answer: the agent reads it" aria-label="Your answer to: `+g.decision+`"`, place)
				require.Equal(t, rowsHintAnswer, hint, place)
			} else {
				require.Empty(t, field, "%s: a gate that asks nothing keeps the one click, with no field", place)
				require.Equal(t, rowsHintGate, hint, place)
			}
		}
	}
	// The row's own words say who and what where the block does not lead.
	require.Contains(t, tlRow(t, pages["tasks"], f.gate), "waits on you: approve the maintenance window")
	require.Contains(t, tlRow(t, pages["tasks"], f.other), `waits on reviewer:dana: review the diff`)
	require.Contains(t, pages["project"], `title="waits on you: choose the deploy color"`)
	// A step that only waits behind a gate shows no question of its own.
	for place, page := range pages {
		require.Empty(t, rowsAsk(page, f.behind), place)
		require.Empty(t, rowsAsk(page, f.ready), place)
	}
	// A row with the answer offers Mark as handled once, with the question.
	require.NotContains(t, tlRow(t, pages["tasks"], f.gate), `<span class="kit-end"><form`)
	require.Equal(t, 1, strings.Count(tlRow(t, pages["tasks"], f.plain), `data-task-act="handle"`))
	// The task's own page and its peek take the note with the same words.
	peek := getHTMLBody(t, f.mux, "/console/tasks/"+f.gate+"?peek=1")
	require.Contains(t, peek, `id="gate-note-`+f.gate+`-`+gmMark(t, f.db, f.gate)+`" type="text" name="note" maxlength="2000" autocomplete="off" data-live-skip placeholder="Your answer: the agent reads it" aria-label="Your answer to: Saturday night or Sunday morning?">`)
	require.Contains(t, peek, `title="`+rowsHintAnswer+`"`)
	plain := getHTMLBody(t, f.mux, "/console/tasks/"+f.plain+"?peek=1")
	require.Contains(t, plain, `placeholder="Note (optional): what was done" aria-label="Note on what was done (optional)">`)
	require.Contains(t, plain, `title="`+rowsHintGate+`"`)
}

// The answer is stored as the gate's note, the one the waiting agent reads,
// from each place; the gate is cleared by the owner, the event says the
// console did it, and the page the owner answered from comes back with no row
// to jump to. A held step's gate clears over its holder's claim, which stays.
func TestRowsGate_AnAnswerFromEachPlaceIsTheGatesNote(t *testing.T) {
	f := rowsSeed(t)
	for _, tc := range []struct {
		place, id, answer string
	}{
		{"tasks", f.gate, "Sunday morning,\n  before 08:00"},
		{"plans", f.ownGate, "Thursday night"},
		{"project", f.plain, ""}, // the one-click action: no field, no note
		{"now", f.held, "Green"},
		{"now", f.loose, "Keep them until March"},
	} {
		path := rowsDrawn()[tc.place]
		ask := rowsAsk(getHTMLBody(t, f.mux, path), tc.id)
		require.NotEmpty(t, ask, "%s %s", tc.place, tc.id)
		action, next, field, _ := rowsAnswer(t, ask)
		require.Equal(t, tc.answer != "", field != "", "%s: a field where there is a question to answer", tc.place)
		before := tkTaskByID(t, f.db, tc.id)
		landing := rowsPost(t, f.mux, action, next, rowsMark(t, ask), tc.answer)

		want := strings.Join(strings.Fields(tc.answer), " ")
		after := tkTaskByID(t, f.db, tc.id)
		require.False(t, after.Gate.Open(), "%s: the gate is cleared", tc.place)
		require.Equal(t, want, after.Gate.Note, "%s: the answer is the gate's note, on one line", tc.place)
		require.Equal(t, gateClearedByOwner, after.Gate.ClearedBy)
		require.Equal(t, before.ClaimedBy, after.ClaimedBy, "%s: an answer leaves the claim alone", tc.place)
		var detail struct {
			Gate struct {
				Note string `json:"note"`
				Open bool   `json:"open"`
			} `json:"gate"`
		}
		getJSON(t, f.mux, "/console/tasks/"+tc.id+"?format=json", &detail)
		require.Equal(t, want, detail.Gate.Note, "%s: the note reads back from the task", tc.place)
		require.False(t, detail.Gate.Open)

		evs := tkTransitions(t, f.db, tc.id)
		require.NotEmpty(t, evs)
		last := evs[len(evs)-1]
		require.Equal(t, "cleared", last.Payload["gate"], tc.place)
		require.Equal(t, "console", last.Payload["by"], tc.place)
		require.Empty(t, last.Session, "%s: a console action names no session", tc.place)

		back, err := url.Parse(rowsPlaces()[tc.place])
		require.NoError(t, err)
		require.Equal(t, back.Path, landing.Path, "%s: the page the owner answered from", tc.place)
		require.Empty(t, landing.Fragment, "%s: no row to jump to: the page stays where it was read", tc.place)
		require.NotEmpty(t, landing.Query().Get("notice"), tc.place)
		for key, vals := range back.Query() {
			require.Equal(t, vals[0], landing.Query().Get(key), "%s: the page's own query is kept", tc.place)
		}
		require.Empty(t, rowsAsk(getHTMLBody(t, f.mux, path), tc.id), "%s: an answered gate asks no more", tc.place)
	}
	require.Equal(t, f.holder, tkTaskByID(t, f.db, f.held).ClaimedBy, "the holder keeps the step whose gate was answered")
	require.Equal(t, core.TaskInProgress, tkTaskByID(t, f.db, f.held).Status)
	require.Equal(t, core.TaskDone, tkTaskByID(t, f.db, f.gate).Status, "a gate closes when it is handled")
}

// An empty answer still clears the gate, as tasks_update's gate_clear does:
// the field changes no rule of the route.
func TestRowsGate_AnEmptyAnswerStillClears(t *testing.T) {
	f := rowsSeed(t)
	ask := rowsAsk(getHTMLBody(t, f.mux, rowsPlaces()["tasks"]), f.ownGate)
	action, next, _, _ := rowsAnswer(t, ask)
	rowsPost(t, f.mux, action, next, rowsMark(t, ask), "   ")
	after := tkTaskByID(t, f.db, f.ownGate)
	require.False(t, after.Gate.Open())
	require.Empty(t, after.Gate.Note)
}

// Tasks keeps its place after a gate is handled: the answer returns to the
// list with no row named, so nothing scrolls, the handled gate leaves Needs
// you and the next gate is the row in its place. It used to land on the
// handled row, inside the folded Recently closed group.
func TestRowsTasks_TheNextGateTakesTheHandledOnesPlace(t *testing.T) {
	f := rowsSeed(t)
	const list = "/console/tasks?project=" + rowsProject + "&steps=1"
	page := getHTMLBody(t, f.mux, list)
	needs := tlGroupIDs(page, taskGroupNeeds)
	require.Equal(t, []string{f.gate, f.ownGate, f.held, f.plain, f.loose}, needs,
		"the gates on the owner, oldest first: a step an agent holds and a step nobody claims are gates while their own gate waits on the owner")
	action, next, _, _ := rowsAnswer(t, rowsAsk(page, f.gate))
	require.Equal(t, list, next)
	landing := rowsPost(t, f.mux, action, next, rowsMark(t, rowsAsk(page, f.gate)), "Sunday morning")
	require.Empty(t, landing.Fragment)
	after := getHTMLBody(t, f.mux, landing.Path+"?"+landing.RawQuery)
	require.Equal(t, []string{f.ownGate, f.held, f.plain, f.loose}, tlGroupIDs(after, taskGroupNeeds),
		"the next gate leads Needs you, where the handled one was")
	require.Contains(t, tlGroupIDs(after, taskGroupClosed), f.gate)
	require.NotEmpty(t, rowsAsk(after, f.ownGate), "and it asks its question at once")
	// The other row actions still land on their row.
	_, doneNext, _, ok := tlRowAction(tlRow(t, after, f.ready))
	require.True(t, ok)
	require.Equal(t, list+"#tl-"+f.ready, doneNext)
}

// A step a live claim holds, whose own gate waits on the owner, is a gate
// (ownerNeed): it is drawn in Needs you, not In progress, its line says what
// it waits for and who holds the step, and it takes the answer there, over
// its holder's claim, which stays.
func TestRowsTasks_AHeldStepsGateIsAnsweredInNeedsYou(t *testing.T) {
	f := rowsSeed(t)
	page := getHTMLBody(t, f.mux, rowsPlaces()["tasks"])
	require.Contains(t, tlGroupIDs(page, taskGroupNeeds), f.held)
	require.NotContains(t, tlGroupIDs(page, taskGroupInProgress), f.held)
	row := tlRow(t, page, f.held)
	require.Contains(t, row, "waits on you: choose the deploy color")
	require.Contains(t, row, "claimed by cc/rows-holder")
	_, _, _, inAct := tlRowAction(row)
	require.False(t, inAct, "the answer is the row's action: it offers no other")
	ask := rowsAsk(page, f.held)
	require.Contains(t, ask, "data-gate-answer", "the gate clears over its holder's claim, so the row takes the answer")
	require.NotContains(t, ask, "work-gate-lead", "the row's own line says who and what")
}

// What a live refresh must keep: the rows that carry a chip or an answer are
// keyed by their task, so the morph matches them by id and never by place;
// the answer field and the copied mark are left alone by the morph; and the
// field's id names its task, so a typed answer never carries to another.
func TestRowsLive_RowsAreKeyedAndTypedTextIsKept(t *testing.T) {
	f := rowsSeed(t)
	for place, path := range rowsDrawn() {
		page := getHTMLBody(t, f.mux, path)
		for _, m := range regexp.MustCompile(`<(div|li|tr)\b[^>]*\bdata-work-row>`).FindAllString(page, -1) {
			require.Regexp(t, ` id="[a-z-]*[0-9A-Z]{26}"`, m, "%s: a work row is keyed by its task", place)
		}
		for _, m := range regexp.MustCompile(`<div class="work-gate"[^>]*>`).FindAllString(page, -1) {
			require.Regexp(t, ` id="ask-[0-9A-Z]{26}" data-gate-ask="[0-9A-Z]{26}"`, m, place)
		}
		for _, m := range regexp.MustCompile(`<input class="gate-handle-note"[^>]*>`).FindAllString(page, -1) {
			require.Regexp(t, ` id="gate-answer-[0-9A-Z]{26}-[0-9a-f]{12}" `, m, place)
			require.Contains(t, m, " data-live-skip ", "%s: the morph leaves a typed answer alone", place)
		}
		fields := regexp.MustCompile(` id="(gate-answer-[0-9A-Z]{26})-[0-9a-f]{12}"`).FindAllStringSubmatch(page, -1)
		seen := map[string]bool{}
		for _, m := range fields {
			require.False(t, seen[m[1]], "%s: one answer field per task on a page", place)
			seen[m[1]] = true
		}
		chips := regexp.MustCompile(`class="copy-btn id-chip" data-copy="[0-9A-Z]{26}" data-work-id `).FindAllString(page, -1)
		require.NotEmpty(t, chips, place)
		require.Len(t, chips, strings.Count(page, `<span class="id-trail" data-live-skip hidden></span>`)-strings.Count(page, `item-copy-id`),
			"%s: every task's chip has its mark's place beside it, which the morph leaves alone", place)
	}
}

// A landed action's notice or error has a place of its own that is always in
// the page and keyed, so drawing one never shifts the page's root. Drawn as
// an unkeyed div ahead of the unkeyed root, it made the morph turn the root
// into the notice and build the whole page again, which emptied every field
// the owner had typed in and let a gate be cleared with no note.
func TestRowsFlash_ANoticeHasAKeyedSlotThatIsAlwaysThere(t *testing.T) {
	f := rowsSeed(t)
	const (
		empty   = `<div id="flash-slot"></div>`
		notice  = `<div id="flash-slot"><div class="section notice" role="status" data-flash="ok">Marked done.</div></div>`
		problem = `<div id="flash-slot"><div class="section login-err" role="alert" data-flash="error">Could not do that.</div></div>`
	)
	// around is the page's main area before the slot, and the start of what
	// follows it: the page's own root.
	around := func(page, slot string) (before, after string) {
		t.Helper()
		require.Equal(t, 1, strings.Count(page, slot), "one slot, drawn as %s", slot)
		require.Equal(t, 1, strings.Count(page, `id="flash-slot"`))
		main := page[strings.Index(page, "<main"):]
		parts := strings.SplitN(main, slot, 2)
		rest := strings.TrimSpace(parts[1])
		return parts[0], rest[:min(len(rest), 60)]
	}
	for place, path := range rowsPlaces() {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		before, root := around(getHTMLBody(t, f.mux, path), empty)
		require.True(t, strings.HasPrefix(root, "<"), "%s: the page's root follows the slot", place)
		for slot, flash := range map[string]string{notice: "notice=Marked+done.", problem: "error=Could+not+do+that."} {
			gotBefore, gotRoot := around(getHTMLBody(t, f.mux, path+sep+flash), slot)
			require.Equal(t, before, gotBefore, "%s: a notice adds nothing ahead of its slot", place)
			require.Equal(t, root, gotRoot, "%s: the page's root stands where it stood, right after the slot", place)
		}
		// The answer a live refresh or an in-place load morphs from carries it too.
		req := httptest.NewRequest(http.MethodGet, path+sep+"notice=Marked+done.", nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("X-Seam-Partial", "1")
		rr := do(f.mux, req)
		require.Equal(t, http.StatusOK, rr.Code)
		require.Contains(t, rr.Body.String(), notice, "%s: the patch answer", place)
	}
	require.Contains(t, string(consoleCSS), "\n#flash-slot { display: contents; }\n", "an empty slot draws no box and takes no space")
	require.Contains(t, string(shellJS), "main.querySelectorAll('[data-flash]')", "the shell still finds the notice, inside its slot, to show it as a toast")
}

// The script: c presses the chip of the row in focus, through the one copy
// handler, which asks the work rows first and tells them after; the mark is
// kept in this browser and nothing is posted.
func TestRowsScript_OneKeyOneHandlerNoServerWrite(t *testing.T) {
	shell := string(rowsJS)
	at := strings.Index(shell, "/* Work rows:")
	require.Equal(t, 0, at, "the work rows block opens rows.js")
	block := shell[:strings.Index(shell, "\n/* Rows: one row model")]
	for _, want := range []string{
		"var KEY = 'seamless-copied-ids';",
		"var ROW = '[data-work-row], details.step';",
		"var CHIP = '.copy-btn[data-work-id]';",
		"window.SeamRows = { copyFocused: copyFocused, holds: holds, copied: copied, paint: paint };",
		"return 'copied ' + ago(mark[0]) + ', not claimed yet';",
		"say('Copied the id of ' + titleOf(chip) + ' (' + id.slice(-8) + ')');",
		"say('Already ' + markWords(mark) + ': ' + titleOf(chip) + '. Press again to copy it again.', {",
		"document.addEventListener('seam:content-updated', paint);",
		"chip.click();",
	} {
		require.Contains(t, block, want)
	}
	for _, never := range []string{"fetch(", "XMLHttpRequest", "sendBeacon", ".submit(", "location."} {
		require.NotContains(t, block, never, "the copied mark is this browser's: the block writes nothing to the server")
	}
	// c is one registered key (keys.js): a shell key, so g then c stays a
	// chord (modal), c in a field types, and Cmd-C is the browser's.
	require.Contains(t, shell, "key: 'c', scope: 'shell', group: 'Rows',")
	require.Contains(t, shell, "run: function () { return window.SeamRows.copyFocused(); }")
	require.Equal(t, 1, strings.Count(shell, "key: 'c'"))
	require.NotContains(t, string(shellJS), "copyFocused")

	layout, err := templateFS.ReadFile("templates/layout.html")
	require.NoError(t, err)
	src := cspInlined(t, string(layout))
	require.Contains(t, src, "if (rows && rows.holds(btn)) return;")
	require.Contains(t, src, "copy(btn.getAttribute('data-copy'), function () { flash(btn); if (rows) rows.copied(btn); });")
	require.Contains(t, shell, "label: 'Copy the id of the row in focus, or of the task shown',", "the ? sheet's row")
	require.Contains(t, src, "btn.setAttribute('aria-label', btn.seamCopyLabel || 'Copy');", "a chip gets its own label back after the flash")
}

// The chip is always visible and at least 24 px tall; no rule hides a task's
// id until hover any more, on a plan's steps or in a table row.
func TestRowsCSS_TheChipIsAlwaysVisible(t *testing.T) {
	css := string(consoleCSS)
	chip := regexp.MustCompile(`(?s)\n\.id-chip\.copy-btn \{.*?\}`).FindString(css)
	require.Contains(t, chip, "min-height: 24px;")
	require.Contains(t, chip, "opacity: 1;", "a table row's hover-quiet rule (tr .copy-btn) is less specific, and loses")
	require.Contains(t, css, "tr .copy-btn { opacity: 0; }", "the other pages' quiet copy buttons are as they were")
	require.NotContains(t, css, ".step-row .copy-btn", "a step's id is the chip: nothing hides it")
	require.NotContains(t, css, ".step .meta .copy-btn")
	require.NotContains(t, css, ".tl-id")
	require.NotRegexp(t, `(?m)^\.id-trail[^{]*\{[^}]*display:`, css, "the mark's place stays hidden until it holds one")
	for _, rule := range []string{".work-gate ", ".work-gate-q ", ".work-gate-lead ", ".work-gate-ready ", ".id-trail "} {
		body := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(rule) + `\{[^}]*\}`).FindString(css)
		require.NotEmpty(t, body, rule)
		require.NotRegexp(t, `font-size: [0-9]`, body, "%s: sizes are the stylesheet's tokens", rule)
		require.NotContains(t, body, "color-mix(", rule)
		require.NotContains(t, body, "var(--text-2xs)", "%s: no new text under 12 px", rule)
	}
}

// The reference says what is true now: c in the keyboard table, the chip on
// every task row, and the gate's question and answer in the lists.
func TestRowsDocs_TheReferenceSaysWhatTheRowsDo(t *testing.T) {
	doc, err := os.ReadFile("../../docs-src/reference/console.md")
	require.NoError(t, err)
	ref := strings.Join(strings.Fields(string(doc)), " ") // the prose wraps
	require.Contains(t, ref, "| `c` | Copy the id of the row in focus (a task's whole id,")
	require.NotContains(t, ref, "elsewhere a copy button beside it stays quiet until you hover or focus the row", "a task's id is no longer quiet until hover")
	require.Contains(t, ref, "copied 3m ago, not claimed yet")
	require.Contains(t, ref, "Your answer: the agent reads it")
}
