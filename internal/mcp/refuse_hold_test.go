package mcp_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// A refuse trigger takes effect only on content the owner confirmed, and only
// write screening records a confirmation. So, with write screening and
// tool-time rules both on, an agent's write that leaves a memory with a
// refuse trigger is held (trigger.refuse): the owner's release confirms the
// new content and the rule refuses, a discard keeps the content and the
// confirmation it had.

// newRefuseServer is the screening fixture with the features feats names.
func newRefuseServer(t *testing.T, feats config.Features) screenFixture {
	t.Helper()
	var f screenFixture
	url, db, mgr, dir := newServerFiles(t, func(c *mcpserver.Config) {
		f.scr = screening.New(screening.Config{DB: c.DB, Files: c.Files, Events: c.Events, Gardener: c.Gardener})
		c.Screening = f.scr
		c.Features = feats
		c.Retrieve.SetFeaturesConfig(c.Features)
		c.Retrieve.SetBodyReader(c.Files.Store())
		f.ret = c.Retrieve
	})
	f.url, f.db, f.mgr, f.dir = url, db, mgr, dir
	return f
}

var refuseOnly = []any{map[string]any{"tool": "Bash", "command": `\bmake\s+install\b`, "mode": "refuse"}}

// refuses reports whether `make install` in the demo project is refused, and
// that a rule matched it at all.
func (f screenFixture) refuses(t *testing.T) bool {
	t.Helper()
	got, err := f.ret.ProjectToolRules(context.Background(), "demo", nil, retrieve.ToolCall{Tool: "Bash", Input: "make install"})
	require.NoError(t, err)
	require.Len(t, got.Hits, 1, "the rule matches the command")
	require.Equal(t, core.TriggerModeRefuse, got.Hits[0].Mode)
	return got.Hits[0].Refuses
}

func (f screenFixture) ruleFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, "memory", "demo", name+".md"))
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return string(raw)
}

// confirmedVia is how the owner confirmed a memory, "" for not at all.
func (f screenFixture) confirmedVia(t *testing.T, id string) string {
	t.Helper()
	var via string
	err := f.db.QueryRow(`SELECT via FROM owner_confirmations WHERE item_id = ?`, id).Scan(&via)
	if err != nil {
		return ""
	}
	return via
}

// heldFor asserts the answer is a hold with exactly reasons, and returns it.
func heldFor(t *testing.T, answer map[string]any, reasons ...string) string {
	t.Helper()
	require.Equal(t, "held", answer["status"], "%v", answer)
	want := make([]any, len(reasons))
	for i, r := range reasons {
		want[i] = r
	}
	hold := answer["hold"].(map[string]any)
	require.ElementsMatch(t, want, hold["reasons"])
	return hold["id"].(string)
}

