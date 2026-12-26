package console

// Tests of what the count means (plan:console-next H1, the owner's decision
// that only what an agent or a plan waits on counts): Home's head, the lanes
// nothing counts, a gate answered in place, and the sidebar's badge kinds,
// all read from one table (needBadges).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/backup"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

// ncHead is the number Home's head draws, 0 while nothing waits.
func ncHead(t *testing.T, page string) int {
	t.Helper()
	m := hmHeadRe.FindStringSubmatch(page)
	if m == nil {
		require.Contains(t, page, `<span class="mv2-count">Nothing waits on you</span>`)
		return 0
	}
	n, err := strconv.Atoi(m[2])
	require.NoError(t, err)
	return n
}

// The head counts what an agent or a plan waits on the owner for and nothing
// else: thirty mishap reports, a proposal, a stale backup and a gate on
// someone else add nothing to it, and three gates on the owner add three.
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

	d := ndRead(t, c.mux)
	want := 0
	for _, row := range ndRows(d) {
		_, waits := needBadges[row.Kind]
		require.Equal(t, waits, row.Blocking, "%s: Blocking is the table's word", row.Kind)
		if row.Blocking {
			want++
		}
	}
	require.Equal(t, 8, want, "a held write, a lock declaration, three gates, a plan, a lapsed claim and a claimless start")
	require.Equal(t, want, d.Count)
	require.Equal(t, "31 mishaps to review", ndLine(t, d, needMishaps).Title, "the mishaps keep their own size, and none of it is in the head")
	require.Equal(t, 8, ncHead(t, getHTMLBody(t, c.mux, homePath)))
	require.Contains(t, d.CountTip, "Housekeeping is not counted.")
}

// One table, three surfaces: the head is the sum of the sidebar's queue
// badges, each queue badge is the sum of its kinds' rows, each housekeeping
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

	d := ndRead(t, c.mux)
	byBadge := map[string]int{}
	for _, row := range ndRows(d) {
		if badge, ok := needBadges[row.Kind]; ok {
			byBadge[badge]++
		}
		if badge, ok := needTendBadges[row.Kind]; ok {
			n, _, _ := strings.Cut(row.Title, " ") // the line says its size
			size, err := strconv.Atoi(n)
			require.NoError(t, err, row.Title)
			byBadge[badge] += size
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
		require.Equal(t, byBadge[sc.Badge], b.Count, "%s counts its kinds' rows", sc.ID)
		require.Equal(t, string(sc.BadgeKind), b.Kind, sc.ID)
		if sc.BadgeKind == badgeQueue {
			queues += b.Count
		}
	}
	require.Equal(t, d.Count, queues, "the head is the queue badges added up")
	require.Equal(t, 1, badges["/console/locks"].Count, "the lock declaration is behind a badge at every level")
	frame, _ := atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
	require.Equal(t, d.Count, atSum(frame.Needs), "and what the tab's title counts")
	require.Equal(t, 11, d.Count, "the fixture's six, three proposed tasks, and the two gated steps in progress")
	require.Len(t, ndOf(d, needGates), 3, "the fixture's gate and both gated steps")
	require.Len(t, ndOf(d, needLapsed), 1, "the fixture's lapsed claim alone: a gated step is no second claim")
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
	require.Zero(t, ndRead(t, quiet.mux).Count)
	require.Zero(t, ncHead(t, page), "nothing waits: the head shows no number")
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
			require.Equal(t, badgePulse, sc.BadgeKind, "%s counts nothing that waits: it is live", sc.ID)
		}
	}
	for badge := range queue {
		require.True(t, seen[badge], "no screen shows the %s queue", badge)
	}
	for badge := range tend {
		require.True(t, seen[badge], "no screen shows the %s size", badge)
	}
	for _, kind := range []string{needGatesOthers, needMishaps, needUpdates, needBackups, needProposals, needAutoApplied,
		needStale} {
		_, blocks := needBadges[kind]
		require.False(t, blocks, "%s is never counted", kind)
	}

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

// The page draws the lanes in order with their names: what waits, the loose
// ends, the gates on someone else, housekeeping. The last two say they are
// not counted, every row is under an id of its own, and nothing the first
// screen draws is folded away or out of sight to the side.
func TestNcHome_DrawsTheLanes(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	c.backups.status = backup.Status{}
	gone := ndSession(t, c.db, "cc/nc-gone", "example-ops", false)
	expired := time.Now().UTC().Add(-30 * time.Minute)
	for _, title := range []string{"Second lapsed", "Third lapsed", "Fourth lapsed"} {
		ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: title, Status: core.TaskInProgress,
			ClaimedBy: gone, LeaseExpiresAt: &expired})
	}

	page := getHTMLBody(t, c.mux, homePath)
	lvInOrder(t, page,
		`data-home-lane="waiting"`, `Waiting on you</span> <span class="n">4</span>`,
		`data-home-lane="loose"`, `Loose ends</span> <span class="n">5</span>`,
		`data-home-lane="others"`, `Waiting on others</span> <span class="n" title="Not counted">1</span>`,
		`data-home-lane="tend"`, `Housekeeping</span> <span class="n" title="Not counted">3</span>`)
	require.Equal(t, 9, ncHead(t, page))
	seen := map[string]bool{}
	for _, r := range hmRows(t, page) {
		require.False(t, seen[r.Dom], "two rows share the id %s", r.Dom)
		seen[r.Dom] = true
	}
	require.Len(t, seen, 13, "every row is drawn")
	require.Contains(t, page, "1 gate waits on reviewer:dana")

	// What the first screen says once: the queue is drawn by Home alone.
	for _, gone := range []string{`id="needs"`, `id="motion"`, "ov2-attn", "ov2-live", "ov2-vitals", `id="sky"`} {
		require.NotContains(t, page, gone)
	}
}

