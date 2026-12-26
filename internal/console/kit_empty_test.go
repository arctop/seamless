package console

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// kitEmptyBlock is the shared empty state named name as a page drew it: from
// its opening tag to the end of its body.
func kitEmptyBlock(t *testing.T, page, name string) string {
	t.Helper()
	i := strings.Index(page, `data-empty="`+name+`"`)
	require.GreaterOrEqual(t, i, 0, "the page draws no empty state %q", name)
	block := page[i:]
	// The part closes its body div, then its own.
	end := regexp.MustCompile(`</div>\s*</div>`).FindStringIndex(block)
	require.NotNil(t, end, "empty state %q does not close", name)
	return block[:end[1]]
}

// Every list's empty state is the shared part: it says nothing is here yet,
// what appears here and how, and on Memories, Notes and Tasks a prompt for
// the agent with the console's one Copy button. None names the tool that
// fills the list, and none speaks of a chat model.
func TestKitEmpty_TheListsTeach(t *testing.T) {
	_, _, mux := newConsoleWithFiles(t)
	for _, tc := range []struct {
		path, name string
		says       []string
		prompt     string
	}{
		{"/console/", "activity", []string{"Nothing has happened yet.", "The first line appears when an agent starts a session."}, ""},
		{"/console/projects", "projects", []string{"No projects yet.", "the first time an agent starts in a git repository", "names it after the folder"}, ""},
		{"/console/sessions", "sessions", []string{"No sessions yet.", "Each time Claude Code or Codex starts, its session appears here."}, ""},
		{"/console/memories", "memories", []string{"No memories yet.", "one thing your agents should keep knowing: a rule, a decision, a trap."},
			"Save this to Seamless as a constraint: &lt;your rule&gt;"},
		{"/console/notes", "notes", []string{"No notes yet.", "a longer write-up an agent keeps: research, a decision record, a summary."},
			"Save what we just worked out as a Seamless note."},
		{"/console/tasks", "tasks", []string{"No tasks yet.", "A task is a piece of work an agent can pick up."},
			"Add a Seamless task: &lt;what needs doing&gt;"},
		{"/console/plans", "plans", []string{"No plans yet.", "Claude Code&#39;s plan mode appears here by itself and waits for your approval."}, ""},
		{"/console/mishaps", "mishaps", []string{"No mishaps reported yet.", "the agent reports it here when the session ends."}, ""},
	} {
		block := kitEmptyBlock(t, getHTMLBody(t, mux, tc.path), tc.name)
		for _, s := range tc.says {
			require.Contains(t, block, s, tc.path)
		}
		if tc.prompt == "" {
			require.NotContains(t, block, "copy-btn", "%s: no prompt, no Copy", tc.path)
		} else {
			require.Contains(t, block, `<pre class="feature-prompt-text">`+tc.prompt+`</pre>`, tc.path)
			require.Contains(t, block, `<button type="button" class="copy-btn feature-prompt-copy" data-copy="`+tc.prompt+`"`,
				"%s: the prompt copies through the console's one copy control", tc.path)
		}
		for _, tool := range []string{"memory_write", "notes_create", "tasks_add", "plan:&lt;slug&gt;", "chat model"} {
			require.NotContains(t, block, tool, "%s: an empty state teaches, it does not name internals", tc.path)
		}
	}
	// The Overview's is its panel's own line, not a panel inside a panel.
	require.Contains(t, getHTMLBody(t, mux, "/console/"), `<div class="ov2-panel-empty blank" data-empty="activity">`)
	// Mishaps draws no row of zero levels before the first report.
	mishaps := getHTMLBody(t, mux, "/console/mishaps")
	require.NotContains(t, mishaps, `class="ms-tiles"`, "five zero tiles say nothing")
	require.NotContains(t, mishaps, `class="ms-card ms-sev"`)
}

