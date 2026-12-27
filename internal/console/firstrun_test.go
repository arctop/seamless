package console

// The first run's verified defects (plan:console-next, step G5): what a new
// owner reads on a default installation says one thing in one set of words,
// and a level only removes.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// A reset that leaves the level where it was never says "Switched to": the
// owner chose Basic on a server whose file says Basic, and what the reset
// changed is who decides the level. A reset that does change the level lands
// as any level change does.
func TestFirstrunLevelReset_SameLevelNeverSaysSwitched(t *testing.T) {
	reg := screenRegistry()
	same := redirectAfterLevelReset(reg, levelBasic, levelBasic, "/console/settings?s=experience")
	require.Equal(t, "/console/settings?notice="+url.QueryEscape("Staying on Basic. The level follows the config file again.")+"&s=experience", same)
	require.Equal(t, redirectAfterLevelChange(reg, levelStandard, "/console/interactions"),
		redirectAfterLevelReset(reg, levelAdvanced, levelStandard, "/console/interactions"), "another level: a level change like any other")
	require.Equal(t, "/console/?notice="+url.QueryEscape("Staying on Advanced. The level follows the config file again."),
		redirectAfterLevelReset(reg, levelAdvanced, levelAdvanced, "https://elsewhere.example/x"), "the return path passes the open-redirect guard")

	// Through the route: Basic picked on a Basic server stores the choice, and
	// Reset hands it back.
	db, mux := newConsoleLevel(t, config.Features{}, "basic")
	rr := postForm(mux, "/console/settings/level", "level=basic")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	_, overridden, _, _, err := store.ConsoleLevel(context.Background(), db, "basic")
	require.NoError(t, err)
	require.True(t, overridden, "the choice is stored, so Experience offers Reset")

	rr = postForm(mux, "/console/settings/level/reset", "return="+url.QueryEscape("/console/settings?s=experience"))
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, same, rr.Header().Get("Location"))
	require.NotContains(t, rr.Header().Get("Location"), "Switched")
	_, overridden, _, welcomed, err := store.ConsoleLevel(context.Background(), db, "basic")
	require.NoError(t, err)
	require.False(t, overridden, "the reset still clears the stored level")
	require.False(t, welcomed, "neither ends the getting-started path of an install no agent has reached")
	evs := levelEvents(t, db)
	require.Len(t, evs, 1, "and still records that the level went back to the file")
	require.Equal(t, map[string]any{"from": "basic", "to": "basic", "by": "console", "reset": true}, evs[0])
}

// "semantic recall off" says why in the owner's words, one sentence per
// cause, and the embedder's own error string never reaches Home.
func TestFirstrunHealth_RecallOffSaysItInTheOwnersWords(t *testing.T) {
	for _, tc := range []struct {
		name string
		emb  EmbeddingRuntime
		want string
	}{
		{"no provider set up", EmbeddingRuntime{Provider: "openai", Reason: "llm.NewEmbedder: openai selected but api_key is empty"}, embedOffFix},
		{"switched off here", EmbeddingRuntime{Provider: "openai", Reason: "switched off in the console Settings", OverriddenOff: true},
			"Switched off in this console. Search and recall use keywords only."},
		{"a config mistake", EmbeddingRuntime{Provider: "openai", Reason: "llm.NewEmbedder: llm.openai.base_url is not a URL", Misconfigured: true},
			"Search and recall use keywords only: the model settings in the config file have a mistake. Your setup says which."},
	} {
		require.Equal(t, tc.want, recallOffTitle(tc.emb), tc.name)
		for _, lvl := range config.ConsoleLevels {
			_, mux := newHealthConsole(t, lvl, tc.emb)
			body := getPeek(t, mux, "/console/").Body.String()
			require.Contains(t, body, `href="/console/settings?s=setup" title="`+tc.want+`"`, "%s at %s", tc.name, lvl)
			require.Contains(t, body, "semantic recall off", "%s at %s", tc.name, lvl)
			require.NotContains(t, body, tc.emb.Reason, "%s at %s: the program's reason stays off Home", tc.name, lvl)
			require.NotContains(t, body, "llm.NewEmbedder", "%s at %s", tc.name, lvl)
		}
	}
}

