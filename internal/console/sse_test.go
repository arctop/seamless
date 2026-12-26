package console

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

func TestSSE_StreamsRecordedEvents(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)

	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/console/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")

	// Headers are flushed after Subscribe + the ": connected" write, so the
	// subscription is live now; record an event and read its data frame.
	_, err = rec.Record(context.Background(), core.Event{
		Kind: core.EventMemoryWritten, Payload: map[string]any{"name": "watcher-race"},
	})
	require.NoError(t, err)

	dataLine := sseFirstRow(t, resp.Body)
	require.NotEmpty(t, dataLine, "expected a data frame")
	require.Contains(t, dataLine, "memory.written")
	require.Contains(t, dataLine, "watcher-race")
}

func TestSSE_InteractionsFeedFiltersKinds(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)

	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/console/events?feed=interactions", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// memory.written is not an interaction kind -> no frame; tool.call -> a frame.
	_, err = rec.Record(context.Background(), core.Event{Kind: core.EventMemoryWritten, Payload: map[string]any{"name": "skip-me"}})
	require.NoError(t, err)
	_, err = rec.Record(context.Background(), core.Event{Kind: core.EventToolCall, Payload: map[string]any{"tool": "recall"}})
	require.NoError(t, err)

	dataLine := sseFirstRow(t, resp.Body)
	require.NotEmpty(t, dataLine, "expected an interaction data frame")
	require.Contains(t, dataLine, "tool.call")
	require.NotContains(t, dataLine, "memory.written")
	require.NotContains(t, dataLine, "skip-me")
}

// sseFirstRow reads body up to the first event row and returns its data line,
// stepping over the build event every stream opens with.
func sseFirstRow(t *testing.T, body io.Reader) string {
	t.Helper()
	sc := bufio.NewScanner(body)
	for sc.Scan() {
		line := sc.Text()
		if line == "event: "+sseBuildEvent {
			require.True(t, sc.Scan())
			continue
		}
		if strings.HasPrefix(line, "data:") {
			return line
		}
	}
	return ""
}

// Every stream opens by naming this daemon's build, as a named event (so a
// page's onmessage never sees it), right after it subscribes: a tab that
// reconnects after an upgrade learns of the new build from it even when it
// fetches nothing on its own (layout.html).
func TestSSE_StreamOpensWithTheBuild(t *testing.T) {
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/console/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	sc := bufio.NewScanner(resp.Body)
	var got []string
	for len(got) < 5 && sc.Scan() {
		got = append(got, sc.Text())
	}
	require.Equal(t, []string{": connected", "", "event: build", "data: " + consoleBuild, ""}, got)
}

func TestSSE_UnauthorizedRedirects(t *testing.T) {
	_, mux := newConsole(t)
	rr := do(mux, httptest.NewRequest(http.MethodGet, "/console/events", nil))
	require.Equal(t, http.StatusSeeOther, rr.Code)
}

// ---- The page frames (plan:console-next G6) ---------------------------------

// rfFrame is one event of a stream: its name ("" for a row) and its data.
type rfFrame struct{ Event, Data string }

// rfStream is a console with write screening on (so a held write is a badge)
// and an event stream open on it.
type rfStream struct {
	db     *sql.DB
	rec    *events.Recorder
	mux    *http.ServeMux
	frames <-chan rfFrame
}

// rfConsole builds the console rfStream reads.
func rfConsole(t *testing.T) *rfStream {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rec := events.NewRecorder(db)
	svc, err := New(Config{DB: db, Events: rec, APIKey: testKey, Level: "advanced", Features: config.Features{Screening: true}})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return &rfStream{db: db, rec: rec, mux: mux}
}

// open opens the stream at target and returns once it is live. asPage asks
// for it the way a browser's EventSource does.
func (c *rfStream) open(t *testing.T, target string, asPage bool) {
	t.Helper()
	srv := httptest.NewServer(c.mux)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+target, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+testKey)
	if asPage {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)

	frames := make(chan rfFrame, 256)
	c.frames = frames
	go func() {
		defer close(frames)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		var f rfFrame
		got := false
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if got {
					frames <- f
				}
				f, got = rfFrame{}, false
			case strings.HasPrefix(line, "event: "):
				f.Event, got = strings.TrimPrefix(line, "event: "), true
			case strings.HasPrefix(line, "data: "):
				f.Data, got = strings.TrimPrefix(line, "data: "), true
			}
		}
	}()
	first := c.next(t, 10*time.Second)
	require.Equal(t, sseBuildEvent, first.Event, "every stream opens with the build")
}

