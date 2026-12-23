package console

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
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
// data-kept line and chip and its prompt for an agent, the Home welcome
// card's opt-in, a memory's triggers and match count on its page while the
// feature is on, and the rule.matched sentence.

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

// The end of the getting-started path offers it unchecked while it is off; ticked, it turns on
// through the same record as Settings -> Features.
func TestToolRules_WelcomeCardOptIn(t *testing.T) {
	f := newHeldConsole(t, config.Features{}, "basic")
	page := getPeek(t, f.mux, "/console/").Body.String()
	require.Contains(t, page, `data-welcome-optin="tool_rules"`)
	box := regexpFind(t, page, `<input type="checkbox" name="feature_tool_rules" value="1"[^>]*>`)
	require.NotContains(t, box, "checked")
	require.Contains(t, page, "It needs a hook too: Settings, Features has the prompt that adds it.")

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

// A trigger's message is named on the memory's page, in its chip's title:
// the line the agent is shown in place of the description. A trigger without
// one keeps the title it had.
func TestToolRules_MemoryPageNamesATriggersMessage(t *testing.T) {
	f := newHeldConsole(t, config.Features{ToolRules: true}, "advanced")
	m := writeTriggered(t, f, "no-make-install",
		core.MemoryTrigger{Tool: "Bash", Command: `make\s+install`, Message: "make install replaces the live daemon: run <make build>"},
		core.MemoryTrigger{Tool: "Bash", Command: `make\s+check`})
	page := getPeek(t, f.mux, "/console/memories/"+m.ID).Body.String()
	require.Equal(t, 1, strings.Count(page, "data-trigger-message"))
	require.Contains(t, page, `shows the agent this line (warn), or is refused (refuse, on a memory the owner confirmed): `+
		`make install replaces the live daemon: run &lt;make build&gt;"`, "escaped in the attribute")
	require.Contains(t, page, `title="Tool-time rule: a Bash command this pattern matches shows the agent this memory (warn)`)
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

// featurePromptOf is the tool rules row's prompt as the page draws it: whether
// it is open, and the text its Copy button copies. ok is false when the page
// draws none.
func featurePromptOf(t *testing.T, page string) (open bool, copied string, ok bool) {
	t.Helper()
	m := regexp.MustCompile(`(?s)<details class="feature-prompt"( open)?>.*?data-copy="([^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		return false, "", false
	}
	return m[1] != "", html.UnescapeString(m[2]), true
}

// Flipping the switch lands on the row with the prompt open: the one that
// adds Claude Code's hook while the feature is on, the one that removes it
// while it is off. Another switch's save lands on the section as before.
func TestToolRules_SwitchOpensThePromptForAnAgent(t *testing.T) {
	f := newHeldConsole(t, config.Features{}, "advanced")
	page := getPeek(t, f.mux, "/console/settings?s=features").Body.String()
	_, _, drawn := featurePromptOf(t, page)
	require.False(t, drawn, "off and never switched: no prompt")
	require.Contains(t, page, `id="feature-tool_rules"`)
	require.Contains(t, page, "does not follow it by itself: copy the prompt below into an agent.",
		"the row's own toast note")

	land := func(body string) string {
		t.Helper()
		rr := postForm(f.mux, "/console/settings/features", body)
		require.Equal(t, http.StatusSeeOther, rr.Code)
		return rr.Header().Get("Location")
	}

	loc := land("feature_tool_rules=1")
	u, err := url.Parse(loc)
	require.NoError(t, err)
	require.Equal(t, "/console/settings", u.Path)
	require.Equal(t, "features", u.Query().Get("s"))
	require.Equal(t, "tool_rules", u.Query().Get("switched"))
	require.Contains(t, u.Query().Get("notice"), "Tool-time rules on")
	require.Equal(t, "feature-tool_rules", u.Fragment)
	open, copied, drawn := featurePromptOf(t, getPeek(t, f.mux, loc).Body.String())
	require.True(t, drawn)
	require.True(t, open)
	require.Equal(t, toolRulesAddPrompt, copied)

	// Still on, another switch's save: no switched, so the prompt is folded.
	loc = land("feature_tool_rules=1&feature_diary=1")
	require.Equal(t, "/console/settings?s=features&notice="+url.QueryEscape(
		"Optional features saved: Diary, Tool-time rules on. Agents pick the change up on their next session.")+"#features", loc)
	open, copied, drawn = featurePromptOf(t, getPeek(t, f.mux, loc).Body.String())
	require.True(t, drawn, "on: the prompt stays, for a computer set up later")
	require.False(t, open)
	require.Equal(t, toolRulesAddPrompt, copied)

	loc = land("feature_diary=1")
	require.Contains(t, loc, "switched=tool_rules")
	open, copied, drawn = featurePromptOf(t, getPeek(t, f.mux, loc).Body.String())
	require.True(t, drawn)
	require.True(t, open)
	require.Equal(t, toolRulesRemovePrompt, copied)

	// Off, and not just switched: nothing left to say; doctor tells.
	_, _, drawn = featurePromptOf(t, getPeek(t, f.mux, "/console/settings?s=features").Body.String())
	require.False(t, drawn)

	// The prompt is page state: the JSON is the same either way.
	plain := getPeekJSON(t, f.mux, "/console/settings?s=features")
	require.Equal(t, plain, getPeekJSON(t, f.mux, "/console/settings?s=features&switched=tool_rules"))
	require.NotContains(t, plain, "seam hook pre-tool-use")
}

// A reset that changes the effective state opens the prompt too.
func TestToolRules_ResetThatSwitchesOpensThePrompt(t *testing.T) {
	f := newHeldConsole(t, config.Features{ToolRules: true}, "advanced")
	require.NoError(t, store.SetFeaturesConfig(context.Background(), f.db, config.Features{}))
	rr := postForm(f.mux, "/console/settings/features/reset", "")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	loc := rr.Header().Get("Location")
	require.Contains(t, loc, "switched=tool_rules")
	open, copied, drawn := featurePromptOf(t, getPeek(t, f.mux, loc).Body.String())
	require.True(t, drawn)
	require.True(t, open)
	require.Equal(t, toolRulesAddPrompt, copied)

	// No override left: a second reset changes nothing and lands on the section.
	rr = postForm(f.mux, "/console/settings/features/reset", "")
	require.NotContains(t, rr.Header().Get("Location"), "switched=")
}

func TestToolRules_SwitchedParamIsChecked(t *testing.T) {
	f := newHeldConsole(t, config.Features{}, "advanced")
	rr := getPeek(t, f.mux, "/console/settings?s=features&switched=nope")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "tool_rules")
	rr = getPeek(t, f.mux, "/console/settings?s=features&switched=tool_rules&switched=tool_rules")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	// Any feature's key is a valid value; only a prompted one draws a prompt.
	rr = getPeek(t, f.mux, "/console/settings?s=features&switched=diary")
	require.Equal(t, http.StatusOK, rr.Code)
	_, _, drawn := featurePromptOf(t, rr.Body.String())
	require.False(t, drawn)
}

// The prompts stay generic, work from doctor's rows, and never have an agent
// run sudo: the managed settings are an administrator's.
func TestToolRules_PromptsAreGenericAndNeverRunSudo(t *testing.T) {
	for _, p := range []string{toolRulesAddPrompt, toolRulesRemovePrompt} {
		require.Contains(t, p, "seamlessd doctor")
		require.Contains(t, p, "seamlessd install-hooks --client claude --mcp=false --skills=false")
		require.Contains(t, p, "Do not run sudo yourself.")
		require.Contains(t, p, "PreToolUse on Bash and Monitor, ")
		require.Contains(t, p, "need a restart")
		require.NotContains(t, p, "/opt/")
		require.NotContains(t, p, "ops-kit")
	}
	require.Contains(t, toolRulesAddPrompt, "Please add it on this computer")
	require.Contains(t, toolRulesRemovePrompt, "Please remove it on this computer")
}
