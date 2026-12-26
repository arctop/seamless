package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/ownerneeds"
)

// Attention on the desktop (plan:console-next I4, attention.go): the count
// beyond the page, from one count. What a browser does with it (the title
// over a swap, two hidden tabs, one request a minute) was checked in a
// browser; these hold the frame it works from, the words, and the limits the
// scripts keep.

// atAsks reads attention.js's table: kind -> its words, screen and link.
func atAsks(t *testing.T) map[string]struct{ Text, Href, Label string } {
	t.Helper()
	table := lvBetween(t, string(attentionJS), "  var ASKS = {", "  };")
	out := map[string]struct{ Text, Href, Label string }{}
	for _, m := range regexp.MustCompile(`(?m)^    '([a-z-]+)': \{ text: '([^']+)', href: '([^']+)', label: '([^']+)' \},?$`).FindAllStringSubmatch(table, -1) {
		out[m[1]] = struct{ Text, Href, Label string }{m[2], m[3], m[4]}
	}
	require.Len(t, out, strings.Count(table, "\n")-1, "every line of the table reads")
	return out
}

// Every kind the count holds has its fixed words and the screen that acts on
// it, and no other kind has: one list, kept by the console's needs table, the
// count (ownerneeds) and the toasts' words.
func TestAttention_EveryKindHasItsWordsAndItsScreen(t *testing.T) {
	asks := atAsks(t)
	var said, table []string
	for kind := range asks {
		said = append(said, kind)
	}
	for kind := range needBadges {
		table = append(table, kind)
	}
	require.ElementsMatch(t, ownerneeds.Kinds, table)
	require.ElementsMatch(t, ownerneeds.Kinds, said)
	require.Equal(t, gateClearedByOwner, ownerneeds.Owner, "who a gate on the owner names")

	routes := consoleGETRoutes(t)
	for kind, ask := range asks {
		require.Contains(t, routes, ask.Href, "%s opens a screen that exists", kind)
		require.True(t, strings.HasSuffix(ask.Text, "."), "%s: a sentence", kind)
	}
}

// atCounts asks for the frame once, as a hidden tab does.
func atCounts(t *testing.T, do func(*http.Request) *httptest.ResponseRecorder, req *http.Request) (navBadgeFrame, string) {
	t.Helper()
	req.Header.Set("Accept", "application/json")
	rr := do(req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, "application/json; charset=utf-8", rr.Header().Get("Content-Type"))
	require.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
	var frame navBadgeFrame
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &frame))
	return frame, rr.Body.String()
}

func atKeyed(target string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	return req
}

func atSum(needs map[string]int) int {
	n := 0
	for _, count := range needs {
		n += count
	}
	return n
}

var atQueueRe = regexp.MustCompile(`<span class="count"[^>]*data-badge="queue"[^>]*>(\d+)</span>`)

// One count: the kinds of the frame add up to the sidebar's queue badges,
// which the title and the icon show (navigation.js's waitingNow), and to the
// Overview's head. The request a hidden tab makes answers the bytes the
// stream carries, from one function, and ends.
func TestAttention_OneCount(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	doIt := func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }
	frame, body := atCounts(t, doIt, atKeyed("/console/events?feed=counts"))
	require.Equal(t, map[string]int{ownerneeds.Held: 1, ownerneeds.Locks: 1, ownerneeds.Gates: 1, ownerneeds.Plans: 1,
		ownerneeds.Lapsed: 1, ownerneeds.Unclaimed: 1}, frame.Needs)

	drawn := 0
	page := getHTMLBody(t, c.mux, "/console/")
	for _, m := range atQueueRe.FindAllStringSubmatch(rfNavRe.FindString(page), -1) {
		drawn += int(m[1][0] - '0')
		require.Len(t, m[1], 1)
	}
	require.Equal(t, atSum(frame.Needs), drawn, "the sidebar")
	require.Equal(t, drawn, ncRead(t, c.mux).NeedsTotal, "the Overview's head")
	require.True(t, frame.Waiting)
	require.Contains(t, page, "<title>Overview &middot; Seamless</title>", "a page names itself alone: the count is the browser's to add")

	srv := httptest.NewServer(c.mux)
	t.Cleanup(srv.Close)
	stream := &rfStream{db: c.db, mux: c.mux}
	stream.open(t, "/console/events", true)
	require.Equal(t, sseRecentEvent, stream.next(t, 5*time.Second).Event)
	counts := stream.next(t, 5*time.Second)
	require.Equal(t, sseCountsEvent, counts.Event)
	require.Equal(t, counts.Data, body, "the stream's own bytes")
}

