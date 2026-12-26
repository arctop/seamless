package console

// Tests of what the count means (plan:console-next H1, the owner's decision
// that Needs you counts only what an agent or a plan waits on): the head,
// the lanes of the strip, the cards each thing gets, a gate drawn as its
// question with the answer beside the action (H2's Overview card), and the
// sidebar's badge kinds, all read from one table (needBadges).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/backup"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// ncOverview is the part of the Overview's JSON answer these tests read.
type ncOverview struct {
	Attention  []attnCard
	NeedsTotal int
}

func ncRead(t *testing.T, mux *http.ServeMux) ncOverview {
	t.Helper()
	var ov ncOverview
	getJSON(t, mux, "/console/?format=json", &ov)
	return ov
}

// ncHeadRe reads the strip's head: the number and its tooltip, absent when
// nothing waits, and the lane's name beside it.
var ncHeadRe = regexp.MustCompile(`<span class="ov2-attn-label">Needs you(?:<strong title="([^"]*)">([^<]*)</strong>)?</span>\s*<span class="ov2-attn-lane">([^<]*)</span>`)

// ncHead is the head as the page draws it.
func ncHead(t *testing.T, body string) (number, tip, lane string) {
	t.Helper()
	m := ncHeadRe.FindStringSubmatch(body)
	require.NotNil(t, m, "the strip has a head")
	return m[2], m[1], m[3]
}

// ncNeedRe reads every card and line of the strip in page order: its
// element (card or line), its id and its kind.
var ncNeedRe = regexp.MustCompile(`<div class="ov2-attn-(card|line)" data-row tabindex="-1" id="([^"]+)" data-sev="[a-z]+" data-need="([a-z-]+)"`)

// ncDrawn lists what the strip draws, as "card:<kind>" or "line:<kind>".
func ncDrawn(body string) (drawn, ids []string) {
	for _, m := range ncNeedRe.FindAllStringSubmatch(body, -1) {
		drawn = append(drawn, m[1]+":"+m[3])
		ids = append(ids, m[2])
	}
	return drawn, ids
}

// The head counts what an agent or a plan waits on the owner for and nothing
// else: thirty mishap reports, a proposal, a stale backup, a gate on someone
// else and a finish line add nothing to it, three gates on the owner add
// three, and its tooltip says what it counted.
func TestNcHead_CountsOnlyWhatWaitsOnTheOwner(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	c.backups.status = backup.Status{}
	now := time.Now().UTC()
	for _, title := range []string{"Approve the budget", "Renew the domain"} {
		ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: title, Kind: core.TaskKindGate,
			Gate: core.TaskGate{Who: "owner", What: "decide"}})
	}
	for i := range 30 {
		ndMishap(t, c.db, "example-ops", "other: report", now.Add(-time.Duration(i+2)*time.Minute))
	}

	ov := ncRead(t, c.mux)
	want, tended := 0, 0
	for _, card := range ov.Attention {
		_, waits := needBadges[card.Kind]
		require.Equal(t, waits, card.Blocking, "%s: Blocking is the table's word", card.Kind)
		if card.Blocking {
			want += card.Count
		} else {
			tended += card.Count
		}
	}
	require.Equal(t, 8, want, "a held write, a lock declaration, three gates, a plan, a lapsed claim and a claimless start")
	require.Equal(t, want, ov.NeedsTotal)
	require.Equal(t, 31, ndCard(t, ov.Attention, needMishaps).Count, "the mishaps keep their own size")
	require.Greater(t, tended, 31, "and none of it is in the head")

	number, tip, lane := ncHead(t, getHTMLBody(t, c.mux, "/console/"))
	require.Equal(t, "8", number)
	require.Equal(t, "Waiting on you", lane)
	require.Equal(t, "Counts what an agent or a plan waits on you for: 1 write held for your review, 1 lock declaration waits for you, "+
		"3 gates wait on you, 1 plan awaits your approval, 1 claim lapsed, 1 task in progress with no claim. To tend is not counted.", tip)

	n, tip := needsTotal([]attnCard{{Kind: needMishaps, Count: 1300, Title: "1300 mishaps to review"}, {Kind: needFinishLine, Count: 2}})
	require.Zero(t, n, "nothing waits: no number")
	require.Empty(t, tip)
	n, tip = needsTotal([]attnCard{{Kind: needGates, Count: 36, Blocking: true, Title: "36 gates wait on you"},
		{Kind: needMishaps, Count: 1300, Title: "1300 mishaps to review"}})
	require.Equal(t, 36, n, "36 gates waiting are 36, not one card")
	require.Equal(t, "Counts what an agent or a plan waits on you for: 36 gates wait on you. To tend is not counted.", tip)
}

// One table, three surfaces: the head is the sum of the sidebar's queue
// badges, each queue badge is the sum of its kinds' cards, each housekeeping
// badge is its own line's size, and only a queue lights the nav's mark.
func TestNcHead_EqualsTheQueueBadges(t *testing.T) {
	for _, lvl := range []level{levelBasic, levelStandard, levelAdvanced} {
		t.Run(lvl.String(), func(t *testing.T) { ncHeadEqualsTheQueueBadges(t, lvl) })
	}
}

