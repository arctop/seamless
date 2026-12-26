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

// An add_trigger proposal end to end: one that was waiting when the pass that
// raised them went, applied by the owner, puts its trigger on the memory, and
// the PreToolUse hook then shows the memory, with the proposal's why as the
// trigger's message, beside a Bash command the pattern matches, and stays quiet
// for one it does not.
func TestPreToolUse_AGardenerTriggerWarns(t *testing.T) {
	e := newToolRulesEnv(t, true)
	ctx := context.Background()
	m := e.remember(lkOps, core.KindGotcha, "no-make-install")
	p, err := store.CreateProposal(ctx, e.db, store.ProposalAddTrigger, map[string]any{
		"key": "add_trigger:" + m.ID, "id": m.ID, "project": lkOps, "name": m.Name,
		"trigger": map[string]any{"tool": "Bash", "command": `\bmake\s+install\b`, "mode": "warn"},
		"why":     "make install replaces the live daemon: run make build.",
		"reports": []any{map[string]any{"id": "01M93REPORTNEWAAAAAAAAAAAA", "at": core.FormatTime(time.Now().UTC().Add(-time.Hour)),
			"project": lkOps, "type": "shell-trap", "text": "shell-trap: ran `make install` on the shared host"}},
		"report_count": 3, "window_days": 30, "surfaced": 0, "model": "example-model",
	})
	require.NoError(t, err)

	g := gardener.New(e.db, e.mgr, nil, nil, events.NewRecorder(e.db),
		gardener.Config{Features: config.Features{ToolRules: true}}, slog.Default())
	_, err = g.Apply(gardener.WithActor(ctx, gardener.ByOwner), p.ID)
	require.NoError(t, err)

	out := decision(t, e.bash("", "ops-1", "/work/ops", "sudo make install"))
	require.Equal(t, "<seam-rule>This Bash command matched no-make-install (gotcha): make install replaces the live daemon: run make build."+
		" -- memory_read name=no-make-install</seam-rule>"+
		"\nIf the command ran, check its result against the rule above before you go on; if it was blocked, rewrite it with the rule in mind.", out.AdditionalContext)
	require.Empty(t, out.PermissionDecision, "a gardener trigger warns, never refuses")
	require.Equal(t, toolRulesAck, e.bash("", "ops-1", "/work/ops", "make test"))
}
