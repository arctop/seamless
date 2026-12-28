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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

// Home: the queue, decided in place (plan:console-next I2; inbox.go).

var (
	hmHeadRe = regexp.MustCompile(`<span class="home-count" title="[^"]*" aria-label="(\d+) needs? you"><strong>(\d+)</strong> needs? you</span>`)
	hmRowRe  = regexp.MustCompile(`(?s)<a class="rail-item gardener-row home-row( selected)?" id="([^"]+)" href="([^"]+)" data-row\s+data-home-id="([^"]+)" data-title="([^"]*)" data-context="([^"]*)"( data-blocking)?`)
	hmLaneRe = regexp.MustCompile(`(?s)<section class="rail-group" id="hq-lane-(\w+)" data-home-lane="\w+"[^>]*>(.*?)</section>`)
	hmFormRe = regexp.MustCompile(`(?s)<form method="post" action="([^"]+)"[^>]*>(.*?)</form>`)
	hmFieldR = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
)

// hmRow is a rail row as the page draws it.
type hmRow struct {
	Dom, Href, ID, Title, Label, Lane string
	Selected, Blocking                bool
}

// hmRows reads the rail: every row, lane by lane, in the order drawn.
func hmRows(t *testing.T, page string) []hmRow {
	t.Helper()
	var out []hmRow
	for _, lane := range hmLaneRe.FindAllStringSubmatch(page, -1) {
		for _, m := range hmRowRe.FindAllStringSubmatch(lane[2], -1) {
			out = append(out, hmRow{Selected: m[1] != "", Dom: m[2], Href: html.UnescapeString(m[3]), ID: html.UnescapeString(m[4]),
				Title: html.UnescapeString(m[5]), Label: html.UnescapeString(m[6]), Blocking: m[7] != "", Lane: lane[1]})
		}
	}
	return out
}

func hmRowOf(t *testing.T, rows []hmRow, id string) hmRow {
	t.Helper()
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no row %s among %v", id, rows)
	return hmRow{}
}

// hmForm is a decision's form in the pane: its route and its hidden fields.
type hmForm struct {
	Action string
	Fields url.Values
	Body   string
}

func hmForms(page string) []hmForm {
	at := strings.Index(page, `<footer class="home-actions"`)
	if at < 0 {
		return nil
	}
	var out []hmForm
	for _, m := range hmFormRe.FindAllStringSubmatch(page[at:], -1) {
		f := hmForm{Action: html.UnescapeString(m[1]), Fields: url.Values{}, Body: m[2]}
		for _, in := range hmFieldR.FindAllStringSubmatch(m[2], -1) {
			f.Fields.Add(html.UnescapeString(in[1]), html.UnescapeString(in[2]))
		}
		out = append(out, f)
	}
	return out
}

func hmFormTo(t *testing.T, page, action string) hmForm {
	t.Helper()
	for _, f := range hmForms(page) {
		if f.Action == action {
			return f
		}
	}
	t.Fatalf("no form posts to %s; forms: %v", action, hmForms(page))
	return hmForm{}
}

// hmLanded is where a followed decision lands, and its notice or error.
func hmLanded(t *testing.T, rr *httptest.ResponseRecorder) (path, notice, errMsg string) {
	t.Helper()
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	return u.Path, u.Query().Get("notice"), u.Query().Get("error")
}

func hmGate(t *testing.T, c *ndConsole, title, what, decision string, at time.Time) string {
	t.Helper()
	return ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: title, Kind: core.TaskKindGate, CreatedAt: at,
		Gate: core.TaskGate{Who: "owner", What: what, Decision: decision}})
}

// The head's number is the one count: what the sidebar's queues add up to and
// what the tab's title counts, at every level.
// The blocking rows are that many, and they are the first two lanes.
func TestHome_TheHeadIsTheOneCount(t *testing.T) {
	for _, lvl := range []level{levelBasic, levelStandard, levelAdvanced} {
		t.Run(lvl.String(), func(t *testing.T) {
			feats := ndAllOn
			feats.FamilyFences = true
			c := ndNew(t, lvl.String(), feats)
			ndFixture(t, c)
			fpSeed(t, c.db, "example-web")

			page := sbPage(t, c.mux, homePath)
			m := hmHeadRe.FindStringSubmatch(page)
			require.NotNil(t, m, "the head draws its number")
			require.Equal(t, m[1], m[2])
			head, err := strconv.Atoi(m[2])
			require.NoError(t, err)
			require.Equal(t, ndRead(t, c.mux).Count, head, "in JSON too")

			require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: head}, sbBadges(t, page)[homePath], "and Home's row in the sidebar")
			queue := sbPage(t, c.mux, homeItemsPath)
			require.Equal(t, m[0], hmHeadRe.FindString(queue), "and the queue's head, the same words")
			require.Regexp(t, `class="home-all" href="`+homeItemsPath+`/[^"]+"`, page, "Home leads to all of it, with something to decide open")
			frame, _ := atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
			require.Equal(t, head, atSum(frame.Needs), "and what the tab's title counts")

			blocking := 0
			for _, r := range hmRows(t, queue) {
				if r.Blocking {
					blocking++
					require.Contains(t, []string{homeLaneWaiting, homeLaneLoose}, r.Lane, r.ID)
				} else {
					require.Contains(t, []string{homeLaneOthers, homeLaneTend}, r.Lane, r.ID)
				}
			}
			require.Equal(t, head, blocking, "a row is a decision: the head counts the rows that block")
		})
	}
}

