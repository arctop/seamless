package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
	"github.com/arctop/seamless/internal/update"
)

// Tests of Settings' frame (settings_frame.go): the sections that were screens
// of their own are drawn beside the one list, their addresses open them, and
// nothing that decides moved.

// settingsSectionIDs is the registry's order.
func settingsSectionIDs() []string {
	var ids []string
	for _, sec := range settingsSections {
		ids = append(ids, sec.ID)
	}
	return ids
}

// everywhereSections is the sections every deployment has.
func everywhereSections() []string {
	return slices.DeleteFunc(settingsSectionIDs(), deploymentSection)
}

// visibleSettingsSections is what the list offers at lvl with no fence
// standing, on a server with neither approvers nor paired devices.
func visibleSettingsSections(lvl level) []settingsSection {
	return slices.DeleteFunc(slices.Clone(settingsSections), func(sec settingsSection) bool {
		return deploymentSection(sec.ID) || lvl < sec.Min
	})
}

var sfRowRe = regexp.MustCompile(`data-section-link="([a-z]+)"`)

// sfRows is the sections a page's list has, in its order.
func sfRows(page string) []string {
	var out []string
	for _, m := range sfRowRe.FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return out
}

// The list is one list: at each level, on every section's page, the same rows
// in the registry's order, the open one marked, each with its state, and the
// foot naming what the levels above add.
func TestSettingsFrame_OneListOnEverySection(t *testing.T) {
	for _, lvl := range allLevels() {
		_, mux := newConsoleLevel(t, config.Features{}, lvl.String())
		var want []string
		for _, sec := range visibleSettingsSections(lvl) {
			want = append(want, sec.ID)
		}
		var states []string
		for _, id := range want {
			page := getPeek(t, mux, "/console/settings?s="+id).Body.String()
			require.Equal(t, want, sfRows(page), "%s at %s", id, lvl)
			require.Regexp(t, `data-section-link="`+id+`" class="active" aria-current="page"`, page, "%s at %s", id, lvl)
			require.Equal(t, 1, strings.Count(page, `data-section-link="`+id+`"`))
			require.NotContains(t, page, "data-level-banner", "%s at %s", id, lvl)
			require.Contains(t, page, `<h1><svg`, "one title, Settings'")
			require.Equal(t, 1, strings.Count(page, "<h1"), "%s: one h1", id)
			var got []string
			for _, w := range want {
				got = append(got, regexp.MustCompile(`data-section-state>([^<]*)<`).FindString(ssRow(t, page, w)))
				require.NotEmpty(t, got[len(got)-1], "%s has a state on %s's page", w, id)
			}
			if states == nil {
				states = got
			}
			require.Equal(t, states, got, "%s at %s: every page reads the states alike", id, lvl)

			more := regexp.MustCompile(`(?s)<p class="settings-subnav-more">.*?</p>`).FindString(page)
			for _, sec := range settingsSections {
				above := sec.Min > lvl
				require.Equal(t, above && !deploymentSection(sec.ID), strings.Contains(more, sec.Label), "%s at %s: %q", sec.Label, lvl, more)
			}
		}
	}
}

// A section above the level opens under the banner and is in the list while
// it is the one open; Families is there at every level while its feature is
// on or a fence stands.
func TestSettingsFrame_AboveTheLevel(t *testing.T) {
	_, mux := newConsoleLevel(t, config.Features{}, "basic")
	for _, id := range []string{"system", "privacy", "families", "engine"} {
		page := getPeek(t, mux, "/console/settings?s="+id).Body.String()
		sec, _ := settingsSectionByID(id)
		require.Contains(t, page, `data-level-banner="settings:`+id+`"`)
		require.Contains(t, page, "<strong>"+sec.Label+"</strong>")
		require.Contains(t, sfRows(page), id, "the open one is listed")
	}

	_, on := newConsoleLevel(t, config.Features{FamilyFences: true}, "basic")
	page := getPeek(t, on, "/console/settings?s=families").Body.String()
	require.NotContains(t, page, "data-level-banner")
	require.Contains(t, sfRows(getPeek(t, on, "/console/settings").Body.String()), "families")
	require.NotContains(t, sfRows(getPeek(t, mux, "/console/settings").Body.String()), "families")
}