func ncHeadEqualsTheQueueBadges(t *testing.T, lvl level) {
	feats := ndAllOn
	feats.FamilyFences = true
	c := ndNew(t, lvl.String(), feats)
	s := ndFixture(t, c)
	fpSeed(t, c.db, "example-web")
	for i := range 3 {
		ndMishap(t, c.db, "example-ops", "other: report", time.Now().UTC().Add(-time.Duration(i+2)*time.Minute))
	}
	// A step an agent holds while it waits for the owner's answer, and one
	// whose holder's lease ran out while it waited: each a gate, counted once.
	lease, expired := time.Now().UTC().Add(time.Hour), time.Now().UTC().Add(-10*time.Minute)
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Cut over the pool", Status: core.TaskInProgress,
		ClaimedBy: s.liveID, LeaseExpiresAt: &lease, Gate: core.TaskGate{Who: "owner", What: "pick the night"}})
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Rotate the key", Status: core.TaskInProgress,
		ClaimedBy: ndSession(t, c.db, "cc/nc-left", "example-ops", false), LeaseExpiresAt: &expired,
		Gate: core.TaskGate{Who: "owner", What: "approve the rotation"}})

	ov := ncRead(t, c.mux)
	byBadge := map[string]int{}
	for _, card := range ov.Attention {
		if badge, ok := needBadges[card.Kind]; ok {
			byBadge[badge] += card.Count
		}
		if badge, ok := needTendBadges[card.Kind]; ok {
			byBadge[badge] += card.Count
		}
	}
	page := sbPage(t, c.mux, "/console/")
	badges := sbBadges(t, page)
	queues := 0
	for _, sc := range knownScreens() {
		if sc.Badge == "" || sc.BadgeKind == badgePulse {
			continue
		}
		b, onNav := badges[sc.Href]
		if !onNav { // peer_auth's screens, and at a lower level what nothing waits on
			require.False(t, sc.BadgeKind == badgeQueue && byBadge[sc.Badge] > 0, "%s has something waiting and no way there", sc.ID)
			continue
		}
		require.Equal(t, byBadge[sc.Badge], b.Count, "%s counts its kinds' cards", sc.ID)
		require.Equal(t, string(sc.BadgeKind), b.Kind, sc.ID)
		if sc.BadgeKind == badgeQueue {
			queues += b.Count
		}
	}
	require.Equal(t, ov.NeedsTotal, queues, "the head is the queue badges added up")
	require.Equal(t, 1, badges["/console/locks"].Count, "the lock declaration is behind a badge at every level")
	frame, _ := atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
	require.Equal(t, ov.NeedsTotal, atSum(frame.Needs), "and what the tab's title counts")
	require.Equal(t, 11, ov.NeedsTotal, "the fixture's six, three proposed tasks, and the two gated steps in progress")
	require.Equal(t, 3, ndCard(t, ov.Attention, needGates).Count, "the fixture's gate and both gated steps")
	require.Equal(t, 1, ndCard(t, ov.Attention, needLapsed).Count, "the fixture's lapsed claim alone: a gated step is no second claim")
	require.Equal(t, sbBadge{Drawn: true, Kind: "tend", Count: 4}, badges["/console/mishaps"])
	require.Equal(t, sbBadge{Drawn: true, Kind: "tend", Count: 1}, badges["/console/gardener"])
	require.Contains(t, sbNav(t, page), "data-waiting", "a queue with something in it marks the nav")

	// Housekeeping alone marks nothing: a mishap and a proposal, no queue.
	quiet := ndNew(t, "advanced", ndAllOn)
	ndMishap(t, quiet.db, "example-ops", "other: report", time.Now().UTC().Add(-time.Minute))
	_, err := store.CreateProposal(context.Background(), quiet.db, store.ProposalArchive, map[string]any{"key": "nc-k1"})
	require.NoError(t, err)
	page = sbPage(t, quiet.mux, "/console/")
	badges = sbBadges(t, page)
	require.Equal(t, sbBadge{Drawn: true, Kind: "tend", Count: 1}, badges["/console/mishaps"], "its own number on its own row")
	require.Equal(t, sbBadge{Drawn: true, Kind: "tend", Count: 1}, badges["/console/gardener"])
	require.NotContains(t, sbNav(t, page), "data-waiting", "no agent waits on housekeeping: no dot on the rail, no mark on the phone bar")
	require.Zero(t, ncRead(t, quiet.mux).NeedsTotal)
	number, tip, lane := ncHead(t, page)
	require.Empty(t, number, "nothing waits: the head shows no number")
	require.Empty(t, tip)
	require.Equal(t, "Nothing waits on you", lane)
}

// The registry's badge kinds are the table's: a badge is a queue exactly
// when a blocking kind counts into it, a tend exactly when a housekeeping
// kind does, and the one pulse is neither. The Board has no badge at all.
func TestNcBadges_KindsFollowTheTable(t *testing.T) {
	queue, tend := map[string]bool{}, map[string]bool{}
	for _, badge := range needBadges {
		queue[badge] = true
	}
	for kind, badge := range needTendBadges {
		tend[badge] = true
		_, blocks := needBadges[kind]
		require.False(t, blocks, "%s is housekeeping or it blocks, never both", kind)
		require.False(t, queue[badge], "%s is a queue's badge and a housekeeping one", badge)
	}
	seen := map[string]bool{}
	for _, sc := range knownScreens() {
		if sc.ID == "board" {
			require.Empty(t, sc.Badge, "the Board asks nothing of the owner: no badge and no count")
		}
		if sc.Badge == "" {
			continue
		}
		seen[sc.Badge] = true
		switch {
		case queue[sc.Badge]:
			require.Equal(t, badgeQueue, sc.BadgeKind, "%s counts what an agent or a plan waits on", sc.ID)
		case tend[sc.Badge]:
			require.Equal(t, badgeTend, sc.BadgeKind, "%s is housekeeping", sc.ID)
		default:
			require.Equal(t, badgePulse, sc.BadgeKind, "%s counts no needs card: it is live", sc.ID)
		}
	}
	for badge := range queue {
		require.True(t, seen[badge], "no screen shows the %s queue", badge)
	}
	for badge := range tend {
		require.True(t, seen[badge], "no screen shows the %s size", badge)
	}
	for _, kind := range []string{needGatesOthers, needMishaps, needUpdates, needBackups, needProposals, needAutoApplied,
		needStale, needFinishLine} {
		_, blocks := needBadges[kind]
		require.False(t, blocks, "%s is never counted", kind)
	}
	require.Equal(t, laneOthers, needLane(needGatesOthers))
	require.Equal(t, laneTend, needLane(needMishaps))
	require.Equal(t, laneWaiting, needLane(needGates))

	// Only a queue is a waiting entry; a tend is drawn while non-zero.
	groups := navGroups(knownScreens(), "", navCounts{Mishaps: 2, Proposals: 3, Now: 0})
	require.Zero(t, groups.Waiting(), "housekeeping lights nothing")
	for _, g := range groups {
		for _, e := range g.Entries {
			switch e.ID {
			case "mishaps", "gardener":
				require.True(t, e.Shown, "%s shows its own number", e.ID)
			case "tasks", "plans":
				require.False(t, e.Shown, "%s: a queue at zero draws nothing", e.ID)
			}
		}
	}
	require.Equal(t, 1, navGroups(knownScreens(), "", navCounts{Tasks: 4, Mishaps: 2}).Waiting())
}

