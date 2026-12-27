package console

// Home's getting-started path (firstrun.go, plan:console-next S9): every shape
// it has, every line's fact, and what ends it.

import (
	"context"
	"database/sql"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// frpConsole is a console on an install the test fills in, moment by moment.
type frpConsole struct {
	t   *testing.T
	db  *sql.DB
	mux *http.ServeMux
	now time.Time
	// setups counts how often the page asked for the hook setups.
	setups *int
}

func newFRP(t *testing.T, mutate func(*Config)) frpConsole {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	asked := 0
	cfg := Config{DB: db, Events: events.NewRecorder(db), APIKey: testKey, Level: "basic", Version: "0.21.0",
		DataDir: "/srv/example/.seamless"}
	if mutate != nil {
		mutate(&cfg)
	}
	if ask := cfg.HookSetup; ask != nil {
		cfg.HookSetup = func() []HookSetup { asked++; return ask() }
	}
	svc, err := New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return frpConsole{t: t, db: db, mux: mux, now: time.Now().UTC(), setups: &asked}
}

func (c frpConsole) event(kind core.EventKind, session, item string, ago time.Duration, payload map[string]any) string {
	c.t.Helper()
	id, err := events.NewRecorder(c.db).Record(context.Background(), core.Event{
		Kind: kind, SessionID: session, ItemID: item, TS: c.now.Add(-ago), Payload: payload})
	require.NoError(c.t, err)
	return id
}

// session starts one agent session the way the session-start hook does.
func (c frpConsole) session(name, client string, ago time.Duration) string {
	c.t.Helper()
	id, at := mustID(c.t), c.now.Add(-ago)
	require.NoError(c.t, store.CreateSession(context.Background(), c.db, core.Session{ID: id, Name: name, ExternalClient: client,
		ProjectSlug: "example-app", Status: core.SessionActive, CreatedAt: at, UpdatedAt: at}))
	c.event(core.EventSessionStarted, id, "", ago, map[string]any{"ambient": true})
	return id
}

func (c frpConsole) memory(name, writer string, ago time.Duration) string {
	c.t.Helper()
	id := mustID(c.t)
	insertMemoryRow(c.t, c.db, id, name, "example-app")
	at := core.FormatTime(c.now.Add(-ago))
	_, err := c.db.Exec(`UPDATE memories_index SET source_session = ?, created_at = ?, updated_at = ? WHERE id = ?`, writer, at, at, id)
	require.NoError(c.t, err)
	c.event(core.EventMemoryWritten, writer, id, ago, map[string]any{"name": name})
	return id
}

func (c frpConsole) briefing(session string, ago time.Duration, items ...any) string {
	c.t.Helper()
	return c.event(core.EventInjected, session, "", ago, map[string]any{
		"hook": "session-start", "item_ids": items, "emitted_estimated_tokens": 212})
}

func (c frpConsole) home() string { return sbPage(c.t, c.mux, homePath) }

var frpLine = regexp.MustCompile(`<li class="steps-item is-(\w+)" id="first-run-(\w+)" data-first-run-line="(\w+)"`)

// lines reads the five lines' states, in order: "running:done start:now ...".
func (c frpConsole) lines(page string) string {
	c.t.Helper()
	var out []string
	for _, m := range frpLine.FindAllStringSubmatch(page, -1) {
		require.Equal(c.t, m[1], m[3])
		out = append(out, m[2]+":"+m[1])
	}
	return strings.Join(out, " ")
}

// line is one line's markup.
func (c frpConsole) line(page, id string) string {
	c.t.Helper()
	at := strings.Index(page, `id="first-run-`+id+`"`)
	require.Positive(c.t, at, id)
	end := strings.Index(page[at:], "</li>")
	require.Positive(c.t, end, id)
	return page[at : at+end]
}

// An install no agent has reached shows the path and nothing else: one line
// unfolded with what to run, the others one line each with what they wait for,
// and the empty queue as one quiet line under it.
func TestFirstRun_OpensOnAnInstallNoAgentReached(t *testing.T) {
	c := newFRP(t, nil)
	page := c.home()
	require.Contains(t, page, `<section class="first-run" id="first-run" data-first-run="open"`)
	require.Equal(t, "running:done start:now given:todo teach:todo back:todo", c.lines(page))
	require.Contains(t, page, "Each line ticks itself when it happens. 1 of 5 done.")
	require.Contains(t, c.line(page, "running"), "Version 0.21.0. Your data stays in "+viewPath("/srv/example/.seamless").Short+".")

	start := c.line(page, "start")
	for _, want := range []string{`data-copy="claude"`, `data-copy="codex"`, "Waiting for the first session.", "seamlessd doctor",
		"An agent that was already open has to be started again, once.", "Codex asks once whether to trust the hooks"} {
		require.Contains(t, start, want)
	}
	require.NotContains(t, page, "myrepo", "a command to copy holds no placeholder")
	require.Equal(t, 1, strings.Count(page, `<div class="steps-body">`), "one line is unfolded")
	for id, waits := range map[string]string{"given": "Waiting for a session that starts with a briefing.",
		"teach": "Waiting for the first memory an agent saves.", "back": "Waiting for a memory to reach a second session."} {
		require.Contains(t, c.line(page, id), waits)
		require.NotContains(t, c.line(page, id), "data-copy", "%s is one line until its turn", id)
	}

	lvInOrder(t, page, `id="first-run"`, `id="first-run-running"`, `id="first-run-back"`, `id="first-run-choice"`, `data-empty="home"`)
	require.Contains(t, page, `<p class="home-quiet" data-empty="home">Nothing waits on you.`)
	for _, gone := range []string{`class="lib-layout"`, "data-home-brief", `class="blank-what"`, "level-welcome"} {
		require.NotContains(t, page, gone, "the page is the path and one quiet line")
	}
	require.NotContains(t, sbPage(t, c.mux, "/console/memories"), "first-run", "Home only")
	json := rawJSONString(t, c.mux, homePath+"?format=json")
	require.NotContains(t, json, "FirstRun", "JSON never carries the path")
	require.NotContains(t, json, "PathOnly")
}

// Each line ticks from its own fact and the next one opens; done, the choice
// is unfolded under them.
func TestFirstRun_EachLineTicksFromItsFact(t *testing.T) {
	c := newFRP(t, nil)
	first := c.session("cc/first", "claude-code", 20*time.Minute)
	page := c.home()
	require.Equal(t, "running:done start:done given:done teach:now back:todo", c.lines(page),
		"a first session that found nothing stored records no briefing, and the third line says so")
	require.Contains(t, c.line(page, "start"), "Claude Code connected in example-app, ")
	require.Contains(t, c.line(page, "start"), `<a href="/console/sessions/`+first+`">Open the session</a>`)
	require.Contains(t, c.line(page, "given"), "Nothing yet: Seamless knew nothing here. The next two lines change that.")
	require.NotContains(t, c.line(page, "given"), "<a ")
	require.Contains(t, c.line(page, "teach"), `data-copy="`+firstRunPrompt+`"`)
	require.NotContains(t, page, `class="home-quiet"`, "a session is something to say: the day is back, beside the place of the card")
	require.Contains(t, page, `class="home-grid"`)

	mem := c.memory("run-tests-before-commit", first, 15*time.Minute)
	page = c.home()
	require.Equal(t, "running:done start:done given:done teach:done back:now", c.lines(page))
	require.Contains(t, c.line(page, "teach"), "Saved as run-tests-before-commit, ")
	require.Contains(t, c.line(page, "teach"), `<a href="/console/memories/`+mem+`">Open the memory</a>`)
	require.Contains(t, c.line(page, "back"), "Quit the agent and start it again in the same repository.")

	c.event(core.EventInjected, first, "", 12*time.Minute, map[string]any{"hook": "prompt", "item_ids": []any{mem}})
	require.Contains(t, c.lines(c.home()), "back:now", "reaching its own writer is not coming back")

	second := c.session("cc/second", "claude-code", 10*time.Minute)
	ev := c.briefing(second, 10*time.Minute, mem)
	page = c.home()
	require.Contains(t, page, `data-first-run="done"`)
	require.Equal(t, "running:done start:done given:done teach:done back:done", c.lines(page))
	require.Contains(t, page, "You saw it work")
	require.Contains(t, c.line(page, "given"), "A briefing of 212 tokens, ")
	require.Contains(t, c.line(page, "given"), `<a href="/console/events/`+ev+`">Read the briefing</a>`)
	require.Contains(t, c.line(page, "back"), "run-tests-before-commit reached cc/second, ")
	require.Contains(t, c.line(page, "back"), `<a href="/console/events/`+ev+`">See it in the briefing</a>`)
	require.Contains(t, page, `<details class="first-run-choice" id="first-run-choice" open>`)
	require.Contains(t, page, `formaction="/console/settings/level/welcome">Done</button>`)
}

// A session begun over MCP starts with no briefing, so it does not tick the
// third line: that one waits for a start that has one.
func TestFirstRun_ASessionWithNoHookLeavesTheThirdLineWaiting(t *testing.T) {
	c := newFRP(t, nil)
	id, at := mustID(t), c.now.Add(-time.Minute)
	require.NoError(t, store.CreateSession(context.Background(), c.db, core.Session{ID: id, Name: "cx/first", ExternalClient: "codex",
		Status: core.SessionActive, CreatedAt: at, UpdatedAt: at}))
	c.event(core.EventSessionStarted, id, "", time.Minute, nil)
	page := c.home()
	require.Equal(t, "running:done start:done given:now teach:todo back:todo", c.lines(page))
	require.Contains(t, c.line(page, "start"), "Codex connected, ", "no project: none is named")
	require.Contains(t, c.line(page, "given"), "A session that was open before Seamless was set up gets none: start a new one.")
}

// The folded line: an install that already worked is never shown the open path,
// however it got there, and hears once what works here.
func TestFirstRun_FoldsOnAnInstallThatAlreadyWorks(t *testing.T) {
	full := func(ago time.Duration) func(frpConsole) {
		return func(c frpConsole) {
			first := c.session("cc/first", "claude-code", ago)
			mem := c.memory("run-tests-before-commit", first, ago-time.Minute)
			c.briefing(c.session("cc/second", "claude-code", ago-2*time.Minute), ago-2*time.Minute, mem)
		}
	}
	for _, tc := range []struct {
		name string
		seed func(frpConsole)
		want string
	}{
		{"finished more than an hour ago", full(3 * time.Hour), "Connected: Claude Code. 1 memory, 1 reached an agent in the last 24 hours."},
		{"an unfinished path on an old install", func(c frpConsole) {
			c.session("cx/first", "codex", 8*24*time.Hour)
		}, "Connected: Codex. No memories yet."},
		{"sessions from before the event log", func(c frpConsole) {
			at := c.now.Add(-time.Hour)
			require.NoError(c.t, store.CreateSession(context.Background(), c.db, core.Session{ID: mustID(c.t), Name: "cc/restored",
				ExternalClient: "claude-code", Status: core.SessionActive, CreatedAt: at, UpdatedAt: at}))
			insertMemoryRow(c.t, c.db, mustID(c.t), "kept", "example-app")
		}, "Connected: Claude Code. 1 memory, none reached an agent in the last 24 hours."},
		{"an upgrade that set the level", func(c frpConsole) {
			c.session("cc/first", "claude-code", time.Minute)
			require.NoError(c.t, store.SetSetting(context.Background(), c.db, store.SettingConsoleLevel,
				`{"level":"advanced","source":"seeded","welcomed":false}`))
		}, "The upgrade kept every screen you had."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newFRP(t, nil)
			tc.seed(c)
			page := c.home()
			require.Contains(t, page, `data-first-run="folded" aria-label="Getting started"`)
			require.Contains(t, page, tc.want)
			require.Empty(t, c.lines(page), "no open path")
			require.Contains(t, page, `<details class="first-run-choice" id="first-run-choice">`, "the choice is folded")
			require.NotContains(t, page, `class="home-quiet"`)

			// Once: a level picked under it, or Hide, ends it in every browser.
			rr := postForm(c.mux, "/console/settings/level/welcome", "return=/console/")
			require.Equal(t, http.StatusSeeOther, rr.Code)
			require.Equal(t, homePath, rr.Header().Get("Location"), "nothing to announce")
			require.NotContains(t, c.home(), "first-run")
		})
	}
	c := newFRP(t, nil)
	full(3 * time.Hour)(c)
	require.Equal(t, http.StatusSeeOther, postForm(c.mux, "/console/settings/level", "level=standard&return=/console/").Code)
	require.NotContains(t, c.home(), "first-run", "a level picked from the folded line answers it")
}

