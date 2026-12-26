package console

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// mtTriggerProposal files an add_trigger proposal for m, its reports from
// reportProject. Its payload says mode refuse, as a tampered one might: the
// card shows what the apply writes, warn.
func mtTriggerProposal(t *testing.T, f gtFixture, m core.Memory, reportProject string) store.Proposal {
	t.Helper()
	p, err := store.CreateProposal(f.ctx, f.db, store.ProposalAddTrigger, map[string]any{
		"key": "add_trigger:" + m.ID, "id": m.ID, "project": m.Project, "name": m.Name, "description": m.Description,
		"memory_kind": string(m.Kind),
		"trigger":     map[string]any{"tool": "Bash", "command": `\bmake\s+install\b`, "mode": "refuse"},
		"why":         "catches make install on any host",
		"reports": []any{
			map[string]any{"id": "01M93REPORTNEWAAAAAAAAAAAA", "at": "2026-11-30T12:00:00.000000000Z", "project": reportProject,
				"type": "shell-trap", "text": "shell-trap: ran `make install` on the shared host"},
			map[string]any{"id": "01M93REPORTOLDAAAAAAAAAAAA", "at": "2026-11-20T12:00:00.000000000Z", "project": reportProject,
				"type": "live-state", "attribution": "agent x", "text": "the live daemon was replaced"},
		},
		"report_count": 3.0, "window_days": 30.0, "surfaced": 12.0,
		"commands": []any{
			map[string]any{"command": "make install", "matches": true},
			map[string]any{"command": "make test", "matches": false},
		},
		"model": "example-model",
	})
	require.NoError(t, err)
	return p
}

// The reader shows the memory, linked; the pattern as code with the mode the
// apply writes; the model's line on what it catches; how often the memory was
// named and surfaced; the reports; and each quoted command with whether the
// pattern matches it. The rail files the proposal under Errors & gaps.
func TestMtGardenerReader_AddTriggerCard(t *testing.T) {
	f := gtConsole(t)
	m := gtMemory(t, f, "example-ops", "no-make-install", "Never run `make install` on the shared host.\n", "", time.Now().UTC())
	p := mtTriggerProposal(t, f, m, "example-ops")

	reader := getPeek(t, f.mux, "/console/gardener/"+p.ID+"?reader=1").Body.String()
	require.Contains(t, reader, "Add a tool-time rule to a memory")
	require.Contains(t, reader, `href="/console/memories/`+m.ID+`"`)
	require.Contains(t, reader, `<code class="mono" data-trigger-pattern>\bmake\s&#43;install\b</code>`, "escaped as text")
	require.Contains(t, reader, "Bash commands it matches, mode warn")
	require.NotContains(t, reader, "mode refuse", "the apply writes warn whatever the payload says")
	require.NotContains(t, reader, ">refuse<")
	require.Contains(t, reader, "catches make install on any host")
	require.Contains(t, reader, "Drafted by example-model.")
	require.Contains(t, reader, "Named in 3 mishap reports in the last 30 days; it reached an agent 12 times in that time.")
	require.Contains(t, reader, "2026-11-30 &middot; example-ops &middot; shell-trap: ran `make install` on the shared host")
	require.Contains(t, reader, "2026-11-20 &middot; example-ops &middot; live-state: the live daemon was replaced",
		"a report whose text does not open with its type is led by it")
	require.Contains(t, reader, "make install &middot; matches")
	require.Contains(t, reader, "make test &middot; does not match")
	require.Contains(t, reader, "Agents&#39; mishap reports named this memory 3 times in the last 30 days, though it reached an agent 12 times in that time.")
	require.Contains(t, reader, "Adds the trigger with mode warn")
	require.NotContains(t, reader, "data-confirm=", "undoable: no confirm")

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, page, "1 memory mishap reports keep naming</h2>")
	require.Contains(t, page, `<span class="rv-subject">no-make-install</span><span class="rv-note">3 mishap reports</span>`)
	require.Contains(t, page, ">Add a rule</button>")
	errs := getPeek(t, f.mux, "/console/gardener?group=errors").Body.String()
	require.Contains(t, errs, "1 memory mishap reports keep naming</h2>")
}