// The lanes: what an agent or a plan waits on the owner for, oldest first
// after what ends by itself (TestHome_WhatEndsByItselfComesFirst);
// the loose ends; the gates on someone else, one line; and housekeeping, one
// line per group. Each row is a link to its own address with a stable id, and
// none is open on the bare address.
func TestHome_TheLanes(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	page := sbPage(t, c.mux, homeItemsPath)
	rows := hmRows(t, page)

	byLane := map[string][]string{}
	for _, r := range rows {
		byLane[r.Lane] = append(byLane[r.Lane], r.Label)
		require.Equal(t, homeItemsPath+"/"+r.ID, r.Href)
		require.Equal(t, homeDom(r.ID), r.Dom, "a stable id: a live refresh keeps the row and its focus by it")
	}
	require.ElementsMatch(t, []string{"Held write", "Lock declaration", "Gate", "Plan to approve"}, byLane[homeLaneWaiting])
	require.ElementsMatch(t, []string{"Claim lapsed", "In progress, no claim"}, byLane[homeLaneLoose])
	require.Equal(t, []string{"Housekeeping", "Housekeeping"}, byLane[homeLaneTend], "mishaps and gardener proposals, one line each")
	require.Equal(t, []string{"Waiting on others"}, byLane[homeLaneOthers])
	require.Equal(t, homeLaneTend, hmRowOf(t, rows, homeTendPrefix+needMishaps).Lane)
	require.Equal(t, homeLaneTend, hmRowOf(t, rows, homeTendPrefix+needProposals).Lane)
	require.Equal(t, homeLaneLoose, hmRowOf(t, rows, needs.ItemID(needs.Lapsed, s.lapsedID)).Lane)
	require.NotContains(t, page, s.otherGateID, "a gate on someone else does not wait on the owner: a line, never a row of its own")

	for _, r := range rows {
		require.False(t, r.Selected, "%s: the bare address opens no row", r.ID)
	}
	require.Contains(t, page, `data-home-brief="`, "the pane is the briefing")
	require.Contains(t, page, `data-base="`+homeItemsPath+`" data-rest="`+homeItemsPath+`"`, "the browser's Back finds the items and the briefing in place")
	require.Contains(t, page, `<a class="btn small home-back" href="`+homePath+`">`, "and Home is one press away")
	one := sbPage(t, c.mux, rows[1].Href)
	for _, r := range hmRows(t, one) {
		require.Equal(t, r.ID == rows[1].ID, r.Selected, "%s: an item's own address opens that one", r.ID)
	}
	require.Contains(t, one, `data-home-item="`+rows[1].ID+`"`)
	order := regexp.MustCompile(`data-home-order="([^"]*)"`).FindStringSubmatch(page)
	require.NotNil(t, order)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	require.Equal(t, strings.Join(ids, " "), html.UnescapeString(order[1]), "the order the server draws, for the held rail")

	// The lanes are oldest first, whatever the kind.
	old := hmGate(t, c, "The oldest ask", "decide", "", time.Now().UTC().Add(-90*24*time.Hour))
	rows = hmRows(t, sbPage(t, c.mux, homeItemsPath))
	require.Equal(t, needs.ItemID(needs.Gates, old), rows[0].ID)
}

// A gate is drawn as its question, with what the answer releases and the
// answer field; its form posts to the task's own route with the gate's mark,
// and asks once more while the answer is empty.
func TestHome_AGateIsItsQuestion(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	gate := hmGate(t, c, "Pick the change window", "pick the night", "Saturday night or Sunday morning?", time.Now().UTC().Add(-time.Hour))
	held := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Run the migration", DependsOn: []string{gate}})
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Verify the restore", DependsOn: []string{held}})
	id := needs.ItemID(needs.Gates, gate)

	for _, path := range []string{homeItemsPath + "/" + id, homeItemsPath + "/" + id + "?reader=1"} {
		page := sbPage(t, c.mux, path)
		require.Contains(t, page, `<span class="home-ask-label">The agent asks</span>`, path)
		require.Contains(t, page, "Saturday night or Sunday morning?")
		at := strings.Index(page, "Your answer releases")
		require.Greater(t, at, 0, "what the answer releases")
		require.Contains(t, page[at:], "<li>Run the migration</li>")
		require.Contains(t, page, "And, further down the chain")
		require.Contains(t, page, "<li>Verify the restore</li>", "a title, without a status that is only open")
		require.NotContains(t, page, ">The task is<")

		mark := store.GateMark(core.TaskGate{Who: "owner", What: "pick the night", Decision: "Saturday night or Sunday morning?"})
		f := hmFormTo(t, page, "/console/tasks/"+gate+"/gate/clear")
		require.Equal(t, mark, f.Fields.Get("mark"), "the form names the question it shows")
		require.Equal(t, id, f.Fields.Get(homeItemField))
		require.True(t, strings.HasPrefix(f.Fields.Get(homeHashField), "sha256:"))
		require.Contains(t, f.Body, `id="home-note-`+mark+`" name="note"`, "the field's id carries the mark: another question gets another field")
		require.Contains(t, f.Body, `data-reader-key="a"`)
		require.Contains(t, f.Body, `data-confirm-unless="note"`, "an empty answer asks once more")
		require.Contains(t, f.Body, `data-confirm="Send no answer? The agent reads an empty note, and the console cannot take this back."`,
			"which is what it asks: without the question the empty answer would post")
		require.Contains(t, page, homeFinal, "the pane says there is no undo before a key is pressed")
	}
	// The fragment is the pane alone.
	frag := sbPage(t, c.mux, homeItemsPath+"/"+id+"?reader=1")
	require.NotContains(t, frag, "<nav")
	require.True(t, strings.HasPrefix(strings.TrimSpace(frag), `<article class="reader-sheet home-sheet"`))
}

// A decision posts to the item's own route and lands on Home at the next
// item, with the route's own notice; the answer is the gate's note.
func TestHome_ADecisionLandsOnTheNextItem(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	now := time.Now().UTC()
	first := hmGate(t, c, "First question", "answer one", "One or two?", now.Add(-2*time.Hour))
	second := hmGate(t, c, "Second question", "answer two", "", now.Add(-time.Hour))
	id, nextID := needs.ItemID(needs.Gates, first), needs.ItemID(needs.Gates, second)

	page := sbPage(t, c.mux, homeItemsPath+"/"+id)
	f := hmFormTo(t, page, "/console/tasks/"+first+"/gate/clear")
	require.Equal(t, nextID, f.Fields.Get(homeNextField), "the row below opens next")
	f.Fields.Set("note", "Two")
	path, notice, errMsg := hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.Equal(t, homeItemsPath+"/"+nextID, path, "the next item opens")
	require.Equal(t, "Answered: the gate is done.", notice, "the route's own words")
	got := tkTaskByID(t, c.db, first)
	require.False(t, got.Gate.Open())
	require.Equal(t, "Two", got.Gate.Note)

	// The last row lands on the queue itself, and the cleared one is listed
	// as decided, by the owner, with no Undo offered.
	page = sbPage(t, c.mux, path)
	f = hmFormTo(t, page, "/console/tasks/"+second+"/gate/clear")
	require.Empty(t, f.Fields.Get(homeNextField), "nothing is left to open")
	path, _, errMsg = hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.Equal(t, homeItemsPath, path, "the queue, which lists what was decided")
	page = sbPage(t, c.mux, homeItemsPath)
	require.Contains(t, page, "Recently decided")
	require.Contains(t, page, "Gate cleared: First question")
	require.Contains(t, page, `<span class="grr-meta">by you`)
	require.Contains(t, page, ">no undo</span>")
	require.NotContains(t, page, `/undo"`, "no route takes a clearing back, and none is offered")
	require.Contains(t, page, "Nothing waits on you")

	// A request that does not follow gets the same landing as a redirect.
	third := hmGate(t, c, "Third question", "answer three", "", now)
	page = sbPage(t, c.mux, homeItemHref(needs.ItemID(needs.Gates, third)))
	f = hmFormTo(t, page, "/console/tasks/"+third+"/gate/clear")
	rr := postForm(c.mux, f.Action, f.Fields.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), homeItemsPath+"?notice="), rr.Header().Get("Location"))
}

