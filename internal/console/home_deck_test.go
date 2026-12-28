package console

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// Home's deck and its day (home_deck.go, home_today.go).

var (
	hdCardRe = regexp.MustCompile(`<div class="home-card" id="home-card" data-row data-blocking tabindex="-1" data-home-id="([^"]+)"`)
	hdPeekRe = regexp.MustCompile(`<a class="home-peek" id="[^"]+" href="([^"]+)" role="listitem" data-row data-seam-query data-home-peek data-home-id="([^"]+)"`)
	hdLater  = regexp.MustCompile(`<a class="btn home-later" href="([^"]+)" data-seam-query data-home-later aria-keyshortcuts="l"`)
	hdBackRe = regexp.MustCompile(`<a href="([^"]+)" data-seam-query data-home-back>`)
)

// hdDeck reads the deck as the page draws it: the open card, then the cards
// that peek from under it.
func hdDeck(t *testing.T, page string) (top string, peeks []string) {
	t.Helper()
	if m := hdCardRe.FindStringSubmatch(page); m != nil {
		top = html.UnescapeString(m[1])
	}
	for _, m := range hdPeekRe.FindAllStringSubmatch(page, -1) {
		peeks = append(peeks, html.UnescapeString(m[2]))
	}
	return top, peeks
}

func hdItem(kind, thing string, since time.Time, facts ...needs.Fact) needs.Item {
	return needs.Item{ID: needs.ItemID(kind, thing), Kind: kind, Thing: thing, Project: "example-ops", Since: since, Blocks: true, Evidence: facts}
}

// The order is the product: what an agent waits on right now, then what ends
// by itself (the soonest first), then what was touched lately, and in each
// what frees the most. What nobody touched for two weeks comes last, however
// much waits behind it.
func TestHomeDeck_TheOrder(t *testing.T) {
	now := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	soon, later := now.Add(time.Hour), now.Add(5*time.Hour)
	items := []needs.Item{
		hdItem(needs.Gates, "old-frees-nine", now.Add(-40*24*time.Hour)),
		hdItem(needs.Gates, "fresh-frees-none", now.Add(-time.Hour)),
		hdItem(needs.Gates, "fresh-frees-five", now.Add(-2*time.Hour)),
		hdItem(needs.Gates, "recent-frees-two", now.Add(-6*24*time.Hour)),
		hdItem(needs.Access, "ends-later", now.Add(-time.Minute), needs.Fact{Name: "expires", At: &later}),
		hdItem(needs.Access, "ends-soon", now.Add(-30*24*time.Hour), needs.Fact{Name: "expires", At: &soon}),
		hdItem(needs.Gates, "held-by-a-live-agent", now.Add(-20*24*time.Hour), needs.Fact{Name: "claim", Value: "live"}),
		hdItem(needs.Gates, "old-plan-moved", now.Add(-60*24*time.Hour), needs.Fact{Name: "plan", Value: "p1"}),
	}
	asked := hdItem(needs.Held, "asked-by-a-live-session", now.Add(-10*time.Minute))
	asked.Asker = needs.Asker{Session: "S1"}
	items = append(items, asked)

	rk := homeRanker{now: now, live: map[string]bool{"S1": true},
		behind: map[string]int{"old-frees-nine": 9, "fresh-frees-five": 5, "recent-frees-two": 2},
		planAt: map[string]time.Time{nowPlanKey("example-ops", "p1"): now.Add(-30 * time.Minute)}}
	deck, alive := homeDeckOrder(items, rk, nil, "")
	require.Empty(t, alive)
	var got []string
	for _, c := range deck {
		got = append(got, c.item.Thing)
	}
	require.Equal(t, []string{
		"asked-by-a-live-session", "held-by-a-live-agent", // an agent waits now: the latest touched first
		"ends-soon", "ends-later", // ends by itself: the soonest first
		"fresh-frees-five", "old-plan-moved", "fresh-frees-none", // touched in three days: frees most, then latest
		"recent-frees-two",
		"old-frees-nine",
	}, got)

	tiers := map[string]int{}
	for _, c := range deck {
		tiers[c.item.Thing] = c.rank.Tier
	}
	require.Equal(t, homeTierNow, tiers["held-by-a-live-agent"])
	require.Equal(t, homeTierEnds, tiers["ends-soon"])
	require.Equal(t, homeTierFresh, tiers["old-plan-moved"], "a plan that moved lately lifts an old question")
	require.Equal(t, homeTierRecent, tiers["recent-frees-two"])
	require.Equal(t, homeTierOlder, tiers["old-frees-nine"])

	// An approval that already ended ranks by its age alone.
	past := now.Add(-time.Minute)
	ended := rk.of(hdItem(needs.Access, "ended", now.Add(-time.Hour), needs.Fact{Name: "expires", At: &past}))
	require.True(t, ended.Ends.IsZero())
	require.Equal(t, homeTierFresh, ended.Tier)
	// A claim that lapsed holds nobody up, though who held it is at work.
	lapsed := hdItem(needs.Lapsed, "lapsed", now.Add(-time.Hour))
	lapsed.Asker = needs.Asker{Session: "S1"}
	require.False(t, rk.of(lapsed).Live)
	require.Equal(t, homeTierFresh, rk.of(lapsed).Tier)
	// The sentence counts what an agent waits on, not what ends by itself.
	day := homeDeckOf(homeRead{now: now}, deck, nil, "", len(deck))
	require.Equal(t, 2, day.Now, "two agents wait; the two that end by themselves hold nobody up")
	// Only a task has tasks behind it.
	rk.behind["a-write"] = 4
	require.Zero(t, rk.of(hdItem(needs.Held, "a-write", now)).Frees)
}