// The strip is laid out lane by lane: under Waiting on you each thing a
// group names is a card of its own and the rest of the group one card, the
// danger cards first; a gate on someone else is one line of its own; To
// tend is one line per group. The drawn counts add up to the head.
func TestNcStrip_LaysOutTheLanes(t *testing.T) {
	item := func(id string) attnCard { return attnCard{ID: id, Title: "thing " + id, Href: "/console/tasks/" + id} }
	lapsed := itemized(attnCard{Kind: needLapsed, Sev: "danger", Icon: "timer", Title: "5 claims lapsed", Href: "/console/tasks"},
		[]attnCard{item("a"), item("b"), item("c"), item("d"), item("e")})
	require.Equal(t, 5, lapsed.Count)
	require.Len(t, lapsed.Items, needItemsShown)
	require.Equal(t, "/console/tasks", lapsed.Href, "several: the list")
	one := itemized(attnCard{Kind: needGates, Sev: "warn", Icon: "flag", Title: "1 gate waits on you", Href: "/console/tasks"},
		[]attnCard{item("g")})
	require.Equal(t, "/console/tasks/g", one.Href, "a group of one links to that one")
	require.Equal(t, attnCard{Kind: needGates, Sev: "warn", Icon: "flag", Count: 1, ID: "g", Title: "thing g", Href: "/console/tasks/g"},
		one.Items[0], "an item takes its group's kind, tone and icon and counts one")

	cards := []attnCard{
		{Kind: needHeld, Sev: "warn", Count: 2, Title: "2 writes held for your review"},
		one, lapsed,
		{Kind: needGatesOthers, Sev: "info", Count: 2, Title: "2 gates wait on dana and lee"},
		{Kind: needProposals, Sev: "warn", Count: 40, Title: "40 gardener proposals waiting"},
		{Kind: needStale, Sev: "info", Count: 9, Title: "9 memories going stale"},
		{Kind: needMishaps, Sev: "danger", Count: 1300, Title: "1300 mishaps to review"},
		{Kind: needFinishLine, Sev: "ok", Count: 1, ID: "plan-a:x", Title: "x: one step from shipped"},
	}
	for i := range cards {
		_, cards[i].Blocking = needBadges[cards[i].Kind]
		cards[i].Lane = needLane(cards[i].Kind)
		for j := range cards[i].Items {
			cards[i].Items[j].Blocking, cards[i].Items[j].Lane = cards[i].Blocking, cards[i].Lane
		}
	}
	st := needStripOf(cards)
	var waiting []string
	drawn := 0
	for _, c := range st.Waiting {
		waiting = append(waiting, c.Kind+"/"+c.ID)
		drawn += c.Count
		require.True(t, c.Blocking)
	}
	require.Equal(t, []string{"claims-lapsed/a", "claims-lapsed/b", "claims-lapsed/c", "claims-lapsed/more", "held/", "gates/g"}, waiting,
		"danger first, then the model's order")
	more := st.Waiting[3]
	require.Equal(t, 2, more.Count)
	require.Equal(t, "+2 more", more.Title)
	require.Equal(t, "5 claims lapsed", more.Sub, "the rest names its group")
	require.Equal(t, "/console/tasks", more.Href)
	total, _ := needsTotal(cards)
	require.Equal(t, 8, total)
	require.Equal(t, total, drawn, "the cards' counts add up to the head")

	require.Equal(t, []string{needGatesOthers}, ndKinds(st.Others), "a gate on someone else is neither counted nor upkeep")
	require.Equal(t, 4, st.TendTotal)
	require.Equal(t, []string{needMishaps, needProposals, needStale}, ndKinds(st.Tend), "the danger line leads, and stays drawn")
	require.Equal(t, []string{needFinishLine}, ndKinds(st.TendFolded), "past one row of cards, the later lines fold")

	// One row of cards or fewer: nothing folds.
	short := needStripOf(slices.DeleteFunc(slices.Clone(cards), func(c attnCard) bool { return c.Kind == needLapsed }))
	require.Len(t, short.Waiting, 2)
	require.Len(t, short.Tend, 4)
	require.Empty(t, short.TendFolded)
	// To tend can hold three danger lines at most, so a fold hides none.
	require.Equal(t, 3, needTendShown)
}

