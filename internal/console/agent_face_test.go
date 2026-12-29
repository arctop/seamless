package console

// One agent, one face: the portrait a session was given when it started is
// the one Home, Now, Sessions, a project's Sessions tab, the session's page,
// its panel and the Board draw it with.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/face"
	"github.com/arctop/seamless/internal/store"
)

// afFaceRe is an avatar: its tile's color and where its portrait is asked for.
var afFaceRe = regexp.MustCompile(`<span class="bd-avatar(?: is-sm)?(?: is-in)? (bd-i[1-5])" aria-hidden="true"(?: title="[^"]*")?><img src="(/console/static/f/[0-9a-f]{8}\?v=[0-9a-f]{8})" alt="" loading="lazy"></span>`)

// afIn is the face a line of text draws before an agent's name
// (agent-face-in), as a pattern: any agent's.
const afIn = `<span class="bd-avatar is-sm is-in bd-i[1-5]" aria-hidden="true" title="[^"]*"><img src="/console/static/f/[0-9a-f]{8}\?v=[0-9a-f]{8}" alt="" loading="lazy"></span>`

// afNamed holds html to a line that names an agent: before, the agent's
// face, then after.
func afNamed(t *testing.T, html, before, after string, msg ...any) {
	t.Helper()
	require.Regexp(t, regexp.QuoteMeta(before)+afIn+regexp.QuoteMeta(after), html, msg...)
}

// afIdent is the first avatar in html: its tile and its portrait, as one.
func afIdent(t *testing.T, html, where string) string {
	t.Helper()
	m := afFaceRe.FindStringSubmatch(html)
	require.NotNil(t, m, "%s draws no avatar", where)
	return m[1] + " " + m[2]
}

// afWant is the avatar a session is to be drawn with.
func afWant(sess core.Session) string {
	id := faceOf(sess)
	return faceIdent(id) + " " + faceSrc(id)
}

// afSession creates a live session and reads it back, with the face it got.
func afSession(t *testing.T, db *sql.DB, name, project string) core.Session {
	t.Helper()
	ctx := context.Background()
	_, err := store.EnsureProject(ctx, db, project, project)
	require.NoError(t, err)
	now := time.Now().UTC()
	id := mustID(t)
	require.NoError(t, store.CreateSession(ctx, db, core.Session{ID: id, Name: name, ProjectSlug: project,
		Status: core.SessionActive, CreatedAt: now.Add(-10 * time.Minute), UpdatedAt: now.Add(-time.Minute)}))
	sess, found, err := store.SessionByID(ctx, db, id)
	require.NoError(t, err)
	require.True(t, found)
	return sess
}

// afScreens is every screen that draws a session's face, with the part of the
// page that is the session's own.
func afScreens(t *testing.T, mux http.Handler, sess core.Session) map[string]string {
	t.Helper()
	get := func(path string) string {
		code, body := snGet(t, mux, path)
		require.Equal(t, http.StatusOK, code, path)
		return body
	}
	home := get("/console/")
	at := strings.Index(home, `id="hr-`+sess.ID+`"`)
	require.GreaterOrEqual(t, at, 0, "Home lists no line for %s", sess.ID)
	home = home[at:]
	return map[string]string{
		"Home":                     home[:strings.Index(home, "</li>")],
		"Now":                      agRow(t, get("/console/now"), sess.ID),
		"Sessions":                 agRow(t, get("/console/sessions"), sess.ID),
		"a project's Sessions tab": agRow(t, get("/console/projects/"+sess.ProjectSlug+"?tab=sessions"), sess.ID),
		"the session's page":       get("/console/sessions/" + sess.ID),
		"the session's panel":      get("/console/sessions/" + sess.ID + "?peek=1"),
	}
}