// At Basic, where Now is not on the sidebar, every lapsed claim is a row with
// its own Release claim, however many there are.
func TestNcHome_BasicReleasesEveryLapsedClaim(t *testing.T) {
	c := ndNew(t, "basic", config.Features{})
	gone := ndSession(t, c.db, "cc/nc-gone", "example-ops", false)
	expired := time.Now().UTC().Add(-30 * time.Minute)
	var tasks []string
	for i := range 5 {
		tasks = append(tasks, ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Lapsed " + strconv.Itoa(i),
			Status: core.TaskInProgress, ClaimedBy: gone, LeaseExpiresAt: &expired,
			CreatedAt: time.Now().UTC().Add(-time.Duration(i+1) * time.Hour)}))
	}
	claimless := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Started by hand", Status: core.TaskInProgress})

	d := ndRead(t, c.mux)
	require.Equal(t, 6, d.Count)
	var ids []string
	for _, row := range ndOf(d, needLapsed) {
		ids = append(ids, row.ID)
	}
	var want []string
	for _, id := range tasks {
		want = append(want, needs.ItemID(needs.Lapsed, id))
	}
	require.ElementsMatch(t, want, ids)
	for _, id := range append(tasks, claimless) {
		kind := needs.Lapsed
		if id == claimless {
			kind = needs.Unclaimed
		}
		page := sbPage(t, c.mux, homeItemHref(needs.ItemID(kind, id)))
		require.NotEmpty(t, hmFormTo(t, page, "/console/tasks/"+id+"/release").Body)
		require.NotContains(t, ndMain(t, page), `href="/console/now"`, "Basic's sidebar has no Now")
	}
}

// The answer to a gate posts to the task's own gate route as its note, as
// one line, reads back from the task, and lets the step behind it go ahead;
// a gate that asks nothing is handled with none.
func TestNcGate_AnswerReachesTheTask(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	now := time.Now().UTC()
	asked := hmGate(t, c, "Owner approves the maintenance window", "approve the storage maintenance window",
		"Saturday night or Sunday morning?", now.Add(-9*time.Hour))
	plain := hmGate(t, c, "Sign off the vendor renewal", "sign the vendor renewal", "", now.Add(-8*time.Hour))
	behind := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Run the migration", DependsOn: []string{asked}})

	gates := ndOf(ndRead(t, c.mux), needGates)
	require.Len(t, gates, 2)
	page := sbPage(t, c.mux, gates[0].Href)
	require.Contains(t, page, "Saturday night or Sunday morning?", "in the agent's words")
	require.Contains(t, page, `maxlength="2000"`)
	path, _, errMsg := hmLanded(t, ndAct(t, c.mux, gates[0], "/console/tasks/"+asked+"/gate/clear",
		url.Values{"note": {"  Sunday morning,\n after the backup  "}}))
	require.Empty(t, errMsg)
	require.Equal(t, gates[1].Href, path, "the other gate opens next")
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
	require.Equal(t, 1, ndRead(t, c.mux).Count)

	path, _, errMsg = hmLanded(t, ndAct(t, c.mux, gates[1], "/console/tasks/"+plain+"/gate/clear", nil))
	require.Empty(t, errMsg)
	require.Equal(t, homePath, path, "the last one lands on Home")
	got, err = store.TaskByID(context.Background(), c.db, plain)
	require.NoError(t, err)
	require.Equal(t, core.TaskDone, got.Status)
	require.Empty(t, got.Gate.Note)
	require.Zero(t, ncHead(t, getHTMLBody(t, c.mux, homePath)))
}