// The page draws the lanes in order with their names, every card and line
// under an id of its own, and the fold as a details element with no script.
func TestNcStrip_DrawsTheLanes(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	c.backups.status = backup.Status{}
	gone := ndSession(t, c.db, "cc/nc-gone", "example-ops", false)
	expired := time.Now().UTC().Add(-30 * time.Minute)
	for _, title := range []string{"Second lapsed", "Third lapsed", "Fourth lapsed"} {
		ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: title, Status: core.TaskInProgress,
			ClaimedBy: gone, LeaseExpiresAt: &expired})
	}

	body := ndMain(t, getHTMLBody(t, c.mux, "/console/"))
	strip := body[strings.Index(body, `<section class="ov2-attn" id="needs" data-rows aria-label="Needs you">`):]
	strip = strip[:strings.Index(strip, "</section>")]
	drawn, ids := ncDrawn(strip)
	require.Equal(t, []string{
		"card:claims-lapsed", "card:claims-lapsed", "card:claims-lapsed", "card:claims-lapsed",
		"card:held", "card:lock-declarations", "card:gates", "card:plan-approval", "card:claims-unclaimed",
		"line:gates-others",
		"line:mishaps", "line:backups", "line:proposals",
		"line:finish-line",
	}, drawn)
	require.Equal(t, "need-claims-lapsed-more", ids[3], "the fourth lapsed claim is the rest of its group")
	require.Contains(t, ids, "need-gates-"+s.gateID)
	require.Contains(t, ids, "need-held")
	seen := map[string]bool{}
	for _, id := range ids {
		require.False(t, seen[id], "two elements share the id %s", id)
		seen[id] = true
	}
	number, _, lane := ncHead(t, strip)
	require.Equal(t, "9", number)
	require.Equal(t, "Waiting on you", lane)

	order := []string{
		`<div class="ov2-attn-waiting" data-need-lane="waiting">`,
		`<span class="ov2-attn-lane">Waiting on others</span><span class="ov2-attn-note">not counted</span>`,
		`<div class="ov2-attn-lines" data-need-lane="others">`,
		`<span class="ov2-attn-lane">To tend</span><span class="ov2-attn-note">not counted</span>`,
		`<div class="ov2-attn-lines" data-need-lane="tend">`,
		`<details class="ov2-attn-fold" id="needs-tend-more">`,
		`<summary><span class="ov2-attn-fold-closed">Show all 4</span><span class="ov2-attn-fold-open">Show fewer</span></summary>`,
	}
	at := -1
	for _, mark := range order {
		i := strings.Index(strip, mark)
		require.Greater(t, i, at, "%s comes after the one before it", mark)
		at = i
	}
	require.NotContains(t, strip, "<details class=\"ov2-attn-fold\" id=\"needs-tend-more\" open", "the page never opens the fold itself: the browser keeps it as the owner left it")
	// The gate on someone else keeps the owner's own action one click away.
	require.Contains(t, strip, `<div class="ov2-attn-line" data-row tabindex="-1" id="need-gates-others" data-sev="info" data-need="gates-others"><a class="ov2-attn-main" href="/console/tasks/`+s.otherGateID+`">`)
	require.Contains(t, strip, "1 gate waits on reviewer:dana")
	// The rest of a group is on the Tasks list, which every level offers, at
	// the first of its claims.
	require.Contains(t, strip, `<div class="ov2-attn-card" data-row tabindex="-1" id="need-claims-lapsed-more" data-sev="danger" data-need="claims-lapsed" data-blocking>`)
	require.Regexp(t, `id="need-claims-lapsed-more"[^>]*>\s*<a class="ov2-attn-main" href="/console/tasks#tl-[0-9A-Z]{26}">`, strip)
	require.Contains(t, strip, `<strong title="&#43;1 more">&#43;1 more</strong><span title="4 claims lapsed">4 claims lapsed</span>`)

	// The rail and its chevrons are gone with the script that drove them.
	page := getHTMLBody(t, c.mux, "/console/")
	for _, gone := range []string{"data-attn-rail", "data-attn-prev", "data-attn-next", "ov2-attn-nav"} {
		require.NotContains(t, page, gone)
		require.NotContains(t, string(consoleCSS), gone)
	}
	css := string(consoleCSS)
	require.Regexp(t, `(?s)\.ov2-attn-waiting \{[^}]*display: grid;[^}]*repeat\(auto-fill,`, css, "the cards wrap: none waits out of sight to the side")
	require.NotRegexp(t, `\.ov2-attn-waiting \{[^}]*overflow`, css, "and the lane never scrolls sideways")
}

// At Basic, where Now is not on the sidebar, every lapsed claim is still a
// card with its own link and its own Release claim, and the rest of the
// group opens the Tasks list: the group once linked Now there, so several
// lapsed claims were a danger card with no link and no button. The link
// lands on the list's first lapsed claim, under the gates Needs you leads
// with, not at the list's top (the card once opened Now at its top, a
// screen above its list).
func TestNcStrip_BasicReleasesEveryLapsedClaim(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	gone := ndSession(t, c.db, "cc/nc-gone", "example-ops", false)
	expired := time.Now().UTC().Add(-30 * time.Minute)
	var tasks []string
	for i := range 5 {
		// Created newest first: the list's order is not the order they were
		// written in, nor the strip's.
		tasks = append(tasks, ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Lapsed " + strconv.Itoa(i),
			Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &expired,
			CreatedAt: time.Now().UTC().Add(-time.Duration(i+1) * time.Hour)}))
	}
	// Two gates on the owner lead the list's Needs you, a plan's step among
	// them, and a claimless start follows the lapsed claims.
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Sign the lease", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "sign it"}})
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Pick the window", PlanSlug: "ops-move",
		Gate: core.TaskGate{Who: "owner", What: "pick it"}})
	claimless := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Started by hand", Status: core.TaskInProgress})

	var list tasksData
	getJSON(t, c.mux, "/console/tasks?format=json", &list)
	var firstLapsed string
	for i, r := range list.NeedsYou {
		if r.Status == string(core.TaskInProgress) && r.ClaimedBy != "" {
			require.Equal(t, 2, i, "the gates lead the list's Needs you")
			firstLapsed = r.ID
			break
		}
	}
	require.Equal(t, tasks[4], firstLapsed, "the list draws the oldest-created lapsed claim first")

	ov := ncRead(t, c.mux)
	group := ndCard(t, ov.Attention, needLapsed)
	require.Equal(t, 5, group.Count)
	require.Equal(t, "/console/tasks#tl-"+firstLapsed, group.Href, "the group opens the list at its first lapsed claim")
	require.Len(t, group.Items, needItemsShown)
	require.Equal(t, 8, ov.NeedsTotal)
	require.Equal(t, "/console/tasks/"+claimless, ndCard(t, ov.Attention, needUnclaimed).Href, "a group of one opens that one")
	require.Contains(t, getHTMLBody(t, c.mux, "/console/tasks"), `id="tl-`+firstLapsed+`"`, "the row the link names is on the list")

	body := ndMain(t, getHTMLBody(t, c.mux, "/console/"))
	shown := 0
	for _, id := range tasks {
		if !strings.Contains(body, `id="need-claims-lapsed-`+id+`"`) {
			continue
		}
		shown++
		require.Regexp(t, `id="need-claims-lapsed-`+id+`"[^>]*>\s*<a class="ov2-attn-main" href="/console/tasks/`+id+`">`, body)
		require.Contains(t, body, `<form class="ov2-attn-act" method="post" action="/console/tasks/`+id+`/release">`)
	}
	require.Equal(t, needItemsShown, shown)
	require.Regexp(t, `id="need-claims-lapsed-more"[^>]*>\s*<a class="ov2-attn-main" href="/console/tasks#tl-`+firstLapsed+`">`, body,
		"the rest is a link at Basic too")
	require.NotContains(t, body, `href="/console/now"`, "Basic's sidebar has no Now")
}

