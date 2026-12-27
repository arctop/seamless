package needs

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// nmNow is the clock of the fixed rows.
var nmNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

func nmAt(minutes int) time.Time { return nmNow.Add(-time.Duration(minutes) * time.Minute) }

// nmRows is one thing of every kind, with fixed ids and times, and beside
// the gate a step an agent holds while its own gate waits on the owner.
func nmRows() rows {
	lapsed, live := nmAt(5), nmNow.Add(10*time.Minute)
	owner := core.TaskGate{Who: ownerneeds.Owner, What: "approve the storage maintenance window",
		Decision: "Saturday night\nor  Sunday morning?"}
	return rows{
		access: []store.AccessApproval{{
			ID: "01ACCESS", Project: "example-finance", Kind: store.AccessKindRequest, RequestedAt: nmAt(3), ExpiresAt: nmNow.Add(7 * time.Minute),
			Lease: time.Hour, Program: "claude", SessionID: "01SESSA", Repo: "example/app", Model: "example-model",
			Reason: "I need the invoices to reconcile the March ledger.",
		}, {
			ID: "01GRANT", Project: "example-finance", Kind: store.AccessKindGrant, RequestedAt: nmAt(2), ExpiresAt: nmNow.Add(8 * time.Minute),
			Lease: 4 * time.Hour, SessionID: "01SESSB", FromProject: "example-ops", RequestedAccess: store.GrantAccessRead,
			Account: "_example_agent",
		}},
		held: []store.HeldWrite{{
			ID: "01HELD", CreatedAt: nmAt(30), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory,
			ItemID: "01MEM", Project: "example-ops", Name: "deploy-freeze", MemoryKind: core.KindConstraint, SessionID: "01SESSA",
			Reasons: []string{string(screening.ReasonRestrictedAccount)}, BaseHash: "b0", Content: "Never deploy on a Friday.",
			Detail: map[string]string{screening.DetailAccount: "_example_agent"},
		}},
		locks: []core.RepoLock{{
			ID: "01LOCK", Name: "main", Kind: core.RepoLockKindRepo, Slots: 1, Refs: []string{"refs/heads/main"},
			State: core.RepoLockRequested, CreatedBy: "01SESSB", Account: "_example_agent", CreatedAt: nmAt(45),
		}},
		gates: []core.Task{{
			ID: "01GATE", ProjectSlug: "example-ops", Title: "Storage maintenance window", Status: core.TaskOpen, CreatedBy: "cc/1a2b",
			PlanSlug: "storage", Kind: core.TaskKindGate, Gate: owner, CreatedAt: nmAt(120), UpdatedAt: nmAt(120),
		}, {
			ID: "01STEP", ProjectSlug: "example-ops", Title: "Rotate the backup key", Status: core.TaskInProgress, CreatedBy: "cc/1a2b",
			ClaimedBy: "01SESSA", LeaseExpiresAt: &live, Gate: core.TaskGate{Who: ownerneeds.Owner, What: "say which key"},
			CreatedAt: nmAt(60), UpdatedAt: nmAt(4),
		}},
		holds: map[string][]string{"01GATE": {"Resize the volume", "Move the archive"}},
		proposed: []core.Task{{
			ID: "01PROP", ProjectSlug: "example-ops", Title: "Add a retention policy", Body: "Keep 30 days.\nDrop the rest.",
			Status: core.TaskOpen, CreatedBy: "cx/9f", PlanSlug: "storage", DependsOn: []string{"01GATE"}, Account: "_example_dispatch",
			Approval: core.TaskApproval{State: core.TaskApprovalProposed}, CreatedAt: nmAt(15), UpdatedAt: nmAt(15),
		}},
		warrants: []store.Warrant{{
			ID: "01WARRANT", Hash: strings.Repeat("ab", 32), Kind: "action", Catalog: "example-deploy", Action: "deploy",
			Executor: "example-deploy", Tier: store.WarrantTierSigned, State: store.WarrantRequested, Project: "example-ops",
			RequesterAccount: "_example_agent", RequesterSession: "01SESSB", Mission: "ship the fix", CreatedAt: nmAt(9),
			ExpiresAt: nmNow.Add(51 * time.Minute), Held: []string{"example-finance"}, HeldRecorded: true,
		}},
		plans: []core.Note{{
			ID: "01PLAN", Title: "Plan rate-limits", Slug: "cc-plan-rate-limits", Description: "Limit each key to 60 requests a minute.",
			Project: "example-ops", Tags: plans.SetStatusTag([]string{plans.TagPlan, plans.SlugTag("rate-limits")}, plans.StatusPresented),
			Created: nmAt(200), Updated: nmAt(50), ContentHash: "c0ffee",
		}},
		lapsed: []core.Task{{
			ID: "01LAPSED", ProjectSlug: "example-ops", Title: "Tune the index", Status: core.TaskInProgress, ClaimedBy: "01SESSA",
			LeaseExpiresAt: &lapsed, PlanSlug: "storage", CreatedAt: nmAt(300), UpdatedAt: nmAt(40),
		}},
		unclaimed: []core.Task{{
			ID: "01CLAIMLESS", ProjectSlug: "example-ops", Title: "Write the runbook", Status: core.TaskInProgress,
			CreatedAt: nmAt(400), UpdatedAt: nmAt(70),
		}},
		conversations: []store.BoardConversation{{
			ID: "01CONV", State: store.BoardConversationRequested, Project: "example-finance", Reason: "Ask finance which ledger is final.",
			Duration: "1h", Suggested: "01SESSB", RequestedAt: nmAt(1), RequestExpiresAt: nmNow.Add(9 * time.Minute),
			Requester: store.BoardConversationParty{Session: "01SESSA", Account: "_example_agent", Home: "example-ops"},
		}},
		devices: []store.Device{{
			ID: "01DEVICE", Kind: "relay", Name: "example-laptop", Status: store.DevicePending, Fingerprint: "AAAA-BBBB-CCCC-DDDD",
			CreatedAt: nmAt(2), PendingUntil: nmNow.Add(8 * time.Minute),
		}, {
			ID: "01INPLACE", Kind: "relay", Name: "example-desk", Status: store.DeviceActive, Fingerprint: "EEEE-FFFF-0000-1111",
			CreatedAt: nmAt(900),
		}},
		inPlace:      map[string]bool{"01INPLACE": true},
		mishaps:      31,
		mishapsSince: nmAt(1440),
		proposals:    4,
		names: map[string]store.SessionRef{
			"01SESSA": {Name: "cc/1a2b", Project: "example-ops"},
			// 01SESSB is a session the reader's handle does not show.
		},
	}
}