// The frame counts what its sidebar offers, at Basic too: what waits for the
// owner on a screen of a higher level puts that screen into the sidebar (a
// lock declaration, needs_level_test.go), so the frame, the badges and the
// title are one number, and what nothing waits on stays out of both.
func TestAttention_AFrameCountsWhatItsSidebarOffers(t *testing.T) {
	c := ndNew(t, "basic", ndAllOn)
	ndFixture(t, c)
	frame, _ := atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
	drawn := 0
	for _, badge := range rfBadges(frame.Links) {
		if m := atQueueRe.FindStringSubmatch(badge); m != nil {
			drawn += int(m[1][0] - '0')
		}
	}
	require.Positive(t, drawn)
	require.Equal(t, drawn, atSum(frame.Needs))
	require.Contains(t, frame.Links, "/console/locks")
	require.Equal(t, 1, frame.Needs[ownerneeds.Locks])

	_, err := c.db.ExecContext(context.Background(), `UPDATE repo_locks SET state = 'active' WHERE state = 'requested'`)
	require.NoError(t, err)
	frame, _ = atCounts(t, func(r *http.Request) *httptest.ResponseRecorder { return do(c.mux, r) }, atKeyed("/console/events?feed=counts"))
	require.NotContains(t, frame.Links, "/console/locks", "no declaration waits: Repo locks is a Standard screen again")
	require.NotContains(t, frame.Needs, ownerneeds.Locks)
}

// A browser that is signed out is told so in one answer the script can read:
// 401, and it stops. Nothing of the count is in it.
// A frame may carry a link this page's sidebar has no row for yet (a screen
// that shows once something waits there): only a patch adds the row, and a
// hidden tab gets none. Its queue counts from the frame until then. Each frame
// says it anew, and a patch, which brings the whole nav, ends it.
func TestAttention_ALinkTheSidebarLacksStillCounts(t *testing.T) {
	nav := string(navigationJS)
	lvInOrder(t, lvBody(t, nav, "function syncBadges(frame) {"),
		"holder.innerHTML = frame.links;",
		"syncCount(links[i], fresh);", "fresh.remove();", "return;", // one the sidebar has counts there alone
		"offNav = holder.content;",
		"sayWaiting();")
	require.Contains(t, lvBody(t, nav, "function waitingNow() {"), `if (offNav) offNav.querySelectorAll('.count[data-badge="queue"]').forEach(add);`)
	lvInOrder(t, lvBody(t, nav, "function syncNav(currentNav, freshNav) {"), "offNav = null;", "navShape(currentNav) !== navShape(freshNav)")
}

func TestAttention_ASignedOutBrowserGetsNoCount(t *testing.T) {
	c := ndNew(t, "advanced", ndAllOn)
	ndFixture(t, c)
	req := httptest.NewRequest(http.MethodGet, "/console/events?feed=counts", nil)
	req.Header.Set("Accept", "application/json")
	rr := do(c.mux, req)
	require.Equal(t, http.StatusUnauthorized, rr.Code)
	require.NotContains(t, rr.Body.String(), "needs")
	req = httptest.NewRequest(http.MethodGet, "/console/events?feed=counts", nil)
	require.Equal(t, http.StatusSeeOther, do(c.mux, req).Code)
}