// next returns the stream's next frame, failing after wait.
func (c *rfStream) next(t *testing.T, wait time.Duration) rfFrame {
	t.Helper()
	select {
	case f, ok := <-c.frames:
		require.True(t, ok, "the stream ended early")
		return f
	case <-time.After(wait):
		t.Fatal("no frame from the stream")
		return rfFrame{}
	}
}

// quiet requires that the stream sends nothing for d.
func (c *rfStream) quiet(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case f := <-c.frames:
		t.Fatalf("an unexpected frame: %+v", f)
	case <-time.After(d):
	}
}

// record records an event now.
func (c *rfStream) record(t *testing.T, e core.Event) {
	t.Helper()
	_, err := c.rec.Record(context.Background(), e)
	require.NoError(t, err)
}

// hold puts one write in the held queue: the Held badge, a queue.
func (c *rfStream) hold(t *testing.T) {
	t.Helper()
	require.NoError(t, store.InsertHeldWrite(context.Background(), c.db, store.HeldWrite{
		ID: mustID(t), Op: store.HeldOpWrite, Tool: "memory_write", ItemKind: core.ItemKindMemory, ItemID: mustID(t),
		Project: "example-ops", Name: "held-rule", MemoryKind: core.KindConstraint, Reasons: []string{"outside-text"},
		Content: "a held body",
	}))
}

var (
	rfNavRe   = regexp.MustCompile(`(?s)<nav class="nav"[^>]*>.*?</nav>`)
	rfLinkRe  = regexp.MustCompile(`(?s)<a href="([^"]+)"[^>]*>(.*?)</a>`)
	rfCountRe = regexp.MustCompile(`<span class="count"[^>]*>[^<]*</span>`)
)

// rfBadges maps each link in html to its badge as drawn ("" for none). A
// place's row and its first screen's link share an address: the row's counts.
func rfBadges(html string) map[string]string {
	out := map[string]string{}
	for _, m := range rfLinkRe.FindAllStringSubmatch(html, -1) {
		if out[m[1]] == "" {
			out[m[1]] = rfCountRe.FindString(m[2])
		}
	}
	return out
}

// rfPageBadges is what a page's own sidebar draws now: its badges, link by
// link, and whether the nav is marked waiting.
func rfPageBadges(t *testing.T, mux *http.ServeMux) (badges map[string]string, waiting bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/console/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set(liveHeader, "1")
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code)
	nav := rfNavRe.FindString(rr.Body.String())
	require.NotEmpty(t, nav)
	open := nav[:strings.Index(nav, ">")]
	return rfBadges(nav), strings.Contains(open, " data-waiting")
}

// rfCounts decodes a counts frame and requires that it carries exactly what
// a page's sidebar draws now: every link that can carry a badge, each with
// the page's own markup for it, the icon aside, and the page's waiting mark.
func rfCounts(t *testing.T, mux *http.ServeMux, f rfFrame) navBadgeFrame {
	t.Helper()
	require.Equal(t, sseCountsEvent, f.Event)
	var frame navBadgeFrame
	require.NoError(t, json.Unmarshal([]byte(f.Data), &frame))
	require.NotContains(t, frame.Links, "<svg", "the page keeps its icons: none travels")
	page, waiting := rfPageBadges(t, mux)
	sent := rfBadges(frame.Links)
	require.NotEmpty(t, sent)
	for href, badge := range sent {
		drawn, ok := page[href]
		require.True(t, ok, "the frame names %s, which the sidebar has", href)
		require.Equal(t, drawn, badge, "%s: the badge is the page's own", href)
	}
	for href, drawn := range page {
		if drawn != "" {
			require.Contains(t, sent, href, "every badge the sidebar draws travels")
		}
	}
	require.Equal(t, waiting, frame.Waiting)
	return frame
}