func nmItems(t *testing.T, rw rows, tier Tier, now time.Time) []Item {
	t.Helper()
	items := Reader{Now: now, Tier: tier, Failed: func(what string, err error) { t.Errorf("%s: %v", what, err) }}.items(rw)
	for i := range items {
		require.NoError(t, items[i].Seal(), items[i].ID)
	}
	return items
}

func nmByID(t *testing.T, items []Item, id string) Item {
	t.Helper()
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("no item %s", id)
	return Item{}
}

// The list as JSON, one thing of every kind under peer_auth: its ids, who
// asks, the evidence, the decisions with the proof each takes, and the
// hashes. NEEDS_GOLDEN=write rewrites the file.
func TestItems_GoldenJSON(t *testing.T) {
	items := nmItems(t, nmRows(), Tier{PeerAuth: true, AgentsBarred: true}, nmNow)
	var kinds []string
	for _, it := range items {
		if !slices.Contains(kinds, it.Kind) {
			kinds = append(kinds, it.Kind)
		}
	}
	require.Equal(t, Kinds, kinds, "one item of every kind, in the order of Kinds")

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(items))
	golden := filepath.Join("testdata", "items.golden.json")
	if os.Getenv("NEEDS_GOLDEN") == "write" {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(golden, buf.Bytes(), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.Equal(t, string(want), buf.String(), "the item JSON moved: NEEDS_GOLDEN=write rewrites %s once the change is meant", golden)
}

// Every item states its parts: a stable id made of its kind and its thing,
// whether it blocks as the count has it, decisions with a proof each, and a
// hash. The requester's own words are marked as theirs.
func TestItems_EveryItemIsWhole(t *testing.T) {
	for _, it := range nmItems(t, nmRows(), Tier{}, nmNow) {
		require.Equal(t, it.Kind+":"+it.Thing, it.ID)
		require.Equal(t, slices.Contains(ownerneeds.Kinds, it.Kind), it.Blocks, it.ID)
		require.NotEmpty(t, it.Evidence, it.ID)
		require.NotEmpty(t, it.Decisions, it.ID)
		for _, d := range it.Decisions {
			require.Contains(t, Proofs, d.Proof, "%s %s", it.ID, d.Name)
		}
		require.Regexp(t, `^sha256:[0-9a-f]{64}$`, it.Hash, it.ID)
		for _, name := range []string{"reason", "content", "body", "mission", "opening"} {
			if f, ok := it.Fact(name); ok {
				require.True(t, f.Words, "%s: %s is the requester's words", it.ID, name)
			}
		}
	}
	gate := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), "gates:01GATE")
	require.NotNil(t, gate.Question)
	require.True(t, gate.Question.Words)
	require.Equal(t, "Saturday night or Sunday morning?", gate.Question.Value, "one line of plain text")
	require.Equal(t, store.GateMark(nmRows().gates[0].Gate), gate.Mark, "the item carries the mark a clearing names")
	require.Equal(t, []string{"Resize the volume", "Move the archive"}, mustFact(t, gate, "holds").Values)
}