// Finished paths keep their ticks for an hour, so the owner who watches sees
// the last one arrive.
func TestFirstRun_StaysAnHourOnceDone(t *testing.T) {
	for ago, want := range map[time.Duration]string{firstRunSeen - 5*time.Minute: "done", firstRunSeen + 5*time.Minute: "folded"} {
		c := newFRP(t, nil)
		first := c.session("cc/first", "claude-code", ago+2*time.Minute)
		mem := c.memory("run-tests-before-commit", first, ago+time.Minute)
		c.briefing(c.session("cc/second", "claude-code", ago), ago, mem)
		require.Contains(t, c.home(), `data-first-run="`+want+`"`, "%s ago", ago)
	}
}

// Hiding a path that is under way says where its lines went, and what stays on
// Home is the queue's own empty state.
func TestFirstRun_HideSaysWhereTheLinesAre(t *testing.T) {
	c := newFRP(t, nil)
	rr := postForm(c.mux, "/console/settings/level/welcome", "return=/console/")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, homePath+"?notice="+url.QueryEscape(firstRunHidden), rr.Header().Get("Location"))
	page := c.home()
	require.NotContains(t, page, "first-run")
	require.Contains(t, page, `<p class="blank-what">Nothing waits on you.</p>`)
	lvl, overridden, _, welcomed, err := store.ConsoleLevel(context.Background(), c.db, "basic")
	require.NoError(t, err)
	require.Equal(t, "basic", lvl)
	require.False(t, overridden, "hiding is not choosing a level")
	require.True(t, welcomed)
	require.Equal(t, http.StatusOK, getPeek(t, c.mux, "/console/help/quickstart").Code, "Help has the page the notice names")
}

