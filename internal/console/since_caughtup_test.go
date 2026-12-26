package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
)

// snStamp reads the owner's last-seen stamp.
func snStamp(t *testing.T, db *sql.DB) (time.Time, bool) {
	t.Helper()
	at, found, err := store.LastSeen(context.Background(), db)
	require.NoError(t, err)
	return at, found
}

// snMove records a task.transition of task at at and sets the task's row to
// status, as tasks_update, a claim or a release does.
func snMove(t *testing.T, db *sql.DB, task, project string, at time.Time, payload map[string]any, status core.TaskStatus) {
	t.Helper()
	ctx := context.Background()
	_, err := events.NewRecorder(db).Record(ctx, core.Event{
		ID: mustID(t), TS: at, Kind: core.EventTaskTransition, ProjectSlug: project, ItemID: task, Payload: payload,
	})
	require.NoError(t, err)
	var closed any
	if status.Closed() {
		closed = core.FormatTime(at)
	}
	_, err = db.ExecContext(ctx, `UPDATE tasks SET status = ?, updated_at = ?, closed_at = ? WHERE id = ?`,
		string(status), core.FormatTime(at), closed, task)
	require.NoError(t, err)
}

// snBriefSpan is which span Home's briefing tells ("caught-up", "long",
// "never" or "too-old"), "" on a page with no briefing.
func snBriefSpan(body string) string {
	m := regexp.MustCompile(`data-home-brief="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// Two browsers share one stamp: Caught up pressed in one moves the server's
// stamp, and the next page of any other browser counts from it. The press
// answers with the follow contract's notice and returns to the page it was
// pressed on; a press for a moment before the stamp writes nothing and says
// so.
func TestSinceCaughtUp_TwoBrowsersShareOneStamp(t *testing.T) {
	db, mux := newConsole(t)
	opSession(t, db, "example-ops", "cc/first")
	opTask(t, db, "example-ops", "rotate the staging key", nil)
	before := time.Now().UTC()

	first := getHTMLBody(t, mux, "/console/")
	require.Equal(t, "never", snBriefSpan(first), "no stamp yet: the page says so")
	require.Contains(t, first, "Press Caught up once you have read this")
	require.Contains(t, first, `<form class="home-caught" method="post" action="/console/since">`)
	require.Regexp(t, `<input type="hidden" name="at" value="[^"]+">`, first, "the form says what the page shows")
	_, found := snStamp(t, db)
	require.False(t, found, "drawing a page moves nothing")

	// The first browser presses Caught up.
	rr := ndPost(mux, "/console/since", url.Values{"next": {"/console/plans?sort=recent"}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Equal(t, "/console/plans?sort=recent&notice=Caught+up.", rr.Header().Get("Location"))
	stamp, found := snStamp(t, db)
	require.True(t, found)
	require.False(t, stamp.Before(before.Truncate(time.Millisecond)), "the press marks now")

	// A second browser, with nothing of the first but the sign-in, sees it.
	req := httptest.NewRequest(http.MethodGet, "/console/", nil)
	req.AddCookie(consoleCookie())
	second := do(mux, req)
	require.Equal(t, http.StatusOK, second.Code)
	require.Equal(t, "caught-up", snBriefSpan(second.Body.String()), "the second browser's page counts from the stamp the first set")
	require.Regexp(t, `[Ss]ince you caught up <time [^>]*datetime="`+regexp.QuoteMeta(stamp.UTC().Format("2006-01-02T15:04:05")), second.Body.String())
	require.NotContains(t, second.Body.String(), "Press Caught up once")

	// With the follow header the redirect is named, not followed.
	rr = ndPost(mux, "/console/since", url.Values{"next": {"/console/plans"}}, true)
	require.Equal(t, http.StatusNoContent, rr.Code)
	require.Equal(t, "/console/plans?notice=Caught+up.", rr.Header().Get("X-Seam-Location"))
	later, _ := snStamp(t, db)
	require.False(t, later.Before(stamp))

	// A caller that showed an older state marks that moment; before the
	// stamp it writes nothing.
	rr = ndPost(mux, "/console/since", url.Values{"at": {core.FormatTime(before.Add(-time.Hour))}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, "/console/?notice="+url.QueryEscape("Already caught up through a later moment."), rr.Header().Get("Location"))
	kept, _ := snStamp(t, db)
	require.True(t, kept.Equal(later), "the stamp never moves back")
}

// The JSON answer says the stamp in force, whether the press moved it, and
// the stamp it replaced: what an undo would put back.
func TestSinceCaughtUp_JSONNamesWhatItReplaced(t *testing.T) {
	db, mux := newConsole(t)
	post := func(form url.Values) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/console/since?format=json", strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rr := do(mux, req)
		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
		return out
	}
	hourAgo := time.Now().UTC().Add(-time.Hour)
	task := opTask(t, db, "example-ops", "closed an hour ago", nil)
	snMove(t, db, task, "example-ops", hourAgo, map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	out := post(url.Values{"at": {core.FormatTime(hourAgo.Add(-time.Hour))}})
	require.Equal(t, true, out["moved"])
	require.NotContains(t, out, "previous", "the first press replaced nothing")
	stamp, _ := snStamp(t, db)
	require.True(t, stamp.Equal(hourAgo), "seen through the moment sent: the stamp stands at the first thing after it")

	out = post(url.Values{})
	require.Equal(t, true, out["moved"])
	prev, err := time.Parse(time.RFC3339Nano, out["previous"].(string))
	require.NoError(t, err)
	require.True(t, prev.Equal(hourAgo))
}

// An at that is no time, one in the future, and one that would leave a stamp
// older than the span the console counts, are refused by name and move
// nothing.
func TestSinceCaughtUp_RefusesAnAtItCannotUse(t *testing.T) {
	db, mux := newConsole(t)
	old := opTask(t, db, "example-ops", "closed long ago", nil)
	snMove(t, db, old, "example-ops", time.Now().UTC().Add(-91*24*time.Hour), map[string]any{"to": "done", "from": "open"}, core.TaskDone)
	for _, at := range []string{"yesterday", "12", core.FormatTime(time.Now().Add(time.Hour)),
		core.FormatTime(time.Now().Add(-92 * 24 * time.Hour))} {
		rr := ndPost(mux, "/console/since", url.Values{"at": {at}}, false)
		require.Equal(t, http.StatusBadRequest, rr.Code, at)
		require.Contains(t, rr.Body.String(), "at must be", at)
		_, found := snStamp(t, db)
		require.False(t, found, at)
	}
}

// The origin check: a cookie-authenticated press must prove it came from
// this origin; the bearer key, which no page can attach, skips the check.
func TestSinceCaughtUp_OriginCheck(t *testing.T) {
	db, mux := newConsole(t)
	cookie := func(dress func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8081/console/since", strings.NewReader(""))
		req.AddCookie(consoleCookie())
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		dress(req)
		return do(mux, req)
	}
	for name, dress := range map[string]func(*http.Request){
		"no origin header at all":      func(*http.Request) {},
		"another port of this host":    func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"another site":                 func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"an Origin of another port":    func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8899") },
		"an Origin of another machine": func(r *http.Request) { r.Header.Set("Origin", "http://example.test:8081") },
	} {
		rr := cookie(dress)
		require.Equal(t, http.StatusForbidden, rr.Code, name)
		_, found := snStamp(t, db)
		require.False(t, found, "%s: nothing is stamped", name)
	}
	require.Equal(t, http.StatusSeeOther, cookie(func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8081") }).Code,
		"an Origin of this host and port passes")
	_, found := snStamp(t, db)
	require.True(t, found)

	// No sign-in at all never reaches the handler.
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8081/console/since", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	require.NotEqual(t, http.StatusOK, do(mux, req).Code)
	require.NotEqual(t, http.StatusNoContent, do(mux, req).Code)
}

// What the owner has seen is the owner's to say: an agent's process and a
// paired device are refused, and nothing is stamped; the owner's terminal,
// key and browser move the stamp.
func TestSinceCaughtUp_IsTheOwnersHands(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	for _, caller := range uohCallers(t) {
		if caller.owner {
			continue
		}
		rr := uohPost(t, c.mux, caller, "/console/since", "")
		uohRequireRefused(t, rr, caller, caller.name)
		_, found := snStamp(t, c.db)
		require.False(t, found, caller.name)
	}
	for _, caller := range uohCallers(t) {
		if !caller.owner {
			continue
		}
		rr := uohPost(t, c.mux, caller, "/console/since", "")
		require.Equal(t, http.StatusSeeOther, rr.Code, "%s: %s", caller.name, rr.Body.String())
		_, found := snStamp(t, c.db)
		require.True(t, found, caller.name)
	}
}