// When the item changed after the pane was drawn, nothing is decided and the
// owner lands on the item as it stands: the hash the form carries no longer
// names it. A kind whose route compares nothing of its own is covered too.
func TestHome_AChangedItemIsRefused(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ctx := context.Background()
	s := ndFixture(t, c)

	// A plan whose note changed after it was read.
	note := ndCapture(t, c.mgr, "example-ops", "cutover", plans.StatusPresented)
	planID := needs.ItemID(needs.Plans, note.ID)
	page := sbPage(t, c.mux, homeItemsPath+"/"+planID)
	f := hmFormTo(t, page, planApproveHref("example-ops", "cutover"))
	_, err := c.mgr.MutateNote(ctx, note.FilePath, func(_ context.Context, n core.Note) (core.Note, error) {
		n.Body = "# cutover\n\nand a step nobody read"
		return n, nil
	})
	require.NoError(t, err)
	path, notice, errMsg := hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Equal(t, homeItemsPath+"/"+planID, path, "the owner lands on the item itself")
	require.Empty(t, notice)
	require.Contains(t, errMsg, "Nothing was decided: this changed after the page showed it.")
	after, ok, err := store.NoteByID(ctx, c.db, note.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, plans.StatusPresented, plans.StatusFromTags(after.Tags), "nothing was written")
	// Read again, it shows the new text and can be approved.
	page = sbPage(t, c.mux, path)
	require.Contains(t, page, "and a step nobody read")
	f = hmFormTo(t, page, planApproveHref("example-ops", "cutover"))
	path, _, errMsg = hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.NotEqual(t, homeItemsPath+"/"+planID, path)
	after, _, err = store.NoteByID(ctx, c.db, note.ID)
	require.NoError(t, err)
	require.Equal(t, plans.StatusApproved, plans.StatusFromTags(after.Tags))

	// A gate whose question changed: the hash moves, and so does the mark.
	gateID := needs.ItemID(needs.Gates, s.gateID)
	f = hmFormTo(t, sbPage(t, c.mux, homeItemsPath+"/"+gateID), "/console/tasks/"+s.gateID+"/gate/clear")
	what, decision := "sign the renewal", "For one year or three?"
	_, err = store.UpdateTaskDetailed(ctx, c.db, s.gateID, store.TaskPatch{Gate: &store.TaskGatePatch{What: &what, Decision: &decision}}, "", time.Now().UTC())
	require.NoError(t, err)
	f.Fields.Set("note", "yes")
	path, _, errMsg = hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Equal(t, homeItemsPath+"/"+gateID, path)
	require.NotEmpty(t, errMsg)
	require.True(t, tkTaskByID(t, c.db, s.gateID).Gate.Open(), "an answer reaches only the question it was typed under")
	// With the hash of the item as it stands and the old mark, the store's
	// own compare still refuses, inside the clearing's transaction.
	now := hmFormTo(t, sbPage(t, c.mux, homeItemsPath+"/"+gateID), "/console/tasks/"+s.gateID+"/gate/clear")
	f.Fields.Set(homeHashField, now.Fields.Get(homeHashField))
	path, _, errMsg = hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Equal(t, homeItemsPath+"/"+gateID, path)
	require.Contains(t, errMsg, "Nothing was stored")
	require.True(t, tkTaskByID(t, c.db, s.gateID).Gate.Open())

	// A claim released elsewhere meanwhile: the route says what it always
	// says, and the answer lands on Home.
	lapsed := needs.ItemID(needs.Lapsed, s.lapsedID)
	f = hmFormTo(t, sbPage(t, c.mux, homeItemsPath+"/"+lapsed), "/console/tasks/"+s.lapsedID+"/release")
	_, err = store.ForceReleaseTask(ctx, c.db, s.lapsedID, time.Now().UTC())
	require.NoError(t, err)
	path, notice, _ = hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.True(t, strings.HasPrefix(path, homePath), path)
	require.Equal(t, "Nothing to release: the task is not in progress.", notice)
}

// The three fields mean something only on a route that settles a decision
// of the item they name: posted anywhere else the route answers as it does
// for every other caller.
func TestHome_TheFieldsDecideNothingByThemselves(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	gateID := needs.ItemID(needs.Gates, s.gateID)
	f := hmFormTo(t, sbPage(t, c.mux, homeItemsPath+"/"+gateID), "/console/tasks/"+s.gateID+"/gate/clear")

	// The gate's fields on another task's release: not this item's route.
	body := url.Values{homeItemField: {gateID}, homeHashField: {"sha256:wrong"}, homeNextField: {""}}
	path, notice, _ := hmLanded(t, dcFollow(c.mux, "/console/tasks/"+s.claimlessID+"/release", body.Encode()))
	require.Equal(t, "/console/tasks/"+s.claimlessID, path, "the route's own landing")
	require.Equal(t, "Released the claim.", notice)

	// No route decides several kinds, and Home has none of its own.
	for _, p := range []string{homePath, homeItemsPath + "/" + gateID} {
		rr := postForm(c.mux, p, f.Fields.Encode())
		require.Equal(t, http.StatusMethodNotAllowed, rr.Code, "POST %s", p)
	}
	require.True(t, tkTaskByID(t, c.db, s.gateID).Gate.Open())

	// A wrong hash on the item's own route is refused before the handler.
	f.Fields.Set(homeHashField, "sha256:wrong")
	path, _, errMsg := hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Equal(t, homeItemsPath+"/"+gateID, path)
	require.NotEmpty(t, errMsg)
	require.True(t, tkTaskByID(t, c.db, s.gateID).Gate.Open())
}

