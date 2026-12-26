package console

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// Seamless runs no chat model. The Gardener screen therefore has no box to
// ask for a cleanup in words, with a chat client behind the gardener or
// without one, and nothing on it names a chat model.
func TestNochatGardener_NoComposerWhateverTheGardenerHolds(t *testing.T) {
	_, _, withChat := newConsoleWithChat(t, `{"ops":[]}`)
	f := gtConsole(t)
	gtQueue(t, f)
	for name, mux := range map[string]*http.ServeMux{"a chat client": withChat, "no chat client": f.mux} {
		for _, path := range []string{"/console/gardener", "/console/gardener?split=split+the+app"} {
			page := getPeek(t, mux, path).Body.String()
			for _, gone := range []string{
				"gardener-composer", "gardener-ask", "gardener-request-card", "gardener-split-controls",
				`action="/console/gardener/request"`, `action="/console/gardener/split"`,
				"Ask for a cleanup", "data-request-example", "chat model",
			} {
				require.NotContains(t, page, gone, "%s, %s", name, path)
			}
			require.Contains(t, page, `class="gardener-tools"`, "%s, %s: the contract line stays", name, path)
		}
	}
}

// The composer's stylesheet rules and its script went with it, and the rules
// the proposal reader still uses stayed.
func TestNochatGardener_ComposerStylesAndScriptAreGone(t *testing.T) {
	css := string(consoleCSS)
	for _, gone := range []string{
		".gardener-composer", ".gardener-ask-toggle", ".gardener-ask-off", ".gardener-request-card",
		".gardener-request-label", ".gardener-request-input", ".gardener-request-footer", ".gardener-request-safety",
		".gardener-request-unavailable", ".gardener-unavailable-icon", ".gardener-examples", ".gardener-scope",
		".gardener-generate", ".gardener-split-followup", ".gardener-followup-icon", ".gardener-split-controls",
	} {
		require.NotContains(t, css, gone)
	}
	require.NotRegexp(t, regexp.MustCompile(`(?m)^\.field\b`), css, "the composer's textarea was the one .field")
	for _, kept := range []string{
		".gardener-request-origin {", ".gardener-retarget select {", ".gardener-retarget select:hover {",
		".gardener-retarget select:focus-visible {", ".gardener-tools {", ".gardener-tools .gardener-contract {",
	} {
		require.Contains(t, css, kept)
	}

	src, err := templateFS.ReadFile("templates/gardener.html")
	require.NoError(t, err)
	tpl := string(src)
	for _, gone := range []string{"req-form", "req-text", "split-form", "split-instruction", "enhanceGardener", "CanRequest", "SplitReq"} {
		require.NotContains(t, tpl, gone)
	}
	require.Contains(t, tpl, "window.SEAM_NO_LIVE_REFRESH = true;", "a review in progress still holds the page")
}

