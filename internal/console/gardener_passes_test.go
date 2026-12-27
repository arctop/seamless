package console

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// The head and the Source filter say one thing, "filed by agents", for what
// both count: the proposals filed as a request, which only an agent can do now
// (gardener_propose). The address keeps ?src=you and the page model its
// requestedCount, and one the owner asked for in words, from before, is still
// counted there and still says so on its card.
func TestGardenerPasses_TheRequestedCountSaysWhoFiled(t *testing.T) {
	f := gtConsole(t)
	now := time.Now().UTC()
	file := func(name string, extra map[string]any) store.Proposal {
		m := gtMemory(t, f, "example-ops", name, "body of "+name, "", now)
		payload := map[string]any{"key": "archive:" + m.ID, "id": m.ID, "name": m.Name, "project": m.Project, "kind": string(m.Kind)}
		for k, v := range extra {
			payload[k] = v
		}
		p, err := store.CreateProposal(f.ctx, f.db, store.ProposalArchive, payload)
		require.NoError(t, err)
		return p
	}
	agents := file("pa-agent", map[string]any{"source": "request", gardener.PayloadProposedBy: "cc/pa-filer"})
	asked := file("pa-asked", map[string]any{"source": "request", "request_text": "retire pa-asked"})
	found := file("pa-found", nil)

	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, page, `<strong>3</strong>wait on you`)
	require.Contains(t, rvGroup(t, page, reasonFiled), "1 filed by an agent</h2>")
	require.Contains(t, rvGroup(t, page, reasonFiled), `id="ri-`+agents.ID+`"`, "what an agent filed is a group of its own")
	require.Contains(t, rvGroup(t, page, reasonBefore), `id="ri-`+asked.ID+`"`, "what the owner once asked for in words is from before")
	require.Contains(t, rvGroup(t, page, "archive"), `id="ri-`+found.ID+`"`)
	head := page[:strings.Index(page, `class="lib-layout"`)]
	require.NotContains(t, strings.ToLower(head), "asked by you", "the head and the filters no longer say the owner asks")

	filtered := getPeek(t, f.mux, "/console/gardener?src=you").Body.String()
	require.Contains(t, filtered, `id="ri-`+agents.ID+`"`)
	require.Contains(t, filtered, `id="ri-`+asked.ID+`"`)
	require.NotContains(t, filtered, `id="ri-`+found.ID+`"`)
	require.Contains(t, getPeek(t, f.mux, "/console/gardener/"+asked.ID).Body.String(), `<span class="fact">asked by you</span>`,
		"the owner's own ask keeps its words on its card")

	var model struct {
		Requested  int `json:"requestedCount"`
		Background int `json:"backgroundCount"`
	}
	getJSON(t, f.mux, "/console/gardener?src=you&format=json", &model)
	require.Equal(t, 2, model.Requested)
	require.Equal(t, 1, model.Background)
}

// No pass raises a digest any more, so the Digests filter is offered only
// while one still waits, or when the address asks for it. A pending digest and
// a pending drafted rule from before both keep their row, their reader and
// their way out.
func TestGardenerPasses_OldKindsStayWhileTheyWait(t *testing.T) {
	f := gtConsole(t)
	gtQueue(t, f)
	require.Equal(t, 200, getPeek(t, f.mux, "/console/gardener?group=digests").Code, "the address still narrows to digests")

	p, err := store.CreateProposal(f.ctx, f.db, store.ProposalDigest, map[string]any{
		"key": "digest:example-ops:2026-11", "project": "example-ops", "month": "2026-11", "session_count": 2,
		"title": "Session digest: example-ops -- 2026-11", "body": "## November\n- shipped it", "model": "example-model",
	})
	require.NoError(t, err)
	rule := mtTriggerProposal(t, f, gtMemory(t, f, "example-ops", "no-make-install", "never", "", time.Now().UTC()), "example-ops")
	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, rvGroup(t, page, reasonBefore), `id="ri-`+p.ID+`"`, "a waiting digest is from before")
	for _, id := range []string{p.ID, rule.ID} {
		require.Contains(t, page, `id="ri-`+id+`"`)
		reader := getPeek(t, f.mux, "/console/gardener/"+id+"?reader=1").Body.String()
		require.Contains(t, reader, `action="/console/gardener/`+id+`/apply"`)
		require.Contains(t, reader, `action="/console/gardener/`+id+`/dismiss"`)
	}

	require.Equal(t, 303, post(f.mux, "/console/gardener/"+p.ID+"/apply").Code)
	got, _, err := store.ProposalByID(f.ctx, f.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalApplied, got.Status)
	noteID, _ := got.Result["note_id"].(string)
	note := getPeek(t, f.mux, "/console/notes/"+noteID)
	require.Equal(t, 200, note.Code)
	require.Contains(t, note.Body.String(), "shipped it", "the digest is an ordinary note")
	require.Equal(t, 303, post(f.mux, "/console/gardener/"+p.ID+"/undo").Code)
	got, _, err = store.ProposalByID(f.ctx, f.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, got.Status, "and Undo puts it back in the queue")
}