// The addresses the five had: a browser is sent to the section with its
// query, a client that asks for JSON gets the answer it always got, and a
// family's page below the address is where it was.
func TestSettingsFrame_TheOldAddressesOpenTheSections(t *testing.T) {
	_, mux := newApproversConsole(t)
	_, _, paired := deviceConsole(t)
	for _, id := range []string{"system", "privacy", "families", "approvers", "devices"} {
		m := mux
		if id == "devices" {
			m = paired
		}
		sec, _ := settingsSectionByID(id)
		rr := getPeek(t, m, sec.Path)
		require.Equal(t, http.StatusFound, rr.Code, id)
		require.Equal(t, "/console/settings?s="+id, rr.Header().Get("Location"))
		rr = getPeek(t, m, sec.Path+"?notice=Saved.&kind=fence")
		require.Equal(t, "/console/settings?s="+id+"&notice=Saved.&kind=fence", rr.Header().Get("Location"), "the query rides along")

		req := httptest.NewRequest(http.MethodGet, sec.Path, nil)
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("Accept", "application/json")
		js := do(m, req)
		require.Equal(t, http.StatusOK, js.Code, id)
		require.Contains(t, js.Header().Get("Content-Type"), "json", id)
		require.Equal(t, js.Body.String()[:1], "{", id)

		page := getPeek(t, m, sec.Href())
		require.Equal(t, http.StatusOK, page.Code, id)
		require.Contains(t, page.Body.String(), "<title>Settings \u00b7 "+sec.Label, "%s: the window's title", id)
	}

	// No address of the two exists where the server has neither.
	_, plain := newConsole(t)
	for _, id := range []string{"approvers", "devices"} {
		sec, _ := settingsSectionByID(id)
		require.Equal(t, http.StatusNotFound, getPeek(t, plain, sec.Path).Code)
		require.Equal(t, http.StatusNotFound, getPeek(t, plain, sec.Href()).Code)
	}
	rr := getPeek(t, plain, "/console/settings?s=nope")
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.NotContains(t, rr.Body.String(), "devices", "the refusal names no section this server has not")
	require.Contains(t, rr.Body.String(), "privacy")
}

// Devices and Approvers are listed where the server has them, at every level,
// and named nowhere else; the pages that hold a queue close the list.
func TestSettingsFrame_OnlyWhatTheDeploymentHas(t *testing.T) {
	for _, lvl := range config.ConsoleLevels {
		_, plain := newConsoleLevel(t, featuresAll(true), lvl)
		page := getPeek(t, plain, "/console/settings").Body.String()
		for _, id := range []string{"devices", "approvers"} {
			require.NotContains(t, sfRows(page), id, lvl)
		}
		require.NotContains(t, page, "data-section-page", "no queue of its own")

		lc := signinNewLockedConsole(t, func(cfg *Config) { cfg.Level = lvl })
		code, page := lc.get(t, "/console/settings?s=approvers", "")
		require.Equal(t, http.StatusOK, code)
		require.Contains(t, sfRows(page), "approvers", lvl)
		require.NotContains(t, sfRows(page), "devices", lvl)
		require.Contains(t, page, `<a href="/console/access" data-section-page="access"`)
		require.Contains(t, ssRow(t, page, "locked"), "1 locked")
	}
	_, _, paired := deviceConsole(t)
	page := getPeek(t, paired, "/console/settings?s=experience").Body.String()
	require.Contains(t, sfRows(page), "devices")
	require.NotContains(t, sfRows(page), "approvers")
}

// The g keys the five screens had open their sections, from any page: the
// sidebar's hidden rows carry them, and every one a server has.
func TestSettingsFrame_TheKeysKeepTheirLetters(t *testing.T) {
	lc := signinNewLockedConsole(t, func(cfg *Config) { cfg.Level = "standard" })
	_, page := lc.get(t, "/console/", "")
	row := func(href, key string) string {
		return `<a href="` + regexp.QuoteMeta(href) + `" data-jump="[^"]*" data-hint="[^"]*" data-key="` + key + `"`
	}
	for id, key := range map[string]string{"system": "y", "privacy": "v", "families": "z", "approvers": "k"} {
		require.Regexp(t, row("/console/settings?s="+id, key), page, id)
	}
	_, _, paired := deviceConsole(t)
	require.Regexp(t, row("/console/settings?s=devices", "c"), getPeek(t, paired, "/console/").Body.String())
	_, labs := newConsoleLevel(t, config.Features{Research: true}, "standard")
	require.Regexp(t, row("/console/labs", "x"), getPeek(t, labs, "/console/").Body.String(), "Trials' letter opens Labs")
	_, basic := newConsoleLevel(t, config.Features{Research: true}, "basic")
	home := getPeek(t, basic, "/console/").Body.String()
	for _, key := range []string{"y", "v", "x", "l"} {
		require.NotContains(t, home, `data-key="`+key+`"`, "Basic lists neither, and gives no key")
	}
}