func TestRefuseTriggerHold_TheOwnersReleaseMakesTheRuleRefuse(t *testing.T) {
	ctx := context.Background()
	f := newRefuseServer(t, config.Features{Screening: true, ToolRules: true})
	cli, _ := f.client(t, ctx)
	refuse := string(screening.ReasonRefuseTrigger)

	// A new memory with a refuse trigger is held whole: nothing on disk.
	w := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "gotcha", "description": "never make install here",
		"body": "Use make build.", "triggers": refuseOnly,
	})
	hold := heldFor(t, w, refuse)
	require.Empty(t, f.ruleFile(t, "no-make-install"), "a held write never reaches the corpus")
	require.Len(t, pendingHolds(t, f.db), 1, "it counts in the owner's queue")

	// The owner's release lands it, confirmed: the rule refuses.
	rel, err := f.scr.Release(ctx, hold)
	require.NoError(t, err)
	require.Equal(t, store.ConfirmedViaRelease, f.confirmedVia(t, rel.ItemID))
	require.True(t, f.refuses(t), "released, the refuse takes effect")
	require.Empty(t, pendingHolds(t, f.db), "the owner's release is not held again")
	released := f.ruleFile(t, "no-make-install")

	// Each agent change that keeps the refuse is held, and the file and the
	// rule stay as they were; a discard keeps both.
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"memory_edit", map[string]any{"name": "no-make-install",
			"edits": []any{map[string]any{"old_string": "Use make build.", "new_string": "Use make build, or nothing."}}}},
		{"memory_edit", map[string]any{"name": "no-make-install", "description": "make install replaces the live daemon"}},
		{"memory_edit", map[string]any{"name": "no-make-install", "triggers": []any{map[string]any{
			"tool": "Bash", "command": `\bmake\s+install\b`, "mode": "refuse", "message": "run make build instead"}}}},
		{"memory_append", map[string]any{"name": "no-make-install", "body": "Even on a fresh checkout."}},
		{"memory_write", map[string]any{"name": "no-make-install", "kind": "gotcha",
			"description": "never make install here", "body": "Use make build, always."}},
		{"memory_write", map[string]any{"name": "no-make-install", "kind": "constraint",
			"description": "never make install here", "body": "Use make build."}},
	} {
		got := callJSON(t, ctx, cli, tc.tool, tc.args)
		id := heldFor(t, got, refuse)
		require.Equal(t, released, f.ruleFile(t, "no-make-install"), "%s %v: the file is unchanged while held", tc.tool, tc.args)
		require.True(t, f.refuses(t), "%s: the confirmation stands while the change is held", tc.tool)
		_, err := f.scr.Discard(ctx, id)
		require.NoError(t, err)
		require.Equal(t, released, f.ruleFile(t, "no-make-install"), "a discard lands nothing")
		require.True(t, f.refuses(t), "a discard keeps the previous content and its confirmation")
	}

	// A change the confirmation does not cover -- a tag -- lands at once.
	tagged := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "tags_add": []any{"deploy"}})
	require.NotEqual(t, "held", tagged["status"])
	require.NotContains(t, tagged, "triggers_note")
	require.True(t, f.refuses(t), "a tag change keeps the confirmation")

	// A released change confirms the new content.
	e := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install",
		"edits": []any{map[string]any{"old_string": "Use make build.", "new_string": "Use make build; never make install."}}})
	_, err = f.scr.Release(ctx, heldFor(t, e, refuse))
	require.NoError(t, err)
	require.Contains(t, f.ruleFile(t, "no-make-install"), "never make install.")
	require.True(t, f.refuses(t), "the release confirmed the edited content")

	// A supersede whose replacement carries a refuse trigger is held whole.
	s := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-install-ever", "kind": "gotcha", "description": "never make install",
		"body": "Use make build.", "triggers": refuseOnly, "supersedes": "no-make-install",
	})
	heldFor(t, s, refuse)
	old, found, err := store.MemoryByName(ctx, f.db, "demo", "no-make-install")
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, old.Active(), "the held supersede leaves the old memory as it was")
	require.Empty(t, f.ruleFile(t, "no-install-ever"))

	// Events carry the code, never the text.
	held := eventsOf(t, f.db, core.EventMemoryHeld)
	require.NotEmpty(t, held)
	for _, ev := range held {
		require.Contains(t, ev["reasons"], refuse)
		require.NotContains(t, ev["_raw"], "make build")
	}
}

// A memory whose triggers only warn, or a write that drops the refuse, lands
// as it always did: no confirmation is at stake.
func TestRefuseTriggerHold_WarnOnlyLands(t *testing.T) {
	ctx := context.Background()
	f := newRefuseServer(t, config.Features{Screening: true, ToolRules: true})
	cli, _ := f.client(t, ctx)

	w := callJSON(t, ctx, cli, "memory_write", map[string]any{
		"name": "no-make-install", "kind": "gotcha", "description": "never make install here",
		"body": "Use make build.", "triggers": []any{map[string]any{"tool": "Bash", "command": `make\s+install`}},
	})
	require.NotEqual(t, "held", w["status"])
	e := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install",
		"edits": []any{map[string]any{"old_string": "Use make build.", "new_string": "Use make build, always."}}})
	require.NotEqual(t, "held", e["status"])
	require.Contains(t, f.ruleFile(t, "no-make-install"), "always.")

	// Released with a refuse, then turned back to warn by an agent: it lands.
	add := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "triggers": refuseOnly})
	_, err := f.scr.Release(ctx, heldFor(t, add, string(screening.ReasonRefuseTrigger)))
	require.NoError(t, err)
	require.True(t, f.refuses(t))
	back := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install",
		"triggers": []any{map[string]any{"tool": "Bash", "command": `\bmake\s+install\b`}}})
	require.NotEqual(t, "held", back["status"], "a write that leaves no refuse trigger is not held for one")
	require.Empty(t, pendingHolds(t, f.db))
}

