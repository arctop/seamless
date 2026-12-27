package console

import (
	"encoding/json"
	"net/http"
	"os"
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
// ask for a cleanup in words, and nothing on it names a chat model.
func TestNochatGardener_NoComposer(t *testing.T) {
	f := gtConsole(t)
	gtQueue(t, f)
	for _, path := range []string{"/console/gardener", "/console/gardener?split=split+the+app"} {
		page := getPeek(t, f.mux, path).Body.String()
		for _, gone := range []string{
			"gardener-composer", "gardener-ask", "gardener-request-card", "gardener-split-controls",
			`action="/console/gardener/request"`, `action="/console/gardener/split"`,
			"Ask for a cleanup", "data-request-example", "chat model",
		} {
			require.NotContains(t, page, gone, path)
		}
		require.Contains(t, page, `id="gardener-contract"`, "%s: who may apply stays in the head", path)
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
		".gardener-retarget select:focus-visible {",
	} {
		require.Contains(t, css, kept)
	}
	review, err := os.ReadFile("static/screen-review.css")
	require.NoError(t, err)
	require.Contains(t, string(review), ".gardener-contract {", "who may apply is Review's own rule now")

	src, err := templateFS.ReadFile("templates/gardener.html")
	require.NoError(t, err)
	tpl := cspInlined(t, string(src))
	for _, gone := range []string{"req-form", "req-text", "split-form", "split-instruction", "enhanceGardener", "CanRequest", "SplitReq"} {
		require.NotContains(t, tpl, gone)
	}
	require.Contains(t, tpl, "life.set('SEAM_NO_LIVE_REFRESH', true);", "a review in progress still holds the page")
}

// The status line names every check a pass skips, each one the owner's to fix,
// and none waits on a chat model: with everything on, tool-time rules included,
// a run that skipped nothing left a tidy garden. The page says a skipped
// duplicates check once, in the ledger under the head (not checked), and the
// head keeps every other piece.
func TestNochatGardener_StatusLineNamesOnlyWhatTheOwnerCanFix(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	texts := func(v *gardenerStatusView) string {
		var out []string
		for _, p := range v.Line {
			out = append(out, p.Text)
		}
		return strings.Join(out, " | ")
	}
	mixed := []gardener.SkippedPass{{Pass: gardener.PassDedup, Reason: "no embeddings"},
		{Pass: gardener.PassStalePlan, Reason: "off in the config"}}

	before := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Skips: mixed}, now)
	require.Equal(t, "No pass yet since the daemon started | dedup skipped: no embeddings | stale-plan skipped: off in the config", texts(before))

	finished := time.Now().Add(-12 * time.Minute)
	ran := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Skips: mixed,
		Last: &gardener.Run{Finished: finished, Result: gardener.PassResult{Skipped: mixed}}}, now)
	require.Equal(t, "Last pass 12m ago | dedup skipped: no embeddings | stale-plan skipped: off in the config", texts(ran))
	require.Equal(t, "Nothing to review, though some checks did not run: dedup and stale-plan.", ran.Empty)
	require.False(t, ran.Tidy)

	tidy := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Last: &gardener.Run{Finished: finished}}, now)
	require.Equal(t, "Last pass 12m ago", texts(tidy))
	require.True(t, tidy.Tidy)
	require.Equal(t, "Nothing to review: the garden is tidy.", tidy.Empty)

	// End to end, on a gardener as the daemon builds it with tool-time rules
	// on: the page says what the gardener lists, and nothing of a chat model.
	cfg := gardener.Config{Propose: true, StalePlanDays: 14, StaleStageDays: 14, StaleTaskDays: 60, StalledPlanDays: 30}
	cfg.Features.ToolRules = true
	_, _, garden, mux := gdConsole(t, cfg, nil, true)
	require.Equal(t, []gardener.SkippedPass{{Pass: gardener.PassDedup, Reason: "no embeddings"}}, garden.Skips())
	page := getPeek(t, mux, "/console/gardener").Body.String()
	require.Contains(t, page, `<span id="lg-unchecked">Not checked: duplicates (no embeddings).</span>`)
	for _, gone := range []string{"dedup skipped", "digest skipped", "mishap-trigger skipped", "chat model"} {
		require.NotContains(t, page, gone)
	}

	head := func(d gardenerData) string {
		var out []string
		for _, p := range d.HeadLine() {
			out = append(out, p.Text)
		}
		return strings.Join(out, " | ")
	}
	require.Equal(t, "Last pass 12m ago | stale-plan skipped: off in the config",
		head(gardenerData{Status: ran, Ledger: &ledgerView{Unchecked: "Not checked: duplicates (no embeddings)."}}),
		"the head leaves the duplicates check to the ledger, and nothing else")
	require.Equal(t, texts(ran), head(gardenerData{Status: ran, Ledger: &ledgerView{}}), "a ledger that does not say it leaves the head whole")
	require.Equal(t, texts(ran), head(gardenerData{Status: ran}), "and so does a page with no ledger")
	require.Len(t, ran.Line, 3, "the line the JSON carries is whole")
}

// The routes that asked for proposals in words went with gardener_request and
// gardener_split: a page an earlier release drew posts to nothing, and files
// nothing. The page model lost what fed that page's box.
func TestNochatGardener_OldRoutesAreGone(t *testing.T) {
	f := gtConsole(t)
	gtMemory(t, f, "example-ops", "nochat-a", "body a", "", time.Now().UTC())
	for path, form := range map[string]string{
		"/console/gardener/request": "request=archive+nochat-a&project=",
		"/console/gardener/split":   "source=example-ops&instruction=by+platform",
	} {
		require.Equal(t, http.StatusMethodNotAllowed, postForm(f.mux, path, form).Code, path)
	}
	pending, err := store.PendingProposals(f.ctx, f.db, "")
	require.NoError(t, err)
	require.Empty(t, pending)

	var model map[string]any
	require.NoError(t, json.Unmarshal(getPeek(t, f.mux, "/console/gardener?split=split+the+app&format=json").Body.Bytes(), &model))
	require.Contains(t, model, "pendingCount")
	require.NotContains(t, model, "canRequest")
	require.NotContains(t, model, "splitReq")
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
	// Its group says who filed it, once, for every row under it.
	require.Contains(t, page, `id="rg-filed"`)
	require.Contains(t, page, "3 filed by agents")
	require.NotContains(t, row(page, bySession), "gardener-src-chip")
	require.Contains(t, page, `<span class="fact">filed by <a href="/console/sessions/`+sessID+`" data-peek>cc/nochat-filer</a></span>`)
	require.Contains(t, page, `<blockquote class="gardener-request-origin"><span>Filed with</span><p>&ldquo;retire nochat-by-session&rdquo;</p></blockquote>`)
	require.Contains(t, page, "An agent asked for it to be archived.")
	require.NotContains(t, page, "You asked for it to be archived.")

	page = reader(byAgent)
	require.Contains(t, page, `<span class="fact">filed by an agent</span>`, "no session named the call: no link")

	page = reader(byGone)
	require.Contains(t, page, `<span class="fact">filed by an agent session</span>`, "a session this console cannot show is not named")
	require.NotContains(t, page, "cc/nochat-no-such-session")

	// The owner's own ask carries none of it. Its own words are another
	// step's to choose, so only the absence is held here.
	page = reader(byOwner)
	require.NotContains(t, strings.ToLower(row(page, byOwner)), "filed by")
	require.NotContains(t, page, `<span class="fact">filed by`)
	require.Contains(t, page, `<span class="fact">asked by you</span>`)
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
