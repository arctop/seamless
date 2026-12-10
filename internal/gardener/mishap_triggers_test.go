package gardener

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The mishap-trigger pass (mishap_triggers.go): a memory agents' mishap
// reports keep naming, with no trigger of its own, gets one warn trigger
// proposed, its pattern drafted by the chat model.

const (
	mtOps = "example-ops"     // open
	mtFin = "example-finance" // confidential
)

// countingChat answers each completion with the next of outs (the last
// repeats) or err, and counts the calls and keeps the prompts.
type countingChat struct {
	mu      sync.Mutex
	outs    []string
	err     error
	calls   int
	prompts []string
}

func (c *countingChat) Model() string { return "fake-chat" }

func (c *countingChat) Complete(_ context.Context, _, user string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.prompts = append(c.prompts, user)
	if c.err != nil {
		return "", c.err
	}
	if len(c.outs) == 0 {
		return "", nil
	}
	out := c.outs[0]
	if len(c.outs) > 1 {
		c.outs = c.outs[1:]
	}
	return out, nil
}

func (c *countingChat) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// draftJSON is a completion naming pattern and why, as the model answers.
func draftJSON(t *testing.T, pattern, why string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"pattern": pattern, "why": why})
	require.NoError(t, err)
	return string(raw)
}

// mtPattern is the pattern the fake model drafts by default.
const mtPattern = `\bmake\s+install\b`

// mtEnv is a gardener over a throwaway store with tool-time rules on, the
// pass at its defaults (3 reports in 30 days), a counting chat model and a
// clock that moves only when a test moves it.
type mtEnv struct {
	ctx  context.Context
	g    *Service
	db   *sql.DB
	mgr  *files.Manager
	rec  *events.Recorder
	chat *countingChat
	now  time.Time
}