// A level picked while the lines are still under way changes the level alone.
func TestFirstRun_ALevelPickedUnderWayKeepsThePath(t *testing.T) {
	c := newFRP(t, nil)
	rr := postForm(c.mux, "/console/settings/level", "level=standard&return=/console/")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Equal(t, homePath+"?notice=Switched+to+Standard.", rr.Header().Get("Location"))
	page := c.home()
	require.Contains(t, page, `data-first-run="open"`)
	require.Contains(t, page, `data-level-card="standard" aria-current="true"`)
}

// Hidden, the path costs Home nothing: none of its three reads is made. Shown,
// each is one statement.
func TestFirstRun_HiddenItReadsNothing(t *testing.T) {
	seed, mux, log := pgCountedConsole(t)
	c := frpConsole{t: t, db: seed, mux: mux, now: time.Now().UTC()}
	first := c.session("cc/first", "claude-code", 20*time.Minute)
	c.memory("run-tests-before-commit", first, 15*time.Minute)
	reads := func() (n int) {
		for _, q := range pgStatements(t, mux, log, homePath) {
			if strings.Contains(q, "events e CROSS JOIN") || strings.Contains(q, "CROSS JOIN json_each(e.payload, '$.item_ids')") {
				n++
			}
		}
		return n
	}
	shown := reads()
	require.Equal(t, 3, shown, "the first session, the first memory and its first return")
	require.NoError(t, store.MarkConsoleWelcomed(context.Background(), seed))
	require.Zero(t, reads())
}