// A gate is drawn as its question: the asking agent's words on the card,
// and a field for the answer beside Mark as handled. The answer posts to
// the task's own gate route as its note, comes back to the strip, and reads
// back from the task. A gate that asks nothing shows who and what and keeps
// the one-click action.
func TestNcGate_IsDrawnAsItsQuestion(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	now := time.Now().UTC()
	asked := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Owner approves the maintenance window",
		Kind: core.TaskKindGate, CreatedAt: now.Add(-9 * time.Hour),
		Gate: core.TaskGate{Who: "owner", What: "approve the storage maintenance window", Decision: "Saturday night or Sunday morning?"}})
	plain := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Sign off the vendor renewal",
		Kind: core.TaskKindGate, CreatedAt: now.Add(-8 * time.Hour),
		Gate: core.TaskGate{Who: "owner", What: "sign the vendor renewal"}})
	// A step that waits on the gate goes ahead once it is answered.
	behind := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Run the migration", DependsOn: []string{asked}})

	gates := ndCard(t, ncRead(t, c.mux).Attention, needGates)
	require.Len(t, gates.Items, 2)
	q, p := gates.Items[0], gates.Items[1]
	require.Equal(t, asked, q.ID)
	require.Equal(t, "Saturday night or Sunday morning?", q.Question, "in the agent's words")
	require.Equal(t, "waits on you: approve the storage maintenance window", q.Sub)
	require.Equal(t, "Mark as handled", q.Action.Label, "the action keeps its name")
	mark := gmMark(t, c.db, asked)
	require.Equal(t, &needAnswer{Name: "note", Mark: mark, Max: 2000, Label: "Your answer to: Saturday night or Sunday morning?",
		Placeholder: "Your answer: the agent reads it"}, q.Action.Answer)
	require.Equal(t, []needField{{"next", "/console/#needs"}, {"mark", mark}}, q.Action.Fields, "and which question it answers")
	require.Equal(t, plain, p.ID)
	require.Empty(t, p.Question)
	require.Equal(t, "waits on you: sign the vendor renewal", p.Sub, "no question: who and what")
	require.Nil(t, p.Action.Answer, "and the one-click action")

	body := ndMain(t, getHTMLBody(t, c.mux, "/console/"))
	require.Contains(t, body, `<q class="ov2-attn-q" title="Saturday night or Sunday morning?">Saturday night or Sunday morning?</q>`)
	// The field keeps what was typed through a live refresh: the morph skips
	// it (data-live-skip), and its id and its card's are the task's.
	require.Contains(t, body, `<div class="ov2-attn-card" data-row tabindex="-1" id="need-gates-`+asked+`" data-sev="warn" data-need="gates" data-blocking>`)
	require.Contains(t, body, `<form class="ov2-attn-act" method="post" action="/console/tasks/`+asked+`/gate/clear">
          <input type="hidden" name="next" value="/console/#needs"><input type="hidden" name="mark" value="`+mark+`">
          <input class="ov2-attn-answer" id="need-answer-`+asked+`-`+mark+`" type="text" name="note" maxlength="2000" autocomplete="off" data-live-skip placeholder="Your answer: the agent reads it" aria-label="Your answer to: Saturday night or Sunday morning?">
          <button class="btn small" data-row-key="a" aria-keyshortcuts="a" type="submit" data-need-act title="The gate is cleared with your answer as its note, and what waits on it goes ahead once nothing else blocks it">`)
	require.Equal(t, 1, strings.Count(body, `class="ov2-attn-answer"`), "the gate that asks nothing has no field")
	require.NotContains(t, body, `id="need-answer-`+plain)

	// The answer posts with the action, to the existing route.
	form := url.Values{"note": {"  Sunday morning,\n after the backup  "}}
	for _, f := range q.Action.Fields {
		form.Set(f.Name, f.Value)
	}
	rr := ndPost(c.mux, q.Action.Post, form, true)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	loc := rr.Header().Get("X-Seam-Location")
	require.True(t, strings.HasPrefix(loc, "/console/?notice="), loc)
	require.True(t, strings.HasSuffix(loc, "#needs"), loc)
	got, err := store.TaskByID(context.Background(), c.db, asked)
	require.NoError(t, err)
	require.Equal(t, core.TaskDone, got.Status, "the gate is done")
	require.Equal(t, "Sunday morning, after the backup", got.Gate.Note, "the answer is the gate's note, as one line")
	require.Equal(t, gateClearedByOwner, got.Gate.ClearedBy)
	var task struct {
		Gate struct {
			Note string `json:"note"`
		} `json:"gate"`
	}
	getJSON(t, c.mux, "/console/tasks/"+asked+"?format=json", &task)
	require.Equal(t, "Sunday morning, after the backup", task.Gate.Note, "it reads back from the task")
	ready, err := store.ReadyTasks(context.Background(), c.db, "example-ops")
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(ready, func(r core.Task) bool { return r.ID == behind }), "the step behind the gate goes ahead")

	// The page it lands on draws the strip without the answered gate, and
	// the other gate still on its own card.
	landed := getHTMLBody(t, c.mux, loc)
	require.NotContains(t, landed, `id="need-gates-`+asked+`"`)
	require.Contains(t, landed, `id="need-gates-`+plain+`"`)
	require.Equal(t, 1, ncRead(t, c.mux).NeedsTotal)
	// It lands with its notice in the layout's keyed slot, which is always
	// there, ahead of the page's root, and the root is keyed too: the morph
	// matches both by id. With an unkeyed notice ahead of an unkeyed root,
	// the root was morphed into the notice and the page built again, which
	// dropped an answer typed into another gate's field.
	require.Regexp(t, `<div id="flash-slot"><div class="section notice" role="status" data-flash="ok">[^<]*</div>\s*</div>\s*<div class="overview-page" data-overview id="overview-page">`, landed)

	// The one-click action clears a gate with no note.
	rr = ndAct(t, c.mux, p)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	got, err = store.TaskByID(context.Background(), c.db, plain)
	require.NoError(t, err)
	require.Equal(t, core.TaskDone, got.Status)
	require.Empty(t, got.Gate.Note)
	require.NotContains(t, getHTMLBody(t, c.mux, "/console/"), `id="needs"`, "nothing waits and nothing is to tend: no strip")
}

