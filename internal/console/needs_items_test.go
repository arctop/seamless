package console

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// niList is the list route's answer, as a client reads it.
type niList struct {
	Count int      `json:"count"`
	Items []niItem `json:"items"`
}

type niItem struct {
	needs.Item
	Screen string            `json:"screen"`
	Posts  map[string]string `json:"posts"`
}

func niRead(t *testing.T, mux *http.ServeMux) niList {
	t.Helper()
	var l niList
	getJSON(t, mux, needsPath+"?format=json", &l)
	return l
}

func niKinds(items []niItem) map[string]int {
	out := map[string]int{}
	for _, it := range items {
		out[it.Kind]++
	}
	return out
}

// The list route answers the model: every kind the fixture seeds is an item
// with its screen, its count is the Overview's head, and one item on a GET of
// its own is the item the list holds.
func TestNiList_IsTheModelTheStripDraws(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)

	l := niRead(t, c.mux)
	require.Equal(t, map[string]int{needs.Held: 1, needs.Locks: 1, needs.Gates: 1, needs.Plans: 1, needs.Lapsed: 1,
		needs.Unclaimed: 1, needs.Mishaps: 1, needs.Proposals: 1}, niKinds(l.Items))
	ov := ncRead(t, c.mux)
	require.Equal(t, 6, l.Count)
	require.Equal(t, ov.NeedsTotal, l.Count, "the list's count is the head")

	blocking := 0
	for _, it := range l.Items {
		require.Equal(t, it.Kind+":"+it.Thing, it.ID)
		require.NotEmpty(t, it.Screen, it.ID)
		require.True(t, strings.HasPrefix(it.Screen, "/console/"), it.ID)
		require.Regexp(t, `^sha256:[0-9a-f]{64}$`, it.Hash, it.ID)
		_, counted := needBadges[it.Kind]
		require.Equal(t, counted, it.Blocks, "%s: blocking is the badge table's word", it.ID)
		if it.Blocks {
			blocking++
		}
		var one niItem
		getJSON(t, c.mux, needsPath+"/"+url.PathEscape(it.ID)+"?format=json", &one)
		one.Detail = nil // what the one-item read adds; the hash is the list's
		require.Equal(t, it, one, "one item is the list's item")
	}
	require.Equal(t, l.Count, blocking)

	gate := niItemOf(t, l, needs.ItemID(needs.Gates, s.gateID))
	require.Equal(t, "/console/tasks/"+s.gateID, gate.Screen)
	require.Equal(t, map[string]string{needs.Clear: "/console/tasks/" + s.gateID + "/gate/clear"}, gate.Posts)
	require.Equal(t, "Sign the vendor renewal", gate.Title)
	require.Equal(t, "sign the renewal", gate.Value("what"))
	require.NotEmpty(t, gate.Mark)
	require.Equal(t, []needs.Decision{{Name: needs.Clear, Proof: needs.ProofHands, Over: "the gate's mark", Takes: []string{"note"}}}, gate.Decisions)

	lapsed := niItemOf(t, l, needs.ItemID(needs.Lapsed, s.lapsedID))
	require.Equal(t, "cc/nd-gone", lapsed.Asker.Name)
	require.Equal(t, map[string]string{needs.Release: "/console/tasks/" + s.lapsedID + "/release"}, lapsed.Posts)

	lock := niItemOf(t, l, needs.ItemID(needs.Locks, s.lock.ID))
	require.Equal(t, map[string]string{needs.Approve: "/console/locks/" + s.lock.ID + "/approve",
		needs.Discard: "/console/locks/" + s.lock.ID + "/discard"}, lock.Posts)

	// An id that names nothing waiting is a 404; a gate that is cleared
	// stops being an item.
	require.Equal(t, http.StatusNotFound, getPeek(t, c.mux, needsPath+"/gates:no-such-task?format=json").Code)
	rr := ndPost(c.mux, gate.Posts[needs.Clear], url.Values{"mark": {gate.Mark}}, true)
	require.Less(t, rr.Code, 400, rr.Body.String())
	require.Equal(t, http.StatusNotFound, getPeek(t, c.mux, needsPath+"/"+gate.ID+"?format=json").Code)
	require.Equal(t, 5, niRead(t, c.mux).Count)
}