// Every decision the pane offers posts to the route the model's table names
// for it (needPost), which Register mounts as an owner POST; a decision whose
// route takes a passkey or an approver key is a link to the item's page.
func TestHome_DecisionsGoThroughTheirOwnRoutes(t *testing.T) {
	feats := ndAllOn
	feats.FamilyFences = true
	c := ndNew(t, "advanced", feats)
	ndFixture(t, c)
	fpSeed(t, c.db, "example-web")
	rows := hmRows(t, sbPage(t, c.mux, homeItemsPath))
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Lane == homeLaneTend || r.Lane == homeLaneOthers {
			continue
		}
		page := sbPage(t, c.mux, r.Href+"?reader=1")
		forms := hmForms(page)
		require.NotEmpty(t, forms, "%s is decided in place in this fixture", r.ID)
		for _, f := range forms {
			_, pattern := c.mux.Handler(httptest.NewRequest(http.MethodPost, f.Action, nil))
			require.True(t, strings.HasPrefix(pattern, "POST /console/"), "%s posts to a registered POST: %q", r.ID, pattern)
			require.NotContains(t, pattern, "inbox", "and never to a route of Home's")
			require.Equal(t, r.ID, f.Fields.Get(homeItemField))
			require.NotEmpty(t, f.Fields.Get(homeHashField))
			require.Contains(t, f.Body, `data-reader-key="`, r.ID)
			if !strings.HasSuffix(f.Action, "/gate/clear") {
				require.Contains(t, f.Body, `data-confirm="`, "%s: a decision no route takes back asks first", r.ID)
			}
		}
		seen[r.Label] = true
	}
	for _, want := range []string{"Held write", "Lock declaration", "Gate", "Plan to approve", "Proposed task", "Claim lapsed", "In progress, no claim"} {
		require.True(t, seen[want], want)
	}

	// A proposed task's approval names its content hash, as its own page does.
	var proposed hmRow
	for _, r := range rows {
		if r.Label == "Proposed task" {
			proposed = r
		}
	}
	f := hmFormTo(t, sbPage(t, c.mux, proposed.Href+"?reader=1"), approveAction)
	thing := strings.TrimPrefix(proposed.ID, needs.Proposed+":")
	require.Equal(t, "1", f.Fields.Get("confirm"))
	require.Equal(t, thing, f.Fields.Get("approve"))
	require.NotEmpty(t, f.Fields.Get("hash."+thing))
	path, notice, errMsg := hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.True(t, strings.HasPrefix(path, homePath), path)
	require.NotEmpty(t, notice)
}

// A ceremony is a link: with a passkey required, a proposed task opens its
// own page; an access request opens its page whatever the tier; and a held
// write the pane shows only part of is released on its page, read whole.
func TestHome_CeremoniesOpenTheirOwnPage(t *testing.T) {
	item := func(kind, sub string, tier needs.Tier) needs.Item {
		it := needs.Item{ID: needs.ItemID(kind, "01T"), Kind: kind, Thing: "01T", Project: "example-ops",
			Decisions: needs.DecisionsFor(kind, sub, tier)}
		require.NoError(t, it.Seal())
		return it
	}
	byName := func(ds []homeDecision) map[string]homeDecision {
		out := map[string]homeDecision{}
		for _, d := range ds {
			out[d.Name] = d
		}
		return out
	}
	for _, tc := range []struct {
		kind, sub string
		tier      needs.Tier
		links     []string
		forms     []string
	}{
		{needs.Access, "lock", needs.Tier{}, []string{needs.Approve}, []string{needs.Deny}},
		{needs.Access, "grant", needs.Tier{Advisory: true}, []string{needs.Approve}, []string{needs.Deny}},
		{needs.Proposed, "", needs.Tier{PeerAuth: true}, []string{needs.Approve}, nil},
		{needs.Proposed, "", needs.Tier{}, nil, []string{needs.Approve}},
		{needs.Warrants, "", needs.Tier{}, []string{needs.Sign}, []string{needs.Decline}},
		{needs.Conversation, "", needs.Tier{}, []string{needs.Open}, []string{needs.Deny}},
		{needs.Device, "", needs.Tier{}, []string{needs.Approve}, []string{needs.Deny}},
		{needs.Held, "", needs.Tier{}, nil, []string{needs.Release, needs.Discard}},
	} {
		it := item(tc.kind, tc.sub, tc.tier)
		ds, final := homeDecisions(it, "", nil)
		require.Equal(t, homeFinalAsks, final, "no answer is typed on any of these, so none is promised to go unasked")
		got := byName(ds)
		require.Len(t, got, len(tc.links)+len(tc.forms), "%s %s", tc.kind, tc.sub)
		for _, name := range tc.links {
			d := got[name]
			require.Empty(t, d.Post, "%s %s is made on its own page", tc.kind, name)
			require.Equal(t, needScreen(it), d.Href)
			require.NotEmpty(t, d.Proof)
			require.Empty(t, d.Fields)
		}
		for _, name := range tc.forms {
			d := got[name]
			require.Equal(t, needPost(it, name), d.Post, "%s %s", tc.kind, name)
			require.NotEmpty(t, d.Confirm, "%s %s asks first", tc.kind, name)
		}
	}

	// A held write shown in part is read whole before it is released.
	held := item(needs.Held, "", needs.Tier{})
	ds, _ := homeDecisions(held, "", []needs.Fact{{Name: "text", Value: "the first part", Cut: true}})
	got := byName(ds)
	require.Empty(t, got[needs.Release].Post, "no release of what was not read")
	require.Equal(t, needScreen(held), got[needs.Release].Href)
	require.NotEmpty(t, got[needs.Discard].Post, "discarding needs no reading")
}