// atRows is every row of table, for telling that nothing in it moved.
func atRows(t *testing.T, db *sql.DB, table string) [][]string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT * FROM `+table+` ORDER BY 1`) //nolint:gosec // the test's own table names
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var out [][]string
	for rows.Next() {
		vals, into := make([]sql.NullString, len(cols)), make([]any, len(cols))
		for i := range vals {
			into[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(into...))
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = v.String
		}
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

// Under locked projects the count is read through the request's own handle:
// a locked project's gate counts once this browser has unlocked it and not
// before, as its badges do, and the frame names no project and no title. The
// request is no sign that the owner is there: it moves no setting (the
// last-seen stamp is one), and extends no unlock.
func TestAttention_ALockedProjectCountsOnlyUnlockedAndNothingMoves(t *testing.T) {
	lc := newLockedConsole(t)
	const asked = "sign the ledger close"
	for _, project := range []string{lockedSlug, openSlug} {
		ndTask(t, lc.db, core.Task{ProjectSlug: project, Title: lockedSecret + " " + asked, Kind: core.TaskKindGate,
			Gate: core.TaskGate{Who: "owner", What: asked}})
	}
	unlock := lc.unlockByTerminal(t)
	settings, unlocks := atRows(t, lc.db, "settings"), atRows(t, lc.db, "console_unlocks")
	require.NotEmpty(t, unlocks)

	for _, tc := range []struct {
		name, cookie string
		want         int
	}{{"locked", "", 1}, {"unlocked", unlock, 2}} {
		frame, body := atCounts(t, lc.do, lc.browser(http.MethodGet, "/console/events?feed=counts", tc.cookie, nil))
		require.Equal(t, map[string]int{ownerneeds.Gates: tc.want}, frame.Needs, tc.name)
		for _, secret := range []string{lockedSlug, lockedSecret, asked, openSlug} {
			require.NotContains(t, body, secret, tc.name)
		}
	}
	require.Equal(t, settings, atRows(t, lc.db, "settings"))
	require.Equal(t, unlocks, atRows(t, lc.db, "console_unlocks"))
}

// A lease that runs out records no event. The stream counts again as it does,
// so an open page still hears of the claim: the frame comes with no event
// before it.
func TestAttention_ALapsedClaimIsCountedWithNoEvent(t *testing.T) {
	c := rfConsole(t)
	lease := time.Now().UTC().Add(2 * time.Second)
	ndTask(t, c.db, core.Task{ProjectSlug: "example-ops", Title: "Move the exporter", Status: core.TaskInProgress,
		ClaimedBy: "01HOLDER", LeaseExpiresAt: &lease})
	c.open(t, "/console/events", true)
	require.Equal(t, sseRecentEvent, c.next(t, 5*time.Second).Event)
	require.Empty(t, rfCounts(t, c.mux, c.next(t, 5*time.Second)).Needs, "the claim is live")

	lapsed := rfCounts(t, c.mux, c.next(t, 15*time.Second))
	require.True(t, time.Now().After(lease), "never before the lease is over")
	require.Equal(t, map[string]int{ownerneeds.Lapsed: 1}, lapsed.Needs)
	require.True(t, lapsed.Waiting)
}

// The page's own scripts keep the count out of a page's name: one function
// writes the title, and what reads or sets a name goes through it. The rest
// is attention.js, which no page loads by itself: SeamAttend asks for it once
// something waits, or as the page goes out of sight.
func TestAttention_TheCountIsInTheTitleAndNeverInAName(t *testing.T) {
	nav := string(navigationJS)
	require.Contains(t, lvBody(t, nav, "function tabTitle(name) {"), "(waiting ? '(' + waiting + ') ' : '') + pageName")
	for name, js := range map[string][]byte{"navigation.js": navigationJS, "library.js": libraryJS, "panel.js": panelJS,
		"shell.js": shellJS, "attention.js": attentionJS, "search.js": searchJS, "interactions.js": interactionsJS} {
		writes := 0
		if name == "navigation.js" {
			writes = 1
		}
		require.Len(t, regexp.MustCompile(`document\.title = `).FindAllString(string(js), -1), writes, "%s: only tabTitle writes the title", name)
	}
	require.Contains(t, string(shellJS), "remember(location.pathname, window.SeamConsole ? window.SeamConsole.title() : document.title);")

	_, mux := newConsole(t)
	link := staticLink(t, "attention.js")
	page := cspInlined(t, getHTMLBody(t, mux, "/console/"))
	require.NotContains(t, page, `<script src="`+link, "no page loads it by itself")
	// The script is a file, so the page hands it the link as markup.
	require.Contains(t, getHTMLBody(t, mux, "/console/"), ` data-attention="`+link+`"></script>`, "SeamAttend names this build's file")
	require.Contains(t, page, "s.src = src;")
	require.Contains(t, page, "(false, document.currentScript.getAttribute('data-attention'));")
	require.Less(t, strings.Index(page, "window.SeamAttend ="), strings.Index(page, "navigation.js"), "before the script that calls it")
	require.Contains(t, getHTMLBody(t, mux, "/console/settings?s=experience"), `<script src="`+link)
}