func niItemOf(t *testing.T, l niList, id string) niItem {
	t.Helper()
	for _, it := range l.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("no item %s", id)
	return niItem{}
}

// The routes are JSON's: a browser that asks for a page is sent to the
// strip, or to the item's own screen. Signed out, they are the console's
// sign-in like every page.
func TestNiRoutes_ABrowserIsSentToTheScreen(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	s := ndFixture(t, c)
	rr := getPeek(t, c.mux, needsPath)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/#needs", rr.Header().Get("Location"))
	rr = getPeek(t, c.mux, needsPath+"/"+needs.ItemID(needs.Gates, s.gateID))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/tasks/"+s.gateID, rr.Header().Get("Location"))

	for _, path := range []string{needsPath + "?format=json", needsPath + "/" + needs.ItemID(needs.Gates, s.gateID) + "?format=json"} {
		rr := do(c.mux, httptest.NewRequest(http.MethodGet, path, nil))
		require.NotEqual(t, http.StatusOK, rr.Code, "%s without a credential", path)
		require.NotContains(t, rr.Body.String(), "Sign the vendor renewal")
	}
}

// The list as the console answers it, with fixed ids and times: the items,
// the screen of each and the route of each decision one POST settles.
// NEEDS_GOLDEN=write rewrites the file.
func TestNiList_GoldenJSON(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	ctx := context.Background()
	at := func(h int) time.Time { return time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC) }
	require.NoError(t, store.CreateSession(ctx, c.db, core.Session{ID: "01NISESSION0000000000000AA", Name: "cc/ni-holder",
		ProjectSlug: "example-ops", Status: core.SessionCompleted, CreatedAt: at(1), UpdatedAt: at(2)}))
	lapsed := at(5)
	for _, task := range []core.Task{
		{ID: "01NIGATE00000000000000000A", ProjectSlug: "example-ops", Title: "Storage maintenance window", Kind: core.TaskKindGate,
			PlanSlug: "storage", Gate: core.TaskGate{Who: "owner", What: "approve the window", Decision: "Saturday night or Sunday morning?"},
			CreatedAt: at(3), UpdatedAt: at(3)},
		{ID: "01NIHELD00000000000000000B", ProjectSlug: "example-ops", Title: "Resize the volume", PlanSlug: "storage",
			DependsOn: []string{"01NIGATE00000000000000000A"}, CreatedAt: at(3), UpdatedAt: at(3)},
		{ID: "01NILAPSED000000000000000C", ProjectSlug: "example-ops", Title: "Tune the index", Status: core.TaskInProgress,
			ClaimedBy: "01NISESSION0000000000000AA", LeaseExpiresAt: &lapsed, CreatedAt: at(4), UpdatedAt: at(4)},
		{ID: "01NICLAIMLESS000000000000D", ProjectSlug: "example-ops", Title: "Write the runbook", Status: core.TaskInProgress,
			CreatedAt: at(6), UpdatedAt: at(7)},
	} {
		ndTask(t, c.db, task)
	}
	_, err := c.db.ExecContext(ctx, `INSERT INTO notes_index (id, title, slug, description, project, file_path, tags, content_hash, created_at, updated_at)
		VALUES ('01NIPLAN00000000000000000E', 'Plan rate-limits', 'cc-plan-rate-limits', 'Limit each key to 60 requests a minute.',
		'example-ops', 'notes/example-ops/cc-plan-rate-limits.md', ?, 'h', ?, ?)`,
		`["`+plans.TagPlan+`","plan:rate-limits","plan-status:`+plans.StatusPresented+`"]`, core.FormatTime(at(8)), core.FormatTime(at(9)))
	require.NoError(t, err)

	rr := getPeek(t, c.mux, needsPath+"?format=json")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var buf bytes.Buffer
	require.NoError(t, json.Indent(&buf, rr.Body.Bytes(), "", "  "))
	buf.WriteByte('\n')
	golden := filepath.Join("testdata", "needs_list.golden.json")
	if os.Getenv("NEEDS_GOLDEN") == "write" {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(golden, buf.Bytes(), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.Equal(t, string(want), buf.String(), "the list's JSON moved: NEEDS_GOLDEN=write rewrites %s once the change is meant", golden)

	var one bytes.Buffer
	rr = getPeek(t, c.mux, needsPath+"/gates:01NIGATE00000000000000000A?format=json")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, json.Indent(&one, rr.Body.Bytes(), "", "  "))
	one.WriteByte('\n')
	golden = filepath.Join("testdata", "needs_item.golden.json")
	if os.Getenv("NEEDS_GOLDEN") == "write" {
		require.NoError(t, os.WriteFile(golden, one.Bytes(), 0o644))
	}
	want, err = os.ReadFile(golden)
	require.NoError(t, err)
	require.Equal(t, string(want), one.String(), "one item's JSON moved: NEEDS_GOLDEN=write rewrites %s once the change is meant", golden)
}