func mustFact(t *testing.T, it Item, name string) Fact {
	t.Helper()
	f, ok := it.Fact(name)
	require.True(t, ok, "%s has no %s", it.ID, name)
	return f
}

// What the reader may be told of who asks: a session the reader's handle
// shows is named, one it does not show keeps its id and has no name.
func TestItems_AskerIsNamedOnlyWhereShown(t *testing.T) {
	items := nmItems(t, nmRows(), Tier{}, nmNow)
	shown := nmByID(t, items, ItemID(Access, "01ACCESS")).Asker
	require.Equal(t, Asker{Session: "01SESSA", Name: "cc/1a2b", Program: "claude"}, shown)
	hidden := nmByID(t, items, ItemID(Access, "01GRANT")).Asker
	require.Equal(t, Asker{Session: "01SESSB", Account: "_example_agent"}, hidden)
	held := nmByID(t, items, "gates:01STEP")
	require.Equal(t, "01SESSA", held.Asker.Session, "the agent that holds the step is the one that waits")
	require.Equal(t, "live", held.Value("claim"))
}

// A requester's words are plain text, one line, bounded: control and format
// characters go, white space runs to one space, and a long text is cut and
// says so.
func TestWords_PlainAndBounded(t *testing.T) {
	stored := "  first\tline\r\nsecond\u200b line\x00\x1b[31m red \xff "
	f := Words("reason", stored)
	require.Equal(t, Fact{Name: "reason", Value: "first line second line[31m red", Words: true, Altered: true, Sum: Sum(stored)}, f)

	// Words shown as they are stored carry no digest: the value is the whole.
	require.Equal(t, Fact{Name: "reason", Value: "as stored", Words: true}, Words("reason", "as stored"))
	// White space alone: not altered, and still not the stored bytes.
	spaced := Words("reason", "two\nlines")
	require.False(t, spaced.Altered)
	require.Equal(t, Sum("two\nlines"), spaced.Sum)
	// Nothing but hidden characters is still a fact: it says so.
	require.Len(t, facts(Words("reason", "\u200b\u200b")), 1)

	long := Words("body", strings.Repeat("word ", 400))
	require.True(t, long.Cut)
	require.LessOrEqual(t, len([]rune(long.Value)), WordsMax)
	require.False(t, strings.HasSuffix(long.Value, " "))

	exact := Words("body", strings.Repeat("x", WordsMax))
	require.False(t, exact.Cut)
	require.Len(t, []rune(exact.Value), WordsMax)
	require.True(t, Words("body", strings.Repeat("x", WordsMax+1)).Cut)
}