// The face a session got when it started is the one every screen draws it
// with, the Board among them, whether or not it ever posted there; two
// sessions at work together have two.
func TestAgentFace_IsTheSameOnEveryScreen(t *testing.T) {
	for name, feats := range map[string]config.Features{"with the message board": bdOn, "without it": {}} {
		t.Run(name, func(t *testing.T) {
			db, mux := newConsoleFeatures(t, feats)
			poster := afSession(t, db, "cc/a1b2c3d4-poster", "example-ops")
			silent := afSession(t, db, "cc/e5f6a7b8-silent", "example-ops")
			require.NotZero(t, poster.Face)
			require.NotEqual(t, afWant(poster), afWant(silent))
			if feats.MessageBoard {
				bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: poster.ID, Project: "example-ops"},
					ToSession: silent.ID, Body: "The key is rotated."}, 4)
				_, board := snGet(t, mux, "/console/board")
				onBoard := afFaceRe.FindAllStringSubmatch(board, -1)
				require.NotEmpty(t, onBoard, "the Board draws its poster")
				for _, m := range onBoard {
					require.Equal(t, afWant(poster), m[1]+" "+m[2], "the Board draws one sender, with its one face")
				}
			}
			for _, sess := range []core.Session{poster, silent} {
				for where, html := range afScreens(t, mux, sess) {
					require.Equal(t, afWant(sess), afIdent(t, html, where), "%s draws %s with its own face", where, sess.Name)
				}
			}
		})
	}
}

// A session from before faces were stored wears the one its id picks, the
// same on every screen and every time.
func TestAgentFace_ASessionWithNoneStoredWearsItsIdsPick(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	sess := afSession(t, db, "cc/0c9d8e7f-before", "example-ops")
	_, err := db.ExecContext(context.Background(), `UPDATE sessions SET face = 0 WHERE id = ?`, sess.ID)
	require.NoError(t, err)
	sess.Face = 0
	want := faceIdent(face.FromString(sess.ID)) + " " + faceSrc(face.FromString(sess.ID))
	require.Equal(t, want, afWant(sess))
	for where, html := range afScreens(t, mux, sess) {
		require.Equal(t, want, afIdent(t, html, where), where)
	}
}

// On a row the avatar says the agent's state, as the mark it replaced did:
// the row carries the state, the avatar its handle for a pointer.
func TestAgentFace_ARowsAvatarStandsWhereItsMarkDid(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	sess := afSession(t, db, "cc/77aa88bb-row", "example-ops")
	_, page := snGet(t, mux, "/console/sessions")
	row := agRow(t, page, sess.ID)
	require.Regexp(t, `data-mark="live" data-state="live"[^>]*>\s*<span class="bd-avatar is-sm bd-i[1-5]" aria-hidden="true" title="cc/77aa88bb"><img `, row)
	require.NotContains(t, row, `class="kit-mark"`, "one mark of the state, on the avatar")
}

// A face's image is asked for by its number and answers the portrait of that
// number: an SVG, kept for good under this build's drawing and checked before
// each use under any other, with no sign-in (a number says nothing of a
// session). Anything that is not a face's number is not found.
func TestAgentFace_TheImageIsServedByItsNumber(t *testing.T) {
	_, mux := newConsoleFeatures(t, bdOn)
	get := func(path string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		return rr
	}
	const id = 0x00c0ffee
	rr := get(faceSrc(id))
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "image/svg+xml", rr.Header().Get("Content-Type"))
	require.Equal(t, staticImmutable, rr.Header().Get("Cache-Control"))
	require.Equal(t, string(face.SVG(id)), rr.Body.String())
	require.Equal(t, "nosniff", rr.Header().Get("X-Content-Type-Options"))

	for _, path := range []string{facePrefix + face.Hex(id), facePrefix + face.Hex(id) + "?v=00000000"} {
		rr = get(path)
		require.Equal(t, http.StatusOK, rr.Code, path)
		require.Equal(t, staticRevalidate, rr.Header().Get("Cache-Control"), "%s names no drawing of this build", path)
		again := httptest.NewRequest(http.MethodGet, path, nil)
		again.Header.Set("If-None-Match", rr.Header().Get("ETag"))
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, again)
		require.Equal(t, http.StatusNotModified, res.Code, "an unchanged image answers its tag")
	}
	for _, bad := range []string{"00000000", "c0ffee", "00C0FFEE", "00c0ffee.svg", "zzzzzzzz", fmt.Sprintf("%09x", id)} {
		require.Equal(t, http.StatusNotFound, get(facePrefix+bad).Code, bad)
	}
	require.Regexp(t, `^[0-9a-f]{8}$`, faceArt())
}