// What an approval lets through is shown whole or the approval is made on
// the item's page. The text's short copy on the item says nothing of that
// where the whole was read; an update's changes and a plan's opening do.
func TestHome_NothingIsApprovedInPart(t *testing.T) {
	fact := func(name string, cut bool) needs.Fact { return needs.Fact{Name: name, Value: "words", Cut: cut} }
	for _, tc := range []struct {
		name, kind string
		facts      []needs.Fact
		posts      bool
	}{
		{"a write whole", needs.Held, []needs.Fact{fact("content", true), fact("text", false)}, true},
		{"a write cut", needs.Held, []needs.Fact{fact("content", true), fact("text", true)}, false},
		{"a write in its short form", needs.Held, []needs.Fact{fact("content", true)}, false},
		{"an update whose changes are cut", needs.Held, []needs.Fact{fact("text", false), {Name: "diff", Values: []string{"+a"}, Cut: true}}, false},
		{"an update whole", needs.Held, []needs.Fact{fact("text", false), {Name: "diff", Values: []string{"+a"}}}, true},
		{"a task whole", needs.Proposed, []needs.Fact{fact("body", true), fact("text", false)}, true},
		{"a task cut", needs.Proposed, []needs.Fact{fact("body", true), fact("text", true)}, false},
		{"a plan whole", needs.Plans, []needs.Fact{fact("opening", true), fact("body", false)}, true},
		{"a plan cut", needs.Plans, []needs.Fact{fact("opening", false), fact("body", true)}, false},
		{"a plan's opening alone", needs.Plans, []needs.Fact{fact("opening", false)}, false},
	} {
		it := needs.Item{ID: needs.ItemID(tc.kind, "01T"), Kind: tc.kind, Thing: "01T", Project: "example-ops", Decisions: needs.DecisionsFor(tc.kind, "", needs.Tier{})}
		require.NoError(t, it.Seal())
		ds, _ := homeDecisions(it, "", tc.facts)
		for _, d := range ds {
			if !homeAffirms(d.Name) {
				require.NotEmpty(t, d.Post, "%s: a refusal needs no reading", tc.name)
				continue
			}
			require.Equal(t, tc.posts, d.Post != "", tc.name)
			if !tc.posts {
				require.Equal(t, needScreen(it), d.Href, tc.name)
				require.Equal(t, homeOnlyPart, d.Title, tc.name)
				require.Empty(t, d.Fields, tc.name)
			}
		}
	}
}

// An agent's words are drawn as the agent's words, escaped; and a held write
// is drawn whole, above its Release.
func TestHome_AnAgentsWordsAreEscaped(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	evil := `<script>alert(1)</script><img src=x onerror=alert(2)>`
	gate := hmGate(t, c, "A title "+evil, "what "+evil, "ask "+evil, time.Now().UTC())
	ndHeld(t, c.db, "example-ops")
	for _, path := range []string{homePath, homePath + "?card=" + url.QueryEscape(needs.ItemID(needs.Gates, gate)), homeItemsPath, homeItemsPath + "/" + needs.ItemID(needs.Gates, gate), homeItemsPath + "/" + needs.ItemID(needs.Gates, gate) + "?reader=1"} {
		page := sbPage(t, c.mux, path)
		main := page
		if at := strings.Index(page, `<div class="lib-page home-page"`); at >= 0 {
			main = page[at:]
			if end := strings.Index(main, "<script"); end >= 0 {
				main = main[:end]
			}
		}
		require.NotContains(t, main, "<script>alert(1)", path)
		require.NotContains(t, main, "<img src=x", path)
		require.Contains(t, main, "&lt;script&gt;alert(1)&lt;/script&gt;", path)
	}
	var held hmRow
	for _, r := range hmRows(t, sbPage(t, c.mux, homeItemsPath)) {
		if r.Label == "Held write" {
			held = r
		}
	}
	page := sbPage(t, c.mux, held.Href+"?reader=1")
	text := strings.Index(page, "The write, as it would land")
	release := strings.Index(page, `/release"`)
	require.Greater(t, text, 0)
	require.Greater(t, release, text, "the write is read above its Release")
	require.Contains(t, page, "<pre tabindex=\"0\">a held body</pre>")
}

// An address that names nothing waiting says so: never a 404, and never
// another item in its place, so a key pressed a moment later decides nothing
// the owner did not read. The bare address is the only one that chooses.
func TestHome_WhatNoLongerWaitsSaysSo(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	gone := homeItemsPath + "/" + needs.ItemID(needs.Gates, "01NOSUCHTASK")
	for _, path := range []string{gone, gone + "?reader=1", homeItemsPath + "/tend:nothing?reader=1", homeItemsPath + "/" + needs.ItemID(needs.Gates, s.otherGateID)} {
		page := sbPage(t, c.mux, path)
		require.Contains(t, page, "This no longer waits on you", path)
		require.Contains(t, page, "data-home-gone", path)
		require.Empty(t, hmForms(page), "%s: nothing to decide", path)
		require.Contains(t, page, `data-reader-key="a"`, "the key opens the next item")
		require.Contains(t, page, "Open the next item")
	}
	for _, r := range hmRows(t, sbPage(t, c.mux, gone)) {
		require.False(t, r.Selected, "%s: no row is opened in its place", r.ID)
	}
}