// The hash moves when any shown fact moves.
func TestHash_MovesWithEveryShownFact(t *testing.T) {
	base := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), "gates:01GATE")
	other := nmNow.Add(time.Hour)
	changes := map[string]func(*Item){
		"id":               func(it *Item) { it.ID += "x" },
		"kind":             func(it *Item) { it.Kind = Held },
		"thing":            func(it *Item) { it.Thing += "x" },
		"project":          func(it *Item) { it.Project = "example-finance" },
		"blocks":           func(it *Item) { it.Blocks = !it.Blocks },
		"since":            func(it *Item) { it.Since = it.Since.Add(time.Second) },
		"asker session":    func(it *Item) { it.Asker.Session = "01OTHER" },
		"asker name":       func(it *Item) { it.Asker.Name = "cc/other" },
		"asker account":    func(it *Item) { it.Asker.Account = "_example_other" },
		"asker program":    func(it *Item) { it.Asker.Program = "codex" },
		"title":            func(it *Item) { it.Title += "!" },
		"question":         func(it *Item) { q := *it.Question; q.Value += "?"; it.Question = &q },
		"question removed": func(it *Item) { it.Question = nil },
		"question cut":     func(it *Item) { q := *it.Question; q.Cut = true; it.Question = &q },
		"fact value":       func(it *Item) { it.Evidence = slices.Clone(it.Evidence); it.Evidence[0].Value += "x" },
		"fact name":        func(it *Item) { it.Evidence = slices.Clone(it.Evidence); it.Evidence[0].Name += "x" },
		"fact words":       func(it *Item) { it.Evidence = slices.Clone(it.Evidence); it.Evidence[0].Words = true },
		"fact time":        func(it *Item) { it.Evidence = slices.Clone(it.Evidence); it.Evidence[0].At = &other },
		"fact list":        func(it *Item) { it.Evidence = slices.Clone(it.Evidence); it.Evidence[0].Values = []string{"x"} },
		"fact removed":     func(it *Item) { it.Evidence = it.Evidence[1:] },
		"fact order": func(it *Item) {
			it.Evidence = slices.Clone(it.Evidence)
			it.Evidence[0], it.Evidence[1] = it.Evidence[1], it.Evidence[0]
		},
		"decision proof":   func(it *Item) { it.Decisions = []Decision{{Name: Clear, Proof: ProofNone}} },
		"decision name":    func(it *Item) { it.Decisions = slices.Clone(it.Decisions); it.Decisions[0].Name = Approve },
		"decision over":    func(it *Item) { it.Decisions = slices.Clone(it.Decisions); it.Decisions[0].Over = "x" },
		"decision also":    func(it *Item) { it.Decisions = slices.Clone(it.Decisions); it.Decisions[0].Also = "x" },
		"decision takes":   func(it *Item) { it.Decisions = slices.Clone(it.Decisions); it.Decisions[0].Takes = nil },
		"decision removed": func(it *Item) { it.Decisions = nil },
		"mark":             func(it *Item) { it.Mark = "000000000000" },
	}
	seen := map[string]string{base.Hash: "the item as it stands"}
	for name, change := range changes {
		it := base
		change(&it)
		require.NoError(t, it.Seal(), name)
		require.NotEqual(t, base.Hash, it.Hash, "%s is shown, and the hash did not move", name)
		if prior, dup := seen[it.Hash]; dup {
			t.Fatalf("%s and %s reach one hash", name, prior)
		}
		seen[it.Hash] = name
	}

	// Through the rows: what a gate asks is the three lines its mark is made
	// of, and each moves the hash and the mark together.
	for name, change := range map[string]func(*core.Task){
		"who (another spelling of the owner)": func(g *core.Task) { g.Gate.Who = "Owner" },
		"what":                                func(g *core.Task) { g.Gate.What = "approve another window" },
		"decision":                            func(g *core.Task) { g.Gate.Decision = "Friday?" },
		"title":                               func(g *core.Task) { g.Title = "Another window" },
		"status":                              func(g *core.Task) { g.Status = core.TaskInProgress },
	} {
		rw := nmRows()
		change(&rw.gates[0])
		got := nmByID(t, nmItems(t, rw, Tier{}, nmNow), "gates:01GATE")
		require.NotEqual(t, base.Hash, got.Hash, name)
		if name == "title" || name == "status" {
			require.Equal(t, base.Mark, got.Mark, "%s is no part of the mark", name)
		} else {
			require.NotEqual(t, base.Mark, got.Mark, "%s is part of the mark", name)
		}
	}
	// The proof a decision takes is shown, so the tier moves the hash.
	prop := "step-approval:01PROP"
	require.NotEqual(t, nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), prop).Hash,
		nmByID(t, nmItems(t, nmRows(), Tier{PeerAuth: true}, nmNow), prop).Hash)
}

