package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Home's address is also the answer safeNext gives for an address it refuses.
// nextAddress tells the two apart, for every route that has a page of its own
// to fall back on: a form posted from Home comes back to Home, and a form
// that names no console page goes to the route's own.
func TestHomeReturn_HomeIsAnAddressAndNotNoAddress(t *testing.T) {
	for raw, want := range map[string]struct {
		next string
		ok   bool
	}{
		homePath:                       {homePath, true},
		" /console/ ":                  {homePath, true},
		"/console/?notice=x":           {"/console/?notice=x", true},
		"/console/inbox/gates:01A":     {"/console/inbox/gates:01A", true},
		"":                             {homePath, false},
		"/console":                     {homePath, false},
		"/elsewhere":                   {homePath, false},
		"//example.com/":               {homePath, false},
		"/console//example.com":        {homePath, false},
		"https://example.com/console/": {homePath, false},
	} {
		next, ok := nextAddress(raw)
		require.Equal(t, want.next, next, raw)
		require.Equal(t, want.ok, ok, raw)
	}
}

// Every owner POST that takes a return address, posted from Home, lands on
// Home with its notice; with no address it lands where it did before.
func TestHomeReturn_EveryRouteComesBackToHome(t *testing.T) {
	land := func(t *testing.T, mux *http.ServeMux, action, field, next string, extra url.Values) string {
		t.Helper()
		form := url.Values{}
		for k, v := range extra {
			form[k] = v
		}
		if next != "" {
			form.Set(field, next)
		}
		req := httptest.NewRequest(http.MethodPost, action, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+testKey)
		rr := do(mux, req)
		require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
		u, err := url.Parse(rr.Header().Get("Location"))
		require.NoError(t, err)
		return u.Path
	}
	for _, tc := range []struct {
		name, field, fallback string
		notice                bool
		seed                  func(t *testing.T, c *ndConsole) (action string, extra url.Values)
	}{
		{"a star", "next", "/console/projects", false, func(t *testing.T, c *ndConsole) (string, url.Values) {
			pvProject(t, c.db, "example-ops", "Ops")
			return "/console/favorites/project/example-ops", url.Values{"favorite": {"1"}}
		}},
		{"Mark reviewed", "return", mishapsPath, true, func(t *testing.T, c *ndConsole) (string, url.Values) {
			seedMishapFleet(t, c.db)
			return "/console/mishaps/reviewed", nil
		}},
		{"a cleared gate", "next", "/console/tasks/", true, func(t *testing.T, c *ndConsole) (string, url.Values) {
			id := gmAsk(t, c.db)
			return "/console/tasks/" + id + "/gate/clear", url.Values{"mark": {gmMark(t, c.db, id)}, "note": {"yes"}}
		}},
		{"a released claim", "next", "/console/tasks/", true, func(t *testing.T, c *ndConsole) (string, url.Values) {
			return "/console/tasks/" + ndFixture(t, c).lapsedID + "/release", nil
		}},
		{"an approved plan", "next", "/console/plans/", false, func(t *testing.T, c *ndConsole) (string, url.Values) {
			ndFixture(t, c)
			return "/console/plans/rate-limits/approve?project=example-ops", nil
		}},
		{"an approved lock", "next", "/console/locks", true, func(t *testing.T, c *ndConsole) (string, url.Values) {
			return "/console/locks/" + ndFixture(t, c).lock.ID + "/approve", nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := ndNew(t, "advanced", ndAllOn)
			action, extra := tc.seed(t, c)
			require.Equal(t, homePath, land(t, c.mux, action, tc.field, homePath, extra))
			c = ndNew(t, "advanced", ndAllOn)
			action, extra = tc.seed(t, c)
			require.True(t, strings.HasPrefix(land(t, c.mux, action, tc.field, "", extra), tc.fallback), "no address: its own page")
			c = ndNew(t, "advanced", ndAllOn)
			action, extra = tc.seed(t, c)
			require.True(t, strings.HasPrefix(land(t, c.mux, action, tc.field, "https://example.com/", extra), tc.fallback), "a refused address: its own page")
		})
	}
}

// Caught up is Home's own button, and lands on Home with or without an
// address; an access decision made from Home comes back to it.
func TestHomeReturn_CaughtUpAndAccess(t *testing.T) {
	db, mux := newConsole(t)
	opSession(t, db, "example-ops", "cc/first")
	require.Contains(t, getHTMLBody(t, mux, homePath), `<input type="hidden" name="next" value="/console/">`)
	for _, body := range []string{"", "next=/console/"} {
		rr := postForm(mux, "/console/since", body)
		require.Equal(t, http.StatusSeeOther, rr.Code)
		require.True(t, strings.HasPrefix(rr.Header().Get("Location"), "/console/?notice="), rr.Header().Get("Location"))
	}

	access := func(next string) string {
		req := httptest.NewRequest(http.MethodPost, "/console/access/x", strings.NewReader(url.Values{"next": {next}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := httptest.NewRecorder()
		afterAccessWrite(rr, req, nil, "Done.")
		return rr.Header().Get("Location")
	}
	require.Equal(t, "/console/?notice=Done.", access(homePath))
	require.Equal(t, "/console/access?notice=Done.", access(""))
	require.Equal(t, "/console/access?notice=Done.", access("https://example.com/"))
}

// An event's page leads back to the stream that lists it: the interaction
// stream for a call or an injection, Now for a domain event, never Home,
// which lists none.
func TestHomeReturn_AnEventLeadsBackToItsStream(t *testing.T) {
	href, label := eventReturnLink(core.Event{Kind: core.EventMemoryWritten})
	require.Equal(t, "/console/now", href)
	require.Equal(t, "Now", label)
	href, _ = eventReturnLink(core.Event{Kind: core.EventInjected})
	require.Equal(t, "/console/interactions", href)
}

// The level forms: Home's getting-started path, Settings and a hidden screen all come
// back to an address that shows them.
func TestHomeReturn_ALevelChangeKeepsTheOwnerOnHome(t *testing.T) {
	db, mux := newConsole(t)
	rr := postForm(mux, "/console/settings/level", "level=basic&return=/console/")
	require.Equal(t, "/console/?notice=Switched+to+Basic.", rr.Header().Get("Location"))
	rr = postForm(mux, "/console/settings/level", "level=standard&return="+url.QueryEscape(homeItemsPath+"/gates:01A"))
	require.Equal(t, homeItemsPath+"/gates:01A?notice=Switched+to+Standard.", rr.Header().Get("Location"), "an open item is Home at every level")
	lvl, _, _, _, err := store.ConsoleLevel(context.Background(), db, "advanced")
	require.NoError(t, err)
	require.Equal(t, "standard", lvl)
}
