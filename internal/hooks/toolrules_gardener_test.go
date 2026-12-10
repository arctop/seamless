package hooks

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// triggerChat drafts one pattern, as the gardener's chat model would.
type triggerChat struct{ out string }

func (c triggerChat) Model() string { return "fake-chat" }
func (c triggerChat) Complete(context.Context, string, string) (string, error) {
	return c.out, nil
}

// The mishap-trigger pass end to end: a memory three mishap reports named
// gets a warn trigger proposed; once the owner applies it, the PreToolUse hook
// shows the memory, with the proposal's why as the trigger's message, beside a
// Bash command the pattern matches, and stays quiet for one it does not.
func TestPreToolUse_AGardenerTriggerWarns(t *testing.T) {
	e := newToolRulesEnv(t, true)
	ctx := context.Background()
	m := e.remember(lkOps, core.KindGotcha, "no-make-install")
	rec := events.NewRecorder(e.db)
	for i := range 3 {
		_, err := rec.Record(ctx, core.Event{Kind: core.EventAgentMishap, TS: time.Now().UTC().Add(-time.Duration(i+1) * time.Hour),
			ProjectSlug: lkOps, Payload: map[string]any{
				"description": "shell-trap: ran `make install` on the shared host", "type": "shell-trap",
				"item_ids": []string{m.ID},
			}})
		require.NoError(t, err)
	}

	g := gardener.New(e.db, e.mgr, nil, triggerChat{out: `{"pattern": "\\bmake\\s+install\\b", "why": "make install replaces the live daemon: run make build."}`}, rec,
		gardener.Config{TriggerMishaps: 3, TriggerMishapDays: 30, Features: config.Features{ToolRules: true}}, slog.Default())
	res, err := g.Propose(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.Triggers)
	ps, err := store.PendingProposals(ctx, e.db, store.ProposalAddTrigger)
	require.NoError(t, err)
	require.Len(t, ps, 1)
	_, err = g.Apply(gardener.WithActor(ctx, gardener.ByOwner), ps[0].ID)
	require.NoError(t, err)

	out := decision(t, e.bash("", "ops-1", "/work/ops", "sudo make install"))
	require.Equal(t, "<seam-rule>This Bash command matched no-make-install (gotcha): make install replaces the live daemon: run make build."+
		" -- memory_read name=no-make-install</seam-rule>"+
		"\nIf the command ran, check its result against the rule above before you go on; if it was blocked, rewrite it with the rule in mind.", out.AdditionalContext)
	require.Empty(t, out.PermissionDecision, "a gardener trigger warns, never refuses")
	require.Equal(t, toolRulesAck, e.bash("", "ops-1", "/work/ops", "make test"))
}
