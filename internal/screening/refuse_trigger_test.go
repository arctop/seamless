package screening_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/screening"
)

// A write leaves a refuse trigger, for the hold, when the memory it lands
// carries one and digests otherwise than the memory it replaces: a create,
// an added refuse trigger, or a changed body, description, kind or trigger.
// Removing the refuse, or changing only what the digest leaves out (tags, a
// star, the final newline the files layer adds), is not.
func TestLeavesRefuseTrigger(t *testing.T) {
	refuse := core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`, Mode: core.TriggerModeRefuse}
	warn := core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`}
	base := core.Memory{ID: "01RULE", Kind: core.KindConstraint, Project: "demo", Name: "no-make-install",
		Description: "never make install", Body: "Use make build.\n", Triggers: []core.MemoryTrigger{refuse}}
	with := func(edit func(*core.Memory)) core.Memory {
		m := base
		m.Triggers = append([]core.MemoryTrigger(nil), base.Triggers...)
		edit(&m)
		return m
	}
	for _, tc := range []struct {
		name     string
		mem      core.Memory
		replaced core.Memory
		want     bool
	}{
		{"a create with a refuse trigger", base, core.Memory{}, true},
		{"a create with a warn trigger", with(func(m *core.Memory) { m.Triggers = []core.MemoryTrigger{warn} }), core.Memory{}, false},
		{"a create with no trigger", with(func(m *core.Memory) { m.Triggers = nil }), core.Memory{}, false},
		{"a body change keeping the refuse", with(func(m *core.Memory) { m.Body = "Use make build, always.\n" }), base, true},
		{"a description change keeping the refuse", with(func(m *core.Memory) { m.Description = "no install" }), base, true},
		{"a kind change keeping the refuse", with(func(m *core.Memory) { m.Kind = core.KindGotcha }), base, true},
		{"a pattern change", with(func(m *core.Memory) { m.Triggers[0].Command = `\bmake\s+install\b` }), base, true},
		{"a message added to the refuse", with(func(m *core.Memory) { m.Triggers[0].Message = "run make build" }), base, true},
		{"a refuse added to a warn-only memory", base, with(func(m *core.Memory) { m.Triggers = []core.MemoryTrigger{warn} }), true},
		{"a refuse added to a memory with none", base, with(func(m *core.Memory) { m.Triggers = nil }), true},
		{"the refuse turned to warn", with(func(m *core.Memory) { m.Triggers = []core.MemoryTrigger{warn} }), base, false},
		{"the triggers cleared", with(func(m *core.Memory) { m.Triggers = nil }), base, false},
		{"tags and a star only", with(func(m *core.Memory) { m.Tags, m.Favorite = []string{"x"}, true }), base, false},
		{"the body as given, one final newline short", with(func(m *core.Memory) { m.Body = "Use make build." }), base, false},
		{"rewritten unchanged", base, base, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, screening.LeavesRefuseTrigger(tc.mem, tc.replaced))
		})
	}
}

// Confirm this content stamps the memory owner-confirmed (via page) and safe,
// as it read when its page showed it; a memory that reads otherwise now, one
// in drift quarantine and a note are refused, and nothing is recorded.
func TestConfirmContent(t *testing.T) {
	ctx := context.Background()
	f := newCorpus(t)
	m := f.memory(t, "demo", "no-make-install", core.KindConstraint, "Use make build.\n")
	note := core.Note{ID: mustNoteID(t), Slug: "a-note", Title: "A note", Project: "demo", Body: "text\n",
		Created: time.Now().UTC(), Updated: time.Now().UTC()}
	n, err := f.mgr.WriteNote(ctx, note)
	require.NoError(t, err)
	f.on.Store(true)
	require.NoError(t, f.scr.Sync(ctx))
	via := func() string {
		var v string
		if err := f.db.QueryRow(`SELECT via FROM owner_confirmations WHERE item_id = ?`, m.ID).Scan(&v); err != nil {
			return ""
		}
		return v
	}

	require.ErrorIs(t, f.scr.ConfirmContent(ctx, m.FilePath, "not-the-digest"), screening.ErrContentMoved)
	require.ErrorIs(t, f.scr.ConfirmContent(ctx, m.FilePath, ""), screening.ErrContentMoved, "nothing shown, nothing confirmed")
	require.ErrorIs(t, f.scr.ConfirmContent(ctx, n.FilePath, n.ContentHash), screening.ErrNotCorpus, "an owner confirmation is a memory's")
	require.Empty(t, via(), "a refused confirmation records nothing")

	require.NoError(t, f.scr.ConfirmContent(ctx, m.FilePath, core.MemoryDigest(m)))
	require.Equal(t, screening.ConfirmedViaPage, via())
	rec, _ := f.record(t, m.FilePath)
	require.Equal(t, "safe", rec.ReviewStatus)
	require.Equal(t, "owner", rec.ReviewBy)
	ev := f.events(t, core.EventCorpusConfirmed)
	require.Len(t, ev, 1)
	require.Equal(t, screening.ConfirmedViaPage, ev[0]["via"])

	// Changed outside Seamless: quarantined, and Accept is its way out.
	f.edit(t, m.FilePath, "\nmore\n")
	_, err = f.scr.CheckDrift(ctx)
	require.NoError(t, err)
	cur, err := f.mgr.Store().ReadMemory(m.FilePath)
	require.NoError(t, err)
	require.ErrorIs(t, f.scr.ConfirmContent(ctx, m.FilePath, core.MemoryDigest(cur)), screening.ErrInQuarantine)
}

func mustNoteID(t *testing.T) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	return id
}
