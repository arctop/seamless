package console

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// newHealthConsole builds a console that knows its version and embedder, at
// the given level, over a fresh DB.
func newHealthConsole(t *testing.T, lvl string, emb EmbeddingRuntime) (*sql.DB, *http.ServeMux) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{
		DB: db, Events: events.NewRecorder(db), APIKey: testKey,
		Level: lvl, Version: "0.5.2+abc1234", Embedding: emb,
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return db, mux
}

// homeAnalytics is what the first screen drew before it was Home, and Home
// does not: each is its own screen's now.
var homeAnalytics = []string{
	`class="ov2-vitals"`, `class="ov2-window-tabs"`, `id="sky"`, "sky.js", "Reached agents most", "Memory of the month", // the Knowledge sky
	"Work in motion", `class="ov2-live"`, `aria-label="Recent activity"`, `class="now-evt`, // Now
	`aria-label="Recently active projects"`, // Projects
	`class="ov2-attn`,                       // the needs strip: the queue is Home's body
}

// Home is one page at every level: the title, the line that says what changed
// since the owner caught up, the queue, and the health line at the foot. What
// only describes the system is on the screens that show it, so nothing is
// drawn twice.
func TestHomeFrame_IsTheSamePageAtEveryLevel(t *testing.T) {
	for _, lvl := range config.ConsoleLevels {
		t.Run(lvl, func(t *testing.T) {
			db, mux := newHealthConsole(t, lvl, EmbeddingRuntime{Enabled: true, Provider: "openai", Model: "text-embedding-3-large"})
			ctx := context.Background()
			now := time.Now().UTC()
			for _, s := range []core.Session{
				{ID: mustID(t), Name: "cc/live1", ExternalClient: "claude-code", Status: core.SessionActive,
					CreatedAt: now.Add(-4 * time.Minute), UpdatedAt: now.Add(-4 * time.Minute)},
				{ID: mustID(t), Name: "cx/old1", ExternalClient: "codex", Status: core.SessionCompleted,
					CreatedAt: now.Add(-72 * time.Hour), UpdatedAt: now.Add(-72 * time.Hour)},
			} {
				require.NoError(t, store.CreateSession(ctx, db, s))
			}
			evID, err := events.NewRecorder(db).Record(ctx, core.Event{Kind: core.EventInjected, Payload: map[string]any{"hook": "session-start"}})
			require.NoError(t, err)
			gate := ndTask(t, db, core.Task{ProjectSlug: "example-ops", Title: "Sign it", Kind: core.TaskKindGate,
				Gate: core.TaskGate{Who: "owner", What: "sign"}})

			body := getHTMLBody(t, mux, homePath)
			require.Equal(t, 1, strings.Count(body, `aria-label="Is it working"`), "the health line is there once")
			health := body[strings.Index(body, `id="home-health"`):]
			health = health[:strings.Index(health, "</footer>")]
			require.Contains(t, health, "Working with Claude Code (last active 4m ago) and Codex (3d ago)")
			require.Contains(t, health, `href="/console/sessions"`)
			require.Contains(t, health, "semantic recall on")
			require.Contains(t, health, `href="/console/events/`+evID+`"`)
			require.Contains(t, health, "last briefing delivered")
			require.Contains(t, health, "version 0.5.2&#43;abc1234", "html/template escapes the build suffix plus")

			lvInOrder(t, body, `<h1 id="home-title">`, `id="home-card" data-row data-blocking tabindex="-1" data-home-id="gates:`+gate,
				`data-home-moved=`, `id="home-crew"`, `id="home-health"`)
			for _, gone := range homeAnalytics {
				require.NotContains(t, body, gone, "drawn on a screen of its own")
			}
			require.Contains(t, body, `<link rel="stylesheet" href="`+staticLink(t, "screen-home.css")+`">`)
		})
	}
}

// Recall that is off is said on the line with its fix; an unknown fact is
// omitted, never printed as a zero: a fresh install with no clients, no
// briefing, no version and no embedder report shows no line.
func TestHomeFrame_HealthLineOmitsUnknownFacts(t *testing.T) {
	_, mux := newHealthConsole(t, "advanced", EmbeddingRuntime{Provider: "openai", Reason: "api_key is empty"})
	body := getHTMLBody(t, mux, homePath)
	require.Contains(t, body, "semantic recall off")
	require.Contains(t, body, `title="`+embedOffFix+`"`)

	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, APIKey: testKey})
	require.NoError(t, err)
	bare := http.NewServeMux()
	svc.Register(bare)
	body = getHTMLBody(t, bare, homePath)
	for _, unknown := range []string{"ov-health", "Working with", "last briefing", "version "} {
		require.NotContains(t, body, unknown)
	}
	require.Contains(t, body, "Nothing waits on you")
}

// The frame is the page's, never the JSON's, which is the queue; and an open
// item's page has the frame too, so a live refresh of either says the same.
func TestHomeFrame_IsThePagesAlone(t *testing.T) {
	c := ndNew(t, "standard", ndAllOn)
	s := ndFixture(t, c)
	require.NotContains(t, rawJSONString(t, c.mux, homePath+"?format=json"), "Health")
	require.Contains(t, getHTMLBody(t, c.mux, homePath), `id="home-health"`)
	for _, queue := range []string{homeItemsPath, homeItemHref("gates:" + s.gateID)} {
		require.NotContains(t, getHTMLBody(t, c.mux, queue), `id="home-health"`, "%s: the frame is Home's, and the queue is the list alone", queue)
	}
	fragment := getHTMLBody(t, c.mux, homeItemHref("gates:"+s.gateID)+"?reader=1")
	require.NotContains(t, fragment, "home-health", "the reader's fragment is the pane alone")
}

// Work in motion, who is live and what just happened were the first screen's
// lower half. Now draws all three, and the live-wire rows carry the severity
// every stream of the console uses.
func TestHomeFrame_NowHasWhatTheFirstScreenFollowed(t *testing.T) {
	db, mux := newConsole(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: mustID(t), Name: "cc/working-now", ProjectSlug: "seamless",
		Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	rec := events.NewRecorder(db)
	for _, ev := range []core.Event{
		{Kind: core.EventMemoryWritten, ProjectSlug: "seamless", Payload: map[string]any{"name": "outbox-writes-same-tx"}},
		{Kind: core.EventGardenerAction, ProjectSlug: "seamless", Payload: map[string]any{"action": "proposed", "kind": "merge"}},
	} {
		_, err := rec.Record(ctx, ev)
		require.NoError(t, err)
	}
	body := getHTMLBody(t, mux, "/console/now")
	require.Contains(t, body, "cc/working-now")
	require.Contains(t, body, "wrote memory outbox-writes-same-tx")
	require.Regexp(t, regexp.MustCompile(`class="now-evt[^"]*" data-sev="write"`), body)
	require.Regexp(t, regexp.MustCompile(`class="now-evt[^"]*" data-sev="system"`), body)
}