// An empty queue is a good state. While nothing at all is recorded the page
// says how it fills, from the shared empty partial; once something is, the
// pane is the briefing, and housekeeping alone opens nothing.
func TestHome_AnEmptyQueueIsAGoodState(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	require.NoError(t, store.MarkConsoleWelcomed(context.Background(), c.db)) // the getting-started path is firstrun_path_test.go's
	for _, path := range []string{homePath, homeItemsPath} {
		page := sbPage(t, c.mux, path)
		require.Contains(t, page, `data-empty="home"`, path)
		require.Contains(t, page, `<p class="blank-what">Nothing waits on you.</p>`, path)
		require.NotContains(t, page, `class="lib-layout"`, path)
		require.NotContains(t, page, `class="home-grid"`, path)
		require.NotContains(t, page, `class="home-count"`, "%s: no number where nothing is counted", path)
		require.Empty(t, hmRows(t, page), path)
	}
	require.Contains(t, sbPage(t, c.mux, homeItemsPath), `<span class="mv2-count">Nothing waits on you</span>`)

	ndMishap(t, c.db, "example-ops", "other: a report", time.Now().UTC().Add(-time.Minute))
	// Home is calm, with housekeeping as one quiet line under the day.
	page := sbPage(t, c.mux, homePath)
	require.NotContains(t, page, `data-empty="home"`)
	require.Contains(t, page, `data-home-calm`)
	require.Contains(t, page, `<h2>Nothing waits on you</h2>`)
	require.Regexp(t, `(?s)<nav class="home-tend" id="home-tend".*?href="`+mishapsPath+`"`, page, "the line leads to the screen that tends it")
	require.NotContains(t, page, `class="home-count"`, "housekeeping is never counted")
	require.NotContains(t, page, `id="home-card"`, "and never a card")
	page = sbPage(t, c.mux, homeItemsPath)
	rows := hmRows(t, page)
	require.Len(t, rows, 1)
	require.Equal(t, homeLaneTend, rows[0].Lane)
	require.False(t, rows[0].Selected, "housekeeping is not opened for the owner")
	require.NotContains(t, page, `data-empty="home"`)
	require.Contains(t, page, `data-home-brief="`+spanNever+`"`, "the pane is the briefing")
	require.Contains(t, page, `<span class="mv2-count">Nothing waits on you</span>`, "housekeeping is never counted")

	// The line opens like any row, and leads to the screen that tends it.
	page = sbPage(t, c.mux, rows[0].Href+"?reader=1")
	require.Contains(t, page, `href="`+mishapsPath+`" data-no-panel data-reader-key="a"`)
	require.Contains(t, page, "No agent waits on this")
	require.Empty(t, hmForms(page))
}

// What the reader may not see stays unseen: a locked project's gate is no
// row, no pane and no line of Recently decided.
func TestHome_ALockedProjectIsAbsent(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	id := mustID(t)
	require.NoError(t, store.CreateTask(ctx, lc.db, core.Task{ID: id, ProjectSlug: lockedSlug, Title: "gate " + lockedSecret,
		Kind: core.TaskKindGate, Status: core.TaskOpen, Gate: core.TaskGate{Who: "owner", What: "decide " + lockedSecret},
		CreatedAt: now, UpdatedAt: now}))
	open := mustID(t)
	require.NoError(t, store.CreateTask(ctx, lc.db, core.Task{ID: open, ProjectSlug: openSlug, Title: "an open gate",
		Kind: core.TaskKindGate, Status: core.TaskOpen, Gate: core.TaskGate{Who: "owner", What: "decide"},
		CreatedAt: now, UpdatedAt: now}))
	get := func(path string) string {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		rr := lc.do(req)
		require.Equal(t, http.StatusOK, rr.Code, path)
		return rr.Body.String()
	}
	page := get(homePath)
	require.Contains(t, page, "an open gate")
	require.NotContains(t, page, lockedSecret)
	require.NotContains(t, page, id)
	for _, path := range []string{homeItemsPath + "/" + needs.ItemID(needs.Gates, id), homeItemsPath + "/" + needs.ItemID(needs.Gates, id) + "?reader=1"} {
		page = get(path)
		require.NotContains(t, page, lockedSecret, path)
		require.Contains(t, page, "This no longer waits on you", "a locked project's item is as one that does not exist")
	}
}

// Levels only remove: Home opens at every level, and a row whose own screen
// the level does not offer keeps its decision and loses only the link.
func TestHome_LevelsOnlyRemove(t *testing.T) {
	for _, lvl := range []string{"basic", "standard", "advanced"} {
		c := ndNew(t, lvl, ndAllOn)
		s := ndFixture(t, c)
		page := sbPage(t, c.mux, homeItemsPath+"/"+needs.ItemID(needs.Gates, s.gateID))
		require.NotContains(t, page, "level-banner", "%s: Home is a Basic screen", lvl)
		require.NotEmpty(t, hmForms(page), lvl)
		require.Len(t, hmRows(t, page), 9, lvl)
	}
	// It leads the sidebar at every level, and its row says its count.
	for _, lvl := range []string{"basic", "standard", "advanced"} {
		c := ndNew(t, lvl, ndAllOn)
		ndFixture(t, c)
		page := sbPage(t, c.mux, homePath)
		badge, onNav := sbBadges(t, page)[homePath]
		require.True(t, onNav, lvl)
		require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: 6}, badge, lvl)
	}
	home := knownScreens()[0]
	require.Equal(t, homeScreenID, home.ID)
	require.Equal(t, homePath, home.Href)
	require.Equal(t, "o", home.Key)
}

// The console's address is Home for a page and for JSON. The queue's old
// address sends a browser on and answers JSON itself, an item keeps its
// address under it, and a bookmark of the first screen as it was, with the
// window of its vitals, finds them on the Knowledge sky.
func TestHome_TheAddress(t *testing.T) {
	c := ndNew(t, "basic", ndAllOn)
	s := ndFixture(t, c)
	page := getPeek(t, c.mux, homePath)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), `<h1 id="home-title">`)
	require.Contains(t, page.Body.String(), "<title>Home")

	queue := getPeek(t, c.mux, homeItemsPath)
	require.Equal(t, http.StatusOK, queue.Code, "the whole queue has an address of its own")
	require.Contains(t, queue.Body.String(), `<h1 id="home-title">`)
	require.Contains(t, queue.Body.String(), "<title>Everything that waits on you")
	require.Equal(t, 1, strings.Count(queue.Body.String(), "<h1"), "one heading for the page")
	require.Equal(t, 1, strings.Count(page.Body.String(), "<h1"), "and one on Home")

	for _, tc := range []struct{ from, to string }{
		{homePath + "?w=7d", skyPath + "?w=7d"},
		{homePath + "?w=30d&format=json", skyPath + "?w=30d&format=json"},
	} {
		rr := getPeek(t, c.mux, tc.from)
		require.Equal(t, http.StatusFound, rr.Code, tc.from)
		require.Equal(t, tc.to, rr.Header().Get("Location"), tc.from)
	}
	var old homeData
	getJSON(t, c.mux, homeItemsPath+"?format=json", &old)
	require.Equal(t, ndRead(t, c.mux).Order, old.Order, "the old address answers the same JSON")
	require.NotEmpty(t, old.Order)

	id := needs.ItemID(needs.Gates, s.gateID)
	require.Equal(t, homeItemsPath+"/"+id, homeItemHref(id))
	require.Contains(t, sbPage(t, c.mux, homeItemHref(id)), "Sign the vendor renewal")
	sc, ok := screenForPath(knownScreens(), homeItemHref(id))
	require.True(t, ok)
	require.Equal(t, homeScreenID, sc.ID, "an item's address is Home's")
}

