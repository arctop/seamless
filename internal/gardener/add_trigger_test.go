package gardener

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The add_trigger proposal (add_trigger.go): apply, undo and moot, over a
// proposal as a release that still drafted them filed it. Nothing raises one
// now, so the payload is written out here.

const (
	mtOps = "example-ops"     // open
	mtFin = "example-finance" // confidential
)

// mtPattern is the pattern the filed proposals carry.
const mtPattern = `\bmake\s+install\b`

// mtEnv is a gardener over a throwaway store with tool-time rules on, and a
// clock that moves only when a test moves it.
type mtEnv struct {
	ctx context.Context
	g   *Service
	db  *sql.DB
	mgr *files.Manager
	rec *events.Recorder
	now time.Time
}

func newMtEnv(t *testing.T) *mtEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.OpenFresh(t, filepath.Join(dir, "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mgr, err := files.NewManager(dir, db, slog.Default())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	isolate(t, db, mtOps, core.IsolationOpen)
	isolate(t, db, mtFin, core.IsolationConfidential)
	e := &mtEnv{ctx: context.Background(), db: db, mgr: mgr, rec: events.NewRecorder(db),
		now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	e.g = New(db, mgr, nil, nil, e.rec, Config{Features: config.Features{ToolRules: true}}, slog.Default())
	e.g.now = func() time.Time { return e.now }
	return e
}

func (e *mtEnv) days(n int) time.Time { return e.now.Add(-time.Duration(n) * 24 * time.Hour) }

// memory writes a memory about make install; mods adjust it first.
func (e *mtEnv) memory(t *testing.T, project, name string, mods ...func(*core.Memory)) core.Memory {
	t.Helper()
	at := e.days(60)
	m := core.Memory{
		ID: mustID(t), Kind: core.KindGotcha, Name: name, Description: "never run make install on the shared host",
		Project: project, Body: "The shared host's `make install` overwrites the live daemon.\n",
		Created: at, Updated: at, ValidFrom: at,
	}
	for _, mod := range mods {
		mod(&m)
	}
	w, err := e.mgr.WriteMemory(e.ctx, m)
	require.NoError(t, err)
	return w
}

// mishap records one agent.mishap report from project at at, naming ids, its
// type and attribution read off its prefix as session_end's ingestion does.
func (e *mtEnv) mishap(t *testing.T, project string, at time.Time, text string, ids ...string) string {
	t.Helper()
	payload := map[string]any{"description": text, "item_ids": ids}
	if typ, attribution, _ := core.ParseMishapEntry(text); typ != "" {
		payload["type"] = string(typ)
		if attribution != "" {
			payload["attribution"] = attribution
		}
	}
	id, err := e.rec.Record(e.ctx, core.Event{Kind: core.EventAgentMishap, TS: at, SessionID: mustID(t),
		ProjectSlug: project, Payload: payload})
	require.NoError(t, err)
	return id
}

// reports records n reports from project naming m, the newest a day ago.
func (e *mtEnv) reports(t *testing.T, project string, n int, m core.Memory) {
	t.Helper()
	for i := range n {
		e.mishap(t, project, e.days(1+i), "shell-trap: ran `make install` on the shared host again", m.ID)
	}
}

// read is the memory as its file holds it.
func (e *mtEnv) read(t *testing.T, id string) core.Memory {
	t.Helper()
	idx, ok, err := store.MemoryByID(e.ctx, e.db, id)
	require.NoError(t, err)
	require.True(t, ok)
	full, err := e.mgr.Store().ReadMemory(idx.FilePath)
	require.NoError(t, err)
	return full
}

// filed is a pending add_trigger proposal for m, as the pass that raised them
// filed it: the drafted trigger and its why, the evidence, the quoted commands
// and the model that drafted. extra adds payload keys.
func (e *mtEnv) filed(t *testing.T, m core.Memory, extra map[string]any) store.Proposal {
	t.Helper()
	payload := map[string]any{
		"key": "add_trigger:" + m.ID, "id": m.ID, "project": m.Project, "name": m.Name, "description": m.Description,
		"memory_kind": string(m.Kind),
		"trigger":     map[string]any{"tool": core.TriggerToolBash, "command": mtPattern, "mode": core.TriggerModeWarn},
		"why":         "catches make install",
		"reports": []any{map[string]any{"id": mustID(t), "at": core.FormatTime(e.days(1)), "project": mtOps,
			"type": "shell-trap", "text": "shell-trap: ran `make install` on the shared host again"}},
		"report_count": 3, "window_days": 30, "surfaced": 2, "model": "example-model",
		"commands": []any{map[string]any{"command": "make install", "matches": true}},
	}
	for k, v := range extra {
		payload[k] = v
	}
	_, err := store.CreateProposal(e.ctx, e.db, store.ProposalAddTrigger, payload)
	require.NoError(t, err)
	ps, err := store.PendingProposals(e.ctx, e.db, store.ProposalAddTrigger)
	require.NoError(t, err)
	require.Len(t, ps, 1)
	return ps[0]
}

// Applying writes the trigger as warn -- whatever the payload says -- and the
// index mirrors it, so the matcher has it.
func TestAddTrigger_ApplyWritesAWarnTrigger(t *testing.T) {
	for _, tamper := range []bool{false, true} {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.filed(t, m, nil)
		if tamper {
			_, err := e.db.ExecContext(e.ctx, `UPDATE gardener_proposals SET payload = json_set(payload, '$.trigger.mode', 'refuse') WHERE id = ?`, p.ID)
			require.NoError(t, err)
		}
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		require.Equal(t, "applied", res["status"])
		require.Equal(t, mtOps+"/no-make-install", res["memory"])
		require.Equal(t, map[string]any{"tool": "Bash", "command": mtPattern, "mode": "warn",
			"message": "catches make install"}, res["trigger"], "the why is the trigger's message")
		_, lapsed := res["confirmation_lapsed"]
		require.False(t, lapsed, "nothing was confirmed")

		full := e.read(t, m.ID)
		require.Equal(t, []core.MemoryTrigger{{Tool: "Bash", Command: mtPattern, Mode: "warn", Message: "catches make install"}},
			full.Triggers)
		require.Equal(t, m.Body, full.Body, "the body is untouched")
		rows, err := store.MemoryTriggerRows(e.ctx, e.db, m.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "warn", rows[0].Mode)
		require.Equal(t, "catches make install", rows[0].Message)
		require.Empty(t, rows[0].Problem)
		active, err := store.ActiveTriggersForScopes(e.ctx, e.db, []string{mtOps})
		require.NoError(t, err)
		require.Len(t, active, 1)
		require.Equal(t, m.ID, active[0].MemoryID)
	}
}

// With tool-time rules off, an apply is refused and the proposal stays
// pending, to apply once they are on.
func TestAddTrigger_ApplyWhileOffStaysPending(t *testing.T) {
	e := newMtEnv(t)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.filed(t, m, nil)
	require.NoError(t, store.SetFeaturesConfig(e.ctx, e.db, config.Features{ToolRules: false}))

	_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.ErrorContains(t, err, "tool-time rules are off; turn them on in Settings to apply this")
	got, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, got.Status)
	require.Empty(t, e.read(t, m.ID).Triggers)

	require.NoError(t, store.ClearFeaturesConfig(e.ctx, e.db))
	_, err = e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
}

// A memory that gained a trigger by another route since makes the proposal
// moot: the apply settles it as dismissed, and so does the upkeep.
func TestAddTrigger_AMemoryThatGainedATriggerSettlesIt(t *testing.T) {
	gain := func(t *testing.T, e *mtEnv, m core.Memory) {
		t.Helper()
		full := e.read(t, m.ID)
		full.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make\s+deploy`}}
		_, err := e.mgr.WriteMemory(e.ctx, full)
		require.NoError(t, err)
	}
	t.Run("at the apply", func(t *testing.T) {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.filed(t, m, nil)
		gain(t, e, m)
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalDismissed, res["status"])
		require.Equal(t, "memory "+mtOps+"/no-make-install has a trigger now -- nothing left to apply", res["settled"])
		require.Equal(t, []core.MemoryTrigger{{Tool: "Bash", Command: `make\s+deploy`}}, e.read(t, m.ID).Triggers,
			"the trigger written by the other route stands alone")
	})
	t.Run("inside the apply's own write", func(t *testing.T) {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.filed(t, m, nil)
		// The mirror says nothing yet (a hand edit the watcher has not
		// indexed): the check under the lock reads the file.
		full := e.read(t, m.ID)
		full.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make\s+deploy`}}
		_, err := e.mgr.Store().WriteMemory(full)
		require.NoError(t, err)
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalDismissed, res["status"])
	})
	t.Run("by the upkeep", func(t *testing.T) {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.filed(t, m, nil)
		gain(t, e, m)
		e.g.settleMootProposals(WithActor(e.ctx, ByGardener))
		got, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalDismissed, got.Status)
		require.Equal(t, "memory "+mtOps+"/no-make-install has a trigger now", got.Result["settled"])
	})
}