// peer_auth has one name in the console, Privacy's: "Seamless in its own
// account". The row of a feature that needs it says so in those words and
// links the guide Privacy's own step links, a page the docs site has.
func TestFirstrunFeatures_NeedsOwnAccountInPrivacysWordsWithTheGuide(t *testing.T) {
	require.Equal(t, "Seamless in its own account", ownAccountName)
	require.Equal(t, "Needs Seamless in its own account: until then this switch turns nothing on.", featureNeedsOwnAccount)

	_, mux := newConsole(t)
	row := getHTMLBody(t, mux, "/console/settings?s=features")
	start := strings.Index(row, `id="feature-warrants"`)
	require.GreaterOrEqual(t, start, 0)
	row = row[start:]
	row = row[:strings.Index(row, `<label class="set-switch">`)]
	require.Contains(t, row, `<p class="feature-row-needs">`+featureNeedsOwnAccount+
		` <a href="`+peerAuthGuide+`">How to set that up</a></p>`)
	require.NotContains(t, row, "peer_auth", "the row speaks Privacy's words, not the config key's")

	// Privacy says the same name on its layer, its Locked fence and its step,
	// and links the same guide.
	privacy := getHTMLBody(t, mux, "/console/settings?s=privacy")
	require.Contains(t, privacy, `<span class="nm">`+ownAccountName+`</span>`)
	require.Contains(t, privacy, `<span class="pv-needs">`+needsOwnAccount+`</span>`)
	require.Contains(t, privacy, `<a href="`+peerAuthGuide+`">`)

	// The link works: the guide is a page of Help.
	require.Equal(t, http.StatusOK, getPeek(t, mux, peerAuthGuide).Code)
}

// frProjects seeds a board with a project, a global memory and one memory an
// agent received, so every reach figure has something to say.
func frProjects(t *testing.T, lvl string) *http.ServeMux {
	t.Helper()
	db, mux := newConsoleLevel(t, config.Features{}, lvl)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, store.CreateProject(ctx, db, core.Project{
		ID: mustID(t), Slug: "example-ops", Name: "Example ops", CreatedAt: now, UpdatedAt: now,
	}))
	sessionID := mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{
		ID: sessionID, Name: "cc/board", ProjectSlug: "example-ops", Status: core.SessionActive,
		CreatedAt: now, UpdatedAt: now,
	}))
	reached := mustID(t)
	insertMemoryRow(t, db, reached, "deploy-order", "example-ops")
	insertMemoryRow(t, db, mustID(t), "rollback-drill", "example-ops")
	insertMemoryRow(t, db, mustID(t), "house-style", "")
	_, err := events.NewRecorder(db).Record(ctx, core.Event{
		Kind: core.EventInjected, SessionID: sessionID, ProjectSlug: "example-ops",
		Payload: map[string]any{"item_ids": []any{reached}},
	})
	require.NoError(t, err)
	return mux
}

// Projects at Basic offers no order by knowledge reach, which is where the
// board draws reach, and no way into the Context screen, which Basic hides;
// Standard adds the Reach sort, and only Advanced, where the Context screen is
// offered, links it. A level only removes: everything
// else on the board is there at every level, a hidden sort and window still
// answer by URL, and a JSON caller reads the same at every level.
func TestFirstrunProjects_LevelsOnlyRemoveReachAndTheWayIntoContext(t *testing.T) {
	reach := []string{
		"Memory reach", "Reach window", " = active memories that reached an agent",
		"% reach</span>", "reach &middot; 2 mem", "1 of 2 active memories reached an agent", "<strong>Global scope:</strong> 1 memory, 0 notes, reach 0%",
	}
	kept := []string{
		`class="project-summary-grid"`, "agent at work", "open tasks", "plans moving",
		"<strong>Global scope:</strong> 1 memory, 0 notes", `<article id="p-example-ops"`, "sort=name", "sort=favorites",
		"what each project knows",
	}
	const contextLink = `href="/console/settings?s=privacy#pv-crossings"`
	for _, tc := range []struct {
		level   string
		reach   bool
		context int
	}{
		{"basic", false, 0},
		{"standard", true, 0},
		{"advanced", true, 2},
	} {
		mux := frProjects(t, tc.level)
		for _, view := range []string{"activity", "family", "flat"} {
			plain := pbBoardHTML(t, getHTMLBody(t, mux, "/console/projects?w=all&group="+view))
			require.Equal(t, tc.reach, strings.Contains(plain, "sort=coverage"), "%s, %s view: the order that draws reach", tc.level, view)
			for _, r := range reach {
				require.NotContains(t, plain, r, "%s, %s view: reach is drawn in its own order alone", tc.level, view)
			}
			body := pbBoardHTML(t, getHTMLBody(t, mux, "/console/projects?w=all&sort=coverage&group="+view))
			for _, want := range kept {
				require.Contains(t, body, want, "%s, %s view", tc.level, view)
			}
			for _, r := range reach {
				if view != "family" && r == "% reach</span>" {
					continue // only a band of rows has figures of its own
				}
				require.Equal(t, tc.reach, strings.Contains(body, r), "%s, %s view: %q", tc.level, view, r)
			}
			require.Equal(t, tc.context, strings.Count(body, contextLink), "%s, %s view: the Context button and the shared-context line", tc.level, view)
			if !tc.reach {
				require.Contains(t, plain, `<div class="project-row-fig project-row-reach"><strong>2</strong><span>memories</span></div>`,
					"%s, %s view: the row keeps its memory count", tc.level, view)
				require.NotContains(t, body, "n/a", "%s, %s view", tc.level, view)
			}
			if tc.context == 0 {
				require.Contains(t, body, `<div class="project-global-line" title=`, "%s, %s view: the shared-context line stays, as text", tc.level, view)
			}
		}
		// Hidden, not locked: the sort and the window a level does not offer
		// still answer by URL.
		rr := getPeek(t, mux, "/console/projects?sort=coverage&w=7d")
		require.Equal(t, http.StatusOK, rr.Code, tc.level)

		var data projectsData
		getJSON(t, mux, "/console/projects?format=json&group=flat&w=all", &data)
		require.True(t, data.HasReach, tc.level)
		require.Equal(t, 50, data.Flat[0].ReachRate, "%s: a JSON caller reads the same at every level", tc.level)
		require.Equal(t, "1 memory, 0 notes, reach 0%", data.Global.Line, tc.level)
	}

	// The rows and bands carry the page's gate: one level, the registry's.
	var standard, advanced int
	for _, sf := range surfaces {
		if sf.Template != "projects.html" {
			continue
		}
		switch sf.Min {
		case levelStandard:
			standard++
		case levelAdvanced:
			advanced++
		}
	}
	require.Equal(t, 1, standard, "one Standard surface on Projects: the Reach sort")
	require.Equal(t, 1, advanced, "one Advanced surface on Projects: the links to how knowledge crosses projects")
	require.False(t, projectsShowReach(levelBasic, "coverage"))
	require.True(t, projectsShowReach(levelStandard, "coverage"))
	require.True(t, projectsShowReach(levelAdvanced, "coverage"))
	require.False(t, projectsShowReach(levelAdvanced, "recent"))
	contextScreen, ok := screenByID("context")
	require.True(t, ok)
	require.Equal(t, levelAdvanced, contextScreen.Min, "the links follow the level that offers a project's Context tab")
}