// The screen's own script registers its keys with the one registry and adds
// no key listener; the keys act only on what is read; an empty answer gets
// the caret first; and the rail is held while it is aimed at.
func TestHome_TheScript(t *testing.T) {
	js := string(inboxJS)
	require.NotContains(t, js, "'keydown'")
	require.NotContains(t, js, "'keyup'")
	require.NotContains(t, js, "'keypress'")
	require.Equal(t, 8, strings.Count(js, "life.key({"), "decide's, n's, Enter's, Not now's, the numbered cards', Hand out next's and the two of Esc")
	// h presses the chip of the first task this browser has not copied: the
	// copy, its toast and its trail are the chip's own.
	lvInOrder(t, js, "key: 'h', group: 'Home'", "var trail = row.querySelector('.id-trail');", "if (!next && (!trail || trail.hidden)) next = row;",
		"next.querySelector('.copy-btn[data-work-id]').click();")
	// This sitting's tally counts a decision that landed from the card, in
	// this tab alone.
	lvInOrder(t, js, "var ok = !!e.detail && e.detail.ok;", "if (mine && ok) decided(freeing);")
	require.Contains(t, js, "sessionStorage.setItem(SITTING,")
	// 2 to 5 press the numbered card's own link, and no key of them is the
	// palette's: it could not say which card.
	lvInOrder(t, js, "key: ['2', '3', '4', '5'], group: 'Home'", "palette: false,", "var a = e ? numbered(e.key) : null;", "if (!a || a.hidden) return false;", "a.click();")
	require.Contains(t, js, "key: 'l', group: 'Home'")
	require.Contains(t, js, "key: 'Escape', typing: true, group: 'Home'")
	require.Contains(t, js, "decide('a',")
	require.Contains(t, js, "decide('x',")
	require.Contains(t, js, "key: 'n', group: 'Home'")

	// Esc leaves the answer for the row first, and the item for the briefing
	// next. The row it leaves keeps the focus and does not open by itself
	// again; j opens the next one.
	lvInOrder(t, js, "key: 'Escape', typing: true, group: 'Home'", "key: 'Escape', group: 'Home', label: 'Home: back to the briefing'",
		"when: function () { var el = queue() && reader(); return !!el && !!el.querySelector('[data-home-item]') && !inAnswer(); },",
		"left = row.id;", "rest.click();")
	lvInOrder(t, js, "if (row.id !== left) left = '';", "if (row.classList.contains('selected') || left) return;")
	// An answer being written outlives the first live refresh of a pane that
	// was opened in place.
	require.Contains(t, js, "e.target.toggleAttribute('data-live-skip', !!e.target.value);")
	// A g-chord's landing on the first row that waits opens no item.
	require.Contains(t, js, "if (briefing() && rowAt(document.activeElement)) focusBriefing();")

	lvInOrder(t, lvBody(t, js, "function decide(key, label) {"),
		"when: function () { return !!page() && !!control(key) && aimed(); },",
		"if (Date.now() < restUntil || (main && main.getAttribute('aria-busy') === 'true')) return;",
		"if (!c.form) { c.click(); return; }",
		"if (field && !field.value.trim() && !c.hasAttribute('data-armed')) { field.focus(); return; }",
		"c.form.requestSubmit(c);")
	lvInOrder(t, lvBody(t, js, "function aimed() {"),
		"if (!at || at === document.body) return !!card();",
		"if (el && el.contains(at)) return true;",
		"if (!row || !row.classList.contains('selected')) return false;",
		"return !!sheet && sheet.getAttribute('data-home-item') === row.getAttribute('data-home-id');")
	lvInOrder(t, lvBody(t, js, "function hold() {"),
		"if (deciding) { r.removeAttribute('data-live-skip'); return; }",
		"if (aimedAtRail()) r.setAttribute('data-live-skip', '');", "else letGo(false);", "pump();")
	require.Contains(t, lvBody(t, js, "function pump() {"), "if (!owed || K.typing(document.activeElement)) return;",
		"the rail never catches up under a field being typed in")
	require.Contains(t, lvBody(t, js, "function aimedAtRail() {"), "r.matches(':hover') || r.contains(document.activeElement)")

	// The deck. Not now is the card's own link, so the key decides nothing;
	// what is set aside is kept in this browser's session and nowhere else;
	// a decision sent from the card leaves the focus on the card, never on a
	// button of the next one; and a card a refresh put first rests the keys.
	lvInOrder(t, js, "key: 'l', group: 'Home'", "when: function () { return !!later(); },", "if (Date.now() < restUntil) return;", "later().click();")
	require.Contains(t, js, "var LATER = 'seamless-home-later';")
	require.Contains(t, js, "sessionStorage.setItem(LATER,")
	require.NotContains(t, js, "document.cookie")
	require.NotContains(t, js, "localStorage")
	lvInOrder(t, js, "life.on(document, 'seam:submitted', function (e) {", "if (!ok) { stay(); return; }", "if (mine) c.focus({ preventScroll: true });")
	lvInOrder(t, lvBody(t, js, "function arrive() {"), "if (!was || was === id) {", "if (!mine) restUntil = Date.now() + REST_MS;")
	// An answer stays with the item it was written on: its field is marked
	// with that item, a field found on another item is emptied, and a catch-up puts the
	// words back on the same item alone. Two gates that ask the same thing
	// share a field name, and a redraw keeps a field by its name.
	lvInOrder(t, js, "e.target.toggleAttribute('data-live-skip', !!e.target.value);", "stamp(e.target);")
	lvInOrder(t, lvBody(t, js, "function stamp(f) {"), "if (f.value) f.setAttribute('data-home-for', readID());", "else f.removeAttribute('data-home-for');")
	lvInOrder(t, lvBody(t, js, "function ownAnswers() {"),
		"if (f.getAttribute('data-home-for') === id) return;", "f.value = '';", "f.removeAttribute('data-live-skip');")
	lvInOrder(t, lvBody(t, js, "life.on(document, 'seam:content-updated', function () {"), "ownAnswers();", "restore();", "arrive();", "hold();")
	lvInOrder(t, lvBody(t, js, "function catchUp() {"),
		"var on = readID();", "window.SeamConsole.patchPage(doc, 'home');", "if (readID() === on) Object.keys(kept).forEach(function (id) {")
	// What an address names is drawn whole, whatever is aimed at: Show's
	// press, the browser's Back, and the cards set aside coming back, which
	// waits for the document so that the script outlives its own load.
	lvInOrder(t, js, "e.target.closest('[data-home-show]')", "passing();", "catchUp();")
	// Back takes a Not now back: the address it returns to is what is set
	// aside from then on.
	require.Contains(t, js, "life.on(window, 'popstate', function () { if (deck()) { chose = true; passing(); } });")
	// A draft stays with its item, in the page's memory and nowhere
	// else, and goes once its decision landed.
	lvInOrder(t, js, "SeamConsole.page('inbox.js', function (main, life) {", "var drafts = {};")
	lvInOrder(t, lvBody(t, js, "function keep(f) {"), "if (f.value) drafts[id] = f.value;", "else delete drafts[id];")
	lvInOrder(t, lvBody(t, js, "function restore() {"), "if (!f || f.value) return;", "f.value = drafts[id];", "stamp(f);")
	require.Contains(t, js, "if (id && e.detail && e.detail.ok) delete drafts[id];")
	require.NotContains(t, js, "setItem(LATER, drafts", "a draft is never stored")
	lvInOrder(t, lvBody(t, js, "function aside() {"), "chose = true;", "passing();", "window.SeamConsole.load(")
	lvInOrder(t, js, "if (document.readyState === 'loading') {", "life.on(document, 'DOMContentLoaded', aside);", "} else aside();")
	// The next card shows at once by its name alone, with nothing on it to
	// decide, and the card that left is back when nothing arrives.
	lvInOrder(t, lvBody(t, js, "function leave(to) {"), "leaving = life.after(stay, 4000);", "coming.setAttribute('aria-hidden', 'true');", "sheet.hidden = true;")
	require.NotContains(t, lvBody(t, js, "function leave(to) {"), "innerHTML", "an agent's title is set as text")

	// The stylesheet stands in the screen layer alone, and the page links
	// both files.
	css := strings.TrimSpace(string(staticFiles["screen-home.css"].body))
	require.True(t, strings.HasPrefix(css, "@layer tokens, legacy, kit, screen;\n@layer screen {"))
	require.Equal(t, 2, strings.Count(css, "@layer "))
	require.Contains(t, css, "\n.home-hello-line { position: relative;", "the page's note is placed by the line it stands in (a11y_test.go)")
	require.True(t, strings.HasSuffix(css, "}"))
	src, err := templateFS.ReadFile("templates/inbox.html")
	require.NoError(t, err)
	require.Contains(t, string(src), `<link rel="stylesheet" href="{{static "screen-home.css"}}">`)
	require.Contains(t, string(src), `<script src="{{static "inbox.js"}}"></script>`)
	require.NotContains(t, string(src), "<style")
}