// newMtEnv builds the environment; mod adjusts the config before the service
// is built. noChat builds it without a chat model.
func newMtEnv(t *testing.T, noChat bool, mod func(*Config)) *mtEnv {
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
	cfg := Config{TriggerMishaps: 3, TriggerMishapDays: 30, Features: config.Features{ToolRules: true}}
	if mod != nil {
		mod(&cfg)
	}
	e := &mtEnv{ctx: context.Background(), db: db, mgr: mgr, rec: events.NewRecorder(db),
		chat: &countingChat{outs: []string{draftJSON(t, mtPattern, "catches make install")}},
		now:  time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	if noChat {
		e.g = New(db, mgr, nil, nil, e.rec, cfg, slog.Default())
	} else {
		e.g = New(db, mgr, nil, e.chat, e.rec, cfg, slog.Default())
	}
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

// run runs the pass once with the store's suppression set.
func (e *mtEnv) run(t *testing.T) int {
	t.Helper()
	seen, err := loadSeen(e.ctx, e.db)
	require.NoError(t, err)
	n, err := e.g.proposeMishapTriggers(e.ctx, seen)
	require.NoError(t, err)
	return n
}

func (e *mtEnv) proposals(t *testing.T) []store.Proposal {
	t.Helper()
	ps, err := store.PendingProposals(e.ctx, e.db, store.ProposalAddTrigger)
	require.NoError(t, err)
	return ps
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

// proposeOne raises the one proposal for m and returns it.
func (e *mtEnv) proposeOne(t *testing.T, m core.Memory) store.Proposal {
	t.Helper()
	e.reports(t, mtOps, 3, m)
	require.Equal(t, 1, e.run(t))
	ps := e.proposals(t)
	require.Len(t, ps, 1)
	return ps[0]
}

// Off, the pass is not there: tool-time rules off (in the file or by the
// console's stored override, read live) runs nothing and records no skip; a
// 0 in either knob, or no chat model, records the skip with why. None reads a
// report or asks the model anything.
func TestMishapTrigger_OffProposesNothingAndAsksNothing(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noChat   bool
		mod      func(*Config)
		override *config.Features
		skip     string
	}{
		{name: "tool-time rules off", mod: func(c *Config) { c.Features.ToolRules = false }},
		{name: "tool-time rules turned off on the console", override: &config.Features{ToolRules: false}},
		{name: "trigger_mishaps 0", mod: func(c *Config) { c.TriggerMishaps = 0 }, skip: "off in the config"},
		{name: "trigger_mishap_days 0", mod: func(c *Config) { c.TriggerMishapDays = 0 }, skip: "off in the config"},
		{name: "no chat model", noChat: true, skip: "no chat model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMtEnv(t, tc.noChat, tc.mod)
			if tc.override != nil {
				require.NoError(t, store.SetFeaturesConfig(e.ctx, e.db, *tc.override))
			}
			m := e.memory(t, mtOps, "no-make-install")
			e.reports(t, mtOps, 5, m)

			res, err := e.g.Propose(e.ctx)
			require.NoError(t, err)
			require.Zero(t, res.Triggers)
			require.Empty(t, e.proposals(t))
			require.Zero(t, e.chat.count(), "no completion is asked for")
			mine := func(list []SkippedPass) []SkippedPass {
				var out []SkippedPass
				for _, sk := range list {
					if sk.Pass == PassMishapTrigger {
						out = append(out, sk)
					}
				}
				return out
			}
			if tc.skip == "" {
				require.Empty(t, mine(res.Skipped), "off, the pass is not there to skip")
				require.Empty(t, mine(e.g.Skips(e.ctx)))
			} else {
				want := []SkippedPass{{Pass: PassMishapTrigger, Reason: tc.skip}}
				require.Equal(t, want, mine(res.Skipped))
				require.Equal(t, want, mine(e.g.Skips(e.ctx)))
			}
			// Called directly, the pass guards itself the same way.
			require.Zero(t, e.run(t))
			require.Zero(t, e.chat.count())
		})
	}
}

// K reports naming a memory raise exactly one proposal, with a valid warn
// pattern and its evidence; the next run raises none and asks nothing.
func TestMishapTrigger_KReportsProposeOneWarnTrigger(t *testing.T) {
	e := newMtEnv(t, false, nil)
	m := e.memory(t, mtOps, "no-make-install")
	e.mishap(t, mtOps, e.days(3), "shell-trap: ran `make install` on the shared host", m.ID)
	e.mishap(t, mtOps, e.days(2), "ignored-warning (agent x): the briefing said not to, and `sudo make install` ran anyway", m.ID)
	newest := e.mishap(t, mtOps, e.days(1), "live-state: `make install` replaced the live binary; also tried `ls`", m.ID)
	for range 2 {
		_, err := e.rec.Record(e.ctx, core.Event{Kind: core.EventInjected, TS: e.days(5), ProjectSlug: mtOps,
			Payload: map[string]any{"item_ids": []string{m.ID}}})
		require.NoError(t, err)
	}

	res, err := e.g.Propose(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.Triggers)
	require.Equal(t, 1, res.Total(), "the proposal counts in the run's total")
	require.Equal(t, 1, e.chat.count())
	ps := e.proposals(t)
	require.Len(t, ps, 1)
	p := ps[0].Payload

	require.Equal(t, "add_trigger:"+m.ID, p["key"])
	require.Equal(t, m.ID, p["id"])
	require.Equal(t, mtOps, p["project"])
	require.Equal(t, "no-make-install", p["name"])
	require.Equal(t, m.Description, p["description"])
	require.Equal(t, "gotcha", p["memory_kind"])
	require.Equal(t, map[string]any{"tool": "Bash", "command": mtPattern, "mode": "warn"}, p["trigger"])
	_, err = core.ValidateTrigger(0, core.MemoryTrigger{Tool: core.TriggerToolBash, Command: mtPattern})
	require.NoError(t, err)
	require.Equal(t, "catches make install", p["why"])
	require.EqualValues(t, 3, p["report_count"])
	require.EqualValues(t, 30, p["window_days"])
	require.EqualValues(t, 2, p["surfaced"])
	require.Equal(t, "fake-chat", p["model"])

	reports := payloadList(p, "reports")
	require.Len(t, reports, 3)
	require.Equal(t, newest, reports[0]["id"], "newest first")
	require.Equal(t, core.FormatTime(e.days(1)), reports[0]["at"])
	require.Equal(t, mtOps, reports[0]["project"])
	require.Equal(t, "live-state", reports[0]["type"])
	require.Equal(t, "agent x", reports[1]["attribution"])
	_, has := reports[0]["attribution"]
	require.False(t, has, "an attribution only when the report named one")
	require.Contains(t, reports[2]["text"], "ran `make install` on the shared host")

	// Each quoted command with a space, once, the matching ones first; `ls`
	// is too short a quote to be a command.
	require.Equal(t, []map[string]any{
		{"command": "make install", "matches": true},
		{"command": "sudo make install", "matches": true},
	}, payloadList(p, "commands"))
	_, stamped := p[payloadStampsKey]
	require.False(t, stamped, "unstamped sessions carry no stamps key")

	// The prompt carries the memory and the reports.
	prompt := e.chat.prompts[0]
	require.Contains(t, prompt, "Memory: no-make-install (gotcha)")
	require.Contains(t, prompt, "overwrites the live daemon")
	require.Contains(t, prompt, "replaced the live binary")

	require.Zero(t, e.run(t), "the pending proposal holds the key")
	require.Equal(t, 1, e.chat.count(), "and nothing is drafted again")
}

// Nothing is proposed, and nothing asked, for a memory short of K counted
// reports, named only outside the window or by project-less reports, gone
// inactive, or carrying any trigger at all (a valid one, an invalid one, or a
// value that is not a list).
func TestMishapTrigger_NoProposalWithoutTheEvidenceOrWithATrigger(t *testing.T) {
	for _, tc := range []struct {
		name    string
		project string
		mods    []func(*core.Memory)
		seed    func(t *testing.T, e *mtEnv, m core.Memory)
	}{
		{name: "K-1 reports", project: mtOps, seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, mtOps, 2, m)
		}},
		{name: "reports outside the window", project: mtOps, seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, mtOps, 2, m)
			e.mishap(t, mtOps, e.days(31), "shell-trap: `make install` again", m.ID)
		}},
		{name: "project-less reports", project: "", seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, "", 4, m)
		}},
		{name: "an inactive memory", project: mtOps, seed: func(t *testing.T, e *mtEnv, m core.Memory) {
			e.reports(t, mtOps, 3, m)
			_, err := lifecycle.Archive(e.ctx, e.mgr, e.read(t, m.ID), "by hand", e.now)
			require.NoError(t, err)
		}},
		{name: "a valid trigger", project: mtOps, mods: []func(*core.Memory){func(m *core.Memory) {
			m.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make\s+deploy`}}
		}}},
		{name: "an invalid trigger", project: mtOps, mods: []func(*core.Memory){func(m *core.Memory) {
			m.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make(`}}
		}}},
		{name: "a triggers value that is not a list", project: mtOps, mods: []func(*core.Memory){func(m *core.Memory) {
			m.Extra = map[string]any{"triggers": "make install"}
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMtEnv(t, false, nil)
			m := e.memory(t, tc.project, "no-make-install", tc.mods...)
			if tc.seed != nil {
				tc.seed(t, e, m)
			} else {
				e.reports(t, mtOps, 4, m)
			}
			require.Zero(t, e.run(t))
			require.Empty(t, e.proposals(t))
			require.Zero(t, e.chat.count())
		})
	}
}

