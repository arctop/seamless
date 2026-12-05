package console

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// Tool-time rules in the console (toolrules.go): the Settings row's icon,
// data-kept line and chip, the Home welcome card's opt-in, a memory's
// triggers and match count on its page while the feature is on, and the
// rule.matched sentence.

func writeTriggered(t *testing.T, f heldFixture, name string, triggers ...core.MemoryTrigger) core.Memory {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	m, err := f.mgr.WriteMemory(context.Background(), core.Memory{ID: id, Kind: core.KindConstraint, Name: name,
		Description: "never make install here", Project: "app", Body: "Use make build.\n",
		Created: now, Updated: now, ValidFrom: now, Triggers: triggers})
	require.NoError(t, err)
	return m
}

func TestToolRules_SettingsRowCountsTheTriggers(t *testing.T) {
	f := newHeldConsole(t, config.Features{}, "advanced")
	ctx := context.Background()
	row := func() featureCard {
		t.Helper()
		for _, c := range f.cs.toolRulesKept(ctx, featureCards(config.Features{}, navCounts{})) {
			if c.Key == string(features.ToolRules) {
				return c
			}
		}
		require.FailNow(t, "no tool rules row")
		return featureCard{}
	}
	c := row()
	require.Equal(t, "terminal", c.Icon)
	require.Equal(t, "No triggers yet.", c.DataKept)
	require.Empty(t, c.Kept, "no chip without data")

	writeTriggered(t, f, "no-make-install",
		core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`, Mode: "refuse"},
		core.MemoryTrigger{Tool: "Bash", Command: `make\s+deploy`})
	c = row()
	require.Equal(t, "Data kept: 2 triggers on 1 memory; turning this off deletes none of them.", c.DataKept)
	require.Equal(t, "2 triggers kept", c.Kept)
	require.Contains(t, c.Hint, c.DataKept, "the hint says what stays")

	page := getPeek(t, f.mux, "/console/settings?s=features").Body.String()
	require.Contains(t, page, "2 triggers kept")
	require.Contains(t, page, "Tool-time rules")
}

// The welcome card offers it unchecked while it is off; ticked, it turns on
// through the same record as Settings -> Features.
func TestToolRules_WelcomeCardOptIn(t *testing.T) {
	f := newHeldConsole(t, config.Features{}, "basic")
	page := getPeek(t, f.mux, "/console/").Body.String()
	require.Contains(t, page, `data-welcome-optin="tool_rules"`)
	box := regexpFind(t, page, `<input type="checkbox" name="feature_tool_rules" value="1"[^>]*>`)
	require.NotContains(t, box, "checked")
	require.Contains(t, page, "seamlessd install-hooks</span> adds its hook")

	rr := postForm(f.mux, "/console/settings/level", "level=standard&return=/console/&feature_tool_rules=1")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	eff, _, err := store.FeaturesConfig(context.Background(), f.db, config.Features{})
	require.NoError(t, err)
	require.True(t, eff.ToolRules)
	require.False(t, eff.Screening, "only the ticked box")
}

// A memory's page shows its triggers and, once one matched, how many times --
// only while the feature is on.
func TestToolRules_MemoryPageShowsTriggersAndMatches(t *testing.T) {
	f := newHeldConsole(t, config.Features{}, "advanced")
	m := writeTriggered(t, f, "no-make-install",
		core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`, Mode: "refuse"},
		core.MemoryTrigger{Tool: "Bash", Command: `(unclosed`})
	for range 2 {
		_, err := f.cs.cfg.Events.Record(context.Background(), core.Event{Kind: core.EventRuleMatched, ItemID: m.ID,
			ProjectSlug: "app", Payload: map[string]any{"item_ids": []string{m.ID}, "tool": "bash", "mode": "refuse", "outcome": "warned"}})
		require.NoError(t, err)
	}
	path := "/console/memories/" + m.ID

	off := getPeek(t, f.mux, path).Body.String()
	require.NotContains(t, off, "data-trigger")
	require.NotContains(t, off, "data-rule-matches")

	require.NoError(t, store.SetFeaturesConfig(context.Background(), f.db, config.Features{ToolRules: true}))
	on := getPeek(t, f.mux, path).Body.String()
	require.Contains(t, on, `Bash: make\s&#43;install (refuse)`, "html/template escapes the +")
	require.Contains(t, on, "data-trigger-skipped")
	require.Contains(t, on, "trigger 2: skipped")
	require.Contains(t, on, "matched 2 times")
}

func TestToolRules_RuleMatchedSentence(t *testing.T) {
	for want, p := range map[string]map[string]any{
		"rule warned at a bash command":                    {"tool": "bash", "mode": "warn", "outcome": "warned"},
		"unconfirmed refuse rule warned at a bash command": {"tool": "bash", "mode": "refuse", "outcome": "warned"},
		"rule refused a bash command":                      {"tool": "bash", "mode": "refuse", "outcome": "refused"},
	} {
		require.Equal(t, want, eventSummary(core.Event{Kind: core.EventRuleMatched, Payload: p}))
	}
	require.Equal(t, "Rule matched", evtLabel(string(core.EventRuleMatched)))
	require.Equal(t, sevInject, evtSev(string(core.EventRuleMatched)))
	require.Equal(t, "inject", volCategory(string(core.EventRuleMatched)))
	require.Equal(t, "inject", ptlClass(string(core.EventRuleMatched), false))
	kind, _, ok := eventSubjectRef(core.Event{Kind: core.EventRuleMatched, ItemID: "01M"})
	require.True(t, ok)
	require.Equal(t, subjectMemory, kind)
	require.True(t, strings.Contains(string(interactionsJS), "'rule.matched'"), "the live feed mirrors it")
}