// Not now sends a card to the back, behind everything else and in the order
// it was set aside; a picked card is first whatever was set aside; and an id
// that names nothing waiting is dropped.
func TestHomeDeck_NotNowAndAPickedCard(t *testing.T) {
	now := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	var items []needs.Item
	for i, name := range []string{"a", "b", "c", "d"} {
		items = append(items, hdItem(needs.Gates, name, now.Add(-time.Duration(i+1)*time.Hour)))
	}
	rk := homeRanker{now: now}
	id := func(name string) string { return needs.ItemID(needs.Gates, name) }
	order := func(later []string, pick string) (string, []string) {
		deck, alive := homeDeckOrder(items, rk, later, pick)
		var got []string
		for _, c := range deck {
			got = append(got, c.item.Thing)
		}
		return strings.Join(got, " "), alive
	}
	got, alive := order(nil, "")
	require.Equal(t, "a b c d", got)
	require.Empty(t, alive)
	got, alive = order([]string{id("b"), id("a"), "gates:gone"}, "")
	require.Equal(t, "c d b a", got, "set aside: at the back, the first set aside first")
	require.Equal(t, []string{id("b"), id("a")}, alive, "what no longer waits is dropped from the list")
	got, alive = order([]string{id("a"), id("b"), id("c"), id("d")}, "")
	require.Equal(t, "a b c d", got, "with every card set aside the deck has come round")
	require.Len(t, alive, 4)
	got, alive = order([]string{id("b"), id("a")}, id("a"))
	require.Equal(t, "a c d b", got, "a picked card is on top, set aside or not")
	require.Equal(t, []string{id("b")}, alive, "and is no longer set aside")

	require.Equal(t, []string{"gates:01A", "held:01B"}, homeLaterOf(" gates:01A,held:01B,,gates:01A, nonsense ,"+strings.Repeat("x", 130)+":1"))
	var many []string
	for i := range homeLaterMax + 20 {
		many = append(many, "gates:"+strconv.Itoa(i))
	}
	bounded := homeLaterOf(strings.Join(many, ","))
	require.Len(t, bounded, homeLaterMax, "the list an address carries is bounded")
	require.Equal(t, many[len(many)-1], bounded[homeLaterMax-1], "the card just set aside stays aside")
	require.Equal(t, many[20], bounded[0], "and the first ones come back")
	require.Equal(t, homePath, homeDeckHref(nil, ""))
	require.Equal(t, homePath+"?later=gates%3A01A", homeDeckHref([]string{"gates:01A"}, ""))
	require.Equal(t, homePath+"?card=held%3A01B&later=gates%3A01A", homeDeckHref([]string{"gates:01A"}, "held:01B"))
}

// A decision made on the deck lands on the deck: with the handler's notice
// and what the decision set free, the same cards set aside, or, after an
// error, with the item itself on top as it stands.
func TestHomeDeckLanding(t *testing.T) {
	for _, tc := range []struct {
		loc, item, later string
		freed            int
		want             string
	}{
		{"/console/tasks/01A?notice=Done.", "gates:01A", "", 0, "/console/?notice=Done."},
		{"/console/tasks/01A?notice=Done.", "gates:01A", "", 1, "/console/?notice=Done.+1+task+waited+behind+it."},
		{"/console/tasks/01A?notice=Done.#tl-01A", "gates:01A", "held:01B,gates:01C", 13, "/console/?later=held%3A01B%2Cgates%3A01C&notice=Done.+13+tasks+waited+behind+it."},
		{"/console/held?error=Not+released", "held:01A", "gates:01C", 4, "/console/?card=held%3A01A&error=Not+released&later=gates%3A01C"},
		{"/console/locks", "lock-declarations:01A", "", 0, "/console/"},
		{"/console/locks", "lock-declarations:01A", "nonsense", 2, "/console/"},
	} {
		require.Equal(t, tc.want, homeDeckLanding(tc.loc, tc.item, tc.later, tc.freed), tc.loc)
	}
}