// A client with no hooks is named with the command that sets them up, in the
// line that waits for its first session and nowhere else; once a session came
// the page does not ask again.
func TestFirstRun_NamesTheCommandThatSetsUpHooks(t *testing.T) {
	c := newFRP(t, func(cfg *Config) {
		cfg.HookSetup = func() []HookSetup {
			return []HookSetup{{Client: "Claude Code", Command: "seamlessd install-hooks --client claude"}}
		}
	})
	start := c.line(c.home(), "start")
	require.Contains(t, start, "Claude Code's Seamless hooks are missing or out of date on this computer")
	require.Contains(t, start, `data-copy="seamlessd install-hooks --client claude"`)
	require.NotContains(t, start, "Codex's Seamless hooks")
	require.Equal(t, 1, *c.setups)

	c.session("cc/first", "claude-code", time.Minute)
	require.NotContains(t, c.home(), "install-hooks")
	require.Equal(t, 1, *c.setups, "a session that reached the daemon answers the question")
}

// What the owner is asked to say names no tool: it is what a person says.
func TestFirstRun_ThePromptNamesNoTool(t *testing.T) {
	for _, tool := range mcp.Catalog() {
		require.NotContains(t, firstRunPrompt, tool.Name)
	}
	require.NotContains(t, firstRunPrompt, "_")
	require.NotContains(t, firstRunPrompt, "MCP")
}