// One model, three surfaces: what the strip draws under Waiting on you, what
// the sidebar's queues count and what the list's blocking items are agree,
// kind by kind; the claims the strip draws from Now's loose ends are the
// model's claim items.
func TestNiStrip_IsAViewOfTheModel(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	lease := time.Now().UTC().Add(time.Hour)
	holder := ndSession(t, c.db, "cc/ni-waits", "example-ops", true)
	held := ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Rotate the key", Status: core.TaskInProgress,
		ClaimedBy: holder, LeaseExpiresAt: &lease, Gate: core.TaskGate{Who: "owner", What: "say which key", Decision: "Old or new?"}})

	l := niRead(t, c.mux)
	ov := ncRead(t, c.mux)
	fromItems := map[string]int{}
	things := map[string][]string{}
	for _, it := range l.Items {
		if it.Blocks {
			fromItems[it.Kind]++
			things[it.Kind] = append(things[it.Kind], it.Thing)
		}
	}
	fromCards := map[string]int{}
	for _, card := range ov.Attention {
		if !card.Blocking {
			continue
		}
		fromCards[card.Kind] += card.Count
		var ids []string
		for _, item := range card.Items {
			ids = append(ids, item.ID)
		}
		if len(card.Items) == card.Count {
			require.ElementsMatch(t, things[card.Kind], ids, "%s: the cards are the items", card.Kind)
		}
	}
	require.Equal(t, fromItems, fromCards)
	require.Equal(t, l.Count, ov.NeedsTotal)

	svc := needsCounts(t, c)
	require.Equal(t, ownerneeds.Counts(fromItems), svc, "and the count every page reads")

	// The held step is a gate item, once: its card carries the question, the
	// mark and who waits, as the item says them.
	it := niItemOf(t, l, needs.ItemID(needs.Gates, held))
	require.Equal(t, "live", it.Value("claim"))
	require.Equal(t, "cc/ni-waits", it.Asker.Name)
	var card attnCard
	for _, item := range ndCard(t, ov.Attention, needGates).Items {
		if item.ID == held {
			card = item
		}
	}
	require.Equal(t, "waits on you: say which key · claimed by cc/ni-waits", card.Sub)
	require.Equal(t, "Old or new?", card.Question)
	require.Equal(t, it.Mark, card.Action.Answer.Mark)
	require.Equal(t, it.Posts[needs.Clear], card.Action.Post)
	require.Equal(t, it.Screen, card.Href)
	for _, kind := range []string{needs.Lapsed, needs.Unclaimed} {
		require.NotContains(t, things[kind], held, "a gate, and never also a claim")
	}
}

// needsCounts is the count every page reads, for the owner's own request.
func needsCounts(t *testing.T, c *ndConsole) ownerneeds.Counts {
	t.Helper()
	got, _ := ownerneeds.Reader{DB: c.db, Now: time.Now().UTC()}.Count(context.Background(),
		ownerneeds.SourcesFor(ndAllOn, ownerneeds.Daemon{}))
	return got
}