// atBody is the block head opens in attention.js.
func atBody(t *testing.T, head string) string {
	t.Helper()
	return lvBody(t, string(attentionJS), head)
}

// The hidden watch keeps no connection and makes at most one request a
// minute, from the one tab that holds the lock, after asking the other tabs
// whether one is in sight. A request is given up in ten seconds, a failure
// doubles the wait, and a browser that is signed out stops. Without Web Locks
// (plain http from another computer) nothing is asked, and nothing stands in
// for them.
func TestAttention_TheHiddenWatchKeepsItsLimits(t *testing.T) {
	js := string(attentionJS)
	require.GreaterOrEqual(t, lvConst(t, js, "ASK_EVERY"), 60000)
	require.Equal(t, 10000, lvConst(t, js, "ASK_TIMEOUT"))
	require.Greater(t, lvConst(t, js, "ASK_MOST"), lvConst(t, js, "ASK_EVERY"))
	for _, held := range []string{"EventSource", "WebSocket", "setInterval", "XMLHttpRequest", "sendBeacon", "serviceWorker"} {
		require.NotContains(t, js, held, "a hidden page holds no connection and no clock")
	}
	require.Equal(t, 1, strings.Count(js, "fetch("), "one request, in one place")

	require.Contains(t, atBody(t, "function stand() {"), "if (place || !navigator.locks) return;")
	lvInOrder(t, atBody(t, "function stand() {"), "navigator.locks.request('seamless-watch'", "wait = ASK_EVERY; again();")
	require.Contains(t, js, "function again() { clearTimeout(timer); timer = setTimeout(tick, wait); }")
	lvInOrder(t, atBody(t, "function tick() {"), "inSight().then(", "if (seen) { looked(); again(); return; }", "ask(mine);")
	require.Equal(t, 2, strings.Count(js, "ask(mine)"), "asked from tick and nowhere else")
	ask := atBody(t, "function ask(mine) {")
	lvInOrder(t, ask, "setTimeout(function () { stop.abort(); }, ASK_TIMEOUT)", "fetch('/console/events?feed=counts', {",
		"Accept: 'application/json'", "redirect: 'manual'", "signal: stop.signal",
		"out = answer.status === 401 || answer.type === 'opaqueredirect';", "shell.syncBadges(frame);",
		"wait = Math.min(wait * 2, ASK_MOST);", "if (!out && place === mine) again();")
	lvInOrder(t, atBody(t, "function sight() {"), "if (document.hidden) { stand(); return; }", "leave();")
}