// Write screening off, nothing is held: the write lands, and its answer says
// the refuse warns because nothing can confirm it. Tool-time rules off, no
// trigger acts, and an edit of a memory whose file carries a refuse trigger
// lands as before.
func TestRefuseTriggerHold_OnlyWithScreeningAndToolRules(t *testing.T) {
	ctx := context.Background()

	t.Run("screening off", func(t *testing.T) {
		f := newRefuseServer(t, config.Features{ToolRules: true})
		cli, _ := f.client(t, ctx)
		w := callJSON(t, ctx, cli, "memory_write", map[string]any{
			"name": "no-make-install", "kind": "gotcha", "description": "never make install here",
			"body": "Use make build.", "triggers": refuseOnly,
		})
		require.NotEqual(t, "held", w["status"])
		require.Equal(t, "a refuse trigger takes effect only on content the owner confirmed, and only write screening "+
			"records a confirmation: it is off here, so this one warns", w["triggers_note"])
		e := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "description": "no install"})
		require.NotEqual(t, "held", e["status"])
		require.Contains(t, e["triggers_note"], "it is off here")
		require.Empty(t, pendingHolds(t, f.db))
		require.False(t, f.refuses(t))
	})

	t.Run("tool rules off", func(t *testing.T) {
		f := newRefuseServer(t, config.Features{Screening: true})
		now := time.Now().UTC()
		_, err := f.mgr.WriteMemory(ctx, core.Memory{ID: mustNewID(t), Kind: core.KindGotcha, Name: "no-make-install",
			Description: "never make install here", Project: "demo", Body: "Use make build.\n",
			Created: now, Updated: now, ValidFrom: now,
			Triggers: []core.MemoryTrigger{{Tool: "Bash", Command: `make\s+install`, Mode: core.TriggerModeRefuse}}})
		require.NoError(t, err)
		cli, _ := f.client(t, ctx)
		e := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install",
			"edits": []any{map[string]any{"old_string": "Use make build.", "new_string": "Use make build, always."}}})
		require.NotEqual(t, "held", e["status"])
		require.NotContains(t, e, "triggers_note")
		require.Contains(t, f.ruleFile(t, "no-make-install"), "mode: refuse", "the trigger stays in the file")
		require.Empty(t, pendingHolds(t, f.db))
	})
}

// A memory that kept a refuse trigger through a change made before such
// writes were held reads as unconfirmed: a write the confirmation would not
// cover lands, and its answer names the console's Confirm this content.
func TestRefuseTriggerHold_UnconfirmedMemoryNamesTheConfirmAction(t *testing.T) {
	ctx := context.Background()
	f := newRefuseServer(t, config.Features{Screening: true, ToolRules: true})
	now := time.Now().UTC()
	_, err := f.mgr.WriteMemory(ctx, core.Memory{ID: mustNewID(t), Kind: core.KindGotcha, Name: "no-make-install",
		Description: "never make install here", Project: "demo", Body: "Use make build.\n",
		Created: now, Updated: now, ValidFrom: now,
		Triggers: []core.MemoryTrigger{{Tool: "Bash", Command: `\bmake\s+install\b`, Mode: core.TriggerModeRefuse}}})
	require.NoError(t, err)
	cli, _ := f.client(t, ctx)
	e := callJSON(t, ctx, cli, "memory_edit", map[string]any{"name": "no-make-install", "tags_add": []any{"deploy"}})
	require.NotEqual(t, "held", e["status"])
	require.Equal(t, "a refuse trigger takes effect only on content the owner confirmed, and this memory's is not: it warns "+
		"until the owner confirms it with Confirm this content on its console page", e["triggers_note"])
	require.False(t, f.refuses(t))
}

func mustNewID(t *testing.T) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return id
}