// Sessions with none ever recorded offers no window to widen: there is
// nothing in any of them. With sessions outside the window, the sentence
// names the window and the wider ones are offered.
func TestKitEmpty_SessionsWidenOnlyWhenThereAreSessions(t *testing.T) {
	db, _, mux := newConsoleWithFiles(t)
	none := getHTMLBody(t, mux, "/console/sessions")
	kitEmptyBlock(t, none, "sessions")
	require.NotContains(t, none, `class="widen"`, "no session exists in any window")
	require.NotContains(t, none, "Widen to")

	old := time.Now().UTC().Add(-72 * time.Hour)
	id, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateSession(context.Background(), db, core.Session{
		ID: id, Name: "cc/kit-old", Status: core.SessionCompleted, CreatedAt: old, UpdatedAt: old,
	}))
	windowed := getHTMLBody(t, mux, "/console/sessions")
	block := kitEmptyBlock(t, windowed, "sessions-window")
	require.Contains(t, block, "No sessions in the last 24h.")
	require.NotContains(t, block, "Each time Claude Code", "sessions exist: the page does not explain what one is")
	require.Contains(t, windowed, `<div class="widen" role="note">`)
	require.Regexp(t, `Widen to <a href="/console/sessions\?[^"]*w=7d[^"]*">7d</a>`, windowed)
	require.NotContains(t, windowed, `data-empty="sessions"`)

	require.NotContains(t, getHTMLBody(t, mux, "/console/sessions?w=all"), "data-empty", "the session is listed")
}

// The Gardener's empty state promises only what this daemon does: it names
// duplicates only while the dedup pass runs, a request only while the request
// box is drawn, and says nothing changes unasked only while no kind applies
// by itself. It never speaks of a chat model.
func TestKitEmpty_GardenerPromisesOnlyWhatItDoes(t *testing.T) {
	tidy := &gardenerStatusView{Proposing: true, Tidy: true, Empty: "Nothing to review: the garden is tidy.",
		Line: []statusPiece{{Text: "Last pass 12m ago"}}}
	e := gardenerEmpty(tidy, false, false)
	require.Equal(t, "gardener", e.ID)
	require.Equal(t, "Nothing to review: the garden is tidy.", e.What)
	require.Equal(t, "Background passes look for duplicate, stale and unused memories, and for plans and tasks left behind, "+
		"and list here what they would change. Nothing changes until someone applies it.", e.How)
	require.Nil(t, e.Link)

	skips := &gardenerStatusView{Proposing: true, Empty: "Nothing to review, though some checks did not run: dedup and digest.",
		Line: []statusPiece{{Text: "Last pass 12m ago"}, {Text: gardener.PassDedup + " skipped: no embeddings"},
			{Text: gardener.PassDigest + " skipped: no chat model"}}}
	e = gardenerEmpty(skips, false, false)
	require.NotContains(t, e.How, "duplicate", "no pass looks for duplicates without embeddings")
	require.Contains(t, e.How, "Background passes look for stale and unused memories")
	require.Equal(t, &emptyLink{Label: "Finding duplicates needs embeddings", Href: "/console/settings?s=engine"}, e.Link)
	require.NotContains(t, e.What+e.How+e.Link.Label, "chat model")
	require.NotContains(t, e.What+e.How, "request", "no request box is drawn")

	require.Contains(t, gardenerEmpty(tidy, true, false).How, "Only the kinds set to apply by themselves change anything before you decide.")
	require.NotContains(t, gardenerEmpty(tidy, true, false).How, "Nothing changes until")
	require.True(t, strings.HasSuffix(gardenerEmpty(tidy, false, true).How, " You can also ask for a cleanup above."))

	off := &gardenerStatusView{Empty: "Nothing to review. Background suggestions are off."}
	require.Empty(t, gardenerEmpty(off, false, false).How, "no pass proposes, and no request box is drawn")
	require.Equal(t, "You can also ask for a cleanup above.", gardenerEmpty(off, false, true).How)
	require.Equal(t, "Nothing to review.", gardenerEmpty(nil, false, false).What)

	// The status's own sentence for skipped checks names the checks, not why:
	// the status line above it does, and the empty state says nothing of a model.
	last := &gardener.Run{Finished: time.Now().Add(-time.Minute), Result: gardener.PassResult{Skipped: []gardener.SkippedPass{
		{Pass: gardener.PassDedup, Reason: "no embeddings"}, {Pass: gardener.PassDigest, Reason: "no chat model"}}}}
	st := statusView(gardener.Status{Proposing: true, Interval: time.Hour, Last: last}, time.Now())
	require.Equal(t, "Nothing to review, though some checks did not run: dedup and digest.", st.Empty)

	// On the page: a gardener with no chat model draws no request box, and
	// its empty state does not point at one.
	_, _, _, mux := gdConsole(t, gardener.Config{Propose: true, StalePlanDays: 14, StaleStageDays: 14}, nil, true)
	page := getPeek(t, mux, "/console/gardener").Body.String()
	require.NotContains(t, page, `id="gardener-ask"`, "no request box without a chat model")
	block := kitEmptyBlock(t, page, "gardener")
	require.Contains(t, block, "Nothing to review")
	require.Contains(t, block, "Nothing changes until someone applies it.")
	require.Contains(t, block, `<a class="blank-link" href="/console/settings?s=engine">Finding duplicates needs embeddings`)
	for _, gone := range []string{"request above", "aim the gardener", "chat model"} {
		require.NotContains(t, block, gone)
	}
}