// The two kinds that had no card are drawn: a requested board conversation
// and a device pairing, each one line under To tend. They are requests with
// a decision and no count: the head does not count them, and the Board keeps
// no badge.
func TestNiCards_TheTwoKindsThatHadNone(t *testing.T) {
	since := time.Now().Add(-3 * time.Minute)
	conv := needs.Item{ID: "board-conversation:01C", Kind: needs.Conversation, Thing: "01C", Project: "example-finance", Since: since}
	one := needConversationCards([]needs.Item{conv})
	require.Len(t, one, 1)
	require.Equal(t, attnCard{Kind: needConversations, Sev: "warn", Icon: "message-square", Count: 1, ID: "01C",
		Title: "1 board conversation requested",
		Sub:   "into example-finance · asked 3m ago · open or deny it on its page",
		Href:  "/console/board/conversations/01C"}, one[0])
	two := needConversationCards([]needs.Item{conv, conv})
	require.Equal(t, 2, two[0].Count)
	require.Equal(t, "/console/board", two[0].Href)
	require.Empty(t, needConversationCards(nil))

	dev := needDeviceCards([]needs.Item{{Kind: needs.Device, Thing: "01D", Title: "example-laptop"}, {Kind: needs.Device, Thing: "01E", Title: "example-desk"}})
	require.Equal(t, []attnCard{{Kind: needDevices, Sev: "warn", Icon: "link", Count: 2,
		Title: "2 devices wait for your approval",
		Sub:   "example-laptop and example-desk · approve with your passkey, or deny, on Devices",
		Href:  "/console/devices"}}, dev)
	require.Empty(t, needDeviceCards(nil))

	for _, kind := range []string{needConversations, needDevices} {
		require.Equal(t, laneTend, needLane(kind), "%s is a line, not a counted card", kind)
		_, counted := needBadges[kind]
		require.False(t, counted, "%s has no badge", kind)
		_, tended := needTendBadges[kind]
		require.False(t, tended, kind)
	}
	n, _ := needsTotal([]attnCard{one[0], dev[0]})
	require.Zero(t, n, "neither is in the head")
	for _, sc := range screens {
		if sc.ID == "board" {
			require.Empty(t, sc.Badge, "the Board keeps no badge")
		}
	}
}

// Every item maps to a screen, and a decision to a route only where one POST
// settles it: a passkey decision is a ceremony on the screen and has none.
func TestNiMap_EveryKindHasAScreen(t *testing.T) {
	for _, tier := range []needs.Tier{{}, {PeerAuth: true, AgentsBarred: true}} {
		for _, kind := range needs.Kinds {
			it := needs.Item{Kind: kind, Thing: "01THING", Project: "example-ops", Decisions: needs.DecisionsFor(kind, "", tier),
				Evidence: []needs.Fact{{Name: "plan", Value: "storage"}}}
			require.NotEqual(t, "/console/", needScreen(it), "%s has a screen of its own", kind)
			for _, d := range it.Decisions {
				post := needPost(it, d.Name)
				if d.Proof == needs.ProofPasskey {
					require.Empty(t, post, "%s %s is a ceremony on its screen", kind, d.Name)
				}
				if post != "" {
					require.True(t, strings.HasPrefix(post, "/console/"), "%s %s", kind, d.Name)
				}
			}
		}
	}
	require.Equal(t, "/console/", needScreen(needs.Item{Kind: "no-such-kind"}))
}