// A draft that comes to nothing usable raises nothing, and the memory is not
// drafted again until a newer report names it; a provider error is not
// remembered, so the next run asks again.
func TestMishapTrigger_AFailedDraftWaitsForANewerReport(t *testing.T) {
	long := `make\s+install` + strings.Repeat("x", core.MaxTriggerPatternBytes)
	for _, tc := range []struct {
		name string
		out  string
	}{
		{"not RE2", draftJSON(t, `make(install`, "")},
		{"longer than a trigger may be", draftJSON(t, long, "")},
		{"matches every command", draftJSON(t, `(make install)?`, "")},
		{"matches nearly every command", draftJSON(t, `\S`, "")},
		{"matches a bare pwd", draftJSON(t, `make\s+install|^pwd$`, "")},
		{"matches none of the quoted commands", draftJSON(t, `git\s+push`, "")},
		{"not about a shell command", `{"pattern": ""}`},
		{"names no pattern", `{"why": "it is about deploys"}`},
		{"not the JSON asked for", "I would rather not write a pattern for this."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMtEnv(t, false, nil)
			e.chat.outs = []string{tc.out}
			m := e.memory(t, mtOps, "no-make-install")
			e.reports(t, mtOps, 3, m)

			require.Zero(t, e.run(t))
			require.Equal(t, 1, e.chat.count())
			require.Zero(t, e.run(t))
			require.Equal(t, 1, e.chat.count(), "the same evidence is not drafted twice")

			e.now = e.now.Add(time.Hour)
			e.mishap(t, mtOps, e.now.Add(-time.Minute), "shell-trap: `make install` once more", m.ID)
			require.Zero(t, e.run(t))
			require.Equal(t, 2, e.chat.count(), "a newer report drafts again")
			require.Empty(t, e.proposals(t))
		})
	}

	t.Run("a provider error", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		e.chat.err = errors.New("provider unavailable")
		m := e.memory(t, mtOps, "no-make-install")
		e.reports(t, mtOps, 3, m)
		require.Zero(t, e.run(t))
		require.Zero(t, e.run(t))
		require.Equal(t, 2, e.chat.count(), "a provider error is asked again")
		e.chat.err = nil
		e.chat.outs = []string{draftJSON(t, mtPattern, "")}
		require.Equal(t, 1, e.run(t))
	})
}