// The screen a switched-off feature answers with says what the feature is,
// in the line Settings > Features shows, and leads to its switch. It says
// nothing was deleted only when told what the feature still holds.
func TestKitEmpty_FeatureOffSaysWhatTheFeatureIs(t *testing.T) {
	diary, ok := features.Get(features.Diary)
	require.True(t, ok)
	e := featureOffEmpty(string(features.Diary), diary.Label, "/console/settings?s=features")
	require.Equal(t, diary.Label+" is off.", e.What)
	require.Equal(t, diary.Line, e.How)
	require.True(t, e.Title, "the sentence is the page's heading")
	require.Equal(t, &emptyLink{Label: "Turn it on in Settings", Href: "/console/settings?s=features#feature-diary", Primary: true}, e.Link)

	kept := featureOffEmpty(string(features.Research), "Research", "/console/settings?s=features", "12 trials kept")
	require.True(t, strings.HasSuffix(kept.How, " Nothing was deleted: 12 trials kept."))
	require.NotContains(t, featureOffEmpty("no-such-feature", "X", "/s").How, "Nothing was deleted")

	_, mux := newConsoleFeatures(t, featuresAll(false))
	page := getHTMLBody(t, mux, "/console/diary")
	require.Contains(t, page, `<section data-feature-off="diary">`)
	block := kitEmptyBlock(t, page, "feature-off")
	require.Contains(t, block, `<h1 class="blank-what">Diary is off.</h1>`)
	require.Contains(t, block, "<p>"+diary.Line+"</p>")
	require.Contains(t, block, `<a class="btn primary" href="/console/settings?s=features#feature-diary">Turn it on in Settings</a>`)
	require.NotContains(t, block, "Nothing was deleted", "an owner who never turned it on lost nothing")
	require.NotContains(t, block, "switched back on")
	// A feature that holds data from an earlier time says so, and only then.
	db, off := newConsoleFeatures(t, featuresAll(false))
	require.NotContains(t, getHTMLBody(t, off, "/console/labs"), "Nothing was deleted")
	trialID, err := core.NewID()
	require.NoError(t, err)
	require.NoError(t, store.CreateTrial(context.Background(), db, core.Trial{ID: trialID, Lab: "kit-lab", Title: "kept trial",
		Outcome: core.OutcomePass, Expected: "boots", Actual: "boots", CreatedAt: time.Now().UTC()}))
	require.Contains(t, kitEmptyBlock(t, getHTMLBody(t, off, "/console/labs"), "feature-off"), "Nothing was deleted: 1 trial kept.")
	// The switch the link names is drawn on the page it leads to.
	_, on := newConsoleFeatures(t, featuresAll(true))
	require.Contains(t, getHTMLBody(t, on, "/console/settings?s=features"), `id="feature-diary"`)
}

// Every entry of the table can be drawn: an icon the console has, a sentence
// that ends, no dash, and a prompt only where an agent's tool can do it.
func TestKitEmpty_EveryStateIsWellFormed(t *testing.T) {
	for name, e := range emptyStates {
		require.NotEmpty(t, string(icon(e.Icon)), "%s: the console has no icon %q", name, e.Icon)
		for _, s := range []string{e.What, e.How} {
			if s == "" {
				continue
			}
			require.True(t, strings.HasSuffix(s, "."), "%s: %q ends with a period", name, s)
			require.False(t, consoleDash.MatchString(s), "%s: %q", name, s)
			require.NotContains(t, s, "chat model", name)
		}
		require.NotEmpty(t, e.What, name)
		got, err := emptyFor(name)
		require.NoError(t, err)
		require.Equal(t, name, got.ID)
	}
	scoped, err := emptyFor("mishaps", "No mishaps reported in example-ops.")
	require.NoError(t, err)
	require.Equal(t, "No mishaps reported in example-ops.", scoped.What)
	require.Equal(t, emptyStates["mishaps"].How, scoped.How)
	_, err = emptyFor("no-such-list")
	require.Error(t, err, "a name the table does not have fails the render")
}