// No query per item: the list takes the same statements for three gates,
// three claims and three plans as for thirty of each.
func TestNiList_NoQueryPerItem(t *testing.T) {
	seed, mux, log := pgCountedConsole(t)
	ctx := context.Background()
	add := func(n int) {
		for i := range n {
			lapsed := time.Now().UTC().Add(-time.Minute)
			sess := ndSession(t, seed, fmt.Sprintf("cc/ni-%s", mustID(t)[20:]), "example-ops", false)
			gate := ndTask(t, seed, core.Task{ProjectSlug: "example-ops", Title: "gate", Kind: core.TaskKindGate,
				Gate: core.TaskGate{Who: "owner", What: "decide", Decision: "yes or no?"}})
			ndTask(t, seed, core.Task{ProjectSlug: "example-ops", Title: "behind it", DependsOn: []string{gate}})
			ndTask(t, seed, core.Task{ProjectSlug: "example-ops", Title: "lapsed", Status: core.TaskInProgress, ClaimedBy: sess, LeaseExpiresAt: &lapsed})
			ndTask(t, seed, core.Task{ProjectSlug: "example-ops", Title: "claimless", Status: core.TaskInProgress})
			stamp := core.FormatTime(time.Now().UTC())
			slug := fmt.Sprintf("ni-%d-%s", i, mustID(t)[20:])
			_, err := seed.ExecContext(ctx, `INSERT INTO notes_index (id, title, slug, project, file_path, tags, content_hash, created_at, updated_at)
				VALUES (?, 'a plan', ?, 'example-ops', ?, ?, 'h', ?, ?)`, mustID(t), "cc-plan-"+slug, "notes/example-ops/"+slug+".md",
				`["`+plans.TagPlan+`","plan:`+slug+`","plan-status:`+plans.StatusPresented+`"]`, stamp, stamp)
			require.NoError(t, err)
		}
	}
	read := func() (int, int) {
		path := needsPath + "?format=json"
		require.Equal(t, http.StatusOK, getPeek(t, mux, path).Code)
		log.take()
		rr := getPeek(t, mux, path)
		require.Equal(t, http.StatusOK, rr.Code)
		var l niList
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &l))
		return len(log.take()), len(l.Items)
	}
	// One item of each kind that waits here, read alone: the list's item
	// and hash, its detail, and a fixed number of statements too.
	one := func() map[string]int {
		var l niList
		getJSON(t, mux, needsPath+"?format=json", &l)
		out := map[string]int{}
		for _, it := range l.Items {
			if _, done := out[it.Kind]; done {
				continue
			}
			path := needsPath + "/" + it.ID + "?format=json"
			log.take()
			rr := getPeek(t, mux, path)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			out[it.Kind] = len(log.take())
			var got niItem
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
			require.Equal(t, it.Hash, got.Hash, "%s: the list's hash", it.ID)
			if it.Kind == needs.Gates || it.Kind == needs.Lapsed { // the others have nothing to read here
				require.NotEmpty(t, got.Detail, "%s: its detail", it.ID)
			}
			require.Empty(t, it.Detail, "%s: a list carries none", it.ID)
			got.Detail = nil
			require.Equal(t, it, got, it.ID)
		}
		return out
	}
	add(3)
	few, items := read()
	require.Equal(t, 12, items)
	fewOne := one()
	require.Len(t, fewOne, 4)
	add(27)
	many, items := read()
	require.Equal(t, 120, items)
	require.Equal(t, few, many, "ten times the items, the same statements")
	require.Equal(t, fewOne, one(), "and the same for one item")
	for kind, n := range fewOne {
		require.LessOrEqual(t, n, few+3, "%s: the list's reads and at most three", kind)
	}
}

// What the reader may not see stays unseen: a locked project's gate, claim
// and plan are absent from the list, not blanked, and no id of theirs
// answers; the open project's are there.
func TestNiList_ALockedProjectIsAbsent(t *testing.T) {
	lc := newLockedConsole(t)
	lockedGate := opTask(t, lc.db, lockedSlug, "sign "+lockedSecret, func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign " + lockedSecret, Decision: lockedSecret + "?"}
	})
	lockedClaimless := opTask(t, lc.db, lockedSlug, "move "+lockedSecret, func(k *core.Task) { k.Status = core.TaskInProgress })
	openGate := opTask(t, lc.db, openSlug, "sign the open one", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign"}
	})
	ndCapture(t, lc.mgr, lockedSlug, "ledger-"+strings.ToLower(lockedSecret), plans.StatusPresented)

	rr := lc.do(lc.browser(http.MethodGet, needsPath+"?format=json", "", nil))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	raw := rr.Body.String()
	require.NotContains(t, raw, lockedSecret)
	require.NotContains(t, strings.ToLower(raw), strings.ToLower(lockedSecret))
	require.NotContains(t, raw, lockedGate)
	require.NotContains(t, raw, lockedClaimless)
	require.NotContains(t, raw, lockedSlug)
	var l niList
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &l))
	require.Equal(t, 1, l.Count)
	require.Equal(t, needs.ItemID(needs.Gates, openGate), l.Items[0].ID)

	for _, id := range []string{needs.ItemID(needs.Gates, lockedGate), needs.ItemID(needs.Unclaimed, lockedClaimless)} {
		rr := lc.do(lc.browser(http.MethodGet, needsPath+"/"+id+"?format=json", "", nil))
		require.Equal(t, http.StatusNotFound, rr.Code, id)
		require.NotContains(t, rr.Body.String(), lockedSecret)
	}

	// The count the sidebar draws for the same request agrees.
	_, body := lc.get(t, "/console/", "")
	number, _, _ := ncHead(t, body)
	require.Equal(t, "1", number)
}