// Home opens on one card: the first of the deck, with its decision, why it
// is first, and the next few under it. The count beside it is the queue's.
// Deciding it posts to the item's own route with its hash, and lands on the
// deck again, where the next card is open.
func TestHomeDeck_OneCardDecidedInPlace(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	now := time.Now().UTC()
	old := hmGate(t, c, "An old question", "answer the old one", "", now.Add(-40*24*time.Hour))
	big := hmGate(t, c, "The one that holds the most", "press the key on the device", "", now.Add(-3*time.Hour))
	held := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Run the migration", DependsOn: []string{big}})
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Verify the restore", DependsOn: []string{held}})
	small := hmGate(t, c, "A fresh small one", "say yes", "Yes or no?", now.Add(-time.Hour))
	bigID, smallID, oldID := needs.ItemID(needs.Gates, big), needs.ItemID(needs.Gates, small), needs.ItemID(needs.Gates, old)

	page := sbPage(t, c.mux, homePath)
	top, peeks := hdDeck(t, page)
	require.Equal(t, bigID, top, "what frees the most is first among what was touched lately")
	require.Equal(t, []string{smallID, oldID}, peeks, "then the rest, the untouched last")
	require.Equal(t, 1, strings.Count(page, `data-home-item="`), "one card is open, and one only")
	require.Contains(t, page, `<section class="home-deck" id="home-deck" aria-label="Your move">`)
	require.Contains(t, page, `<li data-why="frees" data-tone="good"`)
	require.Contains(t, page, ">Frees 2 tasks</li>", "the whole chain behind it")
	require.Regexp(t, `(?s)<blockquote class="home-ask" data-home-question>\s*<span class="home-ask-label">What must happen</span>\s*<p>press the key on the device</p>`, page,
		"a gate's ask is the card's large type")
	require.NotContains(t, page, "<dt>What must happen</dt>", "and is not said twice")
	m := hmHeadRe.FindStringSubmatch(page)
	require.NotNil(t, m)
	require.Equal(t, "3", m[2])
	require.Equal(t, strconv.Itoa(ndRead(t, c.mux).Count), m[2], "the deck's number is the queue's")

	f := hmFormTo(t, page, "/console/tasks/"+big+"/gate/clear")
	require.Equal(t, bigID, f.Fields.Get(homeItemField))
	require.NotEmpty(t, f.Fields.Get(homeHashField))
	require.Empty(t, f.Fields.Get(homeNextField), "the deck chooses what is next, not the form")
	require.True(t, f.Fields.Has(homeDeckField), "the form says it was sent from the deck")
	require.Contains(t, f.Body, `data-reader-key="a"`)
	require.Contains(t, f.Body, `data-home-answer`)
	_, pattern := c.mux.Handler(httptest.NewRequest(http.MethodPost, f.Action, nil))
	require.Equal(t, "POST /console/tasks/{id}/gate/clear", pattern, "the item's own route: the deck adds none")

	f.Fields.Set("note", "Pressed.")
	path, notice, errMsg := hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.Equal(t, homePath, path, "the deck again")
	require.True(t, strings.HasSuffix(notice, " 2 tasks waited behind it."), notice)
	got := tkTaskByID(t, c.db, big)
	require.False(t, got.Gate.Open())
	require.Equal(t, "Pressed.", got.Gate.Note)
	top, peeks = hdDeck(t, sbPage(t, c.mux, homePath))
	require.Equal(t, smallID, top, "the next card is there at once")
	require.Equal(t, []string{oldID}, peeks)

	// A request that does not follow gets the same landing as a redirect.
	page = sbPage(t, c.mux, homePath)
	f = hmFormTo(t, page, "/console/tasks/"+small+"/gate/clear")
	rr := postForm(c.mux, f.Action, f.Fields.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.True(t, strings.HasPrefix(rr.Header().Get("Location"), homePath+"?notice="), rr.Header().Get("Location"))

	// The last card leaves the calm state: no card, no number.
	page = sbPage(t, c.mux, homePath)
	f = hmFormTo(t, page, "/console/tasks/"+old+"/gate/clear")
	require.NotRegexp(t, hdLater, page, "nothing is behind the last card to turn to")
	_, _, errMsg = hmLanded(t, dcFollow(c.mux, f.Action, f.Fields.Encode()))
	require.Empty(t, errMsg)
	page = sbPage(t, c.mux, homePath)
	top, peeks = hdDeck(t, page)
	require.Empty(t, top)
	require.Empty(t, peeks)
	require.Contains(t, page, `<div class="home-calm" id="home-calm" data-home-calm>`)
	require.Nil(t, hmHeadRe.FindStringSubmatch(page))
}

// Not now is a link: it writes nothing, the address carries what was set
// aside, the count does not move, and a decision made after it keeps the
// rest set aside. A card under the open one opens by its own link.
func TestHomeDeck_NotNowWritesNothing(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	now := time.Now().UTC()
	a := hmGate(t, c, "First question", "answer one", "", now.Add(-time.Hour))
	b := hmGate(t, c, "Second question", "answer two", "", now.Add(-2*time.Hour))
	d := hmGate(t, c, "Third question", "answer three", "", now.Add(-3*time.Hour))
	aID, bID, dID := needs.ItemID(needs.Gates, a), needs.ItemID(needs.Gates, b), needs.ItemID(needs.Gates, d)

	page := sbPage(t, c.mux, homePath)
	top, peeks := hdDeck(t, page)
	require.Equal(t, aID, top)
	require.Equal(t, []string{bID, dID}, peeks)
	m := hdLater.FindStringSubmatch(page)
	require.NotNil(t, m, "Not now is the card's own link")
	notNow := html.UnescapeString(m[1])
	require.Equal(t, homeDeckHref([]string{aID}, ""), notNow)
	_, pattern := c.mux.Handler(httptest.NewRequest(http.MethodGet, notNow, nil))
	require.Equal(t, "GET /console/{$}", pattern, "a read of Home, and no route of its own")
	before := ndRead(t, c.mux)

	page = sbPage(t, c.mux, notNow)
	top, peeks = hdDeck(t, page)
	require.Equal(t, bID, top, "the next card")
	require.Equal(t, []string{dID, aID}, peeks, "and the one set aside at the back")
	require.Contains(t, page, `data-home-later="`+aID+`"`)
	require.Contains(t, page, "1 set aside for now.")
	back := hdBackRe.FindStringSubmatch(page)
	require.NotNil(t, back)
	require.Equal(t, homePath, back[1], "Bring it back is the bare address")
	require.Equal(t, before.Count, ndRead(t, c.mux).Count, "nothing was decided")
	require.Equal(t, "3", hmHeadRe.FindStringSubmatch(page)[2], "and the count says so")
	require.True(t, tkTaskByID(t, c.db, a).Gate.Open())

	// A card under the open one opens by its link, on top of what is set aside.
	var pick string
	for _, pm := range hdPeekRe.FindAllStringSubmatch(page, -1) {
		if html.UnescapeString(pm[2]) == dID {
			pick = html.UnescapeString(pm[1])
		}
	}
	require.Equal(t, homeDeckHref([]string{aID}, dID), pick)
	picked := sbPage(t, c.mux, pick)
	top, _ = hdDeck(t, picked)
	require.Equal(t, dID, top)
	require.Contains(t, picked, "data-home-deck-nav>Back to the first card</a>")

	// A decision made with a card set aside lands with it still set aside.
	f := hmFormTo(t, page, "/console/tasks/"+b+"/gate/clear")
	require.Equal(t, aID, f.Fields.Get(homeDeckField))
	rr := dcFollow(c.mux, f.Action, f.Fields.Encode())
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Equal(t, homePath, u.Path)
	require.Equal(t, aID, u.Query().Get(homeLaterParam))
	top, peeks = hdDeck(t, sbPage(t, c.mux, u.Path+"?"+u.RawQuery))
	require.Equal(t, dID, top)
	require.Equal(t, []string{aID}, peeks)

	// An address that names what never waited, or a card that is gone, is
	// the deck as it stands: never an error, never another item decided.
	top, _ = hdDeck(t, sbPage(t, c.mux, homePath+"?card="+url.QueryEscape(bID)+"&later=nonsense,gates:01NOPE"))
	require.Equal(t, aID, top, "the first of what waits")
}

// An item that changed after the card was drawn is not decided: the owner
// lands on the deck with that item on top as it stands, and the error.
func TestHomeDeck_AChangedItemIsRefused(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	now := time.Now().UTC()
	first := hmGate(t, c, "First question", "answer one", "", now.Add(-time.Hour))
	hmGate(t, c, "Second question", "answer two", "", now.Add(-2*time.Hour))
	id := needs.ItemID(needs.Gates, first)
	page := sbPage(t, c.mux, homePath)
	f := hmFormTo(t, page, "/console/tasks/"+first+"/gate/clear")
	f.Fields.Set(homeHashField, "not-the-hash")
	rr := dcFollow(c.mux, f.Action, f.Fields.Encode())
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Equal(t, homePath, u.Path)
	require.Equal(t, id, u.Query().Get(homeCardParam), "the item itself, as it stands")
	require.NotEmpty(t, u.Query().Get("error"))
	require.True(t, tkTaskByID(t, c.db, first).Gate.Open(), "nothing was decided")
}

// The deck's fields mean something only on a route that decides the item they
// name. Posted to another item's route they are ignored: that route decides
// its own item by its own checks, answers as it does anywhere else, and the
// item the fields name is not touched.
func TestHomeDeck_TheFieldsNameOnlyTheirOwnItem(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	now := time.Now().UTC()
	first := hmGate(t, c, "First question", "answer one", "", now.Add(-time.Hour))
	second := hmGate(t, c, "Second question", "answer two", "", now.Add(-2*time.Hour))
	f := hmFormTo(t, sbPage(t, c.mux, homeDeckHref(nil, needs.ItemID(needs.Gates, first))), "/console/tasks/"+first+"/gate/clear")
	require.True(t, f.Fields.Has(homeDeckField))
	other := "/console/tasks/" + second + "/gate/clear"

	// The first gate's mark opens nothing on the second one.
	f.Fields.Set("note", "Yes.")
	_, _, errMsg := hmLanded(t, dcFollow(c.mux, other, f.Fields.Encode()))
	require.NotEmpty(t, errMsg)
	require.True(t, tkTaskByID(t, c.db, first).Gate.Open())
	require.True(t, tkTaskByID(t, c.db, second).Gate.Open(), "refused by its own route")

	// With its own mark the second is decided, by its route and not as the
	// deck's card: a hash that is not its own stops nothing and says nothing.
	f.Fields.Set("mark", store.GateMark(tkTaskByID(t, c.db, second).Gate))
	f.Fields.Set(homeHashField, "not-the-hash")
	_, notice, errMsg := hmLanded(t, dcFollow(c.mux, other, f.Fields.Encode()))
	require.Empty(t, errMsg)
	require.NotContains(t, notice, "waited behind it")
	require.True(t, tkTaskByID(t, c.db, first).Gate.Open(), "the item the fields name is untouched")
	require.False(t, tkTaskByID(t, c.db, second).Gate.Open())
}

// The day beside the deck: what moved since the owner looked, with Caught
// up and its contract; who runs now; and what can be handed out, each task
// with its id to copy. One h1, and no second copy of the queue.
func TestHomeToday_TheDay(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	page := sbPage(t, c.mux, homePath)
	require.Equal(t, 1, strings.Count(page, "<h1"))
	require.Regexp(t, `<h1 id="home-title"><span class="sr-only">Home\. </span><span data-home-greeting>(Up late|Good (morning|afternoon|evening))</span></h1>`, page)
	require.Contains(t, page, `<p class="home-hello-says" id="home-says">`)
	require.Contains(t, page, `<section class="home-sec home-moved" id="home-moved" data-home-moved="`+spanNever+`"`)
	require.Regexp(t, `(?s)<form class="home-caught" method="post" action="/console/since"[^>]*>.*?<input type="hidden" name="next" value="/console/">.*?<input type="hidden" name="at" value="[^"]+">`, page)
	require.Contains(t, page, `id="home-crew"`)
	require.Contains(t, page, `id="home-hand"`)
	require.Empty(t, hmRows(t, page), "the whole queue is one press away, not on this page")
	require.NotContains(t, page, `class="lib-layout"`)
	require.NotContains(t, page, `data-home-brief="`, "and the briefing's sentences are the queue's")
	top, _ := hdDeck(t, page)
	require.NotEmpty(t, top)

	// What can start is copied, never launched.
	for _, m := range regexp.MustCompile(`(?s)<li class="home-ready-row[^"]*" id="hb-rd-([^"]+)".*?</li>`).FindAllStringSubmatch(page, -1) {
		require.Contains(t, m[0], `data-copy="`+m[1]+`"`, "the id is there to copy")
		require.NotContains(t, m[0], "<form", "nothing launches from here")
	}

	require.Equal(t, "Good morning", homeGreeting(time.Date(2026, 3, 2, 5, 0, 0, 0, time.Local)))
	require.Equal(t, "Good afternoon", homeGreeting(time.Date(2026, 3, 2, 12, 0, 0, 0, time.Local)))
	require.Equal(t, "Good evening", homeGreeting(time.Date(2026, 3, 2, 18, 0, 0, 0, time.Local)))
	require.Equal(t, "Up late", homeGreeting(time.Date(2026, 3, 2, 3, 0, 0, 0, time.Local)))
}

// A plan that moved shows what the span added to it: the part that was
// closed before, and the part closed since, as widths of one bar.
func TestHomeToday_APlanThatMovedShowsThePartAdded(t *testing.T) {
	db, mux, _ := pgCountedConsole(t)
	now := time.Now().UTC()
	_, err := store.EnsureProject(context.Background(), db, "example-ops", "example-ops")
	require.NoError(t, err)
	snSetStamp(t, db, now.Add(-2*24*time.Hour))
	old := pvbStep(t, db, "example-ops", "storage", "an old step", now.Add(-9*24*time.Hour), nil)
	snMove(t, db, old, "example-ops", now.Add(-8*24*time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	done := pvbStep(t, db, "example-ops", "storage", "a step closed since", now.Add(-9*24*time.Hour), nil)
	snMove(t, db, done, "example-ops", now.Add(-time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	for i := range 2 {
		pvbStep(t, db, "example-ops", "storage", fmt.Sprintf("an open step %d", i), now.Add(-9*24*time.Hour), nil)
	}

	page := getHTMLBody(t, mux, homePath)
	require.Contains(t, page, `data-home-moved="`+spanCaughtUp+`"`)
	row := regexp.MustCompile(`(?s)<li class="home-plan[^"]*" id="hm-[^"]+".*?</li>`).FindString(page)
	require.NotEmpty(t, row)
	require.Contains(t, row, ">storage</a>")
	require.Contains(t, row, `<i class="home-bar-was" style="width:25%"></i>`, "one of four was closed before")
	require.Contains(t, row, `<i class="home-bar-new" style="width:25%"></i>`, "and one was closed since")
	require.Contains(t, row, "2 of 4")
	require.Contains(t, row, `href="`+planHref("example-ops", "storage")+`"`)
}

// Home costs the same statements whatever waits, moved and runs: no card, no
// plan and no row asks for a read of its own.
func TestHomeToday_NoStatementPerRow(t *testing.T) {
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
		gate := ndTask(t, db, core.Task{ProjectSlug: "example-ops", PlanSlug: slug, Title: fmt.Sprintf("gate %d", i), Kind: core.TaskKindGate,
			CreatedAt: now.Add(-2 * time.Hour), Gate: core.TaskGate{Who: "owner", What: "decide"}})
		ndTask(t, db, core.Task{ProjectSlug: "example-ops", Title: fmt.Sprintf("behind %d", i), DependsOn: []string{gate}})
		opTask(t, db, "example-ops", fmt.Sprintf("loose %d", i), nil)
	}
	for i := range 2 {
		add(i)
	}
	few := pgStatements(t, mux, log, homePath)
	for i := 2; i < 14; i++ {
		add(i)
	}
	require.Len(t, pgStatements(t, mux, log, homePath), len(few), "twelve more plans, gates and tasks cost no statement")
	page := getHTMLBody(t, mux, homePath)
	_, peeks := hdDeck(t, page)
	require.Len(t, peeks, homePeeksShown)
	require.Equal(t, homeMovedShown, strings.Count(page, `<li class="home-plan`))
	require.Contains(t, page, "more after these")
}

// A long lane of the queue is grouped by project, the project with the most
// first and the oldest first inside it; a row under its project's head does
// not say the project again. A short lane stays one list.
func TestHome_ALongLaneIsGroupedByProject(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	now := time.Now().UTC()
	_, err := store.EnsureProject(context.Background(), c.db, "example-web", "example-web")
	require.NoError(t, err)
	gate := func(project string, i int, age time.Duration) string {
		return ndTask(t, c.db, core.Task{ProjectSlug: project, Title: fmt.Sprintf("%s question %d", project, i), Kind: core.TaskKindGate,
			CreatedAt: now.Add(-age), Gate: core.TaskGate{Who: "owner", What: "decide"}})
	}
	for i := range homeGroupOver {
		gate("example-ops", i, time.Duration(i+1)*time.Hour)
	}
	page := sbPage(t, c.mux, homeItemsPath)
	require.NotContains(t, page, `class="rail-sub"`, "a lane of %d is one list", homeGroupOver)

	oldest := gate("example-web", 0, 90*24*time.Hour)
	gate("example-web", 1, time.Minute)
	page = sbPage(t, c.mux, homeItemsPath)
	heads := regexp.MustCompile(`<h3 class="rail-sub-hd"><span class="hd-label">([^<]+)</span> <span class="n">(\d+)</span></h3>`).FindAllStringSubmatch(page, -1)
	require.Len(t, heads, 2)
	require.Equal(t, []string{"example-ops", strconv.Itoa(homeGroupOver)}, heads[0][1:], "the project with the most rows first")
	require.Equal(t, []string{"example-web", "2"}, heads[1][1:])
	rows := hmRows(t, page)
	require.Len(t, rows, homeGroupOver+2)
	require.Equal(t, needs.ItemID(needs.Gates, oldest), rows[homeGroupOver].ID, "the oldest first inside a project")
	require.Contains(t, page, `<span class="gr-detail">Gate</span>`, "the head says the project, the row does not")
	require.NotRegexp(t, `<span class="gr-detail">Gate &middot; example-(ops|web)`, page)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	order := regexp.MustCompile(`data-home-order="([^"]*)"`).FindStringSubmatch(page)
	require.NotNil(t, order)
	require.Equal(t, strings.Join(ids, " "), html.UnescapeString(order[1]), "the order drawn is the order the keys walk")
}

// What ends by itself comes first, the next to end on top: a request that is
// good for a quarter of an hour is no use under questions that are weeks old.
// The rail and the paired phone read the one order. In a lane that is long
// enough to be by project, these head it whatever their project, and each
// goes on saying which that is.
func TestHome_WhatEndsByItselfComesFirst(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	item := func(kind, project string, age, left time.Duration) needs.Item {
		it := needs.Item{ID: needs.ItemID(kind, project+age.String()), Kind: kind, Thing: age.String(), Project: project, Blocks: true,
			Title: project, Since: now.Add(-age)}
		if left > 0 {
			end := now.Add(left)
			it.Evidence = []needs.Fact{{Name: "expires", At: &end}}
		}
		return it
	}
	ids := func(items []needs.Item) []string {
		var out []string
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	old := item(needs.Gates, "example-ops", 30*24*time.Hour, 0)
	held := item(needs.Held, "example-ops", time.Hour, 0)
	lapsed := item(needs.Lapsed, "example-ops", 60*24*time.Hour, 0)
	access := item(needs.Access, "example-legal", time.Minute, 14*time.Minute)
	talk := item(needs.Conversation, "example-finance", 10*time.Minute, 5*time.Minute)
	review := item(needs.Mishaps, "", 90*24*time.Hour, 0)
	order := homeOrder([]needs.Item{review, lapsed, old, held, access, talk})
	require.Equal(t, ids([]needs.Item{talk, access, old, held, lapsed, review}), ids(order))
	// A line that names no time ends nothing.
	bare := item(needs.Warrants, "example-web", 2*time.Hour, 0)
	bare.Evidence = []needs.Fact{{Name: "expires"}}
	require.Equal(t, ids([]needs.Item{old, bare}), ids(homeOrder([]needs.Item{bare, old})))

	items := []needs.Item{talk, access}
	for i := range homeGroupOver {
		items = append(items, item(needs.Gates, "example-ops", time.Duration(i+2)*24*time.Hour, 0))
	}
	groups := homeGroups(homeLaneWaiting, homeRows(items))
	require.Len(t, groups, 2)
	require.Equal(t, homeEndsGroup, groups[0].Label)
	require.Equal(t, talk.ID, groups[0].Rows[0].ID)
	require.Equal(t, access.ID, groups[0].Rows[1].ID)
	require.Equal(t, "Access to example-legal", groups[0].Rows[1].Title, "under no project's head, the row says the project")
	require.Equal(t, "example-ops", groups[1].Label)
	require.Len(t, groups[1].Rows, homeGroupOver)
	require.Nil(t, homeGroups(homeLaneWaiting, homeRows(items[:homeGroupOver])), "a short lane stays one list")
}

// A held write's card leads with what the write says: its description as the
// ask, its text under it, and why it was held in the console's words. The
// file as it would land, with its fields, is behind one fold, still on the
// card and still above the decision. Every agent-written character is
// escaped.
func TestHomeDeck_AHeldWriteLeadsWithWhatItSays(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	body := "---\nid: 01MAV9DFS56K736NA33E3FDY01\nkind: convention\nname: paging-routes-first\n" +
		"description: 'Keep the paging routes above every catch-all route.'\nproject: example-ops\n---\n\n" +
		"Copied from a vendor page: the router stops at the first match. <b>bold</b>\n"
	require.NoError(t, store.InsertHeldWrite(context.Background(), c.db, store.HeldWrite{
		ID: mustID(t), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mustID(t),
		Project: "example-ops", Name: "paging-routes-first", MemoryKind: core.KindConvention,
		Reasons: []string{string(screening.ReasonTaintedSession)}, Content: body,
	}))
	page := sbPage(t, c.mux, homePath)
	top, _ := hdDeck(t, page)
	require.True(t, strings.HasPrefix(top, needs.Held+":"), top)
	card := page[strings.Index(page, `id="home-card"`):strings.Index(page, `<footer class="home-actions"`)]

	require.Regexp(t, `(?s)<span class="home-ask-label">The write says</span>\s*<p>Keep the paging routes above every catch-all route\.</p>`, card,
		"the description, without the quotes its file wraps it in")
	require.Contains(t, card, `<p class="home-lead">Copied from a vendor page: the router stops at the first match. &lt;b&gt;bold&lt;/b&gt;</p>`)
	require.NotContains(t, card, "<b>bold</b>")
	words := screening.Describe(screening.ReasonTaintedSession)
	require.NotEmpty(t, words)
	require.Contains(t, card, "<li>"+html.EscapeString(words)+"</li>", "why it is held, in words")
	require.NotContains(t, card, "<li>"+string(screening.ReasonTaintedSession)+"</li>", "and never as a code")

	fold := strings.Index(card, `<details class="home-land">`)
	require.Greater(t, fold, 0)
	require.Greater(t, fold, strings.Index(card, `class="home-lead"`), "what it says comes before the file")
	require.Greater(t, fold, strings.Index(card, html.EscapeString(words)), "and so does why it is held")
	require.Greater(t, strings.Index(card, "<dt>Written with</dt>"), fold, "the fields are behind the fold")
	require.Greater(t, strings.Index(card, "kind: convention"), fold, "and so is the file, whole")
	require.Less(t, strings.Index(page, "kind: convention"), strings.Index(page, `/release"`), "the write is on the card above its Release")

	// The queue's pane keeps every fact in the open.
	pane := sbPage(t, c.mux, homeItemHref(top)+"?reader=1")
	require.NotContains(t, pane, `class="home-land"`)
	require.Contains(t, pane, "<dt>Written with</dt>")

	for _, tc := range []struct{ text, says, body string }{
		{"---\ndescription: plain words\n---\nthe body", "plain words", "the body"},
		{"---\r\ndescription: \"quoted\"\r\n---\r\n\r\nthe body\r\n", "quoted", "the body"},
		{"no frontmatter\nat all", "", "no frontmatter\nat all"},
		{"---\nname: x\n---\nbody alone", "", "body alone"},
		{"---\ndescription: never closed", "", "---\ndescription: never closed"},
		{"", "", ""},
	} {
		says, _, rest := homeHeldLead(tc.text, nil)
		require.Equal(t, []string{tc.says, tc.body}, []string{says, rest}, "%q", tc.text)
	}
}

// Every kind of card opens on what is asked or on the one sentence that
// decides it, in the console's own words, and never on a table of fields.
func TestHomeDeck_EveryCardLeadsWithItsAsk(t *testing.T) {
	feats := ndAllOn
	feats.FamilyFences = true
	c := ndNew(t, "advanced", feats)
	ndFixture(t, c)
	fpSeed(t, c.db, "example-web")
	seen := map[string]bool{}
	for _, r := range hmRows(t, sbPage(t, c.mux, homeItemsPath)) {
		if !r.Blocking {
			continue
		}
		page := sbPage(t, c.mux, homeDeckHref(nil, r.ID))
		top, _ := hdDeck(t, page)
		require.Equal(t, r.ID, top)
		card := page[strings.Index(page, `id="home-card"`):strings.Index(page, `<footer class="home-actions"`)]
		ask := strings.Index(card, `<blockquote class="home-ask" data-home-question>`)
		require.Greater(t, ask, 0, "%s (%s) says what is asked", r.ID, r.Label)
		if facts := strings.Index(card, `<dl class="home-facts">`); facts >= 0 {
			require.Greater(t, facts, ask, "%s: the ask comes before any field", r.ID)
		}
		require.Equal(t, 1, strings.Count(card, "<h2"), "%s: one heading names the card", r.ID)
		seen[r.Label] = true
	}
	for _, want := range []string{"Held write", "Lock declaration", "Gate", "Plan to approve", "Proposed task", "Claim lapsed", "In progress, no claim"} {
		require.True(t, seen[want], want)
	}
}

// Hand out next says a reason only when it is one: the last step of a plan
// alone, and never that a task unblocks nothing.
func TestHomeToday_HandOutReasons(t *testing.T) {
	last := readyWhy{Key: whyLastStep, Text: "last step of plan:p"}
	stalled := readyWhy{Key: whyStalled, Text: "stalled 3d"}
	nothing := readyWhy{Key: whyUnblocks, Text: "unblocks nothing"}
	two := readyWhy{Key: whyUnblocks, Text: "unblocks 2"}
	require.Equal(t, []readyWhy{last}, homeHandWhy([]readyWhy{last, stalled, nothing}))
	require.Equal(t, []readyWhy{stalled, two}, homeHandWhy([]readyWhy{stalled, two}))
	require.Empty(t, homeHandWhy([]readyWhy{nothing}))
	require.Empty(t, homeHandWhy(nil))

	require.True(t, homeLooksID("01M4XMH7V2YESTENA7VA0MQXJX"))
	require.False(t, homeLooksID("cc/1dd05503"))
	require.False(t, homeLooksID("release-captain-with-a-long-name"))
}

// The sentence under the greeting says who works, how many decisions hold an
// agent up, and, only for the span since Caught up, what closed: the day's
// own count is the meter's, and one span is never counted twice.
func TestHomeToday_TheSentence(t *testing.T) {
	text := func(day homeToday) string {
		var b strings.Builder
		for _, p := range homeSaysOf(day) {
			b.WriteString(p.Text)
		}
		return b.String()
	}
	crew := func(n int) *homeRunning { return &homeRunning{Live: n} }
	require.Equal(t, "No agent is at work.", text(homeToday{Crew: crew(0), Moved: homeMoved{Span: spanNever, Closed: 9}}))
	require.Equal(t, "1 agent is at work.", text(homeToday{Crew: crew(1), Moved: homeMoved{Span: spanTooOld, Closed: 9}}))
	require.Equal(t, "7 agents are at work, and 1 decision holds an agent up right now.",
		text(homeToday{Crew: crew(7), Deck: homeDeck{Now: 1}, Moved: homeMoved{Span: spanNever}}))
	require.Equal(t, "7 agents are at work, and 2 decisions hold an agent up right now. 31 tasks closed since you caught up 3h ago.",
		text(homeToday{Crew: crew(7), Deck: homeDeck{Now: 2}, Moved: homeMoved{Span: spanCaughtUp, Closed: 31, Ago: "3h ago"}}))
	require.Equal(t, "7 agents are at work. Nothing closed since you caught up 5m ago.",
		text(homeToday{Crew: crew(7), Moved: homeMoved{Span: spanCaughtUp, Ago: "5m ago"}}))
	require.Equal(t, "7 agents are at work.", text(homeToday{Crew: crew(7), Moved: homeMoved{Unread: true, Span: spanCaughtUp, Closed: 4}}))
	require.Equal(t, "7 agents are at work.", text(homeToday{Crew: crew(7), Moved: homeMoved{Uncounted: true, Span: spanCaughtUp, Ago: "5m ago"}}),
		"a count that did not read is not nothing")
}

// A gate that holds tasks frees them. A step that only waits on its own gate
// can start once it is answered, and what waits behind it goes on when the
// step is done: its card says what stands behind it and never "frees".
func TestHomeWhyFrees_AStepsOwnGateFreesNothingYet(t *testing.T) {
	gate := needs.Item{Kind: needs.Gates, Evidence: []needs.Fact{{Name: "holds_count", Value: "2"}}}
	require.Equal(t, "Frees 5 tasks", homeWhyFrees(gate, 5).Text)
	step := homeWhyFrees(needs.Item{Kind: needs.Gates}, 5)
	require.Equal(t, "5 tasks behind it", step.Text)
	require.Contains(t, step.Title, "they follow when it is done")
	require.Equal(t, "Frees 1 task", homeWhyFrees(needs.Item{Kind: needs.Proposed}, 1).Text)
}

// "1 more" costs the line the row itself would have taken, so a short list
// never folds one row alone.
func TestFew_NeverFoldsOneRow(t *testing.T) {
	for n, want := range []int{0, 1, 2, 3, 4, 3, 3} {
		require.Equal(t, want, few(3, n), "%d rows, aiming for 3", n)
	}
}