// Wherever a line names an agent without drawing its row, the agent's face
// stands before the name, and it is the face its card on Now wears: who let a
// claim lapse on Tasks, who holds a task on its page, who has a plan's step in
// hand, a session among Search's results. On its own page it is drawn large.
func TestAgentFace_StandsBeforeTheNameALineSays(t *testing.T) {
	f := nwSeedFleet(t)
	get := func(path string) string { return getHTMLBody(t, f.mux, path) }
	now := get("/console/now")
	in := func(session, handle string) string {
		tile, src, _ := strings.Cut(afIdent(t, agRow(t, now, session), "the card of "+handle), " ")
		return `<span class="bd-avatar is-sm is-in ` + tile + `" aria-hidden="true" title="` + handle + `"><img src="` + src + `" alt="" loading="lazy"></span>`
	}
	holder, lapser := in(f.holder, "cc/nwholder"), in(f.lapser, "cc/nwlapser")
	require.NotEqual(t, holder, lapser, "two agents at work together have two faces")

	require.Contains(t, tlRow(t, get("/console/tasks"), f.lapsed), "was "+lapser+"cc/nwlapser", "Tasks: whose claim lapsed")
	link := `<a class="mono" href="/console/sessions/` + f.holder + `">cc/nwholder</a>`
	require.Contains(t, get("/console/tasks/"+f.held), "claimed by "+holder+link, "a task's page: who holds it")
	require.Contains(t, get("/console/tasks/"+f.held+"?peek=1"), "<dd data-holder>"+holder+link, "a task's panel: who holds it")
	require.Contains(t, get("/console/plans"), holder+`<a href="/console/sessions/`+f.holder+`" title="cc/nwholder">cc/nwholder</a>`,
		"Plans: who has the step in hand")
	found := get("/console/search?scope=sessions&q=nwholder")
	require.Contains(t, found, holder+`<strong><a href="/console/sessions/`+f.holder+`"`, "Search: the session found")
	others := 0
	for _, result := range strings.Split(get("/console/search?q=noted"), `<article class="search-result`)[1:] {
		if !strings.Contains(result, `data-search-kind="session"`) {
			others++
			require.NotContains(t, result[:strings.Index(result, "</article>")], "bd-avatar", "what is no session wears no face")
		}
	}
	require.NotZero(t, others, "the note is found")

	large := strings.Replace(holder, " is-sm is-in", "", 1)
	large = strings.Replace(large, ` title="cc/nwholder"`, "", 1)
	page := get("/console/sessions/" + f.holder)
	hero := page[strings.Index(page, `<header class="session-detail-hero">`):]
	require.True(t, strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(hero, `<header class="session-detail-hero">`)), large),
		"the session's page opens on its face, large")
}