// The hash does not move when nothing shown did: the clock passing, a claim
// that is still live being renewed, and columns no item shows.
func TestHash_StaysWhenNothingShownMoved(t *testing.T) {
	base := nmItems(t, nmRows(), Tier{}, nmNow)
	same := func(name string, got []Item) {
		t.Helper()
		require.Len(t, got, len(base), name)
		for i := range base {
			require.Equal(t, base[i].Hash, got[i].Hash, "%s moved %s", name, base[i].ID)
		}
	}
	same("the same rows again", nmItems(t, nmRows(), Tier{}, nmNow))
	same("five minutes later", nmItems(t, nmRows(), Tier{}, nmNow.Add(5*time.Minute)))

	rw := nmRows()
	renewed := nmNow.Add(15 * time.Minute)
	rw.gates[1].LeaseExpiresAt = &renewed
	rw.gates[1].UpdatedAt = nmNow
	same("a live claim renewed", nmItems(t, rw, Tier{}, nmNow))

	rw = nmRows()
	rw.gates[0].UpdatedAt = nmNow
	rw.gates[0].Body = "a longer body"
	rw.gates[0].Favorite = true
	rw.gates[0].Gate.ReadyWhen = "after the audit"
	rw.held[0].Status = store.HeldStatusReleased
	rw.held[0].ResolvedAt = &renewed
	rw.access[0].PeerPID = 99
	rw.access[0].Status = "approved"
	rw.access[0].DecidedBy = "someone"
	rw.warrants[0].UpdatedAt = nmNow
	rw.warrants[0].Cleared = true
	rw.locks[0].UpdatedAt = nmNow
	rw.locks[0].Holder = "01X"
	rw.plans[0].Created = nmAt(1)
	rw.plans[0].FilePath = "notes/elsewhere.md"
	rw.devices[0].KeyPrefix = "k1"
	rw.conversations[0].DecidedAt = nmNow
	rw.conversations[0].Messages = 3
	rw.proposed[0].UpdatedAt = nmNow
	rw.lapsed[0].Body = "another body"
	same("columns no decision acts on", nmItems(t, rw, Tier{}, nmNow))

	// A sub-second move of a time is not shown: times are to the second.
	rw = nmRows()
	rw.gates[0].CreatedAt = rw.gates[0].CreatedAt.Add(300 * time.Millisecond)
	same("a move inside the second", nmItems(t, rw, Tier{}, nmNow))
}

