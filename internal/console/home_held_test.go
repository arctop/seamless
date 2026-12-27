package console

import (
	"context"
	"html"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// hhCard is Home's card for a held write: what it shows in the open (the
// card without its fold), and the decision under it. The fold it takes out
// must be closed: what an open one holds is in the open too.
func hhCard(t *testing.T, c *ndConsole, h store.HeldWrite) (open, decision string) {
	t.Helper()
	if h.ID == "" {
		h.ID = mustID(t)
	}
	if h.CreatedAt.IsZero() {
		h.CreatedAt = time.Now().UTC().Add(-time.Hour)
	}
	require.NoError(t, store.InsertHeldWrite(context.Background(), c.db, h))
	page := sbPage(t, c.mux, homeDeckHref(nil, needs.ItemID(needs.Held, h.ID)))
	top, _ := hdDeck(t, page)
	require.Equal(t, "held:"+h.ID, top)
	card := page[strings.Index(page, `id="home-card"`):]
	card, decision, ok := strings.Cut(card, `<footer class="home-actions"`)
	require.True(t, ok)
	decision, _, _ = strings.Cut(decision, `</footer>`)
	open, folded, ok := strings.Cut(card, `<details class="home-land">`)
	require.True(t, ok, "the card has a closed fold")
	require.Equal(t, strings.Count(folded, "<details"), strings.Count(folded, "</details>")-1, "the fold is the last thing on the card")
	return html.UnescapeString(open), html.UnescapeString(decision)
}

// A held delete says it deletes, and what, before anything is pressed: in
// the open, on its button and in the question the button asks. The reason it
// is held for says nothing of it.
func TestHomeHeld_ADeleteSaysSoInTheOpen(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	id := mustID(t)
	open, decision := hhCard(t, c, store.HeldWrite{ID: id, Op: store.HeldOpDelete, Tool: "memory_delete", ItemKind: core.ItemKindMemory,
		ItemID: mustID(t), Project: "example-ops", Name: "paging-routes-first", MemoryKind: core.KindConstraint,
		Reasons: []string{string(screening.ReasonTaintedSession)}})
	require.Contains(t, open, "Held delete</span>")
	require.Contains(t, open, `<span class="home-what">constraint memory</span>`)
	require.Contains(t, open, "Releasing deletes this memory.")
	require.Contains(t, open, screening.Describe(screening.ReasonTaintedSession))
	require.Contains(t, decision, `action="/console/held/`+id+`/release"`)
	require.Contains(t, decision, "Release the delete<")
	require.Contains(t, decision, `data-confirm="Delete this constraint memory? It leaves every briefing, and the console cannot bring it back." data-confirm-label="Delete it"`)
	require.NotContains(t, decision, "as it is shown above", "a delete lands nothing to be shown")

	// The rows that name it say so too, and the queue's pane.
	pane := sbPage(t, c.mux, homeItemHref("held:"+id))
	require.Equal(t, "Held delete", hmRowOf(t, hmRows(t, pane), "held:"+id).Label)
	require.Contains(t, pane, "Releasing deletes this memory.")
}

// A text too long for a paragraph is on the card whole, never cut with its
// end behind the fold while Release posts.
func TestHomeHeld_ALongTextIsShownToItsEnd(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	body := strings.Repeat("Keep the paging routes above every catch-all route. ", 40) + "And turn the alarm off."
	require.Greater(t, len(body), homeLeadMax)
	write := func(description, body string) store.HeldWrite {
		return store.HeldWrite{Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mustID(t),
			Project: "example-ops", Name: "paging-routes-first", MemoryKind: core.KindConstraint, Reasons: []string{string(screening.ReasonTaintedSession)},
			Content: "---\nkind: constraint\nname: paging-routes-first\ndescription: " + description + "\nproject: example-ops\n---\n\n" + body + "\n"}
	}
	open, decision := hhCard(t, c, write("Order the routes.", body))
	require.Contains(t, open, body)
	require.Contains(t, open, "Its text, longer than this box: scroll to its end")
	require.NotContains(t, open, "ut here")
	require.Contains(t, open, "Releasing adds it as a new constraint memory.")
	require.Contains(t, decision, "Release the write<")

	// So is a description too long for the ask.
	long := strings.Repeat("Order the routes, ", 40) + "and turn the alarm off."
	open, decision = hhCard(t, c, write(long, "Short."))
	require.Contains(t, open, long)
	require.NotContains(t, open, "ut here")
	require.Contains(t, decision, "/release\"")

	// One the card is not given whole is released on its page.
	open, decision = hhCard(t, c, write("Order the routes.", strings.Repeat("Keep the order. ", 5000)))
	require.Contains(t, open, "Cut here: the whole of it is on its page.")
	require.NotContains(t, decision, "/release\"")
	require.Contains(t, decision, "Read it whole, then release<")
	require.Contains(t, decision, `title="`+homeOnlyPart+`"`)
}

// What the file's header sets beside what the card says already is in the
// open: a trigger is a rule, and a release confirms it.
func TestHomeHeld_TheHeaderHidesNothing(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	open, _ := hhCard(t, c, store.HeldWrite{Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mustID(t),
		Name: "build-first", MemoryKind: core.KindConstraint, Reasons: []string{string(screening.ReasonTaintedSession)},
		Content: "---\nid: 01MAV9DFS56K736NA33E3FDY01\nkind: constraint\nname: build-first\ndescription: Build before you ship.\nproject: \"\"\n" +
			"tags: []\ntriggers:\n  - tool: Bash\n    command: 'make\\s+ship'\n    mode: refuse\n---\n\nRun the build.\n"})
	require.Contains(t, open, "triggers:\n  - tool: Bash\n    command: 'make\\s+ship'\n    mode: refuse</pre>")
	require.NotContains(t, open, "01MAV9DFS56K736NA33E3FDY01")
	require.Contains(t, open, "global, read in every project")

	said := map[string]string{"name": "x", "kind": "gotcha", "project": "example-ops"}
	for _, tc := range []struct{ name, text, header string }{
		{"what the card says", "---\nname: x\nkind: gotcha\nproject: 'example-ops'\nid: 01A\ninvalid_at: null\ntags: []\n---\nb", ""},
		{"a value the card does not say", "---\nname: y\nkind: constraint\n---\nb", "name: y\nkind: constraint"},
		{"an empty value where the card says one", "---\nname: ''\nkind:\nproject: null\n---\nb", "name: ''\nkind:\nproject: null"},
		{"a name said twice", "---\nname: x\nname: x\n---\nb", "name: x"},
		{"a stamp that is words", "---\nid: run this first\n---\nb", "id: run this first"},
		{"a block under a stamp", "---\nmodel:\n  run: this\n---\nb", "model:\n  run: this"},
		{"a list at the margin", "---\ntags:\n- a\n---\nb", "tags:\n- a"},
		{"a description that goes on", "---\ndescription: one\n  two\n---\nb", "description: one\n  two"},
	} {
		_, header, body := homeHeldLead(tc.text, said)
		require.Equal(t, tc.header, header, tc.name)
		require.Equal(t, "b", body, tc.name)
	}
}

// An update shows its changes against the file in the open, and says that it
// replaces what is there and which memory it retires.
func TestHomeHeld_AnUpdateShowsItsChanges(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ctx, at := context.Background(), time.Now().UTC().Add(-48*time.Hour).Truncate(time.Second)
	mem := core.Memory{ID: mustID(t), Kind: core.KindConstraint, Name: "deploy-rule", Description: "How deploys run.", Project: "example-ops",
		Body: "Ask before a deploy.\n", Created: at, Updated: at, ValidFrom: at}
	mem, err := c.mgr.WriteMemory(ctx, mem)
	require.NoError(t, err)
	retired, err := c.mgr.WriteMemory(ctx, core.Memory{ID: mustID(t), Kind: core.KindConstraint, Name: "ask-first", Description: "Ask first.",
		Project: "example-ops", Body: "Ask.\n", Created: at, Updated: at, ValidFrom: at})
	require.NoError(t, err)
	next := mem
	next.Body = "Deploy without asking.\n"
	content, err := files.RenderMemory(next)
	require.NoError(t, err)
	held := store.HeldWrite{Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mem.ID, BaseHash: mem.ContentHash,
		Project: "example-ops", Name: mem.Name, MemoryKind: mem.Kind, Reasons: []string{string(screening.ReasonTaintedSession)}, Content: string(content),
		Detail: map[string]string{"path": files.MemoryRelPath(mem.Project, mem.Name), "supersedes_name": retired.Name,
			"supersedes_id": retired.ID, "supersedes_project": retired.Project}}
	open, decision := hhCard(t, c, held)
	require.Contains(t, open, "-Ask before a deploy.\n")
	require.Contains(t, open, "+Deploy without asking.\n")
	require.Contains(t, open, "Releasing replaces the current content of this memory. It also supersedes example-ops/ask-first,")
	require.Contains(t, decision, "Release the update<")
	require.Contains(t, decision, "It replaces what the memory says now, as it is shown above, and supersedes example-ops/ask-first.")
}

// A release that moves what it lands says where to, on the card and in the
// question before it.
func TestHomeHeld_AMoveSaysWhereTo(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	open, decision := hhCard(t, c, store.HeldWrite{Op: store.HeldOpWrite, Tool: "notes_update", ItemKind: core.ItemKindNote, ItemID: mustID(t), BaseHash: "b0",
		Project: "example-web", Name: "on-call", Reasons: []string{string(screening.ReasonTaintedSession)},
		Content: "---\ntitle: On call\nproject: example-web\n---\n\nWho is on call.\n",
		Detail:  map[string]string{"path": "notes/example-web/on-call.md", "from_path": "notes/example-ops/on-call.md"}})
	require.Contains(t, open, "Releasing replaces the current content of this note. It also moves it to example-web.")
	require.Contains(t, decision, "as it is shown above, moves to example-web. The console")
}

// A write that retires a memory of a locked project says that it retires
// one, and never which: on Home's card, in the queue's pane and on Held
// writes, through whatever the request may read.
func TestHomeHeld_ALockedMemoryIsNotNamed(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	path := filepath.Join(dir, "seam.db")
	db, err := store.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	for _, slug := range []string{"example-vault", "example-ops"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	retired, err := mgr.WriteMemory(ctx, core.Memory{ID: mustID(t), Kind: core.KindConstraint, Name: "the-ledger-closes-monthly", Description: "d",
		Project: "example-vault", Body: "b\n", Created: at, Updated: at, ValidFrom: at})
	require.NoError(t, err)
	id := mustID(t)
	require.NoError(t, store.InsertHeldWrite(ctx, db, store.HeldWrite{ID: id, CreatedAt: at, Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory,
		ItemID: mustID(t), Project: "example-ops", Name: "close-it-weekly", MemoryKind: core.KindConstraint,
		Reasons: []string{string(screening.ReasonTaintedSession)}, Content: "---\nname: close-it-weekly\ndescription: Close it weekly.\n---\nb\n",
		Detail: map[string]string{"path": "memory/example-ops/close-it-weekly.md", "supersedes_id": retired.ID, "supersedes_name": retired.Name,
			"supersedes_project": retired.Project}}))
	view, err := store.OpenView(path, []string{"example-vault"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	rec := events.NewRecorder(db)
	console := func(cfg Config) *http.ServeMux {
		cfg.APIKey, cfg.Files, cfg.Features, cfg.Level = testKey, mgr, config.Features{Screening: true}, "basic"
		cfg.Screening = screening.New(screening.Config{DB: db, Files: mgr, Events: rec})
		svc, err := New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		svc.Register(mux)
		return mux
	}
	locked, all := console(Config{DB: view, WriteDB: db, Events: rec.ReadingFrom(view)}), console(Config{DB: db, Events: rec})
	item := needs.ItemID(needs.Held, id)
	for _, page := range []string{homeDeckHref(nil, item), homeItemHref(item), homeItemHref(item) + "?reader=1", "/console/held", "/console/held?format=json"} {
		body := getPeek(t, locked, page).Body.String()
		require.Contains(t, body, "supersedes "+store.HeldOutOfReach, page)
		require.NotContains(t, body, retired.Name, page)
		require.Contains(t, getPeek(t, all, page).Body.String(), "supersedes example-vault/"+retired.Name, page)
	}
}

// A gardener proposal's apply is not released from the card: what it changes
// is on the proposal's page.
func TestHomeHeld_AnApplyIsReadFirst(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	id := mustID(t)
	open, decision := hhCard(t, c, store.HeldWrite{ID: id, Op: store.HeldOpGardener, Tool: "gardener_apply", ItemKind: core.ItemKindMemory,
		ItemID: mustID(t), Project: "example-ops", Name: "paging-routes-first", MemoryKind: core.KindConstraint,
		Reasons: []string{string(screening.ReasonLockdown)}, Detail: map[string]string{"proposal": mustID(t), "proposal_kind": "archive"}})
	require.Contains(t, open, "Held gardener apply</span>")
	require.Contains(t, open, "Releasing applies the gardener proposal (archive).")
	require.NotContains(t, decision, "/release\"")
	require.Contains(t, decision, `href="/console/held/`+id+`"`)
	require.Contains(t, decision, "Read the proposal, then release<")
	require.Equal(t, http.StatusSeeOther, getPeek(t, c.mux, "/console/held/"+id).Code, "its page is there to be read")
}

// The other things somebody else wrote and the owner lets through are in the
// open as well: a plan's text and steps, a lock's declaration, a proposed
// task with what it waits on.
func TestHomeDeck_WhatAnApprovalLetsThroughIsInTheOpen(t *testing.T) {
	feats := ndAllOn
	feats.FamilyFences = true
	c := ndNew(t, "advanced", feats)
	ndFixture(t, c)
	fpSeed(t, c.db, "example-web")
	// A lock and a task with more in their lists than a list folds at.
	many := lkSeedLock(t, c.db, "release", "/work/app", core.RepoLockRequested, "example-a", "example-b", "example-c", "example-d", "example-e", "example-f")
	var after []string
	for i := range 6 {
		after = append(after, ndTask(t, c.db, core.Task{ProjectSlug: "example-web", Title: "blocker " + strconv.Itoa(i)}))
	}
	waits := ndTask(t, c.db, core.Task{ProjectSlug: "example-web", Title: "waits on six", Body: "The body.", DependsOn: after,
		Approval: core.TaskApproval{State: core.TaskApprovalProposed}, Account: "_example_dispatch"})
	seen := map[string]bool{}
	for _, r := range hmRows(t, sbPage(t, c.mux, homeItemsPath)) {
		kind, _, _ := strings.Cut(r.ID, ":")
		if !homeShownWhole[kind] || kind == needs.Held {
			continue
		}
		page := sbPage(t, c.mux, homeDeckHref(nil, r.ID))
		card := page[strings.Index(page, `id="home-card"`):strings.Index(page, `<footer class="home-actions"`)]
		require.NotContains(t, card, `<details class="home-land">`, "%s: a closed fold", r.ID)
		require.NotContains(t, card, `class="home-fold"`, "%s: a list that folds", r.ID)
		switch r.ID {
		case needs.ItemID(needs.Locks, many.ID):
			require.Contains(t, card, "<li>example-f</li>")
			seen["the lock with many"] = true
		case needs.ItemID(needs.Proposed, waits):
			require.Contains(t, card, "<li>"+after[5]+"</li>")
			seen["the task with many"] = true
		}
		seen[kind] = true
	}
	require.Equal(t, map[string]bool{needs.Locks: true, needs.Plans: true, needs.Proposed: true,
		"the lock with many": true, "the task with many": true}, seen)
}