// The status line names the checks a pass skips that the owner can fix. A
// pass that needs a chat model is skipped by every run, whatever the owner
// sets, so the line and the empty text say nothing of it, and a run that
// skipped nothing else left a tidy garden.
func TestNochatGardener_StatusLineNamesOnlyWhatTheOwnerCanFix(t *testing.T) {
	require.True(t, chatOnlyPass(gardener.PassDigest))
	require.True(t, chatOnlyPass(gardener.PassMishapTrigger))
	for _, pass := range []string{
		gardener.PassDedup, gardener.PassStaleness, gardener.PassStaleStage, gardener.PassDeadWeight, gardener.PassStaleCopy,
		gardener.PassStalePlan, gardener.PassMemoryWanted, gardener.PassToolError, gardener.PassCopyRelocate,
		gardener.PassStalledPlan, gardener.PassStaleTask,
	} {
		require.False(t, chatOnlyPass(pass), pass)
	}

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	texts := func(v *gardenerStatusView) string {
		var out []string
		for _, p := range v.Line {
			out = append(out, p.Text)
		}
		return strings.Join(out, " | ")
	}
	chatOnly := []gardener.SkippedPass{
		{Pass: gardener.PassDigest, Reason: "no chat model"},
		{Pass: gardener.PassMishapTrigger, Reason: "no chat model"},
	}
	mixed := append([]gardener.SkippedPass{{Pass: gardener.PassDedup, Reason: "no embeddings"}}, chatOnly...)
	mixed = append(mixed, gardener.SkippedPass{Pass: gardener.PassStalePlan, Reason: "off in the config"})

	before := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Skips: mixed}, now)
	require.Equal(t, "No pass yet since the daemon started | dedup skipped: no embeddings | stale-plan skipped: off in the config", texts(before))

	finished := time.Now().Add(-12 * time.Minute)
	ran := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Skips: mixed,
		Last: &gardener.Run{Finished: finished, Result: gardener.PassResult{Skipped: mixed}}}, now)
	require.Equal(t, "Last pass 12m ago | dedup skipped: no embeddings | stale-plan skipped: off in the config", texts(ran))
	require.Equal(t, "Nothing to review, though some checks did not run: dedup and stale-plan.", ran.Empty)
	require.False(t, ran.Tidy)

	// The mishap-trigger pass's other reason is no more the owner's to fix:
	// with both knobs above 0 it still asks a chat model that is not there.
	tidy := statusView(gardener.Status{Proposing: true, Interval: time.Hour,
		Last: &gardener.Run{Finished: finished, Result: gardener.PassResult{Skipped: []gardener.SkippedPass{
			chatOnly[0], {Pass: gardener.PassMishapTrigger, Reason: "off in the config"},
		}}}}, now)
	require.Equal(t, "Last pass 12m ago", texts(tidy))
	require.True(t, tidy.Tidy)
	require.Equal(t, "Nothing to review: the garden is tidy.", tidy.Empty)

	// End to end, on a gardener as the daemon builds it (no chat client) with
	// tool-time rules on, so both chat-only passes are in its skips.
	cfg := gardener.Config{Propose: true, DigestDays: 30, TriggerMishaps: 3, TriggerMishapDays: 30}
	cfg.Features.ToolRules = true
	ctx, _, garden, mux := gdConsole(t, cfg, nil, true)
	var passes []string
	for _, sk := range garden.Skips(ctx) {
		passes = append(passes, sk.Pass)
	}
	require.Subset(t, passes, []string{gardener.PassDedup, gardener.PassDigest, gardener.PassMishapTrigger},
		"the gardener still lists them: the screens leave them out")
	page := getPeek(t, mux, "/console/gardener").Body.String()
	require.Contains(t, page, "dedup skipped: no embeddings")
	for _, gone := range []string{"digest skipped", "mishap-trigger skipped", "chat model"} {
		require.NotContains(t, page, gone)
	}
}

// The old routes stay registered until gardener_request and gardener_split
// go. With no chat client, which is every daemon, a hand-made POST is refused
// in words that name gardener_propose, and files nothing.
func TestNochatGardener_OldRoutesRefuseAndFileNothing(t *testing.T) {
	f := gtConsole(t)
	gtMemory(t, f, "example-ops", "nochat-a", "body a", "", time.Now().UTC())
	for path, form := range map[string]string{
		"/console/gardener/request": "request=archive+nochat-a&project=",
		"/console/gardener/split":   "source=example-ops&instruction=by+platform",
	} {
		param, msg := gdFlash(t, postForm(f.mux, path, form))
		require.Equal(t, "error", param, path)
		require.Contains(t, msg, "gardener_propose", path)
		require.Contains(t, msg, "no chat model", path)
	}
	pending, err := store.PendingProposals(f.ctx, f.db, "")
	require.NoError(t, err)
	require.Empty(t, pending)
}