// A decision acts on the whole stored thing, so the hash covers the whole:
// a change past what an item shows (beyond the 600 runes, in a member it does
// not name, in a character it drops) moves the hash, kind by kind.
func TestHash_MovesBeyondWhatIsShown(t *testing.T) {
	long := strings.Repeat("word ", 200) // 1,000 runes: the item shows 600
	withLong := func() rows {
		rw := nmRows()
		rw.held[0].Content = long + "the end."
		rw.access[0].Reason = long + "the end."
		rw.gates[0].Gate.Decision = long + "the end?"
		rw.proposed[0].Body = long + "the end."
		rw.conversations[0].Reason = long + "the end."
		rw.holds["01GATE"] = []string{"one", "two", "three", "four", "five", "six", "seven"}
		return rw
	}
	base := nmItems(t, withLong(), Tier{}, nmNow)
	held := nmByID(t, base, ItemID(Held, "01HELD"))
	content, _ := held.Fact("content")
	require.True(t, content.Cut)
	require.NotEmpty(t, content.Sum)
	holds, _ := nmByID(t, base, "gates:01GATE").Fact("holds")
	require.Len(t, holds.Values, holdsNamed)
	require.True(t, holds.Cut)

	for name, c := range map[string]struct {
		id     string
		change func(*rows)
	}{
		"held: content past the cut":       {ItemID(Held, "01HELD"), func(rw *rows) { rw.held[0].Content = long + "THE end." }},
		"held: a hidden character":         {ItemID(Held, "01HELD"), func(rw *rows) { rw.held[0].Content = "\u200b" + rw.held[0].Content }},
		"held: the base it was made on":    {ItemID(Held, "01HELD"), func(rw *rows) { rw.held[0].BaseHash = "b1" }},
		"held: the item it writes":         {ItemID(Held, "01HELD"), func(rw *rows) { rw.held[0].ItemID = "01OTHERMEM" }},
		"held: what it supersedes":         {ItemID(Held, "01HELD"), func(rw *rows) { rw.held[0].Detail["supersedes_id"] = "01OLD" }},
		"held: the path it writes":         {ItemID(Held, "01HELD"), func(rw *rows) { rw.held[0].Detail["path"] = "memory/example-ops/other.md" }},
		"access: the reason past the cut":  {ItemID(Access, "01ACCESS"), func(rw *rows) { rw.access[0].Reason = long + "THE end." }},
		"access: the challenge":            {ItemID(Access, "01ACCESS"), func(rw *rows) { rw.access[0].Challenge = []byte("another") }},
		"access: the directory":            {ItemID(Access, "01ACCESS"), func(rw *rows) { rw.access[0].CWD = "/work/elsewhere" }},
		"access: the process":              {ItemID(Access, "01ACCESS"), func(rw *rows) { rw.access[0].ProcessKey = "502:2:2" }},
		"access: what it carries":          {ItemID(Access, "01GRANT"), func(rw *rows) { rw.access[1].Carry.WriteTo = []string{"example-finance"} }},
		"locks: an alias":                  {ItemID(Locks, "01LOCK"), func(rw *rows) { rw.locks[0].Aliases = []core.RepoLockAlias{{Kind: "origin", Alias: "example/other"}} }},
		"locks: who may hold it":           {ItemID(Locks, "01LOCK"), func(rw *rows) { rw.locks[0].Projects = []string{"example-finance"} }},
		"gates: the question past the cut": {"gates:01GATE", func(rw *rows) { rw.gates[0].Gate.Decision = long + "the END?" }},
		"gates: a hold past the fifth":     {"gates:01GATE", func(rw *rows) { rw.holds["01GATE"][6] = "eight" }},
		"proposed: the body past the cut":  {"step-approval:01PROP", func(rw *rows) { rw.proposed[0].Body = long + "THE end." }},
		"warrants: the bytes":              {ItemID(Warrants, "01WARRANT"), func(rw *rows) { rw.warrants[0].Hash = strings.Repeat("cd", 32) }},
		"plans: the note's body":           {ItemID(Plans, "01PLAN"), func(rw *rows) { rw.plans[0].ContentHash = "another" }},
		"conversation: the reason":         {ItemID(Conversation, "01CONV"), func(rw *rows) { rw.conversations[0].Reason = long + "THE end." }},
		"conversation: the challenge":      {ItemID(Conversation, "01CONV"), func(rw *rows) { rw.conversations[0].Challenge = []byte("c") }},
	} {
		rw := withLong()
		c.change(&rw)
		before, after := nmByID(t, base, c.id), nmByID(t, nmItems(t, rw, Tier{}, nmNow), c.id)
		require.NotEqual(t, before.Hash, after.Hash, name)
		if !strings.Contains(name, "hidden") {
			// What is shown did not move: only the digests did.
			for i, f := range before.Evidence {
				if f.Name != "sum" && f.Name != "warrant_hash" && f.Name != "content_hash" {
					require.Equal(t, f.Value, after.Evidence[i].Value, "%s: %s", name, f.Name)
					require.Equal(t, f.Values, after.Evidence[i].Values, "%s: %s", name, f.Name)
				}
			}
		}
	}

	// A hidden character says so: the item reads the same and is marked.
	rw := withLong()
	rw.held[0].Content = "Never deploy\u202e on a Friday."
	hidden, _ := nmByID(t, nmItems(t, rw, Tier{}, nmNow), ItemID(Held, "01HELD")).Fact("content")
	require.Equal(t, "Never deploy on a Friday.", hidden.Value)
	require.True(t, hidden.Altered)
	rw.held[0].Content = "Never deploy\u202e\u202e on a Friday."
	twice, _ := nmByID(t, nmItems(t, rw, Tier{}, nmNow), ItemID(Held, "01HELD")).Fact("content")
	require.Equal(t, hidden.Value, twice.Value)
	require.NotEqual(t, hidden.Sum, twice.Sum)
}