// Every lookup the owner makes in Settings is two clicks from the sidebar, at
// each level that has it: the sidebar's Settings, then the row of the list.
func TestSettingsFrame_TheFiveLookupsAreTwoClicksAway(t *testing.T) {
	for _, tc := range []struct {
		name, section, answer string
		min                   level
	}{
		{"lock a project", lockedSection, `data-lock-need="`, levelBasic},
		{"turn on the Diary", "features", `id="feature-diary"`, levelBasic},
		{"what the briefing contains", "briefing", `id="briefing-recipe"`, levelStandard},
		{"back up now", "backups", `id="backups"`, levelBasic},
		{"the version", "setup", "0.7.2", levelBasic},
	} {
		for _, lvl := range allLevels() {
			if lvl < tc.min {
				continue
			}
			on := true
			_, mux := ssConsole(t, lvl.String(), nil, &fakeBackups{base: config.Backup{Auto: &on}})
			require.Contains(t, getPeek(t, mux, "/console/").Body.String(), `<a href="/console/settings"`, "%s at %s: one click", tc.name, lvl)
			require.Contains(t, sfRows(getPeek(t, mux, "/console/settings").Body.String()), tc.section, "%s at %s: two", tc.name, lvl)
			require.Contains(t, getPeek(t, mux, "/console/settings?s="+tc.section).Body.String(), tc.answer, "%s at %s", tc.name, lvl)
		}
	}
}

// What a lock needs is said before the owner starts, and only the lock page
// locks: the section holds no form and no ceremony.
func TestSettingsLocked_SaysWhatALockNeeds(t *testing.T) {
	ctx := context.Background()
	need := regexp.MustCompile(`data-lock-need="([a-z]+)"`)
	needs := func(page string) []string {
		var out []string
		for _, m := range need.FindAllStringSubmatch(page, -1) {
			out = append(out, m[1])
		}
		return out
	}

	// One account, nothing fenced: the account is what comes first.
	db, mux := newConsoleLevel(t, config.Features{}, "basic")
	_, err := store.EnsureProject(ctx, db, "example-ops", "example-ops")
	require.NoError(t, err)
	page := getPeek(t, mux, "/console/settings?s=locked").Body.String()
	require.Equal(t, []string{"now", "todo", "todo"}, needs(page))
	require.Contains(t, page, `href="`+peerAuthGuide+`"`)
	require.NotContains(t, page, "/console/lock/", "no lock page exists here")
	require.Contains(t, page, `/console/projects/example-ops?tab=overview#isolation`)

	// A fenced project is ready, and still cannot be locked here.
	require.NoError(t, store.SetProjectIsolation(ctx, db, "example-ops", core.IsolationConfidential))
	page = getPeek(t, mux, "/console/settings?s=locked").Body.String()
	require.Equal(t, []string{"now", "todo", "done"}, needs(page))
	require.Contains(t, page, `data-lock-project="example-ops"`)
	require.NotContains(t, page, "/console/lock/")

	// peer_auth: the locked project unlocks, the ready one has its button, and
	// a passkey is what is missing until one is added.
	lc := signinNewLockedConsole(t, func(cfg *Config) { cfg.Level = "basic" })
	lockable(t, lc)
	_, page = lc.get(t, "/console/settings?s=locked", "")
	require.Equal(t, []string{"done", "now", "done"}, needs(page))
	require.Contains(t, page, `href="/console/unlock/`+lockedSlug+`"`)
	require.Contains(t, page, `href="/console/lock/`+lockableSlug+`"`)
	require.Contains(t, page, `href="/console/settings?s=approvers"`)
	require.NotContains(t, page, lockedSecret)
	section := page[strings.Index(page, `id="locked-projects"`):]
	require.NotContains(t, section[:strings.Index(section, "</main>")], "<form", "the lock page decides, not the list")
}