// A fenced or prose-wrapped answer still reads; the why keeps its first line.
func TestMishapTrigger_ParseToleratesAFenceAndProse(t *testing.T) {
	for _, raw := range []string{
		"```json\n{\"pattern\": \"make\\\\s+install\", \"why\": \"catches it\\nand more\"}\n```",
		"Here you go: {\"pattern\": \"make\\\\s+install\", \"why\": \"catches it\"} -- done.",
	} {
		pattern, why, err := parseTriggerDraft(raw)
		require.NoError(t, err)
		require.Equal(t, `make\s+install`, pattern)
		require.Equal(t, "catches it", why)
	}
	_, why, err := parseTriggerDraft(`{"pattern": "x", "why": "` + strings.Repeat("w", 400) + `"}`)
	require.NoError(t, err)
	require.LessOrEqual(t, len(why), mishapTriggerWhyBytes)
}

// A dismissal holds until a report newer than it names the memory; a hide
// holds through one.
func TestMishapTrigger_ADismissalHoldsUntilANewerReport(t *testing.T) {
	for _, hide := range []bool{false, true} {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
		if hide {
			require.NoError(t, e.g.Hide(e.ctx, p.ID))
		} else {
			require.NoError(t, e.g.Dismiss(e.ctx, p.ID))
		}
		require.Zero(t, e.run(t))
		require.Equal(t, 1, e.chat.count())

		e.now = e.now.Add(2 * time.Hour)
		e.mishap(t, mtOps, e.now.Add(-time.Hour), "shell-trap: `make install` after the dismissal", m.ID)
		if hide {
			require.Zero(t, e.run(t), "hidden holds forever")
			require.Equal(t, 1, e.chat.count())
			continue
		}
		require.Equal(t, 1, e.run(t), "a newer report raises it again")
		require.Equal(t, 2, e.chat.count())
	}
}

// The fences: a confidential project's reports never count for, or appear in,
// a proposal about a global memory; a confidential project's own memory is
// proposed in that project's scope alone, which an open project cannot read.
func TestMishapTrigger_ReportsStayInsideTheirFence(t *testing.T) {
	t.Run("confidential reports naming a global memory", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		g := e.memory(t, "", "no-make-install")
		for i := range 3 {
			e.mishap(t, mtFin, e.days(1+i), "shell-trap: FIN-SECRET ledger `make install` broke the books", g.ID)
		}
		e.reports(t, mtOps, 2, g)
		require.Zero(t, e.run(t), "two counted reports are short of three")
		require.Zero(t, e.chat.count())

		e.mishap(t, mtOps, e.days(10), "shell-trap: `make install` on the shared host", g.ID)
		require.Equal(t, 1, e.run(t))
		ps := e.proposals(t)
		require.Len(t, ps, 1)
		require.EqualValues(t, 3, ps[0].Payload["report_count"])
		raw, err := json.Marshal(ps[0].Payload)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "FIN-SECRET")
		require.NotContains(t, string(raw), mtFin)
		require.NotContains(t, e.chat.prompts[0], "FIN-SECRET", "nor does the model read them")

		scope, err := ResolveProposalScope(e.ctx, e.db, ps[0])
		require.NoError(t, err)
		require.Equal(t, ProposalScope{Projects: []string{"", mtOps}, Resolved: true}, scope)
	})

	t.Run("a confidential project's own memory", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtFin, "no-make-install")
		e.reports(t, mtFin, 3, m)
		require.Equal(t, 1, e.run(t))
		ps := e.proposals(t)
		require.Len(t, ps, 1)
		scope, err := ResolveProposalScope(e.ctx, e.db, ps[0])
		require.NoError(t, err)
		require.Equal(t, ProposalScope{Projects: []string{mtFin}, Resolved: true}, scope)

		ok, err := NewProposalFence(e.db, mtOps).Readable(e.ctx, ps[0])
		require.NoError(t, err)
		require.False(t, ok, "an open project cannot read it")
		ok, err = NewProposalFence(e.db, "").Readable(e.ctx, ps[0])
		require.NoError(t, err)
		require.False(t, ok, "nor can the global scope")
		ok, err = NewProposalFence(e.db, mtFin).Readable(e.ctx, ps[0])
		require.NoError(t, err)
		require.True(t, ok, "its own project can")
	})
}