// A claim that lapses is a shown change: the step's gate item says what
// became of its claim.
func TestHash_MovesWhenAClaimLapses(t *testing.T) {
	before := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), "gates:01STEP")
	after := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow.Add(11*time.Minute)), "gates:01STEP")
	require.Equal(t, "lapsed", after.Value("claim"))
	require.NotEqual(t, before.Hash, after.Hash)
}

// Bytes that are no UTF-8 seal like any other text: an item with no hash could
// not be held to what its owner saw. Two that repair to the same text stay two.
func TestSeal_BytesThatAreNoUTF8(t *testing.T) {
	seal := func(change func(*Item)) string {
		it := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), "gates:01GATE")
		change(&it)
		require.NoError(t, it.Seal())
		require.NotEmpty(t, it.Hash)
		return it.Hash
	}
	title := func(s string) string { return seal(func(it *Item) { it.Title = s }) }
	require.Equal(t, title("bad \xff title"), title("bad \xff title"))
	require.NotEqual(t, title("bad \xff title"), title("bad \xfe title"))
	require.NotEqual(t, title("bad \xff title"), title("bad \uFFFD title"))
	value := func(s string) string { return seal(func(it *Item) { it.Evidence[0].Values = []string{s} }) }
	require.NotEqual(t, value("a \xff"), value("a \xfe"))
}

// An item that has no canonical form all the same (here a fact named with
// bytes that are no UTF-8, which only this server's own code could do) has no
// hash, and with no bytes to draw or sign its decisions are no phone's.
func TestSeal_AnItemWithoutAFormIsNoPhones(t *testing.T) {
	it := nmByID(t, nmItems(t, nmRows(), Tier{}, nmNow), "gates:01GATE")
	it.Evidence[0].Name = "bad \xff name"
	require.Error(t, it.Seal())
	require.Empty(t, it.Hash)
	require.NotEmpty(t, it.Decisions)
	for _, d := range it.Decisions {
		require.Equal(t, PhonePage, d.Phone, d.Name)
		require.Nil(t, d.Params, d.Name)
		require.Nil(t, d.Bind, d.Name)
	}
}

// The decisions and the proof each takes today, kind by kind and tier by
// tier. The console's tests pin each row to its route (needs_proof_test.go).
func TestDecisionsFor_TheProofTable(t *testing.T) {
	type row struct {
		kind, sub string
		tier      Tier
		want      map[string]string
	}
	peer := Tier{PeerAuth: true}
	for _, r := range []row{
		{Access, accessLock, peer, map[string]string{Approve: ProofApproverKey, Deny: ProofHands}},
		{Access, accessLock, Tier{Advisory: true}, map[string]string{Approve: ProofApproverKey, Deny: ProofHands}},
		{Access, store.AccessKindGrant, peer, map[string]string{Approve: ProofApproverKey, Deny: ProofHands}},
		{Access, store.AccessKindGrant, Tier{Advisory: true}, map[string]string{Approve: ProofNone, Deny: ProofHands}},
		{Access, store.AccessKindMove, Tier{Advisory: true}, map[string]string{Approve: ProofNone, Deny: ProofHands}},
		{Held, "", Tier{}, map[string]string{Release: ProofHands, Discard: ProofHands}},
		{Locks, "", Tier{}, map[string]string{Approve: ProofHands, Discard: ProofHands}},
		{Gates, "", Tier{}, map[string]string{Clear: ProofHands}},
		{Proposed, "", Tier{}, map[string]string{Approve: ProofHands}},
		{Proposed, "", peer, map[string]string{Approve: ProofPasskey}},
		{Warrants, "", peer, map[string]string{Sign: ProofPasskey, Decline: ProofHands}},
		{Plans, "", peer, map[string]string{Approve: ProofNone}},
		{Lapsed, "", peer, map[string]string{Release: ProofNone}},
		{Unclaimed, "", peer, map[string]string{Release: ProofNone}},
		{Conversation, "", peer, map[string]string{Open: ProofPasskey, Deny: ProofHands}},
		{Device, "", peer, map[string]string{Approve: ProofPasskey, Deny: ProofHands}},
		{Mishaps, "", Tier{}, map[string]string{MarkReviewed: ProofHands}},
		{Proposals, "", Tier{}, map[string]string{Apply: ProofNone, Dismiss: ProofNone}},
		{Proposals, "", Tier{AgentsBarred: true}, map[string]string{Apply: ProofHands, Dismiss: ProofHands}},
	} {
		got := map[string]string{}
		for _, d := range DecisionsFor(r.kind, r.sub, r.tier) {
			got[d.Name] = d.Proof
		}
		require.Equal(t, r.want, got, "%s %s %+v", r.kind, r.sub, r.tier)
	}
	for _, kind := range Kinds {
		require.NotEmpty(t, DecisionsFor(kind, "", Tier{}), "%s offers a decision", kind)
	}
	require.Nil(t, DecisionsFor("no-such-kind", "", Tier{}))
}