// A session the request cannot read has a name, or an id, and no face: the
// line that names it draws none, and an event's row carries none for the
// feed's script.
func TestAgentFace_ASessionTheRequestCannotReadHasNone(t *testing.T) {
	require.Nil(t, faceIn(core.Session{}))
	require.Nil(t, holderLink("01NOSUCHSESSION0000000000", func(string) core.Session { return core.Session{} }).Face)

	sess := core.Session{ID: "01KNOWNSESSION00000000000", Name: "cc/0a1b2c3d-known", Face: 0x00c0ffee}
	known := func(string) core.Session { return sess }
	got := holderLink(sess.ID, known)
	require.NotNil(t, got.Face)
	require.Equal(t, bdFaceOf(sess), *got.Face)

	row := toInteractionRow(core.Event{ID: "E1", Kind: core.EventToolCall, SessionID: sess.ID}, known)
	require.Equal(t, faceSrc(sess.Face), row.FaceSrc)
	require.Equal(t, faceIdent(sess.Face), row.FaceIdent)
	row = toInteractionRow(core.Event{ID: "E2", Kind: core.EventToolCall, SessionID: "gone"}, func(string) core.Session { return core.Session{} })
	require.Empty(t, row.FaceSrc)
	require.Nil(t, row.Face)

	// The feed's script draws the same markup from those two fields, in its
	// rows and in the Session menu.
	js := string(staticFiles["interactions.js"].body)
	lvInOrder(t, lvBody(t, js, "function faceOf(d) {"),
		"if (!d.faceSrc) return null;",
		"var face = el('span', 'bd-avatar is-sm is-in ' + (d.faceIdent || ''));",
		"img.src = d.faceSrc; img.alt = ''; img.loading = 'lazy';")
	require.Contains(t, js, "var face = faceOf(d);")
	require.Contains(t, string(staticFiles["page-interactions.js"].body), "if (faces[t.key]) b.insertBefore(window.IX.faceOf(faces[t.key]), b.firstChild);")
}

// afNoFace is the template lines that link a session's page and draw no face
// on the line, each with why. A line that names a session anywhere else draws
// its face (agent-face-in, or the row's own agent-face), so a screen added
// later either does too or is listed here with its reason.
var afNoFace = []struct{ file, has, why string }{
	{"agent_shared.html", `data-href="/console/sessions/{{.ID}}" data-row`, "an agent's row and card: the face is their next line"},
	{"agent_shared.html", `<a class="kit-title" href="/console/sessions/{{.ID}}"`, "the title of a row or a card that carries the face"},
	{"home_shared.html", `<li class="home-agent"`, "Home's line of an agent: the face is its next line"},
	{"board.html", `<p class="bd-byline">`, "a message's byline: the face stands in the gutter beside it"},
	{"session.html", `/transcript" download`, "the session's own page: a download"},
	{"session.html", `class="widen-acts"`, "the session's own page: its timeline's two halves"},
	{"session.html", `data-timeline=`, "the session's own page: where its timeline is fetched"},
	{"session.html", `class="mono conv-session"`, "the session's own conversation: every hop of it wears this page's face"},
	{"session.html", `class="conv-way"`, "the session's own conversation, as above"},
	{"library_item.html", `Open source session {{.Source}}</a>`, "a sentence whose link is the words; the face is beside the source under About"},
	{"projectdetail.html", `<div class="ix-links">`, "an event's row, opened: the face is on the row's own line"},
}

func TestAgentFace_EveryLineThatNamesASessionDrawsItsFace(t *testing.T) {
	entries, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	used := make([]bool, len(afNoFace))
	for _, e := range entries {
		raw, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		for n, line := range strings.Split(string(raw), "\n") {
			if !strings.Contains(line, `/console/sessions/{{`) || strings.Contains(line, `"agent-face`) {
				continue
			}
			listed := false
			for i, x := range afNoFace {
				if x.file == e.Name() && strings.Contains(line, x.has) {
					listed, used[i] = true, true
				}
			}
			require.True(t, listed, "%s:%d links a session's page and draws no face: draw it (agent-face-in) or list the line in afNoFace with why\n%s",
				e.Name(), n+1, strings.TrimSpace(line))
		}
	}
	for i, x := range afNoFace {
		require.True(t, used[i], "afNoFace lists a line of %s that is gone: %s", x.file, x.has)
	}
}