// lockNeeds marks one step as the next, and never one after another that is
// missing.
func TestLockNeeds_OneIsNext(t *testing.T) {
	for _, tc := range []struct {
		own              bool
		passkeys, fenced int
		want             []string
	}{
		{false, 0, 0, []string{"now", "todo", "todo"}},
		{false, 3, 0, []string{"now", "todo", "todo"}},
		{true, 0, 0, []string{"done", "now", "todo"}},
		{true, 1, 0, []string{"done", "done", "now"}},
		{true, 0, 2, []string{"done", "now", "done"}},
		{true, 2, 1, []string{"done", "done", "done"}},
	} {
		var got []string
		needs := lockNeeds(tc.own, "example-daemon", tc.passkeys, tc.fenced)
		for _, n := range needs {
			got = append(got, n.State)
		}
		require.Equal(t, tc.want, got, "%+v", tc)
		require.Equal(t, slices.Contains(got, "now"), lockedPanel{Needs: needs}.Missing())
	}
}

// A mutation a section's page posts comes back to the section: its handler
// redirects to the old address, and the address keeps the notice.
func TestSettingsFrame_APostComesBackToItsSection(t *testing.T) {
	db, mux := newConsole(t)
	for _, slug := range []string{"example-web", "example-api"} {
		_, err := store.EnsureProject(context.Background(), db, slug, slug)
		require.NoError(t, err)
	}
	form := url.Values{"return": {"/console/settings?s=families"}, "name": {"product"}, "members": {"example-web", "example-api"}}
	req := httptest.NewRequest(http.MethodPost, "/console/families/save", strings.NewReader(form.Encode()))
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := do(mux, req)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	at, err := url.Parse(rr.Header().Get("Location"))
	require.NoError(t, err)
	next := getPeek(t, mux, at.RequestURI())
	for next.Code == http.StatusFound {
		next = getPeek(t, mux, next.Header().Get("Location"))
	}
	require.Equal(t, http.StatusOK, next.Code)
	body := next.Body.String()
	require.Contains(t, body, "Family &#34;product&#34; created.")
	require.Contains(t, body, `data-section-link="families" class="active"`)
}

// sfService is a console whose Service the test holds: cfg over a fresh
// database, an API key ("-" for none) and an event log.
func sfService(t *testing.T, cfg Config) (*http.ServeMux, *Service) {
	t.Helper()
	if cfg.Level == "" {
		cfg.Level = "advanced"
	}
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	cfg.DB, cfg.Events, cfg.DataDir = db, events.NewRecorder(db), t.TempDir()
	switch cfg.APIKey {
	case "":
		cfg.APIKey = testKey
	case "-":
		cfg.APIKey = ""
	}
	svc, err := New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return mux, svc
}

// sfHold leaves one write held for the owner.
func sfHold(t *testing.T, svc *Service) {
	t.Helper()
	require.NoError(t, store.InsertHeldWrite(context.Background(), svc.cfg.DB, store.HeldWrite{ID: mustID(t), CreatedAt: time.Now(),
		Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mustID(t), Project: "example-ops", Name: "held-rule",
		MemoryKind: core.KindGotcha, Reasons: []string{"session.tainted"}, Content: "body"}))
}