// At most three proposals a run, from at most five drafts, most-named first.
func TestMishapTrigger_BoundsARun(t *testing.T) {
	e := newMtEnv(t, false, nil)
	var mems []core.Memory
	for i, name := range []string{"m-a", "m-b", "m-c", "m-d", "m-e", "m-f"} {
		m := e.memory(t, mtOps, name)
		e.reports(t, mtOps, 3+i, m)
		mems = append(mems, m)
	}
	require.Equal(t, 3, e.run(t))
	names := map[string]bool{}
	for _, p := range e.proposals(t) {
		names[payloadString(p.Payload, "name")] = true
	}
	require.Equal(t, map[string]bool{"m-f": true, "m-e": true, "m-d": true}, names, "most-named first")

	// Five drafts at most: four failures and one more failure stop the run.
	e2 := newMtEnv(t, false, nil)
	e2.chat.outs = []string{`{"pattern": ""}`}
	for i, name := range []string{"m-a", "m-b", "m-c", "m-d", "m-e", "m-f"} {
		e2.reports(t, mtOps, 3+i, e2.memory(t, mtOps, name))
	}
	require.Zero(t, e2.run(t))
	require.Equal(t, mishapTriggerMaxDrafts, e2.chat.count())
	require.Zero(t, e2.run(t))
	require.Equal(t, mishapTriggerMaxDrafts+1, e2.chat.count(), "the next run drafts the one left")
	_ = mems
}