// A notification is off until the owner turns it on, in this browser: the
// permission is asked for by the click on Settings' button and nowhere else.
// It says the toast's fixed words, one a kind until the owner looks, and only
// while no console tab is in sight.
func TestAttention_NotificationsAreAskedForAndFixed(t *testing.T) {
	js := string(attentionJS)
	require.Equal(t, 1, strings.Count(js, "requestPermission("))
	lvInOrder(t, lvBody(t, js, "document.addEventListener('click', function (event) {"),
		"event.target.closest('[data-notify-set]')", "if (!button) return;", "Notification.requestPermission().then(")
	require.NotContains(t, string(navigationJS)+string(shellJS)+lvTemplate(t, "layout.html"), "Notification.", "no other script asks or shows")
	require.Contains(t, atBody(t, "function notifying() {"), "Notification.permission === 'granted' && localStorage.getItem(NOTIFY) === 'on'")
	require.Equal(t, 1, strings.Count(js, "new Notification("))
	lvInOrder(t, atBody(t, "function notify(kind) {"), "if (!ASKS[kind] || notes[kind]) return;",
		"new Notification('Seamless', { body: ASKS[kind].text, tag: 'seamless-' + kind })", "window.focus();", "act(ASKS[kind].href);")
	require.Contains(t, atBody(t, "function say(rose) {"), "if (document.hidden && done && notifying()) {", "from the one tab that asks for all")
	require.NotContains(t, js, "innerHTML")
}

// The Settings row draws every state it can be in, hidden, for the script to
// show the one that is true; until then it says that it needs the script. The
// blocked state says how to undo it, and the plain-http one why.
func TestAttention_SettingsRow(t *testing.T) {
	_, mux := newConsole(t)
	page := getHTMLBody(t, mux, "/console/settings?s=experience")
	row := lvBetween(t, page, `<div class="experience-row" id="experience-notify"`, "Turn off</button>")
	states := regexp.MustCompile(`<span data-notify-state="([a-z]+)"( hidden)?>([^<]+)</span>`).FindAllStringSubmatch(row, -1)
	var drawn []string
	for _, m := range states {
		drawn = append(drawn, m[1])
		require.Equal(t, m[1] != "none", m[2] != "", "%s: only the state without script shows before one", m[1])
	}
	require.Equal(t, []string{"none", "off", "on", "denied", "insecure", "unsupported"}, drawn)
	for _, state := range drawn[1:] {
		require.Contains(t, atBody(t, "function row() {"), "'"+state+"'", "the script can say %s", state)
	}
	require.Contains(t, row, `data-notify-state="off" data-notify-set="on" hidden>Turn on</button>`)
	require.Contains(t, row, `data-notify-state="on" data-notify-set="off" hidden>Turn off`)
	require.Contains(t, row, "set Notifications to Allow, and reload this page.")
	require.Contains(t, row, "only over https or on the computer that runs Seamless.")
	require.NotContains(t, row, "<form", "the server keeps nothing of it")
	require.Contains(t, string(consoleCSS), ".experience-row > .btn[hidden] { display: none; }")
}

// The icon is the favicon's own mark with the number on it, drawn in the page
// as a data URL, which the content security policy to come allows
// (img-src 'self' data:); at nothing it is the file again.
func TestAttention_TheIconIsTheFaviconsMark(t *testing.T) {
	js := string(attentionJS)
	mark := atBody(t, "function mark() {")
	svg := string(faviconSVG)
	for _, d := range regexp.MustCompile(` d="([^"]+)"`).FindAllStringSubmatch(svg, -1) {
		require.Contains(t, mark, `d="`+d[1]+`"`)
	}
	for _, fill := range regexp.MustCompile(`#[0-9a-f]{6}`).FindAllString(svg, -1) {
		require.Contains(t, mark, fill)
	}
	require.Contains(t, mark, "!n ? plain : 'data:image/svg+xml,' + encodeURIComponent(")
	require.Contains(t, mark, "n > 99 ? ''", "past 99 a dot")
	require.Len(t, regexp.MustCompile(`'M[^']+'`).FindAllString(lvBetween(t, js, "  var DIGITS = [", "  ];"), -1), 10, "the ten digits")
	require.NotContains(t, js, "<text", "no font decides how it looks")
	require.NotContains(t, js, "canvas")
	require.Contains(t, mark, "shell.waiting()", "the title's own number")
	drawn, err := url.PathUnescape(mark)
	require.NoError(t, err)
	require.False(t, slices.ContainsFunc([]string{"http://", "https://"}, func(s string) bool {
		return strings.Contains(strings.ReplaceAll(drawn, "http://www.w3.org/2000/svg", ""), s)
	}), "nothing of another origin")
}