// The blocking kinds are the count's kinds and no others.
func TestKinds_BlockingIsTheCountsKinds(t *testing.T) {
	var blocking []string
	for _, kind := range Kinds {
		if Blocks(kind) {
			blocking = append(blocking, kind)
		}
	}
	require.ElementsMatch(t, ownerneeds.Kinds, blocking)
	for _, kind := range []string{Mishaps, Proposals} {
		require.False(t, Blocks(kind), "%s is a review: an item, and no count's", kind)
	}
}

// The package names things and decisions, never an address, and stays in
// the domain layer: it imports no API surface, and its source holds no
// console path.
func TestPackage_URLFreeAndNoSurface(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		require.NoError(t, err)
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, surface := range []string{"internal/console", "internal/mcp", "internal/hooks", "internal/retrieve", "net/http", "net/url"} {
				require.False(t, strings.HasSuffix(path, surface), "%s imports %s", name, path)
			}
		}
		src, err := os.ReadFile(name)
		require.NoError(t, err)
		require.NotContains(t, string(src), "/console", "%s names an address", name)
		require.NotContains(t, string(src), "http://", name)
		require.NotContains(t, string(src), "https://", name)
	}
}

// A move opens the project to read and write, and its row's access column
// says nothing: no line says that it asks to read alone.
func TestItems_AMoveNamesNoAccess(t *testing.T) {
	rw := nmRows()
	for i := range rw.access {
		rw.access[i].Kind, rw.access[i].RequestedAccess = store.AccessKindMove, store.GrantAccessRead
	}
	require.NotEmpty(t, rw.access)
	seen := 0
	for _, it := range nmItems(t, rw, Tier{}, nmNow) {
		if it.Kind != Access {
			continue
		}
		seen++
		require.Equal(t, store.AccessKindMove, it.Value("request"))
		for _, f := range it.Evidence {
			require.NotEqual(t, "access", f.Name, "a move's item said %q", f.Value)
		}
	}
	require.Equal(t, len(rw.access), seen)
}

// A question of hidden characters alone is still a question: the item says
// that something was dropped, and carries the digest of what was written.
func TestItems_AQuestionOfHiddenCharactersIsStillOne(t *testing.T) {
	const hidden = "\u200b\u202e"
	rw := nmRows()
	rw.gates[0].Gate.Decision = hidden
	id := ItemID(Gates, rw.gates[0].ID)
	for _, it := range nmItems(t, rw, Tier{}, nmNow) {
		if it.ID != id {
			continue
		}
		require.NotNil(t, it.Question)
		require.Empty(t, it.Question.Value)
		require.True(t, it.Question.Altered)
		require.Equal(t, Sum(hidden), it.Question.Sum)
		return
	}
	t.Fatal("no item for the gate")
}