// Applying writes the trigger as warn -- whatever the payload says -- and the
// index mirrors it, so the matcher has it.
func TestMishapTrigger_ApplyWritesAWarnTrigger(t *testing.T) {
	for _, tamper := range []bool{false, true} {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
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
func TestMishapTrigger_ApplyWhileOffStaysPending(t *testing.T) {
	e := newMtEnv(t, false, nil)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.proposeOne(t, m)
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
func TestMishapTrigger_AMemoryThatGainedATriggerSettlesIt(t *testing.T) {
	gain := func(t *testing.T, e *mtEnv, m core.Memory) {
		t.Helper()
		full := e.read(t, m.ID)
		full.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make\s+deploy`}}
		_, err := e.mgr.WriteMemory(e.ctx, full)
		require.NoError(t, err)
	}
	t.Run("at the apply", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
		gain(t, e, m)
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalDismissed, res["status"])
		require.Equal(t, "memory "+mtOps+"/no-make-install has a trigger now -- nothing left to apply", res["settled"])
		require.Equal(t, []core.MemoryTrigger{{Tool: "Bash", Command: `make\s+deploy`}}, e.read(t, m.ID).Triggers,
			"the trigger written by the other route stands alone")
	})
	t.Run("inside the apply's own write", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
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
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
		gain(t, e, m)
		e.g.settleMootProposals(WithActor(e.ctx, ByGardener))
		got, _, err := store.ProposalByID(e.ctx, e.db, p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalDismissed, got.Status)
		require.Equal(t, "memory "+mtOps+"/no-make-install has a trigger now", got.Result["settled"])
	})
}

// Undo removes exactly the trigger the apply added, keeping any other.
func TestMishapTrigger_UndoRemovesExactlyThatTrigger(t *testing.T) {
	e := newMtEnv(t, false, nil)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.proposeOne(t, m)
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
func TestMishapTrigger_UndoAfterTheTriggerIsGone(t *testing.T) {
	e := newMtEnv(t, false, nil)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.proposeOne(t, m)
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
	e2 := newMtEnv(t, false, nil)
	m2 := e2.memory(t, mtOps, "no-make-install")
	p2 := e2.proposeOne(t, m2)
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
func TestMishapTrigger_TheOwnersApplyCarriesAConfirmation(t *testing.T) {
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
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		confirm(t, e, m)
		p := e.proposeOne(t, m)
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
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		confirm(t, e, m)
		p := e.proposeOne(t, m)
		res, err := e.g.Apply(WithActor(e.ctx, AgentActor("cc/fixer")), p.ID)
		require.NoError(t, err)
		require.Equal(t, true, res["confirmation_lapsed"])
		digest, via := stamped(t, e, m)
		require.Equal(t, store.ConfirmedViaRelease, via, "untouched")
		require.False(t, core.MemoryDigestMatches(e.read(t, m.ID), digest), "the change lapses it")
	})

	t.Run("a confirmation that had already lapsed", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		confirm(t, e, m)
		full := e.read(t, m.ID)
		full.Body += "An agent's later line.\n"
		_, err := e.mgr.WriteMemory(e.ctx, full)
		require.NoError(t, err)
		p := e.proposeOne(t, m)
		res, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		_, carried := res["confirmation_carried"]
		require.False(t, carried, "an apply never confirms content the owner did not")
		_, via := stamped(t, e, m)
		require.Equal(t, store.ConfirmedViaRelease, via)
	})
}

// A report's session that carries provenance stamps passes them to the
// proposal, and the apply writes them onto the memory: the pattern is made of
// that session's words.
func TestMishapTrigger_StampsRideFromTheReportsSessions(t *testing.T) {
	e := newMtEnv(t, false, nil)
	isolate(t, e.db, "example-legal", core.IsolationConfidential)
	m := e.memory(t, mtOps, "no-make-install")
	e.reports(t, mtOps, 2, m)
	// The stamp names the conversation's own session in example-legal, so the
	// index reads it back with its kind (TestDigest_UnionsTheFoldedFindingsStamps).
	home := mustID(t)
	require.NoError(t, store.CreateSession(e.ctx, e.db, core.Session{
		ID: home, Name: "cc/mt-home", ProjectSlug: "example-legal", Status: core.SessionActive,
		CreatedAt: e.now, UpdatedAt: e.now,
	}))
	legal := core.Stamp{Project: "example-legal", Via: core.StampViaSession, Ref: home}
	sess := mustID(t)
	_, err := e.rec.Record(e.ctx, core.Event{Kind: core.EventAgentMishap, TS: e.days(4), SessionID: sess, ProjectSlug: mtOps,
		Payload: map[string]any{"description": "shell-trap: `make install` with the legal notes open", "item_ids": []string{m.ID}}})
	require.NoError(t, err)
	require.NoError(t, store.StampWorkItem(e.ctx, e.db, core.ItemKindSession, sess, mtOps, []core.Stamp{legal}, e.now))

	require.Equal(t, 1, e.run(t))
	p := e.proposals(t)[0]
	_, has := p.Payload[payloadStampsKey]
	require.True(t, has)
	_, err = e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
	require.NoError(t, err)
	full := e.read(t, m.ID)
	require.Equal(t, []core.Stamp{legal}, full.MayContain)
}

// The quoted commands are the backtick spans holding a space, trimmed and
// bounded, each once.
func TestMishapTrigger_QuotedCommands(t *testing.T) {
	r := func(text string) store.MishapReport { return store.MishapReport{Description: text} }
	got := quotedCommands([]store.MishapReport{
		r("ran ` make install ` then `ls` then `a b`"),
		r("again `make install`, and ``git push --force`` and an open `quote"),
		r("a fence:\n```\nrm -rf /\n```\n"),
	})
	require.Equal(t, []string{"make install", "a b", "git push --force"}, got)
}

// A proposal's why becomes the trigger's message as one valid line: its
// first line, control characters read as spaces, cut to the bound. A draft's
// why already fits; a payload from before messages, or one edited by hand,
// may not.
func TestMishapTrigger_TriggerMessage(t *testing.T) {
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
	e := newMtEnv(t, false, nil)
	m := e.memory(t, mtOps, "no-make-install")
	p := e.proposeOne(t, m)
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

// The draft prompt asks for the line the agent is shown, and names every
// Seamless MCP tool as no shell command, seam call excepted.
func TestMishapTrigger_ThePromptNamesTheMCPTools(t *testing.T) {
	require.Contains(t, triggerSystemPrompt, "what is wrong with the command and what to do instead")
	for _, name := range core.MCPToolNames {
		require.Contains(t, triggerSystemPrompt, name)
	}
	require.Contains(t, triggerSystemPrompt, "`seam call <tool>` runs in the shell")
}

// A quoted command is a Seamless tool call when its first word names one,
// bare, prefixed by its client, or with a ( or : glued on; seam call runs in
// the shell.
func TestMishapTrigger_MCPToolCall(t *testing.T) {
	for _, q := range []string{
		`tasks_update commits=["0123abc"]`, `mcp__seamless__notes_append body=...`, `tasks_update(id=x, body_append=y)`,
		`session_end: commits ...`,
	} {
		require.True(t, mcpToolCall(q), q)
	}
	for _, q := range []string{
		`seam call tasks_update {"commits":["0123abc"]}`, `git rev-parse HEAD`, `./tasks_update.sh now`, ``, `   `,
	} {
		require.False(t, mcpToolCall(q), q)
	}
}

// A draft whose pattern matches only the Seamless tool calls the reports
// quote is never proposed: the hook sees Bash commands alone, so it would
// never fire. It is a draft that came to nothing (logged as no usable
// pattern, drafted again only after a newer report). A pattern that matches a
// quoted shell command too, or a seam call, is proposed.
func TestMishapTrigger_ADraftOverMCPCallsIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name, quote, also, pattern string
		proposed                   bool
	}{
		{name: "an MCP call", quote: `tasks_update commits=["0123456789abcdef0123456789abcdef01234567"]`,
			pattern: `\btasks_update\b.*\bcommits\b`},
		{name: "a prefixed MCP call", quote: `mcp__seamless__notes_append body="10:42 by hand"`, pattern: `notes_append`},
		{name: "seam call", quote: `seam call tasks_update {"commits":["0123abc"]}`, pattern: `seam\s+call\s+tasks_update`,
			proposed: true},
		{name: "an MCP call and a shell command", quote: `tasks_update commits=["0123abc"]`, also: `git rev-parse HEAD`,
			pattern: `tasks_update|git\s+rev-parse`, proposed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMtEnv(t, false, nil)
			e.chat.outs = []string{draftJSON(t, tc.pattern, "Type the hash from git rev-parse, never by hand.")}
			m := e.memory(t, mtOps, "commits-from-rev-parse")
			for i := range 3 {
				text := "fabricated: recorded `" + tc.quote + "` by hand"
				if tc.also != "" {
					text += " instead of `" + tc.also + "`"
				}
				e.mishap(t, mtOps, e.days(1+i), text, m.ID)
			}
			if tc.proposed {
				require.Equal(t, 1, e.run(t))
				return
			}
			require.Zero(t, e.run(t))
			require.Equal(t, 1, e.chat.count())
			require.Empty(t, e.proposals(t))
			require.Zero(t, e.run(t))
			require.Equal(t, 1, e.chat.count(), "the same evidence is not drafted twice")
		})
	}
	d, err := checkTriggerPattern(`tasks_update`, []string{`tasks_update commits=[x]`, `git log -1`})
	require.EqualError(t, err, "the pattern matches only MCP tool calls the reports quote, which no Bash command runs")
	require.Nil(t, d)
}