// The answer is the owner's hand, like every gate clear: an agent's process
// and a paired device are refused, and the gate stays open.
func TestNcGate_AnswerIsTheOwnersHands(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	gate := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Pick the window", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "pick", Decision: "Which night?"}})
	item := ndItem(t, ncRead(t, c.mux).Attention, needGates)
	for _, caller := range uohCallers(t) {
		if caller.owner {
			continue
		}
		rr := uohPost(t, c.mux, caller, item.Action.Post, "note=Tuesday")
		uohRequireRefused(t, rr, caller, caller.name)
		got, err := store.TaskByID(context.Background(), c.db, gate)
		require.NoError(t, err)
		require.True(t, got.Gate.Open(), caller.name)
		require.Empty(t, got.Gate.Note, caller.name)
	}
}

// The commonest wait counts: an agent that needs the owner's answer gates
// the step it holds, keeps its claim and waits. That step is in progress,
// and it is a gate on the owner all the same: in the head, in the Tasks
// badge, on the strip as its question with the answer field, and in the
// Tasks list's Needs you with its holder. It counts once whatever became of
// its claim, never as a lapsed or claimless claim too. A held step gated on
// someone else, and a step done or dropped with its gate never cleared, do
// not count.
func TestNcHeldGate_CountsWhileAnAgentHoldsItsStep(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	ctx := context.Background()
	now := time.Now().UTC()
	live := ndSession(t, c.db, "cc/nc-live", "example-ops", true)
	gone := ndSession(t, c.db, "cc/nc-gone", "example-ops", false)
	lease, expired := now.Add(time.Hour), now.Add(-20*time.Minute)
	held := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Cut over the storage pool", PlanSlug: "storage",
		Status: core.TaskInProgress, ClaimedBy: live, LeaseExpiresAt: &lease, CreatedAt: now.Add(-5 * time.Hour),
		Gate: core.TaskGate{Who: "owner", What: "pick the cutover night", Decision: "Tuesday or Thursday night?"}})
	lapsed := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Rotate the signing key",
		Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &expired, CreatedAt: now.Add(-4 * time.Hour),
		Gate: core.TaskGate{Who: "owner", What: "approve the rotation"}})
	claimless := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Resize the volume",
		Status: core.TaskInProgress, CreatedAt: now.Add(-3 * time.Hour),
		Gate: core.TaskGate{Who: "owner", What: "confirm the size"}})
	other := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Review the firewall change",
		Status: core.TaskInProgress, ClaimedBy: live, LeaseExpiresAt: &lease,
		Gate: core.TaskGate{Who: "reviewer:dana", What: "read the change"}})
	done := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Shipped anyway", Status: core.TaskDone,
		Gate: core.TaskGate{Who: "owner", What: "sign"}})
	dropped := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Given up", Status: core.TaskDropped,
		Gate: core.TaskGate{Who: "owner", What: "sign"}})

	// The predicate, case by case.
	for _, tc := range []struct {
		name string
		task core.Task
		gate bool
		need string
	}{
		{"an open step gated on the owner", core.Task{Status: core.TaskOpen, Gate: core.TaskGate{Who: "owner"}}, true, ownerNeedGate},
		{"held under a live claim", core.Task{Status: core.TaskInProgress, ClaimedBy: live, LeaseExpiresAt: &lease, Gate: core.TaskGate{Who: "Owner:ops"}}, true, ownerNeedGate},
		{"its claim lapsed", core.Task{Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &expired, Gate: core.TaskGate{Who: "owner"}}, true, ownerNeedGate},
		{"no claim at all", core.Task{Status: core.TaskInProgress, Gate: core.TaskGate{Who: "owner"}}, true, ownerNeedGate},
		{"held, gated on someone else", core.Task{Status: core.TaskInProgress, ClaimedBy: live, LeaseExpiresAt: &lease, Gate: core.TaskGate{Who: "reviewer:dana"}}, false, ""},
		{"lapsed, gated on someone else", core.Task{Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &expired, Gate: core.TaskGate{Who: "reviewer:dana"}}, false, ownerNeedLapsed},
		{"held, its gate cleared", core.Task{Status: core.TaskInProgress, ClaimedBy: live, LeaseExpiresAt: &lease, Gate: core.TaskGate{Who: "owner", ClearedAt: &now}}, false, ""},
		{"lapsed, its gate cleared", core.Task{Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &expired, Gate: core.TaskGate{Who: "owner", ClearedAt: &now}}, false, ownerNeedLapsed},
		{"done", core.Task{Status: core.TaskDone, Gate: core.TaskGate{Who: "owner"}}, false, ""},
		{"dropped", core.Task{Status: core.TaskDropped, Gate: core.TaskGate{Who: "owner"}}, false, ""},
		{"a gate in progress", core.Task{Kind: core.TaskKindGate, Status: core.TaskInProgress, Gate: core.TaskGate{Who: "owner"}}, true, ownerNeedGate},
		{"a gate done", core.Task{Kind: core.TaskKindGate, Status: core.TaskDone, Gate: core.TaskGate{Who: "owner"}}, false, ""},
	} {
		require.Equal(t, tc.gate, ownerGateOpen(tc.task), tc.name)
		require.Equal(t, tc.need, ownerNeed(tc.task, now), "%s: counted once", tc.name)
	}

	// The strip and the head.
	ov := ncRead(t, c.mux)
	require.Equal(t, 3, ov.NeedsTotal, "the held step, the one whose claim lapsed and the claimless one, each once")
	require.Equal(t, []string{needGates}, ndKinds(ov.Attention), "no lapsed claim, no claimless start, nothing on someone else")
	gates := ndCard(t, ov.Attention, needGates)
	require.Equal(t, 3, gates.Count)
	var ids []string
	for _, item := range gates.Items {
		ids = append(ids, item.ID)
	}
	require.Equal(t, []string{held, lapsed, claimless}, ids, "the one that has waited longest first")
	require.Equal(t, "waits on you: pick the cutover night · claimed by cc/nc-live", gates.Items[0].Sub, "it says who holds it")
	require.Equal(t, "Tuesday or Thursday night?", gates.Items[0].Question)
	require.Equal(t, "note", gates.Items[0].Action.Answer.Name)
	require.Equal(t, "waits on you: approve the rotation · claim lapsed, was cc/nc-gone", gates.Items[1].Sub)
	require.Equal(t, "waits on you: confirm the size · in progress with no claim", gates.Items[2].Sub)
	body := ndMain(t, getHTMLBody(t, c.mux, "/console/"))
	number, _, _ := ncHead(t, body)
	require.Equal(t, "3", number)
	require.Contains(t, body, `<q class="ov2-attn-q" title="Tuesday or Thursday night?">Tuesday or Thursday night?</q>`)
	require.Contains(t, body, `<input class="ov2-attn-answer" id="need-answer-`+held+`-`+gmMark(t, c.db, held)+`" type="text" name="note"`)
	for _, id := range []string{other, done, dropped} {
		require.NotContains(t, body, `id="need-gates-`+id+`"`)
	}

	// The Tasks badge.
	page := sbPage(t, c.mux, "/console/")
	require.Equal(t, sbBadge{Drawn: true, Kind: "queue", Count: 3}, sbBadges(t, page)["/console/tasks"], "the badge counts what the head counts")
	require.Contains(t, sbNav(t, page), "data-waiting")

	// The Tasks list's Needs you: the plan step too, each as a gate, the
	// held one with its holder and its live claim.
	list := bkPage(t, c.mux, "/console/tasks?format=json")
	rows := map[string]taskRow{}
	for _, r := range list.NeedsYou {
		rows[r.ID] = r
		require.Equal(t, rowNeedGate, taskNeed(r, now), r.Title)
	}
	require.Len(t, rows, 3)
	for _, id := range []string{held, lapsed, claimless} {
		require.Contains(t, rows, id)
	}
	require.True(t, rows[held].ClaimLive)
	require.NotNil(t, rows[held].Holder)
	require.Equal(t, "cc/nc-live", rows[held].Holder.Name, "the row still carries who holds it")
	for _, r := range list.InProgress {
		require.NotEqual(t, held, r.ID, "it no longer sits under In progress as if work were moving")
	}
	require.ElementsMatch(t, []string{held, lapsed, claimless}, tlGroupIDs(getHTMLBody(t, c.mux, "/console/tasks"), "needs"),
		"the page draws them under Needs you")

	// Answered from the strip while the agent still holds the step: the gate
	// clears with the note, and the claim stays the agent's.
	form := url.Values{"note": {"Thursday night"}}
	for _, f := range gates.Items[0].Action.Fields {
		form.Set(f.Name, f.Value)
	}
	rr := ndPost(c.mux, gates.Items[0].Action.Post, form, true)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	got, err := store.TaskByID(ctx, c.db, held)
	require.NoError(t, err)
	require.Equal(t, core.TaskInProgress, got.Status)
	require.Equal(t, live, got.ClaimedBy, "the holder keeps its claim")
	require.False(t, got.Gate.Open())
	require.Equal(t, "Thursday night", got.Gate.Note)
	require.Equal(t, 2, ncRead(t, c.mux).NeedsTotal)

	// Once its gate is cleared, the step whose claim lapsed is a lapsed
	// claim: the next thing to settle, still counted once.
	rr = ndAct(t, c.mux, gates.Items[1])
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	ov = ncRead(t, c.mux)
	require.Equal(t, 2, ov.NeedsTotal)
	require.Equal(t, []string{needGates, needLapsed}, ndKinds(ov.Attention))
	require.Equal(t, lapsed, ndItem(t, ov.Attention, needLapsed).ID)
	require.Equal(t, claimless, ndItem(t, ov.Attention, needGates).ID)
	require.Equal(t, 2, sbBadges(t, sbPage(t, c.mux, "/console/"))["/console/tasks"].Count)
}