// Who may apply a gardener proposal has one name on the three surfaces that
// say it as a chip: the Gardener screen, the Settings menu and Your setup.
// It is the switch's own ("Agents may apply proposals"), and never "Proposes
// only" while agents may apply.
func TestFirstrunGardener_WhoAppliesHasOneName(t *testing.T) {
	on := config.Gardener{Enabled: true, IntervalMinutes: 60}
	for _, tc := range []struct {
		sw   gardenerSwitches
		want string
	}{
		{gardenerSwitches{AgentsMayApply: true}, "Agents may apply"},
		{gardenerSwitches{AgentsMayApply: false}, "Only you apply"},
	} {
		require.Equal(t, tc.want, gardenerWhoApplies(tc.sw))
		contract := gardenerContract(tc.sw)
		require.Equal(t, tc.want, contract.Badge, "the Gardener screen's chip")
		require.False(t, contract.Auto)
		require.Equal(t, sectionState{Word: tc.want, Tone: "quiet"}, gardenerState(on, tc.sw), "the Settings menu's chip")
		setup := settingsData{Gardener: on, GardenerSwitches: gardenerPanel{gardenerSwitches: tc.sw}}.SetupGardener()
		require.Len(t, setup.Chips, 1)
		require.Equal(t, strings.ToLower(tc.want), setup.Chips[0].Word, "Your setup's chip, in that row's lower case")
	}

	// Rendered at the defaults, where agents may apply: the same words on
	// each page, and "Proposes only" on none.
	c := gsConsole(t, on, "basic")
	gardenerPage := getHTMLBody(t, c.mux, "/console/gardener")
	require.Regexp(t, `<span class="gardener-contract-badge">[^\n]*Agents may apply</span>`, gardenerPage)
	settings := getHTMLBody(t, c.mux, "/console/settings?s=setup")
	require.Contains(t, ssRow(t, settings, "gardener"), ssChip("Agents may apply", "quiet"))
	require.Contains(t, settings, `<span class="badge compact quiet">agents may apply</span>`)
	for _, page := range []string{gardenerPage, settings} {
		require.NotContains(t, page, "Proposes only")
	}

	// With agents barred the three change together.
	require.NoError(t, store.SetGardenerOverride(context.Background(), c.db, config.GardenerOverride{AgentsMayApply: new(false)}))
	gardenerPage = getHTMLBody(t, c.mux, "/console/gardener")
	require.Regexp(t, `<span class="gardener-contract-badge">[^\n]*Only you apply</span>`, gardenerPage)
	settings = getHTMLBody(t, c.mux, "/console/settings?s=setup")
	require.Contains(t, ssRow(t, settings, "gardener"), ssChip("Only you apply", "quiet"))
	require.Contains(t, settings, `<span class="badge compact quiet">only you apply</span>`)
}