// mtClear removes every trigger of m from its file, as memory_edit's
// triggers_clear does, and records the write's event as memory_edit does,
// from session at at. byHand removes them as a hand edit does: the file
// alone, no event.
func mtClear(t *testing.T, e *mtEnv, m core.Memory, session string, at time.Time, byHand bool) {
	t.Helper()
	full := e.read(t, m.ID)
	require.True(t, hasAnyTrigger(full), "the memory has a trigger to remove")
	files.ClearTriggers(&full)
	_, err := e.mgr.WriteMemory(e.ctx, full)
	require.NoError(t, err)
	if byHand {
		return
	}
	_, err = e.rec.Record(e.ctx, core.Event{Kind: core.EventMemoryWritten, TS: at, SessionID: session, ProjectSlug: m.Project,
		ItemID: m.ID, Payload: map[string]any{"name": m.Name, "edited": true, store.PayloadTriggersCleared: true}})
	require.NoError(t, err)
}

// mtSessionReport records a report from session at at naming m.
func mtSessionReport(t *testing.T, e *mtEnv, m core.Memory, session string, at time.Time) {
	t.Helper()
	_, err := e.rec.Record(e.ctx, core.Event{Kind: core.EventAgentMishap, TS: at, SessionID: session, ProjectSlug: mtOps,
		Payload: map[string]any{"description": "shell-trap: `make install` again", "item_ids": []string{m.ID}, "type": "shell-trap"}})
	require.NoError(t, err)
}