// Gates that wait on someone else are neither counted nor upkeep: one line
// of their own that names who they wait on, and opens the Tasks list's
// Waiting on others with plan steps shown, where each is listed. The gate's
// own page still offers the owner Mark as handled.
func TestNcOthers_SeveralOpenTheTasksGroup(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	gate := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Review the firewall change", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "reviewer:dana", What: "read the change"}})
	step := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Rack the disks", PlanSlug: "storage",
		Gate: core.TaskGate{Who: "hardware", What: "the disks arrive"}})

	ov := ncRead(t, c.mux)
	card := ndCard(t, ov.Attention, needGatesOthers)
	require.Equal(t, 2, card.Count)
	require.Equal(t, "2 gates wait on reviewer:dana and hardware", card.Title, "it says who they wait on")
	require.Equal(t, "/console/tasks?steps=1#"+taskGroupID(taskGroupWaiting), card.Href)
	require.Equal(t, laneOthers, card.Lane)
	require.Zero(t, ov.NeedsTotal, "they do not wait on the owner")

	body := ndMain(t, getHTMLBody(t, c.mux, "/console/"))
	number, _, lane := ncHead(t, body)
	require.Empty(t, number)
	require.Equal(t, "Nothing waits on you", lane)
	require.Contains(t, body, `<span class="ov2-attn-lane">Waiting on others</span><span class="ov2-attn-note">not counted</span>`)
	require.NotContains(t, body, `<span class="ov2-attn-lane">To tend</span>`, "and they are not filed under upkeep")
	require.Contains(t, body, `<div class="ov2-attn-line" data-row tabindex="-1" id="need-gates-others" data-sev="info" data-need="gates-others"><a class="ov2-attn-main" href="/console/tasks?steps=1#tl-g-waiting">`)

	list := getHTMLBody(t, c.mux, "/console/tasks?steps=1")
	at := strings.Index(list, `id="tl-g-waiting"`)
	require.GreaterOrEqual(t, at, 0, "the Tasks list draws Waiting on others")
	for _, id := range []string{gate, step} {
		require.Contains(t, list[at:], `id="tl-`+id+`"`, "the group lists it")
	}
	require.Contains(t, getHTMLBody(t, c.mux, "/console/tasks/"+gate), `action="/console/tasks/`+gate+`/gate/clear"`,
		"the owner can still mark it as handled on its page")
}