// The answer is the owner's hand, like every gate clear: an agent's process
// and a paired device are refused, and the gate stays open.
func TestNcGate_AnswerIsTheOwnersHands(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	gate := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Pick the window", Kind: core.TaskKindGate,
		Gate: core.TaskGate{Who: "owner", What: "pick", Decision: "Which night?"}})
	for _, caller := range uohCallers(t) {
		if caller.owner {
			continue
		}
		rr := uohPost(t, c.mux, caller, "/console/tasks/"+gate+"/gate/clear", "note=Tuesday")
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
// badge, on Home as its question with the answer field, and in the Tasks
// list's Needs you with its holder. It counts once whatever became of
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

	// Home and its head.
	d := ndRead(t, c.mux)
	require.Equal(t, 3, d.Count, "the held step, the one whose claim lapsed and the claimless one, each once")
	require.Equal(t, []string{needGates}, ndKinds(ndRows(d)), "no lapsed claim, no claimless start, and dana's is held under a claim")
	gates := ndOf(d, needGates)
	var ids []string
	for _, row := range gates {
		ids = append(ids, row.ID)
	}
	require.Equal(t, []string{needs.ItemID(needs.Gates, held), needs.ItemID(needs.Gates, lapsed), needs.ItemID(needs.Gates, claimless)}, ids,
		"the one that has waited longest first")
	pane := ndPane(t, c.mux, gates[0])
	require.Contains(t, pane.Asked, "cc/nc-live", "it says who holds it")
	require.Equal(t, "Tuesday or Thursday night?", pane.Question.Text)
	body := getHTMLBody(t, c.mux, gates[0].Href)
	require.Equal(t, 3, ncHead(t, body))
	require.Contains(t, body, `id="home-note-`+gmMark(t, c.db, held)+`" name="note"`)
	for _, id := range []string{other, done, dropped} {
		require.NotContains(t, body, id)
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

	// Answered on Home while the agent still holds the step: the gate clears
	// with the note, and the claim stays the agent's.
	rr := ndAct(t, c.mux, gates[0], "/console/tasks/"+held+"/gate/clear", url.Values{"note": {"Thursday night"}})
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	got, err := store.TaskByID(ctx, c.db, held)
	require.NoError(t, err)
	require.Equal(t, core.TaskInProgress, got.Status)
	require.Equal(t, live, got.ClaimedBy, "the holder keeps its claim")
	require.False(t, got.Gate.Open())
	require.Equal(t, "Thursday night", got.Gate.Note)
	require.Equal(t, 2, ndRead(t, c.mux).Count)

	// Once its gate is cleared, the step whose claim lapsed is a lapsed
	// claim: the next thing to settle, still counted once.
	rr = ndAct(t, c.mux, gates[1], "/console/tasks/"+lapsed+"/gate/clear", nil)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	d = ndRead(t, c.mux)
	require.Equal(t, 2, d.Count)
	require.Equal(t, needs.ItemID(needs.Lapsed, lapsed), ndLine(t, d, needLapsed).ID)
	require.Equal(t, needs.ItemID(needs.Gates, claimless), ndLine(t, d, needGates).ID)
	require.Equal(t, 2, sbBadges(t, sbPage(t, c.mux, homePath))["/console/tasks"].Count)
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

	d := ndRead(t, c.mux)
	line := ndLine(t, d, needGatesOthers)
	require.Equal(t, "2 gates wait on reviewer:dana and hardware", line.Title, "it says who they wait on")
	require.Equal(t, []homeRow{line}, ndLane(t, d, homeLaneOthers))
	require.Empty(t, ndLane(t, d, homeLaneTend), "and they are not filed under upkeep")
	require.Zero(t, d.Count, "they do not wait on the owner")
	require.Zero(t, ncHead(t, getHTMLBody(t, c.mux, homePath)))
	require.Equal(t, "/console/tasks?steps=1#"+taskGroupID(taskGroupWaiting), ndPane(t, c.mux, line).Screen)
	require.Contains(t, sbPage(t, c.mux, line.Href), `href="/console/tasks?steps=1#tl-g-waiting"`)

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
	stale := func() homeRow {
		d := ndRead(t, mux)
		require.Zero(t, d.Count, "neither line is in the head")
		return ndLine(t, d, needStale)
	}
	require.Equal(t, "3 memories going stale", stale().Title)
	require.Equal(t, "not updated, not read and reached no agent in 90d · consider retiring", stale().Sub)

	ctx := context.Background()
	_, err := store.CreateProposal(ctx, db, store.ProposalArchive, map[string]any{"key": "nc-a", "id": a.ID})
	require.NoError(t, err)
	card := stale()
	require.Equal(t, "3 memories going stale", card.Title, "the count stays Retrieval's rows")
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

// Each access request is a row of its own that opens its own page (the
// approval is a passkey ceremony there), named by its project only.
func TestNcAccess_EachRequestIsItsOwnRow(t *testing.T) {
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
	req := httptest.NewRequest(http.MethodGet, homeItemHref(needs.ItemID(needs.Access, ids[0]))+"?format=json", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	rr := lc.do(req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var d homeData
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &d))
	rows := ndOf(d, needAccess)
	require.Len(t, rows, 2)
	for i, row := range rows {
		require.Equal(t, needs.ItemID(needs.Access, ids[i]), row.ID, "the one that has waited longest first")
		require.Equal(t, "Access to "+lockedSlug, row.Title)
		require.True(t, row.Blocking)
	}
	require.Equal(t, 2, d.Count)
	require.NotNil(t, d.Selected)
	require.Equal(t, "/console/access/"+ids[0], d.Selected.Screen)
	for _, dec := range d.Selected.Decisions {
		if dec.Name == needs.Approve {
			require.Empty(t, dec.Post, "an approval is a passkey ceremony on its own page")
			require.Equal(t, "/console/access/"+ids[0], dec.Href)
		}
	}
}