// A report from a locked project names it in the payload, so the filtered
// handle hides the proposal, as it hides any payload naming a hidden slug.
func TestMtGardenerReader_AddTriggerHidesBehindALock(t *testing.T) {
	f := gtConsole(t, "example-finance")
	m := gtMemory(t, f, "", "no-make-install", "Never run `make install` on the shared host.\n", "", time.Now().UTC())
	mtTriggerProposal(t, f, m, "example-finance")
	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.NotContains(t, page, "Add a warn trigger")
}

// Applied from the console, the proposal gives the memory its warn trigger
// in the owner's name; with tool-time rules off the apply is refused and the
// proposal waits.
func TestMtGardenerApply_AddTriggerFromTheConsole(t *testing.T) {
	f := gtConsole(t)
	m := gtMemory(t, f, "example-ops", "no-make-install", "Never run `make install` on the shared host.\n", "", time.Now().UTC())
	p := mtTriggerProposal(t, f, m, "example-ops")

	_, err := f.garden.Apply(gardener.WithActor(f.ctx, gardener.ByOwner), p.ID)
	require.ErrorContains(t, err, "tool-time rules are off")

	require.NoError(t, store.SetFeaturesConfig(f.ctx, f.db, config.Features{ToolRules: true}))
	rr := post(f.mux, "/console/gardener/"+p.ID+"/apply")
	require.Less(t, rr.Code, 400, rr.Body.String())
	got, _, err := store.ProposalByID(f.ctx, f.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, got.Status)
	require.Equal(t, gardener.ByOwner, got.ResolvedBy)
	idx, _, err := store.MemoryByID(f.ctx, f.db, m.ID)
	require.NoError(t, err)
	full, err := f.mgr.Store().ReadMemory(idx.FilePath)
	require.NoError(t, err)
	require.Equal(t, []core.MemoryTrigger{{Tool: "Bash", Command: `\bmake\s+install\b`, Mode: "warn",
		Message: "catches make install on any host"}}, full.Triggers, "the card's why is the trigger's message")

	recent := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, recent, "Add a warn trigger", "the decision history names it")
}

// The one-line summary and the why sentence, with and without the evidence.
func TestMtRowSummaryAndWhy_AddTrigger(t *testing.T) {
	v := &addTriggerView{Name: "no-make-install", ReportCount: 1, WindowDays: 1}
	title, detail := rowSummary(store.ProposalAddTrigger, proposalCard{AddTrigger: v})
	require.Equal(t, "Add a warn trigger", title)
	require.Equal(t, "no-make-install · global · 1 mishap report", detail)
	require.Equal(t, "Agents' mishap reports named this memory 1 time in the last 1 day.",
		proposalWhy(store.ProposalAddTrigger, map[string]any{}, proposalCard{AddTrigger: v}))
	require.Equal(t, "Agents' mishap reports keep naming this memory.",
		proposalWhy(store.ProposalAddTrigger, map[string]any{}, proposalCard{}))
	require.Equal(t, "added a trigger to memory no-make-install",
		eventSummary(core.Event{Kind: core.EventMemoryWritten, Payload: map[string]any{"name": "no-make-install", "trigger_added": true}}))
	require.Equal(t, "removed a trigger from memory no-make-install",
		eventSummary(core.Event{Kind: core.EventMemoryWritten, Payload: map[string]any{
			"name": "no-make-install", "trigger_removed": true, "restored": store.ProposalAddTrigger}}),
		"the undo's write is no restore of a retired memory")
	require.Equal(t, "proposed adding a trigger to a memory",
		gardenerSummary(map[string]any{"action": "propose", "kind": store.ProposalAddTrigger}))
}