// The choice offers every optional feature of the registry, one line each, in
// its order; one this process could not run says what it needs and has no box.
func TestFirstRun_TheChoiceIsTheRegistry(t *testing.T) {
	page := newFRP(t, nil).home()
	var order []string
	for _, f := range features.Registry() {
		order = append(order, "<strong>"+template.HTMLEscapeString(f.Label)+":</strong> ")
		box := strings.Contains(page, `name="`+featureField(f.Key)+`"`)
		require.Equal(t, f.Key != features.Screening && f.Key != features.Warrants, box, "%s: no box turns on nothing", f.Key)
	}
	lvInOrder(t, page, order...)
	require.Contains(t, page, "<em>"+needsOwnAccount+".</em>")
	require.NotContains(t, page, `value="1" checked`, "nothing is ticked for the owner")
	for _, lvl := range config.ConsoleLevels {
		require.Contains(t, page, `data-level-card="`+lvl+`"`)
	}

	on := newFRP(t, func(cfg *Config) { cfg.Features = config.Features{Diary: true} }).home()
	require.Contains(t, on, "Optional features, 1 of 8 on")
	require.NotContains(t, on, `name="feature_diary"`, "a feature that is on has no box: turning it off is Settings'")
}

func TestFirstRunVersion(t *testing.T) {
	for v, want := range map[string]string{
		"": "", "0.21.0": "Version 0.21.0.", "0.21.0+abc1234": "Version 0.21.0.",
		"0.21.0-dev+abc1234": "Version 0.21.0, a development build.",
	} {
		require.Equal(t, want, firstRunVersion(v), v)
	}
}

// The queue's briefing has one label, its title: the chip that said
// "briefing" over it is gone.
func TestFirstRun_TheBriefingHasNoChipOfItsOwn(t *testing.T) {
	c := newFRP(t, nil)
	require.NoError(t, store.MarkConsoleWelcomed(context.Background(), c.db))
	c.session("cc/first", "claude-code", time.Minute)
	page := sbPage(c.t, c.mux, homeItemsPath)
	at := strings.Index(page, `data-home-brief=`)
	require.Positive(t, at)
	head := page[at:]
	require.Less(t, 0, strings.Index(head, "</h2>"))
	require.NotContains(t, head[:strings.Index(head, "</h2>")], "reader-eyebrow")
}

// The quickstart tells the same five lines, in the same order and words, with
// the same thing to say.
func TestFirstRun_TheQuickstartTellsTheSameFiveLines(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs-src", "quickstart.md"))
	require.NoError(t, err)
	doc := string(raw)
	svc, err := New(Config{APIKey: testKey})
	require.NoError(t, err)
	var titles []string
	for i, st := range svc.firstRunSteps(store.HealthFacts{}, firstRunGot{}) {
		titles = append(titles, string(rune('1'+i))+". **"+st.Title+"**")
		for _, c := range st.Copies {
			require.Contains(t, doc, c.Text, st.ID)
		}
	}
	require.Len(t, titles, 5)
	lvInOrder(t, doc, titles...)
	require.Contains(t, doc, firstRunPrompt)
}

// The key's sign-in: on the server's own address the command leads and the key
// field is the other way; from another computer the field leads, since the
// command signs in on the server alone. Where the key lives is folded under
// both.
func TestFirstRunSignIn_TheCommandLeadsOnTheServer(t *testing.T) {
	const command, field, fold = `data-copy="seamlessd console-open"`, `<input id="key" name="key"`, "Where is my key?"
	page := func(h http.Handler, host string) string {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "http://"+host+"/console/login", nil))
		require.Equal(t, http.StatusOK, rr.Code)
		return rr.Body.String()
	}
	c := newFRP(t, nil)
	for _, host := range []string{"127.0.0.1:8081", "localhost:8081", "[::1]:8081"} {
		here := page(c.mux, host)
		lvInOrder(t, here, "In a terminal, run this. It opens the console, signed in.", command, "or paste the console's key", field, fold)
		require.NotContains(t, here, "From another computer", host)
	}
	away := page(c.mux, "example-server:8081")
	lvInOrder(t, away, "From another computer, paste the console's key.", field, "or, on the server itself", command, fold)
	require.NotContains(t, away, "paired computer", "this server pairs none")

	_, _, paired := deviceConsole(t)
	require.Contains(t, page(paired, "example-server.example.ts.net:8081"),
		"a paired computer's own key does not sign a browser in", "a paired device's own key is not the console's")

	// Under passkey sign-in the page offers neither the command nor the key.
	pass := page(signinNewConsole(t, nil).mux, "localhost:8081")
	require.Contains(t, pass, "Sign in with a passkey")
	for _, gone := range []string{field, fold, command} {
		require.NotContains(t, pass, gone)
	}
}