// A stream asked for as an event stream, which is how a browser's
// EventSource asks, opens with the build, then the recent frame, then the
// badges. Any other reader gets the build and the rows, as before, and so
// does the Interactions feed.
func TestSSE_PageFramesOpenAPagesStream(t *testing.T) {
	c := rfConsole(t)
	c.record(t, core.Event{Kind: core.EventMemoryWritten, Payload: map[string]any{"name": "before-the-stream"}})
	c.open(t, "/console/events", true)

	before := time.Now().UnixMilli()
	recent := c.next(t, 5*time.Second)
	require.Equal(t, sseRecentEvent, recent.Event)
	var frame recentFrame
	require.NoError(t, json.Unmarshal([]byte(recent.Data), &frame))
	require.Contains(t, frame.Groups, eventGroupOf(core.EventMemoryWritten))
	require.InDelta(t, before, frame.Now, 60_000, "the frame says the daemon's time")

	rfCounts(t, c.mux, c.next(t, 5*time.Second))

	// The rows follow, unnamed, as they always did, each naming the group
	// that sorts its kind; a kind no group sorts names none.
	c.record(t, core.Event{Kind: core.EventNoteWritten, Payload: map[string]any{"slug": "a-row"}})
	row := c.next(t, 5*time.Second)
	require.Empty(t, row.Event)
	var sorted map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.Data), &sorted))
	require.Equal(t, "note.written", sorted["kind"])
	require.Equal(t, eventGroupOf(core.EventNoteWritten), sorted["group"])
	c.record(t, core.Event{Kind: core.EventFeaturesChanged})
	var unsorted map[string]any
	require.NoError(t, json.Unmarshal([]byte(c.next(t, 5*time.Second).Data), &unsorted))
	require.Equal(t, "settings.features_changed", unsorted["kind"])
	require.NotContains(t, unsorted, "group", "an event no group sorts draws every page")

	for _, target := range []string{"/console/events", "/console/events?feed=interactions"} {
		for _, asPage := range []bool{false, true} {
			if target == "/console/events" && asPage {
				continue
			}
			plain := rfConsole(t)
			plain.open(t, target, asPage)
			plain.record(t, core.Event{Kind: core.EventToolCall, Payload: map[string]any{"tool": "recall"}})
			plain.record(t, core.Event{Kind: core.EventSessionStarted})
			for {
				f := plain.next(t, 5*time.Second)
				require.Empty(t, f.Event, "%s (as a page: %v) carries no page frame", target, asPage)
				if strings.Contains(f.Data, "session.started") {
					break
				}
			}
			plain.quiet(t, 2*sseCountsDelay)
		}
	}
}

// The recent frame names the newest event of each sorted group, and of the
// kinds no group sorts taken together, by this daemon's clock in
// milliseconds, transport rows aside. It reaches back over the newest
// sseRecentRows events, and says where that ends when the log holds more.
func TestSSE_RecentNamesTheNewestEventOfEachGroup(t *testing.T) {
	c := rfConsole(t)
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	at := func(n int) time.Time { return base.Add(time.Duration(n) * time.Second) }
	for i, k := range []core.EventKind{
		core.EventMemoryWritten, core.EventFavoriteChanged, core.EventMemoryArchived,
		core.EventToolCall, core.EventHookPrompt, core.EventTaskTransition,
		core.EventFeaturesChanged, core.EventMemoryHeld,
	} {
		c.record(t, core.Event{TS: at(i), Kind: k})
	}
	svc := rfService(t, c)
	before := time.Now().UnixMilli()
	frame, err := svc.recentKinds(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]int64{
		eventGroupOf(core.EventMemoryWritten):   at(2).UnixMilli(), // a write, then an archive: one group
		eventGroupOf(core.EventFavoriteChanged): at(1).UnixMilli(),
		eventGroupOf(core.EventTaskTransition):  at(5).UnixMilli(),
	}, frame.Groups, "the newest of each group; a tool call and a prompt are no news to a page")
	require.Equal(t, at(7).UnixMilli(), frame.Other, "the newest event no group sorts")
	require.Zero(t, frame.From, "the whole log was read")
	require.GreaterOrEqual(t, frame.Now, before)
	require.LessOrEqual(t, frame.Now, time.Now().UnixMilli())

	for i := range sseRecentRows {
		c.record(t, core.Event{TS: at(100 + i), Kind: core.EventNoteWritten})
	}
	frame, err = svc.recentKinds(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]int64{eventGroupOf(core.EventNoteWritten): at(100 + sseRecentRows - 1).UnixMilli()}, frame.Groups)
	require.Zero(t, frame.Other)
	require.Equal(t, at(100).UnixMilli(), frame.From, "the frame reaches back to the oldest event it read")

	raw, err := json.Marshal(frame)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(raw, &wire))
	require.ElementsMatch(t, []string{"now", "from", "groups", "other"}, rfKeys(wire), "what navigation.js reads")
}

// rfKeys lists m's keys.
func rfKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// rfService builds a second Service over c's database and recorder, for the
// tests that call the stream's parts directly.
func rfService(t *testing.T, c *rfStream) *Service {
	t.Helper()
	svc, err := New(Config{DB: c.db, Events: c.rec, APIKey: testKey, Level: "advanced", Features: config.Features{Screening: true}})
	require.NoError(t, err)
	return svc
}