// Home's health line names the part that needs the owner and links to its
// section; what the line or the queue says already is not said twice, and a
// part that runs is not named at all.
func TestPartsInTrouble_AreWhatSystemMarks(t *testing.T) {
	now := time.Now()
	failing := releaseStatus(now)
	failing.CheckError = &update.CheckError{Kind: update.CheckErrorUnavailable, Message: "offline", Since: now, Count: 3}
	available := releaseStatus(now)
	available.Available = true
	on := true
	for _, tc := range []struct {
		name  string
		build func(t *testing.T) (*http.ServeMux, *Service)
		want  []string
		facts []string
	}{
		{"nothing", func(t *testing.T) (*http.ServeMux, *Service) { return sfService(t, Config{}) }, nil, nil},
		{"no key", func(t *testing.T) (*http.ServeMux, *Service) { return sfService(t, Config{APIKey: "-"}) }, []string{"mcp"},
			[]string{"MCP refuses every call"}},
		{"embeddings misconfigured", func(t *testing.T) (*http.ServeMux, *Service) {
			return sfService(t, Config{Embedding: EmbeddingRuntime{Misconfigured: true, Reason: "no key"}})
		}, []string{"embeddings"}, nil},
		{"an update check failed", func(t *testing.T) (*http.ServeMux, *Service) {
			return sfService(t, Config{Updates: &fakeUpdates{status: failing}})
		}, []string{"updates"}, []string{"the last update check failed"}},
		{"an update waits", func(t *testing.T) (*http.ServeMux, *Service) {
			return sfService(t, Config{Updates: &fakeUpdates{status: available}})
		}, []string{"updates"}, nil},
		{"backups fail", func(t *testing.T) (*http.ServeMux, *Service) {
			fb := &fakeBackups{base: config.Backup{Auto: &on}}
			fb.status.Failures, fb.status.FailingSince = 2, now.Add(-26*time.Hour)
			return sfService(t, Config{Backups: fb})
		}, []string{"backups"}, []string{"backups are failing"}},
		{"a hook failed", func(t *testing.T) (*http.ServeMux, *Service) {
			mux, svc := sfService(t, Config{})
			_, err := svc.cfg.Events.Record(context.Background(), core.Event{Kind: core.EventHookError, Payload: map[string]any{"error": "x"}})
			require.NoError(t, err)
			return mux, svc
		}, []string{"hooks"}, []string{"1 hook call failed in the last 24 hours"}},
		{"screening holds a write", func(t *testing.T) (*http.ServeMux, *Service) {
			mux, svc := sfService(t, Config{Features: config.Features{Screening: true}})
			sfHold(t, svc)
			return mux, svc
		}, []string{"screening"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, svc := tc.build(t)
			ctx := context.Background()
			var ids []string
			for _, p := range svc.partsInTrouble(ctx, now) {
				ids = append(ids, p.ID)
				require.NotEmpty(t, p.Label)
				require.NotEmpty(t, p.Href, p.ID)
			}
			require.Equal(t, tc.want, ids)
			// The System section's own marks: the same parts, in its order.
			var marked []string
			for _, p := range svc.systemData(ctx, now).Parts {
				if p.State == partWarn {
					marked = append(marked, p.ID)
					require.NotEmpty(t, p.Why, "%s is never marked without its reason", p.ID)
					require.NotNil(t, p.Fix, p.ID)
					require.NotEmpty(t, p.Fix.Label, p.ID)
					require.Regexp(t, `^(#part-|/console/)`, p.Fix.Href, "%s: and a link that mends or explains it", p.ID)
				}
			}
			require.ElementsMatch(t, tc.want, marked, "the section draws the same parts as needing attention")

			var facts []string
			for _, f := range svc.partFacts(ctx, now) {
				facts = append(facts, f.Text)
				require.Contains(t, f.Href, "/console/", f.Text)
			}
			require.Equal(t, tc.facts, facts)

			state := systemState(svc.partsInTrouble(ctx, now))
			require.Equal(t, len(tc.want) == 0, state.Word == "Running")
		})
	}
}

// At a level that hides the section the line says at which one it is.
func TestPartFacts_NameTheLevelOfAHiddenSection(t *testing.T) {
	mux, svc := sfService(t, Config{Level: "basic"})
	_, err := svc.cfg.Events.Record(context.Background(), core.Event{Kind: core.EventHookError, Payload: map[string]any{"error": "x"}})
	require.NoError(t, err)
	home := getPeek(t, mux, "/console/").Body.String()
	require.Contains(t, home, "1 hook call failed in the last 24 hours (Standard)")
	require.Contains(t, home, `href="/console/settings?s=system#part-hooks"`)
	setLevel(t, svc.cfg.DB, "standard")
	home = getPeek(t, mux, "/console/").Body.String()
	require.Contains(t, home, "1 hook call failed in the last 24 hours")
	require.NotContains(t, home, "in the last 24 hours (Standard)")
	require.Contains(t, getPeek(t, mux, "/console/settings?s=system").Body.String(), `id="part-hooks"`, "the link lands on the part's row")
	require.Contains(t, ssRow(t, getPeek(t, mux, "/console/settings").Body.String(), "system"), "Needs you")
}
