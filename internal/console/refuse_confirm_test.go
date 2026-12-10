package console

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// Refuse triggers and the owner's confirmation in the console: a write held
// for one (trigger.refuse) shows what releasing changes, its triggers
// included, and waits in the needs strip; a memory's page offers Confirm this
// content where nothing is held for it.

var refuseInstall = core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`, Mode: core.TriggerModeRefuse}

// refuseConfirmed reports whether the owner's confirmation of id matches m
// as it reads now, and how it was given.
func refuseConfirmed(t *testing.T, f heldFixture, m core.Memory) (bool, string) {
	t.Helper()
	var digest, via string
	err := f.db.QueryRow(`SELECT digest, via FROM owner_confirmations WHERE item_id = ?`, m.ID).Scan(&digest, &via)
	if err != nil {
		return false, ""
	}
	cur, rerr := f.mgr.Store().ReadMemory(m.FilePath)
	require.NoError(t, rerr)
	return core.MemoryDigestMatches(cur, digest), via
}

// A held change of a refuse trigger reads on the Held screen as the triggers
// it changes, with the reason in words, counts as waiting on the owner, and
// the owner's release lands it confirmed, holding nothing more.
func TestRefuseHold_HeldEntryShowsTheTriggersChange(t *testing.T) {
	f := newHeldConsole(t, config.Features{Screening: true, ToolRules: true}, "basic")
	ctx := context.Background()
	cur := writeTriggered(t, f, "no-make-install", refuseInstall)
	upd := cur
	upd.Triggers = []core.MemoryTrigger{{Tool: "Bash", Command: `\bmake\s+install\b`, Mode: core.TriggerModeRefuse,
		Message: "run make build instead"}}
	content, err := files.RenderMemory(upd)
	require.NoError(t, err)
	h, err := f.scr.Hold(ctx, store.HeldWrite{
		Op: store.HeldOpWrite, Tool: "memory_edit", ItemKind: core.ItemKindMemory, ItemID: cur.ID, Project: cur.Project,
		Name: cur.Name, MemoryKind: cur.Kind, Reasons: []string{string(screening.ReasonRefuseTrigger)},
		BaseHash: cur.ContentHash, Content: content,
		Detail: map[string]string{"path": files.MemoryRelPath(cur.Project, cur.Name)},
	})
	require.NoError(t, err)

	card := stHeldCard(t, getPeek(t, f.mux, "/console/held").Body.String(), h.ID)
	require.Contains(t, card, `<li class="held-reason" data-family="rule"><code>trigger.refuse</code>`)
	require.Contains(t, card, screening.Describe(screening.ReasonRefuseTrigger))
	var data heldPageData
	getJSON(t, f.mux, "/console/held?format=json", &data)
	require.Len(t, data.Pending, 1)
	require.Contains(t, data.Pending[0].Diff, heldDiffLine{Op: "del", Text: `      command: make\s+install`},
		"the diff shows the trigger releasing replaces")
	require.Contains(t, data.Pending[0].Diff, heldDiffLine{Op: "add", Text: `      command: \bmake\s+install\b`})
	require.Contains(t, data.Pending[0].Diff, heldDiffLine{Op: "add", Text: `      message: run make build instead`})
	need := f.cs.needHeldWrites(ctx)
	require.Len(t, need, 1)
	require.Equal(t, 1, need[0].Count, "it waits on the owner as any held write does")

	rr := postForm(f.mux, "/console/held/"+h.ID+"/release", "")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	got, err := f.mgr.Store().ReadMemory(cur.FilePath)
	require.NoError(t, err)
	require.Equal(t, "run make build instead", got.Triggers[0].Message)
	ok, via := refuseConfirmed(t, f, cur)
	require.True(t, ok, "the release confirms the content it landed")
	require.Equal(t, store.ConfirmedViaRelease, via)
	n, err := store.CountPendingHolds(ctx, f.db)
	require.NoError(t, err)
	require.Zero(t, n, "the owner's release is not held again")
}

// Confirm this content: offered on a memory's page while tool-time rules and
// write screening are on, for an active memory with a refuse trigger whose
// content the owner has not confirmed; it confirms exactly what the page
// showed, and the owner's confirmation holds nothing.
func TestConfirmContent_OnAMemoryPage(t *testing.T) {
	f := newHeldConsole(t, config.Features{Screening: true, ToolRules: true}, "advanced")
	ctx := context.Background()
	m := writeTriggered(t, f, "no-make-install", refuseInstall)
	warnOnly := writeTriggered(t, f, "slow-checks", core.MemoryTrigger{Tool: "Bash", Command: `make\s+check`})
	path := "/console/memories/" + m.ID
	confirm := "/console/held/memories/" + m.ID + "/confirm"
	action := `action="` + confirm + `"`
	digest := core.MemoryDigest(m)

	page := getPeek(t, f.mux, path).Body.String()
	require.Contains(t, page, action)
	require.Contains(t, page, `name="digest" value="`+digest+`"`, "the form carries what the page shows")
	require.Contains(t, page, "Confirm this content")
	require.NotContains(t, getPeek(t, f.mux, "/console/memories/"+warnOnly.ID).Body.String(), "/confirm\"",
		"a warn-only memory has nothing to confirm for")

	// Write screening off: neither offered nor accepted.
	require.NoError(t, store.SetFeaturesConfig(ctx, f.db, config.Features{ToolRules: true}))
	require.NotContains(t, getPeek(t, f.mux, path).Body.String(), action)
	postForm(f.mux, confirm, "digest="+digest)
	ok, _ := refuseConfirmed(t, f, m)
	require.False(t, ok, "only write screening records a confirmation")
	require.NoError(t, store.SetFeaturesConfig(ctx, f.db, config.Features{Screening: true, ToolRules: true}))

	// A digest the memory no longer reads as is refused, and nothing recorded.
	rr := postForm(f.mux, confirm, url.Values{"digest": {"not-what-it-reads"}, "next": {path}}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc, err := url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, path, loc.Path)
	require.Contains(t, loc.Query().Get("error"), "changed after this page showed it")
	ok, _ = refuseConfirmed(t, f, m)
	require.False(t, ok)

	rr = postForm(f.mux, confirm, url.Values{"digest": {digest}, "next": {path}}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc, err = url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	require.Contains(t, loc.Query().Get("notice"), "Confirmed: no-make-install")
	ok, via := refuseConfirmed(t, f, m)
	require.True(t, ok)
	require.Equal(t, screening.ConfirmedViaPage, via)
	require.NotContains(t, getPeek(t, f.mux, path).Body.String(), action, "confirmed, there is nothing left to confirm")
	n, err := store.CountPendingHolds(ctx, f.db)
	require.NoError(t, err)
	require.Zero(t, n, "the owner's confirmation is no write to hold")
	var payload string
	require.NoError(t, f.db.QueryRow(`SELECT payload FROM events WHERE kind = ?`, string(core.EventCorpusConfirmed)).Scan(&payload))
	require.Contains(t, payload, `"via":"page"`)
}