// Undo removes exactly the trigger the apply added, keeping any other.
func TestAddTrigger_UndoRemovesExactlyThatTrigger(t *testing.T) {
	e := newMtEnv(t)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.filed(t, m, nil)
	_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)

	full := e.read(t, m.ID)
	other := core.MemoryTrigger{Tool: core.TriggerToolBash, Command: `make\s+deploy`, Mode: core.TriggerModeRefuse}
	full.Triggers = append(full.Triggers, other)
	_, err = e.mgr.WriteMemory(e.ctx, full)
	require.NoError(t, err)

	require.NoError(t, e.g.Undo(WithActor(e.ctx, ByOwner), p.ID))
	require.Equal(t, []core.MemoryTrigger{other}, e.read(t, m.ID).Triggers)
	got, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, got.Status)

	// Back in the queue, it is moot now: the memory carries a trigger (the
	// other one), so applying it again settles it rather than adding a second.
	res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalDismissed, res["status"])
	require.Equal(t, []core.MemoryTrigger{other}, e.read(t, m.ID).Triggers)
}

// Undo after the trigger is gone, or changed, by another route refuses, as
// every inverse does once the world moved on: the memory is left as it is and
// the proposal stays applied.
func TestAddTrigger_UndoAfterTheTriggerIsGone(t *testing.T) {
	e := newMtEnv(t)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.filed(t, m, nil)
	_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
	full := e.read(t, m.ID)
	files.ClearTriggers(&full)
	_, err = e.mgr.WriteMemory(e.ctx, full)
	require.NoError(t, err)
	before := e.read(t, m.ID)

	err = e.g.Undo(WithActor(e.ctx, ByOwner), p.ID)
	require.ErrorContains(t, err, "memory example-ops/no-make-install no longer carries the trigger this proposal added")
	require.Equal(t, before, e.read(t, m.ID), "nothing written")
	got, ok, err := store.ProposalByID(e.ctx, e.db, p.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, store.ProposalApplied, got.Status, "the proposal stays applied")

	// A trigger the owner changed since (here to refuse) is theirs: the undo
	// refuses the same way and leaves it.
	e2 := newMtEnv(t)
	m2 := e2.memory(t, mtOps, "no-make-install")
	p2 := e2.filed(t, m2, nil)
	_, err = e2.g.Apply(WithActor(e2.ctx, ByOwner), p2.ID)
	require.NoError(t, err)
	full2 := e2.read(t, m2.ID)
	require.Len(t, full2.Triggers, 1)
	full2.Triggers[0].Mode = core.TriggerModeRefuse
	_, err = e2.mgr.WriteMemory(e2.ctx, full2)
	require.NoError(t, err)
	require.ErrorContains(t, e2.g.Undo(WithActor(e2.ctx, ByOwner), p2.ID), "no longer carries the trigger")
	require.Equal(t, core.TriggerModeRefuse, e2.read(t, m2.ID).Triggers[0].Mode)
}