// niAgent dresses a request as a process an agent started, on the peer_auth
// socket, with the owner's uid.
func niAgent(t *testing.T, req *http.Request) *http.Request {
	t.Helper()
	policy, err := access.New(config.PeerAuth{Owner: "owner"}, func(n string) (access.Account, error) {
		return access.Account{UID: 501, Name: "owner"}, nil
	})
	require.NoError(t, err)
	view, ok := policy.PeerView(501)
	require.True(t, ok)
	return req.WithContext(access.WithAgentChain(access.WithView(req.Context(), view), func() bool { return true }))
}

// A warrant is read by the owner's hands alone, on every Warrants route:
// the list leaves the warrants out for a process an agent started, and keeps
// them for the owner.
func TestNiList_WarrantsAreTheOwnersHandsOnly(t *testing.T) {
	owner := httptest.NewRequest(http.MethodGet, needsPath, nil)
	require.True(t, needsFromOwner(owner))
	require.False(t, needsFromOwner(niAgent(t, httptest.NewRequest(http.MethodGet, needsPath, nil))))
}

// A held write read alone carries the whole write and what releasing it
// would change, as the held page shows them: a secret blanked in the list,
// in the text and in the diff, the text bound and the diff live.
func TestNiOne_AHeldWriteWithItsTextAndDiff(t *testing.T) {
	f := newHeldConsole(t, config.Features{Screening: true}, "basic")
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, "step "+strconv.Itoa(i))
	}
	old := strings.Join(lines, "\n") + "\n"
	key := "ghp_" + strings.Repeat("Q1w2", 9)
	lines[5] = "step six, reworded"
	_, h := stHoldUpdate(t, f, stRule(t, "app", "deploy-rule", old), strings.Join(lines, "\n")+"\ntoken "+key+"\n", "", "secret.github_token")

	list := getPeek(t, f.mux, needsPath+"?format=json").Body.String()
	require.NotContains(t, list, key, "the list blanks what looks like a secret")
	require.Contains(t, list, "[redacted secret]")

	rr := getPeek(t, f.mux, needsPath+"/"+needs.ItemID(needs.Held, h.ID)+"?format=json")
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NotContains(t, rr.Body.String(), key)
	var one niItem
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &one))
	detail := map[string]needs.Fact{}
	for _, d := range one.Detail {
		detail[d.Name] = d
	}
	require.False(t, detail["text"].Live)
	require.Contains(t, detail["text"].Value, "step six, reworded\n")
	diff := detail["diff"]
	require.True(t, diff.Live, "the file it is set against is read now")
	require.Contains(t, diff.Values, "-step 6")
	require.Contains(t, diff.Values, "+step six, reworded")
	require.Contains(t, diff.Values, "+token [redacted secret]")
	require.Contains(t, diff.Values, " step 5", "context beside a change")
	require.NotContains(t, diff.Values, " step 1", "a long unchanged run is folded")
}

// The daemon's account of an access request, as detail: its digest, what it
// read of the process and every warning.
func TestNiOne_AccessFacts(t *testing.T) {
	got := map[string]needs.Fact{}
	for _, f := range needAccessFacts(approval.Facts{ID: "01A", Short: "A-1B2C", Isolation: "locked", Program: "claude", PID: 41, UID: 501,
		CWD: "/work/app", Digest: "d1", Locked: true, AccessChoices: []string{"read", "write"},
		Warnings: []approval.Warning{{Code: "example-code", Text: "weigh this"}},
		Carry:    &approval.CarryFacts{Home: "example-ops", Holds: []string{"example-finance"}}}) {
		got[f.Name] = f
	}
	require.Equal(t, "d1", got["digest"].Value)
	require.Equal(t, "41", got["pid"].Value)
	require.Equal(t, "yes", got["locked"].Value)
	require.Equal(t, []string{"example-code: weigh this"}, got["warnings"].Values)
	require.Equal(t, []string{"example-finance"}, got["carry_holds"].Values)
}