// A removed trigger holds its memory back as a dismissal does, from the
// moment of the removal: the reports from before it raise nothing and ask
// the model nothing, a report from the session that removed it is no news,
// and a newer report from any other session raises a proposal again. That
// holds for a trigger an agent wrote and for one the owner applied from a
// proposal (whose applied row no longer holds the key once its trigger is
// gone). A removal by hand edit is recorded nowhere: an applied proposal
// keeps holding the key, and an agent's trigger's old reports raise a
// proposal again, as before removals were read.
func TestMishapTrigger_ARemovedTriggerHoldsUntilANewerReport(t *testing.T) {
	agentTrigger := func(m *core.Memory) {
		m.Triggers = []core.MemoryTrigger{{Tool: core.TriggerToolBash, Command: `make\s+install`}}
	}
	const remover = "01M9REMOVERSESSIONAAAAAAAA"

	t.Run("an agent's trigger, cleared", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install", agentTrigger)
		e.reports(t, mtOps, 3, m)
		require.Zero(t, e.run(t), "a memory with a trigger is no candidate")

		mtClear(t, e, m, remover, e.now.Add(-time.Hour), false)
		require.Zero(t, e.run(t), "the reports from before the clear raise nothing")
		require.Zero(t, e.chat.count(), "and ask nothing")

		mtSessionReport(t, e, m, remover, e.now.Add(-time.Minute))
		require.Zero(t, e.run(t), "the clearing session's own report is no news")
		require.Zero(t, e.chat.count())

		e.now = e.now.Add(time.Hour)
		e.mishap(t, mtOps, e.now.Add(-time.Minute), "shell-trap: `make install` after the clear", m.ID)
		require.Equal(t, 1, e.run(t), "a newer report from another session raises it")
		require.Len(t, payloadList(e.proposals(t)[0].Payload, "reports"), 5, "with every report in the window")
	})

	t.Run("an applied gardener trigger, cleared", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
		_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		e.now = e.now.Add(time.Hour)
		mtClear(t, e, m, remover, e.now, false)
		require.Zero(t, e.run(t))
		require.Equal(t, 1, e.chat.count(), "the first draft only")

		e.now = e.now.Add(time.Hour)
		e.mishap(t, mtOps, e.now.Add(-time.Minute), "shell-trap: `make install` after the clear", m.ID)
		require.Equal(t, 1, e.run(t), "the applied proposal no longer holds the key")
		require.Equal(t, 2, e.chat.count())
		require.Len(t, e.proposals(t), 1)
	})

	t.Run("an applied gardener trigger, removed by hand", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install")
		p := e.proposeOne(t, m)
		_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		mtClear(t, e, m, "", time.Time{}, true)
		e.now = e.now.Add(time.Hour)
		e.mishap(t, mtOps, e.now.Add(-time.Minute), "shell-trap: `make install` after the edit", m.ID)
		require.Zero(t, e.run(t), "no removal is recorded: the applied proposal holds")
		require.Equal(t, 1, e.chat.count())
	})

	t.Run("a clear from before the apply", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install", agentTrigger)
		mtClear(t, e, m, remover, e.days(5), false)
		p := e.proposeOne(t, m)
		_, err := e.g.Apply(WithActor(e.ctx, ByOwner), p.ID)
		require.NoError(t, err)
		mtClear(t, e, m, "", time.Time{}, true)
		e.now = e.now.Add(time.Hour)
		e.mishap(t, mtOps, e.now.Add(-time.Minute), "shell-trap: `make install` after the edit", m.ID)
		require.Zero(t, e.run(t), "the apply came after the recorded clear, so it holds")
	})

	t.Run("an agent's trigger, removed by hand", func(t *testing.T) {
		e := newMtEnv(t, false, nil)
		m := e.memory(t, mtOps, "no-make-install", agentTrigger)
		e.reports(t, mtOps, 3, m)
		mtClear(t, e, m, "", time.Time{}, true)
		require.Equal(t, 1, e.run(t), "recorded nowhere: the old reports qualify it, as before")
	})
}