// The owner's apply and undo carry a confirmation the memory read as over to
// the memory they write; an agent's apply lets it lapse, and says so.
func TestAddTrigger_TheOwnersApplyCarriesAConfirmation(t *testing.T) {
	confirm := func(t *testing.T, e *mtEnv, m core.Memory) {
		t.Helper()
		require.NoError(t, store.UpsertOwnerConfirmation(e.ctx, e.db, m.ID, core.MemoryDigest(e.read(t, m.ID)),
			store.ConfirmedViaRelease, e.now))
	}
	stamped := func(t *testing.T, e *mtEnv, m core.Memory) (digest, via string) {
		t.Helper()
		require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT digest, via FROM owner_confirmations WHERE item_id = ?`, m.ID).
			Scan(&digest, &via))
		return digest, via
	}

	t.Run("the owner", func(t *testing.T) {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		confirm(t, e, m)
		p := e.filed(t, m, nil)
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		require.Equal(t, true, res["confirmation_carried"])
		digest, via := stamped(t, e, m)
		require.Equal(t, store.ConfirmedViaGardener, via)
		require.True(t, core.MemoryDigestMatches(e.read(t, m.ID), digest), "the memory with its trigger reads as confirmed")

		require.NoError(t, e.g.Undo(WithActor(e.ctx, ByOwner), p.ID))
		digest, _ = stamped(t, e, m)
		require.True(t, core.MemoryDigestMatches(e.read(t, m.ID), digest), "and so does the memory without it")
	})

	t.Run("an agent", func(t *testing.T) {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		confirm(t, e, m)
		p := e.filed(t, m, nil)
		res, err := e.g.Apply(WithActor(e.ctx, AgentActor("cc/fixer")), p.ID)
		require.NoError(t, err)
		require.Equal(t, true, res["confirmation_lapsed"])
		digest, via := stamped(t, e, m)
		require.Equal(t, store.ConfirmedViaRelease, via, "untouched")
		require.False(t, core.MemoryDigestMatches(e.read(t, m.ID), digest), "the change lapses it")
	})

	t.Run("a confirmation that had already lapsed", func(t *testing.T) {
		e := newMtEnv(t)
		m := e.memory(t, mtOps, "no-make-install")
		confirm(t, e, m)
		full := e.read(t, m.ID)
		full.Body += "An agent's later line.\n"
		_, err := e.mgr.WriteMemory(e.ctx, full)
		require.NoError(t, err)
		p := e.filed(t, m, nil)
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		_, carried := res["confirmation_carried"]
		require.False(t, carried, "an apply never confirms content the owner did not")
		_, via := stamped(t, e, m)
		require.Equal(t, store.ConfirmedViaRelease, via)
	})
}

// The stamps a proposal recorded from its reports' sessions are written onto
// the memory with the trigger: the pattern is made of those sessions' words.
func TestAddTrigger_ApplyWritesTheReportsStamps(t *testing.T) {
	e := newMtEnv(t)
	isolate(t, e.db, "example-legal", core.IsolationConfidential)
	m := e.memory(t, mtOps, "no-make-install")
	home := mustID(t)
	require.NoError(t, store.CreateSession(e.ctx, e.db, core.Session{
		ID: home, Name: "cc/mt-home", ProjectSlug: "example-legal", Status: core.SessionActive,
		CreatedAt: e.now, UpdatedAt: e.now,
	}))
	legal := core.Stamp{Project: "example-legal", Via: core.StampViaSession, Ref: home}
	p := e.filed(t, m, map[string]any{payloadStampsKey: []core.Stamp{legal}})
	_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
	require.Equal(t, []core.Stamp{legal}, e.read(t, m.ID).MayContain)
}

// A proposal's why becomes the trigger's message as one valid line: its
// first line, control characters read as spaces, cut to the bound. A draft's
// why already fits; a payload from before messages, or one edited by hand,
// may not.
func TestAddTrigger_TriggerMessage(t *testing.T) {
	for why, want := range map[string]string{
		"":                                       "",
		"Piping it hides the exit: run it bare.": "Piping it hides the exit: run it bare.",
		"first line\nsecond line":                "first line",
		"  spaced \t out\x07bell  ":              "spaced out bell",
		"caf\xe9 au lait":                        "caf au lait",
	} {
		got := triggerMessage(why)
		require.Equal(t, want, got, "%q", why)
	}
	long := triggerMessage(strings.Repeat("word ", 60))
	require.LessOrEqual(t, len(long), core.MaxTriggerMessageBytes)
	require.True(t, strings.HasSuffix(long, core.Ellipsis))
	for _, msg := range []string{long, triggerMessage("a\x00b\x1bc")} {
		_, err := core.ValidateTrigger(0, core.MemoryTrigger{Tool: core.TriggerToolBash, Command: "x", Message: msg})
		require.NoError(t, err, "%q", msg)
	}

	// The apply cuts an old payload's longer why the same way.
	e := newMtEnv(t)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.filed(t, m, nil)
	_, err := e.db.ExecContext(e.ctx, `UPDATE gardener_proposals SET payload = json_set(payload, '$.why', ?) WHERE id = ?`,
		strings.Repeat("w", 300), p.ID)
	require.NoError(t, err)
	_, err = e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
	got := e.read(t, m.ID).Triggers
	require.Len(t, got, 1)
	require.LessOrEqual(t, len(got[0].Message), core.MaxTriggerMessageBytes)
	rows, err := store.MemoryTriggerRows(e.ctx, e.db, m.ID)
	require.NoError(t, err)
	require.Empty(t, rows[0].Problem, "the index applies it")
}