// While tool-time rules are on, the status section names the memories mishap
// reports keep naming that carry no rule: the three most named, linked, with
// their counts, and the rest as a number. Off, or with none, it says nothing;
// and it is no proposal, so nothing is counted.
func TestGardenerPasses_UnruledLine(t *testing.T) {
	f := gtConsole(t)
	rec := events.NewRecorder(f.db)
	now := time.Now().UTC()
	reported := func(name string, n int) core.Memory {
		m := gtMemory(t, f, "example-ops", name, "body", "", now.Add(-48*time.Hour))
		for i := range n {
			_, err := rec.Record(f.ctx, core.Event{Kind: core.EventAgentMishap, TS: now.Add(-time.Duration(i+1) * time.Hour),
				ProjectSlug: "example-ops", Payload: map[string]any{"description": "shell-trap: again", "type": "shell-trap", "item_ids": []string{m.ID}}})
			require.NoError(t, err)
		}
		return m
	}
	first := reported("ur-first", 7)
	page := func() string { return getPeek(t, f.mux, "/console/gardener").Body.String() }
	require.NotContains(t, page(), "gardener-unruled", "tool-time rules are off")

	require.NoError(t, store.SetFeaturesConfig(f.ctx, f.db, config.Features{ToolRules: true}))
	require.Contains(t, page(), `<p class="gst-note" id="gardener-unruled">In the last 30 days, mishap reports kept naming a memory with no tool-time rule: `+
		`<a href="/console/memories/`+first.ID+`" data-peek>ur-first</a> (7 reports). `+
		`The review on <a href="/console/mishaps">Mishaps</a> suggests the rule to add.</p>`)

	for i, name := range []string{"ur-second", "ur-third", "ur-fourth", "ur-fifth"} {
		reported(name, 6-i)
	}
	reported("ur-two-reports", 2)
	body := page()
	line := body[strings.Index(body, `id="gardener-unruled"`):]
	line = line[:strings.Index(line, "</p>")]
	require.Contains(t, line, "kept naming memories with no tool-time rule")
	for i, name := range []string{"ur-first", "ur-second", "ur-third"} {
		require.Contains(t, line, fmt.Sprintf(">%s</a> (%d reports)", name, 7-i))
	}
	require.NotContains(t, line, "ur-fourth")
	require.Contains(t, line, "and 2 more. ")

	var model gardenerData
	getJSON(t, f.mux, "/console/gardener?format=json", &model)
	require.Zero(t, model.PendingCount, "a signal, not a proposal")
}

// The line reads through the request's handle: a locked project's memory and
// its reports are absent from it.
func TestGardenerPasses_UnruledLineLeavesALockedProjectOut(t *testing.T) {
	f := gtConsole(t, "example-locked")
	require.NoError(t, store.SetFeaturesConfig(f.ctx, f.db, config.Features{ToolRules: true}))
	rec := events.NewRecorder(f.db)
	now := time.Now().UTC()
	for _, project := range []string{"example-locked", "example-ops"} {
		m := gtMemory(t, f, project, "ur-of-"+project, "body", "", now.Add(-48*time.Hour))
		for i := range 4 {
			_, err := rec.Record(f.ctx, core.Event{Kind: core.EventAgentMishap, TS: now.Add(-time.Duration(i+1) * time.Hour),
				ProjectSlug: project, Payload: map[string]any{"description": "shell-trap: again", "item_ids": []string{m.ID}}})
			require.NoError(t, err)
		}
	}
	page := getPeek(t, f.mux, "/console/gardener").Body.String()
	require.Contains(t, page, "ur-of-example-ops</a> (4 reports)")
	require.NotContains(t, page, "ur-of-example-locked")
}