// The landing: a notice goes to the next item, an error stays on the item.
func TestHomeLanding(t *testing.T) {
	for _, tc := range []struct{ loc, item, next, want string }{
		{"/console/tasks/01A?notice=Done.", "gates:01A", "gates:01B", "/console/inbox/gates:01B?notice=Done."},
		{"/console/tasks/01A?notice=Done.", "gates:01A", "", "/console/inbox?notice=Done."},
		{"/console/held?error=Not+released", "held:01A", "held:01B", "/console/inbox/held:01A?error=Not+released"},
		{"/console/locks", "lock-declarations:01A", "gates:01B", "/console/inbox/gates:01B"},
		{"/console/tasks/01A?notice=x#tl-01A", "gates:01A", " ", "/console/inbox?notice=x"},
	} {
		require.Equal(t, tc.want, homeLanding(tc.loc, tc.item, tc.next), tc.loc)
	}
}

// TestHomeScale_Statements measures Home on a copy of a seeded database
// (HOME_SCALE_DB, the review harness's instance A: the owner's scale): the
// statements and bytes of the page with the briefing of the longest span, of
// one item's fragment, and of the Knowledge sky without its chart, with it,
// and as the part the page asks for. A measurement, run by hand: without the variable it
// does nothing.
//
//	HOME_SCALE_DB=/abs/copy/of/seam.db go test -run TestHomeScale_Statements -v ./internal/console/
func TestHomeScale_Statements(t *testing.T) {
	path := os.Getenv("HOME_SCALE_DB")
	if path == "" {
		t.Skip("HOME_SCALE_DB names no database")
	}
	inner, err := sqlite.NewConnector("file:" + url.PathEscape(path) +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	require.NoError(t, err)
	log := &pgQueryLog{}
	counted := sql.OpenDB(pgConnector{Connector: inner, log: log})
	counted.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = counted.Close() })
	svc, err := New(Config{
		DB: counted, Events: events.NewRecorder(counted), APIKey: testKey,
		Retrieve: retrieve.New(counted, nil, config.Defaults().Budgets, nil),
		Level:    "advanced",
		Features: config.Features{Research: true, Screening: true, RepoLocks: true, Diary: true, ToolRules: true,
			MessageBoard: true, FamilyFences: true, Warrants: true},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)

	// The longest span the stamp allows: the briefing tells ninety days.
	snSetStamp(t, counted, time.Now().UTC().Add(-sinceMaxAge+time.Hour))
	first := ""
	if rows := hmRows(t, getPeek(t, mux, homeItemsPath).Body.String()); len(rows) > 0 {
		first = rows[0].Href
	}
	for _, p := range []string{homePath, homeItemsPath, homeItemsPath + "?reader=1", first, first + "?reader=1", skyPath, skyPath + "?part=chart", skyPath + "?chart=1"} {
		if p == "" || p == "?reader=1" {
			continue
		}
		getPeek(t, mux, p)
		log.take()
		began := time.Now()
		rec := getPeek(t, mux, p)
		took := time.Since(began)
		body := rec.Body.String()
		t.Logf("%s: %d statements, %d bytes, %d elements, %s", p, len(log.take()), len(body),
			strings.Count(body, "<")-strings.Count(body, "</")-strings.Count(body, "<!"), took.Round(time.Millisecond))
	}
}