// The sign-in pages have heads of their own, and preload the two faces they
// show above the fold exactly as the layout does: after the stylesheet, by the
// link the stylesheet's @font-face names, so the browser asks for them beside
// the stylesheet instead of after it has read it.
func TestFirstrunSignIn_PagesPreloadTheTwoFaces(t *testing.T) {
	_, mux := newConsole(t)
	req := httptest.NewRequest(http.MethodGet, "/console/", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	layout := do(mux, req)
	require.Equal(t, http.StatusOK, layout.Code)
	want := fontsPreloadRe.FindAllString(layout.Body.String(), -1)
	require.Equal(t, []string{
		`<link rel="preload" href="` + staticLink(t, "fonts/instrument-sans.woff2") + `" as="font" type="font/woff2" crossorigin>`,
		`<link rel="preload" href="` + staticLink(t, "fonts/fraunces.woff2") + `" as="font" type="font/woff2" crossorigin>`,
	}, want, "the layout's own preloads")

	sc := signinNewConsole(t, nil)
	browser := signinNewBrowser(t)
	pages := map[string]string{
		"the key's sign-in page":     do(mux, httptest.NewRequest(http.MethodGet, "/console/login", nil)).Body.String(),
		"the passkey sign-in page":   sc.do(browser, browser.request(t, http.MethodGet, "/console/login", nil)).Body.String(),
		"the add-a-passkey page":     sc.do(browser, browser.request(t, http.MethodGet, "/console/passkeys/add", nil)).Body.String(),
		"the sign-in page, an error": do(mux, httptest.NewRequest(http.MethodGet, "/console/login?error=1", nil)).Body.String(),
	}
	for name, body := range pages {
		head, _, found := strings.Cut(body, "</head>")
		require.True(t, found, name)
		require.Equal(t, want, fontsPreloadRe.FindAllString(head, -1), "%s preloads the layout's two faces", name)
		require.Len(t, fontsPreloadRe.FindAllString(body, -1), len(want), "%s: a font is preloaded from the head", name)
		sheet := strings.Index(head, `<link rel="stylesheet"`)
		require.GreaterOrEqual(t, sheet, 0, name)
		for _, link := range want {
			require.Greater(t, strings.Index(head, link), sheet, "%s: the preloads follow the stylesheet", name)
		}
	}
}

// On a touch browser the sign-in fields are 16px or larger, the size under
// which a phone zooms the page when a field takes focus, and they get there
// through a size token, never a size written out (TestBudgetTypeSizes).
func TestFirstrunSignIn_TouchFieldsDoNotZoomThePage(t *testing.T) {
	css := string(consoleCSS)
	px := func(token string) float64 {
		t.Helper()
		m := regexp.MustCompile(regexp.QuoteMeta(token) + `:\s*([0-9.]+)px`).FindStringSubmatch(css)
		require.NotNil(t, m, "%s is a size of the type scale", token)
		v, err := strconv.ParseFloat(m[1], 64)
		require.NoError(t, err)
		return v
	}
	base := regexp.MustCompile(`(?s)\n\.login-card input \{[^}]*font-size:\s*var\((--text-[a-z0-9]+)\)`).FindStringSubmatch(css)
	require.NotNil(t, base, "the sign-in fields take their size from the type scale")
	require.Less(t, px(base[1]), 16.0, "with a pointer the fields keep the console's small mono size")

	touch := regexp.MustCompile(`@media \(hover: none\) \{ \.login-card input \{ font-size: var\((--text-[a-z0-9]+)\); \} \}`).FindStringSubmatch(css)
	require.NotNil(t, touch, "a touch browser gets its own size for the sign-in fields")
	require.GreaterOrEqual(t, px(touch[1]), 16.0, "%s is under the size a phone zooms at", touch[1])
	require.Greater(t, strings.Index(css, touch[0]), strings.Index(css, base[0]), "the touch rule follows the rule it overrides")
	for _, later := range regexp.MustCompile(`(?s)\.login-card[^{}]*input[^{}]*\{[^}]*\}`).FindAllString(css[strings.Index(css, touch[0])+len(touch[0]):], -1) {
		require.NotContains(t, later, "font-size", "no later rule sets the fields' size back: %s", later)
	}

	// Both sign-in pages draw their fields inside the card the rule names.
	_, mux := newConsole(t)
	login := do(mux, httptest.NewRequest(http.MethodGet, "/console/login", nil)).Body.String()
	card := strings.Index(login, `class="login-card`)
	require.GreaterOrEqual(t, card, 0)
	require.Greater(t, strings.Index(login, `<input id="key" name="key" type="password"`), card, "the key field is in the card")
}