// The badges ride on the stream: after an event, once the burst has passed,
// the stream reads them again and sends them if they changed, drawn exactly
// as a page's sidebar draws them. A page that skips the event still shows
// the right counts. An event that moved no badge sends nothing, and a
// transport row reads nothing.
func TestSSE_CountsFollowAnEventWhenTheyChanged(t *testing.T) {
	c := rfConsole(t)
	c.open(t, "/console/events", true)
	require.Equal(t, sseRecentEvent, c.next(t, 5*time.Second).Event)
	opening := rfCounts(t, c.mux, c.next(t, 5*time.Second))
	require.False(t, opening.Waiting, "nothing waits yet")
	require.Empty(t, rfBadges(opening.Links)[homePath], "an empty queue draws no badge")

	// An event that moves no badge: its row, and no counts frame.
	c.record(t, core.Event{Kind: core.EventFavoriteChanged, Payload: map[string]any{"kind": "memory"}})
	require.Contains(t, c.next(t, 5*time.Second).Data, "favorite.changed")
	c.quiet(t, 2*sseCountsDelay)

	// A write is held, and a transport row goes by: no read, so no frame.
	c.hold(t)
	c.record(t, core.Event{Kind: core.EventToolCall, Payload: map[string]any{"tool": "memory_write"}})
	require.Contains(t, c.next(t, 5*time.Second).Data, "tool.call")
	c.quiet(t, 2*sseCountsDelay)

	// Any other event has the badges read again: the held write shows.
	c.record(t, core.Event{Kind: core.EventFavoriteChanged, Payload: map[string]any{"kind": "memory"}})
	require.Contains(t, c.next(t, 5*time.Second).Data, "favorite.changed")
	after := rfCounts(t, c.mux, c.next(t, 10*time.Second))
	require.True(t, after.Waiting, "a queue has something in it: the nav is marked")
	require.Contains(t, rfBadges(after.Links)[homePath], ">1</span>", "Home's badge, as the page draws it")
	c.quiet(t, 2*sseCountsDelay)
}

// One read answers a burst: events that arrive while the stream waits to
// read the badges do not each start a read.
func TestSSE_ABurstOfEventsReadsTheBadgesOnce(t *testing.T) {
	c := rfConsole(t)
	c.open(t, "/console/events", true)
	require.Equal(t, sseRecentEvent, c.next(t, 5*time.Second).Event)
	require.Equal(t, sseCountsEvent, c.next(t, 5*time.Second).Event)

	c.hold(t)
	const burst = 12
	for range burst {
		c.record(t, core.Event{Kind: core.EventNoteWritten, Payload: map[string]any{"slug": "burst"}})
	}
	rows, counts := 0, 0
	for rows < burst || counts == 0 {
		f := c.next(t, 10*time.Second)
		if f.Event == sseCountsEvent {
			counts++
			continue
		}
		rows++
	}
	c.quiet(t, 2*sseCountsDelay)
	require.Equal(t, burst, rows)
	require.Equal(t, 1, counts)
}

// Under locked projects the page frames are read through the request's own
// handle, as its pages are: an event of a project this browser has not
// unlocked is not in the recent frame, and the badges count nothing of it.
func TestSSE_PageFramesReadThroughTheRequestsHandle(t *testing.T) {
	lc := newLockedConsole(t)
	ctx := context.Background()
	_, err := lc.rec.Record(ctx, core.Event{Kind: core.EventTrialRecorded, ProjectSlug: lockedSlug, Payload: map[string]any{"lab": lockedSecret}})
	require.NoError(t, err)
	_, err = lc.rec.Record(ctx, core.Event{Kind: core.EventNoteWritten, ProjectSlug: openSlug, Payload: map[string]any{"slug": "open-note"}})
	require.NoError(t, err)

	streamCtx := func(unlock string) context.Context {
		req := lc.browser(http.MethodGet, "/console/events", unlock, nil)
		req = req.WithContext(access.WithView(req.Context(), lc.policy.OwnerView()))
		return lc.cs.withReach(req, credCookie).Context()
	}
	notes, trials := eventGroupOf(core.EventNoteWritten), eventGroupOf(core.EventTrialRecorded)
	locked, err := lc.cs.recentKinds(streamCtx(""))
	require.NoError(t, err)
	require.Contains(t, locked.Groups, notes)
	require.NotContains(t, locked.Groups, trials, "the locked project's event is no news to a browser that has not unlocked it")

	unlocked, err := lc.cs.recentKinds(streamCtx(lc.unlockByTerminal(t)))
	require.NoError(t, err)
	require.Contains(t, unlocked.Groups, trials, "unlocked, it is")

	frame, err := lc.cs.navBadges(streamCtx(""))
	require.NoError(t, err)
	require.NotContains(t, string(frame), lockedSlug)
	require.NotContains(t, string(frame), lockedSecret)
}