// Nothing is counted twice. A stale memory the gardener already proposes to
// retire is in the head through neither line, the stale line keeps
// Retrieval's count, and it says how many of its memories a proposal
// already waits for, so the two lines are not read as two piles of work.
func TestNcStale_SaysWhatTheGardenerAlreadyProposes(t *testing.T) {
	db, mgr, mux := stConsole(t, 90)
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -300)
	a := stWrite(t, mgr, "example-ops", "quiet-a", old, old)
	b := stWrite(t, mgr, "example-ops", "quiet-b", old, old)
	c := stWrite(t, mgr, "example-ops", "quiet-c", old, old)
	stale := func() attnCard {
		var ov ncOverview
		getJSON(t, mux, "/console/?format=json", &ov)
		require.Zero(t, ov.NeedsTotal, "neither line is in the head")
		return ndCard(t, ov.Attention, needStale)
	}
	require.Equal(t, 3, stale().Count)
	require.Equal(t, "not updated, not read and reached no agent in 90d · consider retiring", stale().Sub)

	ctx := context.Background()
	_, err := store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{"key": "nc-a", "id": a.ID})
	require.NoError(t, err)
	card := stale()
	require.Equal(t, 3, card.Count, "the count stays Retrieval's rows")
	require.Equal(t, "3 memories going stale", card.Title)
	require.Equal(t, "not updated, not read and reached no agent in 90d · 1 already has a gardener proposal", card.Sub)

	// A merge names both of its sides.
	_, err = store.CreateProposal(ctx, db, store.ProposalMerge, map[string]any{"key": "nc-m",
		"keep": map[string]any{"id": b.ID}, "drop": map[string]any{"id": a.ID}})
	require.NoError(t, err)
	require.Equal(t, "not updated, not read and reached no agent in 90d · 2 already have a gardener proposal", stale().Sub, "a memory two proposals name is one")

	var ret retrievalData
	getJSON(t, mux, "/console/retrieval?format=json", &ret)
	waiting := 0
	for _, row := range ret.Stale {
		if row.Proposal != nil {
			waiting++
		}
	}
	require.Equal(t, 2, waiting, "Retrieval marks the same rows")
	require.Len(t, ret.Stale, 3)

	_, err = store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{"key": "nc-c", "id": c.ID})
	require.NoError(t, err)
	require.Equal(t, "not updated, not read and reached no agent in 90d · a gardener proposal already waits for each", stale().Sub)
}

// Each access request is a card of its own that opens its own page (the
// approval is a passkey ceremony there), named by its project only.
func TestNcAccess_EachRequestIsItsOwnCard(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	var ids []string
	for i, proc := range []string{"nc-proc-a", "nc-proc-b"} {
		// The older request first, as the Access page lists them.
		a, err := store.CreateAccessApproval(ctx, lc.db, store.AccessRequest{Project: lockedSlug, Kind: store.AccessKindRequest,
			Lease: time.Hour, TTL: 15 * time.Minute, PeerUID: 501, PeerPID: 4242, ProcessKey: proc}, now.Add(time.Duration(i-2)*time.Minute))
		require.NoError(t, err)
		ids = append(ids, a.ID)
	}
	req := httptest.NewRequest(http.MethodGet, "/console/?format=json", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	rr := lc.do(req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var ov ncOverview
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &ov))
	access := ndCard(t, ov.Attention, needAccess)
	require.Equal(t, 2, access.Count)
	require.Equal(t, "/console/access", access.Href)
	require.True(t, access.Blocking)
	require.Len(t, access.Items, 2)
	for i, item := range access.Items {
		require.Equal(t, ids[i], item.ID)
		require.Equal(t, "Access request for "+lockedSlug, item.Title)
		require.Equal(t, "/console/access/"+ids[i], item.Href)
		require.Nil(t, item.Action, "an approval is a passkey ceremony on its own page")
	}
	require.Equal(t, 2, ov.NeedsTotal)
}

// Several presented plans are approved each on its own card, and approving
// one leaves the other on the strip.
func TestNcPlans_EachIsApprovedOnItsOwnCard(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	ndCapture(t, c.mgr, "example-ops", "one", plans.StatusPresented)
	ndCapture(t, c.mgr, "example-web", "two", plans.StatusPresented)
	group := ndCard(t, ncRead(t, c.mux).Attention, needPlans)
	require.Len(t, group.Items, 2)
	var one attnCard
	for _, item := range group.Items {
		if item.Title == "plan:one" {
			one = item
		}
	}
	require.Equal(t, "/console/plans/one/approve?project=example-ops", one.Action.Post)
	rr := ndAct(t, c.mux, one)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	left := ndCard(t, ncRead(t, c.mux).Attention, needPlans)
	require.Equal(t, 1, left.Count)
	require.Equal(t, "plan:two", left.Items[0].Title)
}