// A proposal an agent filed through gardener_propose carries proposed_by.
// The rail, the reader and the why sentence say an agent filed it and name
// its session; the owner's own asks and a pass's proposals read as before.
func TestNochatGardener_FiledByNamesTheAgent(t *testing.T) {
	f := gtConsole(t)
	now := time.Now().UTC()
	sessID, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateSession(f.ctx, f.db, core.Session{
		ID: sessID, Name: "cc/nochat-filer", ProjectSlug: "example-ops", Status: core.SessionActive, CreatedAt: now, UpdatedAt: now,
	}))
	archive := func(name string, extra map[string]any) store.Proposal {
		m := gtMemory(t, f, "example-ops", name, "body of "+name, "", now)
		payload := map[string]any{
			"id": m.ID, "name": m.Name, "project": m.Project, "kind": string(m.Kind), "description": m.Description,
			"reason": "requested", "source": "request", "request_text": "retire " + name,
		}
		for k, v := range extra {
			payload[k] = v
		}
		p, err := store.CreateProposal(f.ctx, f.db, store.ProposalArchive, payload)
		require.NoError(t, err)
		return p
	}
	bySession := archive("nochat-by-session", map[string]any{gardener.PayloadProposedBy: "cc/nochat-filer"})
	byAgent := archive("nochat-by-agent", map[string]any{gardener.PayloadProposedBy: gardener.ByAgent})
	byGone := archive("nochat-by-gone", map[string]any{gardener.PayloadProposedBy: "cc/nochat-no-such-session"})
	byOwner := archive("nochat-by-owner", nil)

	reader := func(p store.Proposal) string {
		return getPeek(t, f.mux, "/console/gardener/"+p.ID).Body.String()
	}
	row := func(page string, p store.Proposal) string {
		at := strings.Index(page, `id="ri-`+p.ID+`"`)
		require.NotEqual(t, -1, at, "the rail lists %s", p.ID)
		end := strings.Index(page[at:], "</a>")
		require.NotEqual(t, -1, end)
		return page[at : at+end]
	}

	page := reader(bySession)
	require.Contains(t, row(page, bySession), `<span class="gardener-src-chip" title="Filed by cc/nochat-filer">filed by an agent</span>`)
	require.Contains(t, page, `<span class="kind">filed by <a href="/console/sessions/`+sessID+`" data-peek>cc/nochat-filer</a></span>`)
	require.Contains(t, page, `<blockquote class="gardener-request-origin"><span>Filed with</span><p>&ldquo;retire nochat-by-session&rdquo;</p></blockquote>`)
	require.Contains(t, page, "An agent asked for it to be archived.")
	require.NotContains(t, page, "You asked for it to be archived.")

	page = reader(byAgent)
	require.Contains(t, row(page, byAgent), `title="Filed by an agent">filed by an agent</span>`)
	require.Contains(t, page, `<span class="kind">filed by an agent</span>`, "no session named the call: no link")

	page = reader(byGone)
	require.Contains(t, row(page, byGone), `title="Filed by an agent session">filed by an agent</span>`)
	require.Contains(t, page, `<span class="kind">filed by an agent session</span>`, "a session this console cannot show is not named")
	require.NotContains(t, page, "cc/nochat-no-such-session")

	// The owner's own ask carries none of it. Its own words are another
	// step's to choose, so only the absence is held here.
	page = reader(byOwner)
	require.NotContains(t, strings.ToLower(row(page, byOwner)), "filed by")
	require.NotContains(t, page, `<span class="kind">filed by`)
	require.NotContains(t, page, "<span>Filed with</span>")
	require.Contains(t, page, "You asked for it to be archived.")

	// The page model says it too, and never the session's page.
	var model struct {
		Cards []struct {
			ID      string `json:"id"`
			FiledBy string `json:"filedBy"`
		} `json:"cards"`
	}
	require.NoError(t, json.Unmarshal(getPeek(t, f.mux, "/console/gardener?format=json").Body.Bytes(), &model))
	filed := map[string]string{}
	for _, c := range model.Cards {
		filed[c.ID] = c.FiledBy
	}
	require.Equal(t, map[string]string{
		bySession.ID: "cc/nochat-filer", byAgent.ID: "an agent", byGone.ID: "an agent session", byOwner.ID: "",
	}, filed)
}

// Every sentence that said "You asked" says "An agent asked" for an agent's
// filing, and a reserved actor (the owner, a pass) is never taken for one.
func TestNochatGardener_WhySaysWhoAsked(t *testing.T) {
	split := &splitView{Source: "example-app"}
	for _, tc := range []struct {
		kind string
		card proposalCard
		you  string
	}{
		{store.ProposalArchive, proposalCard{Source: "request"}, "You asked for it to be archived."},
		{store.ProposalMerge, proposalCard{Source: "request"}, "You asked for these two to be merged."},
		{store.ProposalConsolidate, proposalCard{Source: "request"}, "You asked for these memories to be combined into one."},
		{store.ProposalReproject, proposalCard{Source: "request"}, "You asked for it to move to another project."},
		{store.ProposalReproject, proposalCard{Source: "request", Plan: "split-example-app"}, "It is one of the moves in a project split you asked for."},
		{store.ProposalRekind, proposalCard{Source: "request"}, "You asked for it to be reclassified."},
		{store.ProposalSplit, proposalCard{Source: "request", Split: split}, "You asked for example-app to be split."},
		{store.ProposalSplit, proposalCard{Source: "request"}, "You asked for a project to be split."},
	} {
		require.Equal(t, tc.you, proposalWhy(tc.kind, map[string]any{}, tc.card), tc.kind)
		filed := tc.card
		filed.FiledBy = "cc/nochat-filer"
		want := strings.NewReplacer("You asked for", "An agent asked for", "split you asked for", "split an agent asked for").Replace(tc.you)
		require.NotEqual(t, tc.you, want)
		require.Equal(t, want, proposalWhy(tc.kind, map[string]any{}, filed), tc.kind)
	}

	f := gtConsole(t)
	for _, by := range []string{gardener.ByOwner, gardener.ByGardener, gardener.ByAuto, ""} {
		c := f.svc.toProposalCard(f.ctx, store.Proposal{Kind: store.ProposalArchive, Payload: map[string]any{
			"source": "request", gardener.PayloadProposedBy: by,
		}})
		require.Empty(t, c.FiledBy, "%q is no agent", by)
	}
}
